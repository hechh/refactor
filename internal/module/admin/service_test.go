package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	serviceTestTenant         = "tenant-service-synthetic"
	serviceTestOtherTenant    = "tenant-service-other"
	serviceTestUnionID        = "union-service-synthetic"
	serviceTestOtherUnionID   = "union-service-other"
	serviceTestAccountID      = "11111111111111111111111111111111"
	serviceTestOtherAccountID = "22222222222222222222222222222222"
	serviceTestBuiltinGroupID = "33333333333333333333333333333333"
	serviceTestGroupA         = "44444444444444444444444444444444"
	serviceTestGroupB         = "55555555555555555555555555555555"
	serviceTestGroupC         = "66666666666666666666666666666666"
	serviceTestGroupD         = "77777777777777777777777777777777"
	serviceTestSessionID      = "88888888888888888888888888888888"
	serviceTestOldAuditID     = "99999999999999999999999999999999"
	serviceTestTraceID        = "trace-service-synthetic"
)

func serviceTestNow() time.Time {
	return time.Date(2026, time.December, 17, 2, 3, 4, 123456000, time.UTC)
}

func serviceTestText(value string) *string {
	return &value
}

func serviceTestProfile(name, avatarURL, department, jobTitle string) ProfileEvidence {
	return ProfileEvidence{
		Name:       serviceTestText(name),
		AvatarURL:  serviceTestText(avatarURL),
		Department: serviceTestText(department),
		JobTitle:   serviceTestText(jobTitle),
	}
}

func serviceTestEvidence(
	employment EmploymentEvidence,
	superAdmin SuperAdminOutcome,
	profile ProfileEvidence,
) DirectoryEvidence {
	return DirectoryEvidence{
		TenantKey:  serviceTestTenant,
		UnionID:    serviceTestUnionID,
		Employment: employment,
		SuperAdmin: SuperAdminEvidence{Outcome: superAdmin},
		Profile:    profile,
	}
}

func serviceTestObservation(evidence DirectoryEvidence, basisVersion uint64) QualificationObservation {
	return QualificationObservation{
		TenantKey:    evidence.TenantKey,
		UnionID:      evidence.UnionID,
		BasisVersion: basisVersion,
		Evidence:     evidence,
		Source:       "directory_test",
		TraceID:      serviceTestTraceID,
	}
}

func serviceTestLoginIdentity() LoginIdentity {
	return LoginIdentity{
		TenantKey: serviceTestTenant,
		UnionID:   serviceTestUnionID,
		Source:    "login_test",
		TraceID:   serviceTestTraceID,
	}
}

func serviceTestAccount() *pb.AdminAccountModel {
	now := serviceTestNow()
	return &pb.AdminAccountModel{
		Id:                   serviceTestAccountID,
		TenantKey:            serviceTestTenant,
		UnionId:              serviceTestUnionID,
		Name:                 "原姓名",
		AvatarUrl:            "https://avatar.example/original",
		Department:           "原部门",
		JobTitle:             "原职位",
		QualificationState:   pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE,
		SuperAdminState:      pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE,
		LastVerifiedAt:       now.Add(-10 * time.Minute).UnixMicro(),
		EvidenceVersion:      0,
		AccountGeneration:    0,
		SuperAdminGeneration: 0,
		BindingVersion:       1,
		CreatedAt:            now.Add(-24 * time.Hour).UnixMicro(),
		UpdatedAt:            now.Add(-time.Minute).UnixMicro(),
	}
}

func serviceTestOtherAccount() *pb.AdminAccountModel {
	account := serviceTestAccount()
	account.Id = serviceTestOtherAccountID
	account.UnionId = serviceTestOtherUnionID
	account.Name = "其他员工"
	return account
}

func serviceTestRoleGroup(id, name, builtinKey string, delegationVersion uint64) *pb.AdminRoleGroupModel {
	now := serviceTestNow()
	return &pb.AdminRoleGroupModel{
		Id:                id,
		TenantKey:         serviceTestTenant,
		Name:              name,
		BuiltinKey:        builtinKey,
		Enabled:           true,
		PermissionVersion: 1,
		DelegationVersion: delegationVersion,
		CreatedAt:         now.Add(-24 * time.Hour).UnixMicro(),
		UpdatedAt:         now.Add(-time.Minute).UnixMicro(),
	}
}

func serviceTestSession() *pb.AdminSessionModel {
	now := serviceTestNow()
	return &pb.AdminSessionModel{
		SessionId:               serviceTestSessionID,
		TenantKey:               serviceTestTenant,
		AccountId:               serviceTestAccountID,
		FirstLoginAt:            now.Add(-time.Hour).UnixMicro(),
		LastQualifiedActivityAt: now.Add(-5 * time.Minute).UnixMicro(),
		AbsoluteExpiresAt:       now.Add(24 * time.Hour).UnixMicro(),
		CreatedAt:               now.Add(-time.Hour).UnixMicro(),
		UpdatedAt:               now.Add(-5 * time.Minute).UnixMicro(),
	}
}

func serviceTestOldAudit() *pb.AdminAuditModel {
	return &pb.AdminAuditModel{
		Id:             serviceTestOldAuditID,
		TenantKey:      serviceTestTenant,
		Source:         "manual_api",
		ActorType:      "account",
		ActorId:        "operator-service-synthetic",
		Action:         "admin.history.synthetic",
		TargetType:     "account",
		TargetId:       serviceTestAccountID,
		BeforeSnapshot: `{"id":"` + serviceTestAccountID + `"}`,
		AfterSnapshot:  `{"id":"` + serviceTestAccountID + `"}`,
		OccurredAt:     serviceTestNow().Add(-time.Hour).UnixMicro(),
		TraceId:        "trace-history-synthetic",
	}
}

// serviceTestState 是资格用例共享的已提交持久状态。
type serviceTestState struct {
	accounts  map[string]*pb.AdminAccountModel
	groups    map[string]*pb.AdminRoleGroupModel
	members   map[string]*pb.AdminGroupMemberModel
	delegates map[string]*pb.AdminGroupDelegateModel
	sessions  map[string]*pb.AdminSessionModel
	audits    map[string]*pb.AdminAuditModel
}

func newServiceTestState() *serviceTestState {
	return &serviceTestState{
		accounts:  make(map[string]*pb.AdminAccountModel),
		groups:    make(map[string]*pb.AdminRoleGroupModel),
		members:   make(map[string]*pb.AdminGroupMemberModel),
		delegates: make(map[string]*pb.AdminGroupDelegateModel),
		sessions:  make(map[string]*pb.AdminSessionModel),
		audits:    make(map[string]*pb.AdminAuditModel),
	}
}

func serviceTestMemberKey(tenant, groupID, accountID string) string {
	return tenant + "|" + groupID + "|" + accountID
}

func (s *serviceTestState) clone() *serviceTestState {
	cloned := newServiceTestState()
	for key, account := range s.accounts {
		cloned.accounts[key] = proto.Clone(account).(*pb.AdminAccountModel)
	}
	for key, group := range s.groups {
		cloned.groups[key] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	}
	for key, member := range s.members {
		cloned.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	}
	for key, delegate := range s.delegates {
		cloned.delegates[key] = proto.Clone(delegate).(*pb.AdminGroupDelegateModel)
	}
	for key, session := range s.sessions {
		cloned.sessions[key] = proto.Clone(session).(*pb.AdminSessionModel)
	}
	for key, audit := range s.audits {
		cloned.audits[key] = proto.Clone(audit).(*pb.AdminAuditModel)
	}
	return cloned
}

// serviceTestFake 实现租户事务与资格写原语，记录调用顺序并注入审计失败。
type serviceTestFake struct {
	state    *serviceTestState
	calls    []string
	auditErr error
}

func (f *serviceTestFake) record(event string) {
	f.calls = append(f.calls, event)
}

// BeginTenantTransaction 为进程内替身开启暂存事务并记录读写方向。
func (f *serviceTestFake) BeginTenantTransaction(
	_ context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	if readOnly {
		f.record("begin-read")
	} else {
		f.record("begin-write")
	}
	return &serviceTestTx{owner: f, readOnly: readOnly, state: f.state.clone()}, nil
}

// serviceTestTx 是暂存式事务：回调中的写入只改暂存状态，提交成功才替换已提交状态。
type serviceTestTx struct {
	owner    *serviceTestFake
	readOnly bool
	state    *serviceTestState
	done     bool
}

var (
	_ ITenantTransaction        = (*serviceTestTx)(nil)
	_ IQualificationStateWriter = (*serviceTestTx)(nil)
)

// LockTenant 记录取锁并切换到锁后已提交状态，模拟当前读。
func (t *serviceTestTx) LockTenant(_ context.Context, _ string, _ time.Time) error {
	t.owner.record("lock")
	t.state = t.owner.state.clone()
	return nil
}

// ReadAuthoritative 从当前暂存状态构造权威快照并记录调用。
func (t *serviceTestTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	t.owner.record("snapshot")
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
	return snapshot, nil
}

// AppendAudit 追加暂存审计或返回注入失败。
func (t *serviceTestTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
	t.owner.record("append-audit")
	if t.owner.auditErr != nil {
		return t.owner.auditErr
	}
	if _, exists := t.state.audits[audit.Id]; exists {
		return errors.New("测试替身：审计 ID 重复")
	}
	t.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	return nil
}

// Commit 将暂存状态发布为已提交状态。
func (t *serviceTestTx) Commit(_ context.Context) error {
	t.owner.record("commit")
	t.owner.state = t.state.clone()
	t.done = true
	return nil
}

// Rollback 丢弃暂存状态并记录回滚。
func (t *serviceTestTx) Rollback(_ context.Context) error {
	t.owner.record("rollback")
	t.done = true
	return nil
}

