package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

const reviewTestTenant = "tenant-review"

func reviewTestNow() time.Time {
	return time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
}

func reviewTestAccountID(index int) string {
	return fmt.Sprintf("%032x", 0x100000+index)
}

func reviewTestSessionID(index int) string {
	return fmt.Sprintf("%032x", 0x200000+index)
}

func reviewTestGroupID(index int) string {
	return fmt.Sprintf("%032x", 0x300000+index)
}

func reviewTestMicros(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMicro()
}

// reviewTestClock 是互斥保护的受控时钟，可被多个复核协程并发读取。
type reviewTestClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回受控时钟的当前时间。
func (c *reviewTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 前进受控时钟。
func (c *reviewTestClock) Advance(delta time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(delta)
	c.mu.Unlock()
}

// Set 把受控时钟设置到指定时刻。
func (c *reviewTestClock) Set(at time.Time) {
	c.mu.Lock()
	c.now = at
	c.mu.Unlock()
}

// reviewTestIDs 生成互不冲突的 32 位小写十六进制内部 ID。
type reviewTestIDs struct {
	next atomic.Uint64
}

// Next 返回下一个 32 位小写十六进制确定性内部 ID。
func (g *reviewTestIDs) Next() (string, error) {
	return fmt.Sprintf("%032x", g.next.Add(1)), nil
}

// reviewTestState 是复核用例共享的已提交持久状态。
type reviewTestState struct {
	accounts         map[string]*pb.AdminAccountModel
	groups           map[string]*pb.AdminRoleGroupModel
	members          map[string]*pb.AdminGroupMemberModel
	delegates        map[string]*pb.AdminGroupDelegateModel
	sessions         map[string]*pb.AdminSessionModel
	audits           map[string]*pb.AdminAuditModel
	works            map[string]*pb.AdminReviewWorkItemModel
	securityStates   []*pb.AdminSecurityStateModel
	securityEvidence []*pb.AdminSecurityEvidenceModel
}

func newReviewTestState() *reviewTestState {
	return &reviewTestState{
		accounts:  make(map[string]*pb.AdminAccountModel),
		groups:    make(map[string]*pb.AdminRoleGroupModel),
		members:   make(map[string]*pb.AdminGroupMemberModel),
		delegates: make(map[string]*pb.AdminGroupDelegateModel),
		sessions:  make(map[string]*pb.AdminSessionModel),
		audits:    make(map[string]*pb.AdminAuditModel),
		works:     make(map[string]*pb.AdminReviewWorkItemModel),
	}
}

func reviewTestRelationKey(tenant, left, right string) string {
	return tenant + "|" + left + "|" + right
}

func reviewTestWorkKey(tenant, unionID string, reason pb.AdminReviewReason) string {
	return tenant + "|" + unionID + "|" + reason.String()
}

// reviewTestShallowClone 复制状态容器；写入原语必须替换为新对象，读路径只读共享对象。
// 这样 500 人规模用例不必在每个事务里深拷贝全部账号和会话。
func (s *reviewTestState) shallowClone() *reviewTestState {
	cloned := newReviewTestState()
	for key, account := range s.accounts {
		cloned.accounts[key] = account
	}
	for key, group := range s.groups {
		cloned.groups[key] = group
	}
	for key, member := range s.members {
		cloned.members[key] = member
	}
	for key, delegate := range s.delegates {
		cloned.delegates[key] = delegate
	}
	for key, session := range s.sessions {
		cloned.sessions[key] = session
	}
	for key, audit := range s.audits {
		cloned.audits[key] = audit
	}
	for key, work := range s.works {
		cloned.works[key] = work
	}
	cloned.securityStates = append(cloned.securityStates, s.securityStates...)
	cloned.securityEvidence = append(cloned.securityEvidence, s.securityEvidence...)
	return cloned
}

// reviewTestFake 实现租户事务、资格写原语和复核工作项租约原语。
type reviewTestFake struct {
	mu      sync.Mutex
	writeMu sync.Mutex
	state   *reviewTestState
	calls   []string
	// beforeWrite 在每次写事务 begin 时调用，用于模拟锁等待/落库耗时推进受控时钟。
	beforeWrite func()
}

func (f *reviewTestFake) record(event string) {
	f.mu.Lock()
	f.calls = append(f.calls, event)
	f.mu.Unlock()
}

func (f *reviewTestFake) stateClone() *reviewTestState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.shallowClone()
}

func (f *reviewTestFake) stateCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *reviewTestFake) callCount(target string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, call := range f.calls {
		if call == target {
			count++
		}
	}
	return count
}

// BeginTenantTransaction 为进程内替身开启隔离的暂存事务。
func (f *reviewTestFake) BeginTenantTransaction(
	_ context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	if !readOnly {
		f.mu.Lock()
		hook := f.beforeWrite
		f.mu.Unlock()
		if hook != nil {
			hook()
		}
	}
	if readOnly {
		f.record("begin-read")
	} else {
		f.record("begin-write")
	}
	return &reviewTestTx{owner: f, readOnly: readOnly, state: f.stateClone()}, nil
}

// setBeforeWrite 注入写事务 begin 时的耗时钩子。
func (e *reviewTestEnv) setBeforeWrite(hook func()) {
	e.fake.mu.Lock()
	e.fake.beforeWrite = hook
	e.fake.mu.Unlock()
}

// reviewTestTx 是暂存式事务：提交成功才把暂存状态发布为已提交状态。
type reviewTestTx struct {
	owner     *reviewTestFake
	readOnly  bool
	state     *reviewTestState
	wroteLock bool
}

var (
	_ ITenantTransaction        = (*reviewTestTx)(nil)
	_ IQualificationStateWriter = (*reviewTestTx)(nil)
	_ IReviewWorkStore          = (*reviewTestTx)(nil)
)

// LockTenant 取得写锁并切换到锁后已提交状态快照。
func (t *reviewTestTx) LockTenant(_ context.Context, _ string, _ time.Time) error {
	t.owner.record("lock")
	if t.readOnly {
		return errors.New("测试替身：只读事务不能取得租户写锁")
	}
	t.owner.writeMu.Lock()
	t.wroteLock = true
	t.state = t.owner.stateClone()
	return nil
}

// ReadAuthoritative 从当前暂存状态构造权威快照。
func (t *reviewTestTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	t.owner.record("snapshot")
	return reviewTestSnapshotFrom(t.state, tenant, at), nil
}

