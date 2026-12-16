package admin

// 本文件覆盖业务安全门的安全代次匹配、服务器内请求栅栏重验和恢复证据裁决。
// 测试只替换租户事务开启器与部署证据输入，不连接真实数据库或 Redis；
// 每个拒绝场景都同时断言没有签发栅栏、没有越过安全代次边界的持久化副作用。

import (
	"context"
	"errors"
	"fmt"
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
	securityTestTenant      = "tenant-security-synthetic"
	securityTestOtherTenant = "tenant-security-other"
	securityTestWriterID    = "writer-synthetic"
	securityTestInstanceAID = "instance-synthetic-a"
	securityTestInstanceBID = "instance-synthetic-b"
)

func securityTestNow() time.Time {
	return time.Date(2026, time.December, 16, 9, 0, 0, 0, time.UTC)
}

// securityTestClock 是并发安全的受控时钟，避免依赖真实业务时间。
type securityTestClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回当前受控时间，供权威事务按微秒精度读取。
func (c *securityTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 推进受控时间，模拟会话与安全代次之间的时间流逝。
func (c *securityTestClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

// securityTestState 是事务替身共享的已提交安全账本。
type securityTestState struct {
	states   map[string]*pb.AdminSecurityStateModel
	evidence map[string]*pb.AdminSecurityEvidenceModel
}

func newSecurityTestState() securityTestState {
	return securityTestState{
		states:   make(map[string]*pb.AdminSecurityStateModel),
		evidence: make(map[string]*pb.AdminSecurityEvidenceModel),
	}
}

func securityTestEvidenceKey(tenant string, subjectType pb.AdminSecuritySubjectType, subjectID string) string {
	return fmt.Sprintf("%s|%d|%s", tenant, subjectType, subjectID)
}

func (s securityTestState) clone() securityTestState {
	cloned := newSecurityTestState()
	for key, state := range s.states {
		cloned.states[key] = proto.Clone(state).(*pb.AdminSecurityStateModel)
	}
	for key, evidence := range s.evidence {
		cloned.evidence[key] = proto.Clone(evidence).(*pb.AdminSecurityEvidenceModel)
	}
	return cloned
}

// snapshot 按权威范围返回指定租户状态与证据的副本，次序稳定。
func (s securityTestState) snapshot(tenant string, at time.Time) *AuthoritativeSnapshot {
	snapshot := &AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, state := range s.states {
		if state.TenantKey == tenant {
			snapshot.SecurityStates = append(
				snapshot.SecurityStates,
				proto.Clone(state).(*pb.AdminSecurityStateModel),
			)
		}
	}
	for _, evidence := range s.evidence {
		if evidence.TenantKey == tenant {
			snapshot.SecurityEvidence = append(
				snapshot.SecurityEvidence,
				proto.Clone(evidence).(*pb.AdminSecurityEvidenceModel),
			)
		}
	}
	sort.Slice(snapshot.SecurityEvidence, func(i, j int) bool {
		if snapshot.SecurityEvidence[i].SubjectType != snapshot.SecurityEvidence[j].SubjectType {
			return snapshot.SecurityEvidence[i].SubjectType < snapshot.SecurityEvidence[j].SubjectType
		}
		return snapshot.SecurityEvidence[i].SubjectId < snapshot.SecurityEvidence[j].SubjectId
	})
	return snapshot
}

// securityTestFake 是 ITenantTransactionOpener 与 ISecurityStateWriter 的进程内替身。
// 写事务在 LockTenant 处串行化以模拟租户锁；afterLock 只用于制造同步屏障。
type securityTestFake struct {
	mu      sync.Mutex
	writeMu sync.Mutex
	state   securityTestState

	begins    int
	reads     int
	commits   int
	rollbacks int
	calls     []string

	beginErr  error
	lockErr   error
	readErr   error
	commitErr error
	afterLock func()
}

// BeginTenantTransaction 开启事务替身并返回一致的初始副本，由调用方负责提交或回滚。
func (f *securityTestFake) BeginTenantTransaction(
	_ context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begins++
	if readOnly {
		f.calls = append(f.calls, "begin-read")
	} else {
		f.calls = append(f.calls, "begin-write")
	}
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &securityTestTx{fake: f, readOnly: readOnly, state: f.state.clone()}, nil
}

type securityTestTx struct {
	fake       *securityTestFake
	readOnly   bool
	state      securityTestState
	holdsWrite bool
}

var _ ISecurityStateWriter = (*securityTestTx)(nil)

// LockTenant 在模拟租户锁处执行屏障并重新取已提交状态副本作为当前读。
func (t *securityTestTx) LockTenant(_ context.Context, _ string, _ time.Time) error {
	f := t.fake
	f.mu.Lock()
	f.calls = append(f.calls, "lock")
	lockErr := f.lockErr
	hook := f.afterLock
	f.mu.Unlock()
	if lockErr != nil {
		return lockErr
	}
	if hook != nil {
		hook()
	}
	if !t.readOnly {
		f.writeMu.Lock()
		t.holdsWrite = true
	}
	f.mu.Lock()
	t.state = f.state.clone()
	f.mu.Unlock()
	return nil
}

// ReadAuthoritative 从当前事务副本构造租户权威快照，不访问任何真实存储。
func (t *securityTestTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	f := t.fake
	f.mu.Lock()
	f.reads++
	f.calls = append(f.calls, "snapshot")
	readErr := f.readErr
	f.mu.Unlock()
	if readErr != nil {
		return nil, readErr
	}
	return t.state.snapshot(tenant, at), nil
}

// AppendAudit 记录事务内审计调用；安全门用例不要求审计。
func (t *securityTestTx) AppendAudit(context.Context, *pb.AdminAuditModel) error {
	return nil
}

// Commit 在成功提交时把暂存副本发布为已提交状态。
func (t *securityTestTx) Commit(_ context.Context) error {
	f := t.fake
	f.mu.Lock()
	f.commits++
	f.calls = append(f.calls, "commit")
	commitErr := f.commitErr
	if commitErr == nil {
		f.state = t.state.clone()
	}
	f.mu.Unlock()
	t.releaseWrite()
	return commitErr
}

// Rollback 丢弃暂存副本并释放模拟写锁。
func (t *securityTestTx) Rollback(_ context.Context) error {
	f := t.fake
	f.mu.Lock()
	f.rollbacks++
	f.calls = append(f.calls, "rollback")
	f.mu.Unlock()
	t.releaseWrite()
	return nil
}

func (t *securityTestTx) releaseWrite() {
	if !t.holdsWrite {
		return
	}
	t.holdsWrite = false
	t.fake.writeMu.Unlock()
}

// InsertSecurityState 在当前事务副本中新增安全门状态，重复创建按替身错误返回。
func (t *securityTestTx) InsertSecurityState(
	_ context.Context,
	state *pb.AdminSecurityStateModel,
) error {
	if _, exists := t.state.states[state.TenantKey]; exists {
		return errors.New("测试替身：安全门状态已存在")
	}
	t.state.states[state.TenantKey] = proto.Clone(state).(*pb.AdminSecurityStateModel)
	return nil
}

// UpdateSecurityState 在当前事务副本中替换已存在的安全门状态。
func (t *securityTestTx) UpdateSecurityState(
	_ context.Context,
	state *pb.AdminSecurityStateModel,
) error {
	if _, exists := t.state.states[state.TenantKey]; !exists {
		return errors.New("测试替身：安全门状态不存在")
	}
	t.state.states[state.TenantKey] = proto.Clone(state).(*pb.AdminSecurityStateModel)
	return nil
}

// UpsertSecurityEvidence 在当前事务副本中按主体键写入或替换安全代次证据。
func (t *securityTestTx) UpsertSecurityEvidence(
	_ context.Context,
	evidence *pb.AdminSecurityEvidenceModel,
) error {
	key := securityTestEvidenceKey(evidence.TenantKey, evidence.SubjectType, evidence.SubjectId)
	t.state.evidence[key] = proto.Clone(evidence).(*pb.AdminSecurityEvidenceModel)
	return nil
}

// DeleteSecurityEvidence 在当前事务副本中删除指定主体的旧安全代次证据。
func (t *securityTestTx) DeleteSecurityEvidence(
	_ context.Context,
	tenantKey string,
	subjectType pb.AdminSecuritySubjectType,
	subjectID string,
) error {
	key := securityTestEvidenceKey(tenantKey, subjectType, subjectID)
	if _, exists := t.state.evidence[key]; !exists {
		return errors.New("测试替身：安全代次证据不存在")
	}
	delete(t.state.evidence, key)
	return nil
}

// securityTestEvidence 是 ISecurityEvidence 的部署证据输入替身，可显式表示未知或错误。
type securityTestEvidence struct {
	mu           sync.Mutex
	observations []*pb.AdminSecurityEvidenceModel
	err          error
	beforeReturn func()
	calls        int
	lastTenant   string
	lastSubjects []SecuritySubject
}

// Prove 返回预设的部署证据观测，可由测试显式表达错误或未知。
func (e *securityTestEvidence) Prove(
	_ context.Context,
	tenantKey string,
	subjects []SecuritySubject,
) ([]*pb.AdminSecurityEvidenceModel, error) {
	e.mu.Lock()
	e.calls++
	e.lastTenant = tenantKey
	e.lastSubjects = append([]SecuritySubject(nil), subjects...)
	observations := make([]*pb.AdminSecurityEvidenceModel, 0, len(e.observations))
	for _, observation := range e.observations {
		observations = append(
			observations,
			proto.Clone(observation).(*pb.AdminSecurityEvidenceModel),
		)
	}
	err := e.err
	hook := e.beforeReturn
	e.mu.Unlock()
	if hook != nil {
		hook()
	}
	return observations, err
}

func (e *securityTestEvidence) set(observations ...*pb.AdminSecurityEvidenceModel) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.observations = make([]*pb.AdminSecurityEvidenceModel, 0, len(observations))
	for _, observation := range observations {
		e.observations = append(
			e.observations,
			proto.Clone(observation).(*pb.AdminSecurityEvidenceModel),
		)
	}
}

func (e *securityTestEvidence) setError(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.err = err
}

func (e *securityTestEvidence) setBeforeReturn(hook func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.beforeReturn = hook
}

func (e *securityTestEvidence) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// securityTestEnv 组合受控时钟、事务替身、安全门和证据输入替身。
type securityTestEnv struct {
	t     *testing.T
	fake  *securityTestFake
	clock *securityTestClock
	store *adminStore
	proof *securityTestEvidence
	gate  *SecurityGate
}

func newSecurityTestEnv(t *testing.T, now time.Time) *securityTestEnv {
	t.Helper()
	clock := &securityTestClock{now: now}
	fake := &securityTestFake{state: newSecurityTestState()}
	store, err := newAdminStore(fake, clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	proof := &securityTestEvidence{}
	gate, err := newSecurityGate(store, securityTestTenant, proof)
	if err != nil {
		t.Fatalf("newSecurityGate() error = %v", err)
	}
	return &securityTestEnv{
		t:     t,
		fake:  fake,
		clock: clock,
		store: store,
		proof: proof,
		gate:  gate,
	}
}

func (e *securityTestEnv) gateWithEvidence(evidence ISecurityEvidence) *SecurityGate {
	e.t.Helper()
	gate, err := newSecurityGate(e.store, securityTestTenant, evidence)
	if err != nil {
		e.t.Fatalf("newSecurityGate() error = %v", err)
	}
	return gate
}

func (e *securityTestEnv) seedState(generation uint64, closedAt int64) {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	now := e.clock.Now().UnixMicro()
	e.fake.state.states[securityTestTenant] = &pb.AdminSecurityStateModel{
		TenantKey:          securityTestTenant,
		SecurityGeneration: generation,
		ClosedAt:           closedAt,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
}

func (e *securityTestEnv) seedEvidence(rows ...*pb.AdminSecurityEvidenceModel) {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	for _, row := range rows {
		if row == nil {
			continue
		}
		key := securityTestEvidenceKey(row.TenantKey, row.SubjectType, row.SubjectId)
		e.fake.state.evidence[key] = proto.Clone(row).(*pb.AdminSecurityEvidenceModel)
	}
}

func (e *securityTestEnv) state() (*pb.AdminSecurityStateModel, bool) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	state, exists := e.fake.state.states[securityTestTenant]
	if !exists {
		return nil, false
	}
	return proto.Clone(state).(*pb.AdminSecurityStateModel), true
}

func (e *securityTestEnv) evidenceRows() []*pb.AdminSecurityEvidenceModel {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	rows := make([]*pb.AdminSecurityEvidenceModel, 0, len(e.fake.state.evidence))
	for _, row := range e.fake.state.evidence {
		if row.TenantKey != securityTestTenant {
			continue
		}
		rows = append(rows, proto.Clone(row).(*pb.AdminSecurityEvidenceModel))
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].SubjectType != rows[j].SubjectType {
			return rows[i].SubjectType < rows[j].SubjectType
		}
		return rows[i].SubjectId < rows[j].SubjectId
	})
	return rows
}