// InsertAccount 在暂存状态中插入唯一账号。
func (t *serviceTestTx) InsertAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("insert-account")
	if _, exists := t.state.accounts[account.Id]; exists {
		return errors.New("测试替身：账号 ID 重复")
	}
	for _, existing := range t.state.accounts {
		if existing.TenantKey == account.TenantKey && existing.UnionId == account.UnionId {
			return errors.New("测试替身：同租户 union_id 重复")
		}
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// UpdateAccount 在暂存状态中覆盖目标账号。
func (t *serviceTestTx) UpdateAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("update-account")
	if _, exists := t.state.accounts[account.Id]; !exists {
		return errors.New("测试替身：更新目标账号不存在")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// InsertGroupMember 在暂存状态中新增组成员绑定。
func (t *serviceTestTx) InsertGroupMember(_ context.Context, member *pb.AdminGroupMemberModel) error {
	t.owner.record("insert-member")
	key := serviceTestMemberKey(member.TenantKey, member.GroupId, member.AccountId)
	if _, exists := t.state.members[key]; exists {
		return errors.New("测试替身：成员绑定已存在")
	}
	t.state.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	return nil
}

// DeleteGroupMember 在暂存状态中删除指定组成员绑定。
func (t *serviceTestTx) DeleteGroupMember(
	_ context.Context,
	tenantKey, groupID, accountID string,
) error {
	t.owner.record("delete-member")
	key := serviceTestMemberKey(tenantKey, groupID, accountID)
	if _, exists := t.state.members[key]; !exists {
		return errors.New("测试替身：待删除成员绑定不存在")
	}
	delete(t.state.members, key)
	return nil
}

// DeleteGroupDelegate 在暂存状态中删除指定组委派。
func (t *serviceTestTx) DeleteGroupDelegate(
	_ context.Context,
	tenantKey, groupID, accountID string,
) error {
	t.owner.record("delete-delegate")
	key := serviceTestMemberKey(tenantKey, groupID, accountID)
	if _, exists := t.state.delegates[key]; !exists {
		return errors.New("测试替身：待删除委派不存在")
	}
	delete(t.state.delegates, key)
	return nil
}

// UpdateRoleGroupDelegationVersion 在暂存状态中推进组委派版本。
func (t *serviceTestTx) UpdateRoleGroupDelegationVersion(
	_ context.Context,
	tenantKey, groupID string,
	version uint64,
	updatedAt int64,
) error {
	t.owner.record("update-delegation-version")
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

// serviceTestDirectory 是 IDirectory 的进程内替身，可按用例返回证据、错误或执行并发钩子。
type serviceTestDirectory struct {
	evidence DirectoryEvidence
	err      error
	onLookup func(ctx context.Context, tenantKey, unionID string) error
	calls    int
}

var _ IDirectory = (*serviceTestDirectory)(nil)

// LookupEmployee 返回预设证据或注入错误，并可执行测试并发钩子。
func (d *serviceTestDirectory) LookupEmployee(
	ctx context.Context,
	tenantKey, unionID string,
) (DirectoryEvidence, error) {
	d.calls++
	if d.onLookup != nil {
		if err := d.onLookup(ctx, tenantKey, unionID); err != nil {
			return DirectoryEvidence{}, err
		}
	}
	if d.err != nil {
		return DirectoryEvidence{}, d.err
	}
	return d.evidence, nil
}

type serviceTestClock struct {
	now time.Time
}

// Now 返回受控时钟当前时间。
func (c *serviceTestClock) Now() time.Time {
	return c.now
}

// Advance 推进受控时钟。
func (c *serviceTestClock) Advance(delta time.Duration) {
	c.now = c.now.Add(delta)
}

type serviceTestIDs struct {
	next int
}

// Next 返回下一个 32 位小写十六进制确定性 ID。
func (g *serviceTestIDs) Next() (string, error) {
	g.next++
	return fmt.Sprintf("%032x", g.next), nil
}

type serviceTestEnv struct {
	t         *testing.T
	fake      *serviceTestFake
	directory *serviceTestDirectory
	clock     *serviceTestClock
	service   *QualificationService
}

func newServiceTestEnv(t *testing.T, now time.Time) *serviceTestEnv {
	t.Helper()
	clock := &serviceTestClock{now: now}
	fake := &serviceTestFake{state: newServiceTestState()}
	directory := &serviceTestDirectory{}
	store, err := newAdminStore(fake, clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	service, err := newQualificationService(store, directory)
	if err != nil {
		t.Fatalf("newQualificationService() error = %v", err)
	}
	ids := &serviceTestIDs{}
	service.newID = ids.Next
	return &serviceTestEnv{t: t, fake: fake, directory: directory, clock: clock, service: service}
}

func (e *serviceTestEnv) seedAccount(account *pb.AdminAccountModel) {
	e.fake.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
}

func (e *serviceTestEnv) seedGroup(group *pb.AdminRoleGroupModel) {
	e.fake.state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
}

func (e *serviceTestEnv) seedMember(groupID, accountID string) {
	member := &pb.AdminGroupMemberModel{
		TenantKey: serviceTestTenant,
		GroupId:   groupID,
		AccountId: accountID,
		CreatedAt: serviceTestNow().Add(-time.Hour).UnixMicro(),
	}
	e.fake.state.members[serviceTestMemberKey(serviceTestTenant, groupID, accountID)] = member
}

func (e *serviceTestEnv) seedDelegate(groupID, accountID string) {
	delegate := &pb.AdminGroupDelegateModel{
		TenantKey: serviceTestTenant,
		GroupId:   groupID,
		AccountId: accountID,
		CreatedAt: serviceTestNow().Add(-time.Hour).UnixMicro(),
	}
	e.fake.state.delegates[serviceTestMemberKey(serviceTestTenant, groupID, accountID)] = delegate
}

func (e *serviceTestEnv) seedSession(session *pb.AdminSessionModel) {
	e.fake.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
}

func (e *serviceTestEnv) seedAudit(audit *pb.AdminAuditModel) {
	e.fake.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
}

func (e *serviceTestEnv) setDirectory(evidence DirectoryEvidence, err error) {
	e.directory.evidence = evidence
	e.directory.err = err
}

func (e *serviceTestEnv) apply(
	evidence DirectoryEvidence,
	basisVersion uint64,
) (QualificationOutcome, error) {
	return e.service.ApplyQualification(context.Background(), serviceTestObservation(evidence, basisVersion))
}

func (e *serviceTestEnv) onlyAccount() *pb.AdminAccountModel {
	e.t.Helper()
	if len(e.fake.state.accounts) != 1 {
		e.t.Fatalf("账号数 = %d; want 1", len(e.fake.state.accounts))
	}
	for _, account := range e.fake.state.accounts {
		return account
	}
	return nil
}

func (e *serviceTestEnv) accountByID(id string) *pb.AdminAccountModel {
	e.t.Helper()
	account := e.fake.state.accounts[id]
	if account == nil {
		e.t.Fatalf("未找到账号 %s", id)
	}
	return account
}

func (e *serviceTestEnv) savedAccount(id string) *pb.AdminAccountModel {
	e.t.Helper()
	account := e.fake.state.accounts[id]
	if account == nil {
		e.t.Fatalf("未找到账号 %s", id)
	}
	return proto.Clone(account).(*pb.AdminAccountModel)
}

func (e *serviceTestEnv) auditsSorted() []*pb.AdminAuditModel {
	e.t.Helper()
	audits := make([]*pb.AdminAuditModel, 0, len(e.fake.state.audits))
	for _, audit := range e.fake.state.audits {
		audits = append(audits, audit)
	}
	sort.Slice(audits, func(i, j int) bool { return audits[i].Id < audits[j].Id })
	return audits
}

func (e *serviceTestEnv) onlyAudit() *pb.AdminAuditModel {
	e.t.Helper()
	audits := e.auditsSorted()
	if len(audits) != 1 {
		e.t.Fatalf("审计数 = %d; want 1", len(audits))
	}
	return audits[0]
}

func (e *serviceTestEnv) auditCount() int {
	return len(e.fake.state.audits)
}

func (e *serviceTestEnv) groupByID(id string) *pb.AdminRoleGroupModel {
	e.t.Helper()
	group := e.fake.state.groups[id]
	if group == nil {
		e.t.Fatalf("未找到角色组 %s", id)
	}
	return group
}

func (e *serviceTestEnv) memberExists(groupID, accountID string) bool {
	_, exists := e.fake.state.members[serviceTestMemberKey(serviceTestTenant, groupID, accountID)]
	return exists
}

func (e *serviceTestEnv) delegateExists(groupID, accountID string) bool {
	_, exists := e.fake.state.delegates[serviceTestMemberKey(serviceTestTenant, groupID, accountID)]
	return exists
}

func serviceTestErrorCode(err error) int32 {
	var coded *uerror.UError
	if errors.As(err, &coded) {
		return coded.GetCode()
	}
	return 0
}

func serviceTestCountCalls(calls []string, target string) int {
	count := 0
	for _, call := range calls {
		if call == target {
			count++
		}
	}
	return count
}

func serviceTestAssertUint64(t *testing.T, name string, got, want uint64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d; want %d", name, got, want)
	}
}

func serviceTestAssertInt64(t *testing.T, name string, got, want int64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d; want %d", name, got, want)
	}
}

func serviceTestAssertString(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q; want %q", name, got, want)
	}
}

func serviceTestAssertAuditRecord(
	t *testing.T,
	raw string,
	wantAccountGeneration uint64,
	wantEvidenceVersion uint64,
) qualificationAuditRecord {
	t.Helper()
	var record qualificationAuditRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		t.Fatalf("解析审计快照失败: %v; raw=%s", err, raw)
	}
	serviceTestAssertUint64(t, "审计快照 account_generation", record.AccountGeneration, wantAccountGeneration)
	serviceTestAssertUint64(t, "审计快照 evidence_version", record.EvidenceVersion, wantEvidenceVersion)
	return record
}

