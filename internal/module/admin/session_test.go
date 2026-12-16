package admin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	sessionTestTenant          = "tenant-session-synthetic"
	sessionTestOtherTenant     = "tenant-session-other"
	sessionTestUnionID         = "union-session-synthetic"
	sessionTestOtherUnionID    = "union-session-other"
	sessionTestAccountID       = "11111111111111111111111111111111"
	sessionTestOtherAccountID  = "22222222222222222222222222222222"
	sessionTestLoginResultID   = "login-result-session-1"
	sessionTestOtherLoginID    = "login-result-session-2"
	sessionTestTraceID         = "trace-session-synthetic"
	sessionTestProtectionKeyID = "test-session-protection-key"
)

func sessionTestNow() time.Time {
	return time.Date(2026, time.December, 17, 6, 7, 8, 123456000, time.UTC)
}

type sessionTestClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回受控 UTC 时间。
func (c *sessionTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 按给定时长推进受控时钟。
func (c *sessionTestClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

// Set 把受控时钟设为指定时间。
func (c *sessionTestClock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now.UTC()
}

type sessionTestState struct {
	accounts         map[string]*pb.AdminAccountModel
	groups           map[string]*pb.AdminRoleGroupModel
	members          map[string]*pb.AdminGroupMemberModel
	delegates        map[string]*pb.AdminGroupDelegateModel
	audits           map[string]*pb.AdminAuditModel
	sessions         map[string]*pb.AdminSessionModel
	securityStates   map[string]*pb.AdminSecurityStateModel
	securityEvidence map[string]*pb.AdminSecurityEvidenceModel
	consumptions     map[string]*pb.AdminLoginConsumptionModel
	histories        map[string]*pb.AdminRefreshHistoryModel
	retries          map[string]*pb.AdminRefreshRetryModel
}

func newSessionTestState() *sessionTestState {
	return &sessionTestState{
		accounts:         make(map[string]*pb.AdminAccountModel),
		groups:           make(map[string]*pb.AdminRoleGroupModel),
		members:          make(map[string]*pb.AdminGroupMemberModel),
		delegates:        make(map[string]*pb.AdminGroupDelegateModel),
		audits:           make(map[string]*pb.AdminAuditModel),
		sessions:         make(map[string]*pb.AdminSessionModel),
		securityStates:   make(map[string]*pb.AdminSecurityStateModel),
		securityEvidence: make(map[string]*pb.AdminSecurityEvidenceModel),
		consumptions:     make(map[string]*pb.AdminLoginConsumptionModel),
		histories:        make(map[string]*pb.AdminRefreshHistoryModel),
		retries:          make(map[string]*pb.AdminRefreshRetryModel),
	}
}

func (s *sessionTestState) clone() *sessionTestState {
	cloned := newSessionTestState()
	for key, value := range s.accounts {
		cloned.accounts[key] = proto.Clone(value).(*pb.AdminAccountModel)
	}
	for key, value := range s.groups {
		cloned.groups[key] = proto.Clone(value).(*pb.AdminRoleGroupModel)
	}
	for key, value := range s.members {
		cloned.members[key] = proto.Clone(value).(*pb.AdminGroupMemberModel)
	}
	for key, value := range s.delegates {
		cloned.delegates[key] = proto.Clone(value).(*pb.AdminGroupDelegateModel)
	}
	for key, value := range s.audits {
		cloned.audits[key] = proto.Clone(value).(*pb.AdminAuditModel)
	}
	for key, value := range s.sessions {
		cloned.sessions[key] = proto.Clone(value).(*pb.AdminSessionModel)
	}
	for key, value := range s.securityStates {
		cloned.securityStates[key] = proto.Clone(value).(*pb.AdminSecurityStateModel)
	}
	for key, value := range s.securityEvidence {
		cloned.securityEvidence[key] = proto.Clone(value).(*pb.AdminSecurityEvidenceModel)
	}
	for key, value := range s.consumptions {
		cloned.consumptions[key] = proto.Clone(value).(*pb.AdminLoginConsumptionModel)
	}
	for key, value := range s.histories {
		cloned.histories[key] = proto.Clone(value).(*pb.AdminRefreshHistoryModel)
	}
	for key, value := range s.retries {
		cloned.retries[key] = proto.Clone(value).(*pb.AdminRefreshRetryModel)
	}
	return cloned
}

func sessionTestRelationKey(tenant, groupID, accountID string) string {
	return tenant + "|" + groupID + "|" + accountID
}

func sessionTestConsumptionKey(tenant, loginResultID string) string {
	return tenant + "|" + loginResultID
}

func sessionTestHistoryKey(tenant string, digest []byte) string {
	return tenant + "|" + base64.RawURLEncoding.EncodeToString(digest)
}

func sessionTestRetryKey(tenant, sessionID, attemptID string) string {
	return tenant + "|" + sessionID + "|" + attemptID
}

func sessionTestSecurityEvidenceKey(row *pb.AdminSecurityEvidenceModel) string {
	return fmt.Sprintf("%s|%d|%s", row.TenantKey, int32(row.SubjectType), row.SubjectId)
}

type sessionTestFake struct {
	mu      sync.Mutex
	writeMu sync.Mutex
	state   *sessionTestState

	failNextSessionInsert bool
	beforeLock            func()
}

// BeginTenantTransaction 为进程内事务替身复制一份一致的暂存状态。
func (f *sessionTestFake) BeginTenantTransaction(
	_ context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	f.mu.Lock()
	state := f.state.clone()
	f.mu.Unlock()
	return &sessionTestTx{owner: f, readOnly: readOnly, state: state}, nil
}

type sessionTestTx struct {
	owner    *sessionTestFake
	readOnly bool
	state    *sessionTestState
	locked   bool
	done     bool
}

var (
	_ ITenantTransaction        = (*sessionTestTx)(nil)
	_ IQualificationStateWriter = (*sessionTestTx)(nil)
	_ ISessionLedger            = (*sessionTestTx)(nil)
)

// LockTenant 串行化写事务并以最新已提交状态替换事务快照，模拟锁后当前读。
func (t *sessionTestTx) LockTenant(_ context.Context, _ string, _ time.Time) error {
	if t.readOnly {
		return errors.New("测试替身：只读事务不能取得写锁")
	}
	if hook := t.owner.beforeLock; hook != nil {
		hook()
	}
	t.owner.writeMu.Lock()
	t.locked = true
	t.owner.mu.Lock()
	t.state = t.owner.state.clone()
	t.owner.mu.Unlock()
	return nil
}

// ReadAuthoritative 从暂存状态构造权威快照。
func (t *sessionTestTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	snapshot := &AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, account := range t.state.accounts {
		if account.TenantKey == tenant {
			snapshot.Accounts = append(snapshot.Accounts, account)
		}
	}
	sort.Slice(snapshot.Accounts, func(i, j int) bool { return snapshot.Accounts[i].Id < snapshot.Accounts[j].Id })
	for _, group := range t.state.groups {
		if group.TenantKey == tenant {
			snapshot.RoleGroups = append(snapshot.RoleGroups, group)
		}
	}
	sort.Slice(snapshot.RoleGroups, func(i, j int) bool { return snapshot.RoleGroups[i].Id < snapshot.RoleGroups[j].Id })
	for _, member := range t.state.members {
		if member.TenantKey == tenant {
			snapshot.GroupMembers = append(snapshot.GroupMembers, member)
		}
	}
	sort.Slice(snapshot.GroupMembers, func(i, j int) bool {
		left, right := snapshot.GroupMembers[i], snapshot.GroupMembers[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.AccountId < right.AccountId
	})
	for _, delegate := range t.state.delegates {
		if delegate.TenantKey == tenant {
			snapshot.GroupDelegates = append(snapshot.GroupDelegates, delegate)
		}
	}
	sort.Slice(snapshot.GroupDelegates, func(i, j int) bool {
		left, right := snapshot.GroupDelegates[i], snapshot.GroupDelegates[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.AccountId < right.AccountId
	})
	for _, session := range t.state.sessions {
		if session.TenantKey == tenant {
			snapshot.Sessions = append(snapshot.Sessions, session)
		}
	}
	sort.Slice(snapshot.Sessions, func(i, j int) bool {
		return snapshot.Sessions[i].SessionId < snapshot.Sessions[j].SessionId
	})
	for _, state := range t.state.securityStates {
		if state.TenantKey == tenant {
			snapshot.SecurityStates = append(snapshot.SecurityStates, state)
		}
	}
	for _, evidence := range t.state.securityEvidence {
		if evidence.TenantKey == tenant {
			snapshot.SecurityEvidence = append(snapshot.SecurityEvidence, evidence)
		}
	}
	sort.Slice(snapshot.SecurityEvidence, func(i, j int) bool {
		left, right := snapshot.SecurityEvidence[i], snapshot.SecurityEvidence[j]
		if left.SubjectType != right.SubjectType {
			return left.SubjectType < right.SubjectType
		}
		return left.SubjectId < right.SubjectId
	})
	return snapshot, nil
}

// AppendAudit 追加暂存审计并拒绝重复审计 ID。
func (t *sessionTestTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
	if _, exists := t.state.audits[audit.Id]; exists {
		return errors.New("测试替身：审计 ID 重复")
	}
	t.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	return nil
}

// Commit 发布写事务的暂存状态；只读事务无写入。
func (t *sessionTestTx) Commit(_ context.Context) error {
	if t.done {
		return nil
	}
	if t.locked {
		t.owner.mu.Lock()
		t.owner.state = t.state
		t.owner.mu.Unlock()
		t.owner.writeMu.Unlock()
		t.locked = false
	}
	t.done = true
	return nil
}

// Rollback 丢弃暂存状态并释放写锁。
func (t *sessionTestTx) Rollback(_ context.Context) error {
	if t.done {
		return nil
	}
	if t.locked {
		t.owner.writeMu.Unlock()
		t.locked = false
	}
	t.done = true
	return nil
}

// FindLoginConsumption 按租户和登录结果 ID 查找已提交消费记录。
func (t *sessionTestTx) FindLoginConsumption(
	_ context.Context,
	tenantKey, loginResultID string,
) (*pb.AdminLoginConsumptionModel, error) {
	value := t.state.consumptions[sessionTestConsumptionKey(tenantKey, loginResultID)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminLoginConsumptionModel), nil
}

// InsertLoginConsumption 在暂存状态中写入唯一消费记录。
func (t *sessionTestTx) InsertLoginConsumption(
	_ context.Context,
	consumption *pb.AdminLoginConsumptionModel,
) error {
	key := sessionTestConsumptionKey(consumption.TenantKey, consumption.LoginResultId)
	if _, exists := t.state.consumptions[key]; exists {
		return errors.New("测试替身：登录结果已消费")
	}
	t.state.consumptions[key] = proto.Clone(consumption).(*pb.AdminLoginConsumptionModel)
	return nil
}

// InsertSession 在暂存状态中写入唯一会话。
func (t *sessionTestTx) InsertSession(_ context.Context, session *pb.AdminSessionModel) error {
	t.owner.mu.Lock()
	fail := t.owner.failNextSessionInsert
	if fail {
		t.owner.failNextSessionInsert = false
	}
	t.owner.mu.Unlock()
	if fail {
		return errors.New("测试替身：注入会话插入失败")
	}
	if _, exists := t.state.sessions[session.SessionId]; exists {
		return errors.New("测试替身：会话 ID 重复")
	}
	t.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	return nil
}

// UpdateSession 在暂存状态中覆盖会话。
func (t *sessionTestTx) UpdateSession(_ context.Context, session *pb.AdminSessionModel) error {
	existing, exists := t.state.sessions[session.SessionId]
	if !exists || existing.TenantKey != session.TenantKey {
		return errors.New("测试替身：待更新会话不存在")
	}
	t.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	return nil
}

// FindRefreshHistory 按租户和旧 Refresh 摘要查找历史证明。
func (t *sessionTestTx) FindRefreshHistory(
	_ context.Context,
	tenantKey string,
	digest []byte,
) (*pb.AdminRefreshHistoryModel, error) {
	value := t.state.histories[sessionTestHistoryKey(tenantKey, digest)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminRefreshHistoryModel), nil
}

// InsertRefreshHistory 在暂存状态中写入唯一 Refresh 历史摘要。
func (t *sessionTestTx) InsertRefreshHistory(
	_ context.Context,
	history *pb.AdminRefreshHistoryModel,
) error {
	key := sessionTestHistoryKey(history.TenantKey, history.RefreshDigest)
	if _, exists := t.state.histories[key]; exists {
		return errors.New("测试替身：Refresh 历史摘要重复")
	}
	t.state.histories[key] = proto.Clone(history).(*pb.AdminRefreshHistoryModel)
	return nil
}

// RefreshAttemptUsed 判断同一会话的刷新尝试 ID 是否已用于轮换。
func (t *sessionTestTx) RefreshAttemptUsed(
	_ context.Context,
	tenantKey, sessionID, attemptID string,
) (bool, error) {
	for _, history := range t.state.histories {
		if history.TenantKey == tenantKey && history.SessionId == sessionID &&
			history.SupersededByAttemptId == attemptID {
			return true, nil
		}
	}
	for _, retry := range t.state.retries {
		if retry.TenantKey == tenantKey && retry.SessionId == sessionID &&
			retry.RefreshAttemptId == attemptID {
			return true, nil
		}
	}
	return false, nil
}

// FindRefreshRetry 按租户、会话和尝试 ID 查找重试材料。
func (t *sessionTestTx) FindRefreshRetry(
	_ context.Context,
	tenantKey, sessionID, attemptID string,
) (*pb.AdminRefreshRetryModel, error) {
	value := t.state.retries[sessionTestRetryKey(tenantKey, sessionID, attemptID)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminRefreshRetryModel), nil
}

// InsertRefreshRetry 在暂存状态中写入唯一重试材料。
func (t *sessionTestTx) InsertRefreshRetry(
	_ context.Context,
	retry *pb.AdminRefreshRetryModel,
) error {
	key := sessionTestRetryKey(retry.TenantKey, retry.SessionId, retry.RefreshAttemptId)
	if _, exists := t.state.retries[key]; exists {
		return errors.New("测试替身：刷新重试记录重复")
	}
	t.state.retries[key] = proto.Clone(retry).(*pb.AdminRefreshRetryModel)
	return nil
}

// DeleteExpiredRefreshRetries 删除指定会话中逻辑已过期的重试材料。
func (t *sessionTestTx) DeleteExpiredRefreshRetries(
	_ context.Context,
	tenantKey, sessionID string,
	at int64,
) error {
	for key, retry := range t.state.retries {
		if retry.TenantKey == tenantKey && retry.SessionId == sessionID && retry.LogicalExpiresAt <= at {
			delete(t.state.retries, key)
		}
	}
	return nil
}

// InsertAccount 在暂存状态中插入账号并保证租户内 union_id 唯一。
func (t *sessionTestTx) InsertAccount(_ context.Context, account *pb.AdminAccountModel) error {
	if _, exists := t.state.accounts[account.Id]; exists {
		return errors.New("测试替身：账号 ID 重复")
	}
	for _, existing := range t.state.accounts {
		if existing.TenantKey == account.TenantKey && existing.UnionId == account.UnionId {
			return errors.New("测试替身：账号 union_id 重复")
		}
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// UpdateAccount 在暂存状态中覆盖账号。
func (t *sessionTestTx) UpdateAccount(_ context.Context, account *pb.AdminAccountModel) error {
	if _, exists := t.state.accounts[account.Id]; !exists {
		return errors.New("测试替身：待更新账号不存在")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// InsertGroupMember 在暂存状态中写入组成员绑定。
func (t *sessionTestTx) InsertGroupMember(_ context.Context, member *pb.AdminGroupMemberModel) error {
	key := sessionTestRelationKey(member.TenantKey, member.GroupId, member.AccountId)
	if _, exists := t.state.members[key]; exists {
		return errors.New("测试替身：成员绑定已存在")
	}
	t.state.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	return nil
}

// DeleteGroupMember 在暂存状态中删除指定组成员绑定。
func (t *sessionTestTx) DeleteGroupMember(_ context.Context, tenantKey, groupID, accountID string) error {
	key := sessionTestRelationKey(tenantKey, groupID, accountID)
	if _, exists := t.state.members[key]; !exists {
		return errors.New("测试替身：待删除成员绑定不存在")
	}
	delete(t.state.members, key)
	return nil
}

// DeleteGroupDelegate 在暂存状态中删除指定组委派。
func (t *sessionTestTx) DeleteGroupDelegate(_ context.Context, tenantKey, groupID, accountID string) error {
	key := sessionTestRelationKey(tenantKey, groupID, accountID)
	if _, exists := t.state.delegates[key]; !exists {
		return errors.New("测试替身：待删除组委派不存在")
	}
	delete(t.state.delegates, key)
	return nil
}

// UpdateRoleGroupDelegationVersion 在暂存状态中推进组委派版本。
func (t *sessionTestTx) UpdateRoleGroupDelegationVersion(
	_ context.Context,
	tenantKey, groupID string,
	version uint64,
	updatedAt int64,
) error {
	group, exists := t.state.groups[groupID]
	if !exists || group.TenantKey != tenantKey {
		return errors.New("测试替身：待更新角色组不存在")
	}
	updated := proto.Clone(group).(*pb.AdminRoleGroupModel)
	updated.DelegationVersion = version
	updated.UpdatedAt = updatedAt
	t.state.groups[groupID] = updated
	return nil
}

// resetLedger 清空历史与重试材料，供基准稳定重复同一轮换路径的替身开销。
func (f *sessionTestFake) resetLedger() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.histories = make(map[string]*pb.AdminRefreshHistoryModel)
	f.state.retries = make(map[string]*pb.AdminRefreshRetryModel)
}

type sessionTestResolver struct {
	eligibility LoginEligibility
	err         error
	calls       atomic.Int64
	onResolve   func(ctx context.Context, identity LoginIdentity) error
}

var _ ILoginEligibilityResolver = (*sessionTestResolver)(nil)

// ResolveLoginEligibility 返回预设资格裁决并记录调用次数。
func (r *sessionTestResolver) ResolveLoginEligibility(
	ctx context.Context,
	identity LoginIdentity,
) (LoginEligibility, error) {
	r.calls.Add(1)
	if r.onResolve != nil {
		if err := r.onResolve(ctx, identity); err != nil {
			return LoginEligibility{}, err
		}
	}
	return r.eligibility, r.err
}

type sessionTestDirectory struct {
	evidence DirectoryEvidence
	err      error
	calls    atomic.Int64
}

var _ IDirectory = (*sessionTestDirectory)(nil)

// LookupEmployee 返回预设目录证据并记录调用次数。
func (d *sessionTestDirectory) LookupEmployee(
	_ context.Context,
	_, _ string,
) (DirectoryEvidence, error) {
	d.calls.Add(1)
	if d.err != nil {
		return DirectoryEvidence{}, d.err
	}
	return d.evidence, nil
}

type sessionTestIDs struct {
	counter atomic.Int64
}

// Next 返回下一个 32 位小写十六进制确定性 ID。
func (g *sessionTestIDs) Next() (string, error) {
	return fmt.Sprintf("%032x", g.counter.Add(1)), nil
}

type sessionTestTokenGen struct {
	counter atomic.Int64
}

// Next 返回下一个 32 字节 base64url 无填充确定性凭证。
func (g *sessionTestTokenGen) Next() (string, error) {
	value := uint64(g.counter.Add(1))
	raw := make([]byte, 32)
	binary.BigEndian.PutUint64(raw[:8], value)
	for index := 8; index < len(raw); index++ {
		raw[index] = byte(0x40 + index)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

type sessionTestProtector struct {
	mu          sync.Mutex
	keyID       string
	sealErr     error
	unsealErr   error
	sealCalls   int
	unsealCalls int
	lastPlain   []byte
}

var _ IRefreshResultProtector = (*sessionTestProtector)(nil)

// Seal 用固定异或替换模拟受保护密文，并记录调用与明文供测试断言。
func (p *sessionTestProtector) Seal(
	_ context.Context,
	plaintext []byte,
) (string, []byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sealCalls++
	if p.sealErr != nil {
		return "", nil, p.sealErr
	}
	p.lastPlain = append([]byte(nil), plaintext...)
	ciphertext := make([]byte, len(plaintext))
	for index := range plaintext {
		ciphertext[index] = plaintext[index] ^ 0x5A
	}
	return p.keyID, ciphertext, nil
}

// Unseal 还原异或替换的测试密文。
func (p *sessionTestProtector) Unseal(
	_ context.Context,
	keyID string,
	ciphertext []byte,
) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unsealCalls++
	if p.unsealErr != nil {
		return nil, p.unsealErr
	}
	if keyID != p.keyID {
		return nil, errors.New("测试替身：未知保护密钥")
	}
	plaintext := make([]byte, len(ciphertext))
	for index := range ciphertext {
		plaintext[index] = ciphertext[index] ^ 0x5A
	}
	return plaintext, nil
}

type sessionTestAlerts struct {
	mu     sync.Mutex
	alerts []SessionSecurityAlert
}

var _ ISessionAlertSink = (*sessionTestAlerts)(nil)

// RecordSessionAlert 收集会话安全告警供断言。
func (s *sessionTestAlerts) RecordSessionAlert(_ context.Context, alert SessionSecurityAlert) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts = append(s.alerts, alert)
}

// list 返回已收集告警的副本。
func (s *sessionTestAlerts) list() []SessionSecurityAlert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SessionSecurityAlert(nil), s.alerts...)
}

type sessionTestEnv struct {
	t             testing.TB
	tenant        string
	clock         *sessionTestClock
	fake          *sessionTestFake
	store         *adminStore
	resolver      *sessionTestResolver
	directory     *sessionTestDirectory
	qualification *QualificationService
	service       *SessionService
	protector     *sessionTestProtector
	alerts        *sessionTestAlerts
	ids           *sessionTestIDs
	tokens        *sessionTestTokenGen
}

func newSessionTestEnv(t testing.TB, now time.Time) *sessionTestEnv {
	t.Helper()
	clock := &sessionTestClock{now: now.UTC()}
	fake := &sessionTestFake{state: newSessionTestState()}
	store, err := newAdminStore(fake, clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	env := &sessionTestEnv{
		t:         t,
		tenant:    sessionTestTenant,
		clock:     clock,
		fake:      fake,
		store:     store,
		resolver:  &sessionTestResolver{},
		directory: &sessionTestDirectory{},
		protector: &sessionTestProtector{keyID: sessionTestProtectionKeyID},
		alerts:    &sessionTestAlerts{},
		ids:       &sessionTestIDs{},
		tokens:    &sessionTestTokenGen{},
	}
	service, err := newSessionService(store, sessionServiceDependencies{
		TenantKey:     env.tenant,
		Qualification: env.resolver,
		Protector:     env.protector,
		Alerts:        env.alerts,
	})
	if err != nil {
		t.Fatalf("newSessionService() error = %v", err)
	}
	service.newID = env.ids.Next
	service.newToken = env.tokens.Next
	env.service = service
	return env
}

// useRealQualification 把会话用例接到真实资格服务与受控目录替身上。
func (e *sessionTestEnv) useRealQualification() {
	e.t.Helper()
	service, err := newQualificationService(e.store, e.directory)
	if err != nil {
		e.t.Fatalf("newQualificationService() error = %v", err)
	}
	service.newID = e.ids.Next
	e.qualification = service
	e.service.qualification = service
}

func sessionTestActiveEvidence(unionID string) DirectoryEvidence {
	return DirectoryEvidence{
		TenantKey:  sessionTestTenant,
		UnionID:    unionID,
		Employment: EmploymentEvidence{Outcome: EmploymentActive},
	}
}

func sessionTestProfile(name, avatarURL, department, jobTitle string) ProfileEvidence {
	return ProfileEvidence{
		Name:       &name,
		AvatarURL:  &avatarURL,
		Department: &department,
		JobTitle:   &jobTitle,
	}
}

// seedAccount 把账号作为已提交的权威事实写入替身。
func (e *sessionTestEnv) seedAccount(account *pb.AdminAccountModel) {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	e.fake.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
}

// allowLogin 让资格替身返回指定账号允许登录。
func (e *sessionTestEnv) allowLogin(account *pb.AdminAccountModel) {
	e.t.Helper()
	e.resolver.eligibility = LoginEligibility{
		Allowed: true,
		Account: proto.Clone(account).(*pb.AdminAccountModel),
	}
	e.resolver.err = nil
}

// setRejectedLogin 让资格替身返回指定业务拒绝码。
func (e *sessionTestEnv) setRejectedLogin(code pb.ErrorCode, reason string) {
	e.t.Helper()
	e.resolver.eligibility = LoginEligibility{Allowed: false, Code: code, Reason: reason}
	e.resolver.err = nil
}

// seedSecurityState 写入当前安全门代次；closedAt 为 0 表示未关闭。
func (e *sessionTestEnv) seedSecurityState(generation uint64, closedAt int64) {
	e.t.Helper()
	now := e.clock.Now().UnixMicro()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	e.fake.state.securityStates[e.tenant] = &pb.AdminSecurityStateModel{
		TenantKey:          e.tenant,
		SecurityGeneration: generation,
		ClosedAt:           closedAt,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
}

func (e *sessionTestEnv) securityGeneration() uint64 {
	if e.fake == nil {
		return 0
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	state := e.fake.state.securityStates[e.tenant]
	if state == nil {
		return 0
	}
	return state.SecurityGeneration
}

// fence 按安全门代次构造服务器请求栅栏；快照的关闭边界与当前状态一致时沿用。
func (e *sessionTestEnv) fence(generation uint64) *SecurityFence {
	e.t.Helper()
	closedAt := int64(0)
	if e.fake == nil {
		return &SecurityFence{tenantKey: e.tenant, generation: generation, closedAt: closedAt}
	}
	e.fake.mu.Lock()
	if state := e.fake.state.securityStates[e.tenant]; state != nil && state.SecurityGeneration == generation {
		closedAt = state.ClosedAt
	}
	e.fake.mu.Unlock()
	return &SecurityFence{tenantKey: e.tenant, generation: generation, closedAt: closedAt}
}

func (e *sessionTestEnv) currentFence() *SecurityFence {
	return e.fence(e.securityGeneration())
}

// declaration 用当前受控时间构造一个具有有效窗口与当前栅栏的登录声明。
func (e *sessionTestEnv) declaration(loginResultID string) LoginDeclaration {
	e.t.Helper()
	return LoginDeclaration{
		TenantKey:       e.tenant,
		UnionID:         sessionTestUnionID,
		LoginResultID:   loginResultID,
		AuthenticatedAt: e.clock.Now(),
		Fence:           e.currentFence(),
		Source:          "login_session_test",
		TraceID:         sessionTestTraceID,
	}
}

// session 返回指定会话的已提交副本。
func (e *sessionTestEnv) session(sessionID string) *pb.AdminSessionModel {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	value := e.fake.state.sessions[sessionID]
	if value == nil {
		e.t.Fatalf("未找到会话 %s", sessionID)
	}
	return proto.Clone(value).(*pb.AdminSessionModel)
}

// account 返回指定账号的已提交副本。
func (e *sessionTestEnv) account(accountID string) *pb.AdminAccountModel {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	value := e.fake.state.accounts[accountID]
	if value == nil {
		e.t.Fatalf("未找到账号 %s", accountID)
	}
	return proto.Clone(value).(*pb.AdminAccountModel)
}

// mutateAccount 模拟已提交的外部资格事实更新，只用于准备受控前置状态。
func (e *sessionTestEnv) mutateAccount(accountID string, mutate func(*pb.AdminAccountModel)) {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	account := e.fake.state.accounts[accountID]
	if account == nil {
		e.t.Fatalf("未找到账号 %s", accountID)
	}
	updated := proto.Clone(account).(*pb.AdminAccountModel)
	mutate(updated)
	e.fake.state.accounts[accountID] = updated
}

func (e *sessionTestEnv) counts() (sessions, consumptions, histories, retries, audits int) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return len(e.fake.state.sessions), len(e.fake.state.consumptions),
		len(e.fake.state.histories), len(e.fake.state.retries), len(e.fake.state.audits)
}

func (e *sessionTestEnv) historyByDigest(digest []byte) *pb.AdminRefreshHistoryModel {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	value := e.fake.state.histories[sessionTestHistoryKey(e.tenant, digest)]
	if value == nil {
		e.t.Fatalf("未找到 Refresh 历史摘要 %x", digest)
	}
	return proto.Clone(value).(*pb.AdminRefreshHistoryModel)
}

func (e *sessionTestEnv) retriesForSession(sessionID string) []*pb.AdminRefreshRetryModel {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	var rows []*pb.AdminRefreshRetryModel
	for _, retry := range e.fake.state.retries {
		if retry.TenantKey == e.tenant && retry.SessionId == sessionID {
			rows = append(rows, proto.Clone(retry).(*pb.AdminRefreshRetryModel))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].RefreshAttemptId < rows[j].RefreshAttemptId
	})
	return rows
}

func sessionTestAccount(
	id, unionID string,
	now time.Time,
) *pb.AdminAccountModel {
	lastVerified := now.UnixMicro()
	return &pb.AdminAccountModel{
		Id:                   id,
		TenantKey:            sessionTestTenant,
		UnionId:              unionID,
		Name:                 "会话测试员工",
		AvatarUrl:            "https://avatar.example/session",
		Department:           "研发部",
		JobTitle:             "工程师",
		QualificationState:   pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE,
		SuperAdminState:      pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE,
		LastVerifiedAt:       lastVerified,
		EvidenceVersion:      1,
		AccountGeneration:    0,
		SuperAdminGeneration: 0,
		BindingVersion:       1,
		CreatedAt:            now.Add(-time.Hour).UnixMicro(),
		UpdatedAt:            now.UnixMicro(),
	}
}

func sessionTestCode(err error) pb.ErrorCode {
	if err == nil {
		return pb.ErrorCode_UNSPECIFIED
	}
	var coded *uerror.UError
	if errors.As(err, &coded) {
		return pb.ErrorCode(coded.GetCode())
	}
	return pb.ErrorCode_UNSPECIFIED
}

func sessionTestRequireCode(t testing.TB, name string, err error, want pb.ErrorCode) {
	t.Helper()
	if got := sessionTestCode(err); got != want {
		t.Errorf("%s 错误码 = %v; want %v; err=%v", name, got, want, err)
	}
}

func sessionTestRequireSessionUnchanged(t testing.TB, name string, got, want *pb.AdminSessionModel) {
	t.Helper()
	if !proto.Equal(got, want) {
		t.Errorf("%s 改变了会话: got=%v; want=%v", name, got, want)
	}
}

func sessionTestRequireCounts(t testing.TB, env *sessionTestEnv, sessions, consumptions, histories, retries int) {
	t.Helper()
	gotSessions, gotConsumptions, gotHistories, gotRetries, _ := env.counts()
	if gotSessions != sessions || gotConsumptions != consumptions ||
		gotHistories != histories || gotRetries != retries {
		t.Errorf("记录数 = sessions:%d consumptions:%d histories:%d retries:%d; want %d/%d/%d/%d",
			gotSessions, gotConsumptions, gotHistories, gotRetries,
			sessions, consumptions, histories, retries)
	}
}

func sessionTestRequireString(t testing.TB, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q; want %q", name, got, want)
	}
}

func sessionTestRequireTimeMicro(t testing.TB, name string, got int64, want time.Time) {
	t.Helper()
	if got != want.UnixMicro() {
		t.Errorf("%s = %d (%v); want %d (%v)", name, got, time.UnixMicro(got).UTC(), want.UnixMicro(), want)
	}
}

func sessionTestRequireTime(t testing.TB, name string, got, want time.Time) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%s = %v; want %v", name, got, want)
	}
}

func sessionTestRequireToken(t testing.TB, name, token string) {
	t.Helper()
	if token == "" {
		t.Errorf("%s 为空", name)
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 32 {
		t.Errorf("%s 不是至少 32 字节的 base64url 无填充凭证: len=%d err=%v", name, len(token), err)
	}
}

// consumption 返回指定登录结果 ID 的已提交消费记录。
func (e *sessionTestEnv) consumption(loginResultID string) *pb.AdminLoginConsumptionModel {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	value := e.fake.state.consumptions[sessionTestConsumptionKey(e.tenant, loginResultID)]
	if value == nil {
		e.t.Fatalf("未找到登录消费记录 %s", loginResultID)
	}
	return proto.Clone(value).(*pb.AdminLoginConsumptionModel)
}

// audits 返回全部已提交审计的副本。
func (e *sessionTestEnv) audits() []*pb.AdminAuditModel {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	rows := make([]*pb.AdminAuditModel, 0, len(e.fake.state.audits))
	for _, row := range e.fake.state.audits {
		rows = append(rows, proto.Clone(row).(*pb.AdminAuditModel))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Id < rows[j].Id })
	return rows
}

// loginSuccess 调用登录入口并要求成功，返回双凭证结果。
func (e *sessionTestEnv) loginSuccess(declaration LoginDeclaration) SessionCredentials {
	e.t.Helper()
	got, err := e.service.Login(context.Background(), declaration)
	if err != nil {
		e.t.Fatalf("Login(%s) error = %v; want nil", declaration.LoginResultID, err)
	}
	return got
}

// loginReject 调用登录入口并要求返回指定业务码。
func (e *sessionTestEnv) loginReject(declaration LoginDeclaration, want pb.ErrorCode) {
	e.t.Helper()
	_, err := e.service.Login(context.Background(), declaration)
	if err == nil {
		e.t.Errorf("Login(%s) error = nil; want code %v", declaration.LoginResultID, want)
		return
	}
	sessionTestRequireCode(e.t, "Login", err, want)
}

// ==== TESTS ====

// Test_Login_FirstLoginPersistsAccountAuditSessionAndConsumption 验证首次登录建号留痕与同事务消费建立会话。
func Test_Login_FirstLoginPersistsAccountAuditSessionAndConsumption(t *testing.T) {
	t.Run("[BR-01/AC-01] 首次核实仍在职只建一个启用账号并同事务消费声明建立会话", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		env.useRealQualification()
		evidence := sessionTestActiveEvidence(sessionTestUnionID)
		evidence.Profile = sessionTestProfile("新员工", "https://avatar.example/new", "平台部", "工程师")
		env.directory.evidence = evidence

		got := env.loginSuccess(env.declaration(sessionTestLoginResultID))

		sessionTestRequireString(t, "TenantKey", got.TenantKey, env.tenant)
		sessionTestRequireString(t, "RefreshAttemptID", got.RefreshAttemptID, "")
		if !isOpaqueHexID(got.SessionID) || !isOpaqueHexID(got.AccountID) {
			t.Errorf("会话/账号 ID = %q/%q; want 32 位小写十六进制", got.SessionID, got.AccountID)
		}
		sessionTestRequireToken(t, "AccessToken", got.AccessToken)
		sessionTestRequireToken(t, "RefreshToken", got.RefreshToken)
		if got.AccessToken == got.RefreshToken {
			t.Error("AccessToken 与 RefreshToken 不能相同")
		}
		sessionTestRequireTime(t, "AccessTokenExpiresAt", got.AccessTokenExpiresAt, now.Add(_SESSION_ACCESS_WINDOW))
		sessionTestRequireTime(t, "LastQualifiedActivityAt", got.LastQualifiedActivityAt, now)
		sessionTestRequireTime(t, "AbsoluteExpiresAt", got.AbsoluteExpiresAt, now.Add(_SESSION_ABSOLUTE_LIMIT))

		account := env.account(got.AccountID)
		if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE ||
			account.ManuallyDisabled {
			t.Errorf("账号状态 = %v/%v; want 已确认在职且未人工禁用", account.QualificationState, account.ManuallyDisabled)
		}
		if account.Name != "新员工" || account.Department != "平台部" || account.JobTitle != "工程师" {
			t.Errorf("账号资料 = %q/%q/%q; want 新员工/平台部/工程师",
				account.Name, account.Department, account.JobTitle)
		}

		session := env.session(got.SessionID)
		sessionTestRequireString(t, "Session.AccountId", session.AccountId, got.AccountID)
		sessionTestRequireString(t, "Session.TenantKey", session.TenantKey, env.tenant)
		sessionTestRequireTimeMicro(t, "FirstLoginAt", session.FirstLoginAt, now)
		sessionTestRequireTimeMicro(t, "LastQualifiedActivityAt", session.LastQualifiedActivityAt, now)
		sessionTestRequireTimeMicro(t, "AbsoluteExpiresAt", session.AbsoluteExpiresAt, now.Add(_SESSION_ABSOLUTE_LIMIT))
		sessionTestRequireTimeMicro(t, "AccessExpiresAt", session.AccessExpiresAt, now.Add(_SESSION_ACCESS_WINDOW))
		if session.RefreshRotatedAt != 0 || session.RevokedAt != 0 || session.RevokeReason != "" {
			t.Errorf("新会话轮换/吊销状态 = %d/%d/%q; want 0/0/空",
				session.RefreshRotatedAt, session.RevokedAt, session.RevokeReason)
		}
		if string(session.CurrentAccessDigest) != string(sessionTokenDigest(got.AccessToken)) ||
			string(session.CurrentRefreshDigest) != string(sessionTokenDigest(got.RefreshToken)) {
			t.Error("会话摘要与签发凭证的 SHA-256 不一致")
		}
		if session.AccountGeneration != account.AccountGeneration ||
			session.SuperAdminGeneration != account.SuperAdminGeneration ||
			session.SecurityGeneration != 0 {
			t.Errorf("会话代次 = %d/%d/%d; want %d/%d/0",
				session.AccountGeneration, session.SuperAdminGeneration, session.SecurityGeneration,
				account.AccountGeneration, account.SuperAdminGeneration)
		}

		consumption := env.consumption(sessionTestLoginResultID)
		sessionTestRequireString(t, "Consumption.UnionId", consumption.UnionId, sessionTestUnionID)
		sessionTestRequireString(t, "Consumption.AccountId", consumption.AccountId, got.AccountID)
		sessionTestRequireString(t, "Consumption.SessionId", consumption.SessionId, got.SessionID)
		sessionTestRequireTimeMicro(t, "Consumption.AuthenticatedAt", consumption.AuthenticatedAt, now)
		sessionTestRequireTimeMicro(t, "Consumption.ConsumedAt", consumption.ConsumedAt, now)
		if consumption.SecurityGeneration != 0 {
			t.Errorf("Consumption.SecurityGeneration = %d; want 0", consumption.SecurityGeneration)
		}

		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
		audits := env.audits()
		if len(audits) != 1 {
			t.Fatalf("审计数 = %d; want 1", len(audits))
		}
		if audits[0].Action != _AUDIT_ACTION_ACCOUNT_CREATED || audits[0].TargetId != got.AccountID {
			t.Errorf("建号审计 = action:%q target:%q; want %q/%q",
				audits[0].Action, audits[0].TargetId, _AUDIT_ACTION_ACCOUNT_CREATED, got.AccountID)
		}
	})
}

// Test_Login_DeclarationWindowAndIdentityValidation 覆盖声明时间窗口与身份边界的允许和拒绝。
func Test_Login_DeclarationWindowAndIdentityValidation(t *testing.T) {
	now := sessionTestNow()
	cases := []struct {
		name        string
		mutate      func(*LoginDeclaration)
		wantSuccess bool
	}{
		{
			name: "[BR-01/AC-05] 认证时间早于下界 1 微秒拒绝",
			mutate: func(d *LoginDeclaration) {
				d.AuthenticatedAt = now.Add(-_SESSION_LOGIN_BACKDATE_LIMIT - time.Microsecond)
			},
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 认证时间等于 60 秒下界允许",
			mutate:      func(d *LoginDeclaration) { d.AuthenticatedAt = now.Add(-_SESSION_LOGIN_BACKDATE_LIMIT) },
			wantSuccess: true,
		},
		{
			name:        "[BR-01/AC-05] 认证时间等于未来 5 秒上界允许",
			mutate:      func(d *LoginDeclaration) { d.AuthenticatedAt = now.Add(_SESSION_LOGIN_FUTURE_LIMIT) },
			wantSuccess: true,
		},
		{
			name:        "[BR-01/AC-05] 认证时间晚于上界 1 微秒拒绝",
			mutate:      func(d *LoginDeclaration) { d.AuthenticatedAt = now.Add(_SESSION_LOGIN_FUTURE_LIMIT + time.Microsecond) },
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 认证时间为零值拒绝",
			mutate:      func(d *LoginDeclaration) { d.AuthenticatedAt = time.Time{} },
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 跨租户声明拒绝",
			mutate:      func(d *LoginDeclaration) { d.TenantKey = sessionTestOtherTenant },
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 空白 union_id 拒绝",
			mutate:      func(d *LoginDeclaration) { d.UnionID = "  " },
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 空白登录结果 ID 拒绝",
			mutate:      func(d *LoginDeclaration) { d.LoginResultID = "  " },
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 登录结果 ID 超过 128 字符拒绝",
			mutate:      func(d *LoginDeclaration) { d.LoginResultID = strings.Repeat("a", _SESSION_MAX_IDENTIFIER_LENGTH+1) },
			wantSuccess: false,
		},
		{
			name:        "[BR-01/AC-05] 登录结果 ID 恰好 128 字符允许",
			mutate:      func(d *LoginDeclaration) { d.LoginResultID = strings.Repeat("b", _SESSION_MAX_IDENTIFIER_LENGTH) },
			wantSuccess: true,
		},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			declaration := env.declaration(fmt.Sprintf("login-window-%d", index))
			tc.mutate(&declaration)
			_, err := env.service.Login(context.Background(), declaration)
			if tc.wantSuccess {
				if err != nil {
					t.Fatalf("Login() error = %v; want nil", err)
				}
				sessionTestRequireCounts(t, env, 1, 1, 0, 0)
				return
			}
			if err == nil {
				t.Fatal("Login() error = nil; want 拒绝")
			}
			sessionTestRequireCode(t, "Login", err, pb.ErrorCode_LOGIN_DECLARATION_REJECTED)
			if env.resolver.calls.Load() != 0 {
				t.Errorf("无效声明调用了资格查询 %d 次; want 0", env.resolver.calls.Load())
			}
			sessionTestRequireCounts(t, env, 0, 0, 0, 0)
		})
	}
}