func (e *securityTestEnv) commitCount() int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return e.fake.commits
}

func (e *securityTestEnv) snapshot() *AuthoritativeSnapshot {
	e.t.Helper()
	snapshot := securityTestReadSnapshot(e.t, e.store, securityTestTenant)
	return snapshot
}

func securityTestReadSnapshot(
	t *testing.T,
	store *adminStore,
	tenant string,
) *AuthoritativeSnapshot {
	t.Helper()
	var captured *AuthoritativeSnapshot
	err := store.withTenantReadSnapshot(context.Background(), tenant, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
	) error {
		captured = snapshot
		return nil
	})
	if err != nil {
		t.Fatalf("withTenantReadSnapshot() error = %v", err)
	}
	if captured == nil {
		t.Fatal("withTenantReadSnapshot() 未返回快照")
	}
	return captured
}

func securityTestReceipt(now time.Time, generation uint64) SecurityReceipt {
	return SecurityReceipt{
		Scope:            "gin-admin/bff/v1",
		Nonce:            "nonce-security-synthetic",
		ExpiresAt:        now.Add(time.Minute),
		WriterGeneration: generation,
		Evidence:         []byte("writer-generation-evidence-synthetic"),
	}
}

func securityTestSubjects(instanceIDs ...string) []SecuritySubject {
	subjects := []SecuritySubject{
		{Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER, ID: securityTestWriterID},
	}
	for _, instanceID := range instanceIDs {
		subjects = append(subjects, SecuritySubject{
			Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			ID:   instanceID,
		})
	}
	return subjects
}

func securityTestEvidenceModel(
	subjectType pb.AdminSecuritySubjectType,
	subjectID string,
	generation uint64,
	acceptsTraffic bool,
	rejectsOldCredentials bool,
	canReverify bool,
	observedAt time.Time,
) *pb.AdminSecurityEvidenceModel {
	return &pb.AdminSecurityEvidenceModel{
		TenantKey:                securityTestTenant,
		SubjectType:              subjectType,
		SubjectId:                subjectID,
		SecurityGeneration:       generation,
		AcceptsTraffic:           acceptsTraffic,
		RejectsOldCredentials:    rejectsOldCredentials,
		CanReverifyQualification: canReverify,
		ObservedAt:               observedAt.UnixMicro(),
	}
}

func securityTestWriterEvidence(
	generation uint64,
	observedAt time.Time,
) *pb.AdminSecurityEvidenceModel {
	return securityTestEvidenceModel(
		pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
		securityTestWriterID,
		generation,
		false,
		true,
		false,
		observedAt,
	)
}

func securityTestInstanceEvidence(
	instanceID string,
	generation uint64,
	acceptsTraffic bool,
	rejectsOldCredentials bool,
	canReverify bool,
	observedAt time.Time,
) *pb.AdminSecurityEvidenceModel {
	return securityTestEvidenceModel(
		pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
		instanceID,
		generation,
		acceptsTraffic,
		rejectsOldCredentials,
		canReverify,
		observedAt,
	)
}

func securityTestFullEvidence(
	generation uint64,
	observedAt time.Time,
) []*pb.AdminSecurityEvidenceModel {
	return []*pb.AdminSecurityEvidenceModel{
		securityTestWriterEvidence(generation, observedAt),
		securityTestInstanceEvidence(
			securityTestInstanceAID,
			generation,
			true,
			true,
			true,
			observedAt,
		),
	}
}

// securityTestClosedEnv 通过公开入口建立已关闭的安全门，避免测试绕过推进代次的规则。
func securityTestClosedEnv(t *testing.T, now time.Time) *securityTestEnv {
	t.Helper()
	env := newSecurityTestEnv(t, now)
	closure, err := env.gate.CloseSecurity(context.Background(), 0)
	if err != nil {
		t.Fatalf("CloseSecurity() error = %v", err)
	}
	if !closure.Advanced || closure.Generation != 1 || closure.ClosedAt != now.UnixMicro() {
		t.Fatalf("CloseSecurity() closure = %+v; want Advanced=true Generation=1 ClosedAt=%d",
			closure, now.UnixMicro())
	}
	return env
}

