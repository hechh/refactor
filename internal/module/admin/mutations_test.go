package admin

// 本文件覆盖账号与角色组管理写入在提交锁内的会话、资格、安全栅栏、实时授权、
// 三类配置版本和成功审计原子性。测试只替换事务与时钟等外部依赖，保留真实业务入口。
// 并发场景用测试替身的互斥写事务复现提交顺序；它证明应用的锁内裁决与副作用，
// 不证明生产 MySQL 行锁、隔离级别或吞吐。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

var (
	mutationTestTenant       = "tenant-mutation-synthetic"
	mutationTestOperatorID   = mutationTestID(1)
	mutationTestSuperID      = mutationTestID(2)
	mutationTestTargetID     = mutationTestID(3)
	mutationTestTarget2ID    = mutationTestID(4)
	mutationTestDisabledID   = mutationTestID(5)
	mutationTestDisabledMem  = mutationTestID(6)
	mutationTestLimitedID    = mutationTestID(7)
	mutationTestPeerID       = mutationTestID(8)
	mutationTestBuiltinGroup = mutationTestID(101)
	mutationTestOpsGroup     = mutationTestID(102)
	mutationTestTeamA        = mutationTestID(103)
	mutationTestTeamB        = mutationTestID(104)
	mutationTestTeamDisabled = mutationTestID(105)
	mutationTestRoleEmpty    = mutationTestID(106)
	mutationTestRoleBound    = mutationTestID(107)
	mutationTestRoleSource   = mutationTestID(108)
	mutationTestLimitedGroup = mutationTestID(109)
	mutationTestTraceID      = "trace-mutation-synthetic"
	mutationTestOperatorTok  = mutationTestToken(0x11)
	mutationTestSuperTok     = mutationTestToken(0x22)
	mutationTestTargetTok    = mutationTestToken(0x33)
	mutationTestPeerTok      = mutationTestToken(0x44)
)

func mutationTestID(value int) string {
	return fmt.Sprintf("%032x", value)
}