func reviewTestSnapshotFrom(state *reviewTestState, tenant string, at time.Time) *AuthoritativeSnapshot {
	snapshot := &AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, account := range state.accounts {
		if account.TenantKey == tenant {
			snapshot.Accounts = append(snapshot.Accounts, account)
		}
	}
	sort.Slice(snapshot.Accounts, func(i, j int) bool { return snapshot.Accounts[i].Id < snapshot.Accounts[j].Id })
	for _, group := range state.groups {
		if group.TenantKey == tenant {
			snapshot.RoleGroups = append(snapshot.RoleGroups, group)
		}
	}
	sort.Slice(snapshot.RoleGroups, func(i, j int) bool { return snapshot.RoleGroups[i].Id < snapshot.RoleGroups[j].Id })
	for _, member := range state.members {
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
	for _, delegate := range state.delegates {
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
	for _, session := range state.sessions {
		if session.TenantKey == tenant {
			snapshot.Sessions = append(snapshot.Sessions, session)
		}
	}
	sort.Slice(snapshot.Sessions, func(i, j int) bool { return snapshot.Sessions[i].SessionId < snapshot.Sessions[j].SessionId })
	for _, item := range state.securityStates {
		if item.TenantKey == tenant {
			snapshot.SecurityStates = append(snapshot.SecurityStates, item)
		}
	}
	for _, item := range state.securityEvidence {
		if item.TenantKey == tenant {
			snapshot.SecurityEvidence = append(snapshot.SecurityEvidence, item)
		}
	}
	return snapshot
}

// AppendAudit 追加暂存审计。
func (t *reviewTestTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
	t.owner.record("append-audit")
	if audit == nil {
		return errors.New("测试替身：审计记录为空")
	}
	if _, exists := t.state.audits[audit.Id]; exists {
		return errors.New("测试替身：审计 ID 重复")
	}
	t.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	return nil
}

// Commit 把暂存状态发布为已提交状态。
func (t *reviewTestTx) Commit(_ context.Context) error {
	t.owner.mu.Lock()
	t.owner.state = t.state
	t.owner.calls = append(t.owner.calls, "commit")
	t.owner.mu.Unlock()
	t.releaseWriteLock()
	return nil
}

// Rollback 丢弃暂存状态并释放写锁。
func (t *reviewTestTx) Rollback(_ context.Context) error {
	t.owner.record("rollback")
	t.releaseWriteLock()
	return nil
}

func (t *reviewTestTx) releaseWriteLock() {
	if t.wroteLock {
		t.wroteLock = false
		t.owner.writeMu.Unlock()
	}
}

// InsertAccount 在暂存状态中插入唯一账号。
func (t *reviewTestTx) InsertAccount(_ context.Context, account *pb.AdminAccountModel) error {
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

// UpdateAccount 在暂存状态中替换目标账号副本。
func (t *reviewTestTx) UpdateAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("update-account")
	if _, exists := t.state.accounts[account.Id]; !exists {
		return errors.New("测试替身：更新目标账号不存在")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// InsertGroupMember 在暂存状态中新增组成员绑定。
func (t *reviewTestTx) InsertGroupMember(_ context.Context, member *pb.AdminGroupMemberModel) error {
	t.owner.record("insert-member")
	key := reviewTestRelationKey(member.TenantKey, member.GroupId, member.AccountId)
	if _, exists := t.state.members[key]; exists {
		return errors.New("测试替身：成员绑定已存在")
	}
	t.state.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	return nil
}

// DeleteGroupMember 在暂存状态中删除指定组成员绑定。
func (t *reviewTestTx) DeleteGroupMember(
	_ context.Context,
	tenantKey, groupID, accountID string,
) error {
	t.owner.record("delete-member")
	key := reviewTestRelationKey(tenantKey, groupID, accountID)
	if _, exists := t.state.members[key]; !exists {
		return errors.New("测试替身：待删除成员绑定不存在")
	}
	delete(t.state.members, key)
	return nil
}

// DeleteGroupDelegate 在暂存状态中删除指定组委派。
func (t *reviewTestTx) DeleteGroupDelegate(
	_ context.Context,
	tenantKey, groupID, accountID string,
) error {
	t.owner.record("delete-delegate")
	key := reviewTestRelationKey(tenantKey, groupID, accountID)
	if _, exists := t.state.delegates[key]; !exists {
		return errors.New("测试替身：待删除委派不存在")
	}
	delete(t.state.delegates, key)
	return nil
}

// UpdateRoleGroupDelegationVersion 在暂存状态中推进组委派版本。
func (t *reviewTestTx) UpdateRoleGroupDelegationVersion(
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

// ListReviewWorkItems 返回当前租户工作项的排序副本。
func (t *reviewTestTx) ListReviewWorkItems(
	_ context.Context,
	tenantKey string,
) ([]*pb.AdminReviewWorkItemModel, error) {
	t.owner.record("list-review-work")
	items := make([]*pb.AdminReviewWorkItemModel, 0, len(t.state.works))
	for _, item := range t.state.works {
		if item.TenantKey == tenantKey {
			items = append(items, proto.Clone(item).(*pb.AdminReviewWorkItemModel))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UnionId != items[j].UnionId {
			return items[i].UnionId < items[j].UnionId
		}
		return items[i].Reason < items[j].Reason
	})
	return items, nil
}

// SaveReviewWorkItem 按（租户、员工、原因）保存工作项与租约。
func (t *reviewTestTx) SaveReviewWorkItem(
	_ context.Context,
	item *pb.AdminReviewWorkItemModel,
) error {
	t.owner.record("save-review-work")
	if item == nil {
		return errors.New("测试替身：复核工作项为空")
	}
	key := reviewTestWorkKey(item.TenantKey, item.UnionId, item.Reason)
	t.state.works[key] = proto.Clone(item).(*pb.AdminReviewWorkItemModel)
	return nil
}

// DeleteReviewWorkItem 删除指定原因的工作项。
func (t *reviewTestTx) DeleteReviewWorkItem(
	_ context.Context,
	tenantKey, unionID string,
	reason pb.AdminReviewReason,
) error {
	t.owner.record("delete-review-work")
	delete(t.state.works, reviewTestWorkKey(tenantKey, unionID, reason))
	return nil
}

// reviewTestDirectory 是可注入查询行为的通讯录替身。
type reviewTestDirectory struct {
	mu     sync.Mutex
	calls  []string
	lookup func(ctx context.Context, tenantKey, unionID string) (DirectoryEvidence, error)
}

var _ IDirectory = (*reviewTestDirectory)(nil)

func (d *reviewTestDirectory) setLookup(
	fn func(ctx context.Context, tenantKey, unionID string) (DirectoryEvidence, error),
) {
	d.mu.Lock()
	d.lookup = fn
	d.mu.Unlock()
}

// LookupEmployee 返回注入证据或执行用例查询钩子。
func (d *reviewTestDirectory) LookupEmployee(
	ctx context.Context,
	tenantKey, unionID string,
) (DirectoryEvidence, error) {
	d.mu.Lock()
	d.calls = append(d.calls, unionID)
	fn := d.lookup
	d.mu.Unlock()
	if fn == nil {
		return reviewTestEvidence(
			tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
		), nil
	}
	return fn(ctx, tenantKey, unionID)
}

func (d *reviewTestDirectory) count(unionID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := 0
	for _, call := range d.calls {
		if call == unionID {
			count++
		}
	}
	return count
}

func (d *reviewTestDirectory) total() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func reviewTestEvidence(
	tenantKey, unionID string,
	employment EmploymentOutcome,
	attribution TenureAttribution,
	superAdmin SuperAdminOutcome,
) DirectoryEvidence {
	return DirectoryEvidence{
		TenantKey:  tenantKey,
		UnionID:    unionID,
		Employment: EmploymentEvidence{Outcome: employment, Attribution: attribution},
		SuperAdmin: SuperAdminEvidence{Outcome: superAdmin},
	}
}

func reviewTestDefaultOptions() ReviewOptions {
	return ReviewOptions{
		BatchSize:     100,
		BatchTimeout:  5*time.Minute + 2*time.Second,
		QueryTimeout:  time.Second,
		RetryLimit:    2,
		RetryInterval: 0,
		Budget:        7 * time.Minute,
	}
}

type reviewTestEnv struct {
	t             testing.TB
	clock         *reviewTestClock
	fake          *reviewTestFake
	directory     *reviewTestDirectory
	store         *adminStore
	qualification *QualificationService
	ids           *reviewTestIDs
	options       ReviewOptions
	config        ReviewConfig
}

func newReviewTestEnv(t testing.TB, now time.Time) *reviewTestEnv {
	t.Helper()
	clock := &reviewTestClock{now: now}
	fake := &reviewTestFake{state: newReviewTestState()}
	directory := &reviewTestDirectory{}
	store, err := newAdminStore(fake, clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	qualification, err := newQualificationService(store, directory)
	if err != nil {
		t.Fatalf("newQualificationService() error = %v", err)
	}
	ids := &reviewTestIDs{}
	qualification.newID = ids.Next
	options := reviewTestDefaultOptions()
	config := ReviewConfig{
		TenantKey:         reviewTestTenant,
		InstanceID:        "review-test",
		LeaseDuration:     5*time.Minute + 3*time.Second,
		DueAfter:          time.Minute,
		PersistenceBudget: 5 * time.Millisecond,
		Options:           options,
	}
	return &reviewTestEnv{
		t:             t,
		clock:         clock,
		fake:          fake,
		directory:     directory,
		store:         store,
		qualification: qualification,
		ids:           ids,
		options:       options,
		config:        config,
	}
}

func (e *reviewTestEnv) buildService(instanceID string) *ReviewService {
	e.t.Helper()
	config := e.config
	config.InstanceID = instanceID
	config.Options = e.options
	service, err := newReviewService(e.store, e.qualification, e.directory, config)
	if err != nil {
		e.t.Fatalf("newReviewService() error = %v", err)
	}
	return service
}

func (e *reviewTestEnv) seedAccount(account *pb.AdminAccountModel) {
	e.fake.mu.Lock()
	e.fake.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	e.fake.mu.Unlock()
}

func (e *reviewTestEnv) seedGroup(group *pb.AdminRoleGroupModel) {
	e.fake.mu.Lock()
	e.fake.state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	e.fake.mu.Unlock()
}

func (e *reviewTestEnv) seedMember(groupID, accountID string) {
	e.fake.mu.Lock()
	key := reviewTestRelationKey(reviewTestTenant, groupID, accountID)
	e.fake.state.members[key] = &pb.AdminGroupMemberModel{
		TenantKey: reviewTestTenant,
		GroupId:   groupID,
		AccountId: accountID,
		CreatedAt: reviewTestNow().Add(-time.Hour).UnixMicro(),
	}
	e.fake.mu.Unlock()
}

func (e *reviewTestEnv) seedSession(session *pb.AdminSessionModel) {
	e.fake.mu.Lock()
	e.fake.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	e.fake.mu.Unlock()
}

func (e *reviewTestEnv) account(id string) *pb.AdminAccountModel {
	e.t.Helper()
	state := e.fake.stateClone()
	account := state.accounts[id]
	if account == nil {
		e.t.Fatalf("未找到账号 %s", id)
	}
	return proto.Clone(account).(*pb.AdminAccountModel)
}

func (e *reviewTestEnv) workItems(unionID string) []*pb.AdminReviewWorkItemModel {
	state := e.fake.stateClone()
	items := make([]*pb.AdminReviewWorkItemModel, 0, 2)
	for _, item := range state.works {
		if item.UnionId == unionID {
			items = append(items, proto.Clone(item).(*pb.AdminReviewWorkItemModel))
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Reason < items[j].Reason })
	return items
}

func (e *reviewTestEnv) allWorkItems() []*pb.AdminReviewWorkItemModel {
	state := e.fake.stateClone()
	items := make([]*pb.AdminReviewWorkItemModel, 0, len(state.works))
	for _, item := range state.works {
		items = append(items, proto.Clone(item).(*pb.AdminReviewWorkItemModel))
	}
	return items
}

func (e *reviewTestEnv) memberExists(groupID, accountID string) bool {
	state := e.fake.stateClone()
	_, exists := state.members[reviewTestRelationKey(reviewTestTenant, groupID, accountID)]
	return exists
}

func (e *reviewTestEnv) auditCount() int {
	state := e.fake.stateClone()
	return len(state.audits)
}

func (e *reviewTestEnv) snapshotAt(at time.Time) *AuthoritativeSnapshot {
	return reviewTestSnapshotFrom(e.fake.stateClone(), reviewTestTenant, at)
}

func reviewTestAccount(id, unionID string, lastVerified time.Time) *pb.AdminAccountModel {
	base := reviewTestNow().Add(-time.Hour)
	return &pb.AdminAccountModel{
		Id:                 id,
		TenantKey:          reviewTestTenant,
		UnionId:            unionID,
		Name:               "员工-" + unionID,
		QualificationState: pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE,
		SuperAdminState:    pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE,
		LastVerifiedAt:     reviewTestMicros(lastVerified),
		EvidenceVersion:    1,
		BindingVersion:     1,
		CreatedAt:          base.UnixMicro(),
		UpdatedAt:          base.UnixMicro(),
	}
}

func reviewTestSession(id, accountID string, at time.Time) *pb.AdminSessionModel {
	return &pb.AdminSessionModel{
		SessionId:               id,
		TenantKey:               reviewTestTenant,
		AccountId:               accountID,
		FirstLoginAt:            at.Add(-time.Hour).UnixMicro(),
		LastQualifiedActivityAt: at.Add(-time.Minute).UnixMicro(),
		AbsoluteExpiresAt:       at.Add(24 * time.Hour).UnixMicro(),
		CreatedAt:               at.UnixMicro(),
		UpdatedAt:               at.UnixMicro(),
	}
}

func reviewTestGroup(id, builtinKey string) *pb.AdminRoleGroupModel {
	return &pb.AdminRoleGroupModel{
		Id:                id,
		TenantKey:         reviewTestTenant,
		Name:              "组-" + builtinKey,
		BuiltinKey:        builtinKey,
		Enabled:           true,
		PermissionVersion: 1,
		DelegationVersion: 1,
	}
}

func reviewTestFence() *SecurityFence {
	return &SecurityFence{tenantKey: reviewTestTenant, generation: 0, closedAt: 0}
}

func reviewTestErrorCode(err error) int32 {
	var coded *uerror.UError
	if errors.As(err, &coded) {
		return coded.GetCode()
	}
	return 0
}

func reviewTestWantInt(t *testing.T, name string, got, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d; want %d", name, got, want)
	}
}

func reviewTestWantInt64(t *testing.T, name string, got, want int64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d; want %d", name, got, want)
	}
}

func reviewTestWantString(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q; want %q", name, got, want)
	}
}

func reviewTestWantBool(t *testing.T, name string, got, want bool) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v; want %v", name, got, want)
	}
}

func reviewTestWait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		var zero T
		t.Fatalf("等待 %s 超时", what)
		return zero
	}
}

func reviewTestWaitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	reviewTestWait(t, ch, what)
}

func reviewTestItem(items []ReviewItemResult, unionID string) ReviewItemResult {
	for _, item := range items {
		if item.UnionID == unionID {
			return item
		}
	}
	return ReviewItemResult{}
}

func reviewTestWorkItem(
	items []*pb.AdminReviewWorkItemModel,
	unionID string,
	reason pb.AdminReviewReason,
) *pb.AdminReviewWorkItemModel {
	for _, item := range items {
		if item.UnionId == unionID && item.Reason == reason {
			return item
		}
	}
	return nil
}

// Test_RecheckBatch_DeduplicatesEmployeesAndAppliesEvidence 验证按员工去重、离职全端失效与在职核验刷新。
func Test_RecheckBatch_DeduplicatesEmployeesAndAppliesEvidence(t *testing.T) {
	t.Run("[BR-07/AC-15] 同一员工多会话只查询一次并按离职证据全端失效", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		departed := reviewTestAccount(reviewTestAccountID(1), "union-departed", now.Add(-2*time.Minute))
		active := reviewTestAccount(reviewTestAccountID(2), "union-active", now.Add(-2*time.Minute))
		env.seedAccount(departed)
		env.seedAccount(active)
		for index, session := range []*pb.AdminSessionModel{
			reviewTestSession(reviewTestSessionID(1), departed.Id, now),
			reviewTestSession(reviewTestSessionID(2), departed.Id, now),
			reviewTestSession(reviewTestSessionID(3), active.Id, now),
			reviewTestSession(reviewTestSessionID(4), active.Id, now),
		} {
			_ = index
			env.seedSession(session)
		}
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			if unionID == departed.UnionId {
				return reviewTestEvidence(
					tenantKey, unionID, EmploymentDeparted, TenureAttributionCurrent, SuperAdminUnavailable,
				), nil
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "Claimed", result.Claimed, 2)
		reviewTestWantInt(t, "Applied", result.Applied, 2)
		reviewTestWantInt(t, "Failed", result.Failed, 0)
		reviewTestWantInt(t, "Stale", result.Stale, 0)
		reviewTestWantInt(t, "Backlogged", result.Backlogged, 0)
		reviewTestWantInt(t, "离职员工查询次数", env.directory.count(departed.UnionId), 1)
		reviewTestWantInt(t, "在职员工查询次数", env.directory.count(active.UnionId), 1)
		reviewTestWantInt(t, "目录总查询次数", env.directory.total(), 2)

		gotDeparted := env.account(departed.Id)
		if gotDeparted.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("离职账号状态 = %v; want DEPARTED", gotDeparted.QualificationState)
		}
		reviewTestWantInt64(t, "离职账号全端撤销代次", int64(gotDeparted.AccountGeneration), int64(departed.AccountGeneration+1))
		reviewTestWantInt64(t, "离职不刷新最近核验时间", gotDeparted.LastVerifiedAt, departed.LastVerifiedAt)
		gotActive := env.account(active.Id)
		if gotActive.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("在职账号状态 = %v; want ACTIVE", gotActive.QualificationState)
		}
		reviewTestWantInt64(t, "在职核验更新时间", gotActive.LastVerifiedAt, now.UnixMicro())
		reviewTestWantInt64(t, "在职证据版本", int64(gotActive.EvidenceVersion), int64(active.EvidenceVersion+1))

		snapshot := env.snapshotAt(now)
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, reviewTestSessionID(1)), reviewTestFence(), now); err == nil ||
			reviewTestErrorCode(err) != int32(pb.ErrorCode_INVALID_CREDENTIAL) {
			t.Errorf("离职后的旧会话校验 error = %v; want INVALID_CREDENTIAL", err)
		}
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, reviewTestSessionID(3)), reviewTestFence(), now); err != nil {
			t.Errorf("在职会话校验 error = %v; want nil", err)
		}
		activeItems := env.workItems(active.UnionId)
		sessionItem := reviewTestWorkItem(activeItems, active.UnionId, pb.AdminReviewReason_ADMIN_REVIEW_REASON_SESSION)
		if sessionItem == nil {
			t.Fatalf("在职员工缺少 SESSION 工作项")
		}
		reviewTestWantString(t, "在职工作项租约", sessionItem.LeaseOwner, "")
		if items := env.workItems(departed.UnionId); len(items) != 0 {
			t.Errorf("离职员工工作项 = %d; want 0", len(items))
		}
	})
}