func securityTestWantCode(t *testing.T, name string, err error, want pb.ErrorCode) {
	t.Helper()
	if err == nil {
		t.Errorf("%s error = nil; want code %d", name, int32(want))
		return
	}
	var coded *uerror.UError
	if !errors.As(err, &coded) {
		t.Errorf("%s error = %v (%T); want *uerror.UError code %d", name, err, err, int32(want))
		return
	}
	if coded.GetCode() != int32(want) {
		t.Errorf("%s error code = %d; want %d (err=%v)", name, coded.GetCode(), int32(want), err)
	}
}

func securityTestHasReason(reasons []SecurityRecoveryReason, want SecurityRecoveryReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

// Test_Admit_RejectsMalformedOrExpiredReceipts 覆盖证据不完整、时限边界和未知判据，
// 拒绝时不得签发栅栏、持久化关闭状态或提交任何写入。
func Test_Admit_RejectsMalformedOrExpiredReceipts(t *testing.T) {
	now := securityTestNow()
	tests := []struct {
		name   string
		mutate func(*SecurityReceipt)
	}{
		{"[BR-19/AC-50] 缺少防重放作用域时拒绝", func(r *SecurityReceipt) { r.Scope = "  " }},
		{"[BR-19/AC-50] 缺少已占用 Nonce 时拒绝", func(r *SecurityReceipt) { r.Nonce = "" }},
		{"[BR-19/AC-50] 到期时间未知时拒绝", func(r *SecurityReceipt) { r.ExpiresAt = time.Time{} }},
		{"[BR-19/AC-50] 回执恰在读取时刻到期时拒绝", func(r *SecurityReceipt) { r.ExpiresAt = now }},
		{"[BR-19/AC-50] 写端代次证据缺失时拒绝", func(r *SecurityReceipt) { r.Evidence = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newSecurityTestEnv(t, now)
			receipt := securityTestReceipt(now, 0)
			tt.mutate(&receipt)

			fence, err := env.gate.Admit(context.Background(), receipt)

			if fence != nil {
				t.Errorf("Admit() fence = %+v; want nil", fence)
			}
			securityTestWantCode(t, "Admit", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
			if commits := env.commitCount(); commits != 0 {
				t.Errorf("Admit() 拒绝后提交次数 = %d; want 0", commits)
			}
			if state, exists := env.state(); exists {
				t.Errorf("Admit() 拒绝后不应生成安全门状态: got %+v; want 不存在", state)
			}
		})
	}
}

// Test_Admit_MatchesMySQLGenerationAndIssuesServerFence 验证写端代次与 MySQL 当前代次
// 一致且没有未解除关闭边界时才签发只在服务器请求内使用的栅栏。
func Test_Admit_MatchesMySQLGenerationAndIssuesServerFence(t *testing.T) {
	now := securityTestNow()
	t.Run("[BR-19/AC-50] 未关闭的代次匹配时签发当前代次栅栏且只读", func(t *testing.T) {
		env := newSecurityTestEnv(t, now)
		receipt := securityTestReceipt(now, 0)
		receipt.ExpiresAt = now.Add(time.Microsecond)

		fence, err := env.gate.Admit(context.Background(), receipt)

		if err != nil {
			t.Fatalf("Admit() error = %v; want nil", err)
		}
		if fence == nil {
			t.Fatal("Admit() fence = nil; want 非空服务器内栅栏")
		}
		if fence.tenantKey != securityTestTenant || fence.generation != 0 || fence.closedAt != 0 {
			t.Errorf("Admit() fence = %+v; want tenant=%s generation=0 closedAt=0",
				fence, securityTestTenant)
		}
		if commits := env.commitCount(); commits != 0 {
			t.Errorf("Admit() 提交次数 = %d; want 0（只读匹配不应写库）", commits)
		}
	})
	t.Run("[BR-19/AC-52] 已关闭代次有完整恢复证据时签发当前代次栅栏", func(t *testing.T) {
		env := newSecurityTestEnv(t, now)
		closedAt := now.Add(-time.Second).UnixMicro()
		env.seedState(1, closedAt)
		env.seedEvidence(securityTestFullEvidence(1, now)...)

		fence, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 1))

		if err != nil {
			t.Fatalf("Admit() error = %v; want nil", err)
		}
		if fence == nil || fence.generation != 1 || fence.closedAt != closedAt {
			t.Errorf("Admit() fence = %+v; want generation=1 closedAt=%d", fence, closedAt)
		}
	})
}

// Test_Admit_UnknownWriterGenerationClosesGateAndRejects 覆盖写端代次与 MySQL 不一致：
// 判据未知时不得放行，并把关闭边界和推进后的代次持久化。
func Test_Admit_UnknownWriterGenerationClosesGateAndRejects(t *testing.T) {
	now := securityTestNow()
	t.Run("[BR-19/AC-51] 写端代次不一致时拒绝并推进持久化关闭代次", func(t *testing.T) {
		env := newSecurityTestEnv(t, now)
		env.seedEvidence(securityTestFullEvidence(0, now)...)

		fence, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 1))

		if fence != nil {
			t.Errorf("Admit() fence = %+v; want nil", fence)
		}
		securityTestWantCode(t, "Admit", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		state, exists := env.state()
		if !exists {
			t.Fatal("Admit() 未持久化未知切换的关闭边界")
		}
		if state.SecurityGeneration != 1 || state.ClosedAt != now.UnixMicro() {
			t.Errorf("安全门状态 = %+v; want generation=1 closedAt=%d",
				state, now.UnixMicro())
		}
		for _, row := range env.evidenceRows() {
			if row.AcceptsTraffic {
				t.Errorf("关闭后证据 %s 仍被记为可接流量; want 已围栏", row.SubjectId)
			}
		}

		fence, err = env.gate.Admit(context.Background(), securityTestReceipt(now, 0))
		if fence != nil {
			t.Errorf("旧代次证明 Admit() fence = %+v; want nil", fence)
		}
		securityTestWantCode(t, "Admit(旧代次)", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		stateAfter, _ := env.state()
		if stateAfter.SecurityGeneration != 1 || stateAfter.ClosedAt != now.UnixMicro() {
			t.Errorf("旧代次证明再次改变安全门状态 = %+v; want generation=1 closedAt=%d",
				stateAfter, now.UnixMicro())
		}
	})
	t.Run("[BR-19/AC-50] 空安全账本上的不匹配写端代次不当作占用成功", func(t *testing.T) {
		env := newSecurityTestEnv(t, now)

		fence, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 2))

		if fence != nil {
			t.Errorf("Admit() fence = %+v; want nil", fence)
		}
		securityTestWantCode(t, "Admit", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		state, exists := env.state()
		if !exists || state.SecurityGeneration != 1 || state.ClosedAt != now.UnixMicro() {
			t.Errorf("安全门状态 = %+v exists=%v; want generation=1 closedAt=%d",
				state, exists, now.UnixMicro())
		}
	})
}

// Test_Admit_RequiresCurrentGenerationRecoveryEvidenceWhenClosed 覆盖全部证据恢复条件：
// 写端与仍可接流量实例的代次、拒绝旧凭证和重新核验资格缺一不可。
func Test_Admit_RequiresCurrentGenerationRecoveryEvidenceWhenClosed(t *testing.T) {
	now := securityTestNow()
	closedAt := now.Add(-time.Second).UnixMicro()
	tests := []struct {
		name     string
		evidence []*pb.AdminSecurityEvidenceModel
		wantOpen bool
	}{
		{
			name:     "[BR-19/AC-52] 写端与全部接流量实例证据完整时受理",
			evidence: securityTestFullEvidence(1, now),
			wantOpen: true,
		},
		{
			name: "[BR-19/AC-52] 缺少写端证据时拒绝",
			evidence: []*pb.AdminSecurityEvidenceModel{
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
			},
		},
		{
			name: "[BR-19/AC-52] 写端代次仍为旧代次时拒绝",
			evidence: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(0, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
			},
		},
		{
			name: "[BR-19/AC-52] 实例代次仍为旧代次时拒绝",
			evidence: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 0, true, true, true, now),
			},
		},
		{
			name: "[BR-19/AC-52] 实例未拒绝旧凭证时拒绝",
			evidence: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, false, true, now),
			},
		},
		{
			name: "[BR-19/AC-52] 实例不能重新核验资格时拒绝",
			evidence: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, false, now),
			},
		},
		{
			name: "[BR-19/AC-52] 没有仍可接流量的实例时拒绝",
			evidence: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, false, true, true, now),
			},
		},
		{
			name: "[BR-19/AC-52] 存在未匹配当前代次的旧证据时拒绝",
			evidence: append(
				securityTestFullEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceBID, 0, false, true, true, now),
			),
		},
		{
			name:     "[BR-19/AC-52] 没有任何证据时拒绝",
			evidence: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newSecurityTestEnv(t, now)
			env.seedState(1, closedAt)
			env.seedEvidence(tt.evidence...)

			fence, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 1))

			if tt.wantOpen {
				if err != nil || fence == nil {
					t.Errorf("Admit() fence=%+v err=%v; want 允许并签发栅栏", fence, err)
				}
				return
			}
			if fence != nil {
				t.Errorf("Admit() fence = %+v; want nil", fence)
			}
			securityTestWantCode(t, "Admit", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
			if commits := env.commitCount(); commits != 0 {
				t.Errorf("Admit() 拒绝后提交次数 = %d; want 0", commits)
			}
		})
	}
}