// Test_Login_DuplicateDeclarationRejectedBeforeQualification 验证重复与并发声明确立唯一会话。
func Test_Login_DuplicateDeclarationRejectedBeforeQualification(t *testing.T) {
	t.Run("[BR-01/AC-03] 已消费声明换栅栏再次提交先拒绝且不查资格", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		callsAfterSuccess := env.resolver.calls.Load()

		replay := env.declaration(sessionTestLoginResultID)
		replay.AuthenticatedAt = now.Add(time.Second)
		env.loginReject(replay, pb.ErrorCode_LOGIN_DECLARATION_REJECTED)

		if env.resolver.calls.Load() != callsAfterSuccess {
			t.Errorf("重复声明资格调用 = %d; want %d", env.resolver.calls.Load(), callsAfterSuccess)
		}
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
		session := env.session(first.SessionID)
		if session.RevokedAt != 0 {
			t.Errorf("重复声明吊销了已有会话: revoked_at=%d; want 0", session.RevokedAt)
		}
	})

	t.Run("[BR-01/AC-03] 并发提交同一登录结果 ID 只成功建立一条会话", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		arrived := make(chan struct{}, 2)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer unblock()
		env.resolver.onResolve = func(context.Context, LoginIdentity) error {
			arrived <- struct{}{}
			<-release
			return nil
		}

		results := make([]SessionCredentials, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for index := 0; index < 2; index++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				results[index], errs[index] = env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
			}(index)
		}
		for count := 0; count < 2; count++ {
			select {
			case <-arrived:
			case <-time.After(2 * time.Second):
				unblock()
				wg.Wait()
				t.Fatal("并发登录未同时进入资格裁决")
			}
		}
		unblock()
		wg.Wait()

		successes, rejected := 0, 0
		for index := range errs {
			if errs[index] == nil {
				successes++
				continue
			}
			if sessionTestCode(errs[index]) == pb.ErrorCode_LOGIN_DECLARATION_REJECTED {
				rejected++
			}
		}
		if successes != 1 || rejected != 1 {
			t.Errorf("并发登录结果 = 成功:%d 已消费拒绝:%d; want 1/1; errs=%v results=%v",
				successes, rejected, errs, results)
		}
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})
}