// Test_ResolveLoginEligibility_FirstLogin 验证首次登录建号、资料同步、缺失资格与不可信证据。
func Test_ResolveLoginEligibility_FirstLogin(t *testing.T) {
	t.Run("[BR-01/AC-01] 首次核验在职只建一个启用无角色账号", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		evidence := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			serviceTestProfile("入职姓名", "https://avatar.example/new", "研发部", "工程师"),
		)
		env.setDirectory(evidence, nil)

		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if !got.Allowed || got.Code != pb.ErrorCode_UNSPECIFIED {
			t.Errorf("登录资格 = allowed:%v code:%v; want allowed:true code:0", got.Allowed, got.Code)
		}
		if !got.AccountCreated || got.Account == nil {
			t.Errorf("首次建号 = created:%v account:%v; want created:true non-nil account", got.AccountCreated, got.Account)
		}
		if len(env.fake.state.accounts) != 1 {
			t.Fatalf("账号数 = %d; want 1", len(env.fake.state.accounts))
		}
		account := env.onlyAccount()
		if !isOpaqueHexID(account.Id) {
			t.Errorf("账号 ID = %q; want 32 位小写十六进制", account.Id)
		}
		if account.TenantKey != serviceTestTenant || account.UnionId != serviceTestUnionID {
			t.Errorf("账号身份 = (%q,%q); want (%q,%q)", account.TenantKey, account.UnionId, serviceTestTenant, serviceTestUnionID)
		}
		if account.Name != "入职姓名" || account.AvatarUrl != "https://avatar.example/new" ||
			account.Department != "研发部" || account.JobTitle != "工程师" {
			t.Errorf("同步资料 = (%q,%q,%q,%q); want 四项新资料", account.Name, account.AvatarUrl, account.Department, account.JobTitle)
		}
		if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("资格状态 = %v; want ACTIVE", account.QualificationState)
		}
		if account.ManuallyDisabled {
			t.Error("首次建号 artificial manually_disabled = true; want false")
		}
		if account.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE {
			t.Errorf("超管资格 = %v; want UNAVAILABLE", account.SuperAdminState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", account.AccountGeneration, 0)
		serviceTestAssertUint64(t, "SuperAdminGeneration", account.SuperAdminGeneration, 0)
		serviceTestAssertUint64(t, "BindingVersion", account.BindingVersion, 1)
		serviceTestAssertUint64(t, "EvidenceVersion", account.EvidenceVersion, 1)
		serviceTestAssertInt64(t, "LastVerifiedAt", account.LastVerifiedAt, now.UnixMicro())
		serviceTestAssertInt64(t, "CreatedAt", account.CreatedAt, now.UnixMicro())
		serviceTestAssertInt64(t, "UpdatedAt", account.UpdatedAt, now.UnixMicro())
		if len(env.fake.state.members) != 0 || len(env.fake.state.delegates) != 0 {
			t.Errorf("首次普通账号绑定/委派数 = %d/%d; want 0/0", len(env.fake.state.members), len(env.fake.state.delegates))
		}
		if env.auditCount() != 1 {
			t.Fatalf("审计数 = %d; want 1", env.auditCount())
		}
		audit := env.onlyAudit()
		serviceTestAssertString(t, "建号审计动作", audit.Action, _AUDIT_ACTION_ACCOUNT_CREATED)
		serviceTestAssertString(t, "建号审计目标类型", audit.TargetType, "account")
		serviceTestAssertString(t, "建号审计目标 ID", audit.TargetId, account.Id)
		serviceTestAssertInt64(t, "建号审计发生时间", audit.OccurredAt, now.UnixMicro())
		if audit.BeforeSnapshot != "" {
			t.Errorf("建号审计前快照 = %q; want 空串", audit.BeforeSnapshot)
		}
		record := serviceTestAssertAuditRecord(t, audit.AfterSnapshot, 0, 1)
		serviceTestAssertString(t, "建号审计后状态", record.QualificationState, "ADMIN_QUALIFICATION_STATE_ACTIVE")

		second, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("第二次 ResolveLoginEligibility() error = %v; want nil", err)
		}
		if !second.Allowed || second.AccountCreated {
			t.Errorf("第二次登录资格 = allowed:%v created:%v; want allowed:true created:false", second.Allowed, second.AccountCreated)
		}
		if len(env.fake.state.accounts) != 1 || env.auditCount() != 1 {
			t.Errorf("重复解析后账号/审计数 = %d/%d; want 1/1", len(env.fake.state.accounts), env.auditCount())
		}
	})

	t.Run("[BR-02/AC-04] 首次明确离职只建禁用记录且拒绝登录", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		evidence := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		env.setDirectory(evidence, nil)

		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if got.Allowed || got.Code != pb.ErrorCode_ACCOUNT_DISABLED {
			t.Errorf("登录资格 = allowed:%v code:%v; want allowed:false code:ACCOUNT_DISABLED", got.Allowed, got.Code)
		}
		if !got.AccountCreated {
			t.Error("明确离职首次建号 AccountCreated = false; want true")
		}
		account := env.onlyAccount()
		if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("资格状态 = %v; want DEPARTED", account.QualificationState)
		}
		if account.ManuallyDisabled {
			t.Error("飞书离职被写成人 manual_disabled = true; want false")
		}
		serviceTestAssertUint64(t, "AccountGeneration", account.AccountGeneration, 0)
		serviceTestAssertUint64(t, "EvidenceVersion", account.EvidenceVersion, 1)
		serviceTestAssertInt64(t, "LastVerifiedAt", account.LastVerifiedAt, 0)
		if env.auditCount() != 1 {
			t.Errorf("审计数 = %d; want 1", env.auditCount())
		}

		second, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("第二次 ResolveLoginEligibility() error = %v; want nil", err)
		}
		if second.Allowed || second.AccountCreated || env.auditCount() != 1 {
			t.Errorf("重复离职解析 = allowed:%v created:%v audits:%d; want false/false/1", second.Allowed, second.AccountCreated, env.auditCount())
		}
	})

	t.Run("[BR-01/AC-02] 资格缺失不建号也不误判离职", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		env.setDirectory(serviceTestEvidence(EmploymentEvidence{}, SuperAdminUnavailable, ProfileEvidence{}), nil)
		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if got.Allowed || got.Code != pb.ErrorCode_QUALIFICATION_UNAVAILABLE {
			t.Errorf("登录资格 = allowed:%v code:%v; want false/QUALIFICATION_UNAVAILABLE", got.Allowed, got.Code)
		}
		if len(env.fake.state.accounts) != 0 || env.auditCount() != 0 {
			t.Errorf("缺失证据后账号/审计数 = %d/%d; want 0/0", len(env.fake.state.accounts), env.auditCount())
		}
	})

	t.Run("[BR-01/AC-02] 目录超时保留取消链且不改变账号", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		env.setDirectory(DirectoryEvidence{}, context.DeadlineExceeded)
		_, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err == nil {
			t.Fatal("ResolveLoginEligibility() error = nil; want 超时错误")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("ResolveLoginEligibility() error = %v; want 保留 context.DeadlineExceeded 链", err)
		}
		if code := serviceTestErrorCode(err); code != int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE) {
			t.Errorf("错误码 = %d; want %d", code, int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE))
		}
		if len(env.fake.state.accounts) != 0 || env.auditCount() != 0 {
			t.Errorf("目录超时后账号/审计数 = %d/%d; want 0/0", len(env.fake.state.accounts), env.auditCount())
		}
	})

	t.Run("[BR-01/AC-02] 已有账号查不到资格只拒绝新登录不改旧会话", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		session := serviceTestSession()
		env.seedAccount(account)
		env.seedSession(session)
		env.setDirectory(serviceTestEvidence(EmploymentEvidence{}, SuperAdminUnavailable, ProfileEvidence{}), nil)

		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if got.Allowed || got.Code != pb.ErrorCode_QUALIFICATION_UNAVAILABLE {
			t.Errorf("登录资格 = allowed:%v code:%v; want false/QUALIFICATION_UNAVAILABLE", got.Allowed, got.Code)
		}
		if !proto.Equal(env.savedAccount(serviceTestAccountID), account) {
			t.Errorf("缺失证据后账号 = %v; want 原样保留 %v", env.savedAccount(serviceTestAccountID), account)
		}
		if !proto.Equal(env.fake.state.sessions[serviceTestSessionID], session) {
			t.Errorf("缺失证据后会话 = %v; want 原样保留 %v", env.fake.state.sessions[serviceTestSessionID], session)
		}
		if env.auditCount() != 0 || len(env.fake.calls) == 0 {
			t.Errorf("缺失证据后审计数 = %d; want 0 且仍保留事务调用记录", env.auditCount())
		}
	})

	t.Run("[BR-01/AC-05] 证据租户或员工主体不匹配不建号", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		evidence := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		evidence.TenantKey = serviceTestOtherTenant
		env.setDirectory(evidence, nil)
		_, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err == nil {
			t.Fatal("ResolveLoginEligibility() error = nil; want 不可信证据拒绝")
		}
		if code := serviceTestErrorCode(err); code != int32(pb.ErrorCode_INVALID_CREDENTIAL) {
			t.Errorf("错误码 = %d; want %d", code, int32(pb.ErrorCode_INVALID_CREDENTIAL))
		}
		if len(env.fake.state.accounts) != 0 || env.auditCount() != 0 {
			t.Errorf("不可信证据后账号/审计数 = %d/%d; want 0/0", len(env.fake.state.accounts), env.auditCount())
		}

		_, err = env.service.ResolveLoginEligibility(context.Background(), LoginIdentity{
			TenantKey: " ",
			UnionID:   serviceTestUnionID,
		})
		if err == nil || serviceTestErrorCode(err) != int32(pb.ErrorCode_INVALID_REQUEST) {
			t.Errorf("空白租户错误 = %v; want INVALID_REQUEST", err)
		}
	})
}