// Test_RequireFence_MatchesTenantAndCurrentGeneration 覆盖快照内同一规则及未知状态拒绝。
func Test_RequireFence_MatchesTenantAndCurrentGeneration(t *testing.T) {
	now := securityTestNow()
	closedAt := now.Add(-time.Second).UnixMicro()
	env := newSecurityTestEnv(t, now)
	env.seedState(2, closedAt)
	snapshot := env.snapshot()
	current := &SecurityFence{tenantKey: securityTestTenant, generation: 2, closedAt: closedAt}
	duplicateStates := &AuthoritativeSnapshot{
		TenantKey: securityTestTenant,
		SecurityStates: []*pb.AdminSecurityStateModel{
			{TenantKey: securityTestTenant, SecurityGeneration: 2},
			{TenantKey: securityTestTenant, SecurityGeneration: 2},
		},
	}
	tests := []struct {
		name     string
		snapshot *AuthoritativeSnapshot
		fence    *SecurityFence
		wantErr  bool
	}{
		{"[BR-19/AC-50] 租户与当前代次匹配时通过", snapshot, current, false},
		{"[BR-19/AC-51] 旧安全代次栅栏被拒", snapshot, &SecurityFence{
			tenantKey: securityTestTenant, generation: 1, closedAt: closedAt,
		}, true},
		{"[BR-19/AC-51] 跨租户栅栏被拒", snapshot, &SecurityFence{
			tenantKey: securityTestOtherTenant, generation: 2, closedAt: closedAt,
		}, true},
		{"[BR-19/AC-50] 同代次但关闭边界不一致的栅栏被拒", snapshot, &SecurityFence{
			tenantKey: securityTestTenant, generation: 2, closedAt: closedAt + 1,
		}, true},
		{"[BR-19/AC-50] 缺少请求栅栏时拒绝", snapshot, nil, true},
		{"[BR-19/AC-50] 缺少权威快照时拒绝", nil, current, true},
		{"[BR-19/AC-50] 安全门状态不唯一时拒绝", duplicateStates, current, true},
		{"[BR-19/AC-50] 从未关闭的初始代次 0 可匹配", &AuthoritativeSnapshot{
			TenantKey: securityTestTenant,
		}, &SecurityFence{tenantKey: securityTestTenant, generation: 0}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := RequireFence(tt.snapshot, tt.fence)
			if !tt.wantErr {
				if err != nil {
					t.Errorf("RequireFence() error = %v; want nil", err)
				}
				return
			}
			securityTestWantCode(t, "RequireFence", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		})
	}
	t.Run("当前安全代次可被会话用例读取", func(t *testing.T) {
		generation, err := CurrentSecurityGeneration(snapshot)
		if err != nil || generation != 2 {
			t.Errorf("CurrentSecurityGeneration() = %d, %v; want 2, nil", generation, err)
		}
	})
}

// Test_RequireFence_BarrierGenerationAdvanceInvalidatesInFlightBoundaries 用屏障让已入站请求
// 在受保护读、写、登录和刷新检查之间遇到代次推进，断言旧栅栏和旧会话被拒且没有副作用。
func Test_RequireFence_BarrierGenerationAdvanceInvalidatesInFlightBoundaries(t *testing.T) {
	now := securityTestNow()
	env := newSecurityTestEnv(t, now)
	admitted, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 0))
	if err != nil || admitted == nil {
		t.Fatalf("Admit() fence=%+v err=%v; want 0 代栅栏", admitted, err)
	}

	releaseRead := make(chan struct{})
	readDone := make(chan error, 1)
	var readApplied int32
	go func() {
		<-releaseRead
		readDone <- env.store.withTenantReadSnapshot(
			context.Background(),
			securityTestTenant,
			func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
				if err := RequireFence(snapshot, admitted); err != nil {
					return err
				}
				atomic.AddInt32(&readApplied, 1)
				return nil
			},
		)
	}()

	closure, err := env.gate.CloseSecurity(context.Background(), 0)
	if err != nil || !closure.Advanced || closure.Generation != 1 {
		t.Fatalf("CloseSecurity() closure=%+v err=%v; want generation=1", closure, err)
	}
	commitsBefore := env.commitCount()
	close(releaseRead)
	securityTestWantCode(t, "受保护读 RequireFence", <-readDone, pb.ErrorCode_SECURITY_UNAVAILABLE)
	if got := atomic.LoadInt32(&readApplied); got != 0 {
		t.Errorf("受保护读在旧栅栏被拒后仍执行次数 = %d; want 0", got)
	}

	releaseWrite := make(chan struct{})
	writeDone := make(chan error, 1)
	var writeApplied int32
	go func() {
		<-releaseWrite
		writeDone <- env.store.withTenantTx(
			context.Background(),
			securityTestTenant,
			func(_ context.Context, tx *tenantTx) error {
				if err := RequireFence(tx.snapshot, admitted); err != nil {
					return err
				}
				atomic.AddInt32(&writeApplied, 1)
				writer, ok := tx.backend.(ISecurityStateWriter)
				if !ok {
					return errors.New("测试替身未实现 ISecurityStateWriter")
				}
				return writer.UpsertSecurityEvidence(
					context.Background(),
					securityTestInstanceEvidence(securityTestInstanceAID, 0, true, true, true, now),
				)
			},
		)
	}()
	close(releaseWrite)
	securityTestWantCode(t, "受保护写 RequireFence", <-writeDone, pb.ErrorCode_SECURITY_UNAVAILABLE)
	if got := atomic.LoadInt32(&writeApplied); got != 0 {
		t.Errorf("受保护写在旧栅栏被拒后仍执行次数 = %d; want 0", got)
	}
	if commits := env.commitCount(); commits != commitsBefore {
		t.Errorf("受保护写被拒后提交次数 = %d; want %d（事务应回滚）", commits, commitsBefore)
	}
	if _, exists := env.state(); !exists {
		t.Error("CloseSecurity() 后安全门状态缺失")
	}

	snapshot := env.snapshot()
	oldSession := &pb.AdminSessionModel{
		SessionId:          "cccccccccccccccccccccccccccccccc",
		TenantKey:          securityTestTenant,
		SecurityGeneration: 0,
	}
	securityTestWantCode(t, "刷新检查旧会话", RequireSessionSecurityGeneration(snapshot, oldSession),
		pb.ErrorCode_SECURITY_UNAVAILABLE)
	securityTestWantCode(t, "登录检查旧栅栏",
		RequireNewLogin(snapshot, admitted, now.Add(time.Second)),
		pb.ErrorCode_SECURITY_UNAVAILABLE)
	if checked := env.proof.callCount(); checked != 0 {
		t.Errorf("Admit 不应直接调用恢复证据源次数 = %d; want 0", checked)
	}
}