// Test_Login_IneligibleOrFailedIssueLeavesNoSessionOrConsumption 验证不允许或写入失败时不消费声明且不建会话。
func Test_Login_IneligibleOrFailedIssueLeavesNoSessionOrConsumption(t *testing.T) {
	t.Run("[BR-01/AC-02] 资格暂不可核验不签发凭证也不写会话或消费", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.setRejectedLogin(pb.ErrorCode_QUALIFICATION_UNAVAILABLE, _LOGIN_REASON_QUALIFICATION_UNAVAIL)

		_, err := env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})

	t.Run("[BR-01/AC-02] 资格门槛拒绝时按资格结论返回账户禁用且无副作用", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.setRejectedLogin(pb.ErrorCode_ACCOUNT_DISABLED, _LOGIN_REASON_ACCOUNT_DISABLED)

		_, err := env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_ACCOUNT_DISABLED)
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})

	t.Run("[BR-01/AC-02] 资格查询错误原样传播且不签发会话", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.resolver.err = uerror.New(pb.ErrorCode_QUALIFICATION_UNAVAILABLE, "目录暂不可用")

		_, err := env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})

	t.Run("[BR-01/AC-02] 资格允许后账号在提交锁内被禁用的不建立会话", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		env.resolver.onResolve = func(context.Context, LoginIdentity) error {
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.ManuallyDisabled = true
			})
			return nil
		}

		_, err := env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_ACCOUNT_DISABLED)
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})

	t.Run("[BR-01/AC-03] 会话写入失败回滚消费记录且可用同一登录结果重试", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		env.fake.mu.Lock()
		env.fake.failNextSessionInsert = true
		env.fake.mu.Unlock()

		_, err := env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
		if err == nil {
			t.Fatal("Login() error = nil; want 会话写入失败")
		}
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)

		got := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		sessionTestRequireToken(t, "AccessToken", got.AccessToken)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})
}

// Test_Login_SecurityFenceAndGenerationBinding 验证登录服从安全栅栏并把当前代次绑定进会话和消费记录。
func Test_Login_SecurityFenceAndGenerationBinding(t *testing.T) {
	t.Run("[BR-19/AC-50] 缺少栅栏时拒绝登录且不查资格", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		declaration := env.declaration(sessionTestLoginResultID)
		declaration.Fence = nil

		_, err := env.service.Login(context.Background(), declaration)
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if env.resolver.calls.Load() != 0 {
			t.Errorf("缺少栅栏仍调用了资格查询 %d 次; want 0", env.resolver.calls.Load())
		}
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})

	t.Run("[BR-19/AC-51] 旧安全代次栅栏拒绝且不产生消费或会话", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		env.seedSecurityState(2, 0)
		declaration := env.declaration(sessionTestLoginResultID)
		declaration.Fence = env.fence(1)

		_, err := env.service.Login(context.Background(), declaration)
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if env.resolver.calls.Load() != 0 {
			t.Errorf("旧栅栏仍调用了资格查询 %d 次; want 0", env.resolver.calls.Load())
		}
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})

	t.Run("[BR-19/AC-52] 登录会话和消费都绑定当前安全代次", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		env.seedSecurityState(2, 0)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		account.AccountGeneration = 4
		account.SuperAdminGeneration = 3
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		env.seedAccount(account)
		env.allowLogin(account)

		got := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		session := env.session(got.SessionID)
		if session.SecurityGeneration != 2 {
			t.Errorf("Session.SecurityGeneration = %d; want 2", session.SecurityGeneration)
		}
		if session.AccountGeneration != 4 || session.SuperAdminGeneration != 3 {
			t.Errorf("Session 代次 = %d/%d; want 4/3", session.AccountGeneration, session.SuperAdminGeneration)
		}
		consumption := env.consumption(sessionTestLoginResultID)
		if consumption.SecurityGeneration != 2 {
			t.Errorf("Consumption.SecurityGeneration = %d; want 2", consumption.SecurityGeneration)
		}
	})

	t.Run("[BR-19/AC-50] 跨租户栅栏不能用于登录", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		declaration := env.declaration(sessionTestLoginResultID)
		declaration.Fence = &SecurityFence{tenantKey: sessionTestOtherTenant, generation: 0}

		_, err := env.service.Login(context.Background(), declaration)
		sessionTestRequireCode(t, "Login", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		sessionTestRequireCounts(t, env, 0, 0, 0, 0)
	})
}