func snapshotSession(snapshot *AuthoritativeSnapshot, sessionID string) *pb.AdminSessionModel {
	for _, session := range snapshot.Sessions {
		if session.SessionId == sessionID {
			return session
		}
	}
	return nil
}

// Test_RecheckBatch_PendingAttributionRemainsReviewableAfterRevoke 验证待归属索引与会话失效后的继续复核。
func Test_RecheckBatch_PendingAttributionRemainsReviewableAfterRevoke(t *testing.T) {
	t.Run("[BR-06/BR-07/AC-14/AC-15] 待归属在会话失效后仍由持久化索引复核", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		account := reviewTestAccount(reviewTestAccountID(1), "union-pending", now.Add(-2*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(1), account.Id, now))
		var calls atomic.Int32
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			if calls.Add(1) == 1 {
				return reviewTestEvidence(
					tenantKey, unionID, EmploymentDeparted, TenureAttributionUnknown, SuperAdminUnavailable,
				), nil
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		first, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("第一次 RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "第一次 Applied", first.Applied, 1)
		pending := env.account(account.Id)
		if pending.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING {
			t.Errorf("待归属状态 = %v; want ATTRIBUTION_PENDING", pending.QualificationState)
		}
		reviewTestWantInt64(t, "待归属全端撤销代次", int64(pending.AccountGeneration), int64(account.AccountGeneration+1))
		snapshot := env.snapshotAt(now)
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, reviewTestSessionID(1)), reviewTestFence(), now); err == nil {
			t.Errorf("待归属后旧会话仍可用，期望拒绝")
		}
		items := env.workItems(account.UnionId)
		if reviewTestWorkItem(items, account.UnionId, pb.AdminReviewReason_ADMIN_REVIEW_REASON_SESSION) != nil {
			t.Errorf("待归属后 SESSION 工作项仍存在，期望移除")
		}
		pendingItem := reviewTestWorkItem(items, account.UnionId, pb.AdminReviewReason_ADMIN_REVIEW_REASON_PENDING_ATTRIBUTION)
		if pendingItem == nil {
			t.Fatalf("待归属后缺少 PENDING_ATTRIBUTION 工作项")
		}
		reviewTestWantString(t, "待归属工作项租约", pendingItem.LeaseOwner, "")

		second, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("第二次 RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "第二次 Claimed", second.Claimed, 1)
		reviewTestWantInt(t, "第二次 Applied", second.Applied, 1)
		reviewTestWantInt(t, "待归属后仍被再次查询", int(calls.Load()), 2)
		recovered := env.account(account.Id)
		if recovered.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("澄清后状态 = %v; want ACTIVE", recovered.QualificationState)
		}
		reviewTestWantInt64(t, "澄清不再次推进撤销代次", int64(recovered.AccountGeneration), int64(pending.AccountGeneration))
		if items := env.workItems(account.UnionId); len(items) != 0 {
			t.Errorf("澄清后工作项 = %d; want 0", len(items))
		}
	})

	t.Run("[BR-06/AC-14] 证实上一段任职的旧通知解除待归属并保留本段绑定", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		groupID := reviewTestGroupID(1)
		env.seedGroup(reviewTestGroup(groupID, ""))
		account := reviewTestAccount(reviewTestAccountID(1), "union-old-notice", now.Add(-time.Hour))
		account.QualificationState = pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING
		account.AccountGeneration = 1
		env.seedAccount(account)
		env.seedMember(groupID, account.Id)
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentDeparted, TenureAttributionPrevious, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "旧通知 Applied", result.Applied, 1)
		got := env.account(account.Id)
		if got.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("旧通知后状态 = %v; want ACTIVE", got.QualificationState)
		}
		reviewTestWantInt64(t, "旧通知不推进代次", int64(got.AccountGeneration), 1)
		reviewTestWantBool(t, "本段绑定保留", env.memberExists(groupID, account.Id), true)
		if items := env.workItems(account.UnionId); len(items) != 0 {
			t.Errorf("待归属解除后工作项 = %d; want 0", len(items))
		}
	})
}

// Test_RecheckBatch_TemporarilyRejectedEmployeeStaysInReview 验证复核失败暂拒不出队且恢复后原会话可用。
func Test_RecheckBatch_TemporarilyRejectedEmployeeStaysInReview(t *testing.T) {
	t.Run("[BR-07/AC-16/AC-17] 复核失败暂拒但不吊销且恢复后更新原会话核验时间", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		account := reviewTestAccount(reviewTestAccountID(1), "union-stale", now.Add(-16*time.Minute))
		session := reviewTestSession(reviewTestSessionID(1), account.Id, now)
		env.seedAccount(account)
		env.seedSession(session)
		env.directory.setLookup(func(context.Context, string, string) (DirectoryEvidence, error) {
			return DirectoryEvidence{}, errors.New("通讯录暂不可用")
		})
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "Failed", result.Failed, 1)
		reviewTestWantInt(t, "Applied", result.Applied, 0)
		item := reviewTestItem(result.Items, account.UnionId)
		reviewTestWantInt(t, "查询尝试次数", item.Attempts, 3)
		if item.Status != ReviewItemFailed {
			t.Errorf("条目状态 = %q; want %q", item.Status, ReviewItemFailed)
		}
		got := env.account(account.Id)
		reviewTestWantInt64(t, "失败不刷新核验时间", got.LastVerifiedAt, account.LastVerifiedAt)
		reviewTestWantInt64(t, "失败不推进撤销代次", int64(got.AccountGeneration), int64(account.AccountGeneration))
		if got.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("失败后状态 = %v; want ACTIVE", got.QualificationState)
		}
		reviewTestWantInt64(t, "失败不吊销会话", session.RevokedAt, 0)
		snapshot := env.snapshotAt(now)
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, session.SessionId), reviewTestFence(), now); err == nil ||
			reviewTestErrorCode(err) != int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE) {
			t.Errorf("满 15 分钟无法复核时 error = %v; want QUALIFICATION_UNAVAILABLE", err)
		}
		items := env.workItems(account.UnionId)
		sessionItem := reviewTestWorkItem(items, account.UnionId, pb.AdminReviewReason_ADMIN_REVIEW_REASON_SESSION)
		if sessionItem == nil {
			t.Fatalf("复核失败后 SESSION 工作项被移出队列")
		}
		reviewTestWantString(t, "失败后释放租约", sessionItem.LeaseOwner, "")
		reviewTestWantInt64(t, "失败后保留尝试记录", int64(sessionItem.AttemptCount), 1)

		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		recovered, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("恢复后 RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "恢复后 Claimed", recovered.Claimed, 1)
		reviewTestWantInt(t, "恢复后 Applied", recovered.Applied, 1)
		reviewTestWantInt(t, "失败员工仍在复核集合", env.directory.count(account.UnionId), 4)
		got = env.account(account.Id)
		reviewTestWantInt64(t, "恢复后更新核验时间", got.LastVerifiedAt, now.UnixMicro())
		snapshot = env.snapshotAt(now)
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, session.SessionId), reviewTestFence(), now); err != nil {
			t.Errorf("恢复后原会话校验 error = %v; want nil", err)
		}
	})
}

// Test_RecheckBatch_DepartureDeadlineFromFirstVisible 验证首次可查离职时点起 15 分钟内完成停用。
func Test_RecheckBatch_DepartureDeadlineFromFirstVisible(t *testing.T) {
	t.Run("[BR-07/AC-15] 首次可查离职时点起 15 分钟内停用且不按首次查询重新计时", func(t *testing.T) {
		visibleAt := reviewTestNow()
		start := visibleAt.Add(-5 * time.Minute)
		env := newReviewTestEnv(t, start)
		account := reviewTestAccount(reviewTestAccountID(1), "union-deadline", visibleAt.Add(-6*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(1), account.Id, start))
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			if env.clock.Now().Before(visibleAt) {
				return reviewTestEvidence(
					tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
				), nil
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentDeparted, TenureAttributionCurrent, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		var appliedAt time.Time
		for tick := 0; tick < 10; tick++ {
			env.clock.Set(start.Add(time.Duration(tick) * time.Minute))
			result, err := service.RecheckBatch(context.Background())
			if err != nil {
				t.Fatalf("第 %d 分钟 RecheckBatch() error = %v", tick, err)
			}
			for _, item := range result.Items {
				if item.Outcome.Account != nil &&
					item.Outcome.Account.QualificationState == pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
					appliedAt = item.FinishedAt
				}
			}
			if !appliedAt.IsZero() {
				break
			}
			if env.account(account.Id).QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
				t.Fatalf("首次可查前账号状态被提前改变")
			}
		}
		if appliedAt.IsZero() {
			t.Fatalf("首次可查离职后未在测试窗口内应用")
		}
		if appliedAt.Sub(visibleAt) < 0 {
			t.Errorf("生效时间 %v 早于首次可查 %v", appliedAt, visibleAt)
		}
		if appliedAt.Sub(visibleAt) > _MAX_REVIEW_BUDGET {
			t.Errorf("首次可查到生效时延 = %v; want <= %v", appliedAt.Sub(visibleAt), _MAX_REVIEW_BUDGET)
		}
		if !appliedAt.Equal(visibleAt) {
			t.Errorf("生效时间 = %v; want 首次可查当次即生效 %v（不重新计时）", appliedAt, visibleAt)
		}
		got := env.account(account.Id)
		reviewTestWantInt64(t, "撤销代次", int64(got.AccountGeneration), 1)
	})
}