// Test_RequireFence_RejectsOldSessionsAndOldLoginDeclarations 覆盖旧会话、旧声明和重验时的
// 证据不全拒绝，并为未关闭状态保留正常规则。
func Test_RequireFence_RejectsOldSessionsAndOldLoginDeclarations(t *testing.T) {
	now := securityTestNow()
	closedAt := now.UnixMicro()
	env := newSecurityTestEnv(t, now)
	env.seedState(1, closedAt)
	env.seedEvidence(securityTestFullEvidence(1, now)...)
	snapshot := env.snapshot()

	fence, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 1))
	if err != nil || fence == nil {
		t.Fatalf("Admit() fence=%+v err=%v; want 当前代次栅栏", fence, err)
	}

	t.Run("[BR-19/AC-51] 旧代次会话被拒且不产生副作用", func(t *testing.T) {
		oldSession := &pb.AdminSessionModel{
			SessionId:          "cccccccccccccccccccccccccccccccc",
			TenantKey:          securityTestTenant,
			SecurityGeneration: 0,
		}
		securityTestWantCode(t, "旧会话", RequireSessionSecurityGeneration(snapshot, oldSession),
			pb.ErrorCode_SECURITY_UNAVAILABLE)
		currentSession := proto.Clone(oldSession).(*pb.AdminSessionModel)
		currentSession.SecurityGeneration = 1
		if err := RequireSessionSecurityGeneration(snapshot, currentSession); err != nil {
			t.Errorf("当前代次会话 error = %v; want nil", err)
		}
		otherTenant := proto.Clone(currentSession).(*pb.AdminSessionModel)
		otherTenant.TenantKey = securityTestOtherTenant
		securityTestWantCode(t, "跨租户会话",
			RequireSessionSecurityGeneration(snapshot, otherTenant),
			pb.ErrorCode_SECURITY_UNAVAILABLE)
		securityTestWantCode(t, "空会话",
			RequireSessionSecurityGeneration(snapshot, nil),
			pb.ErrorCode_SECURITY_UNAVAILABLE)
	})

	t.Run("[BR-19/AC-51] 切换前签发的登录声明即使换 Nonce 也被拒", func(t *testing.T) {
		securityTestWantCode(t, "关闭边界前的 OAuth 时间",
			RequireNewLogin(snapshot, fence, time.Unix(closedAt/1_000_000-1, 0)),
			pb.ErrorCode_LOGIN_DECLARATION_REJECTED)
		securityTestWantCode(t, "与关闭边界同一秒的 OAuth 时间",
			RequireNewLogin(snapshot, fence, time.Unix(closedAt/1_000_000, 0)),
			pb.ErrorCode_LOGIN_DECLARATION_REJECTED)
		if err := RequireNewLogin(snapshot, fence, time.Unix(closedAt/1_000_000+1, 0)); err != nil {
			t.Errorf("关闭边界之后的 OAuth 时间 error = %v; want nil", err)
		}
	})

	t.Run("[BR-19/AC-52] 提交重验时恢复证据不完整仍拒绝新登录", func(t *testing.T) {
		incomplete := &AuthoritativeSnapshot{
			TenantKey: securityTestTenant,
			SecurityStates: []*pb.AdminSecurityStateModel{{
				TenantKey: securityTestTenant, SecurityGeneration: 1, ClosedAt: closedAt,
			}},
		}
		securityTestWantCode(t, "证据不完整的新登录",
			RequireNewLogin(incomplete, fence, time.Unix(closedAt/1_000_000+1, 0)),
			pb.ErrorCode_SECURITY_UNAVAILABLE)
	})

	t.Run("[BR-19/AC-50] 从未关闭时本门不额外限制声明时间", func(t *testing.T) {
		open := &AuthoritativeSnapshot{TenantKey: securityTestTenant}
		openFence := &SecurityFence{tenantKey: securityTestTenant, generation: 0}
		if err := RequireNewLogin(open, openFence, time.Time{}); err != nil {
			t.Errorf("未关闭状态 RequireNewLogin() error = %v; want nil", err)
		}
	})
}

// Test_RecoverSecurity_RequiresCompleteCurrentGenerationEvidence 覆盖恢复裁决的全部拒绝原因
// 与“全部证据匹配当前代次才开放”的允许分支。
func Test_RecoverSecurity_RequiresCompleteCurrentGenerationEvidence(t *testing.T) {
	now := securityTestNow()
	subjects := securityTestSubjects(securityTestInstanceAID)
	tests := []struct {
		name         string
		subjects     []SecuritySubject
		observations []*pb.AdminSecurityEvidenceModel
		wantOpen     bool
		wantReason   SecurityRecoveryReason
	}{
		{
			name:         "[BR-19/AC-52] 写端与所有接流量实例代次及两项能力完整时开放",
			observations: securityTestFullEvidence(1, now),
			wantOpen:     true,
		},
		{
			name: "[BR-19/AC-52] 缺少写端代次证据时保持关闭",
			subjects: []SecuritySubject{{
				Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
				ID:   securityTestInstanceAID,
			}},
			observations: []*pb.AdminSecurityEvidenceModel{
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
			},
			wantReason: SecurityRecoveryWriterUnverified,
		},
		{
			name: "[BR-19/AC-52] 写端代次仍为旧代次时保持关闭",
			observations: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(0, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
			},
			wantReason: SecurityRecoveryGenerationMismatch,
		},
		{
			name: "[BR-19/AC-52] 实例代次仍为旧代次时保持关闭",
			observations: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 0, true, true, true, now),
			},
			wantReason: SecurityRecoveryGenerationMismatch,
		},
		{
			name: "[BR-19/AC-52] 实例尚未证明拒绝旧凭证时保持关闭",
			observations: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, false, true, now),
			},
			wantReason: SecurityRecoveryMissingOldCredentialRejection,
		},
		{
			name: "[BR-19/AC-52] 实例尚未证明可重新核验资格时保持关闭",
			observations: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, false, now),
			},
			wantReason: SecurityRecoveryMissingQualificationReverification,
		},
		{
			name: "[BR-19/AC-52] 没有任何实例仍接流量时保持关闭",
			observations: []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestInstanceEvidence(securityTestInstanceAID, 1, false, true, true, now),
			},
			wantReason: SecurityRecoveryNoAcceptingInstance,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := securityTestClosedEnv(t, now)
			env.proof.set(tt.observations...)
			caseSubjects := tt.subjects
			if caseSubjects == nil {
				caseSubjects = subjects
			}

			recovery, err := env.gate.RecoverSecurity(context.Background(), caseSubjects)

			if err != nil {
				t.Fatalf("RecoverSecurity() error = %v; want nil", err)
			}
			if recovery.Generation != 1 || recovery.ClosedAt != now.UnixMicro() {
				t.Errorf("恢复结果 generation=%d closedAt=%d; want 1,%d",
					recovery.Generation, recovery.ClosedAt, now.UnixMicro())
			}
			if recovery.Open != tt.wantOpen {
				t.Errorf("RecoverSecurity() Open = %v; want %v (reasons=%v)",
					recovery.Open, tt.wantOpen, recovery.Reasons)
			}
			if tt.wantOpen {
				if recovery.Alert || len(recovery.Reasons) != 0 {
					t.Errorf("开放结果 Alert=%v reasons=%v; want false 且无原因",
						recovery.Alert, recovery.Reasons)
				}
			} else {
				if !recovery.Alert {
					t.Error("未开放结果 Alert = false; want true（必须告警）")
				}
				if !securityTestHasReason(recovery.Reasons, tt.wantReason) {
					t.Errorf("未开放原因 = %v; want 包含 %q", recovery.Reasons, tt.wantReason)
				}
			}
			if rows := env.evidenceRows(); len(rows) != len(tt.observations) {
				t.Errorf("持久化证据数 = %d; want %d", len(rows), len(tt.observations))
			}
		})
	}
}