// Test_ApplyQualification_SuperAdminQualification 验证超管资格授予、暂挂、恢复和明确撤销。
func Test_ApplyQualification_SuperAdminQualification(t *testing.T) {
	t.Run("[BR-08/AC-21] 首次授予与撤销后重授改变超管资格代次并同步内置组", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		session := serviceTestSession()
		session.SuperAdminGeneration = 1
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)

		eligible := serviceTestEvidence(EmploymentEvidence{}, SuperAdminEligible, ProfileEvidence{})
		got, err := env.apply(eligible, 0)
		if err != nil {
			t.Fatalf("首次授予 ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || got.StopLoss || got.RequiresReview || !got.AuditRecorded {
			t.Errorf("授予结论 = (%q,stopLoss=%v,review=%v,audit=%v); want (applied,false,false,true)", got.Decision, got.StopLoss, got.RequiresReview, got.AuditRecorded)
		}
		granted := env.savedAccount(account.Id)
		if granted.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			t.Errorf("超管资格 = %v; want ELIGIBLE", granted.SuperAdminState)
		}
		serviceTestAssertUint64(t, "首次授予后 SuperAdminGeneration", granted.SuperAdminGeneration, 1)
		serviceTestAssertUint64(t, "首次授予后 AccountGeneration", granted.AccountGeneration, 0)
		serviceTestAssertUint64(t, "首次授予后 BindingVersion", granted.BindingVersion, 2)
		serviceTestAssertUint64(t, "首次授予后 EvidenceVersion", granted.EvidenceVersion, 1)
		if !env.memberExists(serviceTestBuiltinGroupID, account.Id) || !env.memberExists(serviceTestGroupA, account.Id) {
			t.Error("首次授予后内置组或普通组绑定丢失; want 都在")
		}
		serviceTestAssertString(t, "首次授予审计动作", env.onlyAudit().Action, _AUDIT_ACTION_SUPER_ADMIN_GRANTED)
		if env.fake.state.sessions[serviceTestSessionID].AccountGeneration != 0 {
			t.Error("超管授予改变了普通账号撤销代次; want 不变")
		}

		ineligible := serviceTestEvidence(EmploymentEvidence{}, SuperAdminIneligible, ProfileEvidence{})
		revoked, err := env.apply(ineligible, 1)
		if err != nil {
			t.Fatalf("明确撤销 ApplyQualification() error = %v; want nil", err)
		}
		if revoked.Decision != QualificationDecisionApplied || !revoked.StopLoss || !revoked.AuditRecorded {
			t.Errorf("撤销结论 = (%q,stopLoss=%v,audit=%v); want (applied,true,true)", revoked.Decision, revoked.StopLoss, revoked.AuditRecorded)
		}
		cleared := env.savedAccount(account.Id)
		if cleared.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			t.Errorf("撤销后超管资格 = %v; want INELIGIBLE", cleared.SuperAdminState)
		}
		serviceTestAssertUint64(t, "撤销后 SuperAdminGeneration", cleared.SuperAdminGeneration, 2)
		serviceTestAssertUint64(t, "撤销后 AccountGeneration", cleared.AccountGeneration, 0)
		serviceTestAssertUint64(t, "撤销后 BindingVersion", cleared.BindingVersion, 3)
		serviceTestAssertUint64(t, "撤销后 EvidenceVersion", cleared.EvidenceVersion, 2)
		if env.memberExists(serviceTestBuiltinGroupID, account.Id) {
			t.Error("明确撤销后内置组绑定仍存在; want 已移除")
		}
		if !env.memberExists(serviceTestGroupA, account.Id) {
			t.Error("明确撤销移除了普通组绑定; want 保留普通权限")
		}
		if !proto.Equal(env.fake.state.sessions[serviceTestSessionID], session) {
			t.Error("明确撤销改变了会话记录; want 不吊销普通会话，由资格代次判定特权")
		}
		serviceTestAssertString(t, "撤销审计动作", env.auditsSorted()[1].Action, _AUDIT_ACTION_SUPER_ADMIN_REVOKED)
		if env.fake.state.sessions[serviceTestSessionID].SuperAdminGeneration == cleared.SuperAdminGeneration {
			t.Error("旧会话超管代次 = 当前账号代次; want 旧会话不再具有原特权，由 2.4 校验")
		}

		repeat, err := env.apply(ineligible, 2)
		if err != nil {
			t.Fatalf("重复撤销 ApplyQualification() error = %v; want nil", err)
		}
		if repeat.Decision != QualificationDecisionUnchanged || repeat.StopLoss || env.auditCount() != 2 {
			t.Errorf("重复撤销结论 = (%q,stopLoss=%v,audits=%d); want (unchanged,false,2)", repeat.Decision, repeat.StopLoss, env.auditCount())
		}
		serviceTestAssertUint64(t, "重复撤销后 SuperAdminGeneration", env.savedAccount(account.Id).SuperAdminGeneration, 2)

		regranted, err := env.apply(eligible, 2)
		if err != nil {
			t.Fatalf("重新授予 ApplyQualification() error = %v; want nil", err)
		}
		if regranted.Decision != QualificationDecisionApplied || regranted.StopLoss || !regranted.AuditRecorded {
			t.Errorf("重授结论 = (%q,stopLoss=%v,audit=%v); want (applied,false,true)", regranted.Decision, regranted.StopLoss, regranted.AuditRecorded)
		}
		regrantedAccount := env.savedAccount(account.Id)
		if regrantedAccount.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			t.Errorf("重授后超管资格 = %v; want ELIGIBLE", regrantedAccount.SuperAdminState)
		}
		serviceTestAssertUint64(t, "重授后 SuperAdminGeneration", regrantedAccount.SuperAdminGeneration, 3)
		serviceTestAssertUint64(t, "重授后 AccountGeneration", regrantedAccount.AccountGeneration, 0)
		serviceTestAssertUint64(t, "重授后 BindingVersion", regrantedAccount.BindingVersion, 4)
		serviceTestAssertUint64(t, "重授后 EvidenceVersion", regrantedAccount.EvidenceVersion, 3)
		if !env.memberExists(serviceTestBuiltinGroupID, account.Id) {
			t.Error("重授后内置组绑定不存在; want 已自动绑定")
		}
		if env.auditCount() != 3 {
			t.Errorf("审计数 = %d; want 3", env.auditCount())
		}
		serviceTestAssertString(t, "重授审计动作", env.auditsSorted()[2].Action, _AUDIT_ACTION_SUPER_ADMIN_GRANTED)
		if env.fake.state.sessions[serviceTestSessionID].SuperAdminGeneration == regrantedAccount.SuperAdminGeneration {
			t.Error("旧会话因重授自动升权; want 旧会话代次 1 不等于当前 3，由 2.4 校验")
		}
	})

	t.Run("[BR-08/AC-20] 明确撤销立即移除内置组并保留普通会话能力", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		account.BindingVersion = 2
		session := serviceTestSession()
		session.SuperAdminGeneration = 1
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestBuiltinGroupID, account.Id)
		env.seedMember(serviceTestGroupA, account.Id)
		ineligible := serviceTestEvidence(EmploymentEvidence{}, SuperAdminIneligible, ProfileEvidence{})

		got, err := env.apply(ineligible, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss {
			t.Errorf("结论 = (%q,stopLoss=%v); want (applied,true)", got.Decision, got.StopLoss)
		}
		cleared := env.savedAccount(account.Id)
		if cleared.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			t.Errorf("超管资格 = %v; want INELIGIBLE", cleared.SuperAdminState)
		}
		serviceTestAssertUint64(t, "SuperAdminGeneration", cleared.SuperAdminGeneration, 2)
		serviceTestAssertUint64(t, "AccountGeneration", cleared.AccountGeneration, 0)
		serviceTestAssertUint64(t, "BindingVersion", cleared.BindingVersion, 3)
		if env.memberExists(serviceTestBuiltinGroupID, account.Id) {
			t.Error("明确撤销后内置组绑定仍存在; want 已移除")
		}
		if !env.memberExists(serviceTestGroupA, account.Id) {
			t.Error("明确撤销移除了普通组绑定; want 保留普通能力")
		}
		if !proto.Equal(env.fake.state.sessions[serviceTestSessionID], session) {
			t.Error("明确撤销改变了普通会话记录; want 由资格代次使旧会话失去内置组特权")
		}
		serviceTestAssertString(t, "撤销审计动作", env.onlyAudit().Action, _AUDIT_ACTION_SUPER_ADMIN_REVOKED)
	})

	t.Run("[BR-08/AC-18] 超管证据暂不可查只暂停特权并保留绑定与会话", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		account.BindingVersion = 2
		account.EvidenceVersion = 4
		session := serviceTestSession()
		session.SuperAdminGeneration = 1
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestBuiltinGroupID, account.Id)
		env.seedMember(serviceTestGroupA, account.Id)

		unavailable := serviceTestEvidence(EmploymentEvidence{}, SuperAdminUnavailable, ProfileEvidence{})
		got, err := env.apply(unavailable, 4)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss || !got.AuditRecorded {
			t.Errorf("暂不可查结论 = (%q,stopLoss=%v,audit=%v); want (applied,true,true)", got.Decision, got.StopLoss, got.AuditRecorded)
		}
		paused := env.savedAccount(account.Id)
		if paused.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE {
			t.Errorf("超管资格 = %v; want UNAVAILABLE", paused.SuperAdminState)
		}
		serviceTestAssertUint64(t, "暂挂后 SuperAdminGeneration", paused.SuperAdminGeneration, 1)
		serviceTestAssertUint64(t, "暂挂后 AccountGeneration", paused.AccountGeneration, 0)
		serviceTestAssertUint64(t, "暂挂后 BindingVersion", paused.BindingVersion, 2)
		serviceTestAssertUint64(t, "暂挂后 EvidenceVersion", paused.EvidenceVersion, 5)
		if !env.memberExists(serviceTestBuiltinGroupID, account.Id) || !env.memberExists(serviceTestGroupA, account.Id) {
			t.Error("暂不可查移除了内置组或普通组绑定; want 保留")
		}
		if !proto.Equal(env.fake.state.sessions[serviceTestSessionID], session) {
			t.Error("暂不可查改变了会话记录; want 保留有效会话、仅由资格状态暂停内置组特权")
		}
		serviceTestAssertString(t, "暂不可查审计动作", env.onlyAudit().Action, _AUDIT_ACTION_SUPER_ADMIN_UNAVAILABLE)
	})

	t.Run("[BR-08/AC-19] 重新确认超管资格恢复原特权不改资格代次", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		account.BindingVersion = 2
		account.EvidenceVersion = 4
		session := serviceTestSession()
		session.SuperAdminGeneration = 1
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedMember(serviceTestBuiltinGroupID, account.Id)
		if _, err := env.apply(
			serviceTestEvidence(EmploymentEvidence{}, SuperAdminUnavailable, ProfileEvidence{}),
			4,
		); err != nil {
			t.Fatalf("暂不可查 ApplyQualification() error = %v; want nil", err)
		}
		eligible := serviceTestEvidence(EmploymentEvidence{}, SuperAdminEligible, ProfileEvidence{})
		got, err := env.apply(eligible, 5)
		if err != nil {
			t.Fatalf("重新确认 ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || got.StopLoss || !got.AuditRecorded {
			t.Errorf("重新确认结论 = (%q,stopLoss=%v,audit=%v); want (applied,false,true)", got.Decision, got.StopLoss, got.AuditRecorded)
		}
		recovered := env.savedAccount(account.Id)
		if recovered.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			t.Errorf("恢复后超管资格 = %v; want ELIGIBLE", recovered.SuperAdminState)
		}
		serviceTestAssertUint64(t, "恢复后 SuperAdminGeneration", recovered.SuperAdminGeneration, 1)
		serviceTestAssertUint64(t, "恢复后 AccountGeneration", recovered.AccountGeneration, 0)
		serviceTestAssertUint64(t, "恢复后 BindingVersion", recovered.BindingVersion, 2)
		serviceTestAssertUint64(t, "恢复后 EvidenceVersion", recovered.EvidenceVersion, 6)
		if !env.memberExists(serviceTestBuiltinGroupID, account.Id) {
			t.Error("恢复后内置组绑定丢失; want 保留")
		}
		serviceTestAssertString(t, "恢复审计动作", env.auditsSorted()[1].Action, _AUDIT_ACTION_SUPER_ADMIN_RECOVERED)
		if session.SuperAdminGeneration != recovered.SuperAdminGeneration {
			t.Errorf("原有效会话超管代次 = %d; want 等于恢复后账号代次 %d（2.4 校验特权恢复）", session.SuperAdminGeneration, recovered.SuperAdminGeneration)
		}
		// 从未具备特权的会话签发时记录代次 0，与恢复后的资格代次 1 不匹配；会话侧裁决由 2.4 验证。
	})
}

// Test_ApplyQualification_ProfileSync 验证资料同步不覆盖人工状态、绑定和委派。
func Test_ApplyQualification_ProfileSync(t *testing.T) {
	t.Run("[BR-02/AC-06] 资料同步不覆盖人工状态、绑定或委派", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		account.ManuallyDisabled = true
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		account.BindingVersion = 3
		account.EvidenceVersion = 5
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestBuiltinGroupID, account.Id)
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		evidence := serviceTestEvidence(
			EmploymentEvidence{},
			SuperAdminEligible,
			serviceTestProfile("新姓名", "https://avatar.example/changed", "新部门", "新职位"),
		)

		got, err := env.apply(evidence, 5)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || got.StopLoss || !got.AuditRecorded {
			t.Errorf("资料同步结论 = (%q,stopLoss=%v,audit=%v); want (applied,false,true)", got.Decision, got.StopLoss, got.AuditRecorded)
		}
		updated := env.savedAccount(account.Id)
		if updated.Name != "新姓名" || updated.AvatarUrl != "https://avatar.example/changed" ||
			updated.Department != "新部门" || updated.JobTitle != "新职位" {
			t.Errorf("资料 = (%q,%q,%q,%q); want 四项均更新", updated.Name, updated.AvatarUrl, updated.Department, updated.JobTitle)
		}
		if !updated.ManuallyDisabled {
			t.Error("资料同步覆盖了人工禁用状态; want 保留 true")
		}
		if updated.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("资格状态 = %v; want ACTIVE", updated.QualificationState)
		}
		if updated.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			t.Errorf("超管资格 = %v; want ELIGIBLE 保留", updated.SuperAdminState)
		}
		serviceTestAssertUint64(t, "SuperAdminGeneration", updated.SuperAdminGeneration, 1)
		serviceTestAssertUint64(t, "AccountGeneration", updated.AccountGeneration, 0)
		serviceTestAssertUint64(t, "BindingVersion", updated.BindingVersion, 3)
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 6)
		serviceTestAssertInt64(t, "LastVerifiedAt", updated.LastVerifiedAt, account.LastVerifiedAt)
		serviceTestAssertInt64(t, "UpdatedAt", updated.UpdatedAt, now.UnixMicro())
		if !env.memberExists(serviceTestBuiltinGroupID, account.Id) || !env.memberExists(serviceTestGroupA, account.Id) {
			t.Error("资料同步改动了角色组绑定; want 保留")
		}
		if !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("资料同步改动了委派; want 保留")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 1)
		serviceTestAssertString(t, "资料同步审计动作", env.onlyAudit().Action, _AUDIT_ACTION_PROFILE_UPDATED)
	})

	t.Run("[BR-02/AC-06] 缺失的资料字段不清空已确认资料", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		account.EvidenceVersion = 2
		env.seedAccount(account)
		evidence := serviceTestEvidence(
			EmploymentEvidence{},
			SuperAdminUnavailable,
			ProfileEvidence{Name: serviceTestText("仅改姓名")},
		)
		got, err := env.apply(evidence, 2)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied {
			t.Errorf("结论 = %q; want applied", got.Decision)
		}
		updated := env.savedAccount(account.Id)
		serviceTestAssertString(t, "姓名", updated.Name, "仅改姓名")
		serviceTestAssertString(t, "头像", updated.AvatarUrl, account.AvatarUrl)
		serviceTestAssertString(t, "部门", updated.Department, account.Department)
		serviceTestAssertString(t, "职位", updated.JobTitle, account.JobTitle)
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 3)
		serviceTestAssertUint64(t, "AccountGeneration", updated.AccountGeneration, 0)
		serviceTestAssertUint64(t, "BindingVersion", updated.BindingVersion, 1)
	})
}