// Test_RecheckBatch_SuperAdminRevocationDeadlineKeepsOrdinarySession 验证超管撤销时限与普通权限保留。
func Test_RecheckBatch_SuperAdminRevocationDeadlineKeepsOrdinarySession(t *testing.T) {
	t.Run("[BR-08/AC-20/AC-21] 超管明确撤销在 15 分钟内生效且普通会话能力保留", func(t *testing.T) {
		visibleAt := reviewTestNow()
		start := visibleAt.Add(-5 * time.Minute)
		env := newReviewTestEnv(t, start)
		builtinID := reviewTestGroupID(1)
		ordinaryID := reviewTestGroupID(2)
		env.seedGroup(reviewTestGroup(builtinID, "super_admin"))
		env.seedGroup(reviewTestGroup(ordinaryID, ""))
		account := reviewTestAccount(reviewTestAccountID(1), "union-superadmin", visibleAt.Add(-6*time.Minute))
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		env.seedAccount(account)
		env.seedMember(builtinID, account.Id)
		env.seedMember(ordinaryID, account.Id)
		session := reviewTestSession(reviewTestSessionID(1), account.Id, start)
		session.SuperAdminGeneration = 1
		env.seedSession(session)
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			super := SuperAdminEligible
			if !env.clock.Now().Before(visibleAt) {
				super = SuperAdminIneligible
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, super,
			), nil
		})
		service := env.buildService("review-a")
		var appliedAt time.Time
		for tick := 0; tick < 10; tick++ {
			env.clock.Set(start.Add(time.Duration(tick) * time.Minute))
			result, err := service.RecheckBatch(context.Background())
			if err != nil {
				t.Fatalf("第 %d 分钟 RecheckBatch() error = %v", tick, err)
			}
			for _, item := range result.Items {
				if item.Outcome.Account != nil &&
					item.Outcome.Account.SuperAdminState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
					appliedAt = item.FinishedAt
				}
			}
			if !appliedAt.IsZero() {
				break
			}
		}
		if appliedAt.IsZero() {
			t.Fatalf("超管明确撤销未在测试窗口内应用")
		}
		if appliedAt.Sub(visibleAt) > _MAX_REVIEW_BUDGET || appliedAt.Before(visibleAt) {
			t.Errorf("超管撤权生效时延 = %v（首次可查 %v）; want 0..15 分钟", appliedAt.Sub(visibleAt), visibleAt)
		}
		got := env.account(account.Id)
		if got.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			t.Errorf("超管状态 = %v; want INELIGIBLE", got.SuperAdminState)
		}
		reviewTestWantInt64(t, "超管资格代次", int64(got.SuperAdminGeneration), 2)
		reviewTestWantInt64(t, "超管撤销不推进账号代次", int64(got.AccountGeneration), 0)
		if got.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("超管撤销后在职状态 = %v; want ACTIVE", got.QualificationState)
		}
		reviewTestWantBool(t, "内置超管组绑定已移除", env.memberExists(builtinID, account.Id), false)
		reviewTestWantBool(t, "普通组绑定保留", env.memberExists(ordinaryID, account.Id), true)
		reviewTestWantBool(t, "旧会话不再具有超管特权", hasSuperAdminPrivilege(got, session), false)
		snapshot := env.snapshotAt(visibleAt)
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, session.SessionId), reviewTestFence(), visibleAt); err != nil {
			t.Errorf("撤销超管后普通会话校验 error = %v; want nil", err)
		}
		effective := ResolvePermissions(PermissionState{
			Accounts: []PermissionAccount{{ID: got.Id, Status: AccountStatusActive}},
			Groups: []PermissionRoleGroup{
				{ID: builtinID, BuiltIn: true, Enabled: true, Permissions: []Permission{
					PermissionViewAccountPermissions,
					PermissionAssignAccountPermissions,
				}},
				{ID: ordinaryID, Enabled: true, Permissions: []Permission{PermissionViewAccountPermissions}},
			},
			Memberships: []PermissionMembership{{AccountID: got.Id, GroupID: ordinaryID}},
		}, PermissionSession{AccountID: got.Id, HasSuperAdminPrivilege: hasSuperAdminPrivilege(got, session)})
		if !effective.Equal(NewPermissionSet(PermissionViewAccountPermissions)) {
			t.Errorf("有效权限 = %v; want 仅普通组权限", effective)
		}
	})
}

// Test_RecheckBatch_SuperAdminUnavailableAndRecovery 验证超管资格暂不可查只暂停特权并可恢复。
func Test_RecheckBatch_SuperAdminUnavailableAndRecovery(t *testing.T) {
	t.Run("[BR-08/AC-18/AC-19] 超管资格暂不可查仅暂停特权并可恢复原会话", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		builtinID := reviewTestGroupID(1)
		ordinaryID := reviewTestGroupID(2)
		env.seedGroup(reviewTestGroup(builtinID, "super_admin"))
		env.seedGroup(reviewTestGroup(ordinaryID, ""))
		account := reviewTestAccount(reviewTestAccountID(1), "union-super-recover", now.Add(-2*time.Minute))
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		account.SuperAdminGeneration = 1
		env.seedAccount(account)
		env.seedMember(builtinID, account.Id)
		env.seedMember(ordinaryID, account.Id)
		session := reviewTestSession(reviewTestSessionID(1), account.Id, now)
		session.SuperAdminGeneration = 1
		env.seedSession(session)
		var super atomic.Value
		super.Store(SuperAdminUnavailable)
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown,
				super.Load().(SuperAdminOutcome),
			), nil
		})
		service := env.buildService("review-a")
		first, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "首次 Applied", first.Applied, 1)
		paused := env.account(account.Id)
		if paused.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE {
			t.Errorf("超管状态 = %v; want UNAVAILABLE", paused.SuperAdminState)
		}
		reviewTestWantInt64(t, "暂不可查不推进超管代次", int64(paused.SuperAdminGeneration), 1)
		reviewTestWantInt64(t, "暂不可查不推进账号代次", int64(paused.AccountGeneration), 0)
		reviewTestWantBool(t, "暂不可查保留内置组绑定", env.memberExists(builtinID, account.Id), true)
		reviewTestWantBool(t, "暂不可查暂停特权", hasSuperAdminPrivilege(paused, session), false)
		snapshot := env.snapshotAt(now)
		if _, err := validateSessionSnapshot(snapshot, snapshotSession(snapshot, session.SessionId), reviewTestFence(), now); err != nil {
			t.Errorf("暂不可查时普通会话校验 error = %v; want nil", err)
		}
		effective := ResolvePermissions(PermissionState{
			Accounts: []PermissionAccount{{ID: paused.Id, Status: AccountStatusActive}},
			Groups: []PermissionRoleGroup{
				{ID: builtinID, BuiltIn: true, Enabled: true, Permissions: []Permission{PermissionAssignAccountPermissions}},
				{ID: ordinaryID, Enabled: true, Permissions: []Permission{PermissionViewAccountPermissions}},
			},
			Memberships: []PermissionMembership{
				{AccountID: paused.Id, GroupID: builtinID},
				{AccountID: paused.Id, GroupID: ordinaryID},
			},
		}, PermissionSession{AccountID: paused.Id, HasSuperAdminPrivilege: hasSuperAdminPrivilege(paused, session)})
		if !effective.Equal(NewPermissionSet(PermissionViewAccountPermissions)) {
			t.Errorf("暂不可查时有效权限 = %v; want 仅普通权限", effective)
		}

		env.clock.Advance(2 * time.Minute)
		super.Store(SuperAdminEligible)
		second, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("恢复后 RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "恢复后 Claimed", second.Claimed, 1)
		recovered := env.account(account.Id)
		if recovered.SuperAdminState != pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			t.Errorf("恢复后超管状态 = %v; want ELIGIBLE", recovered.SuperAdminState)
		}
		reviewTestWantInt64(t, "恢复不推进超管代次", int64(recovered.SuperAdminGeneration), 1)
		reviewTestWantBool(t, "恢复原会话特权", hasSuperAdminPrivilege(recovered, session), true)
		reviewTestWantBool(t, "恢复后内置组绑定保留", env.memberExists(builtinID, account.Id), true)
	})
}

// Test_RecheckBatch_PartialFailureKeepsOthersAndRetries 验证部分失败不丢整批且后续批次继续重试。
func Test_RecheckBatch_PartialFailureKeepsOthersAndRetries(t *testing.T) {
	t.Run("[BR-07/AC-15] 单员工失败不丢整批且后续批次继续重试", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		failing := reviewTestAccount(reviewTestAccountID(1), "union-failing", now.Add(-2*time.Minute))
		departed := reviewTestAccount(reviewTestAccountID(2), "union-ok-departed", now.Add(-2*time.Minute))
		active := reviewTestAccount(reviewTestAccountID(3), "union-ok-active", now.Add(-2*time.Minute))
		for index, account := range []*pb.AdminAccountModel{failing, departed, active} {
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index+1), account.Id, now))
		}
		failingEnabled := atomic.Bool{}
		failingEnabled.Store(true)
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			if unionID == failing.UnionId && failingEnabled.Load() {
				return DirectoryEvidence{}, errors.New("通讯录部分失败")
			}
			if unionID == departed.UnionId {
				return reviewTestEvidence(
					tenantKey, unionID, EmploymentDeparted, TenureAttributionCurrent, SuperAdminUnavailable,
				), nil
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		first, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "Claimed", first.Claimed, 3)
		reviewTestWantInt(t, "Applied", first.Applied, 2)
		reviewTestWantInt(t, "Failed", first.Failed, 1)
		reviewTestWantInt(t, "Processed", first.Processed, 3)
		failedItem := reviewTestItem(first.Items, failing.UnionId)
		reviewTestWantInt(t, "失败员工查询次数", failedItem.Attempts, 3)
		if failedItem.Status != ReviewItemFailed || failedItem.Err == nil {
			t.Errorf("失败条目状态 = %q, err = %v; want failed + error", failedItem.Status, failedItem.Err)
		}
		reviewTestWantInt(t, "失败员工重试次数", env.directory.count(failing.UnionId), 3)
		reviewTestWantInt(t, "其他员工各查询一次", env.directory.total(), 5)
		gotFailing := env.account(failing.Id)
		reviewTestWantInt64(t, "失败员工核验时间不变", gotFailing.LastVerifiedAt, failing.LastVerifiedAt)
		reviewTestWantInt64(t, "失败员工代次不变", int64(gotFailing.AccountGeneration), 0)
		if env.account(departed.Id).QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("其他离职员工未被处理")
		}
		reviewTestWantInt64(t, "其他在职员工已刷新", env.account(active.Id).LastVerifiedAt, now.UnixMicro())
		item := reviewTestWorkItem(
			env.workItems(failing.UnionId), failing.UnionId, pb.AdminReviewReason_ADMIN_REVIEW_REASON_SESSION,
		)
		if item == nil {
			t.Fatalf("失败员工工作项被移出队列")
		}
		reviewTestWantString(t, "失败后释放租约", item.LeaseOwner, "")
		reviewTestWantInt64(t, "失败后尝试轮次", int64(item.AttemptCount), 1)

		failingEnabled.Store(false)
		second, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("第二次 RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "第二次 Claimed", second.Claimed, 1)
		reviewTestWantInt(t, "第二次 Applied", second.Applied, 1)
		reviewTestWantInt(t, "失败员工累计查询", env.directory.count(failing.UnionId), 4)
		reviewTestWantInt64(t, "重试成功后核验时间", env.account(failing.Id).LastVerifiedAt, now.UnixMicro())
	})
}

type reviewTestBatchCall struct {
	result ReviewBatchResult
	err    error
}