// Test_RecoverSecurity_RejectsIncompleteOrMalformedProof 覆盖证据源缺失、错误、残缺与
// 伪造/越界返回；任何未知都不能被当作成功证据写入。
func Test_RecoverSecurity_RejectsIncompleteOrMalformedProof(t *testing.T) {
	now := securityTestNow()
	subjects := securityTestSubjects(securityTestInstanceAID, securityTestInstanceBID)
	t.Run("[BR-19/AC-52] 未注入证据源时保持关闭并告警", func(t *testing.T) {
		env := securityTestClosedEnv(t, now)
		gate := env.gateWithEvidence(nil)

		recovery, err := gate.RecoverSecurity(context.Background(), subjects)

		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v; want nil", err)
		}
		if recovery.Open || !recovery.Alert ||
			!securityTestHasReason(recovery.Reasons, SecurityRecoverySourceUnavailable) {
			t.Errorf("结果 = %+v; want Open=false Alert=true 且原因 %q",
				recovery, SecurityRecoverySourceUnavailable)
		}
		if rows := env.evidenceRows(); len(rows) != 0 {
			t.Errorf("无证据源时写入证据数 = %d; want 0", len(rows))
		}
	})
	t.Run("[BR-19/AC-52] 证据源返回错误时保持关闭并告警", func(t *testing.T) {
		env := securityTestClosedEnv(t, now)
		env.proof.setError(errors.New("synthetic evidence outage"))

		recovery, err := env.gate.RecoverSecurity(context.Background(), subjects)

		securityTestWantCode(t, "RecoverSecurity", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if recovery.Open || !recovery.Alert ||
			!securityTestHasReason(recovery.Reasons, SecurityRecoverySourceError) {
			t.Errorf("结果 = %+v; want Open=false Alert=true 且原因 %q",
				recovery, SecurityRecoverySourceError)
		}
		if rows := env.evidenceRows(); len(rows) != 0 {
			t.Errorf("证据源报错时写入证据数 = %d; want 0", len(rows))
		}
	})
	t.Run("[BR-19/AC-52] 证据源少返回已声明实例时保持关闭并告警", func(t *testing.T) {
		env := securityTestClosedEnv(t, now)
		env.proof.set(securityTestFullEvidence(1, now)...)

		recovery, err := env.gate.RecoverSecurity(context.Background(), subjects)

		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v; want nil", err)
		}
		if recovery.Open || !recovery.Alert ||
			!securityTestHasReason(recovery.Reasons, SecurityRecoveryIncompleteEvidence) {
			t.Errorf("结果 = %+v; want Open=false Alert=true 且原因 %q",
				recovery, SecurityRecoveryIncompleteEvidence)
		}
		if rows := env.evidenceRows(); len(rows) != 0 {
			t.Errorf("残缺证据写入数 = %d; want 0", len(rows))
		}
	})
	t.Run("[BR-19/AC-52] 证据源返回未请求或重复主体时保持关闭并告警", func(t *testing.T) {
		extra := securityTestInstanceEvidence(
			"instance-not-requested", 1, true, true, true, now,
		)
		duplicated := append(securityTestFullEvidence(1, now), securityTestFullEvidence(1, now)...)
		tests := []struct {
			name         string
			observations []*pb.AdminSecurityEvidenceModel
		}{
			{"未请求主体", append(securityTestFullEvidence(1, now), extra)},
			{"重复主体", duplicated},
			{"未知观测时间", []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestEvidenceModel(
					pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
					securityTestInstanceAID, 1, true, true, true, time.Time{},
				),
				securityTestInstanceEvidence(securityTestInstanceBID, 1, true, true, true, now),
			}},
			{"未声明主体类型", []*pb.AdminSecurityEvidenceModel{
				securityTestWriterEvidence(1, now),
				securityTestEvidenceModel(
					pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_UNSPECIFIED,
					securityTestInstanceAID, 1, true, true, true, now,
				),
				securityTestInstanceEvidence(securityTestInstanceBID, 1, true, true, true, now),
			}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				env := securityTestClosedEnv(t, now)
				env.proof.set(tt.observations...)

				recovery, err := env.gate.RecoverSecurity(context.Background(), subjects)

				securityTestWantCode(t, "RecoverSecurity", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
				if recovery.Open || !recovery.Alert ||
					!securityTestHasReason(recovery.Reasons, SecurityRecoveryMalformedEvidence) {
					t.Errorf("结果 = %+v; want Open=false Alert=true 且原因 %q",
						recovery, SecurityRecoveryMalformedEvidence)
				}
				if rows := env.evidenceRows(); len(rows) != 0 {
					t.Errorf("畸形证据写入数 = %d; want 0", len(rows))
				}
			})
		}
	})
}

// Test_RecoverSecurity_OpensNewLoginOnlyAfterAllInstancesRejoin 按 AC-52 串联旧端状态、
// 部分实例就绪、重入网与全部证据有效，并在边界上验证旧声明、旧会话和旧栅栏。
func Test_RecoverSecurity_OpensNewLoginOnlyAfterAllInstancesRejoin(t *testing.T) {
	now := securityTestNow()
	env := newSecurityTestEnv(t, now)
	env.seedEvidence(
		securityTestWriterEvidence(0, now),
		securityTestInstanceEvidence(securityTestInstanceAID, 0, true, true, true, now),
		securityTestInstanceEvidence(securityTestInstanceBID, 0, true, true, true, now),
	)
	closure, err := env.gate.CloseSecurity(context.Background(), 0)
	if err != nil || !closure.Advanced || closure.Generation != 1 {
		t.Fatalf("CloseSecurity() closure=%+v err=%v; want generation=1", closure, err)
	}
	for _, row := range env.evidenceRows() {
		if row.AcceptsTraffic {
			t.Errorf("关闭后证据 %s 仍可接流量; want 已围栏", row.SubjectId)
		}
	}
	subjects := securityTestSubjects(securityTestInstanceAID, securityTestInstanceBID)

	t.Run("[BR-19/AC-52] 旧端状态全部沿用旧代次时保持关闭", func(t *testing.T) {
		env.proof.set(
			securityTestWriterEvidence(0, now),
			securityTestInstanceEvidence(securityTestInstanceAID, 0, true, true, true, now),
			securityTestInstanceEvidence(securityTestInstanceBID, 0, true, true, true, now),
		)
		recovery, err := env.gate.RecoverSecurity(context.Background(), subjects)
		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v; want nil", err)
		}
		if recovery.Open || !recovery.Alert ||
			!securityTestHasReason(recovery.Reasons, SecurityRecoveryGenerationMismatch) {
			t.Errorf("结果 = %+v; want 关闭并告警代次不匹配", recovery)
		}
	})
	t.Run("[BR-19/AC-52] 部分实例就绪但资格核验不全时保持关闭", func(t *testing.T) {
		env.proof.set(
			securityTestWriterEvidence(1, now),
			securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
			securityTestInstanceEvidence(securityTestInstanceBID, 1, true, true, false, now),
		)
		recovery, err := env.gate.RecoverSecurity(context.Background(), subjects)
		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v; want nil", err)
		}
		if recovery.Open || !recovery.Alert ||
			!securityTestHasReason(recovery.Reasons, SecurityRecoveryMissingQualificationReverification) {
			t.Errorf("结果 = %+v; want 关闭并告警资格不可重验", recovery)
		}
	})
	t.Run("[BR-19/AC-52] 所有实例重入当前代次且证据完整后开放新登录", func(t *testing.T) {
		env.proof.set(
			securityTestWriterEvidence(1, now),
			securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
			securityTestInstanceEvidence(securityTestInstanceBID, 1, true, true, true, now),
		)
		recovery, err := env.gate.RecoverSecurity(context.Background(), subjects)
		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v; want nil", err)
		}
		if !recovery.Open || recovery.Alert {
			t.Errorf("结果 = %+v; want Open=true Alert=false", recovery)
		}

		snapshot := env.snapshot()
		fence, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 1))
		if err != nil || fence == nil {
			t.Fatalf("Admit() fence=%+v err=%v; want 当前代次栅栏", fence, err)
		}
		securityTestWantCode(t, "切换前声明的旧 OAuth 时间",
			RequireNewLogin(snapshot, fence, now.Add(-time.Second)),
			pb.ErrorCode_LOGIN_DECLARATION_REJECTED)
		if err := RequireNewLogin(snapshot, fence, now.Add(time.Second)); err != nil {
			t.Errorf("切换后新声明 RequireNewLogin() error = %v; want nil", err)
		}
		oldSession := &pb.AdminSessionModel{
			SessionId:          "cccccccccccccccccccccccccccccccc",
			TenantKey:          securityTestTenant,
			SecurityGeneration: 0,
		}
		securityTestWantCode(t, "旧代次会话", RequireSessionSecurityGeneration(snapshot, oldSession),
			pb.ErrorCode_SECURITY_UNAVAILABLE)
		newSession := proto.Clone(oldSession).(*pb.AdminSessionModel)
		newSession.SecurityGeneration = 1
		if err := RequireSessionSecurityGeneration(snapshot, newSession); err != nil {
			t.Errorf("新代次会话 error = %v; want nil", err)
		}

		oldFence := &SecurityFence{tenantKey: securityTestTenant, generation: 0}
		securityTestWantCode(t, "已入站旧栅栏", RequireFence(snapshot, oldFence),
			pb.ErrorCode_SECURITY_UNAVAILABLE)

		again, err := env.gate.Admit(context.Background(), securityTestReceipt(now, 0))
		if again != nil {
			t.Errorf("旧代次证明 Admit() fence = %+v; want nil", again)
		}
		securityTestWantCode(t, "旧代次证明", err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		closedAgain, _ := env.state()
		if closedAgain == nil || closedAgain.SecurityGeneration != 2 {
			t.Errorf("旧代次证明后的安全门状态 = %+v; want generation=2（重新关闭）", closedAgain)
		}
	})
}