// Test_ApplyQualification_StaleIdempotent 验证缺失、重复、乱序和陈旧证据的幂等处理。
func Test_ApplyQualification_StaleIdempotent(t *testing.T) {
	t.Run("[BR-01/AC-02] 缺失任职证据保持状态不变", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		env.seedAccount(account)
		got, err := env.apply(
			serviceTestEvidence(EmploymentEvidence{}, SuperAdminUnavailable, ProfileEvidence{}),
			0,
		)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionUnchanged || got.AccountCreated || got.StopLoss || got.AuditRecorded {
			t.Errorf("结论 = (%q,created=%v,stopLoss=%v,audit=%v); want (unchanged,false,false,false)", got.Decision, got.AccountCreated, got.StopLoss, got.AuditRecorded)
		}
		if !proto.Equal(env.savedAccount(account.Id), account) {
			t.Errorf("缺失证据后账号 = %v; want 原样 %v", env.savedAccount(account.Id), account)
		}
		if serviceTestCountCalls(env.fake.calls, "update-account") != 0 ||
			serviceTestCountCalls(env.fake.calls, "append-audit") != 0 {
			t.Errorf("缺失证据调用 = %v; want 无 update-account/append-audit", env.fake.calls)
		}
	})

	t.Run("[BR-04/AC-09] 同一依据重复提交幂等忽略（BR-18）", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		env.seedAccount(account)
		suspended := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentSuspended, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		first, err := env.apply(suspended, 0)
		if err != nil {
			t.Fatalf("首次停用 ApplyQualification() error = %v; want nil", err)
		}
		if first.Decision != QualificationDecisionApplied {
			t.Fatalf("首次停用结论 = %q; want applied", first.Decision)
		}
		afterFirst := env.savedAccount(account.Id)
		auditCount := env.auditCount()
		callCount := len(env.fake.calls)
		again, err := env.apply(suspended, 0)
		if err != nil {
			t.Fatalf("重复 ApplyQualification() error = %v; want nil", err)
		}
		if again.Decision != QualificationDecisionStale || !proto.Equal(again.Account, afterFirst) {
			t.Errorf("重复结论 = %q account=%v; want stale 且账号不变 %v", again.Decision, again.Account, afterFirst)
		}
		if !proto.Equal(env.savedAccount(account.Id), afterFirst) || env.auditCount() != auditCount {
			t.Errorf("重复提交后账号/审计数 = %v/%d; want 原样/%d", env.savedAccount(account.Id), env.auditCount(), auditCount)
		}
		if serviceTestCountCalls(env.fake.calls[callCount:], "update-account") != 0 ||
			serviceTestCountCalls(env.fake.calls[callCount:], "append-audit") != 0 {
			t.Errorf("重复提交调用 = %v; want 无状态或审计写入", env.fake.calls[callCount:])
		}
	})

	t.Run("[BR-05/AC-11] 乱序旧离职不覆盖新确认在职", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		active := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		if _, err := env.apply(active, 0); err != nil {
			t.Fatalf("确认在职 ApplyQualification() error = %v; want nil", err)
		}
		env.clock.Advance(time.Minute)
		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(departed, 0)
		if err != nil {
			t.Fatalf("乱序离职 ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionStale {
			t.Errorf("乱序结论 = %q; want stale", got.Decision)
		}
		current := env.savedAccount(account.Id)
		if current.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("资格状态 = %v; want ACTIVE", current.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", current.AccountGeneration, 0)
		serviceTestAssertUint64(t, "EvidenceVersion", current.EvidenceVersion, 1)
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("乱序旧离职清除了绑定或委派; want 保留")
		}
		if env.auditCount() != 1 {
			t.Errorf("审计数 = %d; want 1", env.auditCount())
		}
	})

	t.Run("[BR-04/AC-09] 新依据下重复停用不改代次也不重复审计", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		env.seedAccount(account)
		suspended := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentSuspended, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		if _, err := env.apply(suspended, 0); err != nil {
			t.Fatalf("首次停用 ApplyQualification() error = %v; want nil", err)
		}
		repeat, err := env.apply(suspended, 1)
		if err != nil {
			t.Fatalf("重复停用 ApplyQualification() error = %v; want nil", err)
		}
		if repeat.Decision != QualificationDecisionUnchanged || repeat.StopLoss || repeat.AuditRecorded {
			t.Errorf("重复停用结论 = (%q,stopLoss=%v,audit=%v); want (unchanged,false,false)", repeat.Decision, repeat.StopLoss, repeat.AuditRecorded)
		}
		current := env.savedAccount(account.Id)
		serviceTestAssertUint64(t, "AccountGeneration", current.AccountGeneration, 1)
		serviceTestAssertUint64(t, "EvidenceVersion", current.EvidenceVersion, 1)
		if env.auditCount() != 1 {
			t.Errorf("审计数 = %d; want 1", env.auditCount())
		}
	})

	t.Run("[BR-05/AC-11] 新依据下重复离职不重复清理（BR-18）", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		if _, err := env.apply(departed, 0); err != nil {
			t.Fatalf("首次离职 ApplyQualification() error = %v; want nil", err)
		}
		repeat, err := env.apply(departed, 1)
		if err != nil {
			t.Fatalf("重复离职 ApplyQualification() error = %v; want nil", err)
		}
		if repeat.Decision != QualificationDecisionUnchanged || repeat.StopLoss || repeat.AuditRecorded {
			t.Errorf("重复离职结论 = (%q,stopLoss=%v,audit=%v); want (unchanged,false,false)", repeat.Decision, repeat.StopLoss, repeat.AuditRecorded)
		}
		current := env.savedAccount(account.Id)
		serviceTestAssertUint64(t, "AccountGeneration", current.AccountGeneration, 1)
		serviceTestAssertUint64(t, "BindingVersion", current.BindingVersion, 2)
		serviceTestAssertUint64(t, "EvidenceVersion", current.EvidenceVersion, 1)
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 2)
		if env.auditCount() != 1 {
			t.Errorf("审计数 = %d; want 1", env.auditCount())
		}
	})
}

// Test_ResolveLoginEligibility_Policy 验证人工禁用、停用恢复和查询期间并发事实的登录裁决。
func Test_ResolveLoginEligibility_Policy(t *testing.T) {
	t.Run("[BR-04/AC-10] 人工禁用叠加核验在职仍拒绝登录", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		account.ManuallyDisabled = true
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.setDirectory(
			serviceTestEvidence(
				EmploymentEvidence{Outcome: EmploymentActive},
				SuperAdminUnavailable,
				ProfileEvidence{},
			),
			nil,
		)

		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if got.Allowed || got.Code != pb.ErrorCode_ACCOUNT_DISABLED {
			t.Errorf("登录资格 = allowed:%v code:%v; want false/ACCOUNT_DISABLED", got.Allowed, got.Code)
		}
		updated := env.accountByID(account.Id)
		if !updated.ManuallyDisabled {
			t.Error("核验在职后 manually_disabled = false; want true")
		}
		if updated.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("资格状态 = %v; want ACTIVE", updated.QualificationState)
		}
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 1)
		serviceTestAssertInt64(t, "LastVerifiedAt", updated.LastVerifiedAt, now.UnixMicro())
		if !env.memberExists(serviceTestGroupA, account.Id) {
			t.Error("核验在职后普通绑定丢失; want 保留")
		}
		if env.auditCount() != 1 {
			t.Errorf("审计数 = %d; want 1", env.auditCount())
		}
	})

	t.Run("[BR-04/AC-09] 临时停用恢复后只能以新代次登录", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		session := serviceTestSession()
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		env.setDirectory(
			serviceTestEvidence(
				EmploymentEvidence{Outcome: EmploymentSuspended, Attribution: TenureAttributionCurrent},
				SuperAdminUnavailable,
				ProfileEvidence{},
			),
			nil,
		)

		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if got.Allowed || got.Code != pb.ErrorCode_ACCOUNT_DISABLED {
			t.Errorf("停用后登录资格 = allowed:%v code:%v; want false/ACCOUNT_DISABLED", got.Allowed, got.Code)
		}
		suspended := env.savedAccount(account.Id)
		if suspended.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED {
			t.Errorf("资格状态 = %v; want TEMPORARILY_SUSPENDED", suspended.QualificationState)
		}
		serviceTestAssertUint64(t, "停用后 AccountGeneration", suspended.AccountGeneration, 1)
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("临时停用后绑定或委派丢失; want 保留")
		}

		env.setDirectory(
			serviceTestEvidence(
				EmploymentEvidence{Outcome: EmploymentActive},
				SuperAdminUnavailable,
				ProfileEvidence{},
			),
			nil,
		)
		recovered, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("恢复后 ResolveLoginEligibility() error = %v; want nil", err)
		}
		if !recovered.Allowed {
			t.Errorf("恢复后登录资格 = allowed:%v code:%v; want allowed:true", recovered.Allowed, recovered.Code)
		}
		restored := env.savedAccount(account.Id)
		if restored.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("恢复后资格状态 = %v; want ACTIVE", restored.QualificationState)
		}
		serviceTestAssertUint64(t, "恢复后 AccountGeneration", restored.AccountGeneration, 1)
		serviceTestAssertInt64(t, "恢复后 LastVerifiedAt", restored.LastVerifiedAt, now.UnixMicro())
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("恢复后绑定或委派丢失; want 保留")
		}
		if env.fake.state.sessions[serviceTestSessionID].AccountGeneration == restored.AccountGeneration {
			t.Error("旧会话代次 = 当前账号代次; want 旧会话不再有效，由 2.4 统一校验")
		}
	})

	t.Run("[BR-01/AC-02] 查询期间落地的新事实使陈旧结果失效", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		env.seedAccount(account)
		env.setDirectory(
			serviceTestEvidence(
				EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
				SuperAdminUnavailable,
				ProfileEvidence{},
			),
			nil,
		)
		var concurrentErr error
		env.directory.onLookup = func(ctx context.Context, _, _ string) error {
			active := serviceTestEvidence(
				EmploymentEvidence{Outcome: EmploymentActive},
				SuperAdminUnavailable,
				ProfileEvidence{},
			)
			_, concurrentErr = env.apply(active, 0)
			return nil
		}

		got, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
		}
		if concurrentErr != nil {
			t.Fatalf("查询期间的并发确认 error = %v; want nil", concurrentErr)
		}
		if !got.Allowed {
			t.Errorf("登录资格 allowed = false code=%v; want true 使用较新的本地确认", got.Code)
		}
		if got.Outcome.Decision != QualificationDecisionStale {
			t.Errorf("陈旧证据结论 = %q; want %q", got.Outcome.Decision, QualificationDecisionStale)
		}
		current := env.savedAccount(account.Id)
		if current.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("资格状态 = %v; want ACTIVE", current.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", current.AccountGeneration, 0)
		serviceTestAssertUint64(t, "EvidenceVersion", current.EvidenceVersion, 1)
		if env.auditCount() != 1 {
			t.Errorf("审计数 = %d; want 1（仅较新确认产生一次审计）", env.auditCount())
		}
	})
}