// Test_Authenticate_ValidAndAccessWindowBoundaries 覆盖有效认证与 Access 窗口前后和相等边界。
func Test_Authenticate_ValidAndAccessWindowBoundaries(t *testing.T) {
	t.Run("[BR-09/AC-23] 有效会话返回最小身份与当前超管特权", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		account.AccountGeneration = 4
		account.SuperAdminGeneration = 3
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))

		got, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
		if err != nil {
			t.Fatalf("Authenticate() error = %v; want nil", err)
		}
		sessionTestRequireString(t, "TenantKey", got.TenantKey, env.tenant)
		sessionTestRequireString(t, "AccountID", got.AccountID, account.Id)
		sessionTestRequireString(t, "SessionID", got.SessionID, creds.SessionID)
		sessionTestRequireTime(t, "AccessTokenExpiresAt", got.AccessTokenExpiresAt, creds.AccessTokenExpiresAt)
		sessionTestRequireTime(t, "LastQualifiedActivityAt", got.LastQualifiedActivityAt, creds.LastQualifiedActivityAt)
		sessionTestRequireTime(t, "AbsoluteExpiresAt", got.AbsoluteExpiresAt, creds.AbsoluteExpiresAt)
		if !got.HasSuperAdminPrivilege {
			t.Error("HasSuperAdminPrivilege = false; want true")
		}
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})

	t.Run("[BR-09/AC-23] Access 窗口前和等于到期时分别允许与 TOKEN_EXPIRED", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		fence := env.currentFence()

		env.clock.Advance(_SESSION_ACCESS_WINDOW - time.Microsecond)
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		if _, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("窗口边界前 1 微秒 Authenticate() error = %v; want nil", err)
		}
		env.clock.Advance(time.Microsecond)
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		sessionTestRequireCode(t, "等于窗口到期", err, pb.ErrorCode_TOKEN_EXPIRED)
		env.clock.Advance(time.Microsecond)
		_, err = env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		sessionTestRequireCode(t, "窗口到期后", err, pb.ErrorCode_TOKEN_EXPIRED)

		sessionTestRequireSessionUnchanged(t, "TOKEN_EXPIRED 后", env.session(creds.SessionID), before)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})
}

// Test_Authenticate_IdleAndAbsoluteHardLimits 覆盖闲置 24 小时与绝对 7 天硬上限的临界值。
func Test_Authenticate_IdleAndAbsoluteHardLimits(t *testing.T) {
	now := sessionTestNow()
	idleCases := []struct {
		name     string
		offset   time.Duration
		wantCode pb.ErrorCode
	}{
		{
			name:     "[BR-09/AC-24] 闲置上限前 1 微秒仅按 Access 过期可恢复",
			offset:   _SESSION_IDLE_LIMIT - time.Microsecond,
			wantCode: pb.ErrorCode_TOKEN_EXPIRED,
		},
		{
			name:     "[BR-09/AC-24] 距合格操作恰满 24 小时拒绝且不伪造 TOKEN_EXPIRED",
			offset:   _SESSION_IDLE_LIMIT,
			wantCode: pb.ErrorCode_INVALID_CREDENTIAL,
		},
		{
			name:     "[BR-09/AC-24] 超过 24 小时拒绝",
			offset:   _SESSION_IDLE_LIMIT + time.Microsecond,
			wantCode: pb.ErrorCode_INVALID_CREDENTIAL,
		},
	}
	for _, tc := range idleCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
			before := env.session(creds.SessionID)
			env.clock.Set(now.Add(tc.offset))
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.LastVerifiedAt = env.clock.Now().UnixMicro()
			})

			_, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
			sessionTestRequireCode(t, "Authenticate", err, tc.wantCode)
			sessionTestRequireSessionUnchanged(t, "拒绝后", env.session(creds.SessionID), before)
			sessionTestRequireCounts(t, env, 1, 1, 0, 0)
		})
	}

	absoluteCases := []struct {
		name     string
		offset   time.Duration
		wantCode pb.ErrorCode
	}{
		{
			name:     "[BR-09/AC-25] 绝对上限前 1 微秒仍按 Access 过期可恢复",
			offset:   _SESSION_ABSOLUTE_LIMIT - time.Microsecond,
			wantCode: pb.ErrorCode_TOKEN_EXPIRED,
		},
		{
			name:     "[BR-09/AC-25] 首次登录恰满 7 天拒绝且不伪造 TOKEN_EXPIRED",
			offset:   _SESSION_ABSOLUTE_LIMIT,
			wantCode: pb.ErrorCode_INVALID_CREDENTIAL,
		},
		{
			name:     "[BR-09/AC-25] 超过 7 天拒绝",
			offset:   _SESSION_ABSOLUTE_LIMIT + time.Microsecond,
			wantCode: pb.ErrorCode_INVALID_CREDENTIAL,
		},
	}
	for _, tc := range absoluteCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
			fence := env.currentFence()
			for step := 1; step <= 13; step++ {
				env.clock.Advance(12 * time.Hour)
				env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
					updated.LastVerifiedAt = env.clock.Now().UnixMicro()
				})
				result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
					SessionID: creds.SessionID,
					Fence:     fence,
					Purpose:   ActivityPurposeInteractive,
					Succeeded: true,
				})
				if err != nil || !result.Recorded {
					t.Fatalf("保持活跃第 %d 次 RecordActivity() = %+v, %v; want recorded", step, result, err)
				}
			}
			before := env.session(creds.SessionID)
			if before.AbsoluteExpiresAt != now.Add(_SESSION_ABSOLUTE_LIMIT).UnixMicro() {
				t.Errorf("活跃延后了绝对上限: got=%d; want=%d",
					before.AbsoluteExpiresAt, now.Add(_SESSION_ABSOLUTE_LIMIT).UnixMicro())
			}
			env.clock.Set(now.Add(tc.offset))
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.LastVerifiedAt = env.clock.Now().UnixMicro()
			})

			_, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
			sessionTestRequireCode(t, "Authenticate", err, tc.wantCode)
			sessionTestRequireSessionUnchanged(t, "拒绝后", env.session(creds.SessionID), before)
		})
	}
}

// Test_Authenticate_QualificationStalenessRecovery 覆盖在职确认到龄暂拒与恢复后重验期限、吊销。
func Test_Authenticate_QualificationStalenessRecovery(t *testing.T) {
	now := sessionTestNow()
	env := newSessionTestEnv(t, now)
	account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
	env.seedAccount(account)
	env.allowLogin(account)
	creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
	before := env.session(creds.SessionID)
	fence := env.currentFence()

	t.Run("[BR-07/AC-16] 到龄前 1 微秒原会话仍可认证", func(t *testing.T) {
		env.clock.Set(now.Add(_SESSION_QUALIFICATION_FRESHNESS - time.Microsecond))
		if _, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("Authenticate() error = %v; want nil", err)
		}
		sessionTestRequireSessionUnchanged(t, "认证", env.session(creds.SessionID), before)
	})

	t.Run("[BR-07/AC-16] 恰满 15 分钟暂拒且不更新活动不吊销", func(t *testing.T) {
		env.clock.Set(now.Add(_SESSION_QUALIFICATION_FRESHNESS))
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		sessionTestRequireCode(t, "Authenticate", err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		sessionTestRequireSessionUnchanged(t, "暂拒后", env.session(creds.SessionID), before)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})

	t.Run("[BR-07/AC-17] 最新在职确认恢复后同一会话可认证", func(t *testing.T) {
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		if _, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("恢复后 Authenticate() error = %v; want nil", err)
		}
		sessionTestRequireSessionUnchanged(t, "恢复认证", env.session(creds.SessionID), before)
	})

	t.Run("[BR-07/AC-17] 已吊销会话不因重新确认在职而复活", func(t *testing.T) {
		if err := env.service.Logout(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("Logout() error = %v; want nil", err)
		}
		revoked := env.session(creds.SessionID)
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		sessionTestRequireCode(t, "恢复后已吊销", err, pb.ErrorCode_INVALID_CREDENTIAL)
		sessionTestRequireSessionUnchanged(t, "已吊销会话", env.session(creds.SessionID), revoked)
	})
}

// Test_Authenticate_RejectsDisabledRevokedAndChangedGeneration 覆盖禁用、代次变化、吊销和未知凭证拒绝。
func Test_Authenticate_RejectsDisabledRevokedAndChangedGeneration(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-09/AC-23] 人工禁用或资格停用返回 ACCOUNT_DISABLED 且不改会话", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.ManuallyDisabled = true })
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
		sessionTestRequireCode(t, "人工禁用", err, pb.ErrorCode_ACCOUNT_DISABLED)
		sessionTestRequireSessionUnchanged(t, "人工禁用", env.session(creds.SessionID), before)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.ManuallyDisabled = false
			updated.QualificationState = pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED
		})
		_, err = env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
		sessionTestRequireCode(t, "资格停用", err, pb.ErrorCode_ACCOUNT_DISABLED)
		sessionTestRequireSessionUnchanged(t, "资格停用", env.session(creds.SessionID), before)

		env.clock.Advance(_SESSION_ACCESS_WINDOW + time.Second)
		_, err = env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
		sessionTestRequireCode(t, "禁用后 Access 过期也不得报 TOKEN_EXPIRED", err, pb.ErrorCode_ACCOUNT_DISABLED)
	})

	t.Run("[BR-09/AC-23] 账号撤销代次变化使旧会话失效", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		account.AccountGeneration = 1
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.AccountGeneration = 2 })
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
		sessionTestRequireCode(t, "账号代次失效", err, pb.ErrorCode_INVALID_CREDENTIAL)
		sessionTestRequireSessionUnchanged(t, "账号代次失效", env.session(creds.SessionID), before)
	})

	t.Run("[BR-09/AC-27] 已吊销会话拒绝认证且保持吊销事实", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		if err := env.service.Logout(context.Background(), creds.AccessToken, env.currentFence()); err != nil {
			t.Fatalf("Logout() error = %v; want nil", err)
		}
		revoked := env.session(creds.SessionID)
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence())
		sessionTestRequireCode(t, "已吊销认证", err, pb.ErrorCode_INVALID_CREDENTIAL)
		sessionTestRequireSessionUnchanged(t, "吊销后认证", env.session(creds.SessionID), revoked)
	})

	t.Run("[BR-09/AC-23] 不存在的访问凭证返回 INVALID_CREDENTIAL", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		env.seedAccount(sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now))
		_, err := env.service.Authenticate(
			context.Background(),
			strings.Repeat("x", 43),
			env.currentFence(),
		)
		sessionTestRequireCode(t, "未知访问凭证", err, pb.ErrorCode_INVALID_CREDENTIAL)
	})
}

// Test_Authenticate_SecurityGenerationAndFence 覆盖缺失、错配栅栏和旧安全代次会话拒绝。
func Test_Authenticate_SecurityGenerationAndFence(t *testing.T) {
	now := sessionTestNow()
	setup := func(t *testing.T) (*sessionTestEnv, SessionCredentials) {
		t.Helper()
		env := newSessionTestEnv(t, now)
		env.seedSecurityState(2, 0)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		return env, env.loginSuccess(env.declaration(sessionTestLoginResultID))
	}

	t.Run("[BR-19/AC-50] 缺少或错配栅栏一律 SECURITY_UNAVAILABLE 且无副作用", func(t *testing.T) {
		env, creds := setup(t)
		before := env.session(creds.SessionID)
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, nil)
		sessionTestRequireCode(t, "缺少栅栏", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		_, err = env.service.Authenticate(
			context.Background(), creds.AccessToken,
			env.fence(1),
		)
		sessionTestRequireCode(t, "旧代次栅栏", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		_, err = env.service.Authenticate(
			context.Background(), creds.AccessToken,
			&SecurityFence{tenantKey: sessionTestOtherTenant, generation: 2},
		)
		sessionTestRequireCode(t, "跨租户栅栏", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		sessionTestRequireSessionUnchanged(t, "栅栏拒绝", env.session(creds.SessionID), before)
	})

	t.Run("[BR-19/AC-51] 安全代次推进后旧会话不能跨代使用", func(t *testing.T) {
		env, creds := setup(t)
		before := env.session(creds.SessionID)
		env.seedSecurityState(3, 0)
		_, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.fence(3))
		sessionTestRequireCode(t, "旧安全代次会话", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		_, err = env.service.Authenticate(context.Background(), creds.AccessToken, env.fence(2))
		sessionTestRequireCode(t, "旧安全代次栅栏", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		sessionTestRequireSessionUnchanged(t, "安全代次推进", env.session(creds.SessionID), before)
	})
}

// Test_Authenticate_SuperAdminPrivilegeGenerationAndRefresh 覆盖超管资格暂挂恢复及新代次只对新会话生效。
func Test_Authenticate_SuperAdminPrivilegeGenerationAndRefresh(t *testing.T) {
	now := sessionTestNow()
	env := newSessionTestEnv(t, now)
	account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
	account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
	account.SuperAdminGeneration = 2
	env.seedAccount(account)
	env.allowLogin(account)
	creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
	fence := env.currentFence()

	t.Run("[BR-08/AC-19] 原本具备超管资格的会话在暂不可查后重新确认可恢复特权", func(t *testing.T) {
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
		})
		got, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		if err != nil {
			t.Fatalf("暂不可查 Authenticate() error = %v; want nil", err)
		}
		if got.HasSuperAdminPrivilege {
			t.Error("超管资格暂不可查时 HasSuperAdminPrivilege = true; want false")
		}
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		})
		got, err = env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		if err != nil {
			t.Fatalf("重新确认 Authenticate() error = %v; want nil", err)
		}
		if !got.HasSuperAdminPrivilege {
			t.Error("重新确认后原会话 HasSuperAdminPrivilege = false; want true")
		}
	})

	t.Run("[BR-08/AC-21] 新授予或重新授予后旧会话及刷新不升权，新登录才使用新代次", func(t *testing.T) {
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
			updated.SuperAdminGeneration = 3
		})
		got, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		if err != nil {
			t.Fatalf("旧会话 Authenticate() error = %v; want nil", err)
		}
		if got.HasSuperAdminPrivilege {
			t.Error("超管代次已变时旧会话 HasSuperAdminPrivilege = true; want false")
		}

		env.clock.Advance(time.Minute)
		refreshed, err := env.service.Refresh(
			context.Background(), creds.RefreshToken, "attempt-super-admin", fence,
		)
		if err != nil {
			t.Fatalf("Refresh() error = %v; want nil", err)
		}
		session := env.session(creds.SessionID)
		if session.SuperAdminGeneration != 2 {
			t.Errorf("刷新改变 SuperAdminGeneration = %d; want 2", session.SuperAdminGeneration)
		}
		got, err = env.service.Authenticate(context.Background(), refreshed.AccessToken, fence)
		if err != nil {
			t.Fatalf("刷新后旧超管代次 Authenticate() error = %v; want nil", err)
		}
		if got.HasSuperAdminPrivilege {
			t.Error("刷新使旧会话升权: HasSuperAdminPrivilege = true; want false")
		}

		current := env.account(account.Id)
		env.allowLogin(current)
		newCreds := env.loginSuccess(env.declaration(sessionTestOtherLoginID))
		got, err = env.service.Authenticate(context.Background(), newCreds.AccessToken, fence)
		if err != nil {
			t.Fatalf("新会话 Authenticate() error = %v; want nil", err)
		}
		if !got.HasSuperAdminPrivilege {
			t.Error("新登录会话 HasSuperAdminPrivilege = false; want true")
		}
		if env.session(newCreds.SessionID).SuperAdminGeneration != 3 {
			t.Errorf("新会话 SuperAdminGeneration = %d; want 3",
				env.session(newCreds.SessionID).SuperAdminGeneration)
		}
	})

	t.Run("[BR-08/AC-19] 超管资格暂不可查期间登录的会话在恢复后不获得超管特权", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
		account.SuperAdminGeneration = 2
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))

		session := env.session(creds.SessionID)
		if session.SuperAdminGeneration != 0 {
			t.Errorf("暂不可查期间登录的 SuperAdminGeneration = %d; want 0", session.SuperAdminGeneration)
		}
		fence := env.currentFence()
		got, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		if err != nil {
			t.Fatalf("暂不可查 Authenticate() error = %v; want nil", err)
		}
		if got.HasSuperAdminPrivilege {
			t.Error("暂不可查期间登录的会话 HasSuperAdminPrivilege = true; want false")
		}

		// 历史代次 2 在资格恢复为 ELIGIBLE 时保持不变，但旧会话从未具备特权，不能因此升权。
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		})
		got, err = env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		if err != nil {
			t.Fatalf("恢复后 Authenticate() error = %v; want nil", err)
		}
		if got.HasSuperAdminPrivilege {
			t.Error("暂不可查期间登录的会话在资格恢复后获得超管特权")
		}

		env.allowLogin(env.account(account.Id))
		newCreds := env.loginSuccess(env.declaration(sessionTestOtherLoginID))
		if env.session(newCreds.SessionID).SuperAdminGeneration != 2 {
			t.Errorf("资格明确可用后新登录的 SuperAdminGeneration = %d; want 2",
				env.session(newCreds.SessionID).SuperAdminGeneration)
		}
		got, err = env.service.Authenticate(context.Background(), newCreds.AccessToken, fence)
		if err != nil {
			t.Fatalf("资格明确可用后新会话 Authenticate() error = %v; want nil", err)
		}
		if !got.HasSuperAdminPrivilege {
			t.Error("资格明确可用后新登录会话 HasSuperAdminPrivilege = false; want true")
		}
	})
}