// Test_RecoverSecurity_StaleProbeCannotCrossClosure 验证恢复探测仍在途时发生新关闭，
// 针对旧代次的观测不得覆盖新代次的证据，也不得开放。
func Test_RecoverSecurity_StaleProbeCannotCrossClosure(t *testing.T) {
	now := securityTestNow()
	env := securityTestClosedEnv(t, now)
	env.proof.set(securityTestFullEvidence(1, now)...)
	recovery, err := env.gate.RecoverSecurity(context.Background(), securityTestSubjects(securityTestInstanceAID))
	if err != nil || !recovery.Open {
		t.Fatalf("首次恢复 recovery=%+v err=%v; want Open=true", recovery, err)
	}

	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	var once sync.Once
	env.proof.set(
		securityTestWriterEvidence(2, now.Add(2*time.Second)),
		securityTestInstanceEvidence(
			securityTestInstanceAID, 2, true, true, true, now.Add(2*time.Second),
		),
	)
	env.proof.setBeforeReturn(func() {
		once.Do(func() { close(probeStarted) })
		<-releaseProbe
	})
	type outcome struct {
		recovery SecurityRecovery
		err      error
	}
	result := make(chan outcome, 1)
	go func() {
		got, recoverErr := env.gate.RecoverSecurity(
			context.Background(), securityTestSubjects(securityTestInstanceAID),
		)
		result <- outcome{recovery: got, err: recoverErr}
	}()
	<-probeStarted

	env.clock.Advance(time.Second)
	closure, err := env.gate.CloseSecurity(context.Background(), 1)
	if err != nil || !closure.Advanced || closure.Generation != 2 {
		t.Fatalf("并发 CloseSecurity() closure=%+v err=%v; want generation=2", closure, err)
	}
	close(releaseProbe)
	got := <-result

	if got.err != nil {
		t.Fatalf("RecoverSecurity() error = %v; want nil（并发推进以关闭结果返回）", got.err)
	}
	if got.recovery.Open || !got.recovery.Alert ||
		!securityTestHasReason(got.recovery.Reasons, SecurityRecoveryGenerationChanged) {
		t.Errorf("结果 = %+v; want 关闭并告警 generation_changed", got.recovery)
	}
	for _, row := range env.evidenceRows() {
		if row.SecurityGeneration != 1 {
			t.Errorf("旧探测证据覆盖了安全代次 %d 的证据; want 仍为 generation=1",
				row.SecurityGeneration)
		}
	}
	state, _ := env.state()
	if state == nil || state.SecurityGeneration != 2 {
		t.Errorf("安全门状态 = %+v; want generation=2", state)
	}
}

// Test_RecoverSecurity_ConcurrentCloseAdvancesGenerationOnce 在锁前屏障处让两个调用同时
// 尝试关闭，断言只有一次推进，另一个耗尽旧期望后不重复推进。
func Test_RecoverSecurity_ConcurrentCloseAdvancesGenerationOnce(t *testing.T) {
	now := securityTestNow()
	env := newSecurityTestEnv(t, now)
	var arrived sync.WaitGroup
	arrived.Add(2)
	release := make(chan struct{})
	env.fake.mu.Lock()
	env.fake.afterLock = func() {
		arrived.Done()
		arrived.Wait()
		<-release
	}
	env.fake.mu.Unlock()

	type outcome struct {
		closure SecurityClosure
		err     error
	}
	results := make(chan outcome, 2)
	for index := 0; index < 2; index++ {
		go func() {
			closure, err := env.gate.CloseSecurity(context.Background(), 0)
			results <- outcome{closure: closure, err: err}
		}()
	}
	allArrived := make(chan struct{})
	go func() {
		arrived.Wait()
		close(allArrived)
	}()
	select {
	case <-allArrived:
	case <-time.After(5 * time.Second):
		t.Fatal("屏障等待超时：两个关闭调用没有同时到达租户锁前")
	}
	close(release)

	advanced := 0
	for index := 0; index < 2; index++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("CloseSecurity() error = %v; want nil", got.err)
		}
		if got.closure.Generation != 1 {
			t.Errorf("closure.Generation = %d; want 1", got.closure.Generation)
		}
		if got.closure.Advanced {
			advanced++
		}
	}
	if advanced != 1 {
		t.Errorf("推进次数 = %d; want 1（同一关闭只推进一次代次）", advanced)
	}
	state, exists := env.state()
	if !exists || state.SecurityGeneration != 1 || state.ClosedAt != now.UnixMicro() {
		t.Errorf("安全门状态 = %+v exists=%v; want generation=1 closedAt=%d",
			state, exists, now.UnixMicro())
	}
}

// Test_RecoverSecurity_ReplacesEvidenceWithGivenSubjectSet 验证给定写端/实例集合是本轮完整集合：
// 集合外旧证据被移除，不会因遗留标记被误算入恢复条件。
func Test_RecoverSecurity_ReplacesEvidenceWithGivenSubjectSet(t *testing.T) {
	now := securityTestNow()
	env := newSecurityTestEnv(t, now)
	env.seedEvidence(
		securityTestWriterEvidence(0, now),
		securityTestInstanceEvidence(securityTestInstanceAID, 0, true, true, true, now),
		securityTestInstanceEvidence(securityTestInstanceBID, 0, true, true, true, now),
	)
	closure, err := env.gate.CloseSecurity(context.Background(), 0)
	if err != nil || !closure.Advanced || closure.Generation != 1 {
		t.Fatalf("CloseSecurity() closure=%+v err=%v; want generation=1", closure, err)
	}
	env.proof.set(
		securityTestWriterEvidence(1, now),
		securityTestInstanceEvidence(securityTestInstanceAID, 1, true, true, true, now),
	)

	recovery, err := env.gate.RecoverSecurity(
		context.Background(), securityTestSubjects(securityTestInstanceAID),
	)

	if err != nil || !recovery.Open {
		t.Fatalf("RecoverSecurity() recovery=%+v err=%v; want Open=true", recovery, err)
	}
	rows := env.evidenceRows()
	if len(rows) != 2 {
		t.Fatalf("恢复后证据数 = %d; want 2（集合外实例应被移除）", len(rows))
	}
	for _, row := range rows {
		if row.SubjectId == securityTestInstanceBID {
			t.Errorf("集合外实例 %s 仍保留证据; want 已移除", row.SubjectId)
		}
	}
}

// Test_RecoverSecurity_NoClosureKeepsNormalRules 验证从未关闭的安全门按正常规则继续，
// 不要求恢复证据，也不产生任何持久化写入。
func Test_RecoverSecurity_NoClosureKeepsNormalRules(t *testing.T) {
	now := securityTestNow()
	env := newSecurityTestEnv(t, now)

	recovery, err := env.gate.RecoverSecurity(
		context.Background(), securityTestSubjects(securityTestInstanceAID),
	)

	if err != nil || !recovery.Open || recovery.Alert {
		t.Fatalf("RecoverSecurity() recovery=%+v err=%v; want Open=true Alert=false", recovery, err)
	}
	if recovery.ClosedAt != 0 || recovery.Generation != 0 {
		t.Errorf("未关闭结果 generation=%d closedAt=%d; want 0,0",
			recovery.Generation, recovery.ClosedAt)
	}
	if calls := env.proof.callCount(); calls != 0 {
		t.Errorf("未关闭时调用证据源次数 = %d; want 0", calls)
	}
	if commits := env.commitCount(); commits != 0 {
		t.Errorf("未关闭时提交次数 = %d; want 0", commits)
	}
}