// Test_ApplyQualification_EmploymentTransitions 验证任职状态迁移、离职清理、返聘与归属澄清。
func Test_ApplyQualification_EmploymentTransitions(t *testing.T) {
	t.Run("[BR-04/AC-09] 临时停用全端吊销且保留绑定与委派", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		session := serviceTestSession()
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)

		suspended := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentSuspended, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(suspended, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss || got.RequiresReview {
			t.Errorf("停用结论 = (%q,stopLoss=%v,review=%v); want (applied,true,false)", got.Decision, got.StopLoss, got.RequiresReview)
		}
		if !got.AuditRecorded || got.AuditFailure != nil {
			t.Errorf("停用审计 = recorded:%v failure:%v; want true/nil", got.AuditRecorded, got.AuditFailure)
		}
		updated := env.savedAccount(account.Id)
		if updated.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED {
			t.Errorf("资格状态 = %v; want TEMPORARILY_SUSPENDED", updated.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", updated.AccountGeneration, 1)
		serviceTestAssertUint64(t, "BindingVersion", updated.BindingVersion, 1)
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 1)
		serviceTestAssertInt64(t, "停用后 LastVerifiedAt", updated.LastVerifiedAt, account.LastVerifiedAt)
		serviceTestAssertInt64(t, "UpdatedAt", updated.UpdatedAt, now.UnixMicro())
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("停用后绑定或委派丢失; want 保留")
		}
		serviceTestAssertUint64(t, "组委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 1)
		audit := env.onlyAudit()
		serviceTestAssertString(t, "停用审计动作", audit.Action, _AUDIT_ACTION_TEMPORARILY_SUSPENDED)
		serviceTestAssertString(t, "停用审计目标 ID", audit.TargetId, account.Id)

		active := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		recovered, err := env.apply(active, 1)
		if err != nil {
			t.Fatalf("恢复 ApplyQualification() error = %v; want nil", err)
		}
		if recovered.Decision != QualificationDecisionApplied || recovered.StopLoss || recovered.RequiresReview {
			t.Errorf("恢复结论 = (%q,stopLoss=%v,review=%v); want (applied,false,false)", recovered.Decision, recovered.StopLoss, recovered.RequiresReview)
		}
		restored := env.savedAccount(account.Id)
		if restored.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("恢复后资格状态 = %v; want ACTIVE", restored.QualificationState)
		}
		serviceTestAssertUint64(t, "恢复后 AccountGeneration", restored.AccountGeneration, 1)
		serviceTestAssertUint64(t, "恢复后 EvidenceVersion", restored.EvidenceVersion, 2)
		serviceTestAssertInt64(t, "恢复后 LastVerifiedAt", restored.LastVerifiedAt, now.UnixMicro())
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("恢复后绑定或委派丢失; want 保留")
		}
		if env.fake.state.sessions[serviceTestSessionID].AccountGeneration == restored.AccountGeneration {
			t.Error("旧会话代次 = 当前账号代次; want 旧会话不复活，由 2.4 校验")
		}
		if env.auditCount() != 2 {
			t.Errorf("审计数 = %d; want 2", env.auditCount())
		}
	})

	t.Run("[BR-04/AC-10] 人工禁用标记不被飞书恢复覆盖", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		account.ManuallyDisabled = true
		env.seedAccount(account)
		active := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(active, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || got.StopLoss {
			t.Errorf("结论 = (%q,stopLoss=%v); want (applied,false)", got.Decision, got.StopLoss)
		}
		updated := env.savedAccount(account.Id)
		if !updated.ManuallyDisabled {
			t.Error("核验在职后 manually_disabled = false; want true")
		}
		if updated.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("资格状态 = %v; want ACTIVE", updated.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", updated.AccountGeneration, 0)
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 1)
		serviceTestAssertInt64(t, "LastVerifiedAt", updated.LastVerifiedAt, now.UnixMicro())
	})

	t.Run("[BR-05/AC-11] 本段离职清理普通绑定与全部委派并保留历史审计", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		account.BindingVersion = 4
		other := serviceTestOtherAccount()
		env.seedAccount(account)
		env.seedAccount(other)
		env.seedAudit(serviceTestOldAudit())
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupB, "普通组 B", "", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupC, "普通组 C", "", 1))
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupD, "普通组 D", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedMember(serviceTestGroupB, account.Id)
		env.seedMember(serviceTestGroupA, other.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupC, account.Id)
		env.seedDelegate(serviceTestGroupD, other.Id)

		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(departed, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss || got.RequiresReview || !got.AuditRecorded {
			t.Errorf("离职结论 = (%q,stopLoss=%v,review=%v,audit=%v); want (applied,true,false,true)", got.Decision, got.StopLoss, got.RequiresReview, got.AuditRecorded)
		}
		if want := []string{serviceTestGroupA, serviceTestGroupB}; !reflect.DeepEqual(got.RemovedGroupIDs, want) {
			t.Errorf("移除绑定组 = %v; want %v", got.RemovedGroupIDs, want)
		}
		if want := []string{serviceTestGroupA, serviceTestGroupC}; !reflect.DeepEqual(got.RemovedDelegateGroupIDs, want) {
			t.Errorf("移除委派组 = %v; want %v", got.RemovedDelegateGroupIDs, want)
		}
		if want := []string{serviceTestGroupA, serviceTestGroupC}; !reflect.DeepEqual(got.BumpedDelegationGroupIDs, want) {
			t.Errorf("推进委派版本的组 = %v; want %v", got.BumpedDelegationGroupIDs, want)
		}
		updated := env.savedAccount(account.Id)
		if updated.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("资格状态 = %v; want DEPARTED", updated.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", updated.AccountGeneration, 1)
		serviceTestAssertUint64(t, "BindingVersion", updated.BindingVersion, 5)
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 1)
		serviceTestAssertInt64(t, "离职后 LastVerifiedAt", updated.LastVerifiedAt, account.LastVerifiedAt)
		serviceTestAssertInt64(t, "UpdatedAt", updated.UpdatedAt, now.UnixMicro())
		if env.memberExists(serviceTestGroupA, account.Id) || env.memberExists(serviceTestGroupB, account.Id) {
			t.Error("目标账号普通绑定仍存在; want 已清除")
		}
		if !env.memberExists(serviceTestGroupA, other.Id) {
			t.Error("其他账号的普通绑定被误删; want 保留")
		}
		if env.delegateExists(serviceTestGroupA, account.Id) || env.delegateExists(serviceTestGroupC, account.Id) {
			t.Error("目标账号委派仍存在; want 已清除")
		}
		if !env.delegateExists(serviceTestGroupD, other.Id) {
			t.Error("其他账号的委派被误删; want 保留")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 2)
		serviceTestAssertUint64(t, "组 C 委派版本", env.groupByID(serviceTestGroupC).DelegationVersion, 2)
		serviceTestAssertUint64(t, "组 D 委派版本", env.groupByID(serviceTestGroupD).DelegationVersion, 1)
		serviceTestAssertUint64(t, "组 A 权限项版本", env.groupByID(serviceTestGroupA).PermissionVersion, 1)
		serviceTestAssertInt64(t, "组 A 更新时间", env.groupByID(serviceTestGroupA).UpdatedAt, now.UnixMicro())
		if env.auditCount() != 2 {
			t.Fatalf("审计数 = %d; want 2", env.auditCount())
		}
		if !proto.Equal(env.fake.state.audits[serviceTestOldAuditID], serviceTestOldAudit()) {
			t.Error("历史审计被改写或删除; want 保留")
		}
		var currentAudit *pb.AdminAuditModel
		for _, audit := range env.auditsSorted() {
			if audit.Id != serviceTestOldAuditID {
				currentAudit = audit
			}
		}
		if currentAudit == nil {
			t.Fatal("未找到离职审计")
		}
		serviceTestAssertString(t, "离职审计动作", currentAudit.Action, _AUDIT_ACTION_DEPARTED)
		serviceTestAssertString(t, "离职审计目标", currentAudit.TargetId, account.Id)
		serviceTestAssertString(t, "离职审计链路", currentAudit.TraceId, serviceTestTraceID)
		before := serviceTestAssertAuditRecord(t, currentAudit.BeforeSnapshot, 0, 0)
		after := serviceTestAssertAuditRecord(t, currentAudit.AfterSnapshot, 1, 1)
		if !reflect.DeepEqual(before.GroupIDs, []string{serviceTestGroupA, serviceTestGroupB}) {
			t.Errorf("审计前绑定 = %v; want [A B]", before.GroupIDs)
		}
		if len(after.GroupIDs) != 0 || len(after.DelegatedGroupIDs) != 0 {
			t.Errorf("审计后绑定/委派 = %v/%v; want 空", after.GroupIDs, after.DelegatedGroupIDs)
		}
		serviceTestAssertString(t, "审计后资格", after.QualificationState, "ADMIN_QUALIFICATION_STATE_DEPARTED")
	})

	t.Run("[BR-05/AC-12] 返聘在职不恢复旧绑定、旧委派与旧会话", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		session := serviceTestSession()
		env.seedAccount(account)
		env.seedSession(session)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		if _, err := env.apply(departed, 0); err != nil {
			t.Fatalf("离职 ApplyQualification() error = %v; want nil", err)
		}
		active := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(active, 1)
		if err != nil {
			t.Fatalf("返聘 ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || got.StopLoss {
			t.Errorf("返聘结论 = (%q,stopLoss=%v); want (applied,false)", got.Decision, got.StopLoss)
		}
		restored := env.savedAccount(account.Id)
		if restored.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("返聘资格状态 = %v; want ACTIVE", restored.QualificationState)
		}
		serviceTestAssertUint64(t, "返聘后 AccountGeneration", restored.AccountGeneration, 1)
		serviceTestAssertUint64(t, "返聘后 BindingVersion", restored.BindingVersion, 2)
		serviceTestAssertUint64(t, "返聘后 EvidenceVersion", restored.EvidenceVersion, 2)
		serviceTestAssertInt64(t, "返聘后 LastVerifiedAt", restored.LastVerifiedAt, now.UnixMicro())
		if env.memberExists(serviceTestGroupA, account.Id) || env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("返聘恢复了旧绑定或旧委派; want 保持清除")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 2)
		if env.fake.state.sessions[serviceTestSessionID].AccountGeneration == restored.AccountGeneration {
			t.Error("返聘使旧会话重新有效; want 旧会话代次保持陈旧，由 2.4 校验")
		}
		env.setDirectory(active, nil)
		eligibility, err := env.service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
		if err != nil {
			t.Fatalf("返聘后 ResolveLoginEligibility() error = %v; want nil", err)
		}
		if !eligibility.Allowed {
			t.Errorf("返聘后登录资格 = allowed:%v code:%v; want allowed:true", eligibility.Allowed, eligibility.Code)
		}
	})

	t.Run("[BR-06/AC-14] 归属未明先吊销并保留绑定且保持待复核", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		pending := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionUnknown},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(pending, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss || !got.RequiresReview || !got.AuditRecorded {
			t.Errorf("待归属结论 = (%q,stopLoss=%v,review=%v,audit=%v); want (applied,true,true,true)", got.Decision, got.StopLoss, got.RequiresReview, got.AuditRecorded)
		}
		updated := env.savedAccount(account.Id)
		if updated.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING {
			t.Errorf("资格状态 = %v; want ATTRIBUTION_PENDING", updated.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", updated.AccountGeneration, 1)
		serviceTestAssertUint64(t, "BindingVersion", updated.BindingVersion, 1)
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 1)
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("待归属阶段清除了绑定或委派; want 暂不清理")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 1)
		serviceTestAssertString(t, "待归属审计动作", env.onlyAudit().Action, _AUDIT_ACTION_ATTRIBUTION_PENDING)

		previous := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionPrevious},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		clarified, err := env.apply(previous, 1)
		if err != nil {
			t.Fatalf("澄清为旧通知 ApplyQualification() error = %v; want nil", err)
		}
		if clarified.Decision != QualificationDecisionApplied || clarified.StopLoss || clarified.RequiresReview {
			t.Errorf("澄清结论 = (%q,stopLoss=%v,review=%v); want (applied,false,false)", clarified.Decision, clarified.StopLoss, clarified.RequiresReview)
		}
		restored := env.savedAccount(account.Id)
		if restored.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("澄清后资格状态 = %v; want ACTIVE", restored.QualificationState)
		}
		serviceTestAssertUint64(t, "澄清后 AccountGeneration", restored.AccountGeneration, 1)
		serviceTestAssertUint64(t, "澄清后 BindingVersion", restored.BindingVersion, 1)
		serviceTestAssertUint64(t, "澄清后 EvidenceVersion", restored.EvidenceVersion, 2)
		serviceTestAssertInt64(t, "澄清为旧通知不刷新 LastVerifiedAt", restored.LastVerifiedAt, account.LastVerifiedAt)
		if env.auditCount() != 2 {
			t.Errorf("审计数 = %d; want 2", env.auditCount())
		}
		serviceTestAssertString(t, "证据归属澄清审计动作", env.auditsSorted()[1].Action, _AUDIT_ACTION_ATTRIBUTION_CLEARED)
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("证实旧通知后本段绑定或委派丢失; want 保留")
		}

		active := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentActive},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		verified, err := env.apply(active, 2)
		if err != nil {
			t.Fatalf("澄清后确认在职 ApplyQualification() error = %v; want nil", err)
		}
		if verified.Decision != QualificationDecisionApplied || verified.StopLoss || verified.RequiresReview {
			t.Errorf("确认在职结论 = (%q,stopLoss=%v,review=%v); want (applied,false,false)", verified.Decision, verified.StopLoss, verified.RequiresReview)
		}
		reverified := env.savedAccount(account.Id)
		serviceTestAssertUint64(t, "重新确认后 AccountGeneration", reverified.AccountGeneration, 1)
		serviceTestAssertUint64(t, "重新确认后 EvidenceVersion", reverified.EvidenceVersion, 3)
		serviceTestAssertInt64(t, "重新确认后 LastVerifiedAt", reverified.LastVerifiedAt, now.UnixMicro())
		serviceTestAssertString(t, "重新确认审计动作", env.auditsSorted()[2].Action, _AUDIT_ACTION_ACTIVE_CONFIRMED)
	})

	t.Run("[BR-06/AC-14] 待归属后证实本段离职才清理", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		pending := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionUnknown},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		if _, err := env.apply(pending, 0); err != nil {
			t.Fatalf("待归属 ApplyQualification() error = %v; want nil", err)
		}
		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(departed, 1)
		if err != nil {
			t.Fatalf("证实本段离职 ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss || got.RequiresReview {
			t.Errorf("证实本段结论 = (%q,stopLoss=%v,review=%v); want (applied,true,false)", got.Decision, got.StopLoss, got.RequiresReview)
		}
		if got.RemovedGroupIDs == nil || len(got.RemovedGroupIDs) != 1 || got.RemovedGroupIDs[0] != serviceTestGroupA {
			t.Errorf("移除绑定组 = %v; want [%s]", got.RemovedGroupIDs, serviceTestGroupA)
		}
		cleaned := env.savedAccount(account.Id)
		if cleaned.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("资格状态 = %v; want DEPARTED", cleaned.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", cleaned.AccountGeneration, 2)
		serviceTestAssertUint64(t, "BindingVersion", cleaned.BindingVersion, 2)
		serviceTestAssertUint64(t, "EvidenceVersion", cleaned.EvidenceVersion, 2)
		if env.memberExists(serviceTestGroupA, account.Id) || env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("证实本段离职后绑定或委派仍存在; want 已清理")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 2)
	})

	t.Run("[BR-06/AC-13] 已证上一段任职的离职通知仅审计", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		account.EvidenceVersion = 3
		account.BindingVersion = 2
		session := serviceTestSession()
		env.seedAccount(account)
		env.seedSession(session)
		env.seedAudit(serviceTestOldAudit())
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		oldNotice := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionPrevious},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(oldNotice, 3)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionOldNoticeIgnored || got.StopLoss || got.RequiresReview || !got.AuditRecorded {
			t.Errorf("旧通知结论 = (%q,stopLoss=%v,review=%v,audit=%v); want (old_notice_ignored,false,false,true)", got.Decision, got.StopLoss, got.RequiresReview, got.AuditRecorded)
		}
		if !proto.Equal(env.savedAccount(account.Id), account) {
			t.Errorf("旧通知后账号 = %v; want 原样 %v", env.savedAccount(account.Id), account)
		}
		if !env.memberExists(serviceTestGroupA, account.Id) || !env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("旧通知清除了当前绑定或委派; want 保留")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 1)
		if !proto.Equal(env.fake.state.sessions[serviceTestSessionID], session) {
			t.Error("旧通知改变了会话; want 保留")
		}
		if env.auditCount() != 2 {
			t.Fatalf("审计数 = %d; want 2", env.auditCount())
		}
		var noticeAudit *pb.AdminAuditModel
		for _, audit := range env.auditsSorted() {
			if audit.Id != serviceTestOldAuditID {
				noticeAudit = audit
			}
		}
		if noticeAudit == nil {
			t.Fatal("未找到旧通知审计")
		}
		serviceTestAssertString(t, "旧通知审计动作", noticeAudit.Action, _AUDIT_ACTION_OLD_NOTICE_IGNORED)
		if noticeAudit.BeforeSnapshot != noticeAudit.AfterSnapshot {
			t.Errorf("旧通知前后快照不一致; want 相同\nbefore=%s\nafter=%s", noticeAudit.BeforeSnapshot, noticeAudit.AfterSnapshot)
		}
		serviceTestAssertString(t, "旧通知审计目标", noticeAudit.TargetId, account.Id)
	})
}