func mutationTestToken(fill byte) string {
	raw := make([]byte, 32)
	for index := range raw {
		raw[index] = fill
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func mutationTestNow() time.Time {
	return time.Date(2026, time.December, 17, 3, 4, 5, 123456000, time.UTC)
}

func mutationTestKey(parts ...string) string {
	return strings.Join(parts, "|")
}

func mutationTestRelationKey(groupID, accountID string) string {
	return mutationTestKey(mutationTestTenant, groupID, accountID)
}

func mutationTestPermissionKey(groupID, permissionID string) string {
	return mutationTestKey(mutationTestTenant, groupID, permissionID)
}

func mutationTestAllPermissions() []Permission {
	return []Permission{
		PermissionViewAccountPermissions,
		PermissionAssignAccountPermissions,
		PermissionViewRolePermissions,
		PermissionCreateRolePermissions,
		PermissionEditRolePermissions,
		PermissionCopyRolePermissions,
		PermissionDeleteRolePermissions,
	}
}

func mutationTestPermissionStrings(permissions ...Permission) []string {
	out := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		out = append(out, string(permission))
	}
	sort.Strings(out)
	return out
}

func mutationTestAccount(id int, opts ...func(*pb.AdminAccountModel)) *pb.AdminAccountModel {
	now := mutationTestNow()
	account := &pb.AdminAccountModel{
		Id:                 mutationTestID(id),
		TenantKey:          mutationTestTenant,
		UnionId:            fmt.Sprintf("union-mutation-%d", id),
		Name:               fmt.Sprintf("员工-%d", id),
		QualificationState: pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE,
		SuperAdminState:    pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE,
		LastVerifiedAt:     now.Add(-time.Minute).UnixMicro(),
		BindingVersion:     1,
		CreatedAt:          now.Add(-24 * time.Hour).UnixMicro(),
		UpdatedAt:          now.Add(-time.Minute).UnixMicro(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(account)
		}
	}
	return account
}

func mutationTestWithSuper(account *pb.AdminAccountModel) {
	account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
	account.SuperAdminGeneration = 1
}

func mutationTestWithSuperPaused(account *pb.AdminAccountModel) {
	account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
	account.SuperAdminGeneration = 1
}

func mutationTestWithDisabled(account *pb.AdminAccountModel) {
	account.ManuallyDisabled = true
}

func mutationTestGroup(id int, name string, enabled bool, builtinKey string) *pb.AdminRoleGroupModel {
	now := mutationTestNow()
	return &pb.AdminRoleGroupModel{
		Id:                mutationTestID(id),
		TenantKey:         mutationTestTenant,
		Name:              name,
		BuiltinKey:        builtinKey,
		Enabled:           enabled,
		PermissionVersion: 1,
		DelegationVersion: 1,
		CreatedAt:         now.Add(-24 * time.Hour).UnixMicro(),
		UpdatedAt:         now.Add(-time.Minute).UnixMicro(),
	}
}

type mutationTestState struct {
	accounts       map[string]*pb.AdminAccountModel
	groups         map[string]*pb.AdminRoleGroupModel
	permissions    map[string]*pb.AdminGroupPermissionModel
	members        map[string]*pb.AdminGroupMemberModel
	delegates      map[string]*pb.AdminGroupDelegateModel
	sessions       map[string]*pb.AdminSessionModel
	audits         map[string]*pb.AdminAuditModel
	securityStates map[string]*pb.AdminSecurityStateModel
}

func newMutationTestState() *mutationTestState {
	return &mutationTestState{
		accounts:       make(map[string]*pb.AdminAccountModel),
		groups:         make(map[string]*pb.AdminRoleGroupModel),
		permissions:    make(map[string]*pb.AdminGroupPermissionModel),
		members:        make(map[string]*pb.AdminGroupMemberModel),
		delegates:      make(map[string]*pb.AdminGroupDelegateModel),
		sessions:       make(map[string]*pb.AdminSessionModel),
		audits:         make(map[string]*pb.AdminAuditModel),
		securityStates: make(map[string]*pb.AdminSecurityStateModel),
	}
}

func (s *mutationTestState) clone() *mutationTestState {
	cloned := newMutationTestState()
	for key, account := range s.accounts {
		cloned.accounts[key] = proto.Clone(account).(*pb.AdminAccountModel)
	}
	for key, group := range s.groups {
		cloned.groups[key] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	}
	for key, permission := range s.permissions {
		cloned.permissions[key] = proto.Clone(permission).(*pb.AdminGroupPermissionModel)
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
	for key, state := range s.securityStates {
		cloned.securityStates[key] = proto.Clone(state).(*pb.AdminSecurityStateModel)
	}
	return cloned
}

// mutationTestFake 实现租户事务与全部写原语：写事务串行持锁，提交时才发布暂存状态。
type mutationTestFake struct {
	writeMu       sync.Mutex
	stateMu       sync.RWMutex
	state         *mutationTestState
	callsMu       sync.Mutex
	calls         []string
	auditErr      error
	commitErr     error
	beforeWrite   func()
	commitGate    <-chan struct{}
	commitEntered chan struct{}
	commitOnce    sync.Once
}

func (f *mutationTestFake) record(event string) {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	f.calls = append(f.calls, event)
}

func (f *mutationTestFake) callCount(event string) int {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	count := 0
	for _, call := range f.calls {
		if call == event {
			count++
		}
	}
	return count
}

func (f *mutationTestFake) resetCalls() {
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	f.calls = nil
}

func (f *mutationTestFake) committedState() *mutationTestState {
	f.stateMu.RLock()
	defer f.stateMu.RUnlock()
	return f.state.clone()
}

func (f *mutationTestFake) updateState(fn func(*mutationTestState)) {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	fn(f.state)
}

// BeginTenantTransaction 为进程内替身开启只读或写事务；写事务在开始时获取串行写锁，
// 只修改暂存状态直到 Commit 成功发布。
func (f *mutationTestFake) BeginTenantTransaction(
	_ context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	if readOnly {
		f.record("begin-read")
		return &mutationTestTx{owner: f, readOnly: true, state: f.committedState()}, nil
	}
	f.record("begin-write")
	if hook := f.beforeWrite; hook != nil {
		hook()
	}
	f.writeMu.Lock()
	return &mutationTestTx{owner: f, state: f.committedState()}, nil
}

type mutationTestTx struct {
	owner     *mutationTestFake
	readOnly  bool
	state     *mutationTestState
	releaseMu sync.Once
	finished  bool
}

var (
	_ ITenantTransaction   = (*mutationTestTx)(nil)
	_ IMutationStateWriter = (*mutationTestTx)(nil)
)

func (t *mutationTestTx) release() {
	if t.readOnly {
		return
	}
	t.releaseMu.Do(func() { t.owner.writeMu.Unlock() })
}

// LockTenant 记录取锁事件；测试替身的串行化由 BeginTenantTransaction 获取的写锁承担。
func (t *mutationTestTx) LockTenant(context.Context, string, time.Time) error {
	t.owner.record("lock")
	return nil
}

// ReadAuthoritative 克隆当前暂存状态构造带受控读取时间的权威快照，并按稳定顺序排列集合。
func (t *mutationTestTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	t.owner.record("snapshot")
	snapshot := &AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, account := range t.state.accounts {
		if account.TenantKey == tenant {
			snapshot.Accounts = append(snapshot.Accounts, proto.Clone(account).(*pb.AdminAccountModel))
		}
	}
	sort.Slice(snapshot.Accounts, func(i, j int) bool { return snapshot.Accounts[i].Id < snapshot.Accounts[j].Id })
	for _, group := range t.state.groups {
		if group.TenantKey == tenant {
			snapshot.RoleGroups = append(snapshot.RoleGroups, proto.Clone(group).(*pb.AdminRoleGroupModel))
		}
	}
	sort.Slice(snapshot.RoleGroups, func(i, j int) bool { return snapshot.RoleGroups[i].Id < snapshot.RoleGroups[j].Id })
	for _, permission := range t.state.permissions {
		if permission.TenantKey == tenant {
			snapshot.GroupPermissions = append(
				snapshot.GroupPermissions,
				proto.Clone(permission).(*pb.AdminGroupPermissionModel),
			)
		}
	}
	sort.Slice(snapshot.GroupPermissions, func(i, j int) bool {
		left, right := snapshot.GroupPermissions[i], snapshot.GroupPermissions[j]
		if left.GroupId != right.GroupId {
			return left.GroupId < right.GroupId
		}
		return left.PermissionId < right.PermissionId
	})
	for _, member := range t.state.members {
		if member.TenantKey == tenant {
			snapshot.GroupMembers = append(
				snapshot.GroupMembers,
				proto.Clone(member).(*pb.AdminGroupMemberModel),
			)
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
			snapshot.GroupDelegates = append(
				snapshot.GroupDelegates,
				proto.Clone(delegate).(*pb.AdminGroupDelegateModel),
			)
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
			snapshot.Sessions = append(snapshot.Sessions, proto.Clone(session).(*pb.AdminSessionModel))
		}
	}
	sort.Slice(snapshot.Sessions, func(i, j int) bool {
		return snapshot.Sessions[i].SessionId < snapshot.Sessions[j].SessionId
	})
	for _, state := range t.state.securityStates {
		if state.TenantKey == tenant {
			snapshot.SecurityStates = append(
				snapshot.SecurityStates,
				proto.Clone(state).(*pb.AdminSecurityStateModel),
			)
		}
	}
	return snapshot, nil
}

// AppendAudit 把审计写入暂存状态或返回注入的审计失败；失败时由外层事务回滚承担。
func (t *mutationTestTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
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

// Commit 记录提交并可在同步屏障等待，随后发布暂存状态；注入提交错误时不发布且不自动重试。
func (t *mutationTestTx) Commit(context.Context) error {
	t.owner.record("commit")
	if entered := t.owner.commitEntered; entered != nil {
		t.owner.commitOnce.Do(func() { close(entered) })
	}
	if gate := t.owner.commitGate; gate != nil {
		<-gate
	}
	if t.owner.commitErr != nil {
		t.release()
		t.finished = true
		return t.owner.commitErr
	}
	t.owner.stateMu.Lock()
	t.owner.state = t.state.clone()
	t.owner.stateMu.Unlock()
	t.release()
	t.finished = true
	return nil
}

// Rollback 丢弃暂存状态并释放写事务锁，用于回调失败或只读快照结束。
func (t *mutationTestTx) Rollback(context.Context) error {
	t.owner.record("rollback")
	t.release()
	t.finished = true
	return nil
}

// InsertAccount 在暂存状态插入账号副本，模拟新账号写入。
func (t *mutationTestTx) InsertAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("insert-account")
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// UpdateAccount 在暂存状态覆盖目标账号；目标不存在时返回错误。
func (t *mutationTestTx) UpdateAccount(_ context.Context, account *pb.AdminAccountModel) error {
	t.owner.record("update-account")
	if _, exists := t.state.accounts[account.Id]; !exists {
		return errors.New("测试替身：更新目标账号不存在")
	}
	t.state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	return nil
}

// InsertGroupMember 在暂存状态新增成员绑定；同租户组与账号重复时返回错误。
func (t *mutationTestTx) InsertGroupMember(_ context.Context, member *pb.AdminGroupMemberModel) error {
	t.owner.record("insert-member")
	key := mutationTestRelationKey(member.GroupId, member.AccountId)
	if _, exists := t.state.members[key]; exists {
		return errors.New("测试替身：成员绑定已存在")
	}
	t.state.members[key] = proto.Clone(member).(*pb.AdminGroupMemberModel)
	return nil
}

// DeleteGroupMember 删除指定成员绑定；绑定不存在时返回错误。
func (t *mutationTestTx) DeleteGroupMember(_ context.Context, tenantKey, groupID, accountID string) error {
	t.owner.record("delete-member")
	key := mutationTestKey(tenantKey, groupID, accountID)
	if _, exists := t.state.members[key]; !exists {
		return errors.New("测试替身：待删除成员绑定不存在")
	}
	delete(t.state.members, key)
	return nil
}

// DeleteGroupDelegate 删除指定组委派；委派不存在时返回错误。
func (t *mutationTestTx) DeleteGroupDelegate(_ context.Context, tenantKey, groupID, accountID string) error {
	t.owner.record("delete-delegate")
	key := mutationTestKey(tenantKey, groupID, accountID)
	if _, exists := t.state.delegates[key]; !exists {
		return errors.New("测试替身：待删除委派不存在")
	}
	delete(t.state.delegates, key)
	return nil
}

// UpdateRoleGroupDelegationVersion 覆盖角色组委派版本与更新时间，供复用资格写原语的接口使用。
func (t *mutationTestTx) UpdateRoleGroupDelegationVersion(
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

// InsertRoleGroup 在暂存状态插入角色组副本；ID 重复时返回错误。
func (t *mutationTestTx) InsertRoleGroup(
	_ context.Context,
	group *pb.AdminRoleGroupModel,
) error {
	t.owner.record("insert-role-group")
	if _, exists := t.state.groups[group.Id]; exists {
		return errors.New("测试替身：角色组 ID 重复")
	}
	t.state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	return nil
}

// UpdateRoleGroup 在暂存状态覆盖角色组；目标不存在时返回错误。
func (t *mutationTestTx) UpdateRoleGroup(
	_ context.Context,
	group *pb.AdminRoleGroupModel,
) error {
	t.owner.record("update-role-group")
	if _, exists := t.state.groups[group.Id]; !exists {
		return errors.New("测试替身：更新目标角色组不存在")
	}
	t.state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	return nil
}

// DeleteRoleGroup 按租户和组 ID 删除暂存角色组；目标不存在时返回错误。
func (t *mutationTestTx) DeleteRoleGroup(
	_ context.Context,
	tenantKey, groupID string,
) error {
	t.owner.record("delete-role-group")
	group, exists := t.state.groups[groupID]
	if !exists || group.TenantKey != tenantKey {
		return errors.New("测试替身：待删除角色组不存在")
	}
	delete(t.state.groups, groupID)
	return nil
}

// InsertGroupPermission 新增一条组权限项；组合键重复时返回错误。
func (t *mutationTestTx) InsertGroupPermission(
	_ context.Context,
	permission *pb.AdminGroupPermissionModel,
) error {
	t.owner.record("insert-permission")
	key := mutationTestPermissionKey(permission.GroupId, permission.PermissionId)
	if _, exists := t.state.permissions[key]; exists {
		return errors.New("测试替身：权限项已存在")
	}
	t.state.permissions[key] = proto.Clone(permission).(*pb.AdminGroupPermissionModel)
	return nil
}

// DeleteGroupPermission 删除一条组权限项；权限项不存在时返回错误。
func (t *mutationTestTx) DeleteGroupPermission(
	_ context.Context,
	tenantKey, groupID, permissionID string,
) error {
	t.owner.record("delete-permission")
	key := mutationTestKey(tenantKey, groupID, permissionID)
	if _, exists := t.state.permissions[key]; !exists {
		return errors.New("测试替身：待删除权限项不存在")
	}
	delete(t.state.permissions, key)
	return nil
}

// InsertGroupDelegate 新增一条组委派关系；关系重复时返回错误。
func (t *mutationTestTx) InsertGroupDelegate(
	_ context.Context,
	delegate *pb.AdminGroupDelegateModel,
) error {
	t.owner.record("insert-delegate")
	key := mutationTestRelationKey(delegate.GroupId, delegate.AccountId)
	if _, exists := t.state.delegates[key]; exists {
		return errors.New("测试替身：委派已存在")
	}
	t.state.delegates[key] = proto.Clone(delegate).(*pb.AdminGroupDelegateModel)
	return nil
}

type mutationTestQualificationStub struct{}

// ResolveLoginEligibility 只满足会话服务构造依赖；本文件的管理写入测试不调用登录资格入口。
func (mutationTestQualificationStub) ResolveLoginEligibility(
	context.Context,
	LoginIdentity,
) (LoginEligibility, error) {
	return LoginEligibility{}, errors.New("测试替身：登录资格不在本用例范围")
}

type mutationTestProtectorStub struct{}

// Seal 只满足刷新结果保护依赖；本文件不触发刷新轮换。
func (mutationTestProtectorStub) Seal(context.Context, []byte) (string, []byte, error) {
	return "", nil, errors.New("测试替身：刷新保护不在本用例范围")
}

// Unseal 只满足刷新结果保护依赖；本文件不读取刷新重试材料。
func (mutationTestProtectorStub) Unseal(context.Context, string, []byte) ([]byte, error) {
	return nil, errors.New("测试替身：刷新保护不在本用例范围")
}

type mutationTestAlertsStub struct{}

// RecordSessionAlert 接收会话安全告警；本文件不产生刷新重用类告警。
func (mutationTestAlertsStub) RecordSessionAlert(context.Context, SessionSecurityAlert) {}

type mutationTestClock struct {
	now time.Time
}

// Now 返回受控时钟当前时间，为权威快照和会话期限提供固定基准。
func (c *mutationTestClock) Now() time.Time {
	return c.now
}

// Advance 推进受控时钟，用于构造在职新鲜度、Access 窗口与提交先后等边界。
func (c *mutationTestClock) Advance(delta time.Duration) {
	c.now = c.now.Add(delta)
}

type mutationTestIDs struct {
	mu   sync.Mutex
	next uint64
}

// Next 返回递增的 32 位小写十六进制确定性 ID，并保证并发调用互斥。
func (g *mutationTestIDs) Next() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	return fmt.Sprintf("%032x", g.next), nil
}

type mutationTestEnv struct {
	t          *testing.T
	fake       *mutationTestFake
	clock      *mutationTestClock
	store      *adminStore
	service    *MutationService
	sessionSvc *SessionService
	gate       *SecurityGate
	fence      *SecurityFence
	ids        *mutationTestIDs
}

func newMutationTestEnv(t *testing.T) *mutationTestEnv {
	t.Helper()
	clock := &mutationTestClock{now: mutationTestNow()}
	fake := &mutationTestFake{state: newMutationTestState()}
	env := &mutationTestEnv{t: t, fake: fake, clock: clock}
	env.seedBase()
	store, err := newAdminStore(fake, clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	sessionSvc, err := newSessionService(store, sessionServiceDependencies{
		TenantKey:     mutationTestTenant,
		Qualification: mutationTestQualificationStub{},
		Protector:     mutationTestProtectorStub{},
		Alerts:        mutationTestAlertsStub{},
	})
	if err != nil {
		t.Fatalf("newSessionService() error = %v", err)
	}
	service, err := newMutationService(store, mutationTestTenant)
	if err != nil {
		t.Fatalf("newMutationService() error = %v", err)
	}
	ids := &mutationTestIDs{next: 0x500}
	service.newID = ids.Next
	gate, err := newSecurityGate(store, mutationTestTenant, nil)
	if err != nil {
		t.Fatalf("newSecurityGate() error = %v", err)
	}
	fence, err := gate.Admit(context.Background(), SecurityReceipt{
		Scope:            "gin-admin/bff/v1",
		Nonce:            "nonce-mutation-synthetic",
		ExpiresAt:        clock.now.Add(time.Hour),
		WriterGeneration: 0,
		Evidence:         []byte("synthetic-proof"),
	})
	if err != nil {
		t.Fatalf("SecurityGate.Admit() error = %v", err)
	}
	env.store = store
	env.service = service
	env.sessionSvc = sessionSvc
	env.gate = gate
	env.fence = fence
	env.ids = ids
	return env
}

func (e *mutationTestEnv) seedBase() {
	e.seedAccount(mutationTestAccount(1))
	e.seedAccount(mutationTestAccount(2, mutationTestWithSuper))
	e.seedAccount(mutationTestAccount(3))
	e.seedAccount(mutationTestAccount(4))
	e.seedAccount(mutationTestAccount(5, mutationTestWithDisabled))
	e.seedAccount(mutationTestAccount(6, mutationTestWithDisabled))
	e.seedAccount(mutationTestAccount(7))

	e.seedGroup(mutationTestGroup(101, "内置超管组", true, "super_admin"))
	e.seedGroup(mutationTestGroup(102, "操作员组", true, ""))
	e.seedGroup(mutationTestGroup(103, "甲组", true, ""))
	e.seedGroup(mutationTestGroup(104, "乙组", true, ""))
	e.seedGroup(mutationTestGroup(105, "停用组", false, ""))
	e.seedGroup(mutationTestGroup(106, "空绑定组", true, ""))
	e.seedGroup(mutationTestGroup(107, "有绑定组", true, ""))
	e.seedGroup(mutationTestGroup(108, "可复制组", true, ""))
	e.seedGroup(mutationTestGroup(109, "受限操作员组", true, ""))

	for _, permission := range mutationTestAllPermissions() {
		e.seedPermission(101, permission)
		e.seedPermission(102, permission)
		if permission != PermissionViewAccountPermissions {
			e.seedPermission(109, permission)
		}
	}
	e.seedPermission(103, PermissionViewAccountPermissions)
	e.seedPermission(104, PermissionViewAccountPermissions)
	e.seedPermission(105, PermissionViewAccountPermissions)
	e.seedPermission(106, PermissionViewRolePermissions)
	e.seedPermission(107, PermissionViewRolePermissions)
	e.seedPermission(108, PermissionViewRolePermissions)

	e.seedMember(101, 2)
	e.seedMember(102, 1)
	e.seedMember(103, 3)
	e.seedMember(103, 5)
	e.seedMember(107, 6)
	e.seedMember(109, 7)

	e.seedDelegate(103, 1)
	e.seedDelegate(104, 1)
	e.seedDelegate(105, 1)
	e.seedDelegate(107, 1)
	e.seedDelegate(108, 3)
	e.seedDelegate(108, 4)

	e.seedSession(mutationTestID(1), mutationTestOperatorTok)
	e.seedSession(mutationTestID(2), mutationTestSuperTok)
	e.seedSession(mutationTestID(3), mutationTestTargetTok)
	e.seedSession(mutationTestLimitedID, mutationTestLimitedToken())
}

func (e *mutationTestEnv) seedAccount(account *pb.AdminAccountModel) {
	e.fake.updateState(func(state *mutationTestState) {
		state.accounts[account.Id] = proto.Clone(account).(*pb.AdminAccountModel)
	})
}

func (e *mutationTestEnv) seedGroup(group *pb.AdminRoleGroupModel) {
	e.fake.updateState(func(state *mutationTestState) {
		state.groups[group.Id] = proto.Clone(group).(*pb.AdminRoleGroupModel)
	})
}

func (e *mutationTestEnv) seedPermission(groupNumber int, permission Permission) {
	e.seedPermissionID(mutationTestID(groupNumber), permission)
}

func (e *mutationTestEnv) seedPermissionID(groupID string, permission Permission) {
	e.fake.updateState(func(state *mutationTestState) {
		key := mutationTestPermissionKey(groupID, string(permission))
		state.permissions[key] = &pb.AdminGroupPermissionModel{
			TenantKey:    mutationTestTenant,
			GroupId:      groupID,
			PermissionId: string(permission),
			CreatedAt:    mutationTestNow().Add(-time.Hour).UnixMicro(),
		}
	})
}

func (e *mutationTestEnv) seedMember(groupNumber int, accountNumber int) {
	groupID := mutationTestID(groupNumber)
	accountID := mutationTestID(accountNumber)
	e.fake.updateState(func(state *mutationTestState) {
		key := mutationTestRelationKey(groupID, accountID)
		state.members[key] = &pb.AdminGroupMemberModel{
			TenantKey: mutationTestTenant,
			GroupId:   groupID,
			AccountId: accountID,
			CreatedAt: mutationTestNow().Add(-time.Hour).UnixMicro(),
		}
	})
}

func (e *mutationTestEnv) seedDelegate(groupNumber int, accountNumber int) {
	groupID := mutationTestID(groupNumber)
	accountID := mutationTestID(accountNumber)
	e.fake.updateState(func(state *mutationTestState) {
		key := mutationTestRelationKey(groupID, accountID)
		state.delegates[key] = &pb.AdminGroupDelegateModel{
			TenantKey: mutationTestTenant,
			GroupId:   groupID,
			AccountId: accountID,
			CreatedAt: mutationTestNow().Add(-time.Hour).UnixMicro(),
		}
	})
}

func (e *mutationTestEnv) seedSession(accountID, token string) string {
	e.t.Helper()
	now := mutationTestNow()
	var sessionID string
	e.fake.updateState(func(state *mutationTestState) {
		account := state.accounts[accountID]
		if account == nil {
			e.t.Fatalf("seedSession: 账号 %s 不存在", accountID)
		}
		sessionID = mutationTestID(300 + len(state.sessions))
		state.sessions[sessionID] = &pb.AdminSessionModel{
			SessionId:               sessionID,
			TenantKey:               mutationTestTenant,
			AccountId:               accountID,
			FirstLoginAt:            now.Add(-time.Hour).UnixMicro(),
			LastQualifiedActivityAt: now.Add(-5 * time.Minute).UnixMicro(),
			AbsoluteExpiresAt:       now.Add(24 * time.Hour).UnixMicro(),
			AccessExpiresAt:         now.Add(time.Hour).UnixMicro(),
			AccountGeneration:       account.AccountGeneration,
			SuperAdminGeneration:    account.SuperAdminGeneration,
			SecurityGeneration:      0,
			CurrentAccessDigest:     sessionTokenDigest(token),
			CurrentRefreshDigest:    sessionTokenDigest("refresh-" + token),
			CreatedAt:               now.Add(-time.Hour).UnixMicro(),
			UpdatedAt:               now.Add(-5 * time.Minute).UnixMicro(),
		}
	})
	return sessionID
}

func (e *mutationTestEnv) seedAudit(audit *pb.AdminAuditModel) {
	e.fake.updateState(func(state *mutationTestState) {
		state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	})
}

func (e *mutationTestEnv) caller(token string) MutationCaller {
	e.t.Helper()
	session, err := e.sessionSvc.Authenticate(context.Background(), token, e.fence)
	if err != nil {
		e.t.Fatalf("SessionService.Authenticate() error = %v", err)
	}
	return MutationCaller{
		Session: session,
		Fence:   e.fence,
		Source:  "admin_management_test",
		TraceID: mutationTestTraceID,
	}
}

func (e *mutationTestEnv) current() *mutationTestState {
	return e.fake.committedState()
}

func (e *mutationTestEnv) updateState(fn func(*mutationTestState)) {
	e.fake.updateState(fn)
}

func (e *mutationTestEnv) removeGroupPermissions(groupID string) {
	e.updateState(func(state *mutationTestState) {
		for key, permission := range state.permissions {
			if permission.GroupId == groupID {
				delete(state.permissions, key)
			}
		}
	})
}

func (e *mutationTestEnv) setGroupPermissions(groupID string, permissions ...Permission) {
	e.removeGroupPermissions(groupID)
	for _, permission := range permissions {
		e.seedPermissionID(groupID, permission)
	}
}

func (e *mutationTestEnv) removeDelegate(groupID string, accountNumber int) {
	accountID := mutationTestID(accountNumber)
	e.updateState(func(state *mutationTestState) {
		delete(state.delegates, mutationTestRelationKey(groupID, accountID))
	})
}

func (e *mutationTestEnv) setAccountField(accountID string, change func(*pb.AdminAccountModel)) {
	e.updateState(func(state *mutationTestState) {
		account := state.accounts[accountID]
		if account == nil {
			e.t.Fatalf("setAccountField: 账号 %s 不存在", accountID)
		}
		change(account)
	})
}

type mutationTestCommitGate struct {
	entered <-chan struct{}
	gate    chan struct{}
}

func (e *mutationTestEnv) holdNextCommit() *mutationTestCommitGate {
	entered := make(chan struct{})
	gate := make(chan struct{})
	e.fake.commitEntered = entered
	e.fake.commitGate = gate
	return &mutationTestCommitGate{entered: entered, gate: gate}
}

func (g *mutationTestCommitGate) release() {
	close(g.gate)
}

func (e *mutationTestEnv) notifyNextWriteBegin() <-chan struct{} {
	begin := make(chan struct{})
	var once sync.Once
	e.fake.beforeWrite = func() {
		once.Do(func() { close(begin) })
	}
	return begin
}

func mutationTestRequireCode(t *testing.T, err error, want pb.ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want code %v", want)
	}
	var target *uerror.UError
	if !errors.As(err, &target) {
		t.Fatalf("error = %v, want *uerror.UError code %v", err, want)
	}
	if got := pb.ErrorCode(target.GetCode()); got != want {
		t.Fatalf("error code = %v (%v), want %v", got, err, want)
	}
}

func mutationTestRequireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error = %v", err)
	}
}

func mutationTestAudits(state *mutationTestState, action string) []*pb.AdminAuditModel {
	out := make([]*pb.AdminAuditModel, 0)
	for _, audit := range state.audits {
		if audit.Action == action {
			out = append(out, audit)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OccurredAt != out[j].OccurredAt {
			return out[i].OccurredAt < out[j].OccurredAt
		}
		return out[i].Id < out[j].Id
	})
	return out
}

func mutationTestRequireAudit(
	t *testing.T,
	state *mutationTestState,
	action string,
) *pb.AdminAuditModel {
	t.Helper()
	audits := mutationTestAudits(state, action)
	if len(audits) != 1 {
		t.Fatalf("action %q audit count = %d, want 1", action, len(audits))
	}
	return audits[0]
}

func mutationTestSnapshotMap(t *testing.T, snapshot string) map[string]any {
	t.Helper()
	if snapshot == "" {
		return map[string]any{}
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(snapshot), &value); err != nil {
		t.Fatalf("audit snapshot 不是 JSON 对象: %v; snapshot=%q", err, snapshot)
	}
	return value
}

func mutationTestSnapshotStrings(t *testing.T, value any) []string {
	t.Helper()
	raw, ok := value.([]any)
	if !ok {
		t.Fatalf("snapshot 字段 = %#v, want 字符串数组", value)
	}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		text, ok := entry.(string)
		if !ok {
			t.Fatalf("snapshot 数组项 = %#v, want string", entry)
		}
		out = append(out, text)
	}
	return out
}