// Test_RecheckBatch_LeaseTakeoverAndStaleEvidence 验证租约过期接管与过时证据不覆盖新判定。
func Test_RecheckBatch_LeaseTakeoverAndStaleEvidence(t *testing.T) {
	t.Run("[BR-07/AC-15] 过期租约可接管且旧租约结果不覆盖新判定", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		account := reviewTestAccount(reviewTestAccountID(1), "union-takeover", now.Add(-2*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(1), account.Id, now))
		var calls atomic.Int32
		started := make(chan struct{})
		release := make(chan struct{})
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return reviewTestEvidence(
					tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
				), nil
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentDeparted, TenureAttributionCurrent, SuperAdminUnavailable,
			), nil
		})
		serviceA := env.buildService("instance-a")
		serviceB := env.buildService("instance-b")
		aDone := make(chan reviewTestBatchCall, 1)
		go func() {
			result, err := serviceA.RecheckBatch(context.Background())
			aDone <- reviewTestBatchCall{result: result, err: err}
		}()
		reviewTestWaitClosed(t, started, "A 首次查询")
		env.clock.Advance(7 * time.Minute)
		resultB, err := serviceB.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("B RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "B 接管 Claimed", resultB.Claimed, 1)
		reviewTestWantInt(t, "B Applied", resultB.Applied, 1)
		close(release)
		callA := reviewTestWait(t, aDone, "A 完成")
		if callA.err == nil || !errors.Is(callA.err, errReviewBudgetExhausted) {
			t.Errorf("A RecheckBatch() error = %v; want 预算截止错误", callA.err)
		}
		reviewTestWantInt(t, "A Applied", callA.result.Applied, 0)
		got := env.account(account.Id)
		if got.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("接管后的最终状态 = %v; want DEPARTED（旧结果不得覆盖）", got.QualificationState)
		}
		reviewTestWantInt64(t, "接管后撤销代次", int64(got.AccountGeneration), 1)
		reviewTestWantInt(t, "B 查询一次", env.directory.count(account.UnionId), 2)
	})

	t.Run("[BR-07/AC-15] 依据版本过时的复核证据不覆盖较新判定", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		account := reviewTestAccount(reviewTestAccountID(1), "union-stale-evidence", now.Add(-2*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(1), account.Id, now))
		started := make(chan struct{})
		release := make(chan struct{})
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			close(started)
			<-release
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		done := make(chan reviewTestBatchCall, 1)
		go func() {
			result, err := service.RecheckBatch(context.Background())
			done <- reviewTestBatchCall{result: result, err: err}
		}()
		reviewTestWaitClosed(t, started, "复核查询开始")
		outcome, err := env.qualification.ApplyQualification(context.Background(), QualificationObservation{
			TenantKey:    reviewTestTenant,
			UnionID:      account.UnionId,
			BasisVersion: account.EvidenceVersion,
			Evidence: reviewTestEvidence(
				reviewTestTenant, account.UnionId, EmploymentDeparted, TenureAttributionCurrent, SuperAdminUnavailable,
			),
		})
		if err != nil {
			t.Fatalf("并发新判定 ApplyQualification() error = %v", err)
		}
		if outcome.Decision != QualificationDecisionApplied {
			t.Fatalf("并发新判定 Decision = %q; want applied", outcome.Decision)
		}
		close(release)
		call := reviewTestWait(t, done, "过时证据复核完成")
		if call.err != nil {
			t.Fatalf("RecheckBatch() error = %v", call.err)
		}
		reviewTestWantInt(t, "过时证据 Applied", call.result.Applied, 0)
		reviewTestWantInt(t, "过时证据 Stale", call.result.Stale, 1)
		item := reviewTestItem(call.result.Items, account.UnionId)
		if item.Outcome.Decision != QualificationDecisionStale {
			t.Errorf("过时证据 Decision = %q; want stale", item.Outcome.Decision)
		}
		got := env.account(account.Id)
		if got.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
			t.Errorf("最终状态 = %v; want DEPARTED", got.QualificationState)
		}
		reviewTestWantInt64(t, "较新证据版本未被覆盖", int64(got.EvidenceVersion), int64(outcome.Account.EvidenceVersion))
	})
}

// Test_RecheckBatch_ConcurrentWorkersClaimOnce 验证并发实例只认领一次且只产生一次副作用。
func Test_RecheckBatch_ConcurrentWorkersClaimOnce(t *testing.T) {
	t.Run("[BR-07/AC-15] 并发实例按租约只认领一次并只产生一次副作用", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		accounts := []*pb.AdminAccountModel{
			reviewTestAccount(reviewTestAccountID(1), "union-concurrent-1", now.Add(-2*time.Minute)),
			reviewTestAccount(reviewTestAccountID(2), "union-concurrent-2", now.Add(-2*time.Minute)),
		}
		for index, account := range accounts {
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index+1), account.Id, now))
		}
		var once sync.Once
		started := make(chan struct{})
		release := make(chan struct{})
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			once.Do(func() { close(started) })
			<-release
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		serviceA := env.buildService("instance-a")
		serviceB := env.buildService("instance-b")
		results := make(chan reviewTestBatchCall, 2)
		go func() {
			result, err := serviceA.RecheckBatch(context.Background())
			results <- reviewTestBatchCall{result: result, err: err}
		}()
		reviewTestWaitClosed(t, started, "首个查询开始")
		go func() {
			result, err := serviceB.RecheckBatch(context.Background())
			results <- reviewTestBatchCall{result: result, err: err}
		}()
		first := reviewTestWait(t, results, "空闲实例复核完成")
		if first.err != nil {
			t.Fatalf("空闲实例 RecheckBatch() error = %v", first.err)
		}
		reviewTestWantInt(t, "空闲实例 Claimed", first.result.Claimed, 0)
		close(release)
		second := reviewTestWait(t, results, "认领实例复核完成")
		if second.err != nil {
			t.Fatalf("认领实例 RecheckBatch() error = %v", second.err)
		}
		totalClaimed := first.result.Claimed + second.result.Claimed
		totalApplied := first.result.Applied + second.result.Applied
		reviewTestWantInt(t, "并发总 Claimed", totalClaimed, 2)
		reviewTestWantInt(t, "并发总 Applied", totalApplied, 2)
		reviewTestWantInt(t, "目录总查询", env.directory.total(), 2)
		for _, account := range accounts {
			got := env.account(account.Id)
			reviewTestWantInt64(t, "并发唯一副作用核验时间", got.LastVerifiedAt, now.UnixMicro())
			reviewTestWantInt64(t, "并发只推进一次证据版本", int64(got.EvidenceVersion), 2)
		}
		for _, item := range env.allWorkItems() {
			reviewTestWantString(t, "并发后无残留租约", item.LeaseOwner, "")
			reviewTestWantInt64(t, "并发后尝试轮次", int64(item.AttemptCount), 1)
		}
	})
}

// Test_RecheckBatch_CancellationReleasesLeases 验证批次取消释放租约且后续批次可继续。
func Test_RecheckBatch_CancellationReleasesLeases(t *testing.T) {
	t.Run("[BR-07/AC-15] 取消批次释放租约且后续批次可继续", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		accounts := make([]*pb.AdminAccountModel, 0, 3)
		for index := 1; index <= 3; index++ {
			account := reviewTestAccount(
				reviewTestAccountID(index), fmt.Sprintf("union-cancel-%d", index), now.Add(-2*time.Minute),
			)
			accounts = append(accounts, account)
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index), account.Id, now))
		}
		started := make(chan struct{})
		env.directory.setLookup(func(ctx context.Context, _ string, _ string) (DirectoryEvidence, error) {
			close(started)
			<-ctx.Done()
			return DirectoryEvidence{}, ctx.Err()
		})
		service := env.buildService("review-a")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan reviewTestBatchCall, 1)
		go func() {
			result, err := service.RecheckBatch(ctx)
			done <- reviewTestBatchCall{result: result, err: err}
		}()
		reviewTestWaitClosed(t, started, "被取消的目录查询")
		cancel()
		call := reviewTestWait(t, done, "取消后的复核返回")
		if call.err == nil || !errors.Is(call.err, context.Canceled) {
			t.Fatalf("取消后 RecheckBatch() error = %v; want context.Canceled", call.err)
		}
		reviewTestWantInt(t, "取消 Claimed", call.result.Claimed, 3)
		reviewTestWantInt(t, "取消 Applied", call.result.Applied, 0)
		for _, account := range accounts {
			got := env.account(account.Id)
			reviewTestWantInt64(t, "取消不改核验时间", got.LastVerifiedAt, account.LastVerifiedAt)
			reviewTestWantInt64(t, "取消不推进代次", int64(got.AccountGeneration), 0)
		}
		for _, item := range env.allWorkItems() {
			reviewTestWantString(t, "取消后释放租约", item.LeaseOwner, "")
		}
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		again, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("取消后新批次 RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "取消后新批次 Claimed", again.Claimed, 3)
		reviewTestWantInt(t, "取消后新批次 Applied", again.Applied, 3)
		for _, item := range env.allWorkItems() {
			reviewTestWantString(t, "新批次后无残留租约", item.LeaseOwner, "")
		}
	})
}

// Test_RecheckBatch_BatchBudgetIsolation 验证批次预算独立计量与预算耗尽时的进度保留。
func Test_RecheckBatch_BatchBudgetIsolation(t *testing.T) {
	t.Run("[BR-07/AC-15] 整轮总预算覆盖多个内部批次且临界最坏队列恰好通过", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		env.options.BatchSize = 1
		env.options.BatchTimeout = 33 * time.Second
		env.options.QueryTimeout = 30 * time.Second
		env.options.RetryLimit = 0
		env.options.RetryInterval = 0
		env.options.Budget = 99 * time.Second
		env.config.PersistenceBudget = time.Second
		env.config.LeaseDuration = 34 * time.Second
		env.config.DueAfter = time.Second
		accounts := make([]*pb.AdminAccountModel, 0, 3)
		for index := 1; index <= 3; index++ {
			account := reviewTestAccount(
				reviewTestAccountID(index), fmt.Sprintf("union-budget-%d", index), now.Add(-time.Minute),
			)
			accounts = append(accounts, account)
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index), account.Id, now))
		}
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			env.clock.Advance(20 * time.Second)
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "Claimed", result.Claimed, 3)
		reviewTestWantInt(t, "Applied", result.Applied, 3)
		reviewTestWantInt(t, "Backlogged", result.Backlogged, 0)
		reviewTestWantBool(t, "总预算耗尽", result.BudgetExhausted, false)
		reviewTestWantInt(t, "按员工去重查询", env.directory.total(), 3)
		if got := env.clock.Now().Sub(now); got != 60*time.Second {
			t.Errorf("整轮实际耗时 = %v; want 60s（小于 99s 总预算）", got)
		}
		for _, account := range accounts {
			got := env.account(account.Id).LastVerifiedAt
			if got <= account.LastVerifiedAt || got > now.Add(60*time.Second).UnixMicro() {
				t.Errorf("员工 %s 核验时间 = %d; want 在 (%d, %d] 内",
					account.UnionId, got, account.LastVerifiedAt, now.Add(60*time.Second).UnixMicro())
			}
		}
	})

	t.Run("[BR-07/AC-15] 到期队列最坏耗时超过整轮总预算时认领前拒绝", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		env.options.BatchSize = 1
		env.options.BatchTimeout = 33 * time.Second
		env.options.QueryTimeout = 30 * time.Second
		env.options.RetryLimit = 0
		env.options.RetryInterval = 0
		env.options.Budget = 99 * time.Second
		env.config.PersistenceBudget = time.Second
		env.config.LeaseDuration = 34 * time.Second
		env.config.DueAfter = time.Second
		accounts := make([]*pb.AdminAccountModel, 0, 4)
		for index := 1; index <= 4; index++ {
			account := reviewTestAccount(
				reviewTestAccountID(index), fmt.Sprintf("union-overbudget-%d", index), now.Add(-time.Minute),
			)
			accounts = append(accounts, account)
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index), account.Id, now))
		}
		env.directory.setLookup(func(context.Context, string, string) (DirectoryEvidence, error) {
			t.Errorf("最坏队列被拒绝前不应调用通讯录")
			return DirectoryEvidence{}, errors.New("不应调用")
		})
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err == nil || !errors.Is(err, errReviewBudgetExhausted) {
			t.Fatalf("RecheckBatch() error = %v; want errReviewBudgetExhausted", err)
		}
		reviewTestWantBool(t, "整轮总预算耗尽标记", result.BudgetExhausted, true)
		reviewTestWantInt(t, "认领员工数", result.Claimed, 0)
		reviewTestWantInt(t, "应用员工数", result.Applied, 0)
		reviewTestWantInt(t, "目录查询次数", env.directory.total(), 0)
		for _, account := range accounts {
			reviewTestWantInt64(t, "拒绝不刷新核验时间", env.account(account.Id).LastVerifiedAt, account.LastVerifiedAt)
			reviewTestWantInt64(t, "拒绝不推进代次", int64(env.account(account.Id).AccountGeneration), 0)
		}
		for _, item := range env.allWorkItems() {
			reviewTestWantString(t, "拒绝不留下租约", item.LeaseOwner, "")
		}
	})
}