// Test_ApplyQualification_AuditOrdering 验证自动止损先提交后审计且审计失败不回滚状态。
func Test_ApplyQualification_AuditOrdering(t *testing.T) {
	t.Run("[BR-18/AC-48] 自动止损先提交权威状态再追加审计", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		env.seedAccount(account)
		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(departed, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if !got.AuditRecorded || got.AuditFailure != nil {
			t.Errorf("审计结果 = recorded:%v failure:%v; want true/nil", got.AuditRecorded, got.AuditFailure)
		}
		wantCalls := []string{
			"begin-write", "lock", "snapshot", "update-account", "commit",
			"begin-write", "lock", "snapshot", "append-audit", "commit",
		}
		if !reflect.DeepEqual(env.fake.calls, wantCalls) {
			t.Errorf("调用顺序 = %v; want %v", env.fake.calls, wantCalls)
		}
		audit := env.onlyAudit()
		serviceTestAssertString(t, "审计来源", audit.Source, "directory_test")
		serviceTestAssertString(t, "审计操作人类型", audit.ActorType, "system")
		serviceTestAssertString(t, "审计操作人 ID", audit.ActorId, "feishu_directory")
		serviceTestAssertString(t, "审计动作", audit.Action, _AUDIT_ACTION_DEPARTED)
		serviceTestAssertString(t, "审计目标类型", audit.TargetType, "account")
		serviceTestAssertString(t, "审计目标 ID", audit.TargetId, account.Id)
		serviceTestAssertString(t, "审计链路", audit.TraceId, serviceTestTraceID)
		serviceTestAssertInt64(t, "审计发生时间", audit.OccurredAt, now.UnixMicro())
		before := serviceTestAssertAuditRecord(t, audit.BeforeSnapshot, 0, 0)
		after := serviceTestAssertAuditRecord(t, audit.AfterSnapshot, 1, 1)
		serviceTestAssertString(t, "审计前资格", before.QualificationState, "ADMIN_QUALIFICATION_STATE_ACTIVE")
		serviceTestAssertString(t, "审计后资格", after.QualificationState, "ADMIN_QUALIFICATION_STATE_DEPARTED")
	})

	t.Run("[BR-18/AC-48] 自动止损审计失败不回滚权威状态", func(t *testing.T) {
		now := serviceTestNow()
		env := newServiceTestEnv(t, now)
		account := serviceTestAccount()
		account.BindingVersion = 4
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestGroupA, "普通组 A", "", 1))
		env.seedMember(serviceTestGroupA, account.Id)
		env.seedDelegate(serviceTestGroupA, account.Id)
		injected := errors.New("注入审计存储失败")
		env.fake.auditErr = injected
		departed := serviceTestEvidence(
			EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
			SuperAdminUnavailable,
			ProfileEvidence{},
		)
		got, err := env.apply(departed, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil（审计失败不回滚止损）", err)
		}
		if got.Decision != QualificationDecisionApplied || !got.StopLoss {
			t.Errorf("结论 = (%q,stopLoss=%v); want (applied,true)", got.Decision, got.StopLoss)
		}
		if got.AuditRecorded || got.AuditFailure == nil {
			t.Errorf("审计结果 = recorded:%v failure:%v; want false/非 nil", got.AuditRecorded, got.AuditFailure)
		}
		if !errors.Is(got.AuditFailure, injected) {
			t.Errorf("AuditFailure = %v; want 保留注入错误链", got.AuditFailure)
		}
		current := env.savedAccount(account.Id)
		if current.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("资格状态 = %v; want DEPARTED 已生效", current.QualificationState)
		}
		serviceTestAssertUint64(t, "AccountGeneration", current.AccountGeneration, 1)
		serviceTestAssertUint64(t, "BindingVersion", current.BindingVersion, 5)
		serviceTestAssertUint64(t, "EvidenceVersion", current.EvidenceVersion, 1)
		if env.memberExists(serviceTestGroupA, account.Id) || env.delegateExists(serviceTestGroupA, account.Id) {
			t.Error("审计失败后绑定或委派清理未生效; want 已清理")
		}
		serviceTestAssertUint64(t, "组 A 委派版本", env.groupByID(serviceTestGroupA).DelegationVersion, 2)
		if env.auditCount() != 0 {
			t.Errorf("审计数 = %d; want 0", env.auditCount())
		}
		if serviceTestCountCalls(env.fake.calls, "commit") != 1 ||
			serviceTestCountCalls(env.fake.calls, "rollback") != 1 {
			t.Errorf("调用序列 = %v; want 权威状态提交一次、审计事务回滚一次", env.fake.calls)
		}
	})

	t.Run("[BR-18/AC-48] 明确撤销超管审计失败仍移除内置组", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		account.BindingVersion = 2
		env.seedAccount(account)
		env.seedGroup(serviceTestRoleGroup(serviceTestBuiltinGroupID, "内置超管组", "super_admin", 1))
		env.seedMember(serviceTestBuiltinGroupID, account.Id)
		env.fake.auditErr = errors.New("注入超管撤销审计失败")
		ineligible := serviceTestEvidence(EmploymentEvidence{}, SuperAdminIneligible, ProfileEvidence{})
		got, err := env.apply(ineligible, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if !got.StopLoss || got.AuditRecorded || got.AuditFailure == nil {
			t.Errorf("结论 = (stopLoss=%v,auditRecorded=%v,auditFailure=%v); want true/false/非 nil", got.StopLoss, got.AuditRecorded, got.AuditFailure)
		}
		current := env.savedAccount(account.Id)
		if current.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			t.Errorf("超管资格 = %v; want INELIGIBLE", current.SuperAdminState)
		}
		serviceTestAssertUint64(t, "SuperAdminGeneration", current.SuperAdminGeneration, 2)
		serviceTestAssertUint64(t, "BindingVersion", current.BindingVersion, 3)
		if env.memberExists(serviceTestBuiltinGroupID, account.Id) {
			t.Error("审计失败后内置组绑定仍存在; want 已移除")
		}
		if env.auditCount() != 0 {
			t.Errorf("审计数 = %d; want 0", env.auditCount())
		}
	})

	t.Run("[BR-02/AC-06] 资料同步不等审计失败", func(t *testing.T) {
		env := newServiceTestEnv(t, serviceTestNow())
		account := serviceTestAccount()
		env.seedAccount(account)
		env.fake.auditErr = errors.New("注入资料同步审计失败")
		evidence := serviceTestEvidence(
			EmploymentEvidence{},
			SuperAdminUnavailable,
			serviceTestProfile("审计失败后姓名", "https://avatar.example/audit-fail", "审计失败后部门", "审计失败后职位"),
		)
		got, err := env.apply(evidence, 0)
		if err != nil {
			t.Fatalf("ApplyQualification() error = %v; want nil", err)
		}
		if got.Decision != QualificationDecisionApplied || got.AuditRecorded || got.AuditFailure == nil {
			t.Errorf("结论 = (decision=%q,auditRecorded=%v,auditFailure=%v); want applied/false/非 nil", got.Decision, got.AuditRecorded, got.AuditFailure)
		}
		updated := env.savedAccount(account.Id)
		serviceTestAssertString(t, "姓名", updated.Name, "审计失败后姓名")
		serviceTestAssertUint64(t, "EvidenceVersion", updated.EvidenceVersion, 1)
		if env.auditCount() != 0 {
			t.Errorf("审计数 = %d; want 0", env.auditCount())
		}
	})
}