func mutationTestListGroupPermissions(state *mutationTestState, groupID string) []string {
	out := make([]string, 0)
	for _, permission := range state.permissions {
		if permission.GroupId == groupID {
			out = append(out, permission.PermissionId)
		}
	}
	sort.Strings(out)
	return out
}

func mutationTestListGroupMembers(state *mutationTestState, groupID string) []string {
	out := make([]string, 0)
	for _, member := range state.members {
		if member.GroupId == groupID {
			out = append(out, member.AccountId)
		}
	}
	sort.Strings(out)
	return out
}

func mutationTestListGroupDelegates(state *mutationTestState, groupID string) []string {
	out := make([]string, 0)
	for _, delegate := range state.delegates {
		if delegate.GroupId == groupID {
			out = append(out, delegate.AccountId)
		}
	}
	sort.Strings(out)
	return out
}

func mutationTestEqualStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func mutationTestRequireStrings(t *testing.T, got, want []string) {
	t.Helper()
	if !mutationTestEqualStrings(got, want) {
		t.Fatalf("slice = %v, want %v", got, want)
	}
}

// Test_SetAccountEnabled_BR03_BR08_BR17 验证人工启停的写锁内新鲜度、最后超管保护、范围拒绝与审计原子性。
func Test_SetAccountEnabled_BR03_BR08_BR17(t *testing.T) {
	t.Run("[BR-03/AC-07] 禁用递增账号撤销代次并保留绑定与同事务审计", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		targetBefore := before.accounts[mutationTestTargetID]

		err := env.service.SetAccountEnabled(context.Background(), super, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireNoError(t, err)

		after := env.current()
		target := after.accounts[mutationTestTargetID]
		if !target.ManuallyDisabled {
			t.Fatalf("ManuallyDisabled = false, want true")
		}
		if target.AccountGeneration != targetBefore.AccountGeneration+1 {
			t.Fatalf(
				"AccountGeneration = %d, want %d",
				target.AccountGeneration,
				targetBefore.AccountGeneration+1,
			)
		}
		if target.BindingVersion != targetBefore.BindingVersion {
			t.Fatalf("BindingVersion = %d, want %d", target.BindingVersion, targetBefore.BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("禁用后普通角色绑定丢失")
		}

		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_MANUAL_ACCOUNT_DISABLED)
		if audit.ActorType != _MUTATION_AUDIT_ACTOR_TYPE || audit.ActorId != mutationTestSuperID {
			t.Fatalf("audit actor = %s/%s, want %s/%s", audit.ActorType, audit.ActorId,
				_MUTATION_AUDIT_ACTOR_TYPE, mutationTestSuperID)
		}
		if audit.TargetType != _MUTATION_AUDIT_TARGET_ACCOUNT || audit.TargetId != mutationTestTargetID {
			t.Fatalf("audit target = %s/%s", audit.TargetType, audit.TargetId)
		}
		if audit.OccurredAt != mutationTestNow().UnixMicro() {
			t.Fatalf("audit OccurredAt = %d, want %d", audit.OccurredAt, mutationTestNow().UnixMicro())
		}
		if audit.TraceId != mutationTestTraceID || audit.Source != "admin_management_test" {
			t.Fatalf("audit trace/source = %q/%q", audit.TraceId, audit.Source)
		}
		beforeSnapshot := mutationTestSnapshotMap(t, audit.BeforeSnapshot)
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		if beforeSnapshot["manually_disabled"] != false || afterSnapshot["manually_disabled"] != true {
			t.Fatalf("audit snapshots 未记录人工状态变化: before=%v after=%v",
				beforeSnapshot["manually_disabled"], afterSnapshot["manually_disabled"])
		}
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, afterSnapshot["group_ids"]),
			[]string{mutationTestTeamA})

		_, err = env.sessionSvc.Authenticate(context.Background(), mutationTestTargetTok, env.fence)
		mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_CREDENTIAL)
	})

	t.Run("[BR-03/BR-07/AC-08] 启用核对在职新鲜度且不恢复旧会话", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		env.setAccountField(mutationTestTargetID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = mutationTestNow().Add(-2 * time.Minute).UnixMicro()
		})
		mutationTestRequireNoError(t, env.service.SetAccountEnabled(
			context.Background(),
			super,
			SetAccountEnabledInput{AccountID: mutationTestTargetID, Enabled: false},
		))
		afterDisable := env.current()
		disabled := afterDisable.accounts[mutationTestTargetID]
		if disabled.AccountGeneration != 1 {
			t.Fatalf("禁用后 AccountGeneration = %d, want 1", disabled.AccountGeneration)
		}
		auditCountAfterDisable := len(afterDisable.audits)

		env.clock.Advance(13 * time.Minute)
		err := env.service.SetAccountEnabled(context.Background(), super, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   true,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		rejected := env.current()
		stillDisabled := rejected.accounts[mutationTestTargetID]
		if !stillDisabled.ManuallyDisabled {
			t.Fatalf("在职新鲜度不满足时仍解除了人工禁用")
		}
		if stillDisabled.AccountGeneration != 1 {
			t.Fatalf("拒绝后 AccountGeneration = %d, want 1", stillDisabled.AccountGeneration)
		}
		if len(rejected.audits) != auditCountAfterDisable {
			t.Fatalf("拒绝后审计数 = %d, want %d", len(rejected.audits), auditCountAfterDisable)
		}

		env.setAccountField(mutationTestTargetID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = env.clock.now.UnixMicro()
		})
		mutationTestRequireNoError(t, env.service.SetAccountEnabled(
			context.Background(),
			super,
			SetAccountEnabledInput{AccountID: mutationTestTargetID, Enabled: true},
		))
		reenabled := env.current()
		target := reenabled.accounts[mutationTestTargetID]
		if target.ManuallyDisabled {
			t.Fatalf("ManuallyDisabled = true, want false")
		}
		if target.AccountGeneration != 1 {
			t.Fatalf("启用后 AccountGeneration = %d, want 保留已递增代次 1", target.AccountGeneration)
		}
		if target.BindingVersion != 1 {
			t.Fatalf("启用后 BindingVersion = %d, want 1", target.BindingVersion)
		}
		if _, ok := reenabled.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("启用后原有团队绑定不应丢失")
		}
		mutationTestRequireAudit(t, reenabled, _AUDIT_ACTION_MANUAL_ACCOUNT_ENABLED)

		_, err = env.sessionSvc.Authenticate(context.Background(), mutationTestTargetTok, env.fence)
		mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_CREDENTIAL)
	})

	t.Run("[BR-03/BR-08/AC-22] 最后一位有效超管不能人工禁用", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		err := env.service.SetAccountEnabled(context.Background(), super, SetAccountEnabledInput{
			AccountID: mutationTestSuperID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestSuperID].ManuallyDisabled {
			t.Fatalf("最后一位有效超管被禁用")
		}
		if after.accounts[mutationTestSuperID].AccountGeneration != before.accounts[mutationTestSuperID].AccountGeneration {
			t.Fatalf("拒绝不应推进撤销代次")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-03/BR-08/AC-22][Q-12] 暂停内置组权限的候选超管计数待定保守拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.seedAccount(mutationTestAccount(8, mutationTestWithSuperPaused))
		env.seedMember(101, 8)
		env.seedSession(mutationTestPeerID, mutationTestPeerTok)
		super := env.caller(mutationTestSuperTok)
		err := env.service.SetAccountEnabled(context.Background(), super, SetAccountEnabledInput{
			AccountID: mutationTestSuperID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestSuperID].ManuallyDisabled {
			t.Fatalf("Q-12 计数待定分支被放行")
		}
		if after.accounts[mutationTestSuperID].AccountGeneration != 0 {
			t.Fatalf("Q-12 拒绝不应推进撤销代次")
		}
		if len(after.audits) != 0 {
			t.Fatalf("Q-12 拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-03/AC-35] 普通管理员不能操作本人、超管或未获委派范围", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()

		err := env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestOperatorID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		err = env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestSuperID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		env.seedMember(106, 3)
		err = env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)

		after := env.current()
		for _, id := range []string{
			mutationTestOperatorID,
			mutationTestSuperID,
			mutationTestTargetID,
		} {
			if after.accounts[id].ManuallyDisabled {
				t.Fatalf("被拒绝的账号 %s 被禁用", id)
			}
			if after.accounts[id].AccountGeneration != before.accounts[id].AccountGeneration {
				t.Fatalf("被拒绝的账号 %s 推进了撤销代次", id)
			}
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-03/AC-08] 不具备在职资格的账号不能启用", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setAccountField(mutationTestTargetID, func(account *pb.AdminAccountModel) {
			account.QualificationState = pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED
			account.ManuallyDisabled = true
		})
		super := env.caller(mutationTestSuperTok)
		err := env.service.SetAccountEnabled(context.Background(), super, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   true,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !after.accounts[mutationTestTargetID].ManuallyDisabled {
			t.Fatalf("不具备在职资格的目标仍被启用")
		}
		if after.accounts[mutationTestTargetID].AccountGeneration != 0 {
			t.Fatalf("拒绝后 AccountGeneration 变化")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})
}

// Test_ReplaceBindings_BR13_BR17 验证绑定整份替换的委派范围、禁用与停用组边界、版本冲突和审计原子性。
func Test_ReplaceBindings_BR13_BR17(t *testing.T) {
	t.Run("[BR-13/AC-34] 普通管理员按实际变动组委派整份增删成功", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()

		version, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("BindingVersion = %d, want 2", version)
		}

		after := env.current()
		target := after.accounts[mutationTestTargetID]
		if target.BindingVersion != 2 {
			t.Fatalf("账号 BindingVersion = %d, want 2", target.BindingVersion)
		}
		if target.ManuallyDisabled || target.AccountGeneration != before.accounts[mutationTestTargetID].AccountGeneration {
			t.Fatalf("绑定整份替换不应变更账号人工状态或撤销代次")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; ok {
			t.Fatalf("甲组绑定仍存在")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestTargetID)]; !ok {
			t.Fatalf("乙组绑定未新增")
		}

		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ACCOUNT_BINDINGS_REPLACED)
		if audit.ActorId != mutationTestOperatorID || audit.TargetType != _MUTATION_AUDIT_TARGET_ACCOUNT ||
			audit.TargetId != mutationTestTargetID {
			t.Fatalf("audit actor/target = %s/%s/%s", audit.ActorId, audit.TargetType, audit.TargetId)
		}
		beforeSnapshot := mutationTestSnapshotMap(t, audit.BeforeSnapshot)
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, beforeSnapshot["group_ids"]),
			[]string{mutationTestTeamA})
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, afterSnapshot["group_ids"]),
			[]string{mutationTestTeamB})
		if beforeSnapshot["binding_version"] != float64(1) || afterSnapshot["binding_version"] != float64(2) {
			t.Fatalf("audit snapshots 未记录绑定版本变化: before=%v after=%v",
				beforeSnapshot["binding_version"], afterSnapshot["binding_version"])
		}
	})

	t.Run("[BR-13/AC-34] 任一拟变动组未获委派时整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.removeDelegate(mutationTestTeamB, 1)
		operator := env.caller(mutationTestOperatorTok)
		_, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestTargetID].BindingVersion != 1 {
			t.Fatalf("拒绝后 BindingVersion = %d, want 1", after.accounts[mutationTestTargetID].BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("整次拒绝时旧绑定被移除")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestTargetID)]; ok {
			t.Fatalf("整次拒绝时新增绑定已写入")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-13/AC-37] 人工禁用目标的混合撤销新增整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()

		_, err := env.service.ReplaceBindings(context.Background(), super, ReplaceBindingsInput{
			AccountID:      mutationTestDisabledID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestDisabledID].BindingVersion != 1 {
			t.Fatalf("拒绝后 BindingVersion = %d, want 1", after.accounts[mutationTestDisabledID].BindingVersion)
		}
		if !after.accounts[mutationTestDisabledID].ManuallyDisabled {
			t.Fatalf("拒绝后目标被启用")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestDisabledID)]; !ok {
			t.Fatalf("整次拒绝时旧绑定被移除")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestDisabledID)]; ok {
			t.Fatalf("整次拒绝时新增绑定已写入")
		}
		if after.accounts[mutationTestDisabledID].AccountGeneration !=
			before.accounts[mutationTestDisabledID].AccountGeneration {
			t.Fatalf("拒绝不应推进撤销代次")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-13/AC-36] 人工禁用目标只撤销保留绑定成功且不启用账号", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		version, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestDisabledID,
			BindingVersion: 1,
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("BindingVersion = %d, want 2", version)
		}
		after := env.current()
		target := after.accounts[mutationTestDisabledID]
		if !target.ManuallyDisabled {
			t.Fatalf("只撤销绑定时目标被误启用")
		}
		if target.AccountGeneration != before.accounts[mutationTestDisabledID].AccountGeneration {
			t.Fatalf("只撤销绑定不应推进撤销代次")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestDisabledID)]; ok {
			t.Fatalf("撤销的绑定仍然存在")
		}
		mutationTestRequireAudit(t, after, _AUDIT_ACTION_ACCOUNT_BINDINGS_REPLACED)
	})

	t.Run("[BR-13/BR-17/AC-38] 停用组禁止新增但保留绑定可撤销，启用后才可再新增", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		_, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTarget2ID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamDisabled},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		afterDenied := env.current()
		if _, ok := afterDenied.members[mutationTestRelationKey(mutationTestTeamDisabled, mutationTestTarget2ID)]; ok {
			t.Fatalf("停用组被新增绑定")
		}
		if afterDenied.accounts[mutationTestTarget2ID].BindingVersion != 1 || len(afterDenied.audits) != 0 {
			t.Fatalf("停用组新增被拒后仍产生状态或成功审计")
		}

		env.seedMember(105, 4)
		version, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTarget2ID,
			BindingVersion: 1,
			RemoveGroupIDs: []string{mutationTestTeamDisabled},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("撤销停用组保留绑定后的版本 = %d, want 2", version)
		}
		super := env.caller(mutationTestSuperTok)
		mutationTestRequireNoError(t, env.service.SetRoleEnabled(context.Background(), super, SetRoleEnabledInput{
			GroupID: mutationTestTeamDisabled,
			Enabled: true,
		}))
		version, err = env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTarget2ID,
			BindingVersion: 2,
			AddGroupIDs:    []string{mutationTestTeamDisabled},
		})
		mutationTestRequireNoError(t, err)
		if version != 3 {
			t.Fatalf("启用组新增绑定后的版本 = %d, want 3", version)
		}
		after := env.current()
		if !after.groups[mutationTestTeamDisabled].Enabled {
			t.Fatalf("组启用状态未生效")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamDisabled, mutationTestTarget2ID)]; !ok {
			t.Fatalf("重新启用后新增绑定未写入")
		}
	})

	t.Run("[BR-17/AC-46] 旧绑定版本整份冲突并保留新配置", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		version, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("首次写入后版本 = %d, want 2", version)
		}
		_, err = env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_VERSION_CONFLICT)
		after := env.current()
		if after.accounts[mutationTestTargetID].BindingVersion != 2 {
			t.Fatalf("版本冲突后 BindingVersion = %d, want 2", after.accounts[mutationTestTargetID].BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("版本冲突后原绑定被改动")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestTargetID)]; !ok {
			t.Fatalf("版本冲突后新配置被回退")
		}
		if len(mutationTestAudits(after, _AUDIT_ACTION_ACCOUNT_BINDINGS_REPLACED)) != 1 {
			t.Fatalf("版本冲突不应生成成功审计")
		}
	})

	t.Run("[BR-17/AC-46] 旧绑定版本即使当前组已停用也按版本冲突拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		super := env.caller(mutationTestSuperTok)
		_, err := env.service.ReplaceBindings(context.Background(), super, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
		})
		mutationTestRequireNoError(t, err)
		mutationTestRequireNoError(t, env.service.SetRoleEnabled(
			context.Background(),
			super,
			SetRoleEnabledInput{GroupID: mutationTestTeamB, Enabled: false},
		))
		_, err = env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_VERSION_CONFLICT)
		after := env.current()
		if after.accounts[mutationTestTargetID].BindingVersion != 2 {
			t.Fatalf("版本冲突后 BindingVersion = %d, want 2", after.accounts[mutationTestTargetID].BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("版本冲突后旧绑定被移除")
		}
		if len(after.audits) != 2 {
			t.Fatalf("版本冲突不应生成第三笔成功审计: audits=%d", len(after.audits))
		}
	})

	t.Run("[BR-13/BR-17/AC-35] 重复、交叠或非法标识输入整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		cases := []struct {
			name  string
			input ReplaceBindingsInput
		}{
			{
				name: "重复新增组",
				input: ReplaceBindingsInput{
					AccountID:      mutationTestTargetID,
					BindingVersion: 1,
					AddGroupIDs:    []string{mutationTestTeamB, mutationTestTeamB},
				},
			},
			{
				name: "新增与移除交集",
				input: ReplaceBindingsInput{
					AccountID:      mutationTestTargetID,
					BindingVersion: 1,
					AddGroupIDs:    []string{mutationTestTeamB},
					RemoveGroupIDs: []string{mutationTestTeamB},
				},
			},
			{
				name: "非法账号标识",
				input: ReplaceBindingsInput{
					AccountID:      "not-an-id",
					BindingVersion: 1,
				},
			},
			{
				name: "非法组标识",
				input: ReplaceBindingsInput{
					AccountID:      mutationTestTargetID,
					BindingVersion: 1,
					AddGroupIDs:    []string{"not-an-id"},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := env.service.ReplaceBindings(context.Background(), operator, tc.input)
				mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
			})
		}
		after := env.current()
		if after.accounts[mutationTestTargetID].BindingVersion != 1 {
			t.Fatalf("非法输入后 BindingVersion = %d, want 1", after.accounts[mutationTestTargetID].BindingVersion)
		}
		if len(after.audits) != 0 {
			t.Fatalf("非法输入后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-13/AC-35] 普通管理员不能修改本人绑定", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		_, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestOperatorID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestOperatorID].BindingVersion != 1 {
			t.Fatalf("拒绝后操作人 BindingVersion = %d, want 1",
				after.accounts[mutationTestOperatorID].BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestOperatorID)]; ok {
			t.Fatalf("普通管理员修改本人绑定成功")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-13/AC-34][Q-12] 其他不可用状态目标的绑定写入保守拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setAccountField(mutationTestTargetID, func(account *pb.AdminAccountModel) {
			account.QualificationState = pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED
		})
		super := env.caller(mutationTestSuperTok)
		_, err := env.service.ReplaceBindings(context.Background(), super, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("Q-12 分支拒绝后绑定被移除")
		}
		if after.accounts[mutationTestTargetID].BindingVersion != 1 || len(after.audits) != 0 {
			t.Fatalf("Q-12 分支拒绝后仍产生状态写入或成功审计")
		}
	})

	t.Run("[BR-13/BR-16/AC-44] 任何管理员都不能通过绑定入口新增内置组绑定", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		_, err := env.service.ReplaceBindings(context.Background(), super, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestBuiltinGroup},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestTargetID].BindingVersion != 1 {
			t.Fatalf("拒绝后 BindingVersion = %d, want 1", after.accounts[mutationTestTargetID].BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestBuiltinGroup, mutationTestTargetID)]; ok {
			t.Fatalf("内置组绑定通过普通绑定入口被新增")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})
}