// Test_Refresh_RotatesTokensAndKeepsLimitsAndGenerations 验证成功轮换保留活动、硬上限和代次并写入双证明。
func Test_Refresh_RotatesTokensAndKeepsLimitsAndGenerations(t *testing.T) {
	t.Run("[BR-10/AC-28] 有效刷新轮换双凭证且不改首次登录、活动、硬上限和代次", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		env.seedSecurityState(1, 0)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		account.AccountGeneration = 4
		account.SuperAdminGeneration = 3
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.fence(1)
		env.clock.Advance(5 * time.Minute)
		rotatedAt := env.clock.Now()

		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-1", fence)
		if err != nil {
			t.Fatalf("Refresh() error = %v; want nil", err)
		}
		sessionTestRequireString(t, "TenantKey", got.TenantKey, env.tenant)
		sessionTestRequireString(t, "AccountID", got.AccountID, account.Id)
		sessionTestRequireString(t, "SessionID", got.SessionID, first.SessionID)
		sessionTestRequireString(t, "RefreshAttemptID", got.RefreshAttemptID, "attempt-1")
		sessionTestRequireToken(t, "AccessToken", got.AccessToken)
		sessionTestRequireToken(t, "RefreshToken", got.RefreshToken)
		if got.AccessToken == first.AccessToken || got.RefreshToken == first.RefreshToken ||
			got.AccessToken == got.RefreshToken {
			t.Error("轮换后的双凭证必须与原凭证及彼此不同")
		}
		sessionTestRequireTime(t, "AccessTokenExpiresAt", got.AccessTokenExpiresAt, rotatedAt.Add(_SESSION_ACCESS_WINDOW))
		sessionTestRequireTime(t, "LastQualifiedActivityAt", got.LastQualifiedActivityAt, now)
		sessionTestRequireTime(t, "AbsoluteExpiresAt", got.AbsoluteExpiresAt, now.Add(_SESSION_ABSOLUTE_LIMIT))

		session := env.session(first.SessionID)
		sessionTestRequireTimeMicro(t, "FirstLoginAt", session.FirstLoginAt, now)
		sessionTestRequireTimeMicro(t, "LastQualifiedActivityAt", session.LastQualifiedActivityAt, now)
		sessionTestRequireTimeMicro(t, "AbsoluteExpiresAt", session.AbsoluteExpiresAt, now.Add(_SESSION_ABSOLUTE_LIMIT))
		sessionTestRequireTimeMicro(t, "AccessExpiresAt", session.AccessExpiresAt, rotatedAt.Add(_SESSION_ACCESS_WINDOW))
		sessionTestRequireTimeMicro(t, "RefreshRotatedAt", session.RefreshRotatedAt, rotatedAt)
		sessionTestRequireTimeMicro(t, "UpdatedAt", session.UpdatedAt, rotatedAt)
		if session.AccountGeneration != 4 || session.SuperAdminGeneration != 3 ||
			session.SecurityGeneration != 1 || session.RevokedAt != 0 {
			t.Errorf("轮换改了代次或吊销状态: %d/%d/%d/%d",
				session.AccountGeneration, session.SuperAdminGeneration,
				session.SecurityGeneration, session.RevokedAt)
		}
		if string(session.CurrentAccessDigest) != string(sessionTokenDigest(got.AccessToken)) ||
			string(session.CurrentRefreshDigest) != string(sessionTokenDigest(got.RefreshToken)) {
			t.Error("轮换后的会话摘要未匹配新双凭证")
		}

		history := env.historyByDigest(sessionTokenDigest(first.RefreshToken))
		if history.SessionId != first.SessionID || history.SupersededByAttemptId != "attempt-1" {
			t.Errorf("历史证明 = session:%q attempt:%q; want %q/attempt-1",
				history.SessionId, history.SupersededByAttemptId, first.SessionID)
		}
		sessionTestRequireTimeMicro(t, "SupersededAt", history.SupersededAt, rotatedAt)

		retries := env.retriesForSession(first.SessionID)
		if len(retries) != 1 {
			t.Fatalf("重试材料数 = %d; want 1", len(retries))
		}
		retry := retries[0]
		if retry.RefreshAttemptId != "attempt-1" ||
			string(retry.SourceRefreshDigest) != string(sessionTokenDigest(first.RefreshToken)) ||
			retry.ProtectionKeyId != sessionTestProtectionKeyID {
			t.Errorf("重试材料字段不符合: %v", retry)
		}
		sessionTestRequireTimeMicro(t, "LogicalExpiresAt", retry.LogicalExpiresAt, rotatedAt.Add(_SESSION_REFRESH_RETRY_WINDOW))
		sessionTestRequireTimeMicro(t, "CreatedAt", retry.CreatedAt, rotatedAt)
		if len(retry.ProtectedResult) == 0 {
			t.Error("ProtectedResult 为空")
		}
		if bytes.Contains(retry.ProtectedResult, []byte(got.AccessToken)) ||
			bytes.Contains(retry.ProtectedResult, []byte(got.RefreshToken)) {
			t.Error("ProtectedResult 含 Token 明文")
		}
		if !bytes.Contains(env.protector.lastPlain, []byte(got.AccessToken)) ||
			!bytes.Contains(env.protector.lastPlain, []byte(got.RefreshToken)) {
			t.Error("保护依赖未收到待封装的同次双 Token 结果")
		}
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)

		_, err = env.service.Authenticate(context.Background(), first.AccessToken, fence)
		sessionTestRequireCode(t, "旧 Access Token", err, pb.ErrorCode_INVALID_CREDENTIAL)
		if _, err := env.service.Authenticate(context.Background(), got.AccessToken, fence); err != nil {
			t.Fatalf("新 Access Token Authenticate() error = %v; want nil", err)
		}
	})
}

func sessionTestRotated(
	t *testing.T,
	now time.Time,
) (*sessionTestEnv, SessionCredentials, SessionCredentials, *SecurityFence, *pb.AdminSessionModel) {
	t.Helper()
	env := newSessionTestEnv(t, now)
	account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
	env.seedAccount(account)
	env.allowLogin(account)
	first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
	fence := env.currentFence()
	env.clock.Advance(5 * time.Minute)
	second, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
	if err != nil {
		t.Fatalf("初始 Refresh() error = %v; want nil", err)
	}
	return env, first, second, fence, env.session(first.SessionID)
}

// Test_Refresh_SameAttemptRetryWithinWindowAndBoundary 覆盖同尝试取回与 3 秒逻辑过期边界。
func Test_Refresh_SameAttemptRetryWithinWindowAndBoundary(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-10/AC-28] 窗口到期前 1 微秒同尝试取回同一对凭证且不再轮换", func(t *testing.T) {
		env, first, second, fence, rotatedSession := sessionTestRotated(t, now)
		env.clock.Advance(_SESSION_REFRESH_RETRY_WINDOW - time.Microsecond)

		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		if err != nil {
			t.Fatalf("重试 Refresh() error = %v; want nil", err)
		}
		if got != second {
			t.Errorf("同尝试取回结果 = %+v; want %+v", got, second)
		}
		sessionTestRequireSessionUnchanged(t, "重试后", env.session(first.SessionID), rotatedSession)
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
	})

	t.Run("[BR-10/AC-30] 恰满 3 秒逻辑过期立即不可读并吊销对应会话", func(t *testing.T) {
		env, first, _, fence, _ := sessionTestRotated(t, now)
		env.clock.Advance(_SESSION_REFRESH_RETRY_WINDOW)
		attemptedAt := env.clock.Now()

		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		sessionTestRequireCode(t, "恰满窗口", err, pb.ErrorCode_REFRESH_REUSED)
		if got != (SessionCredentials{}) {
			t.Errorf("重用拒绝仍返回凭证: %+v; want 零值", got)
		}
		session := env.session(first.SessionID)
		sessionTestRequireTimeMicro(t, "RevokedAt", session.RevokedAt, attemptedAt)
		sessionTestRequireString(t, "RevokeReason", session.RevokeReason, _SESSION_REVOKE_REASON_REFRESH_REUSE)
		sessionTestRequireTimeMicro(t, "UpdatedAt", session.UpdatedAt, attemptedAt)
		alerts := env.alerts.list()
		if len(alerts) != 1 || alerts[0].Kind != SessionAlertRefreshReuse ||
			alerts[0].SessionID != first.SessionID ||
			!alerts[0].OccurredAt.Equal(attemptedAt) {
			t.Errorf("重用安全告警 = %+v; want 一条 %s 告警", alerts, SessionAlertRefreshReuse)
		}
	})

	t.Run("[BR-10/AC-30] 超过 3 秒窗口后旧凭证重用吊销对应会话", func(t *testing.T) {
		env, first, _, fence, _ := sessionTestRotated(t, now)
		env.clock.Advance(_SESSION_REFRESH_RETRY_WINDOW + time.Microsecond)
		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		sessionTestRequireCode(t, "超过窗口", err, pb.ErrorCode_REFRESH_REUSED)
		if got != (SessionCredentials{}) {
			t.Errorf("重用拒绝仍返回凭证: %+v; want 零值", got)
		}
		if env.session(first.SessionID).RevokedAt == 0 {
			t.Error("超过窗口重用未吊销对应会话")
		}
	})
}

// Test_Refresh_WindowCompetingAttemptRejectedWithoutRevocation 覆盖窗口内不同尝试拒绝且不吊销。
func Test_Refresh_WindowCompetingAttemptRejectedWithoutRevocation(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-10/AC-29] 窗口内旧凭证不同尝试 ID 只拒绝记告警不吊销不轮换", func(t *testing.T) {
		env, first, second, fence, rotatedSession := sessionTestRotated(t, now)
		env.clock.Advance(time.Second)
		attemptedAt := env.clock.Now()

		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-competing", fence)
		sessionTestRequireCode(t, "竞争尝试", err, pb.ErrorCode_REFRESH_RETRY_REJECTED)
		if got != (SessionCredentials{}) {
			t.Errorf("竞争拒绝仍返回凭证: %+v; want 零值", got)
		}
		sessionTestRequireSessionUnchanged(t, "竞争拒绝", env.session(first.SessionID), rotatedSession)
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
		alerts := env.alerts.list()
		if len(alerts) != 1 || alerts[0].Kind != SessionAlertRefreshRetryConflict ||
			alerts[0].SessionID != first.SessionID ||
			alerts[0].RefreshAttemptID != "attempt-competing" ||
			!alerts[0].OccurredAt.Equal(attemptedAt) {
			t.Errorf("竞争安全告警 = %+v; want 一条 %s 告警", alerts, SessionAlertRefreshRetryConflict)
		}
		if _, err := env.service.Authenticate(context.Background(), second.AccessToken, fence); err != nil {
			t.Fatalf("竞争拒绝后当前 Access Token 不可用: %v", err)
		}
	})

	t.Run("[BR-10/AC-29] 当前凭证复用已用尝试 ID 只拒绝不轮换不吊销", func(t *testing.T) {
		env, first, second, fence, rotatedSession := sessionTestRotated(t, now)
		env.clock.Advance(time.Second)
		got, err := env.service.Refresh(context.Background(), second.RefreshToken, "attempt-retry", fence)
		sessionTestRequireCode(t, "尝试 ID 已用", err, pb.ErrorCode_REFRESH_RETRY_REJECTED)
		if got != (SessionCredentials{}) {
			t.Errorf("重复尝试 ID 仍返回凭证: %+v; want 零值", got)
		}
		sessionTestRequireSessionUnchanged(t, "重复尝试 ID", env.session(first.SessionID), rotatedSession)
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
	})
}

// Test_Refresh_ConcurrentSameAndCompetingAttempts 用真实 goroutine 与通道屏障验证并发刷新只轮换一次。
func Test_Refresh_ConcurrentSameAndCompetingAttempts(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-10/AC-28] 并发同尝试刷新只轮换一次且两请求取回同一结果", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.currentFence()
		arrived := make(chan struct{}, 2)
		release := make(chan struct{})
		env.fake.beforeLock = func() {
			arrived <- struct{}{}
			<-release
		}

		results := make([]SessionCredentials, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for index := 0; index < 2; index++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				results[index], errs[index] = env.service.Refresh(
					context.Background(), first.RefreshToken, "attempt-concurrent-same", fence,
				)
			}(index)
		}
		timedOut := false
		for count := 0; count < 2; count++ {
			select {
			case <-arrived:
			case <-time.After(2 * time.Second):
				timedOut = true
			}
			if timedOut {
				break
			}
		}
		close(release)
		wg.Wait()
		if timedOut {
			t.Fatal("并发同尝试刷新未同时到达租户写锁屏障")
		}
		for index, err := range errs {
			if err != nil {
				t.Fatalf("并发同尝试刷新[%d] error = %v; want nil", index, err)
			}
		}
		if results[0] != results[1] {
			t.Errorf("并发同尝试结果不一致: [0]=%+v [1]=%+v", results[0], results[1])
		}
		if results[0].RefreshAttemptID != "attempt-concurrent-same" {
			t.Errorf("RefreshAttemptID = %q; want attempt-concurrent-same", results[0].RefreshAttemptID)
		}
		session := env.session(first.SessionID)
		if session.RefreshRotatedAt != now.UnixMicro() {
			t.Errorf("RefreshRotatedAt = %d; want %d", session.RefreshRotatedAt, now.UnixMicro())
		}
		if string(session.CurrentAccessDigest) != string(sessionTokenDigest(results[0].AccessToken)) ||
			string(session.CurrentRefreshDigest) != string(sessionTokenDigest(results[0].RefreshToken)) {
			t.Error("并发同尝试后的会话摘要不匹配返回凭证")
		}
		if session.RevokedAt != 0 {
			t.Errorf("并发同尝试触发了吊销: revoked_at=%d", session.RevokedAt)
		}
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
		if env.protector.sealCalls != 1 {
			t.Errorf("并发同尝试保护封装次数 = %d; want 1", env.protector.sealCalls)
		}
		if alerts := env.alerts.list(); len(alerts) != 0 {
			t.Errorf("并发同尝试产生安全告警: %+v; want 无告警", alerts)
		}
	})

	t.Run("[BR-10/AC-29] 并发不同尝试仅一方轮换另一方拒绝且不吊销", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.currentFence()
		before := env.session(first.SessionID)
		attempts := []string{"attempt-concurrent-a", "attempt-concurrent-b"}
		arrived := make(chan struct{}, 2)
		release := make(chan struct{})
		env.fake.beforeLock = func() {
			arrived <- struct{}{}
			<-release
		}

		results := make([]SessionCredentials, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for index := 0; index < 2; index++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				results[index], errs[index] = env.service.Refresh(
					context.Background(), first.RefreshToken, attempts[index], fence,
				)
			}(index)
		}
		timedOut := false
		for count := 0; count < 2; count++ {
			select {
			case <-arrived:
			case <-time.After(2 * time.Second):
				timedOut = true
			}
			if timedOut {
				break
			}
		}
		close(release)
		wg.Wait()
		if timedOut {
			t.Fatal("并发不同尝试刷新未同时到达租户写锁屏障")
		}

		successes, rejected := 0, 0
		var winner SessionCredentials
		loserAttempt := ""
		for index, err := range errs {
			if err == nil {
				successes++
				winner = results[index]
				continue
			}
			if sessionTestCode(err) == pb.ErrorCode_REFRESH_RETRY_REJECTED {
				rejected++
				loserAttempt = attempts[index]
			}
		}
		if successes != 1 || rejected != 1 {
			t.Fatalf("并发不同尝试结果 = 成功:%d 竞争拒绝:%d; want 1/1; errs=%v results=%v",
				successes, rejected, errs, results)
		}
		session := env.session(first.SessionID)
		if session.RevokedAt != 0 {
			t.Errorf("并发竞争错误吊销会话: revoked_at=%d", session.RevokedAt)
		}
		if session.LastQualifiedActivityAt != before.LastQualifiedActivityAt ||
			session.AbsoluteExpiresAt != before.AbsoluteExpiresAt ||
			session.AccountGeneration != before.AccountGeneration ||
			session.SuperAdminGeneration != before.SuperAdminGeneration ||
			session.SecurityGeneration != before.SecurityGeneration {
			t.Error("并发竞争改变了活动、硬上限或代次")
		}
		if string(session.CurrentAccessDigest) != string(sessionTokenDigest(winner.AccessToken)) ||
			string(session.CurrentRefreshDigest) != string(sessionTokenDigest(winner.RefreshToken)) {
			t.Error("并发竞争后的会话摘要不匹配唯一胜者凭证")
		}
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
		if env.protector.sealCalls != 1 {
			t.Errorf("并发竞争保护封装次数 = %d; want 1", env.protector.sealCalls)
		}
		alerts := env.alerts.list()
		if len(alerts) != 1 || alerts[0].Kind != SessionAlertRefreshRetryConflict ||
			alerts[0].SessionID != first.SessionID ||
			alerts[0].RefreshAttemptID != loserAttempt ||
			!alerts[0].OccurredAt.Equal(now) {
			t.Errorf("并发竞争安全告警 = %+v; want 拒绝方 %q 的一条冲突告警", alerts, loserAttempt)
		}
	})
}