// Test_RecoverSecurity_RejectsInvalidSubjectSet 覆盖恢复请求集合边界：
// 空集合、重复、未声明类型、空白标识和超过存储上限的标识都必须在调用证据源前被拒。
func Test_RecoverSecurity_RejectsInvalidSubjectSet(t *testing.T) {
	now := securityTestNow()
	tests := []struct {
		name     string
		subjects []SecuritySubject
	}{
		{"[BR-19/AC-52] 空写端/实例集合被拒", nil},
		{"[BR-19/AC-52] 重复主体被拒", []SecuritySubject{
			{
				Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
				ID:   securityTestWriterID,
			},
			{
				Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
				ID:   securityTestWriterID,
			},
		}},
		{"[BR-19/AC-52] 未声明主体类型被拒", []SecuritySubject{{
			Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_UNSPECIFIED,
			ID:   securityTestInstanceAID,
		}}},
		{"[BR-19/AC-52] 空主体标识被拒", []SecuritySubject{{
			Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			ID:   "  ",
		}}},
		{"[BR-19/AC-52] 超过存储上限的主体标识被拒", []SecuritySubject{{
			Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			ID:   strings.Repeat("x", 129),
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := securityTestClosedEnv(t, now)

			_, err := env.gate.RecoverSecurity(context.Background(), tt.subjects)

			securityTestWantCode(t, "RecoverSecurity", err, pb.ErrorCode_INVALID_REQUEST)
			if calls := env.proof.callCount(); calls != 0 {
				t.Errorf("无效集合调用证据源次数 = %d; want 0", calls)
			}
		})
	}
}

// Test_RecoverSecurity_SQLitePersistence 用进程内 SQLite 适配器验证状态与证据的 SQL 往返、
// 更新保留首次创建时间以及重复恢复不产生重复证据；不证明 MySQL 行锁或吞吐。
func Test_RecoverSecurity_SQLitePersistence(t *testing.T) {
	now := securityTestNow()
	store, _ := openStoreTestSQLiteAdminStore(t, now)
	clock := &securityTestClock{now: now}
	store.now = clock.Now
	proof := &securityTestEvidence{}
	gate, err := newSecurityGate(store, securityTestTenant, proof)
	if err != nil {
		t.Fatalf("newSecurityGate() error = %v", err)
	}
	ctx := context.Background()

	closure, err := gate.CloseSecurity(ctx, 0)
	if err != nil || !closure.Advanced || closure.Generation != 1 {
		t.Fatalf("CloseSecurity() closure=%+v err=%v; want generation=1", closure, err)
	}
	snapshot := securityTestReadSnapshot(t, store, securityTestTenant)
	if len(snapshot.SecurityStates) != 1 {
		t.Fatalf("安全门状态数 = %d; want 1", len(snapshot.SecurityStates))
	}
	state := snapshot.SecurityStates[0]
	if state.SecurityGeneration != 1 || state.ClosedAt != now.UnixMicro() ||
		state.CreatedAt != now.UnixMicro() || state.UpdatedAt != now.UnixMicro() {
		t.Errorf("持久化安全门状态 = %+v; want generation=1 closedAt=createdAt=updatedAt=%d",
			state, now.UnixMicro())
	}

	closure, err = gate.CloseSecurity(ctx, 0)
	if err != nil || closure.Advanced || closure.Generation != 1 {
		t.Errorf("过期期望再次 CloseSecurity() closure=%+v err=%v; want Advanced=false generation=1",
			closure, err)
	}

	clock.Advance(time.Second)
	now = clock.Now()
	proof.set(securityTestFullEvidence(1, now)...)
	recovery, err := gate.RecoverSecurity(ctx, securityTestSubjects(securityTestInstanceAID))
	if err != nil || !recovery.Open {
		t.Fatalf("RecoverSecurity() recovery=%+v err=%v; want Open=true", recovery, err)
	}
	snapshot = securityTestReadSnapshot(t, store, securityTestTenant)
	if len(snapshot.SecurityEvidence) != 2 {
		t.Fatalf("持久化证据数 = %d; want 2", len(snapshot.SecurityEvidence))
	}
	for _, row := range snapshot.SecurityEvidence {
		if row.SecurityGeneration != 1 || row.ObservedAt != now.UnixMicro() ||
			row.CreatedAt != now.UnixMicro() || row.UpdatedAt != now.UnixMicro() {
			t.Errorf("持久化证据 = %+v; want generation=1 observedAt=createdAt=updatedAt=%d",
				row, now.UnixMicro())
		}
		if row.SubjectType == pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE &&
			(!row.AcceptsTraffic || !row.RejectsOldCredentials || !row.CanReverifyQualification) {
			t.Errorf("持久化实例证据 = %+v; want 三项标志均为 true", row)
		}
	}

	clock.Advance(time.Second)
	now = clock.Now()
	proof.set(
		securityTestWriterEvidence(1, now),
		securityTestInstanceEvidence(
			securityTestInstanceAID, 1, true, true, true, now,
		),
	)
	recovery, err = gate.RecoverSecurity(ctx, securityTestSubjects(securityTestInstanceAID))
	if err != nil || !recovery.Open {
		t.Fatalf("第二次 RecoverSecurity() recovery=%+v err=%v; want Open=true", recovery, err)
	}
	snapshot = securityTestReadSnapshot(t, store, securityTestTenant)
	if len(snapshot.SecurityEvidence) != 2 {
		t.Fatalf("重复恢复后证据数 = %d; want 2（不得重复插入）", len(snapshot.SecurityEvidence))
	}
	for _, row := range snapshot.SecurityEvidence {
		if row.CreatedAt != now.Add(-time.Second).UnixMicro() ||
			row.UpdatedAt != now.UnixMicro() || row.ObservedAt != now.UnixMicro() {
			t.Errorf("更新后证据时间 = %+v; want createdAt=%d updatedAt=observedAt=%d",
				row, now.Add(-time.Second).UnixMicro(), now.UnixMicro())
		}
	}

	clock.Advance(time.Second)
	now = clock.Now()
	closure, err = gate.CloseSecurity(ctx, 1)
	if err != nil || !closure.Advanced || closure.Generation != 2 ||
		closure.ClosedAt != now.UnixMicro() {
		t.Fatalf("再次 CloseSecurity() closure=%+v err=%v; want generation=2 closedAt=%d",
			closure, err, now.UnixMicro())
	}
	snapshot = securityTestReadSnapshot(t, store, securityTestTenant)
	if len(snapshot.SecurityStates) != 1 {
		t.Fatalf("再次关闭后安全门状态数 = %d; want 1", len(snapshot.SecurityStates))
	}
	state = snapshot.SecurityStates[0]
	if state.SecurityGeneration != 2 || state.ClosedAt != now.UnixMicro() ||
		state.CreatedAt != securityTestNow().UnixMicro() || state.UpdatedAt != now.UnixMicro() {
		t.Errorf("再次关闭后安全门状态 = %+v; want generation=2 保留 createdAt=%d",
			state, securityTestNow().UnixMicro())
	}
	for _, row := range snapshot.SecurityEvidence {
		if row.AcceptsTraffic {
			t.Errorf("再次关闭后证据 %s 仍可接流量; want 已围栏", row.SubjectId)
		}
	}

	clock.Advance(time.Second)
	now = clock.Now()
	proof.set(
		securityTestWriterEvidence(2, now),
		securityTestInstanceEvidence(securityTestInstanceAID, 2, true, true, true, now),
	)
	recovery, err = gate.RecoverSecurity(ctx, securityTestSubjects(securityTestInstanceAID))
	if err != nil || !recovery.Open {
		t.Fatalf("generation 2 RecoverSecurity() recovery=%+v err=%v; want Open=true", recovery, err)
	}
	snapshot = securityTestReadSnapshot(t, store, securityTestTenant)
	if len(snapshot.SecurityEvidence) != 2 {
		t.Fatalf("generation 2 恢复后证据数 = %d; want 2", len(snapshot.SecurityEvidence))
	}

	clock.Advance(time.Second)
	now = clock.Now()
	proof.set(securityTestWriterEvidence(2, now))
	recovery, err = gate.RecoverSecurity(ctx, securityTestSubjects())
	if err != nil {
		t.Fatalf("缩小集合后 RecoverSecurity() error = %v; want nil", err)
	}
	if recovery.Open || !recovery.Alert ||
		!securityTestHasReason(recovery.Reasons, SecurityRecoveryNoAcceptingInstance) {
		t.Errorf("缩小集合后 recovery=%+v; want 关闭并告警无接流量实例", recovery)
	}
	snapshot = securityTestReadSnapshot(t, store, securityTestTenant)
	if len(snapshot.SecurityEvidence) != 1 {
		t.Fatalf("缩小集合后证据数 = %d; want 1（集合外实例应被移除）", len(snapshot.SecurityEvidence))
	}
	if snapshot.SecurityEvidence[0].SubjectType !=
		pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER {
		t.Errorf("缩小集合后保留证据 = %+v; want 仅写端", snapshot.SecurityEvidence[0])
	}
}