// Test_CreateRole_BR14_BR18 验证新建角色组的权限范围、版本根初值与成功审计。
func Test_CreateRole_BR14_BR18(t *testing.T) {
	t.Run("[BR-14/BR-18/AC-39] 普通管理员在有效权限内新建普通组并写入版本根与审计", func(t *testing.T) {
		env := newMutationTestEnv(t)
		// 使用受限普通管理员作为操作人，避免超管绕过新建权限范围检查。
		limited := env.caller(mutationTestLimitedToken())
		before := env.current()
		groupID, err := env.service.CreateRole(context.Background(), limited, CreateRoleInput{
			Name:        "新建权限组",
			Permissions: []Permission{PermissionViewRolePermissions},
			Enabled:     true,
		})
		mutationTestRequireNoError(t, err)
		if !isOpaqueHexID(groupID) {
			t.Fatalf("groupID = %q, want 32 位小写十六进制", groupID)
		}
		after := env.current()
		if _, exists := before.groups[groupID]; exists {
			t.Fatalf("新建 groupID 与既有组冲突")
		}
		group := after.groups[groupID]
		if group == nil {
			t.Fatalf("新角色组 %s 未落库", groupID)
		}
		if group.TenantKey != mutationTestTenant || group.Name != "新建权限组" || !group.Enabled ||
			group.BuiltinKey != "" {
			t.Fatalf("新组字段 = %+v", group)
		}
		if group.PermissionVersion != 1 || group.DelegationVersion != 1 {
			t.Fatalf("新组版本根 = %d/%d, want 1/1",
				group.PermissionVersion, group.DelegationVersion)
		}
		if group.CreatedAt != mutationTestNow().UnixMicro() || group.UpdatedAt != mutationTestNow().UnixMicro() {
			t.Fatalf("新组时间 = %d/%d", group.CreatedAt, group.UpdatedAt)
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, groupID),
			mutationTestPermissionStrings(PermissionViewRolePermissions))
		if len(mutationTestListGroupMembers(after, groupID)) != 0 ||
			len(mutationTestListGroupDelegates(after, groupID)) != 0 {
			t.Fatalf("新组不应带成员或委派名单")
		}
		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_CREATED)
		if audit.ActorId != mutationTestLimitedID || audit.TargetType != _MUTATION_AUDIT_TARGET_ROLE_GROUP ||
			audit.TargetId != groupID {
			t.Fatalf("audit actor/target = %s/%s/%s", audit.ActorId, audit.TargetType, audit.TargetId)
		}
		if audit.BeforeSnapshot != "" {
			t.Fatalf("新建前快照 = %q, want 空串", audit.BeforeSnapshot)
		}
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		if afterSnapshot["group_id"] != groupID || afterSnapshot["name"] != "新建权限组" ||
			afterSnapshot["enabled"] != true {
			t.Fatalf("新建后快照字段不符: %#v", afterSnapshot)
		}
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, afterSnapshot["permission_ids"]),
			mutationTestPermissionStrings(PermissionViewRolePermissions))
	})

	t.Run("[BR-14/AC-39] 普通管理员新建超出自身权限的组整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		limited := env.caller(mutationTestLimitedToken())
		before := env.current()
		_, err := env.service.CreateRole(context.Background(), limited, CreateRoleInput{
			Name:        "越权权限组",
			Permissions: []Permission{PermissionViewAccountPermissions},
			Enabled:     true,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if len(after.groups) != len(before.groups) {
			t.Fatalf("越权新建后角色组数 = %d, want %d", len(after.groups), len(before.groups))
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-14/AC-39] 有效超管也不受普通管理员权限范围限制", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		groupID, err := env.service.CreateRole(context.Background(), super, CreateRoleInput{
			Name:        "超管新建组",
			Permissions: []Permission{PermissionViewAccountPermissions},
			Enabled:     false,
		})
		mutationTestRequireNoError(t, err)
		after := env.current()
		group := after.groups[groupID]
		if group == nil || group.Enabled {
			t.Fatalf("超管新建组 = %+v, want 存在且停用", group)
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, groupID),
			mutationTestPermissionStrings(PermissionViewAccountPermissions))
		mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_CREATED)
	})

	t.Run("[BR-14/AC-39] 非法名称、重复或未知权限项整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		cases := []struct {
			name  string
			input CreateRoleInput
		}{
			{
				name:  "空白名称",
				input: CreateRoleInput{Name: "  ", Enabled: true},
			},
			{
				name: "超长名称",
				input: CreateRoleInput{
					Name:        strings.Repeat("名", 256),
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			{
				name: "重复权限项",
				input: CreateRoleInput{
					Name:        "重复权限",
					Permissions: []Permission{PermissionViewRolePermissions, PermissionViewRolePermissions},
				},
			},
			{
				name: "未知权限项",
				input: CreateRoleInput{
					Name:        "未知权限",
					Permissions: []Permission{Permission("not_a_permission")},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := env.service.CreateRole(context.Background(), super, tc.input)
				mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
			})
		}
		after := env.current()
		if len(after.groups) != len(before.groups) || len(after.permissions) != len(before.permissions) ||
			len(after.audits) != 0 {
			t.Fatalf("非法新建产生状态写入或成功审计")
		}
	})
}