// Test_RecheckBatch_500EmployeesWithinRevocationDeadline 验证 500 人峰值的去重与撤权时限。
func Test_RecheckBatch_500EmployeesWithinRevocationDeadline(t *testing.T) {
	t.Run("[BR-07/AC-15] 500 人峰值按员工去重并在首次可查后 15 分钟内完成撤权", func(t *testing.T) {
		visibleAt := reviewTestNow()
		env := newReviewTestEnv(t, visibleAt)
		env.options.BatchSize = 100
		env.options.BatchTimeout = 2 * time.Minute
		env.options.QueryTimeout = time.Second
		env.options.RetryLimit = 0
		env.options.RetryInterval = 0
		env.options.Budget = 9 * time.Minute
		env.config.LeaseDuration = 2*time.Minute + time.Second
		env.config.DueAfter = time.Minute
		departedUnions := make(map[string]bool)
		accounts := make([]*pb.AdminAccountModel, 0, 500)
		for index := 1; index <= 500; index++ {
			unionID := fmt.Sprintf("union-scale-%04d", index)
			account := reviewTestAccount(
				reviewTestAccountID(index), unionID, visibleAt.Add(-10*time.Minute),
			)
			accounts = append(accounts, account)
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index*2-1), account.Id, visibleAt))
			env.seedSession(reviewTestSession(reviewTestSessionID(index*2), account.Id, visibleAt))
			if index%10 == 0 {
				departedUnions[unionID] = true
			}
		}
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			env.clock.Advance(900 * time.Millisecond)
			if departedUnions[unionID] {
				return reviewTestEvidence(
					tenantKey, unionID, EmploymentDeparted, TenureAttributionCurrent, SuperAdminUnavailable,
				), nil
			}
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		service := env.buildService("review-a")
		seen := make(map[string]struct{}, 500)
		var departedAppliedAt time.Time
		batches := 0
		var lastResult ReviewBatchResult
		for len(seen) < 500 {
			result, err := service.RecheckBatch(context.Background())
			if err != nil {
				t.Fatalf("RecheckBatch() error = %v", err)
			}
			lastResult = result
			batches++
			if result.Claimed == 0 {
				t.Fatalf("仅处理 %d 名员工后无员工可认领", len(seen))
			}
			for _, item := range result.Items {
				seen[item.UnionID] = struct{}{}
				if item.Outcome.Account != nil &&
					item.Outcome.Account.QualificationState == pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
					if item.FinishedAt.Sub(visibleAt) > _MAX_REVIEW_BUDGET {
						t.Errorf("员工 %s 首次可查到生效时延 = %v; want <= 15 分钟", item.UnionID, item.FinishedAt.Sub(visibleAt))
					}
					if item.FinishedAt.After(departedAppliedAt) {
						departedAppliedAt = item.FinishedAt
					}
				}
			}
			if batches > 10 {
				t.Fatalf("批次数量超过预期: %d", batches)
			}
		}
		reviewTestWantInt(t, "总员工数", len(seen), 500)
		reviewTestWantInt(t, "目录查询按员工去重", env.directory.total(), 500)
		reviewTestWantInt(t, "RecheckBatch 调用次数", batches, 1)
		reviewTestWantInt(t, "单次调用整轮认领员工", lastResult.Claimed, 500)
		reviewTestWantInt(t, "逐员工结果", len(lastResult.Items), 500)
		reviewTestWantBool(t, "整轮预算耗尽", lastResult.BudgetExhausted, false)
		if departedAppliedAt.IsZero() {
			t.Fatalf("50 名离职员工均未在 15 分钟内生效")
		}
		reviewTestWantBool(t, "离职生效时延在 15 分钟内", departedAppliedAt.Sub(visibleAt) <= _MAX_REVIEW_BUDGET, true)
		for _, account := range accounts {
			got := env.account(account.Id)
			if departedUnions[account.UnionId] {
				if got.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED {
					t.Errorf("员工 %s 状态 = %v; want DEPARTED", account.UnionId, got.QualificationState)
				}
				if got.AccountGeneration == 0 {
					t.Errorf("员工 %s 未推进全端撤销代次", account.UnionId)
				}
			} else if got.LastVerifiedAt <= account.LastVerifiedAt {
				t.Errorf("在职员工 %s 未刷新核验时间", account.UnionId)
			}
		}
		for _, item := range env.allWorkItems() {
			reviewTestWantString(t, "500 人批次后无残留租约", item.LeaseOwner, "")
		}
	})
}

// Test_RecheckBatch_QueryTimeout 验证单次查询超时不计为成功且保留待复核。
func Test_RecheckBatch_QueryTimeout(t *testing.T) {
	t.Run("[BR-07/AC-15] 单次查询超时不计为成功且保留待复核", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		env.options.BatchSize = 1
		env.options.BatchTimeout = 100 * time.Millisecond
		env.options.QueryTimeout = 30 * time.Millisecond
		env.options.RetryLimit = 0
		env.options.RetryInterval = 0
		env.options.Budget = time.Second
		env.config.LeaseDuration = 200 * time.Millisecond
		env.config.DueAfter = 50 * time.Millisecond
		account := reviewTestAccount(reviewTestAccountID(1), "union-timeout", now.Add(-2*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(1), account.Id, now))
		env.directory.setLookup(func(ctx context.Context, _ string, _ string) (DirectoryEvidence, error) {
			<-ctx.Done()
			return DirectoryEvidence{}, ctx.Err()
		})
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "超时 Failed", result.Failed, 1)
		reviewTestWantInt(t, "超时 Applied", result.Applied, 0)
		item := reviewTestItem(result.Items, account.UnionId)
		if !errors.Is(item.Err, context.DeadlineExceeded) {
			t.Errorf("超时错误 = %v; want context.DeadlineExceeded", item.Err)
		}
		reviewTestWantInt64(t, "超时不刷新核验时间", env.account(account.Id).LastVerifiedAt, account.LastVerifiedAt)
		for _, work := range env.allWorkItems() {
			reviewTestWantString(t, "超时后释放租约", work.LeaseOwner, "")
		}
	})
}

// Test_RecheckBatch_RejectsUnsafeParameters 验证非法注入参数在装配期被拒绝。
func Test_RecheckBatch_RejectsUnsafeParameters(t *testing.T) {
	t.Run("[BR-07/AC-15] 全部非法参数分支由配置入口表驱动拒绝并验证 15 分钟与满批临界", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		base := env.config
		base.Options = env.options
		exactWindow := _MAX_REVIEW_BUDGET - base.LeaseDuration - base.Options.Budget
		exactBatch := reviewBatchWorst(base)
		cases := []struct {
			name    string
			mutate  func(*ReviewConfig)
			wantErr bool
			want    string
		}{
			{name: "合法默认配置", mutate: func(*ReviewConfig) {}},
			{name: "合法 15 分钟窗口恰好等于上限", mutate: func(c *ReviewConfig) {
				c.DueAfter = exactWindow
			}},
			{name: "合法满批最坏耗时恰好等于 batch_timeout", mutate: func(c *ReviewConfig) {
				c.Options.BatchTimeout = exactBatch
			}},
			{name: "租户为空", mutate: func(c *ReviewConfig) { c.TenantKey = "" }, wantErr: true, want: "tenant_key"},
			{name: "租户含首尾空白", mutate: func(c *ReviewConfig) {
				c.TenantKey = " " + reviewTestTenant
			}, wantErr: true, want: "tenant_key"},
			{name: "实例标识为空", mutate: func(c *ReviewConfig) { c.InstanceID = "" }, wantErr: true, want: "instance_id"},
			{name: "实例标识含首尾空白", mutate: func(c *ReviewConfig) {
				c.InstanceID = "review-a "
			}, wantErr: true, want: "instance_id"},
			{name: "实例标识含控制字符", mutate: func(c *ReviewConfig) {
				c.InstanceID = "review\na"
			}, wantErr: true, want: "instance_id"},
			{name: "实例标识过长", mutate: func(c *ReviewConfig) {
				c.InstanceID = strings.Repeat("a", _REVIEW_MAX_INSTANCE_ID+1)
			}, wantErr: true, want: "instance_id"},
			{name: "租约为零", mutate: func(c *ReviewConfig) { c.LeaseDuration = 0 }, wantErr: true, want: "lease_duration"},
			{name: "租约为负", mutate: func(c *ReviewConfig) { c.LeaseDuration = -time.Second }, wantErr: true, want: "lease_duration"},
			{name: "租约不长于批次预算", mutate: func(c *ReviewConfig) {
				c.LeaseDuration = c.Options.BatchTimeout
			}, wantErr: true, want: "租约有效期"},
			{name: "到期时间为零", mutate: func(c *ReviewConfig) { c.DueAfter = 0 }, wantErr: true, want: "due_after"},
			{name: "到期时间为负", mutate: func(c *ReviewConfig) { c.DueAfter = -time.Second }, wantErr: true, want: "due_after"},
			{name: "持久化预留为零", mutate: func(c *ReviewConfig) { c.PersistenceBudget = 0 }, wantErr: true, want: "persistence_budget"},
			{name: "持久化预留为负", mutate: func(c *ReviewConfig) {
				c.PersistenceBudget = -time.Second
			}, wantErr: true, want: "persistence_budget"},
			{name: "满批最坏耗时超过 batch_timeout", mutate: func(c *ReviewConfig) {
				c.Options.BatchTimeout = exactBatch - time.Millisecond
			}, wantErr: true, want: "batch_timeout"},
			{name: "15 分钟窗口超过 1 纳秒", mutate: func(c *ReviewConfig) {
				c.DueAfter = exactWindow + time.Nanosecond
			}, wantErr: true, want: "15 分钟"},
			{name: "批大小为零", mutate: func(c *ReviewConfig) { c.Options.BatchSize = 0 }, wantErr: true, want: "batch_size"},
			{name: "批大小为负", mutate: func(c *ReviewConfig) { c.Options.BatchSize = -1 }, wantErr: true, want: "batch_size"},
			{name: "批次预算为零", mutate: func(c *ReviewConfig) { c.Options.BatchTimeout = 0 }, wantErr: true, want: "batch_timeout"},
			{name: "查询超时为零", mutate: func(c *ReviewConfig) { c.Options.QueryTimeout = 0 }, wantErr: true, want: "query_timeout"},
			{name: "查询超时为负", mutate: func(c *ReviewConfig) {
				c.Options.QueryTimeout = -time.Millisecond
			}, wantErr: true, want: "query_timeout"},
			{name: "重试次数为负", mutate: func(c *ReviewConfig) { c.Options.RetryLimit = -1 }, wantErr: true, want: "retry_limit"},
			{name: "重试间隔为负", mutate: func(c *ReviewConfig) {
				c.Options.RetryInterval = -time.Millisecond
			}, wantErr: true, want: "retry_interval"},
			{name: "整轮总预算为零", mutate: func(c *ReviewConfig) { c.Options.Budget = 0 }, wantErr: true, want: "budget"},
			{name: "整轮总预算超过 15 分钟", mutate: func(c *ReviewConfig) {
				c.Options.Budget = _MAX_REVIEW_BUDGET + time.Millisecond
			}, wantErr: true, want: "budget"},
			{name: "批次预算超过整轮总预算", mutate: func(c *ReviewConfig) {
				c.Options.BatchTimeout = c.Options.Budget + time.Second
			}, wantErr: true, want: "batch_timeout"},
			{name: "查询超时超过批次预算", mutate: func(c *ReviewConfig) {
				c.Options.QueryTimeout = c.Options.BatchTimeout + time.Second
			}, wantErr: true, want: "query_timeout"},
			{name: "重试次数最坏耗时超过批次预算", mutate: func(c *ReviewConfig) {
				c.Options.QueryTimeout = time.Minute
				c.Options.RetryLimit = 5
				c.Options.BatchTimeout = 5 * time.Minute
			}, wantErr: true, want: "retry_limit"},
			{name: "重试间隔最坏耗时超过批次预算", mutate: func(c *ReviewConfig) {
				c.Options.QueryTimeout = time.Minute
				c.Options.RetryLimit = 2
				c.Options.RetryInterval = 2 * time.Minute
				c.Options.BatchTimeout = 5 * time.Minute
			}, wantErr: true, want: "retry_interval"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				config := base
				tc.mutate(&config)
				_, err := newReviewService(
					env.store, env.qualification, env.directory, config,
				)
				if tc.wantErr {
					if err == nil {
						t.Errorf("newReviewService() error = nil; want 包含 %q 的拒绝", tc.want)
						return
					}
					if !strings.Contains(err.Error(), tc.want) {
						t.Errorf("newReviewService() error = %v; want 包含 %q", err, tc.want)
					}
					return
				}
				if err != nil {
					t.Errorf("newReviewService() error = %v; want nil", err)
				}
			})
		}
	})
}