// Test_ApplyQualification_SQLitePersistence 验证资格写入在 SQLite 适配层上真实落库。
func Test_ApplyQualification_SQLitePersistence(t *testing.T) {
	now := serviceTestNow()
	store, pool := openStoreTestSQLiteAdminStore(t, now)
	db := pool.Get("store-test").DB()
	if db == nil {
		t.Fatal("SQLite 测试库句柄未就绪")
	}
	account := serviceTestAccount()
	account.BindingVersion = 4
	insertStoreTestAccount(t, db, account)
	insertStoreTestRow(t, db, "admin_role_groups", map[string]any{
		"id":                 serviceTestGroupA,
		"tenant_key":         serviceTestTenant,
		"name":               "普通组 A",
		"builtin_key":        nil,
		"enabled":            true,
		"permission_version": 1,
		"delegation_version": 1,
		"created_at":         storeTestDBTimeArg(now.Add(-24 * time.Hour).UnixMicro()),
		"updated_at":         storeTestDBTimeArg(now.Add(-time.Minute).UnixMicro()),
	})
	insertStoreTestRow(t, db, "admin_group_members", map[string]any{
		"tenant_key": serviceTestTenant,
		"group_id":   serviceTestGroupA,
		"account_id": account.Id,
		"created_at": storeTestDBTimeArg(now.Add(-time.Hour).UnixMicro()),
	})
	insertStoreTestRow(t, db, "admin_group_delegates", map[string]any{
		"tenant_key": serviceTestTenant,
		"group_id":   serviceTestGroupA,
		"account_id": account.Id,
		"created_at": storeTestDBTimeArg(now.Add(-time.Hour).UnixMicro()),
	})
	service, err := newQualificationService(store, nil)
	if err != nil {
		t.Fatalf("newQualificationService() error = %v", err)
	}
	ids := &serviceTestIDs{}
	service.newID = ids.Next
	departed := serviceTestEvidence(
		EmploymentEvidence{Outcome: EmploymentDeparted, Attribution: TenureAttributionCurrent},
		SuperAdminUnavailable,
		ProfileEvidence{},
	)
	got, err := service.ApplyQualification(
		context.Background(),
		serviceTestObservation(departed, 0),
	)
	if err != nil {
		t.Fatalf("ApplyQualification() error = %v; want nil", err)
	}
	if got.Decision != QualificationDecisionApplied || !got.StopLoss || !got.AuditRecorded {
		t.Errorf("结论 = (%q,stopLoss=%v,audit=%v); want (applied,true,true)", got.Decision, got.StopLoss, got.AuditRecorded)
	}
	var (
		gotAccount      *pb.AdminAccountModel
		gotDelegation   uint64
		memberRows      int
		delegateRows    int
		snapshotReadErr error
	)
	snapshotReadErr = store.withTenantReadSnapshot(
		context.Background(),
		serviceTestTenant,
		func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			for _, item := range snapshot.Accounts {
				if item.Id == account.Id {
					gotAccount = proto.Clone(item).(*pb.AdminAccountModel)
				}
			}
			for _, group := range snapshot.RoleGroups {
				if group.Id == serviceTestGroupA {
					gotDelegation = group.DelegationVersion
				}
			}
			for _, member := range snapshot.GroupMembers {
				if member.AccountId == account.Id {
					memberRows++
				}
			}
			for _, delegate := range snapshot.GroupDelegates {
				if delegate.AccountId == account.Id {
					delegateRows++
				}
			}
			return nil
		},
	)
	if snapshotReadErr != nil {
		t.Fatalf("withTenantReadSnapshot() error = %v; want nil", snapshotReadErr)
	}
	if gotAccount == nil {
		t.Fatal("SQLite 快照未找到目标账号")
	}
	if gotAccount.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
		t.Errorf("资格状态 = %v; want DEPARTED", gotAccount.QualificationState)
	}
	serviceTestAssertUint64(t, "AccountGeneration", gotAccount.AccountGeneration, 1)
	serviceTestAssertUint64(t, "BindingVersion", gotAccount.BindingVersion, 5)
	serviceTestAssertUint64(t, "EvidenceVersion", gotAccount.EvidenceVersion, 1)
	serviceTestAssertInt64(t, "UpdatedAt", gotAccount.UpdatedAt, now.UnixMicro())
	if memberRows != 0 || delegateRows != 0 {
		t.Errorf("SQLite 绑定/委派行数 = %d/%d; want 0/0", memberRows, delegateRows)
	}
	serviceTestAssertUint64(t, "组 A 委派版本", gotDelegation, 2)
	var auditCount int64
	if err := db.WithContext(context.Background()).
		Table("admin_audits").
		Where("tenant_key = ? AND action = ?", serviceTestTenant, _AUDIT_ACTION_DEPARTED).
		Count(&auditCount).Error; err != nil {
		t.Fatalf("查询 SQLite 审计失败: %v", err)
	}
	if auditCount != 1 {
		t.Errorf("SQLite 离职审计数 = %d; want 1", auditCount)
	}
}

// Test_ResolveLoginEligibility_SQLiteFirstLogin 验证首次登录建号在 SQLite 适配层真实落库。
func Test_ResolveLoginEligibility_SQLiteFirstLogin(t *testing.T) {
	now := serviceTestNow()
	store, pool := openStoreTestSQLiteAdminStore(t, now)
	db := pool.Get("store-test").DB()
	if db == nil {
		t.Fatal("SQLite 测试库句柄未就绪")
	}
	directory := &serviceTestDirectory{}
	evidence := serviceTestEvidence(
		EmploymentEvidence{Outcome: EmploymentActive},
		SuperAdminUnavailable,
		serviceTestProfile("SQLite 姓名", "https://avatar.example/sqlite", "SQLite 部门", "SQLite 职位"),
	)
	directory.evidence = evidence
	service, err := newQualificationService(store, directory)
	if err != nil {
		t.Fatalf("newQualificationService() error = %v", err)
	}
	ids := &serviceTestIDs{}
	service.newID = ids.Next
	got, err := service.ResolveLoginEligibility(context.Background(), serviceTestLoginIdentity())
	if err != nil {
		t.Fatalf("ResolveLoginEligibility() error = %v; want nil", err)
	}
	if !got.Allowed || !got.AccountCreated || got.Account == nil {
		t.Errorf("登录资格 = allowed:%v created:%v account:%v; want true/true/非 nil", got.Allowed, got.AccountCreated, got.Account)
	}
	var gotAccount *pb.AdminAccountModel
	readErr := store.withTenantReadSnapshot(
		context.Background(),
		serviceTestTenant,
		func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			for _, item := range snapshot.Accounts {
				if item.UnionId == serviceTestUnionID {
					gotAccount = proto.Clone(item).(*pb.AdminAccountModel)
				}
			}
			return nil
		},
	)
	if readErr != nil {
		t.Fatalf("withTenantReadSnapshot() error = %v; want nil", readErr)
	}
	if gotAccount == nil {
		t.Fatal("SQLite 中未找到首次登录创建的账号")
	}
	if gotAccount.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
		t.Errorf("资格状态 = %v; want ACTIVE", gotAccount.QualificationState)
	}
	serviceTestAssertString(t, "姓名", gotAccount.Name, "SQLite 姓名")
	serviceTestAssertString(t, "头像", gotAccount.AvatarUrl, "https://avatar.example/sqlite")
	serviceTestAssertString(t, "部门", gotAccount.Department, "SQLite 部门")
	serviceTestAssertString(t, "职位", gotAccount.JobTitle, "SQLite 职位")
	serviceTestAssertUint64(t, "EvidenceVersion", gotAccount.EvidenceVersion, 1)
	serviceTestAssertUint64(t, "BindingVersion", gotAccount.BindingVersion, 1)
	serviceTestAssertInt64(t, "LastVerifiedAt", gotAccount.LastVerifiedAt, now.UnixMicro())
	var auditCount int64
	if err := db.WithContext(context.Background()).
		Table("admin_audits").
		Where("tenant_key = ? AND action = ?", serviceTestTenant, _AUDIT_ACTION_ACCOUNT_CREATED).
		Count(&auditCount).Error; err != nil {
		t.Fatalf("查询 SQLite 审计失败: %v", err)
	}
	if auditCount != 1 {
		t.Errorf("SQLite 建号审计数 = %d; want 1", auditCount)
	}
}

// Test_ApplyQualification_SQLiteSuperAdminGrant 验证超管授予写入内置组绑定与版本。
func Test_ApplyQualification_SQLiteSuperAdminGrant(t *testing.T) {
	now := serviceTestNow()
	store, pool := openStoreTestSQLiteAdminStore(t, now)
	db := pool.Get("store-test").DB()
	if db == nil {
		t.Fatal("SQLite 测试库句柄未就绪")
	}
	account := serviceTestAccount()
	insertStoreTestAccount(t, db, account)
	insertStoreTestRow(t, db, "admin_role_groups", map[string]any{
		"id":                 serviceTestBuiltinGroupID,
		"tenant_key":         serviceTestTenant,
		"name":               "内置超管组",
		"builtin_key":        "super_admin",
		"enabled":            true,
		"permission_version": 1,
		"delegation_version": 1,
		"created_at":         storeTestDBTimeArg(now.Add(-24 * time.Hour).UnixMicro()),
		"updated_at":         storeTestDBTimeArg(now.Add(-time.Minute).UnixMicro()),
	})
	service, err := newQualificationService(store, nil)
	if err != nil {
		t.Fatalf("newQualificationService() error = %v", err)
	}
	ids := &serviceTestIDs{}
	service.newID = ids.Next
	eligible := serviceTestEvidence(EmploymentEvidence{}, SuperAdminEligible, ProfileEvidence{})
	got, err := service.ApplyQualification(
		context.Background(),
		serviceTestObservation(eligible, 0),
	)
	if err != nil {
		t.Fatalf("ApplyQualification() error = %v; want nil", err)
	}
	if got.Decision != QualificationDecisionApplied || got.StopLoss || !got.AuditRecorded {
		t.Errorf("结论 = (%q,stopLoss=%v,audit=%v); want (applied,false,true)", got.Decision, got.StopLoss, got.AuditRecorded)
	}
	var (
		gotAccount  *pb.AdminAccountModel
		memberships int
		readErr     error
	)
	readErr = store.withTenantReadSnapshot(
		context.Background(),
		serviceTestTenant,
		func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			for _, item := range snapshot.Accounts {
				if item.Id == account.Id {
					gotAccount = proto.Clone(item).(*pb.AdminAccountModel)
				}
			}
			for _, member := range snapshot.GroupMembers {
				if member.AccountId == account.Id && member.GroupId == serviceTestBuiltinGroupID {
					memberships++
				}
			}
			return nil
		},
	)
	if readErr != nil {
		t.Fatalf("withTenantReadSnapshot() error = %v; want nil", readErr)
	}
	if gotAccount == nil {
		t.Fatal("SQLite 快照未找到目标账号")
	}
	if gotAccount.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
		t.Errorf("超管资格 = %v; want ELIGIBLE", gotAccount.SuperAdminState)
	}
	serviceTestAssertUint64(t, "SuperAdminGeneration", gotAccount.SuperAdminGeneration, 1)
	serviceTestAssertUint64(t, "BindingVersion", gotAccount.BindingVersion, 2)
	serviceTestAssertUint64(t, "EvidenceVersion", gotAccount.EvidenceVersion, 1)
	if memberships != 1 {
		t.Errorf("SQLite 内置组绑定数 = %d; want 1", memberships)
	}
	var auditCount int64
	if err := db.WithContext(context.Background()).
		Table("admin_audits").
		Where("tenant_key = ? AND action = ?", serviceTestTenant, _AUDIT_ACTION_SUPER_ADMIN_GRANTED).
		Count(&auditCount).Error; err != nil {
		t.Fatalf("查询 SQLite 审计失败: %v", err)
	}
	if auditCount != 1 {
		t.Errorf("SQLite 超管授予审计数 = %d; want 1", auditCount)
	}
}