func mutationTestLimitedToken() string {
	return mutationTestToken(0x55)
}

// Test_CopyRole_BR14_AC39_AC40 验证复制角色组的权限范围、空委派名单与源组不变性。
func Test_CopyRole_BR14_AC39_AC40(t *testing.T) {
	t.Run("[BR-14/AC-40] 普通管理员复制源组权限且新组委派名单为空", func(t *testing.T) {
		env := newMutationTestEnv(t)
		limited := env.caller(mutationTestLimitedToken())
		before := env.current()
		newGroupID, err := env.service.CopyRole(context.Background(), limited, CopyRoleInput{
			SourceGroupID: mutationTestRoleSource,
			Name:          "普通管理员复制组",
			Enabled:       false,
		})
		mutationTestRequireNoError(t, err)
		if newGroupID == mutationTestRoleSource || !isOpaqueHexID(newGroupID) {
			t.Fatalf("newGroupID = %q, want 新的 32 位十六进制 ID", newGroupID)
		}
		after := env.current()
		group := after.groups[newGroupID]
		if group == nil || group.Name != "普通管理员复制组" || group.Enabled ||
			group.BuiltinKey != "" || group.PermissionVersion != 1 || group.DelegationVersion != 1 {
			t.Fatalf("复制新组 = %+v", group)
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, newGroupID),
			mutationTestListGroupPermissions(before, mutationTestRoleSource))
		if len(mutationTestListGroupMembers(after, newGroupID)) != 0 ||
			len(mutationTestListGroupDelegates(after, newGroupID)) != 0 {
			t.Fatalf("复制新组不应继承成员或委派名单")
		}
		if !proto.Equal(after.groups[mutationTestRoleSource], before.groups[mutationTestRoleSource]) {
			t.Fatalf("复制后源组被改动")
		}
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestRoleSource),
			[]string{mutationTestTargetID, mutationTestTarget2ID})
		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_COPIED)
		if audit.ActorId != mutationTestLimitedID || audit.TargetId != newGroupID {
			t.Fatalf("audit actor/target = %s/%s", audit.ActorId, audit.TargetId)
		}
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		if afterSnapshot["source_group_id"] != mutationTestRoleSource {
			t.Fatalf("复制审计未记录源组: %v", afterSnapshot["source_group_id"])
		}
	})

	t.Run("[BR-14/AC-40] 有效超管复制也不沿用源组非空委派名单", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		firstID, err := env.service.CopyRole(context.Background(), super, CopyRoleInput{
			SourceGroupID: mutationTestRoleSource,
			Name:          "超管副本一",
			Enabled:       true,
		})
		mutationTestRequireNoError(t, err)
		secondID, err := env.service.CopyRole(context.Background(), super, CopyRoleInput{
			SourceGroupID: mutationTestRoleSource,
			Name:          "超管副本二",
			Enabled:       true,
		})
		mutationTestRequireNoError(t, err)
		if firstID == secondID {
			t.Fatalf("两次复制返回了同一新组 ID %s", firstID)
		}
		after := env.current()
		for _, groupID := range []string{firstID, secondID} {
			if len(mutationTestListGroupDelegates(after, groupID)) != 0 {
				t.Fatalf("复制组 %s 继承了源组委派名单", groupID)
			}
		}
		if !proto.Equal(after.groups[mutationTestRoleSource], before.groups[mutationTestRoleSource]) {
			t.Fatalf("复制后源组被改动")
		}
		if len(mutationTestAudits(after, _AUDIT_ACTION_ROLE_GROUP_COPIED)) != 2 {
			t.Fatalf("复制审计数 = %d, want 2",
				len(mutationTestAudits(after, _AUDIT_ACTION_ROLE_GROUP_COPIED)))
		}
	})

	t.Run("[BR-14/AC-39] 源组含越权权限项时整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setGroupPermissions(mutationTestRoleSource, PermissionViewAccountPermissions)
		limited := env.caller(mutationTestLimitedToken())
		before := env.current()
		_, err := env.service.CopyRole(context.Background(), limited, CopyRoleInput{
			SourceGroupID: mutationTestRoleSource,
			Name:          "越权复制组",
			Enabled:       true,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if len(after.groups) != len(before.groups) || len(after.permissions) != len(before.permissions) {
			t.Fatalf("越权复制仍产生角色组或权限项写入")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-14/BR-16/AC-44] 内置组不能被复制", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		_, err := env.service.CopyRole(context.Background(), super, CopyRoleInput{
			SourceGroupID: mutationTestBuiltinGroup,
			Name:          "内置复制组",
			Enabled:       true,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if len(after.groups) != len(before.groups) || len(after.audits) != 0 {
			t.Fatalf("复制内置组被拒后仍产生写入或审计")
		}
		if !proto.Equal(after.groups[mutationTestBuiltinGroup], before.groups[mutationTestBuiltinGroup]) {
			t.Fatalf("内置组被改动")
		}
	})

	t.Run("[BR-14/AC-39] 复制不存在的源组返回资源不存在", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		_, err := env.service.CopyRole(context.Background(), super, CopyRoleInput{
			SourceGroupID: mutationTestID(999),
			Name:          "不存在源组副本",
			Enabled:       true,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		if len(env.current().audits) != 0 {
			t.Fatalf("拒绝后生成成功审计")
		}
	})
}

// Test_EditRole_BR15_BR14 验证角色组改名的权限覆盖、内置组保护与版本不变性。
func Test_EditRole_BR15_BR14(t *testing.T) {
	t.Run("[BR-15/AC-42] 零绑定组改名成功且不改变权限项、版本与启停", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		err := env.service.EditRole(context.Background(), operator, EditRoleInput{
			GroupID: mutationTestRoleEmpty,
			Name:    "改名后的空绑定组",
		})
		mutationTestRequireNoError(t, err)
		after := env.current()
		group := after.groups[mutationTestRoleEmpty]
		if group.Name != "改名后的空绑定组" {
			t.Fatalf("改名后 Name = %q", group.Name)
		}
		if group.Enabled != before.groups[mutationTestRoleEmpty].Enabled ||
			group.PermissionVersion != before.groups[mutationTestRoleEmpty].PermissionVersion ||
			group.DelegationVersion != before.groups[mutationTestRoleEmpty].DelegationVersion {
			t.Fatalf("仅改名不应改变启停或版本根")
		}
		if group.UpdatedAt != mutationTestNow().UnixMicro() {
			t.Fatalf("UpdatedAt = %d, want %d", group.UpdatedAt, mutationTestNow().UnixMicro())
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestRoleEmpty),
			mutationTestListGroupPermissions(before, mutationTestRoleEmpty))
		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_RENAMED)
		beforeSnapshot := mutationTestSnapshotMap(t, audit.BeforeSnapshot)
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		if beforeSnapshot["name"] != "空绑定组" || afterSnapshot["name"] != "改名后的空绑定组" {
			t.Fatalf("改名审计快照不符: before=%v after=%v",
				beforeSnapshot["name"], afterSnapshot["name"])
		}
	})

	t.Run("[BR-15/AC-41] 普通管理员改名仍需覆盖组当前权限项", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setGroupPermissions(mutationTestRoleSource, PermissionViewAccountPermissions)
		limited := env.caller(mutationTestLimitedToken())
		before := env.current()
		err := env.service.EditRole(context.Background(), limited, EditRoleInput{
			GroupID: mutationTestRoleSource,
			Name:    "越权改名",
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.groups[mutationTestRoleSource].Name != before.groups[mutationTestRoleSource].Name ||
			len(after.audits) != 0 {
			t.Fatalf("越权改名产生写入或成功审计")
		}
	})

	t.Run("[BR-15/AC-44] 内置组不能被改名", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		err := env.service.EditRole(context.Background(), super, EditRoleInput{
			GroupID: mutationTestBuiltinGroup,
			Name:    "内置组改名",
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestBuiltinGroup], before.groups[mutationTestBuiltinGroup]) ||
			len(after.audits) != 0 {
			t.Fatalf("内置组被改名或生成成功审计")
		}
	})

	t.Run("[BR-15/AC-41] 编辑不存在的组返回资源不存在", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		err := env.service.EditRole(context.Background(), super, EditRoleInput{
			GroupID: mutationTestID(999),
			Name:    "不存在组",
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		if len(env.current().audits) != 0 {
			t.Fatalf("拒绝后生成成功审计")
		}
	})
}