// Test_Refresh_ReuseRevokesOnlyCorrespondingSession 验证窗口外旧凭证重用只吊销对应会话。
func Test_Refresh_ReuseRevokesOnlyCorrespondingSession(t *testing.T) {
	t.Run("[BR-10/AC-30] 旧 Refresh 重用只吊销所属会话，同账号其他会话不受影响", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		second := env.loginSuccess(env.declaration(sessionTestOtherLoginID))
		fence := env.currentFence()
		sessionB := env.session(second.SessionID)

		env.clock.Advance(5 * time.Minute)
		rotated, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-A", fence)
		if err != nil {
			t.Fatalf("会话 A Refresh() error = %v; want nil", err)
		}
		env.clock.Advance(4 * time.Second)
		_, err = env.service.Refresh(context.Background(), first.RefreshToken, "attempt-A-reuse", fence)
		sessionTestRequireCode(t, "旧 Refresh 重用", err, pb.ErrorCode_REFRESH_REUSED)

		revokedA := env.session(first.SessionID)
		if revokedA.RevokedAt == 0 ||
			revokedA.RevokeReason != _SESSION_REVOKE_REASON_REFRESH_REUSE {
			t.Errorf("会话 A 未按重用吊销: %+v", revokedA)
		}
		sessionTestRequireSessionUnchanged(t, "会话 B", env.session(second.SessionID), sessionB)

		_, err = env.service.Refresh(context.Background(), rotated.RefreshToken, "attempt-A-after", fence)
		sessionTestRequireCode(t, "已吊销会话当前 Refresh", err, pb.ErrorCode_INVALID_CREDENTIAL)
		if _, err := env.service.Authenticate(context.Background(), rotated.AccessToken, fence); sessionTestCode(err) != pb.ErrorCode_INVALID_CREDENTIAL {
			t.Errorf("已吊销会话 A 的 Access 应拒绝 INVALID_CREDENTIAL, got err=%v", err)
		}
		if _, err := env.service.Authenticate(context.Background(), second.AccessToken, fence); err != nil {
			t.Fatalf("会话 B Authenticate() error = %v; want nil", err)
		}
		refreshedB, err := env.service.Refresh(context.Background(), second.RefreshToken, "attempt-B", fence)
		if err != nil {
			t.Fatalf("会话 B Refresh() error = %v; want nil", err)
		}
		sessionTestRequireString(t, "会话 B SessionID", refreshedB.SessionID, second.SessionID)
		if env.session(second.SessionID).RevokedAt != 0 {
			t.Error("会话 B 被连带吊销")
		}
		reuseAlerts := 0
		for _, alert := range env.alerts.list() {
			if alert.Kind == SessionAlertRefreshReuse && alert.SessionID == first.SessionID {
				reuseAlerts++
			}
		}
		if reuseAlerts != 1 {
			t.Errorf("会话 A 重用告警数 = %d; want 1", reuseAlerts)
		}
	})
}

// Test_Refresh_QualificationStalenessAndRecovery 覆盖资格到龄暂拒、恢复和重试时的重验。
func Test_Refresh_QualificationStalenessAndRecovery(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-07/AC-16] 资格到龄恰满 15 分钟拒绝刷新且不轮换不吊销不更新活动", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		fence := env.currentFence()
		env.clock.Advance(_SESSION_QUALIFICATION_FRESHNESS)

		got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-stale", fence)
		sessionTestRequireCode(t, "资格到龄刷新", err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		if got != (SessionCredentials{}) {
			t.Errorf("资格暂拒仍返回凭证: %+v; want 零值", got)
		}
		sessionTestRequireSessionUnchanged(t, "资格暂拒", env.session(creds.SessionID), before)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		if _, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-stale", fence); err != nil {
			t.Fatalf("恢复在职确认后 Refresh() error = %v; want nil", err)
		}
		if env.session(creds.SessionID).RefreshRotatedAt == 0 {
			t.Error("恢复后刷新未轮换")
		}
	})

	t.Run("[BR-07/AC-17] 同尝试重试也重验资格，恢复后取回同一结果", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.currentFence()
		env.clock.Advance(time.Minute)
		second, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		if err != nil {
			t.Fatalf("初始 Refresh() error = %v; want nil", err)
		}
		rotatedAt := env.clock.Now()
		rotated := env.session(first.SessionID)
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = rotatedAt.Add(-_SESSION_QUALIFICATION_FRESHNESS).UnixMicro()
		})
		env.clock.Advance(time.Microsecond)

		_, err = env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		sessionTestRequireCode(t, "重试资格到龄", err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		sessionTestRequireSessionUnchanged(t, "重试资格暂拒", env.session(first.SessionID), rotated)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		if err != nil {
			t.Fatalf("恢复后重试 Refresh() error = %v; want nil", err)
		}
		if got != second {
			t.Errorf("恢复后同尝试结果 = %+v; want %+v", got, second)
		}
		sessionTestRequireSessionUnchanged(t, "恢复后重试", env.session(first.SessionID), rotated)
	})

	t.Run("[BR-07/AC-17] 重试前会话已吊销不会返回旧凭证", func(t *testing.T) {
		env, first, second, fence, _ := sessionTestRotated(t, now)
		if err := env.service.Logout(context.Background(), second.AccessToken, fence); err != nil {
			t.Fatalf("Logout() error = %v; want nil", err)
		}
		revoked := env.session(first.SessionID)
		env.clock.Advance(time.Second)
		_, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		sessionTestRequireCode(t, "吊销后重试", err, pb.ErrorCode_INVALID_CREDENTIAL)
		sessionTestRequireSessionUnchanged(t, "吊销后重试", env.session(first.SessionID), revoked)
	})
}

// Test_Refresh_IdleAndAbsoluteHardLimits 覆盖刷新时的闲置、绝对上限前后和相等边界。
func Test_Refresh_IdleAndAbsoluteHardLimits(t *testing.T) {
	now := sessionTestNow()
	idleCases := []struct {
		name        string
		offset      time.Duration
		wantSuccess bool
	}{
		{
			name:        "[BR-09/AC-24] 闲置上限前 1 微秒刷新仍可轮换",
			offset:      _SESSION_IDLE_LIMIT - time.Microsecond,
			wantSuccess: true,
		},
		{
			name:        "[BR-09/AC-24] 距合格操作恰满 24 小时刷新拒绝",
			offset:      _SESSION_IDLE_LIMIT,
			wantSuccess: false,
		},
		{
			name:        "[BR-09/AC-24] 超过 24 小时刷新拒绝",
			offset:      _SESSION_IDLE_LIMIT + time.Microsecond,
			wantSuccess: false,
		},
	}
	for _, tc := range idleCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
			before := env.session(creds.SessionID)
			fence := env.currentFence()
			env.clock.Set(now.Add(tc.offset))
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.LastVerifiedAt = env.clock.Now().UnixMicro()
			})
			got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-idle", fence)
			if tc.wantSuccess {
				if err != nil {
					t.Fatalf("Refresh() error = %v; want nil", err)
				}
				session := env.session(creds.SessionID)
				if session.RevokedAt != 0 || session.RefreshRotatedAt != env.clock.Now().UnixMicro() {
					t.Errorf("边界前刷新状态不符: revoked=%d rotated=%d", session.RevokedAt, session.RefreshRotatedAt)
				}
				if session.LastQualifiedActivityAt != before.LastQualifiedActivityAt {
					t.Error("刷新改变了活动时间")
				}
				sessionTestRequireToken(t, "AccessToken", got.AccessToken)
				sessionTestRequireCounts(t, env, 1, 1, 1, 1)
				return
			}
			sessionTestRequireCode(t, "Refresh", err, pb.ErrorCode_INVALID_CREDENTIAL)
			if got != (SessionCredentials{}) {
				t.Errorf("闲置拒绝仍返回凭证: %+v; want 零值", got)
			}
			sessionTestRequireSessionUnchanged(t, "闲置拒绝", env.session(creds.SessionID), before)
			sessionTestRequireCounts(t, env, 1, 1, 0, 0)
		})
	}

	absoluteCases := []struct {
		name        string
		offset      time.Duration
		wantSuccess bool
	}{
		{
			name:        "[BR-09/AC-25] 绝对上限前 1 微秒刷新仍可轮换且不延长上限",
			offset:      _SESSION_ABSOLUTE_LIMIT - time.Microsecond,
			wantSuccess: true,
		},
		{
			name:        "[BR-09/AC-25] 首次登录恰满 7 天刷新拒绝",
			offset:      _SESSION_ABSOLUTE_LIMIT,
			wantSuccess: false,
		},
		{
			name:        "[BR-09/AC-25] 超过 7 天刷新拒绝",
			offset:      _SESSION_ABSOLUTE_LIMIT + time.Microsecond,
			wantSuccess: false,
		},
	}
	for _, tc := range absoluteCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
			fence := env.currentFence()
			for step := 1; step <= 13; step++ {
				env.clock.Advance(12 * time.Hour)
				env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
					updated.LastVerifiedAt = env.clock.Now().UnixMicro()
				})
				if result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
					SessionID: creds.SessionID,
					Fence:     fence,
					Purpose:   ActivityPurposeInteractive,
					Succeeded: true,
				}); err != nil || !result.Recorded {
					t.Fatalf("保持活跃第 %d 次 RecordActivity() = %+v, %v", step, result, err)
				}
			}
			before := env.session(creds.SessionID)
			env.clock.Set(now.Add(tc.offset))
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.LastVerifiedAt = env.clock.Now().UnixMicro()
			})
			got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-absolute", fence)
			if tc.wantSuccess {
				if err != nil {
					t.Fatalf("Refresh() error = %v; want nil", err)
				}
				session := env.session(creds.SessionID)
				if session.AbsoluteExpiresAt != before.AbsoluteExpiresAt {
					t.Errorf("刷新改变了绝对上限: got=%d want=%d", session.AbsoluteExpiresAt, before.AbsoluteExpiresAt)
				}
				if session.LastQualifiedActivityAt != before.LastQualifiedActivityAt {
					t.Error("刷新改变了活动时间")
				}
				sessionTestRequireToken(t, "AccessToken", got.AccessToken)
				return
			}
			sessionTestRequireCode(t, "Refresh", err, pb.ErrorCode_INVALID_CREDENTIAL)
			if got != (SessionCredentials{}) {
				t.Errorf("绝对上限拒绝仍返回凭证: %+v; want 零值", got)
			}
			sessionTestRequireSessionUnchanged(t, "绝对上限拒绝", env.session(creds.SessionID), before)
			sessionTestRequireCounts(t, env, 1, 1, 0, 0)
		})
	}
}

// Test_Refresh_RejectsRevokedDisabledChangedGenerationAndSecurity 覆盖刷新对吊销、禁用、代次与安全门的拒绝。
func Test_Refresh_RejectsRevokedDisabledChangedGenerationAndSecurity(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-09/AC-27] 已吊销会话不能刷新且原因不覆盖", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		if err := env.service.Logout(context.Background(), creds.AccessToken, env.currentFence()); err != nil {
			t.Fatalf("Logout() error = %v; want nil", err)
		}
		revoked := env.session(creds.SessionID)
		got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-revoked", env.currentFence())
		sessionTestRequireCode(t, "Refresh", err, pb.ErrorCode_INVALID_CREDENTIAL)
		if got != (SessionCredentials{}) {
			t.Errorf("吊销会话刷新仍返回凭证: %+v", got)
		}
		sessionTestRequireSessionUnchanged(t, "吊销会话刷新", env.session(creds.SessionID), revoked)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})

	t.Run("[BR-09/AC-23] 账号被禁用时刷新返回 ACCOUNT_DISABLED 且不轮换", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.ManuallyDisabled = true })
		got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-disabled", env.currentFence())
		sessionTestRequireCode(t, "Refresh", err, pb.ErrorCode_ACCOUNT_DISABLED)
		if got != (SessionCredentials{}) {
			t.Errorf("禁用账号刷新仍返回凭证: %+v", got)
		}
		sessionTestRequireSessionUnchanged(t, "禁用账号刷新", env.session(creds.SessionID), before)
	})

	t.Run("[BR-09/AC-24] 账号撤销代次变化后刷新拒绝", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		account.AccountGeneration = 1
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.AccountGeneration = 2 })
		_, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-gen", env.currentFence())
		sessionTestRequireCode(t, "Refresh", err, pb.ErrorCode_INVALID_CREDENTIAL)
		sessionTestRequireSessionUnchanged(t, "账号代次变化", env.session(creds.SessionID), before)
	})

	t.Run("[BR-19/AC-51] 安全代次推进或缺少当前栅栏时刷新拒绝", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		env.seedSecurityState(1, 0)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)

		got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-old-fence", env.fence(0))
		sessionTestRequireCode(t, "旧栅栏", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if got != (SessionCredentials{}) {
			t.Errorf("旧栅栏仍返回凭证: %+v", got)
		}

		env.seedSecurityState(2, 0)
		_, err = env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-old-session", env.fence(2))
		sessionTestRequireCode(t, "旧会话安全代次", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		_, err = env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-nil-fence", nil)
		sessionTestRequireCode(t, "缺少栅栏", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		sessionTestRequireSessionUnchanged(t, "安全代次拒绝", env.session(creds.SessionID), before)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})
}