// Test_RecheckBatch_WorkItemSQLitePersistence 验证 SQL 适配层上的工作项往返与租约更新。
func Test_RecheckBatch_WorkItemSQLitePersistence(t *testing.T) {
	t.Run("[BR-07/AC-15] 复核工作项租约在进程内 SQLite 上可插入更新与删除", func(t *testing.T) {
		now := reviewTestNow()
		store, pool := openStoreTestSQLiteAdminStore(t, now)
		client := pool.Get("store-test")
		if client == nil || client.DB() == nil {
			t.Fatal("SQLite 测试库客户端未就绪")
		}
		if err := client.DB().Exec(`CREATE TABLE admin_review_work_items (
			tenant_key VARCHAR(128) NOT NULL,
			union_id VARCHAR(128) NOT NULL,
			reason TINYINT UNSIGNED NOT NULL DEFAULT 0,
			lease_owner VARCHAR(128) NOT NULL DEFAULT '',
			lease_expires_at DATETIME(6) NULL,
			attempt_count INT UNSIGNED NOT NULL DEFAULT 0,
			last_attempt_at DATETIME(6) NULL,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			PRIMARY KEY (tenant_key, union_id, reason)
		)`).Error; err != nil {
			t.Fatalf("创建 SQLite 复核工作项表失败: %v", err)
		}
		item := &pb.AdminReviewWorkItemModel{
			TenantKey:      reviewTestTenant,
			UnionId:        "union-sqlite",
			Reason:         pb.AdminReviewReason_ADMIN_REVIEW_REASON_SESSION,
			LeaseOwner:     "instance-a#1",
			LeaseExpiresAt: now.Add(time.Minute).UnixMicro(),
			AttemptCount:   1,
			LastAttemptAt:  now.UnixMicro(),
			CreatedAt:      now.UnixMicro(),
			UpdatedAt:      now.UnixMicro(),
		}
		err := store.withTenantTx(context.Background(), reviewTestTenant, func(
			ctx context.Context,
			tx *tenantTx,
		) error {
			workStore, err := reviewWorkStore(tx)
			if err != nil {
				return err
			}
			if err := workStore.SaveReviewWorkItem(ctx, item); err != nil {
				return err
			}
			listed, err := workStore.ListReviewWorkItems(ctx, reviewTestTenant)
			if err != nil {
				return err
			}
			if len(listed) != 1 {
				t.Errorf("插入后工作项数 = %d; want 1", len(listed))
				return nil
			}
			got := listed[0]
			if got.LeaseOwner != item.LeaseOwner ||
				got.LeaseExpiresAt != item.LeaseExpiresAt ||
				got.AttemptCount != item.AttemptCount ||
				got.LastAttemptAt != item.LastAttemptAt ||
				got.CreatedAt != item.CreatedAt ||
				got.UpdatedAt != item.UpdatedAt {
				t.Errorf("工作项往返 = %+v; want 与写入字段一致", got)
			}
			updated := proto.Clone(item).(*pb.AdminReviewWorkItemModel)
			updated.LeaseOwner = ""
			updated.LeaseExpiresAt = 0
			updated.AttemptCount = 2
			updated.UpdatedAt = now.Add(time.Minute).UnixMicro()
			if err := workStore.SaveReviewWorkItem(ctx, updated); err != nil {
				return err
			}
			listed, err = workStore.ListReviewWorkItems(ctx, reviewTestTenant)
			if err != nil {
				return err
			}
			if len(listed) != 1 || listed[0].AttemptCount != 2 ||
				listed[0].LeaseOwner != "" || listed[0].LeaseExpiresAt != 0 {
				t.Errorf("更新后工作项 = %+v; want 清空租约且次数为 2", listed)
			}
			if err := workStore.DeleteReviewWorkItem(
				ctx, reviewTestTenant, updated.UnionId, updated.Reason,
			); err != nil {
				return err
			}
			listed, err = workStore.ListReviewWorkItems(ctx, reviewTestTenant)
			if err != nil {
				return err
			}
			if len(listed) != 0 {
				t.Errorf("删除后工作项数 = %d; want 0", len(listed))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("SQLite 复核工作项事务 error = %v", err)
		}
	})
}

type reviewTestRunner struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, call int) (ReviewBatchResult, error)
}

// RecheckBatch 记录调用次数并执行注入的批结果函数。
func (r *reviewTestRunner) RecheckBatch(ctx context.Context) (ReviewBatchResult, error) {
	r.mu.Lock()
	r.calls++
	call := r.calls
	fn := r.fn
	r.mu.Unlock()
	if fn == nil {
		return ReviewBatchResult{}, nil
	}
	return fn(ctx, call)
}

func (r *reviewTestRunner) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func reviewTestDiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Test_RecheckLoop_RejectsIntervalThatBreaksDeadline 验证轮询间隔破坏 15 分钟上限时拒绝装配。
func Test_RecheckLoop_RejectsIntervalThatBreaksDeadline(t *testing.T) {
	t.Run("[BR-07/AC-15] 轮询间隔与复核路径之和超过 15 分钟时拒绝装配", func(t *testing.T) {
		env := newReviewTestEnv(t, reviewTestNow())
		service := env.buildService("review-a")
		if _, err := newReviewLoop(service, 4*time.Minute, reviewTestDiscardLogger()); err == nil {
			t.Errorf("间隔 4 分钟时 newReviewLoop() error = nil; want 拒绝")
		}
		if _, err := newReviewLoop(service, time.Minute, reviewTestDiscardLogger()); err != nil {
			t.Errorf("间隔 1 分钟时 newReviewLoop() error = %v; want nil", err)
		}
	})
}

// Test_RecheckLoop_StartStopCancelsInFlightBatchAndIsIdempotent 验证启停、在途取消与重复停止。
func Test_RecheckLoop_StartStopCancelsInFlightBatchAndIsIdempotent(t *testing.T) {
	t.Run("[BR-07/AC-15] 停止取消在途批次并释放协程，重复停止无副作用", func(t *testing.T) {
		started := make(chan struct{})
		canceled := make(chan struct{})
		runner := &reviewTestRunner{}
		runner.fn = func(ctx context.Context, call int) (ReviewBatchResult, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return ReviewBatchResult{}, ctx.Err()
		}
		loop, err := newReviewLoop(runner, time.Minute, reviewTestDiscardLogger())
		if err != nil {
			t.Fatalf("newReviewLoop() error = %v", err)
		}
		loop.wait = func(ctx context.Context, _ time.Duration) bool {
			<-ctx.Done()
			return false
		}
		if err := loop.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		reviewTestWaitClosed(t, started, "复核协程启动")
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := loop.Stop(stopCtx); err != nil {
			cancel()
			t.Fatalf("Stop() error = %v", err)
		}
		cancel()
		reviewTestWaitClosed(t, canceled, "在途批次收到取消")
		if err := loop.Stop(context.Background()); err != nil {
			t.Errorf("重复 Stop() error = %v; want nil", err)
		}
		reviewTestWantInt(t, "停止后批次次数", runner.callCount(), 1)
		if err := loop.Start(context.Background()); err == nil {
			t.Errorf("停止后再次 Start() error = nil; want 拒绝")
		}
	})
}