// Test_DeleteRole_BR16_BR18_AC43 验证角色组删除的绑定范围、超管连带解绑、版本推进与历史审计保留。
func Test_DeleteRole_BR16_BR18_AC43(t *testing.T) {
	t.Run("[BR-16/AC-43] 普通管理员可删除零绑定普通组并保留历史审计", func(t *testing.T) {
		env := newMutationTestEnv(t)
		oldAudit := mutationTestOldAudit()
		env.seedAudit(oldAudit)
		before := env.current()
		operator := env.caller(mutationTestOperatorTok)
		err := env.service.DeleteRole(context.Background(), operator, DeleteRoleInput{
			GroupID: mutationTestRoleEmpty,
		})
		mutationTestRequireNoError(t, err)
		after := env.current()
		if _, exists := after.groups[mutationTestRoleEmpty]; exists {
			t.Fatalf("零绑定角色组未删除")
		}
		if len(mutationTestListGroupPermissions(after, mutationTestRoleEmpty)) != 0 {
			t.Fatalf("删除组后权限项仍存在")
		}
		if _, exists := after.audits[oldAudit.Id]; !exists {
			t.Fatalf("删除组后历史审计丢失")
		}
		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_DELETED)
		if audit.TargetId != mutationTestRoleEmpty || audit.BeforeSnapshot == "" || audit.AfterSnapshot != "" {
			t.Fatalf("删除审计字段不符: target=%s before=%q after=%q",
				audit.TargetId, audit.BeforeSnapshot, audit.AfterSnapshot)
		}
		beforeSnapshot := mutationTestSnapshotMap(t, audit.BeforeSnapshot)
		if beforeSnapshot["group_id"] != mutationTestRoleEmpty || beforeSnapshot["name"] != "空绑定组" {
			t.Fatalf("删除前快照不符: %#v", beforeSnapshot)
		}
		if len(after.audits) != len(before.audits)+1 {
			t.Fatalf("审计数 = %d, want %d", len(after.audits), len(before.audits)+1)
		}
	})

	t.Run("[BR-16/AC-43] 普通管理员不能删除仍有绑定的组", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		err := env.service.DeleteRole(context.Background(), operator, DeleteRoleInput{
			GroupID: mutationTestRoleBound,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestRoleBound], before.groups[mutationTestRoleBound]) {
			t.Fatalf("拒绝删除后角色组被改动")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestRoleBound, mutationTestDisabledMem)]; !ok {
			t.Fatalf("拒绝删除后成员绑定丢失")
		}
		if after.accounts[mutationTestDisabledMem].BindingVersion != 1 || len(after.audits) != 0 {
			t.Fatalf("拒绝删除后账号版本或审计变化")
		}
	})

	t.Run("[BR-16/BR-18/AC-43] 超管删除仍绑定组时解除关联并推进受影响账号版本", func(t *testing.T) {
		env := newMutationTestEnv(t)
		oldAudit := mutationTestOldAudit()
		env.seedAudit(oldAudit)
		super := env.caller(mutationTestSuperTok)
		err := env.service.DeleteRole(context.Background(), super, DeleteRoleInput{
			GroupID: mutationTestRoleBound,
		})
		mutationTestRequireNoError(t, err)
		after := env.current()
		if _, exists := after.groups[mutationTestRoleBound]; exists {
			t.Fatalf("有绑定普通组未被超管删除")
		}
		if len(mutationTestListGroupPermissions(after, mutationTestRoleBound)) != 0 ||
			len(mutationTestListGroupMembers(after, mutationTestRoleBound)) != 0 ||
			len(mutationTestListGroupDelegates(after, mutationTestRoleBound)) != 0 {
			t.Fatalf("删除组后仍有权限项、成员或委派残留")
		}
		member := after.accounts[mutationTestDisabledMem]
		if member == nil || member.BindingVersion != 2 || !member.ManuallyDisabled {
			t.Fatalf("受影响账号 = %+v, want BindingVersion 2 且仍人工禁用", member)
		}
		if member.UpdatedAt != mutationTestNow().UnixMicro() {
			t.Fatalf("受影响账号 UpdatedAt = %d, want %d", member.UpdatedAt, mutationTestNow().UnixMicro())
		}
		if _, exists := after.audits[oldAudit.Id]; !exists {
			t.Fatalf("删除组后历史审计丢失")
		}
		groupAudit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_DELETED)
		beforeSnapshot := mutationTestSnapshotMap(t, groupAudit.BeforeSnapshot)
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, beforeSnapshot["member_account_ids"]),
			[]string{mutationTestDisabledMem})
		if groupAudit.AfterSnapshot != "" {
			t.Fatalf("删除组后快照 = %q, want 空串", groupAudit.AfterSnapshot)
		}
		accountAudit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ACCOUNT_BINDINGS_REMOVED_BY_ROLE_DELETE)
		accountBefore := mutationTestSnapshotMap(t, accountAudit.BeforeSnapshot)
		accountAfter := mutationTestSnapshotMap(t, accountAudit.AfterSnapshot)
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, accountBefore["group_ids"]),
			[]string{mutationTestRoleBound})
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, accountAfter["group_ids"]), []string{})
		if accountBefore["binding_version"] != float64(1) || accountAfter["binding_version"] != float64(2) {
			t.Fatalf("账号审计未记录绑定版本变化: before=%v after=%v",
				accountBefore["binding_version"], accountAfter["binding_version"])
		}
	})

	t.Run("[BR-16/AC-44] 内置组任何人不可删除", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		err := env.service.DeleteRole(context.Background(), super, DeleteRoleInput{
			GroupID: mutationTestBuiltinGroup,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestBuiltinGroup], before.groups[mutationTestBuiltinGroup]) ||
			len(after.audits) != 0 {
			t.Fatalf("内置组被删除或改动，或生成成功审计")
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestBuiltinGroup),
			mutationTestPermissionStrings(mutationTestAllPermissions()...))
	})

	t.Run("[BR-16/AC-43] 删除不存在角色组返回资源不存在", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		err := env.service.DeleteRole(context.Background(), super, DeleteRoleInput{
			GroupID: mutationTestID(999),
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		if len(env.current().audits) != 0 {
			t.Fatalf("拒绝后生成成功审计")
		}
	})
}

// Test_ReplaceDelegates_BR16_BR17 验证委派名单整份替换的超管限制、Q-12 保守拒绝、版本冲突与审计。
func Test_ReplaceDelegates_BR16_BR17(t *testing.T) {
	t.Run("[BR-16/AC-44] 普通管理员不能维护委派名单", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		version, err := env.service.ReplaceDelegates(context.Background(), operator, ReplaceDelegatesInput{
			GroupID:            mutationTestRoleSource,
			DelegationVersion:  1,
			DelegateAccountIDs: []string{},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if version != 0 {
			t.Fatalf("拒绝返回版本 = %d, want 0", version)
		}
		after := env.current()
		if !proto.Equal(after.groups[mutationTestRoleSource], before.groups[mutationTestRoleSource]) {
			t.Fatalf("拒绝后角色组被改动")
		}
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestRoleSource),
			[]string{mutationTestTargetID, mutationTestTarget2ID})
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-16/BR-18/AC-44] 有效超管整份移除既有委派并推进版本", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		version, err := env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
			GroupID:            mutationTestRoleSource,
			DelegationVersion:  1,
			DelegateAccountIDs: []string{},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("DelegationVersion = %d, want 2", version)
		}
		after := env.current()
		group := after.groups[mutationTestRoleSource]
		if group.DelegationVersion != 2 || group.PermissionVersion != 1 ||
			group.UpdatedAt != mutationTestNow().UnixMicro() {
			t.Fatalf("更新后角色组版本/时间不符: %+v", group)
		}
		if len(mutationTestListGroupDelegates(after, mutationTestRoleSource)) != 0 {
			t.Fatalf("委派名单未被清空")
		}
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestTeamA),
			[]string{mutationTestOperatorID})
		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_DELEGATES_REPLACED)
		beforeSnapshot := mutationTestSnapshotMap(t, audit.BeforeSnapshot)
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, beforeSnapshot["delegate_account_ids"]),
			[]string{mutationTestTargetID, mutationTestTarget2ID})
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, afterSnapshot["delegate_account_ids"]),
			[]string{})
	})

	t.Run("[BR-16/BR-17/AC-46] 相同名单不改变版本但保留成功审计", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		version, err := env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
			GroupID:            mutationTestRoleSource,
			DelegationVersion:  1,
			DelegateAccountIDs: []string{mutationTestTargetID, mutationTestTarget2ID},
		})
		mutationTestRequireNoError(t, err)
		if version != 1 {
			t.Fatalf("无实际变化时 DelegationVersion = %d, want 1", version)
		}
		after := env.current()
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestRoleSource),
			[]string{mutationTestTargetID, mutationTestTarget2ID})
		mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_DELEGATES_REPLACED)
	})

	t.Run("[BR-16/BR-17/AC-46][Q-12] 超管新增未在现名单的委派对象保守拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		_, err := env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
			GroupID:            mutationTestRoleSource,
			DelegationVersion:  1,
			DelegateAccountIDs: []string{mutationTestTargetID, mutationTestOperatorID},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestRoleSource], before.groups[mutationTestRoleSource]) {
			t.Fatalf("Q-12 拒绝后角色组被改动")
		}
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestRoleSource),
			[]string{mutationTestTargetID, mutationTestTarget2ID})
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-17/AC-46] 旧委派版本整份冲突并保留新名单", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		version, err := env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
			GroupID:            mutationTestRoleSource,
			DelegationVersion:  1,
			DelegateAccountIDs: []string{mutationTestTargetID},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("首次名单写入后版本 = %d, want 2", version)
		}
		_, err = env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
			GroupID:            mutationTestRoleSource,
			DelegationVersion:  1,
			DelegateAccountIDs: []string{mutationTestTargetID, mutationTestTarget2ID},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_VERSION_CONFLICT)
		after := env.current()
		if after.groups[mutationTestRoleSource].DelegationVersion != 2 {
			t.Fatalf("冲突后 DelegationVersion = %d, want 2",
				after.groups[mutationTestRoleSource].DelegationVersion)
		}
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestRoleSource),
			[]string{mutationTestTargetID})
		if len(mutationTestAudits(after, _AUDIT_ACTION_ROLE_GROUP_DELEGATES_REPLACED)) != 1 {
			t.Fatalf("版本冲突不应生成成功审计")
		}
	})

	t.Run("[BR-16/BR-17/AC-46] 重复或非法账号标识的名单整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		cases := [][]string{
			{mutationTestTargetID, mutationTestTargetID},
			{"not-an-id"},
		}
		for _, ids := range cases {
			_, err := env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
				GroupID:            mutationTestRoleSource,
				DelegationVersion:  1,
				DelegateAccountIDs: ids,
			})
			mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
		}
		after := env.current()
		mutationTestRequireStrings(t, mutationTestListGroupDelegates(after, mutationTestRoleSource),
			[]string{mutationTestTargetID, mutationTestTarget2ID})
		if len(after.audits) != 0 {
			t.Fatalf("非法输入后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-16/AC-44] 不存在的组返回资源不存在", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		_, err := env.service.ReplaceDelegates(context.Background(), super, ReplaceDelegatesInput{
			GroupID:            mutationTestID(999),
			DelegationVersion:  1,
			DelegateAccountIDs: []string{},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		if len(env.current().audits) != 0 {
			t.Fatalf("拒绝后生成成功审计")
		}
	})
}

func mutationTestOldAudit() *pb.AdminAuditModel {
	return &pb.AdminAuditModel{
		Id:             mutationTestID(900),
		TenantKey:      mutationTestTenant,
		Source:         "historical_test",
		ActorType:      "account",
		ActorId:        mutationTestID(77),
		Action:         "admin.history.synthetic",
		TargetType:     "role_group",
		TargetId:       mutationTestRoleEmpty,
		BeforeSnapshot: `{"group_id":"` + mutationTestRoleEmpty + `"}`,
		AfterSnapshot:  `{"group_id":"` + mutationTestRoleEmpty + `"}`,
		OccurredAt:     mutationTestNow().Add(-48 * time.Hour).UnixMicro(),
		TraceId:        "trace-history-synthetic",
	}
}

// Test_ManageMutation_ReplaceGroupPermissions_BR15_BR17 验证权限项整份替换的范围、成员绑定约束、版本冲突与审计。
func Test_ManageMutation_ReplaceGroupPermissions_BR15_BR17(t *testing.T) {
	t.Run("[BR-15/BR-17/AC-46] 权限项整份替换推进版本并写入同事务审计", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		version, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			operator,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleEmpty,
				PermissionVersion: 1,
				Permissions: []Permission{
					PermissionViewRolePermissions,
					PermissionViewAccountPermissions,
				},
			},
		)
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("PermissionVersion = %d, want 2", version)
		}
		after := env.current()
		group := after.groups[mutationTestRoleEmpty]
		if group.PermissionVersion != 2 || group.DelegationVersion != 1 ||
			group.UpdatedAt != mutationTestNow().UnixMicro() {
			t.Fatalf("替换权限项后组字段不符: %+v", group)
		}
		wantPermissions := mutationTestPermissionStrings(
			PermissionViewAccountPermissions,
			PermissionViewRolePermissions,
		)
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestRoleEmpty),
			wantPermissions)
		audit := mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_PERMISSIONS_REPLACED)
		if audit.ActorId != mutationTestOperatorID || audit.TargetType != _MUTATION_AUDIT_TARGET_ROLE_GROUP ||
			audit.TargetId != mutationTestRoleEmpty {
			t.Fatalf("audit actor/target = %s/%s/%s", audit.ActorId, audit.TargetType, audit.TargetId)
		}
		beforeSnapshot := mutationTestSnapshotMap(t, audit.BeforeSnapshot)
		afterSnapshot := mutationTestSnapshotMap(t, audit.AfterSnapshot)
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, beforeSnapshot["permission_ids"]),
			mutationTestPermissionStrings(PermissionViewRolePermissions))
		mutationTestRequireStrings(t, mutationTestSnapshotStrings(t, afterSnapshot["permission_ids"]),
			wantPermissions)
		if beforeSnapshot["permission_version"] != float64(1) ||
			afterSnapshot["permission_version"] != float64(2) {
			t.Fatalf("审计未记录权限版本变化: before=%v after=%v",
				beforeSnapshot["permission_version"], afterSnapshot["permission_version"])
		}
	})

	t.Run("[BR-17/AC-46] 相同权限集合不推进版本但仍有成功审计", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		version, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			super,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleEmpty,
				PermissionVersion: 1,
				Permissions:       []Permission{PermissionViewRolePermissions},
			},
		)
		mutationTestRequireNoError(t, err)
		if version != 1 {
			t.Fatalf("无变化后 PermissionVersion = %d, want 1", version)
		}
		after := env.current()
		if after.groups[mutationTestRoleEmpty].PermissionVersion != 1 {
			t.Fatalf("无变化仍推进了权限版本")
		}
		mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_PERMISSIONS_REPLACED)
		if env.fake.callCount("update-role-group") != 0 {
			t.Fatalf("无变化时仍执行了角色组更新写入")
		}
	})

	t.Run("[BR-17/AC-46] 旧权限版本整份冲突并保留新配置", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		first, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			super,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleEmpty,
				PermissionVersion: 1,
				Permissions: []Permission{
					PermissionViewRolePermissions,
					PermissionViewAccountPermissions,
				},
			},
		)
		mutationTestRequireNoError(t, err)
		if first != 2 {
			t.Fatalf("首次更新版本 = %d, want 2", first)
		}
		limited := env.caller(mutationTestLimitedToken())
		_, err = env.service.ReplaceGroupPermissions(
			context.Background(),
			limited,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleEmpty,
				PermissionVersion: 1,
				Permissions:       []Permission{PermissionViewRolePermissions},
			},
		)
		mutationTestRequireCode(t, err, pb.ErrorCode_VERSION_CONFLICT)
		after := env.current()
		if after.groups[mutationTestRoleEmpty].PermissionVersion != 2 {
			t.Fatalf("冲突后版本 = %d, want 2", after.groups[mutationTestRoleEmpty].PermissionVersion)
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestRoleEmpty),
			mutationTestPermissionStrings(
				PermissionViewAccountPermissions,
				PermissionViewRolePermissions,
			))
		if len(mutationTestAudits(after, _AUDIT_ACTION_ROLE_GROUP_PERMISSIONS_REPLACED)) != 1 {
			t.Fatalf("版本冲突不应生成成功审计")
		}
	})

	t.Run("[BR-15/AC-41] 普通管理员不能变更本人已绑定组的权限项", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		_, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			operator,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestOpsGroup,
				PermissionVersion: 1,
				Permissions:       []Permission{PermissionViewRolePermissions},
			},
		)
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestOpsGroup], before.groups[mutationTestOpsGroup]) {
			t.Fatalf("拒绝后本人已绑定组被改动")
		}
		if len(mutationTestListGroupPermissions(after, mutationTestOpsGroup)) !=
			len(mutationTestListGroupPermissions(before, mutationTestOpsGroup)) {
			t.Fatalf("拒绝后权限项发生删除")
		}
		if len(after.audits) != 0 {
			t.Fatalf("拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})

	t.Run("[BR-15/AC-42] 零绑定组无需分配权限也可按基本规则修改", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setGroupPermissions(mutationTestOpsGroup, mutationTestWithoutAssignPermissions()...)
		operator := env.caller(mutationTestOperatorTok)
		version, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			operator,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleEmpty,
				PermissionVersion: 1,
				Permissions: []Permission{
					PermissionViewRolePermissions,
					PermissionViewAccountPermissions,
				},
			},
		)
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("零绑定组修改版本 = %d, want 2", version)
		}
		if after := env.current(); len(after.audits) != 1 {
			t.Fatalf("成功后审计数 = %d, want 1", len(after.audits))
		}
	})

	t.Run("[BR-15/AC-42] 有保留绑定组缺分配权限或委派时拒绝，补齐后允许", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setGroupPermissions(mutationTestOpsGroup, mutationTestWithoutAssignPermissions()...)
		operator := env.caller(mutationTestOperatorTok)
		proposed := []Permission{PermissionViewRolePermissions, PermissionViewAccountPermissions}

		_, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			operator,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleBound,
				PermissionVersion: 1,
				Permissions:       proposed,
			},
		)
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		afterDenied := env.current()
		if afterDenied.groups[mutationTestRoleBound].PermissionVersion != 1 ||
			len(mutationTestListGroupPermissions(afterDenied, mutationTestRoleBound)) != 1 ||
			len(afterDenied.audits) != 0 {
			t.Fatalf("缺分配权限时仍修改了有绑定组或生成审计")
		}
		if _, ok := afterDenied.members[mutationTestRelationKey(
			mutationTestRoleBound,
			mutationTestDisabledMem,
		)]; !ok {
			t.Fatalf("人工禁用成员保留绑定未被计入")
		}

		env.setGroupPermissions(mutationTestOpsGroup, mutationTestAllPermissions()...)
		env.removeDelegate(mutationTestRoleBound, 1)
		_, err = env.service.ReplaceGroupPermissions(
			context.Background(),
			operator,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleBound,
				PermissionVersion: 1,
				Permissions:       proposed,
			},
		)
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if after := env.current(); after.groups[mutationTestRoleBound].PermissionVersion != 1 ||
			len(after.audits) != 0 {
			t.Fatalf("缺委派时仍修改了有绑定组或生成审计")
		}

		env.seedDelegate(107, 1)
		version, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			operator,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestRoleBound,
				PermissionVersion: 1,
				Permissions:       proposed,
			},
		)
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("补齐权限与委派后版本 = %d, want 2", version)
		}
		after := env.current()
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestRoleBound),
			mutationTestPermissionStrings(proposed...))
		if len(after.audits) != 1 {
			t.Fatalf("补齐后审计数 = %d, want 1", len(after.audits))
		}
	})

	t.Run("[BR-15/BR-16/AC-44] 内置组不能被修改权限项", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		_, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			super,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestBuiltinGroup,
				PermissionVersion: 1,
				Permissions:       []Permission{PermissionViewRolePermissions},
			},
		)
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestBuiltinGroup], before.groups[mutationTestBuiltinGroup]) ||
			len(after.audits) != 0 {
			t.Fatalf("内置组被改权限项或生成审计")
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestBuiltinGroup),
			mutationTestPermissionStrings(mutationTestAllPermissions()...))
	})

	t.Run("[BR-17/AC-46] 重复或未知权限项整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		for _, permissions := range [][]Permission{
			{PermissionViewRolePermissions, PermissionViewRolePermissions},
			{Permission("not_a_permission")},
		} {
			_, err := env.service.ReplaceGroupPermissions(
				context.Background(),
				super,
				ReplaceGroupPermissionsInput{
					GroupID:           mutationTestRoleEmpty,
					PermissionVersion: 1,
					Permissions:       permissions,
				},
			)
			mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
		}
		after := env.current()
		if !proto.Equal(after.groups[mutationTestRoleEmpty], before.groups[mutationTestRoleEmpty]) ||
			len(after.audits) != 0 {
			t.Fatalf("非法权限项输入产生写入或审计")
		}
	})

	t.Run("[BR-17/AC-46] 不存在的角色组返回资源不存在", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		_, err := env.service.ReplaceGroupPermissions(
			context.Background(),
			super,
			ReplaceGroupPermissionsInput{
				GroupID:           mutationTestID(999),
				PermissionVersion: 1,
				Permissions:       []Permission{PermissionViewRolePermissions},
			},
		)
		mutationTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		if len(env.current().audits) != 0 {
			t.Fatalf("拒绝后生成成功审计")
		}
	})
}