// Test_Refresh_InvalidInputsAndProtectionFailures 覆盖刷新输入校验与保护依赖失败的原子性。
func Test_Refresh_InvalidInputsAndProtectionFailures(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-10/AC-29] 无效 Refresh Token 与尝试 ID 在写入前拒绝", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		fence := env.currentFence()

		_, err := env.service.Refresh(context.Background(), "not-a-token", "attempt", fence)
		sessionTestRequireCode(t, "非法 Refresh Token", err, pb.ErrorCode_INVALID_CREDENTIAL)
		_, err = env.service.Refresh(context.Background(), creds.RefreshToken, "  ", fence)
		sessionTestRequireCode(t, "空白尝试 ID", err, pb.ErrorCode_INVALID_REQUEST)
		_, err = env.service.Refresh(
			context.Background(), creds.RefreshToken,
			strings.Repeat("c", _SESSION_MAX_IDENTIFIER_LENGTH+1), fence,
		)
		sessionTestRequireCode(t, "超长尝试 ID", err, pb.ErrorCode_INVALID_REQUEST)
		sessionTestRequireSessionUnchanged(t, "无效输入", env.session(creds.SessionID), before)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)
	})

	t.Run("[BR-10/AC-29] 格式合法但未知的随机 Refresh 凭证不误判重用、不告警方会话不变", func(t *testing.T) {
		env, first, second, fence, rotated := sessionTestRotated(t, now)
		unknown, err := env.tokens.Next()
		if err != nil {
			t.Fatalf("生成未知随机 Refresh 凭证失败: %v", err)
		}
		if !validSessionToken(unknown) {
			t.Fatalf("测试凭证格式不合法: %q", unknown)
		}

		got, err := env.service.Refresh(context.Background(), unknown, "attempt-unknown", fence)
		sessionTestRequireCode(t, "格式合法但未知的 Refresh 凭证", err, pb.ErrorCode_INVALID_CREDENTIAL)
		if got != (SessionCredentials{}) {
			t.Errorf("未知 Refresh 凭证仍返回凭证: %+v; want 零值", got)
		}
		sessionTestRequireSessionUnchanged(t, "未知 Refresh 凭证", env.session(first.SessionID), rotated)
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
		if alerts := env.alerts.list(); len(alerts) != 0 {
			t.Errorf("未知随机 Refresh 凭证产生告警: %+v; want 无告警", alerts)
		}
		if _, err := env.service.Authenticate(context.Background(), second.AccessToken, fence); err != nil {
			t.Fatalf("未知 Refresh 凭证影响现有会话 Authenticate() error = %v; want nil", err)
		}
	})

	t.Run("[BR-10/AC-28] 封装失败不落库不轮换，重试后正常轮换", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		fence := env.currentFence()
		env.protector.mu.Lock()
		env.protector.sealErr = errors.New("密钥服务失败")
		env.protector.mu.Unlock()

		got, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-seal", fence)
		sessionTestRequireCode(t, "封装失败", err, pb.ErrorCode_INTERNAL)
		if got != (SessionCredentials{}) {
			t.Errorf("封装失败仍返回凭证: %+v", got)
		}
		sessionTestRequireSessionUnchanged(t, "封装失败", env.session(creds.SessionID), before)
		sessionTestRequireCounts(t, env, 1, 1, 0, 0)

		env.protector.mu.Lock()
		env.protector.sealErr = nil
		env.protector.mu.Unlock()
		rotated, err := env.service.Refresh(context.Background(), creds.RefreshToken, "attempt-seal", fence)
		if err != nil {
			t.Fatalf("清除封装故障后 Refresh() error = %v; want nil", err)
		}
		sessionTestRequireToken(t, "AccessToken", rotated.AccessToken)
		sessionTestRequireCounts(t, env, 1, 1, 1, 1)
	})

	t.Run("[BR-10/AC-28] 解封失败只拒绝重试且不吊销，恢复后可取回原结果", func(t *testing.T) {
		env, first, second, fence, rotated := sessionTestRotated(t, now)
		env.clock.Advance(time.Second)
		env.protector.mu.Lock()
		env.protector.unsealErr = errors.New("保护密钥不可用")
		env.protector.mu.Unlock()

		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		sessionTestRequireCode(t, "解封失败", err, pb.ErrorCode_REFRESH_RETRY_REJECTED)
		if got != (SessionCredentials{}) {
			t.Errorf("解封失败仍返回凭证: %+v", got)
		}
		sessionTestRequireSessionUnchanged(t, "解封失败", env.session(first.SessionID), rotated)

		env.protector.mu.Lock()
		env.protector.unsealErr = nil
		env.protector.mu.Unlock()
		got, err = env.service.Refresh(context.Background(), first.RefreshToken, "attempt-retry", fence)
		if err != nil {
			t.Fatalf("恢复解封后 Refresh() error = %v; want nil", err)
		}
		if got != second {
			t.Errorf("恢复后同尝试结果 = %+v; want %+v", got, second)
		}
		sessionTestRequireSessionUnchanged(t, "恢复后重试", env.session(first.SessionID), rotated)
	})
}

// Test_Logout_RevokesOnlyCurrentSession 验证退出仅吊销当前会话而其他会话仍可用。
func Test_Logout_RevokesOnlyCurrentSession(t *testing.T) {
	t.Run("[BR-09/AC-27] 退出仅结束当前会话，同账号其他会话仍可认证和刷新", func(t *testing.T) {
		now := sessionTestNow()
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		first := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		second := env.loginSuccess(env.declaration(sessionTestOtherLoginID))
		fence := env.currentFence()
		sessionB := env.session(second.SessionID)
		sessionABefore := env.session(first.SessionID)
		env.clock.Advance(time.Minute)
		logoutAt := env.clock.Now()

		if err := env.service.Logout(context.Background(), first.AccessToken, fence); err != nil {
			t.Fatalf("Logout() error = %v; want nil", err)
		}
		sessionA := env.session(first.SessionID)
		sessionTestRequireTimeMicro(t, "RevokedAt", sessionA.RevokedAt, logoutAt)
		sessionTestRequireString(t, "RevokeReason", sessionA.RevokeReason, _SESSION_REVOKE_REASON_LOGOUT)
		sessionTestRequireTimeMicro(t, "UpdatedAt", sessionA.UpdatedAt, logoutAt)
		if sessionA.LastQualifiedActivityAt != sessionABefore.LastQualifiedActivityAt ||
			sessionA.AccessExpiresAt != sessionABefore.AccessExpiresAt ||
			sessionA.AbsoluteExpiresAt != sessionABefore.AbsoluteExpiresAt {
			t.Error("退出改变了活动时间或期限")
		}
		sessionTestRequireSessionUnchanged(t, "会话 B", env.session(second.SessionID), sessionB)

		_, err := env.service.Authenticate(context.Background(), first.AccessToken, fence)
		sessionTestRequireCode(t, "已退出会话认证", err, pb.ErrorCode_INVALID_CREDENTIAL)
		got, err := env.service.Refresh(context.Background(), first.RefreshToken, "attempt-after-logout", fence)
		sessionTestRequireCode(t, "已退出会话刷新", err, pb.ErrorCode_INVALID_CREDENTIAL)
		if got != (SessionCredentials{}) {
			t.Errorf("已退出会话刷新仍返回凭证: %+v", got)
		}
		if _, err := env.service.Authenticate(context.Background(), second.AccessToken, fence); err != nil {
			t.Fatalf("会话 B Authenticate() error = %v; want nil", err)
		}
		refreshed, err := env.service.Refresh(context.Background(), second.RefreshToken, "attempt-b", fence)
		if err != nil {
			t.Fatalf("会话 B Refresh() error = %v; want nil", err)
		}
		if refreshed.SessionID != second.SessionID || env.session(second.SessionID).RevokedAt != 0 {
			t.Error("会话 B 被退出连带影响")
		}
	})
}

// Test_Logout_SecurityFenceAndIdempotence 覆盖退出的栅栏校验、幂等性和未知凭证拒绝。
func Test_Logout_SecurityFenceAndIdempotence(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-19/AC-50] 缺少或错配栅栏退出拒绝且不吊销会话", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		env.seedSecurityState(1, 0)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)

		if err := env.service.Logout(context.Background(), creds.AccessToken, nil); sessionTestCode(err) != pb.ErrorCode_SECURITY_UNAVAILABLE {
			t.Errorf("缺少栅栏 Logout() error = %v; want SECURITY_UNAVAILABLE", err)
		}
		if err := env.service.Logout(context.Background(), creds.AccessToken, env.fence(0)); sessionTestCode(err) != pb.ErrorCode_SECURITY_UNAVAILABLE {
			t.Errorf("旧栅栏 Logout() error = %v; want SECURITY_UNAVAILABLE", err)
		}
		if err := env.service.Logout(
			context.Background(), creds.AccessToken,
			&SecurityFence{tenantKey: sessionTestOtherTenant, generation: 1},
		); sessionTestCode(err) != pb.ErrorCode_SECURITY_UNAVAILABLE {
			t.Errorf("跨租户栅栏 Logout() error = %v; want SECURITY_UNAVAILABLE", err)
		}
		sessionTestRequireSessionUnchanged(t, "栅栏拒绝", env.session(creds.SessionID), before)

		env.seedSecurityState(2, 0)
		if err := env.service.Logout(context.Background(), creds.AccessToken, env.fence(2)); sessionTestCode(err) != pb.ErrorCode_SECURITY_UNAVAILABLE {
			t.Errorf("旧安全代次会话 Logout() error = %v; want SECURITY_UNAVAILABLE", err)
		}
		sessionTestRequireSessionUnchanged(t, "旧安全代次", env.session(creds.SessionID), before)
	})

	t.Run("[BR-09/AC-27] 重复退出保持首次吊销时间且未知凭证拒绝", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.currentFence()
		if err := env.service.Logout(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("首次 Logout() error = %v; want nil", err)
		}
		revoked := env.session(creds.SessionID)
		env.clock.Advance(time.Second)
		if err := env.service.Logout(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("重复 Logout() error = %v; want nil", err)
		}
		sessionTestRequireSessionUnchanged(t, "重复退出", env.session(creds.SessionID), revoked)

		if err := env.service.Logout(context.Background(), strings.Repeat("y", 43), fence); sessionTestCode(err) != pb.ErrorCode_INVALID_CREDENTIAL {
			t.Errorf("未知凭证 Logout() error = %v; want INVALID_CREDENTIAL", err)
		}
	})
}

// Test_RecordActivity_OnlySuccessfulInteractiveExtendsWindows 验证仅成功交互操作延长活动与 Access 窗口。
func Test_RecordActivity_OnlySuccessfulInteractiveExtendsWindows(t *testing.T) {
	now := sessionTestNow()
	noopCases := []struct {
		name      string
		purpose   ActivityPurpose
		succeeded bool
	}{
		{name: "[BR-09/AC-26] 失败的交互操作不记账", purpose: ActivityPurposeInteractive, succeeded: false},
		{name: "[BR-09/AC-26] 后台轮询不记账", purpose: ActivityPurposeBackground, succeeded: true},
		{name: "[BR-09/AC-26] 静默刷新不记账", purpose: ActivityPurposeRefresh, succeeded: true},
		{name: "[BR-09/AC-26] 登录用途不记账", purpose: ActivityPurposeLogin, succeeded: true},
		{name: "[BR-09/AC-26] 浏览器自报活跃标记不记账", purpose: ActivityPurpose("browser_active"), succeeded: true},
	}
	for _, tc := range noopCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
			before := env.session(creds.SessionID)
			env.clock.Advance(10 * time.Minute)
			result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
				SessionID: creds.SessionID,
				Fence:     env.currentFence(),
				Purpose:   tc.purpose,
				Succeeded: tc.succeeded,
			})
			if err != nil {
				t.Fatalf("RecordActivity() error = %v; want nil", err)
			}
			if result.Recorded {
				t.Errorf("RecordActivity().Recorded = true; want false")
			}
			sessionTestRequireSessionUnchanged(t, "非合格活动", env.session(creds.SessionID), before)
			sessionTestRequireCounts(t, env, 1, 1, 0, 0)
		})
	}

	t.Run("[BR-09/AC-26] 成功的交互操作延长活动与 Access 滑动窗口但不改变绝对上限", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.currentFence()
		before := env.session(creds.SessionID)
		env.clock.Advance(10 * time.Minute)
		activityAt := env.clock.Now()

		result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
			SessionID: creds.SessionID,
			Fence:     fence,
			Purpose:   ActivityPurposeInteractive,
			Succeeded: true,
		})
		if err != nil {
			t.Fatalf("RecordActivity() error = %v; want nil", err)
		}
		if !result.Recorded {
			t.Fatal("RecordActivity().Recorded = false; want true")
		}
		sessionTestRequireTime(t, "LastQualifiedActivityAt", result.LastQualifiedActivityAt, activityAt)
		sessionTestRequireTime(t, "AccessTokenExpiresAt", result.AccessTokenExpiresAt, activityAt.Add(_SESSION_ACCESS_WINDOW))

		session := env.session(creds.SessionID)
		sessionTestRequireTimeMicro(t, "LastQualifiedActivityAt", session.LastQualifiedActivityAt, activityAt)
		sessionTestRequireTimeMicro(t, "AccessExpiresAt", session.AccessExpiresAt, activityAt.Add(_SESSION_ACCESS_WINDOW))
		sessionTestRequireTimeMicro(t, "UpdatedAt", session.UpdatedAt, activityAt)
		if session.FirstLoginAt != before.FirstLoginAt ||
			session.AbsoluteExpiresAt != before.AbsoluteExpiresAt ||
			string(session.CurrentAccessDigest) != string(before.CurrentAccessDigest) ||
			string(session.CurrentRefreshDigest) != string(before.CurrentRefreshDigest) ||
			session.RevokedAt != 0 {
			t.Error("活动记账改变了首次登录、绝对上限、凭证摘要或吊销状态")
		}

		// 原 Access 窗口在 t0+30m 到期；活动记账后同一 Access 凭证在 t0+35m 仍可认证。
		env.clock.Set(now.Add(35 * time.Minute))
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		if _, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence); err != nil {
			t.Fatalf("活动延长窗口后 Authenticate() error = %v; want nil", err)
		}
		env.clock.Set(now.Add(40 * time.Minute))
		_, err = env.service.Authenticate(context.Background(), creds.AccessToken, fence)
		sessionTestRequireCode(t, "新窗口到期", err, pb.ErrorCode_TOKEN_EXPIRED)
		sessionTestRequireSessionUnchanged(t, "TOKEN_EXPIRED 后", env.session(creds.SessionID), session)
	})
}