// Test_RecheckLoop_CancelViaContextStops 验证 Run 的父上下文取消后循环正常退出。
func Test_RecheckLoop_CancelViaContextStops(t *testing.T) {
	t.Run("[BR-07/AC-15] Run 的父上下文取消后循环退出", func(t *testing.T) {
		started := make(chan struct{})
		runner := &reviewTestRunner{}
		runner.fn = func(ctx context.Context, call int) (ReviewBatchResult, error) {
			close(started)
			<-ctx.Done()
			return ReviewBatchResult{}, ctx.Err()
		}
		loop, err := newReviewLoop(runner, time.Minute, reviewTestDiscardLogger())
		if err != nil {
			t.Fatalf("newReviewLoop() error = %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- loop.Run(ctx) }()
		reviewTestWaitClosed(t, started, "Run 启动")
		cancel()
		if err := reviewTestWait(t, done, "Run 退出"); err != nil {
			t.Errorf("Run() error = %v; want nil", err)
		}
		reviewTestWantInt(t, "Run 批次次数", runner.callCount(), 1)
	})
}

// Test_RecheckLoop_DrainsBacklogWithoutWaiting 验证积压时连续取批且空批后才等待。
func Test_RecheckLoop_DrainsBacklogWithoutWaiting(t *testing.T) {
	t.Run("[BR-07/AC-15] 有积压时连续取批，空批后才等待下一轮", func(t *testing.T) {
		var waits atomic.Int32
		var waitedDelay atomic.Int64
		waitStarted := make(chan struct{})
		runner := &reviewTestRunner{}
		runner.fn = func(_ context.Context, call int) (ReviewBatchResult, error) {
			switch call {
			case 1, 2:
				return ReviewBatchResult{Backlogged: 1, Claimed: 2, Processed: 2}, nil
			default:
				return ReviewBatchResult{Backlogged: 0}, nil
			}
		}
		loop, err := newReviewLoop(runner, 3*time.Second, reviewTestDiscardLogger())
		if err != nil {
			t.Fatalf("newReviewLoop() error = %v", err)
		}
		loop.wait = func(ctx context.Context, delay time.Duration) bool {
			waitedDelay.Store(int64(delay))
			if waits.Add(1) == 1 {
				close(waitStarted)
			}
			<-ctx.Done()
			return false
		}
		if err := loop.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		reviewTestWaitClosed(t, waitStarted, "空批后等待")
		reviewTestWantInt(t, "取批次数", runner.callCount(), 3)
		reviewTestWantInt(t, "等待次数", int(waits.Load()), 1)
		if got := time.Duration(waitedDelay.Load()); got != 3*time.Second {
			t.Errorf("等待间隔 = %v; want %v", got, 3*time.Second)
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := loop.Stop(stopCtx); err != nil {
			cancel()
			t.Fatalf("Stop() error = %v", err)
		}
		cancel()
	})
}

// Test_RecheckLoop_SurfacesBatchErrorOnStop 验证批次级错误经 Stop 返回值报告。
func Test_RecheckLoop_SurfacesBatchErrorOnStop(t *testing.T) {
	t.Run("[BR-07/AC-15] 后台批次级错误经返回值报告而非只记日志", func(t *testing.T) {
		cause := errors.New("复核批次事务失败")
		var calls atomic.Int32
		waitStarted := make(chan struct{})
		runner := &reviewTestRunner{}
		runner.fn = func(_ context.Context, _ int) (ReviewBatchResult, error) {
			calls.Add(1)
			return ReviewBatchResult{}, cause
		}
		loop, err := newReviewLoop(runner, time.Minute, reviewTestDiscardLogger())
		if err != nil {
			t.Fatalf("newReviewLoop() error = %v", err)
		}
		loop.wait = func(ctx context.Context, _ time.Duration) bool {
			select {
			case waitStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return false
		}
		if err := loop.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		reviewTestWait(t, waitStarted, "错误后的等待")
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err = loop.Stop(stopCtx)
		cancel()
		if err == nil || !errors.Is(err, cause) {
			t.Errorf("Stop() error = %v; want 包含批次失败原因", err)
		}
		if !strings.Contains(err.Error(), "个批次级错误") {
			t.Errorf("Stop() error = %v; want 保留批次失败次数", err)
		}
		reviewTestWantInt(t, "批次失败调用次数", int(calls.Load()), 1)
		if second := loop.Stop(context.Background()); !errors.Is(second, cause) {
			t.Errorf("重复 Stop() error = %v; want 保留首次结果", second)
		}
	})
}

// Test_RecheckLoop_SurfacesItemFailureOnStop 验证结果中的员工级失败经 Stop 返回值报告。
func Test_RecheckLoop_SurfacesItemFailureOnStop(t *testing.T) {
	t.Run("[BR-07/AC-15] 批次结果中的员工级失败也经 Stop 返回值报告", func(t *testing.T) {
		itemErr := errors.New("目录查询失败")
		waitStarted := make(chan struct{})
		runner := &reviewTestRunner{}
		runner.fn = func(_ context.Context, _ int) (ReviewBatchResult, error) {
			return ReviewBatchResult{
				Claimed: 1,
				Failed:  1,
				Items: []ReviewItemResult{{
					UnionID: "union-failed",
					Status:  ReviewItemFailed,
					Err:     itemErr,
				}},
			}, nil
		}
		loop, err := newReviewLoop(runner, time.Minute, reviewTestDiscardLogger())
		if err != nil {
			t.Fatalf("newReviewLoop() error = %v", err)
		}
		loop.wait = func(ctx context.Context, _ time.Duration) bool {
			select {
			case waitStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return false
		}
		if err := loop.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		reviewTestWait(t, waitStarted, "错误后的等待")
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err = loop.Stop(stopCtx)
		cancel()
		if err == nil || !errors.Is(err, itemErr) {
			t.Errorf("Stop() error = %v; want 包含员工级失败原因", err)
		}
	})
}

// Benchmark_RecheckBatch 记录 200 名员工、去重会话、进程内替身的复核调度基线。
func Benchmark_RecheckBatch(b *testing.B) {
	now := reviewTestNow()
	env := newReviewTestEnv(b, now)
	env.options.BatchSize = 200
	env.options.BatchTimeout = 210 * time.Second
	env.options.QueryTimeout = time.Second
	env.options.RetryLimit = 0
	env.options.RetryInterval = 0
	env.options.Budget = 10 * time.Minute
	env.config.LeaseDuration = 211 * time.Second
	env.config.DueAfter = time.Minute
	for index := 1; index <= 200; index++ {
		account := reviewTestAccount(reviewTestAccountID(index), fmt.Sprintf("union-bench-%04d", index), now.Add(-10*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(index*2-1), account.Id, now))
		env.seedSession(reviewTestSession(reviewTestSessionID(index*2), account.Id, now))
	}
	env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
		return DirectoryEvidence{TenantKey: tenantKey, UnionID: unionID}, nil
	})
	service := env.buildService("benchmark")
	ctx := context.Background()
	if result, err := service.RecheckBatch(ctx); err != nil {
		b.Fatalf("预热 RecheckBatch() error = %v", err)
	} else if result.Unchanged != 200 {
		b.Fatalf("预热 Unchanged = %d; want 200", result.Unchanged)
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.ReportMetric(float64(runtime.GOMAXPROCS(0)), "gomaxprocs")
	b.ReportMetric(float64(runtime.NumCPU()), "cpus")
	b.Logf("进程内事务替身 + 合成通讯录替身；200 员工各 2 条会话去重；%s %s/%s；不代表真实飞书或多实例容量",
		runtime.Version(), runtime.GOOS, runtime.GOARCH)
	var lastErr error
	var lastResult ReviewBatchResult
	for i := 0; i < b.N; i++ {
		lastResult, lastErr = service.RecheckBatch(ctx)
		if lastErr == nil && (lastResult.Claimed != 200 || lastResult.Unchanged != 200) {
			b.Fatalf("RecheckBatch() Claimed=%d Unchanged=%d; want 200/200",
				lastResult.Claimed, lastResult.Unchanged)
		}
	}
	b.StopTimer()
	runtime.KeepAlive(lastResult)
	if lastErr != nil {
		b.Fatalf("RecheckBatch() error = %v", lastErr)
	}
}

// Test_RecheckBatch_RetryWaitUsesInjectedBudget 验证重试间隔由注入等待实现消耗并按重试上限停止。
func Test_RecheckBatch_RetryWaitUsesInjectedBudget(t *testing.T) {
	t.Run("[BR-07/AC-15] 重试间隔计入批次预算且失败后保留工作项", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		env.options.BatchSize = 1
		env.options.BatchTimeout = 3 * time.Minute
		env.options.QueryTimeout = time.Minute
		env.options.RetryLimit = 1
		env.options.RetryInterval = 30 * time.Second
		env.options.Budget = 3 * time.Minute
		env.config.LeaseDuration = 4 * time.Minute
		env.config.DueAfter = time.Minute
		account := reviewTestAccount(reviewTestAccountID(1), "union-retry-wait", now.Add(-2*time.Minute))
		env.seedAccount(account)
		env.seedSession(reviewTestSession(reviewTestSessionID(1), account.Id, now))
		var lookupCalls atomic.Int32
		env.directory.setLookup(func(context.Context, string, string) (DirectoryEvidence, error) {
			lookupCalls.Add(1)
			return DirectoryEvidence{}, errors.New("临时目录失败")
		})
		service := env.buildService("review-a")
		var sleeps []time.Duration
		service.sleep = func(ctx context.Context, delay time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			sleeps = append(sleeps, delay)
			env.clock.Advance(delay)
			return nil
		}
		result, err := service.RecheckBatch(context.Background())
		if err != nil {
			t.Fatalf("RecheckBatch() error = %v", err)
		}
		reviewTestWantInt(t, "Claimed", result.Claimed, 1)
		reviewTestWantInt(t, "Failed", result.Failed, 1)
		item := reviewTestItem(result.Items, account.UnionId)
		reviewTestWantInt(t, "查询尝试次数", item.Attempts, 2)
		reviewTestWantInt(t, "目录查询次数", int(lookupCalls.Load()), 2)
		if len(sleeps) != 1 || sleeps[0] != 30*time.Second {
			t.Errorf("重试等待 = %v; want [30s]", sleeps)
		}
		reviewTestWantInt64(t, "失败不刷新核验时间", env.account(account.Id).LastVerifiedAt, account.LastVerifiedAt)
		for _, work := range env.allWorkItems() {
			reviewTestWantString(t, "重试后释放租约", work.LeaseOwner, "")
		}
	})
}

// Test_RecheckBatch_500PersonSlowDirectoryRejectsWorstCase 验证 500 人慢目录的最坏队列在认领前被拒绝。
func Test_RecheckBatch_500PersonSlowDirectoryRejectsWorstCase(t *testing.T) {
	t.Run("[BR-07/AC-15] 每员工 2 秒的 500 人最坏队列超过 15 分钟且不得启动复核", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		env.options.BatchSize = 100
		env.options.BatchTimeout = 210 * time.Second
		env.options.QueryTimeout = 2 * time.Second
		env.options.RetryLimit = 0
		env.options.RetryInterval = 0
		env.options.Budget = 10 * time.Minute
		env.config.PersistenceBudget = time.Millisecond
		env.config.LeaseDuration = 211 * time.Second
		env.config.DueAfter = time.Second
		accounts := make([]*pb.AdminAccountModel, 0, 500)
		for index := 1; index <= 500; index++ {
			account := reviewTestAccount(
				reviewTestAccountID(index), fmt.Sprintf("union-slow-%04d", index), now.Add(-time.Minute),
			)
			accounts = append(accounts, account)
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index), account.Id, now))
		}
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			env.clock.Advance(2 * time.Second)
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		config := env.config
		config.Options = env.options
		if worst := reviewQueueWorst(config, 500); worst <= _MAX_REVIEW_BUDGET {
			t.Fatalf("500 人最坏队列耗时 = %v; 测试前提要求超过 15 分钟", worst)
		}
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err == nil || !errors.Is(err, errReviewBudgetExhausted) {
			t.Fatalf("RecheckBatch() error = %v; want errReviewBudgetExhausted", err)
		}
		reviewTestWantBool(t, "最坏队列拒绝标记", result.BudgetExhausted, true)
		reviewTestWantInt(t, "认领员工数", result.Claimed, 0)
		reviewTestWantInt(t, "应用员工数", result.Applied, 0)
		reviewTestWantInt(t, "目录查询次数", env.directory.total(), 0)
		reviewTestWantInt64(t, "拒绝不推进受控时钟", env.clock.Now().Sub(now).Microseconds(), 0)
		for _, account := range accounts {
			got := env.account(account.Id)
			reviewTestWantInt64(t, "拒绝不刷新核验时间", got.LastVerifiedAt, account.LastVerifiedAt)
			reviewTestWantInt64(t, "拒绝不推进证据版本", int64(got.EvidenceVersion), int64(account.EvidenceVersion))
		}
		if items := env.allWorkItems(); len(items) != 0 {
			t.Errorf("拒绝回滚后工作项 = %d; want 0", len(items))
		}
	})
}

// Test_RecheckBatch_HardCutsWhenPersistenceExceedsReserve 验证落库/锁等待超过预留后硬截止且不再放行后续员工。
func Test_RecheckBatch_HardCutsWhenPersistenceExceedsReserve(t *testing.T) {
	t.Run("[BR-07/AC-15] 持久化耗时越过预留后停止后续员工并报告总预算截止", func(t *testing.T) {
		now := reviewTestNow()
		env := newReviewTestEnv(t, now)
		env.options.BatchSize = 2
		env.options.BatchTimeout = 9 * time.Second
		env.options.QueryTimeout = 2 * time.Second
		env.options.RetryLimit = 0
		env.options.RetryInterval = 0
		env.options.Budget = 9 * time.Second
		env.config.PersistenceBudget = time.Second
		env.config.LeaseDuration = 10 * time.Second
		env.config.DueAfter = time.Second
		accounts := make([]*pb.AdminAccountModel, 0, 2)
		for index := 1; index <= 2; index++ {
			account := reviewTestAccount(
				reviewTestAccountID(index), fmt.Sprintf("union-persist-%d", index), now.Add(-time.Minute),
			)
			accounts = append(accounts, account)
			env.seedAccount(account)
			env.seedSession(reviewTestSession(reviewTestSessionID(index), account.Id, now))
		}
		env.directory.setLookup(func(_ context.Context, tenantKey, unionID string) (DirectoryEvidence, error) {
			return reviewTestEvidence(
				tenantKey, unionID, EmploymentActive, TenureAttributionUnknown, SuperAdminUnavailable,
			), nil
		})
		// 每次写事务（认领、资格合并、审计、工作项收尾）消耗 2 秒，超过每员工 1 秒的持久化预留。
		env.setBeforeWrite(func() { env.clock.Advance(2 * time.Second) })
		service := env.buildService("review-a")
		result, err := service.RecheckBatch(context.Background())
		if err == nil || !errors.Is(err, errReviewBudgetExhausted) {
			t.Fatalf("RecheckBatch() error = %v; want errReviewBudgetExhausted", err)
		}
		reviewTestWantBool(t, "预算耗尽标记", result.BudgetExhausted, true)
		reviewTestWantInt(t, "认领员工数", result.Claimed, 2)
		reviewTestWantInt(t, "已应用员工数", result.Applied, 1)
		reviewTestWantInt(t, "跳过员工数", result.Skipped, 1)
		reviewTestWantInt(t, "失败员工数", result.Failed, 0)
		reviewTestWantInt(t, "目录查询次数", env.directory.total(), 1)
		first := env.account(accounts[0].Id)
		if first.LastVerifiedAt <= accounts[0].LastVerifiedAt {
			t.Errorf("首名员工核验时间未更新: %d", first.LastVerifiedAt)
		}
		second := env.account(accounts[1].Id)
		reviewTestWantInt64(t, "预算截断不刷新后续员工核验时间", second.LastVerifiedAt, accounts[1].LastVerifiedAt)
		reviewTestWantInt64(t, "预算截断不推进后续员工证据版本", int64(second.EvidenceVersion), int64(accounts[1].EvidenceVersion))
		skipped := reviewTestItem(result.Items, accounts[1].UnionId)
		if skipped.Status != ReviewItemSkipped || !skipped.BudgetExhausted || !errors.Is(skipped.Err, errReviewBudgetExhausted) {
			t.Errorf("后续员工条目 = %+v; want Skipped + BudgetExhausted + 预算原因", skipped)
		}
		for _, work := range env.allWorkItems() {
			reviewTestWantString(t, "硬截止后释放租约", work.LeaseOwner, "")
		}
	})
}