func mutationTestWithoutAssignPermissions() []Permission {
	out := make([]Permission, 0, len(mutationTestAllPermissions())-1)
	for _, permission := range mutationTestAllPermissions() {
		if permission != PermissionAssignAccountPermissions {
			out = append(out, permission)
		}
	}
	return out
}

// Test_ManageMutation_SetRoleEnabled_BR15 验证角色组启停保留绑定与版本根，并覆盖本人绑定及成员范围拒绝对策。
func Test_ManageMutation_SetRoleEnabled_BR15(t *testing.T) {
	t.Run("[BR-15/AC-38] 停用组只取消权限贡献并保留绑定与版本根", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		err := env.service.SetRoleEnabled(context.Background(), operator, SetRoleEnabledInput{
			GroupID: mutationTestTeamA,
			Enabled: false,
		})
		mutationTestRequireNoError(t, err)
		after := env.current()
		group := after.groups[mutationTestTeamA]
		if group.Enabled {
			t.Fatalf("停用后 Enabled = true, want false")
		}
		if group.PermissionVersion != before.groups[mutationTestTeamA].PermissionVersion ||
			group.DelegationVersion != before.groups[mutationTestTeamA].DelegationVersion {
			t.Fatalf("启停不应推进权限项或委派版本根")
		}
		mutationTestRequireStrings(t, mutationTestListGroupMembers(after, mutationTestTeamA),
			[]string{mutationTestTargetID, mutationTestDisabledID})
		mutationTestRequireAudit(t, after, _AUDIT_ACTION_ROLE_GROUP_DISABLED)

		err = env.service.SetRoleEnabled(context.Background(), operator, SetRoleEnabledInput{
			GroupID: mutationTestTeamA,
			Enabled: true,
		})
		mutationTestRequireNoError(t, err)
		afterEnable := env.current()
		if !afterEnable.groups[mutationTestTeamA].Enabled {
			t.Fatalf("重新启用后 Enabled = false, want true")
		}
		mutationTestRequireStrings(t, mutationTestListGroupMembers(afterEnable, mutationTestTeamA),
			[]string{mutationTestTargetID, mutationTestDisabledID})
		if len(mutationTestAudits(afterEnable, _AUDIT_ACTION_ROLE_GROUP_ENABLED)) != 1 {
			t.Fatalf("启用审计数 = %d, want 1",
				len(mutationTestAudits(afterEnable, _AUDIT_ACTION_ROLE_GROUP_ENABLED)))
		}
	})

	t.Run("[BR-15/AC-41] 普通管理员不能启停本人已绑定组", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		before := env.current()
		err := env.service.SetRoleEnabled(context.Background(), operator, SetRoleEnabledInput{
			GroupID: mutationTestOpsGroup,
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestOpsGroup], before.groups[mutationTestOpsGroup]) ||
			len(after.audits) != 0 {
			t.Fatalf("拒绝后本人已绑定组启停被改动或生成审计")
		}
	})

	t.Run("[BR-15/AC-42] 有保留绑定组启停缺分配权限或委派时拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.setGroupPermissions(mutationTestOpsGroup, mutationTestWithoutAssignPermissions()...)
		operator := env.caller(mutationTestOperatorTok)
		err := env.service.SetRoleEnabled(context.Background(), operator, SetRoleEnabledInput{
			GroupID: mutationTestRoleBound,
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		afterDenied := env.current()
		if !afterDenied.groups[mutationTestRoleBound].Enabled || len(afterDenied.audits) != 0 {
			t.Fatalf("缺分配权限时仍启停有绑定组或生成审计")
		}

		env.setGroupPermissions(mutationTestOpsGroup, mutationTestAllPermissions()...)
		env.removeDelegate(mutationTestRoleBound, 1)
		err = env.service.SetRoleEnabled(context.Background(), operator, SetRoleEnabledInput{
			GroupID: mutationTestRoleBound,
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if after := env.current(); !after.groups[mutationTestRoleBound].Enabled || len(after.audits) != 0 {
			t.Fatalf("缺委派时仍启停有绑定组或生成审计")
		}

		env.seedDelegate(107, 1)
		mutationTestRequireNoError(t, env.service.SetRoleEnabled(
			context.Background(),
			operator,
			SetRoleEnabledInput{GroupID: mutationTestRoleBound, Enabled: false},
		))
		after := env.current()
		if after.groups[mutationTestRoleBound].Enabled {
			t.Fatalf("补齐后组仍启用")
		}
		mutationTestRequireStrings(t, mutationTestListGroupMembers(after, mutationTestRoleBound),
			[]string{mutationTestDisabledMem})
		if len(after.audits) != 1 {
			t.Fatalf("成功后审计数 = %d, want 1", len(after.audits))
		}
	})

	t.Run("[BR-15/BR-16/AC-44] 内置组不能被停用", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		before := env.current()
		err := env.service.SetRoleEnabled(context.Background(), super, SetRoleEnabledInput{
			GroupID: mutationTestBuiltinGroup,
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if !proto.Equal(after.groups[mutationTestBuiltinGroup], before.groups[mutationTestBuiltinGroup]) ||
			len(after.audits) != 0 {
			t.Fatalf("内置组被停用或生成审计")
		}
	})

	t.Run("[BR-15/AC-41] 不存在的组或非法标识分别拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		err := env.service.SetRoleEnabled(context.Background(), super, SetRoleEnabledInput{
			GroupID: mutationTestID(999),
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		err = env.service.SetRoleEnabled(context.Background(), super, SetRoleEnabledInput{
			GroupID: "bad-id",
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
		if len(env.current().audits) != 0 {
			t.Fatalf("拒绝后生成成功审计")
		}
	})
}

func mutationTestAwaitSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("等待 %s 超时", what)
	}
}

func mutationTestAwaitError(t *testing.T, result <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("等待 %s 结果超时", what)
		return nil
	}
}

// Test_ManageMutation_Concurrency_BR17_AC45_AC46 用同步屏障验证撤权、停组先后顺序以及同版本并发只成功一次。
func Test_ManageMutation_Concurrency_BR17_AC45_AC46(t *testing.T) {
	t.Run("[BR-17/AC-45] 撤权先生效时旧会话的管理写入整次拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		super := env.caller(mutationTestSuperTok)
		version, err := env.service.ReplaceBindings(context.Background(), super, ReplaceBindingsInput{
			AccountID:      mutationTestOperatorID,
			BindingVersion: 1,
			RemoveGroupIDs: []string{mutationTestOpsGroup},
		})
		mutationTestRequireNoError(t, err)
		if version != 2 {
			t.Fatalf("撤权后操作人绑定版本 = %d, want 2", version)
		}

		err = env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		if after.accounts[mutationTestTargetID].ManuallyDisabled ||
			after.accounts[mutationTestTargetID].AccountGeneration != 0 {
			t.Fatalf("撤权先生效后被拒请求仍修改了目标账号")
		}
		if len(mutationTestAudits(after, _AUDIT_ACTION_ACCOUNT_BINDINGS_REPLACED)) != 1 ||
			len(after.audits) != 1 {
			t.Fatalf("撤权先生效时被拒写入生成了成功审计: audits=%d", len(after.audits))
		}
	})

	t.Run("[BR-17/AC-45] 写入先提交时随后撤权不追溯已成功写入", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		super := env.caller(mutationTestSuperTok)
		gate := env.holdNextCommit()
		first := make(chan error, 1)
		second := make(chan error, 1)
		go func() {
			first <- env.service.SetAccountEnabled(
				context.Background(),
				operator,
				SetAccountEnabledInput{AccountID: mutationTestTargetID, Enabled: false},
			)
		}()
		mutationTestAwaitSignal(t, gate.entered, "首个写事务进入提交点")
		nextBegin := env.notifyNextWriteBegin()
		go func() {
			second <- func() error {
				_, err := env.service.ReplaceBindings(context.Background(), super, ReplaceBindingsInput{
					AccountID:      mutationTestOperatorID,
					BindingVersion: 1,
					RemoveGroupIDs: []string{mutationTestOpsGroup},
				})
				return err
			}()
		}()
		mutationTestAwaitSignal(t, nextBegin, "撤权事务请求写锁")
		gate.release()
		mutationTestRequireNoError(t, mutationTestAwaitError(t, first, "首个写事务"))
		mutationTestRequireNoError(t, mutationTestAwaitError(t, second, "撤权事务"))

		after := env.current()
		if !after.accounts[mutationTestTargetID].ManuallyDisabled ||
			after.accounts[mutationTestTargetID].AccountGeneration != 1 {
			t.Fatalf("先提交的目标禁用写入未生效: %+v", after.accounts[mutationTestTargetID])
		}
		if after.accounts[mutationTestOperatorID].BindingVersion != 2 {
			t.Fatalf("随后撤权未生效: BindingVersion=%d", after.accounts[mutationTestOperatorID].BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestOpsGroup, mutationTestOperatorID)]; ok {
			t.Fatalf("随后撤权未移除操作人权限组")
		}
		if len(after.audits) != 2 {
			t.Fatalf("按提交顺序应有两笔成功审计, got %d", len(after.audits))
		}
	})

	t.Run("[BR-17/AC-38/AC-45] 停组先生效则随后新增绑定被拒且无部分写入", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		super := env.caller(mutationTestSuperTok)
		mutationTestRequireNoError(t, env.service.SetRoleEnabled(
			context.Background(),
			super,
			SetRoleEnabledInput{GroupID: mutationTestTeamB, Enabled: false},
		))
		_, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
			AccountID:      mutationTestTargetID,
			BindingVersion: 1,
			AddGroupIDs:    []string{mutationTestTeamB},
			RemoveGroupIDs: []string{mutationTestTeamA},
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		after := env.current()
		target := after.accounts[mutationTestTargetID]
		if target.BindingVersion != 1 {
			t.Fatalf("停组先拒绝后绑定版本 = %d, want 1", target.BindingVersion)
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamA, mutationTestTargetID)]; !ok {
			t.Fatalf("停组先拒绝后旧绑定被撤销")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestTargetID)]; ok {
			t.Fatalf("停组先拒绝后新增绑定仍被写入")
		}
		if len(after.audits) != 1 {
			t.Fatalf("应只有停组成功审计, got %d", len(after.audits))
		}
	})

	t.Run("[BR-17/AC-38/AC-45] 新增绑定先提交时停组不追溯删除", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		super := env.caller(mutationTestSuperTok)
		gate := env.holdNextCommit()
		first := make(chan error, 1)
		second := make(chan error, 1)
		go func() {
			_, err := env.service.ReplaceBindings(context.Background(), operator, ReplaceBindingsInput{
				AccountID:      mutationTestTargetID,
				BindingVersion: 1,
				AddGroupIDs:    []string{mutationTestTeamB},
				RemoveGroupIDs: []string{mutationTestTeamA},
			})
			first <- err
		}()
		mutationTestAwaitSignal(t, gate.entered, "绑定写入进入提交点")
		nextBegin := env.notifyNextWriteBegin()
		go func() {
			second <- env.service.SetRoleEnabled(
				context.Background(),
				super,
				SetRoleEnabledInput{GroupID: mutationTestTeamB, Enabled: false},
			)
		}()
		mutationTestAwaitSignal(t, nextBegin, "停组事务请求写锁")
		gate.release()
		mutationTestRequireNoError(t, mutationTestAwaitError(t, first, "绑定写入"))
		mutationTestRequireNoError(t, mutationTestAwaitError(t, second, "停组事务"))

		after := env.current()
		if after.accounts[mutationTestTargetID].BindingVersion != 2 {
			t.Fatalf("先提交绑定后版本 = %d, want 2", after.accounts[mutationTestTargetID].BindingVersion)
		}
		if after.groups[mutationTestTeamB].Enabled {
			t.Fatalf("随后停组未生效")
		}
		if _, ok := after.members[mutationTestRelationKey(mutationTestTeamB, mutationTestTargetID)]; !ok {
			t.Fatalf("先提交的绑定被随后停组追溯删除")
		}
		if len(after.audits) != 2 {
			t.Fatalf("两笔成功写入应有两笔审计, got %d", len(after.audits))
		}
	})

	t.Run("[BR-17/AC-46] 同一权限版本并发整份替换仅一次成功", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		gate := env.holdNextCommit()
		first := make(chan error, 1)
		second := make(chan error, 1)
		go func() {
			_, err := env.service.ReplaceGroupPermissions(
				context.Background(),
				operator,
				ReplaceGroupPermissionsInput{
					GroupID:           mutationTestRoleEmpty,
					PermissionVersion: 1,
					Permissions: []Permission{
						PermissionViewRolePermissions,
						PermissionViewAccountPermissions,
					},
				},
			)
			first <- err
		}()
		mutationTestAwaitSignal(t, gate.entered, "首个权限替换进入提交点")
		nextBegin := env.notifyNextWriteBegin()
		go func() {
			_, err := env.service.ReplaceGroupPermissions(
				context.Background(),
				operator,
				ReplaceGroupPermissionsInput{
					GroupID:           mutationTestRoleEmpty,
					PermissionVersion: 1,
					Permissions:       []Permission{PermissionViewRolePermissions},
				},
			)
			second <- err
		}()
		mutationTestAwaitSignal(t, nextBegin, "第二个权限替换请求写锁")
		gate.release()
		mutationTestRequireNoError(t, mutationTestAwaitError(t, first, "首个权限替换"))
		mutationTestRequireCode(t, mutationTestAwaitError(t, second, "第二个权限替换"),
			pb.ErrorCode_VERSION_CONFLICT)

		after := env.current()
		if after.groups[mutationTestRoleEmpty].PermissionVersion != 2 {
			t.Fatalf("并发替换后权限版本 = %d, want 2",
				after.groups[mutationTestRoleEmpty].PermissionVersion)
		}
		mutationTestRequireStrings(t, mutationTestListGroupPermissions(after, mutationTestRoleEmpty),
			mutationTestPermissionStrings(
				PermissionViewAccountPermissions,
				PermissionViewRolePermissions,
			))
		if len(mutationTestAudits(after, _AUDIT_ACTION_ROLE_GROUP_PERMISSIONS_REPLACED)) != 1 {
			t.Fatalf("并发冲突不应产生第二笔成功审计")
		}
	})
}