// Test_RecordActivity_RejectsStaleExpiredChangedAndInvalidInput 覆盖资格、期限、吊销与输入对活动记账的拒绝。
func Test_RecordActivity_RejectsStaleExpiredChangedAndInvalidInput(t *testing.T) {
	now := sessionTestNow()
	t.Run("[BR-07/AC-16] 资格到龄暂拒不更新活动，重新确认在职后恢复记账", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		fence := env.currentFence()
		env.clock.Advance(_SESSION_QUALIFICATION_FRESHNESS)

		result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
			SessionID: creds.SessionID,
			Fence:     fence,
			Purpose:   ActivityPurposeInteractive,
			Succeeded: true,
		})
		sessionTestRequireCode(t, "资格到龄活动记账", err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		if result.Recorded {
			t.Error("资格到龄仍记录活动")
		}
		sessionTestRequireSessionUnchanged(t, "资格到龄", env.session(creds.SessionID), before)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		result, err = env.service.RecordActivity(context.Background(), ActivityRequest{
			SessionID: creds.SessionID,
			Fence:     fence,
			Purpose:   ActivityPurposeInteractive,
			Succeeded: true,
		})
		if err != nil || !result.Recorded {
			t.Fatalf("恢复后 RecordActivity() = %+v, %v; want recorded", result, err)
		}
	})

	idleCases := []struct {
		name        string
		offset      time.Duration
		wantSuccess bool
	}{
		{
			name:        "[BR-09/AC-24] 闲置上限前 1 微秒成功记账",
			offset:      _SESSION_IDLE_LIMIT - time.Microsecond,
			wantSuccess: true,
		},
		{
			name:        "[BR-09/AC-24] 恰满 24 小时活动记账拒绝",
			offset:      _SESSION_IDLE_LIMIT,
			wantSuccess: false,
		},
		{
			name:        "[BR-09/AC-24] 超过 24 小时活动记账拒绝",
			offset:      _SESSION_IDLE_LIMIT + time.Microsecond,
			wantSuccess: false,
		},
	}
	for _, tc := range idleCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSessionTestEnv(t, now)
			account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
			env.seedAccount(account)
			env.allowLogin(account)
			creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
			before := env.session(creds.SessionID)
			env.clock.Set(now.Add(tc.offset))
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.LastVerifiedAt = env.clock.Now().UnixMicro()
			})
			result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
				SessionID: creds.SessionID,
				Fence:     env.currentFence(),
				Purpose:   ActivityPurposeInteractive,
				Succeeded: true,
			})
			if tc.wantSuccess {
				if err != nil || !result.Recorded {
					t.Fatalf("RecordActivity() = %+v, %v; want recorded", result, err)
				}
				session := env.session(creds.SessionID)
				sessionTestRequireTimeMicro(t, "LastQualifiedActivityAt", session.LastQualifiedActivityAt, env.clock.Now())
				if session.AbsoluteExpiresAt != before.AbsoluteExpiresAt {
					t.Error("活动记账延长了绝对上限")
				}
				return
			}
			sessionTestRequireCode(t, "RecordActivity", err, pb.ErrorCode_INVALID_CREDENTIAL)
			if result.Recorded {
				t.Error("闲置到期仍记录活动")
			}
			sessionTestRequireSessionUnchanged(t, "闲置到期", env.session(creds.SessionID), before)
		})
	}

	t.Run("[BR-09/AC-25] 活跃不得延后绝对上限，恰满 7 天拒绝记账", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		fence := env.currentFence()
		for step := 1; step <= 13; step++ {
			env.clock.Advance(12 * time.Hour)
			env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
				updated.LastVerifiedAt = env.clock.Now().UnixMicro()
			})
			if result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
				SessionID: creds.SessionID,
				Fence:     fence,
				Purpose:   ActivityPurposeInteractive,
				Succeeded: true,
			}); err != nil || !result.Recorded {
				t.Fatalf("保持活跃第 %d 次 RecordActivity() = %+v, %v", step, result, err)
			}
		}
		env.clock.Set(now.Add(_SESSION_ABSOLUTE_LIMIT - time.Microsecond))
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) {
			updated.LastVerifiedAt = env.clock.Now().UnixMicro()
		})
		result, err := env.service.RecordActivity(context.Background(), ActivityRequest{
			SessionID: creds.SessionID,
			Fence:     fence,
			Purpose:   ActivityPurposeInteractive,
			Succeeded: true,
		})
		if err != nil || !result.Recorded {
			t.Fatalf("绝对上限前 1 微秒 RecordActivity() = %+v, %v; want recorded", result, err)
		}
		before := env.session(creds.SessionID)
		if before.AbsoluteExpiresAt != now.Add(_SESSION_ABSOLUTE_LIMIT).UnixMicro() {
			t.Error("活动记账改变绝对上限")
		}
		env.clock.Set(now.Add(_SESSION_ABSOLUTE_LIMIT))
		result, err = env.service.RecordActivity(context.Background(), ActivityRequest{
			SessionID: creds.SessionID,
			Fence:     fence,
			Purpose:   ActivityPurposeInteractive,
			Succeeded: true,
		})
		sessionTestRequireCode(t, "恰满绝对上限", err, pb.ErrorCode_INVALID_CREDENTIAL)
		if result.Recorded {
			t.Error("绝对上限到期仍记录活动")
		}
		sessionTestRequireSessionUnchanged(t, "绝对上限到期", env.session(creds.SessionID), before)
	})

	t.Run("[BR-09/AC-27] 吊销、禁用、代次变化与栅栏错误均拒绝活动记账", func(t *testing.T) {
		env := newSessionTestEnv(t, now)
		env.seedSecurityState(1, 0)
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		env.seedAccount(account)
		env.allowLogin(account)
		creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
		before := env.session(creds.SessionID)
		fence := env.fence(1)
		request := ActivityRequest{
			SessionID: creds.SessionID,
			Fence:     fence,
			Purpose:   ActivityPurposeInteractive,
			Succeeded: true,
		}

		badFence := request
		badFence.Fence = nil
		if _, err := env.service.RecordActivity(context.Background(), badFence); sessionTestCode(err) != pb.ErrorCode_SECURITY_UNAVAILABLE {
			t.Errorf("缺少栅栏 RecordActivity() error = %v; want SECURITY_UNAVAILABLE", err)
		}
		badSession := request
		badSession.SessionID = "not-a-session-id"
		if _, err := env.service.RecordActivity(context.Background(), badSession); sessionTestCode(err) != pb.ErrorCode_INVALID_REQUEST {
			t.Errorf("非法会话 ID RecordActivity() error = %v; want INVALID_REQUEST", err)
		}
		unknown := request
		unknown.SessionID = "ffffffffffffffffffffffffffffffff"
		if _, err := env.service.RecordActivity(context.Background(), unknown); sessionTestCode(err) != pb.ErrorCode_INVALID_CREDENTIAL {
			t.Errorf("未知会话 RecordActivity() error = %v; want INVALID_CREDENTIAL", err)
		}
		sessionTestRequireSessionUnchanged(t, "栅栏拒绝", env.session(creds.SessionID), before)

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.ManuallyDisabled = true })
		if _, err := env.service.RecordActivity(context.Background(), request); sessionTestCode(err) != pb.ErrorCode_ACCOUNT_DISABLED {
			t.Errorf("禁用账号 RecordActivity() error = %v; want ACCOUNT_DISABLED", err)
		}
		sessionTestRequireSessionUnchanged(t, "禁用账号", env.session(creds.SessionID), before)
		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.ManuallyDisabled = false })

		env.mutateAccount(account.Id, func(updated *pb.AdminAccountModel) { updated.AccountGeneration++ })
		if _, err := env.service.RecordActivity(context.Background(), request); sessionTestCode(err) != pb.ErrorCode_INVALID_CREDENTIAL {
			t.Errorf("账号代次变化 RecordActivity() error = %v; want INVALID_CREDENTIAL", err)
		}
		sessionTestRequireSessionUnchanged(t, "账号代次变化", env.session(creds.SessionID), before)

		env.seedSecurityState(2, 0)
		if _, err := env.service.RecordActivity(context.Background(), request); sessionTestCode(err) != pb.ErrorCode_SECURITY_UNAVAILABLE {
			t.Errorf("安全代次变化 RecordActivity() error = %v; want SECURITY_UNAVAILABLE", err)
		}
		sessionTestRequireSessionUnchanged(t, "安全代次变化", env.session(creds.SessionID), before)
	})
}

// newSessionTestEnvForStore 为进程内 SQLite 适配器测试组装使用真实 GORM 事务的会话用例。
func newSessionTestEnvForStore(
	t testing.TB,
	clock *sessionTestClock,
	store *adminStore,
) *sessionTestEnv {
	t.Helper()
	env := &sessionTestEnv{
		t:         t,
		tenant:    sessionTestTenant,
		clock:     clock,
		store:     store,
		resolver:  &sessionTestResolver{},
		directory: &sessionTestDirectory{},
		protector: &sessionTestProtector{keyID: sessionTestProtectionKeyID},
		alerts:    &sessionTestAlerts{},
		ids:       &sessionTestIDs{},
		tokens:    &sessionTestTokenGen{},
	}
	service, err := newSessionService(store, sessionServiceDependencies{
		TenantKey:     env.tenant,
		Qualification: env.resolver,
		Protector:     env.protector,
		Alerts:        env.alerts,
	})
	if err != nil {
		t.Fatalf("newSessionService() error = %v", err)
	}
	service.newID = env.ids.Next
	service.newToken = env.tokens.Next
	env.service = service
	return env
}

func sessionTestSQLiteLedgerDDL() []string {
	return []string{
		`CREATE TABLE admin_login_consumptions (
			tenant_key VARCHAR(128) NOT NULL,
			login_result_id VARCHAR(128) NOT NULL,
			union_id VARCHAR(128) NOT NULL,
			account_id CHAR(32) NOT NULL,
			session_id CHAR(32) NOT NULL,
			authenticated_at DATETIME(6) NOT NULL CHECK (typeof(authenticated_at) = 'text'),
			consumed_at DATETIME(6) NOT NULL CHECK (typeof(consumed_at) = 'text'),
			security_generation BIGINT UNSIGNED NOT NULL,
			PRIMARY KEY (tenant_key, login_result_id)
		)`,
		`CREATE TABLE admin_refresh_history (
			tenant_key VARCHAR(128) NOT NULL,
			session_id CHAR(32) NOT NULL,
			refresh_digest BINARY(32) NOT NULL,
			superseded_at DATETIME(6) NOT NULL CHECK (typeof(superseded_at) = 'text'),
			superseded_by_attempt_id VARCHAR(128) NOT NULL,
			PRIMARY KEY (tenant_key, refresh_digest)
		)`,
		`CREATE TABLE admin_refresh_retries (
			tenant_key VARCHAR(128) NOT NULL,
			session_id CHAR(32) NOT NULL,
			refresh_attempt_id VARCHAR(128) NOT NULL,
			source_refresh_digest BINARY(32) NOT NULL,
			protected_result MEDIUMBLOB NOT NULL,
			protection_key_id VARCHAR(128) NOT NULL,
			logical_expires_at DATETIME(6) NOT NULL CHECK (typeof(logical_expires_at) = 'text'),
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			PRIMARY KEY (tenant_key, session_id, refresh_attempt_id)
		)`,
	}
}

func sessionTestStoredSessions(t testing.TB, store *adminStore) []*pb.AdminSessionModel {
	t.Helper()
	var sessions []*pb.AdminSessionModel
	err := store.withTenantReadSnapshot(
		context.Background(),
		sessionTestTenant,
		func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			for _, session := range snapshot.Sessions {
				sessions = append(sessions, proto.Clone(session).(*pb.AdminSessionModel))
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("withTenantReadSnapshot() error = %v", err)
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].SessionId < sessions[j].SessionId })
	return sessions
}

// Test_Login_SQLitePersistenceRoundTrip 验证会话账本 GORM 适配器在进程内 SQLite 上的往返读写。
func Test_Login_SQLitePersistenceRoundTrip(t *testing.T) {
	t.Run("[BR-10/AC-28] SQLite 适配器往返保存消费、会话、轮换、重试与退出", func(t *testing.T) {
		now := sessionTestNow()
		_, pool := openStoreTestSQLiteAdminStore(t, now)
		client := pool.Get("store-test")
		if client == nil {
			t.Fatal("SQLite 测试客户端未就绪")
		}
		db := client.DB()
		for _, statement := range sessionTestSQLiteLedgerDDL() {
			if err := db.Exec(statement).Error; err != nil {
				t.Fatalf("创建会话账本 SQLite 表失败: %v\n%s", err, statement)
			}
		}
		clock := &sessionTestClock{now: now}
		store, err := newGormAdminStore(db, clock.Now)
		if err != nil {
			t.Fatalf("newGormAdminStore() error = %v", err)
		}
		account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
		insertStoreTestAccount(t, db, account)
		env := newSessionTestEnvForStore(t, clock, store)
		env.allowLogin(account)
		rowCount := func(table string) int64 {
			t.Helper()
			var count int64
			if err := db.Table(table).Count(&count).Error; err != nil {
				t.Fatalf("统计 %s 失败: %v", table, err)
			}
			return count
		}

		creds, err := env.service.Login(context.Background(), env.declaration(sessionTestLoginResultID))
		if err != nil {
			t.Fatalf("Login() error = %v; want nil", err)
		}
		if rowCount("admin_sessions") != 1 || rowCount("admin_login_consumptions") != 1 ||
			rowCount("admin_refresh_history") != 0 || rowCount("admin_refresh_retries") != 0 {
			t.Fatalf("登录后表行数不符: sessions=%d consumptions=%d history=%d retries=%d",
				rowCount("admin_sessions"), rowCount("admin_login_consumptions"),
				rowCount("admin_refresh_history"), rowCount("admin_refresh_retries"))
		}
		stored := sessionTestStoredSessions(t, store)
		if len(stored) != 1 || stored[0].SessionId != creds.SessionID ||
			len(stored[0].CurrentAccessDigest) != 32 || len(stored[0].CurrentRefreshDigest) != 32 {
			t.Fatalf("SQLite 会话行 = %+v; want 一条摘要完整会话", stored)
		}
		if _, err := env.service.Authenticate(context.Background(), creds.AccessToken, env.currentFence()); err != nil {
			t.Fatalf("SQLite Authenticate() error = %v; want nil", err)
		}

		clock.Advance(time.Minute)
		fence := env.currentFence()
		rotated, err := env.service.Refresh(context.Background(), creds.RefreshToken, "sqlite-attempt-1", fence)
		if err != nil {
			t.Fatalf("SQLite Refresh() error = %v; want nil", err)
		}
		if rowCount("admin_refresh_history") != 1 || rowCount("admin_refresh_retries") != 1 {
			t.Fatalf("轮换后历史/重试行数不符: history=%d retries=%d",
				rowCount("admin_refresh_history"), rowCount("admin_refresh_retries"))
		}
		if _, err := env.service.Authenticate(context.Background(), rotated.AccessToken, fence); err != nil {
			t.Fatalf("刷新后 Authenticate() error = %v; want nil", err)
		}
		if _, err := env.service.Authenticate(context.Background(), creds.AccessToken, fence); sessionTestCode(err) != pb.ErrorCode_INVALID_CREDENTIAL {
			t.Errorf("旧 Access 在 SQLite 轮换后仍可用: err=%v", err)
		}

		retried, err := env.service.Refresh(context.Background(), creds.RefreshToken, "sqlite-attempt-1", fence)
		if err != nil {
			t.Fatalf("SQLite 同尝试重试 error = %v; want nil", err)
		}
		if retried != rotated {
			t.Errorf("SQLite 同尝试重试结果 = %+v; want %+v", retried, rotated)
		}
		if rowCount("admin_refresh_history") != 1 || rowCount("admin_refresh_retries") != 1 {
			t.Fatal("SQLite 重试产生了额外轮换记录")
		}

		clock.Advance(4 * time.Second)
		rotated2, err := env.service.Refresh(context.Background(), rotated.RefreshToken, "sqlite-attempt-2", fence)
		if err != nil {
			t.Fatalf("SQLite 第二次 Refresh() error = %v; want nil", err)
		}
		if rowCount("admin_refresh_history") != 2 || rowCount("admin_refresh_retries") != 1 {
			t.Fatalf("过期重试清理后行数不符: history=%d retries=%d",
				rowCount("admin_refresh_history"), rowCount("admin_refresh_retries"))
		}
		if err := env.service.Logout(context.Background(), rotated2.AccessToken, fence); err != nil {
			t.Fatalf("SQLite Logout() error = %v; want nil", err)
		}
		stored = sessionTestStoredSessions(t, store)
		if len(stored) != 1 || stored[0].RevokedAt == 0 ||
			stored[0].RevokeReason != _SESSION_REVOKE_REASON_LOGOUT {
			t.Fatalf("SQLite 退出未持久化吊销: %+v", stored)
		}
		if _, err := env.service.Authenticate(context.Background(), rotated2.AccessToken, fence); sessionTestCode(err) != pb.ErrorCode_INVALID_CREDENTIAL {
			t.Errorf("SQLite 已退出会话仍可认证: err=%v", err)
		}
	})
}

// Benchmark_Refresh 记录进程内替身上一次成功刷新轮换路径的基线；不外推真实 MySQL 或生产性能。
func Benchmark_Refresh(b *testing.B) {
	now := sessionTestNow()
	env := newSessionTestEnv(b, now)
	account := sessionTestAccount(sessionTestAccountID, sessionTestUnionID, now)
	env.seedAccount(account)
	env.allowLogin(account)
	creds := env.loginSuccess(env.declaration(sessionTestLoginResultID))
	fence := env.currentFence()
	ctx := context.Background()
	refreshToken := creds.RefreshToken
	b.ReportAllocs()
	b.ResetTimer()
	b.ReportMetric(float64(runtime.GOMAXPROCS(0)), "gomaxprocs")
	b.ReportMetric(float64(runtime.NumCPU()), "cpus")
	for index := 0; index < b.N; index++ {
		// 保持替身账本大小稳定，只计量一次成功轮换在会话用例上的开销。
		env.fake.resetLedger()
		got, err := env.service.Refresh(
			ctx, refreshToken, fmt.Sprintf("bench-attempt-%d", index), fence,
		)
		if err != nil {
			b.Fatalf("Refresh() error = %v", err)
		}
		refreshToken = got.RefreshToken
	}
	b.StopTimer()
	b.Logf("进程内会话替身；环境 %s %s/%s GOMAXPROCS=%d；仅记录轮换路径替身基线，不代表 MySQL 行锁或生产性能",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
}