// Test_ManageMutation_Freshness_Fence_Audit_BR07_BR17_BR18 验证锁内新鲜度与栅栏重验、审计失败回滚及提交结果未知不重试。
func Test_ManageMutation_Freshness_Fence_Audit_BR07_BR17_BR18(t *testing.T) {
	t.Run("[BR-07/BR-17/AC-16/AC-17] 已入站请求越过新鲜度边界被拒且恢复后原会话可继续", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		env.clock.Advance(14 * time.Minute)
		err := env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)

		rejected := env.current()
		if rejected.accounts[mutationTestTargetID].ManuallyDisabled ||
			rejected.accounts[mutationTestTargetID].AccountGeneration != 0 {
			t.Fatalf("新鲜度拒绝后目标账号被改动")
		}
		if len(rejected.audits) != 0 {
			t.Fatalf("新鲜度拒绝后审计数 = %d, want 0", len(rejected.audits))
		}
		operatorAccount := rejected.accounts[mutationTestOperatorID]
		if operatorAccount.ManuallyDisabled || operatorAccount.AccountGeneration != 0 ||
			operatorAccount.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Fatalf("新鲜度拒绝不应禁用或吊销操作人: %+v", operatorAccount)
		}
		for _, session := range rejected.sessions {
			if session.AccountId == mutationTestOperatorID && session.RevokedAt != 0 {
				t.Fatalf("新鲜度暂时拒绝不应吊销操作人会话")
			}
		}

		env.setAccountField(mutationTestOperatorID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = env.clock.now.UnixMicro()
		})
		mutationTestRequireNoError(t, env.service.SetAccountEnabled(
			context.Background(),
			operator,
			SetAccountEnabledInput{AccountID: mutationTestTargetID, Enabled: false},
		))
		after := env.current()
		if !after.accounts[mutationTestTargetID].ManuallyDisabled {
			t.Fatalf("新鲜度恢复后原会话重试仍被拒")
		}
		if len(after.audits) != 1 {
			t.Fatalf("恢复后成功写入审计数 = %d, want 1", len(after.audits))
		}
	})

	t.Run("[BR-17/BR-19/AC-45] 已入站请求在提交锁内发现栅栏代次变化则拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		env.updateState(func(state *mutationTestState) {
			state.securityStates[mutationTestTenant] = &pb.AdminSecurityStateModel{
				TenantKey:          mutationTestTenant,
				SecurityGeneration: 1,
				ClosedAt:           0,
				CreatedAt:          mutationTestNow().UnixMicro(),
				UpdatedAt:          mutationTestNow().UnixMicro(),
			}
		})
		err := env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		after := env.current()
		if after.accounts[mutationTestTargetID].ManuallyDisabled || len(after.audits) != 0 {
			t.Fatalf("栅栏失效后仍产生写入或成功审计")
		}
	})

	t.Run("[BR-17/BR-19/AC-45] 缺少安全栅栏的写入被拒绝", func(t *testing.T) {
		env := newMutationTestEnv(t)
		operator := env.caller(mutationTestOperatorTok)
		operator.Fence = nil
		err := env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if after := env.current(); after.accounts[mutationTestTargetID].ManuallyDisabled ||
			len(after.audits) != 0 {
			t.Fatalf("缺少栅栏仍产生写入或成功审计")
		}
	})

	t.Run("[BR-18/AC-47] 成功审计落库失败时整笔回滚且无部分状态", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		env.fake.resetCalls()
		env.fake.auditErr = errors.New("测试替身：审计不可用")
		err := env.service.SetRoleEnabled(context.Background(), super, SetRoleEnabledInput{
			GroupID: mutationTestTeamB,
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_INTERNAL)
		after := env.current()
		if !after.groups[mutationTestTeamB].Enabled {
			t.Fatalf("审计失败后角色组状态未回滚")
		}
		if len(after.audits) != 0 {
			t.Fatalf("审计失败后仍存在成功审计")
		}
		if env.fake.callCount("commit") != 0 {
			t.Fatalf("审计失败仍尝试提交事务")
		}
		if env.fake.callCount("rollback") != 1 {
			t.Fatalf("审计失败后回滚次数 = %d, want 1", env.fake.callCount("rollback"))
		}

		env.fake.auditErr = nil
		mutationTestRequireNoError(t, env.service.SetRoleEnabled(
			context.Background(),
			super,
			SetRoleEnabledInput{GroupID: mutationTestTeamB, Enabled: false},
		))
		afterSuccess := env.current()
		if afterSuccess.groups[mutationTestTeamB].Enabled {
			t.Fatalf("审计恢复后角色组停用未生效")
		}
		if len(mutationTestAudits(afterSuccess, _AUDIT_ACTION_ROLE_GROUP_DISABLED)) != 1 {
			t.Fatalf("审计恢复后成功审计数 = %d, want 1",
				len(mutationTestAudits(afterSuccess, _AUDIT_ACTION_ROLE_GROUP_DISABLED)))
		}
	})

	t.Run("[BR-11/BR-18/AC-47] 提交结果未知时不自动重试且不执行提交后操作", func(t *testing.T) {
		env := newMutationTestEnv(t)
		super := env.caller(mutationTestSuperTok)
		env.fake.commitErr = errors.New("测试替身：提交连接中断")
		err := env.service.SetRoleEnabled(context.Background(), super, SetRoleEnabledInput{
			GroupID: mutationTestTeamB,
			Enabled: false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_INTERNAL)
		if !errors.Is(err, errCommitOutcomeUnknown) {
			t.Fatalf("提交失败错误未保留结果未知原因链: %v", err)
		}
		if env.fake.callCount("commit") != 1 || env.fake.callCount("begin-write") != 1 {
			t.Fatalf("提交结果未知后自动重试: commit=%d begin-write=%d",
				env.fake.callCount("commit"), env.fake.callCount("begin-write"))
		}
		if after := env.current(); !after.groups[mutationTestTeamB].Enabled || len(after.audits) != 0 {
			t.Fatalf("结果未知的提交不应被报告为成功写入或成功审计")
		}
	})
}

// Test_ManageMutation_AccessWindow_AC23 验证提交锁内 Access 窗口已过返回 TOKEN_EXPIRED 且无业务写入或成功审计。
func Test_ManageMutation_AccessWindow_AC23(t *testing.T) {
	t.Run("[BR-09/BR-11/AC-23] 提交锁内 Access 窗口已过返回 TOKEN_EXPIRED 且无业务写入", func(t *testing.T) {
		env := newMutationTestEnv(t)
		env.updateState(func(state *mutationTestState) {
			for _, session := range state.sessions {
				if session.AccountId == mutationTestOperatorID {
					session.AccessExpiresAt = mutationTestNow().Add(10 * time.Minute).UnixMicro()
				}
			}
		})
		operator := env.caller(mutationTestOperatorTok)
		env.clock.Advance(11 * time.Minute)
		err := env.service.SetAccountEnabled(context.Background(), operator, SetAccountEnabledInput{
			AccountID: mutationTestTargetID,
			Enabled:   false,
		})
		mutationTestRequireCode(t, err, pb.ErrorCode_TOKEN_EXPIRED)
		after := env.current()
		if after.accounts[mutationTestTargetID].ManuallyDisabled ||
			after.accounts[mutationTestTargetID].AccountGeneration != 0 {
			t.Fatalf("Access 窗口过期后仍修改目标账号")
		}
		if len(after.audits) != 0 {
			t.Fatalf("TOKEN_EXPIRED 拒绝后审计数 = %d, want 0", len(after.audits))
		}
	})
}
