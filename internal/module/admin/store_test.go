package admin

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"

	"platform-admin/pkg/database"
	sqliteadapter "platform-admin/pkg/database/adapter/sqlite"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_TEST_TENANT       = "tenant-store-synthetic"
	_TEST_OTHER_TENANT = "tenant-store-other"
	_TEST_ACCOUNT_ID   = "0123456789abcdef0123456789abcdef"
	_TEST_AUDIT_ID     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_TEST_AUDIT_TRACE  = "trace-store-synthetic"
	_TEST_SESSION_ID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func storeTestNow() time.Time {
	return time.Date(2026, time.December, 16, 8, 30, 0, 123456000, time.UTC)
}

func storeTestAccount(name string, bindingVersion uint64) *pb.AdminAccountModel {
	return &pb.AdminAccountModel{
		Id:                 _TEST_ACCOUNT_ID,
		TenantKey:          _TEST_TENANT,
		UnionId:            "union-store-synthetic",
		Name:               name,
		QualificationState: pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE,
		BindingVersion:     bindingVersion,
		CreatedAt:          storeTestNow().Add(-2 * time.Hour).UnixMicro(),
		UpdatedAt:          storeTestNow().Add(-time.Hour).UnixMicro(),
	}
}

func storeTestAudit() *pb.AdminAuditModel {
	return &pb.AdminAuditModel{
		Id:             _TEST_AUDIT_ID,
		TenantKey:      _TEST_TENANT,
		Source:         "manual_api",
		ActorType:      "account",
		ActorId:        _TEST_ACCOUNT_ID,
		Action:         "admin.account.disable",
		TargetType:     "account",
		TargetId:       _TEST_ACCOUNT_ID,
		BeforeSnapshot: `{"id":"` + _TEST_ACCOUNT_ID + `","manually_disabled":false}`,
		AfterSnapshot:  `{"id":"` + _TEST_ACCOUNT_ID + `","manually_disabled":true}`,
		TraceId:        _TEST_AUDIT_TRACE,
	}
}

// storeTestState 是进程内事务替身共享的已提交状态。
type storeTestState struct {
	accounts map[string]*pb.AdminAccountModel // 已提交的账号
	audits   map[string]*pb.AdminAuditModel   // 已提交的审计
}

func newStoreTestState(accounts ...*pb.AdminAccountModel) storeTestState {
	state := storeTestState{
		accounts: make(map[string]*pb.AdminAccountModel, len(accounts)),
		audits:   make(map[string]*pb.AdminAuditModel),
	}
	for _, account := range accounts {
		state.accounts[account.Id] = account
	}
	return state
}

func (s storeTestState) clone() storeTestState {
	cloned := newStoreTestState()
	for id, account := range s.accounts {
		cloned.accounts[id] = proto.Clone(account).(*pb.AdminAccountModel)
	}
	for id, audit := range s.audits {
		cloned.audits[id] = proto.Clone(audit).(*pb.AdminAuditModel)
	}
	return cloned
}

// storeTestFake 是 ITenantTransactionOpener 的进程内替身，记录调用顺序并支持注入失败。
type storeTestFake struct {
	state storeTestState // 已提交状态，只有 commit 成功或显式注入“提交已落地”才替换
	calls []string       // 按发生顺序记录的边界调用

	beginErr    error // 开启事务失败
	lockErr     error // 取租户锁失败
	readErr     error // 锁后重读失败
	appendErr   error // 审计追加失败
	commitErr   error // 提交结果错误
	rollbackErr error // 回滚失败

	commitAppliesOnError bool                 // 提交报错但变更已落地，用来模拟结果未知的另一种可能
	afterLock            func(*storeTestFake) // 取得锁之后、重读之前模拟其他事务已提交
	afterRead            func(*storeTestFake) // 读取快照之后模拟已提交变化
	quiet                bool                 // 基准测试关闭调用记录，避免记录本身持续增长

	begins    int
	locks     int
	reads     int
	appends   int
	commits   int
	rollbacks int

	lastBeginReadOnly bool
	lastLockTenant    string
	lastLockAt        time.Time
	lastAudit         *pb.AdminAuditModel
	lastTx            *storeTestTx
}

func (s *storeTestFake) record(event string) {
	if s.quiet {
		return
	}
	s.calls = append(s.calls, event)
}

// BeginTenantTransaction 开启进程内暂存事务；只读事务在开启时固定其一致性视图副本。
func (s *storeTestFake) BeginTenantTransaction(_ context.Context, readOnly bool) (ITenantTransaction, error) {
	s.begins++
	s.lastBeginReadOnly = readOnly
	if readOnly {
		s.record("begin-read")
	} else {
		s.record("begin-write")
	}
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	tx := &storeTestTx{owner: s, readOnly: readOnly, state: s.state.clone()}
	s.lastTx = tx
	return tx, nil
}

// storeTestTx 是一个暂存式事务：回调中的写入只改 tx.state，提交时才替换已提交状态。
type storeTestTx struct {
	owner    *storeTestFake
	readOnly bool
	state    storeTestState
	done     bool
}

// LockTenant 记录并验证取锁顺序，随后丢弃锁前副本并换成锁后的已提交状态。
func (t *storeTestTx) LockTenant(_ context.Context, tenant string, at time.Time) error {
	t.owner.locks++
	t.owner.lastLockTenant = tenant
	t.owner.lastLockAt = at
	t.owner.record("lock")
	if t.owner.lockErr != nil {
		return t.owner.lockErr
	}
	if t.owner.afterLock != nil {
		t.owner.afterLock(t.owner)
	}
	// 取锁完成即丢弃事务开始时的旧副本，模拟锁后以当前读重新取得已提交数据。
	t.state = t.owner.state.clone()
	return nil
}

// ReadAuthoritative 从当前事务状态构造权威快照，并在返回前执行读后变化钩子。
func (t *storeTestTx) ReadAuthoritative(_ context.Context, tenant string, at time.Time) (*AuthoritativeSnapshot, error) {
	t.owner.reads++
	t.owner.record("snapshot")
	if t.owner.readErr != nil {
		return nil, t.owner.readErr
	}
	snapshot := &AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, account := range t.state.accounts {
		snapshot.Accounts = append(snapshot.Accounts, account)
	}
	sort.Slice(snapshot.Accounts, func(i, j int) bool {
		return snapshot.Accounts[i].Id < snapshot.Accounts[j].Id
	})
	if t.owner.afterRead != nil {
		t.owner.afterRead(t.owner)
	}
	return snapshot, nil
}

// AppendAudit 把审计暂存在当前事务中，失败注入时不改变暂存状态。
func (t *storeTestTx) AppendAudit(_ context.Context, audit *pb.AdminAuditModel) error {
	t.owner.appends++
	t.owner.lastAudit = proto.Clone(audit).(*pb.AdminAuditModel)
	t.owner.record("append-audit")
	if t.owner.appendErr != nil {
		return t.owner.appendErr
	}
	if _, exists := t.state.audits[audit.Id]; exists {
		return errStoreTestDuplicateAudit
	}
	t.state.audits[audit.Id] = proto.Clone(audit).(*pb.AdminAuditModel)
	return nil
}

// Commit 在成功或注入“已落地但报错”时替换已提交状态，模拟数据库提交与结果未知。
func (t *storeTestTx) Commit(_ context.Context) error {
	t.owner.commits++
	t.owner.record("commit")
	if t.owner.commitErr != nil {
		if t.owner.commitAppliesOnError {
			t.owner.state = t.state.clone()
		}
		t.done = true
		return t.owner.commitErr
	}
	t.owner.state = t.state.clone()
	t.done = true
	return nil
}

// Rollback 丢弃暂存状态并记录调用，用于验证未提交路径的副作用。
func (t *storeTestTx) Rollback(_ context.Context) error {
	t.owner.rollbacks++
	t.owner.record("rollback")
	t.done = true
	if t.owner.rollbackErr != nil {
		return t.owner.rollbackErr
	}
	return nil
}

var (
	errStoreTestDuplicateAudit          = errors.New("测试替身：审计 ID 重复")
	errStoreTestUnexpectedSnapshotState = errors.New("测试替身：事务快照缺失或租户不匹配")
)

func newStoreTestAdminStore(t *testing.T, fake *storeTestFake, now time.Time) *adminStore {
	t.Helper()
	store, err := newAdminStore(fake, func() time.Time { return now })
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	return store
}

func assertStoreTestCalls(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("事务调用顺序 = %v; want %v", got, want)
	}
}

func assertStoreTestAudit(t *testing.T, got, want *pb.AdminAuditModel) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Errorf("审计记录 = %v; want %v", got, want)
		}
		return
	}
	if got.Id != want.Id ||
		got.TenantKey != want.TenantKey ||
		got.Source != want.Source ||
		got.ActorType != want.ActorType ||
		got.ActorId != want.ActorId ||
		got.Action != want.Action ||
		got.TargetType != want.TargetType ||
		got.TargetId != want.TargetId ||
		got.BeforeSnapshot != want.BeforeSnapshot ||
		got.AfterSnapshot != want.AfterSnapshot ||
		got.OccurredAt != want.OccurredAt ||
		got.TraceId != want.TraceId {
		t.Errorf("审计记录 = %+v; want %+v", got, want)
	}
}

// Test_WithTenantTx_AuthoritativeSnapshotReReadsAfterLock 验证租户写锁之后重读的是当前已提交状态。
func Test_WithTenantTx_AuthoritativeSnapshotReReadsAfterLock(t *testing.T) {
	t.Run("[BR-17/AC-45] 取锁后重读当前已提交状态，而不是取锁前副本", func(t *testing.T) {
		now := storeTestNow()
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("锁前副本", 1))}
		fake.afterLock = func(owner *storeTestFake) {
			account := owner.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "锁后已提交"
			owner.state.accounts[_TEST_ACCOUNT_ID] = account
		}
		store := newStoreTestAdminStore(t, fake, now)
		observed := ""

		err := store.withTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			if len(tx.snapshot.Accounts) != 1 {
				t.Fatalf("快照账号数 = %d; want 1", len(tx.snapshot.Accounts))
			}
			observed = tx.snapshot.Accounts[0].Name
			if got := tx.snapshot.ReadAt; !got.Equal(now) {
				t.Errorf("快照读取时间 = %v; want %v", got, now)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("withTenantTx() error = %v", err)
		}
		if observed != "锁后已提交" {
			t.Errorf("快照观察到的姓名 = %q; want %q", observed, "锁后已提交")
		}
		assertStoreTestCalls(t, fake.calls, []string{"begin-write", "lock", "snapshot", "commit"})
		if fake.locks != 1 || fake.reads != 1 || fake.commits != 1 || fake.rollbacks != 0 {
			t.Errorf("计数 lock=%d read=%d commit=%d rollback=%d; want 1,1,1,0",
				fake.locks, fake.reads, fake.commits, fake.rollbacks)
		}
	})
}

// Test_WithTenantTx_ManualMutationCommitsWithAudit 验证人工变更和审计在同一事务内提交。
func Test_WithTenantTx_ManualMutationCommitsWithAudit(t *testing.T) {
	t.Run("[BR-17/BR-18/AC-47] 业务变更与含操作人、动作、目标、前后快照和时间的审计同事务提交", func(t *testing.T) {
		now := storeTestNow()
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("在职", 1))}
		store := newStoreTestAdminStore(t, fake, now)
		audit := storeTestAudit()

		err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
			fake.record("business-change")
			account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "已禁用"
			account.ManuallyDisabled = true
			account.BindingVersion = 2
			fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
			return tx.appendAudit(ctx, audit)
		})
		if err != nil {
			t.Fatalf("withAuditedTenantTx() error = %v", err)
		}
		account := fake.state.accounts[_TEST_ACCOUNT_ID]
		if !account.ManuallyDisabled || account.Name != "已禁用" || account.BindingVersion != 2 {
			t.Errorf("已提交账号 = %+v; want 已禁用且版本 2", account)
		}
		stored, ok := fake.state.audits[_TEST_AUDIT_ID]
		if !ok {
			t.Fatalf("已提交审计缺少 id=%q", _TEST_AUDIT_ID)
		}
		if audit.OccurredAt != now.UnixMicro() || fake.lastAudit.OccurredAt != now.UnixMicro() {
			t.Errorf("审计发生时间 = %d / %d; want %d", audit.OccurredAt, fake.lastAudit.OccurredAt, now.UnixMicro())
		}
		assertStoreTestAudit(t, stored, audit)
		assertStoreTestCalls(t, fake.calls, []string{
			"begin-write", "lock", "snapshot", "business-change", "append-audit", "commit",
		})
		if fake.appends != 1 || fake.commits != 1 || fake.rollbacks != 0 {
			t.Errorf("计数 append=%d commit=%d rollback=%d; want 1,1,0", fake.appends, fake.commits, fake.rollbacks)
		}
	})
}

// Test_WithTenantTx_AuditFailureRollsBackState 验证人工审计失败时整笔回滚且不留成功审计。
func Test_WithTenantTx_AuditFailureRollsBackState(t *testing.T) {
	t.Run("[BR-18/AC-47] 人工审计落库失败时状态不变且无成功审计", func(t *testing.T) {
		now := storeTestNow()
		auditErr := errors.New("审计存储不可用")
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原有姓名", 1)), appendErr: auditErr}
		store := newStoreTestAdminStore(t, fake, now)

		err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
			fake.record("business-change")
			account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "不应提交"
			account.ManuallyDisabled = true
			fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
			return tx.appendAudit(ctx, storeTestAudit())
		})
		if err == nil || !errors.Is(err, auditErr) {
			t.Fatalf("withAuditedTenantTx() error = %v; want 包装 %v", err, auditErr)
		}
		account := fake.state.accounts[_TEST_ACCOUNT_ID]
		if account.Name != "原有姓名" || account.ManuallyDisabled {
			t.Errorf("回滚后账号 = %+v; want 原有姓名且未禁用", account)
		}
		if _, exists := fake.state.audits[_TEST_AUDIT_ID]; exists {
			t.Errorf("审计失败后仍存在已提交审计 id=%q", _TEST_AUDIT_ID)
		}
		assertStoreTestCalls(t, fake.calls, []string{
			"begin-write", "lock", "snapshot", "business-change", "append-audit", "rollback",
		})
		if fake.appends != 1 || fake.commits != 0 || fake.rollbacks != 1 {
			t.Errorf("计数 append=%d commit=%d rollback=%d; want 1,0,1", fake.appends, fake.commits, fake.rollbacks)
		}
	})
}

// Test_WithTenantTx_ManualWriteRequiresAudit 验证人工写入没有成功审计时不能提交。
func Test_WithTenantTx_ManualWriteRequiresAudit(t *testing.T) {
	t.Run("[BR-18/AC-47] 人工写入未追加成功审计时整笔回滚", func(t *testing.T) {
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原有姓名", 1))}
		store := newStoreTestAdminStore(t, fake, storeTestNow())

		err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			fake.record("business-change")
			account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "没有审计的变更"
			fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
			return nil
		})
		if !errors.Is(err, errAuditRequired) {
			t.Fatalf("withAuditedTenantTx() error = %v; want %v", err, errAuditRequired)
		}
		if account := fake.state.accounts[_TEST_ACCOUNT_ID]; account.Name != "原有姓名" {
			t.Errorf("缺少审计后账号姓名 = %q; want %q", account.Name, "原有姓名")
		}
		assertStoreTestCalls(t, fake.calls, []string{
			"begin-write", "lock", "snapshot", "business-change", "rollback",
		})
		if fake.commits != 0 || fake.rollbacks != 1 || fake.appends != 0 {
			t.Errorf("计数 append=%d commit=%d rollback=%d; want 0,0,1",
				fake.appends, fake.commits, fake.rollbacks)
		}
	})
}

// Test_WithTenantTx_AutoStopLossCommitIndependentOfAudit 验证自动止损先提交，后续审计失败不回滚它。
func Test_WithTenantTx_AutoStopLossCommitIndependentOfAudit(t *testing.T) {
	t.Run("[BR-05/BR-18/AC-48] 自动止损先提交，随后审计失败不回滚已提交状态", func(t *testing.T) {
		auditErr := errors.New("审计存储暂不可用")
		fake := &storeTestFake{
			state:     newStoreTestState(storeTestAccount("在职", 1)),
			appendErr: auditErr,
		}
		store := newStoreTestAdminStore(t, fake, storeTestNow())

		err := store.withTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			fake.record("business-change")
			account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "已自动止损"
			account.ManuallyDisabled = true
			account.QualificationState = pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED
			account.AccountGeneration = 1
			fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
			return nil
		})
		if err != nil {
			t.Fatalf("自动止损 withTenantTx() error = %v", err)
		}
		if fake.commits != 1 || fake.rollbacks != 0 {
			t.Fatalf("自动止损计数 commit=%d rollback=%d; want 1,0", fake.commits, fake.rollbacks)
		}
		if got := fake.state.accounts[_TEST_ACCOUNT_ID]; !got.ManuallyDisabled || got.AccountGeneration != 1 {
			t.Fatalf("自动止损提交后的账号 = %+v; want 禁用且账号代次为 1", got)
		}

		// 自动止损先提交；审计在之后单独尝试，失败只返回错误，不触碰已提交的权威状态。
		err = store.withTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
			return tx.appendAudit(ctx, storeTestAudit())
		})
		if err == nil || !errors.Is(err, auditErr) {
			t.Fatalf("单独审计 withTenantTx() error = %v; want 包装 %v", err, auditErr)
		}
		if got := fake.state.accounts[_TEST_ACCOUNT_ID]; !got.ManuallyDisabled || got.AccountGeneration != 1 {
			t.Errorf("审计失败后自动止损状态被改变: %+v", got)
		}
		if _, exists := fake.state.audits[_TEST_AUDIT_ID]; exists {
			t.Errorf("审计失败后仍存在已提交审计 id=%q", _TEST_AUDIT_ID)
		}
		assertStoreTestCalls(t, fake.calls, []string{
			"begin-write", "lock", "snapshot", "business-change", "commit",
			"begin-write", "lock", "snapshot", "append-audit", "rollback",
		})
		if fake.commits != 1 || fake.rollbacks != 1 {
			t.Errorf("最终计数 commit=%d rollback=%d; want 1,1", fake.commits, fake.rollbacks)
		}
	})
}

// Test_WithTenantTx_CommitUnknownIsNotRetried 验证提交结果未知时只尝试一次且不补写。
func Test_WithTenantTx_CommitUnknownIsNotRetried(t *testing.T) {
	cases := []struct {
		name                 string
		commitAppliesOnError bool
	}{
		{name: "[BR-11/AC-32] 提交报错且未落地时返回未知并不重试", commitAppliesOnError: false},
		{name: "[BR-11/AC-32] 提交报错但可能已落地时仍不重试也不补写", commitAppliesOnError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			commitErr := errors.New("提交连接中断")
			fake := &storeTestFake{
				state:                newStoreTestState(storeTestAccount("原值", 1)),
				commitErr:            commitErr,
				commitAppliesOnError: tc.commitAppliesOnError,
			}
			store := newStoreTestAdminStore(t, fake, storeTestNow())
			callbackCount := 0
			var captured *tenantTx

			err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
				callbackCount++
				captured = tx
				fake.record("business-change")
				account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
				account.Name = "提交候选"
				fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
				return tx.appendAudit(ctx, storeTestAudit())
			})
			if err == nil || !errors.Is(err, commitErr) || !errors.Is(err, errCommitOutcomeUnknown) {
				t.Fatalf("提交结果未知错误 = %v; want 同时包含 %v 与 %v", err, commitErr, errCommitOutcomeUnknown)
			}
			var coded *uerror.UError
			if !errors.As(err, &coded) || coded.GetCode() != int32(pb.ErrorCode_INTERNAL) {
				t.Errorf("提交结果未知错误码 = %v; want %d", coded, pb.ErrorCode_INTERNAL)
			}
			if callbackCount != 1 || fake.begins != 1 || fake.locks != 1 || fake.reads != 1 ||
				fake.appends != 1 || fake.commits != 1 || fake.rollbacks != 0 {
				t.Errorf("计数 callback=%d begin=%d lock=%d read=%d append=%d commit=%d rollback=%d; want 1 1 1 1 1 1 0",
					callbackCount, fake.begins, fake.locks, fake.reads, fake.appends, fake.commits, fake.rollbacks)
			}
			assertStoreTestCalls(t, fake.calls, []string{
				"begin-write", "lock", "snapshot", "business-change", "append-audit", "commit",
			})
			account := fake.state.accounts[_TEST_ACCOUNT_ID]
			_, hasAudit := fake.state.audits[_TEST_AUDIT_ID]
			if tc.commitAppliesOnError {
				if account.Name != "提交候选" || !hasAudit {
					t.Errorf("已落地结果 = 账号 %q、审计存在 %v; want 提交候选、true", account.Name, hasAudit)
				}
			} else if account.Name != "原值" || hasAudit {
				t.Errorf("未落地结果 = 账号 %q、审计存在 %v; want 原值、false", account.Name, hasAudit)
			}

			appendsBefore := fake.appends
			if retryErr := captured.appendAudit(t.Context(), storeTestAudit()); !errors.Is(retryErr, errAuditOutsideTx) {
				t.Errorf("提交后再次追加审计错误 = %v; want %v", retryErr, errAuditOutsideTx)
			}
			if fake.appends != appendsBefore {
				t.Errorf("提交未知后再次写入审计: appends=%d; want %d", fake.appends, appendsBefore)
			}
		})
	}
}

// Test_WithTenantTx_VersionConflictRejectedWithoutRetry 验证版本冲突整笔回滚且不自动重试。
func Test_WithTenantTx_VersionConflictRejectedWithoutRetry(t *testing.T) {
	t.Run("[BR-17/AC-46] 版本不一致整笔回滚且不自动重试", func(t *testing.T) {
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("并发后的配置", 2))}
		store := newStoreTestAdminStore(t, fake, storeTestNow())
		conflict := uerror.New(pb.ErrorCode_VERSION_CONFLICT, "配置版本已变化，请重新读取后重试")
		callbackCount := 0

		err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			callbackCount++
			if len(tx.snapshot.Accounts) != 1 || tx.snapshot.Accounts[0].BindingVersion != 2 {
				t.Fatalf("权威快照绑定版本 = %+v; want 2", tx.snapshot.Accounts)
			}
			// 请求携带版本 1，当前权威版本为 2，按 BR-17 拒绝且不合并、不重试。
			const requestedVersion uint64 = 1
			if tx.snapshot.Accounts[0].BindingVersion != requestedVersion {
				return conflict
			}
			return nil
		})
		if err != conflict {
			t.Fatalf("withAuditedTenantTx() error = %v; want 原样传播 %v", err, conflict)
		}
		var coded *uerror.UError
		if !errors.As(err, &coded) || coded.GetCode() != int32(pb.ErrorCode_VERSION_CONFLICT) {
			t.Errorf("冲突错误码 = %v; want %d", coded, pb.ErrorCode_VERSION_CONFLICT)
		}
		if callbackCount != 1 || fake.begins != 1 || fake.appends != 0 || fake.commits != 0 || fake.rollbacks != 1 {
			t.Errorf("计数 callback=%d begin=%d append=%d commit=%d rollback=%d; want 1 1 0 0 1",
				callbackCount, fake.begins, fake.appends, fake.commits, fake.rollbacks)
		}
		if account := fake.state.accounts[_TEST_ACCOUNT_ID]; account.BindingVersion != 2 || account.Name != "并发后的配置" {
			t.Errorf("冲突后账号 = %+v; want 保留并发后的版本 2", account)
		}
		if len(fake.state.audits) != 0 {
			t.Errorf("冲突后已提交审计数 = %d; want 0", len(fake.state.audits))
		}
		assertStoreTestCalls(t, fake.calls, []string{"begin-write", "lock", "snapshot", "rollback"})
	})
}

// Test_WithTenantTx_PreCallbackFailuresRollBack 验证开启、取锁和锁后重读失败都会回滚且不执行业务。
func Test_WithTenantTx_PreCallbackFailuresRollBack(t *testing.T) {
	cases := []struct {
		name          string
		inject        func(fake *storeTestFake, injected error)
		wantCalls     []string
		wantLock      int
		wantRead      int
		wantRollbacks int
	}{
		{
			name:      "[BR-18/AC-47] 开启事务失败不执行回调",
			inject:    func(fake *storeTestFake, injected error) { fake.beginErr = injected },
			wantCalls: []string{"begin-write"},
		},
		{
			name:          "[BR-18/AC-47] 取租户写锁失败回滚且不重读",
			inject:        func(fake *storeTestFake, injected error) { fake.lockErr = injected },
			wantCalls:     []string{"begin-write", "lock", "rollback"},
			wantLock:      1,
			wantRollbacks: 1,
		},
		{
			name:          "[BR-18/AC-47] 锁后重读失败回滚且不执行业务",
			inject:        func(fake *storeTestFake, injected error) { fake.readErr = injected },
			wantCalls:     []string{"begin-write", "lock", "snapshot", "rollback"},
			wantLock:      1,
			wantRead:      1,
			wantRollbacks: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			injected := errors.New("已注入的基础设施失败")
			fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原值", 1))}
			tc.inject(fake, injected)
			store := newStoreTestAdminStore(t, fake, storeTestNow())
			callbackCount := 0

			err := store.withTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
				callbackCount++
				return nil
			})
			if err == nil || !errors.Is(err, injected) {
				t.Fatalf("withTenantTx() error = %v; want 包装 %v", err, injected)
			}
			if callbackCount != 0 {
				t.Errorf("回调执行次数 = %d; want 0", callbackCount)
			}
			assertStoreTestCalls(t, fake.calls, tc.wantCalls)
			if fake.locks != tc.wantLock || fake.reads != tc.wantRead || fake.rollbacks != tc.wantRollbacks ||
				fake.appends != 0 || fake.commits != 0 {
				t.Errorf("计数 lock=%d read=%d rollback=%d append=%d commit=%d; want %d %d %d 0 0",
					fake.locks, fake.reads, fake.rollbacks, fake.appends, fake.commits,
					tc.wantLock, tc.wantRead, tc.wantRollbacks)
			}
			if account := fake.state.accounts[_TEST_ACCOUNT_ID]; account.Name != "原值" {
				t.Errorf("失败后账号 = %+v; want 未改变", account)
			}
		})
	}
}

// Test_WithTenantTx_CallbackFailurePropagatesAndJoinsRollbackFailure 验证业务错误与回滚错误都被保留。
func Test_WithTenantTx_CallbackFailurePropagatesAndJoinsRollbackFailure(t *testing.T) {
	t.Run("[BR-18/AC-47] 业务失败回滚时保留原错误；回滚也失败则同时保留", func(t *testing.T) {
		businessErr := uerror.New(pb.ErrorCode_FORBIDDEN, "无权执行该操作")
		rollbackErr := errors.New("回滚连接中断")
		fake := &storeTestFake{
			state:       newStoreTestState(storeTestAccount("原值", 1)),
			rollbackErr: rollbackErr,
		}
		store := newStoreTestAdminStore(t, fake, storeTestNow())

		err := store.withTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			fake.record("business-change")
			account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "不应提交"
			fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
			return businessErr
		})
		if err == nil || !errors.Is(err, businessErr) || !errors.Is(err, rollbackErr) {
			t.Fatalf("错误 = %v; want 同时包含业务错误 %v 与回滚错误 %v", err, businessErr, rollbackErr)
		}
		var coded *uerror.UError
		if !errors.As(err, &coded) || coded.GetCode() != int32(pb.ErrorCode_FORBIDDEN) {
			t.Errorf("业务错误码未保留: %v", coded)
		}
		if fake.commits != 0 || fake.rollbacks != 1 {
			t.Errorf("计数 commit=%d rollback=%d; want 0,1", fake.commits, fake.rollbacks)
		}
		if account := fake.state.accounts[_TEST_ACCOUNT_ID]; account.Name != "原值" {
			t.Errorf("失败后账号 = %+v; want 未改变", account)
		}
		assertStoreTestCalls(t, fake.calls, []string{"begin-write", "lock", "snapshot", "business-change", "rollback"})
	})
}

// Test_WithTenantTx_PanicRollsBackAndRepanics 验证回调 panic 时仍回滚并保留原始故障。
func Test_WithTenantTx_PanicRollsBackAndRepanics(t *testing.T) {
	t.Run("[BR-18/AC-47] 回调 panic 时仍回滚并向上保留原始故障", func(t *testing.T) {
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原值", 1))}
		store := newStoreTestAdminStore(t, fake, storeTestNow())
		var recovered any
		var callErr error

		func() {
			defer func() { recovered = recover() }()
			callErr = store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
				fake.record("business-change")
				account := fake.lastTx.state.accounts[_TEST_ACCOUNT_ID]
				account.Name = "不应提交"
				fake.lastTx.state.accounts[_TEST_ACCOUNT_ID] = account
				panic("模拟回调 panic")
			})
		}()
		if callErr != nil {
			t.Errorf("panic 路径返回 error = %v; want 仅向上传播 panic", callErr)
		}
		if got, ok := recovered.(string); !ok || got != "模拟回调 panic" {
			t.Errorf("recover() = %v; want %q", recovered, "模拟回调 panic")
		}
		if fake.commits != 0 || fake.rollbacks != 1 {
			t.Errorf("计数 commit=%d rollback=%d; want 0,1", fake.commits, fake.rollbacks)
		}
		if account := fake.state.accounts[_TEST_ACCOUNT_ID]; account.Name != "原值" {
			t.Errorf("panic 后账号 = %+v; want 未改变", account)
		}
		assertStoreTestCalls(t, fake.calls, []string{
			"begin-write", "lock", "snapshot", "business-change", "rollback",
		})
	})
}

// Test_WithTenantTx_ReadSnapshotUsesOneConsistentView 验证只读快照的一致性视图、回滚和错误传播。
func Test_WithTenantTx_ReadSnapshotUsesOneConsistentView(t *testing.T) {
	t.Run("[BR-17/AC-45] 只读快照不受其后已提交变化影响，不取写锁也不提交", func(t *testing.T) {
		now := storeTestNow()
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("快照内", 1))}
		fake.afterRead = func(owner *storeTestFake) {
			account := owner.state.accounts[_TEST_ACCOUNT_ID]
			account.Name = "读取后变化"
			owner.state.accounts[_TEST_ACCOUNT_ID] = account
		}
		store := newStoreTestAdminStore(t, fake, now)
		observed := ""

		err := store.withTenantReadSnapshot(t.Context(), _TEST_TENANT, func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			if len(snapshot.Accounts) != 1 {
				t.Fatalf("快照账号数 = %d; want 1", len(snapshot.Accounts))
			}
			observed = snapshot.Accounts[0].Name
			if !snapshot.ReadAt.Equal(now) {
				t.Errorf("快照读取时间 = %v; want %v", snapshot.ReadAt, now)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("withTenantReadSnapshot() error = %v", err)
		}
		if observed != "快照内" {
			t.Errorf("快照内账号姓名 = %q; want %q", observed, "快照内")
		}
		if got := fake.state.accounts[_TEST_ACCOUNT_ID].Name; got != "读取后变化" {
			t.Errorf("快照后的已提交姓名 = %q; want %q", got, "读取后变化")
		}
		if fake.begins != 1 || !fake.lastBeginReadOnly || fake.locks != 0 || fake.commits != 0 ||
			fake.rollbacks != 1 || fake.appends != 0 {
			t.Errorf("计数 begin=%d readOnly=%v lock=%d commit=%d rollback=%d append=%d; want 1 true 0 0 1 0",
				fake.begins, fake.lastBeginReadOnly, fake.locks, fake.commits, fake.rollbacks, fake.appends)
		}
		assertStoreTestCalls(t, fake.calls, []string{"begin-read", "snapshot", "rollback"})
	})

	t.Run("[BR-17/AC-45] 只读回调失败回滚并传播错误", func(t *testing.T) {
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("快照内", 1))}
		store := newStoreTestAdminStore(t, fake, storeTestNow())
		callbackErr := errors.New("授权拒绝")
		callbackCount := 0

		err := store.withTenantReadSnapshot(t.Context(), _TEST_TENANT, func(_ context.Context, _ *AuthoritativeSnapshot) error {
			callbackCount++
			return callbackErr
		})
		if err == nil || !errors.Is(err, callbackErr) {
			t.Fatalf("withTenantReadSnapshot() error = %v; want %v", err, callbackErr)
		}
		if callbackCount != 1 || fake.locks != 0 || fake.commits != 0 || fake.rollbacks != 1 || !fake.lastBeginReadOnly {
			t.Errorf("计数 callback=%d lock=%d commit=%d rollback=%d readOnly=%v; want 1 0 0 1 true",
				callbackCount, fake.locks, fake.commits, fake.rollbacks, fake.lastBeginReadOnly)
		}
		assertStoreTestCalls(t, fake.calls, []string{"begin-read", "snapshot", "rollback"})
	})

	t.Run("[BR-17/AC-45] 只读快照读取失败不调用回调但仍回滚", func(t *testing.T) {
		readErr := errors.New("快照读取失败")
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("快照内", 1)), readErr: readErr}
		store := newStoreTestAdminStore(t, fake, storeTestNow())
		callbackCount := 0

		err := store.withTenantReadSnapshot(t.Context(), _TEST_TENANT, func(_ context.Context, _ *AuthoritativeSnapshot) error {
			callbackCount++
			return nil
		})
		if err == nil || !errors.Is(err, readErr) {
			t.Fatalf("withTenantReadSnapshot() error = %v; want %v", err, readErr)
		}
		if callbackCount != 0 || fake.commits != 0 || fake.rollbacks != 1 {
			t.Errorf("计数 callback=%d commit=%d rollback=%d; want 0,0,1",
				callbackCount, fake.commits, fake.rollbacks)
		}
		assertStoreTestCalls(t, fake.calls, []string{"begin-read", "snapshot", "rollback"})
	})
}

// Test_WithTenantTx_CanceledContextStopsBeforeBegin 验证已取消的上下文不会开启事务或写入。
func Test_WithTenantTx_CanceledContextStopsBeforeBegin(t *testing.T) {
	t.Run("[BR-18/AC-47] 已取消的上下文不开启事务也不写入", func(t *testing.T) {
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原值", 1))}
		store := newStoreTestAdminStore(t, fake, storeTestNow())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		callbackCount := 0

		err := store.withTenantTx(ctx, _TEST_TENANT, func(_ context.Context, _ *tenantTx) error {
			callbackCount++
			return nil
		})
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("withTenantTx(canceled) error = %v; want context.Canceled", err)
		}
		if callbackCount != 0 || fake.begins != 0 || fake.rollbacks != 0 || fake.commits != 0 {
			t.Errorf("计数 callback=%d begin=%d rollback=%d commit=%d; want 0 0 0 0",
				callbackCount, fake.begins, fake.rollbacks, fake.commits)
		}
	})
}

// Test_AppendAudit_RejectsInvalidAuditWithoutWrite 验证缺失字段、跨租户、坏快照和敏感快照都不会写入审计。
func Test_AppendAudit_RejectsInvalidAuditWithoutWrite(t *testing.T) {
	cases := []struct {
		name      string
		makeAudit func() *pb.AdminAuditModel
	}{
		{
			name:      "[BR-18/AC-47] 空审计记录被拒绝",
			makeAudit: func() *pb.AdminAuditModel { return nil },
		},
		{
			name: "[BR-18/AC-47] 租户键与事务不一致被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.TenantKey = _TEST_OTHER_TENANT
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 审计 ID 不是 32 位小写十六进制被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.Id = "NOT-A-32-LOWERCASE-HEX-ID"
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 缺少来源被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.Source = ""
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 缺少操作人 ID 被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.ActorId = ""
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 缺少动作被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.Action = ""
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 缺少目标类型被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.TargetType = ""
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 缺少目标 ID 被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.TargetId = ""
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 负数审计发生时间被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.OccurredAt = -1
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 非 JSON 对象快照被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.BeforeSnapshot = "not-json"
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 顶层数组快照被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.AfterSnapshot = `["account"]`
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 快照含访问凭证被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.BeforeSnapshot = `{"access_token":"synthetic-access"}`
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 嵌套快照含刷新凭证被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.AfterSnapshot = `{"account":{"refresh_token":"synthetic-refresh"}}`
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 嵌套快照含原始身份声明被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.AfterSnapshot = `{"account":{"raw_claim":{"union_id":"synthetic"}}}`
				return audit
			},
		},
		{
			name: "[BR-18/AC-47] 快照含私钥被拒绝",
			makeAudit: func() *pb.AdminAuditModel {
				audit := storeTestAudit()
				audit.BeforeSnapshot = `{"private_key":"synthetic-key"}`
				return audit
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原值", 1))}
			store := newStoreTestAdminStore(t, fake, storeTestNow())

			err := store.withTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
				return tx.appendAudit(ctx, tc.makeAudit())
			})
			if err == nil {
				t.Fatalf("appendAudit() error = nil; want 校验失败")
			}
			var coded *uerror.UError
			if !errors.As(err, &coded) || coded.GetCode() != int32(pb.ErrorCode_INTERNAL) {
				t.Errorf("校验错误码 = %v; want %d", coded, pb.ErrorCode_INTERNAL)
			}
			if fake.appends != 0 || fake.commits != 0 || fake.rollbacks != 1 {
				t.Errorf("计数 append=%d commit=%d rollback=%d; want 0,0,1",
					fake.appends, fake.commits, fake.rollbacks)
			}
			if len(fake.state.audits) != 0 {
				t.Errorf("校验失败却提交了审计数 = %d; want 0", len(fake.state.audits))
			}
			assertStoreTestCalls(t, fake.calls, []string{"begin-write", "lock", "snapshot", "rollback"})
		})
	}
}

// Test_AppendAudit_RequiresActiveTransactionAndStampsControlledTime 验证事务外调用被拒绝且缺省时间取受控时钟。
func Test_AppendAudit_RequiresActiveTransactionAndStampsControlledTime(t *testing.T) {
	t.Run("[BR-18/AC-47] 事务外调用不触发后端写入", func(t *testing.T) {
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原值", 1))}
		store := newStoreTestAdminStore(t, fake, storeTestNow())
		var captured *tenantTx

		err := store.withTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			captured = tx
			return nil
		})
		if err != nil {
			t.Fatalf("withTenantTx() error = %v", err)
		}
		appendsBefore := fake.appends
		callsBefore := len(fake.calls)

		if err := captured.appendAudit(t.Context(), storeTestAudit()); !errors.Is(err, errAuditOutsideTx) {
			t.Errorf("事务外 appendAudit() error = %v; want %v", err, errAuditOutsideTx)
		}
		var nilTx *tenantTx
		if err := nilTx.appendAudit(t.Context(), storeTestAudit()); !errors.Is(err, errAuditOutsideTx) {
			t.Errorf("nil tenantTx appendAudit() error = %v; want %v", err, errAuditOutsideTx)
		}
		if fake.appends != appendsBefore || len(fake.calls) != callsBefore {
			t.Errorf("事务外调用触发了后端写入: appends=%d calls=%v; want %d / %d 条",
				fake.appends, fake.calls, appendsBefore, callsBefore)
		}
	})

	t.Run("[BR-18/AC-47] 未提供发生时间的审计使用受控事务时间", func(t *testing.T) {
		now := storeTestNow()
		fake := &storeTestFake{state: newStoreTestState(storeTestAccount("原值", 1))}
		store := newStoreTestAdminStore(t, fake, now)
		audit := storeTestAudit()
		if audit.OccurredAt != 0 {
			t.Fatalf("测试前置 OccurredAt = %d; want 0", audit.OccurredAt)
		}

		err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
			return tx.appendAudit(ctx, audit)
		})
		if err != nil {
			t.Fatalf("withAuditedTenantTx() error = %v", err)
		}
		if got := fake.lastAudit.OccurredAt; got != now.UnixMicro() {
			t.Errorf("审计发生时间 = %d; want %d", got, now.UnixMicro())
		}
	})
}

// Test_WithTenantTx_GormAdapterUsesSQLiteInProcess 验证 GORM SQL 适配层可在进程内 SQLite 替身上工作。
func Test_WithTenantTx_GormAdapterUsesSQLiteInProcess(t *testing.T) {
	t.Run("[BR-18/AC-47] SQL 适配器在进程内替身中重读快照并把审计写入同一事务", func(t *testing.T) {
		now := storeTestNow()
		store, pool := openStoreTestSQLiteAdminStore(t, now)
		db := pool.Get("store-test").DB()
		if db == nil {
			t.Fatal("SQLite 测试库 GORM 句柄为空")
		}
		account := storeTestAccount("张三", 1)
		insertStoreTestAccount(t, db, account)
		audit := storeTestAudit()
		var seen []*pb.AdminAccountModel
		var readAt time.Time

		err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			seen = append(seen, tx.snapshot.Accounts...)
			readAt = tx.snapshot.ReadAt
			return tx.appendAudit(t.Context(), audit)
		})
		if err != nil {
			t.Fatalf("SQLite 适配器 withAuditedTenantTx() error = %v", err)
		}
		if len(seen) != 1 || seen[0].Id != _TEST_ACCOUNT_ID || seen[0].Name != "张三" || seen[0].BindingVersion != 1 {
			t.Errorf("快照账号 = %+v; want 张三且绑定版本 1", seen)
		}
		if len(seen) == 1 {
			if seen[0].CreatedAt != account.CreatedAt || seen[0].UpdatedAt != account.UpdatedAt {
				t.Errorf("快照账号时间 CreatedAt=%d UpdatedAt=%d; want %d、%d",
					seen[0].CreatedAt, seen[0].UpdatedAt, account.CreatedAt, account.UpdatedAt)
			}
			if seen[0].LastVerifiedAt != 0 {
				t.Errorf("快照账号 LastVerifiedAt=%d; want NULL 读回 0", seen[0].LastVerifiedAt)
			}
		}
		if !readAt.Equal(now) {
			t.Errorf("快照读取时间 = %v; want %v", readAt, now)
		}
		storedRow := &auditRow{}
		if err := db.Table("admin_audits").Where("id = ?", _TEST_AUDIT_ID).Take(storedRow).Error; err != nil {
			t.Fatalf("读取已提交审计失败: %v", err)
		}
		stored := storedRow.toModel()
		assertStoreTestAudit(t, stored, audit)
		if audit.OccurredAt != now.UnixMicro() {
			t.Errorf("审计发生时间 = %d; want %d", audit.OccurredAt, now.UnixMicro())
		}
		var serialized tenantSerializationRow
		if err := db.Table("admin_tenant_serializations").Where("tenant_key = ?", _TEST_TENANT).Take(&serialized).Error; err != nil {
			t.Fatalf("读取租户串行化记录失败: %v", err)
		}
		if int64(serialized.CreatedAt) != now.UnixMicro() {
			t.Errorf("租户串行化记录创建时间 = %d; want %d", int64(serialized.CreatedAt), now.UnixMicro())
		}

		// 第二次进入相同租户：串行化记录必须复用已有行。
		if err := store.withTenantTx(t.Context(), _TEST_TENANT, func(_ context.Context, _ *tenantTx) error {
			return nil
		}); err != nil {
			t.Fatalf("第二次 withTenantTx() error = %v", err)
		}
		var tenantRows int64
		if err := db.Table("admin_tenant_serializations").Where("tenant_key = ?", _TEST_TENANT).Count(&tenantRows).Error; err != nil {
			t.Fatalf("统计租户串行化记录失败: %v", err)
		}
		if tenantRows != 1 {
			t.Errorf("租户串行化记录数 = %d; want 1", tenantRows)
		}

		// 只读快照也复用同一 SQL 适配层，且不追加任何写入。
		if err := store.withTenantReadSnapshot(t.Context(), _TEST_TENANT, func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			if len(snapshot.Accounts) != 1 || snapshot.Accounts[0].Id != _TEST_ACCOUNT_ID {
				t.Errorf("只读快照账号 = %+v; want 唯一合成账号", snapshot.Accounts)
			}
			return nil
		}); err != nil {
			t.Fatalf("SQLite 适配器 withTenantReadSnapshot() error = %v", err)
		}
		var auditRows int64
		if err := db.Table("admin_audits").Where("tenant_key = ?", _TEST_TENANT).Count(&auditRows).Error; err != nil {
			t.Fatalf("统计审计记录失败: %v", err)
		}
		if auditRows != 1 {
			t.Errorf("审计记录数 = %d; want 1", auditRows)
		}
	})
}

// Test_WithTenantTx_SQLDateTimeBoundary 验证 SQL 适配边界把 UTC 微秒与 DATETIME(6) 互转并保留 NULL 与精度。
func Test_WithTenantTx_SQLDateTimeBoundary(t *testing.T) {
	t.Run("[BR-18/AC-47] DATETIME(6) 读写保留 UTC 微秒和 NULL 且拒绝整数错绑", func(t *testing.T) {
		now := storeTestNow()
		store, pool := openStoreTestSQLiteAdminStore(t, now)
		db := pool.Get("store-test").DB()
		if db == nil {
			t.Fatal("SQLite 测试库 GORM 句柄为空")
		}
		sqlDB, err := db.DB()
		if err != nil {
			t.Fatalf("获取 SQLite 原生句柄失败: %v", err)
		}

		// SQLite 的 DATETIME 声明默认是 NUMERIC 亲和；CHECK(typeof=text) 让直接绑定 int64 微秒失败，
		// 而不是被弱类型静默存成整数后掩盖 MySQL 的 DATETIME 错绑。
		if _, err := sqlDB.ExecContext(
			t.Context(),
			"INSERT INTO admin_tenant_serializations (tenant_key, created_at) VALUES (?, ?)",
			"tenant-wrong-binding",
			now.UnixMicro(),
		); err == nil {
			t.Fatal("int64 微秒直接写入 DATETIME(6) 应被 typeof=text 的 CHECK 约束拒绝")
		}

		account := storeTestAccount("张三", 1)
		insertStoreTestAccount(t, db, account)
		groupID := "cccccccccccccccccccccccccccccccc"
		roleCreated := now.Add(-3 * time.Hour).UnixMicro()
		roleUpdated := now.Add(-2 * time.Hour).UnixMicro()
		permissionCreated := now.Add(-4 * time.Hour).UnixMicro()
		memberCreated := now.Add(-5 * time.Hour).UnixMicro()
		delegateCreated := now.Add(-6 * time.Hour).UnixMicro()
		sessionFirst := now.Add(-7 * time.Hour).UnixMicro()
		sessionLast := now.Add(-2 * time.Hour).UnixMicro()
		sessionAbsolute := now.Add(7 * time.Hour).UnixMicro()
		sessionAccessExpires := now.Add(30 * time.Minute).UnixMicro()
		sessionUpdated := now.Add(-time.Hour).UnixMicro()
		stateCreated := now.Add(-8 * time.Hour).UnixMicro()
		stateUpdated := now.Add(-30 * time.Minute).UnixMicro()
		evidenceObserved := now.Add(-45 * time.Minute).UnixMicro()
		evidenceCreated := now.Add(-8 * time.Hour).UnixMicro()
		evidenceUpdated := now.Add(-45 * time.Minute).UnixMicro()

		insertStoreTestRow(t, db, "admin_role_groups", map[string]any{
			"id":                 groupID,
			"tenant_key":         _TEST_TENANT,
			"name":               "合成角色组",
			"builtin_key":        "",
			"enabled":            true,
			"permission_version": uint64(2),
			"delegation_version": uint64(3),
			"created_at":         storeTestDBTimeArg(roleCreated),
			"updated_at":         storeTestDBTimeArg(roleUpdated),
		})
		insertStoreTestRow(t, db, "admin_group_permissions", map[string]any{
			"tenant_key":    _TEST_TENANT,
			"group_id":      groupID,
			"permission_id": "view_role_permissions",
			"created_at":    storeTestDBTimeArg(permissionCreated),
		})
		insertStoreTestRow(t, db, "admin_group_members", map[string]any{
			"tenant_key": _TEST_TENANT,
			"group_id":   groupID,
			"account_id": _TEST_ACCOUNT_ID,
			"created_at": storeTestDBTimeArg(memberCreated),
		})
		insertStoreTestRow(t, db, "admin_group_delegates", map[string]any{
			"tenant_key": _TEST_TENANT,
			"group_id":   groupID,
			"account_id": _TEST_ACCOUNT_ID,
			"created_at": storeTestDBTimeArg(delegateCreated),
		})
		accessDigest := make([]byte, 32)
		accessDigest[0] = 1
		refreshDigest := make([]byte, 32)
		refreshDigest[0] = 2
		insertStoreTestRow(t, db, "admin_sessions", map[string]any{
			"session_id":                 _TEST_SESSION_ID,
			"tenant_key":                 _TEST_TENANT,
			"account_id":                 _TEST_ACCOUNT_ID,
			"first_login_at":             storeTestDBTimeArg(sessionFirst),
			"last_qualified_activity_at": storeTestDBTimeArg(sessionLast),
			"absolute_expires_at":        storeTestDBTimeArg(sessionAbsolute),
			"revoked_at":                 nil,
			"revoke_reason":              "",
			"account_generation":         uint64(1),
			"super_admin_generation":     uint64(2),
			"security_generation":        uint64(3),
			"current_access_digest":      accessDigest,
			"access_expires_at":          storeTestDBTimeArg(sessionAccessExpires),
			"current_refresh_digest":     refreshDigest,
			"refresh_rotated_at":         nil,
			"created_at":                 storeTestDBTimeArg(sessionFirst),
			"updated_at":                 storeTestDBTimeArg(sessionUpdated),
		})
		insertStoreTestRow(t, db, "admin_security_states", map[string]any{
			"tenant_key":          _TEST_TENANT,
			"security_generation": uint64(4),
			"closed_at":           nil,
			"created_at":          storeTestDBTimeArg(stateCreated),
			"updated_at":          storeTestDBTimeArg(stateUpdated),
		})
		insertStoreTestRow(t, db, "admin_security_evidence", map[string]any{
			"tenant_key":                 _TEST_TENANT,
			"subject_type":               int32(pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE),
			"subject_id":                 "instance-synthetic",
			"security_generation":        uint64(4),
			"accepts_traffic":            true,
			"rejects_old_credentials":    true,
			"can_reverify_qualification": false,
			"observed_at":                storeTestDBTimeArg(evidenceObserved),
			"created_at":                 storeTestDBTimeArg(evidenceCreated),
			"updated_at":                 storeTestDBTimeArg(evidenceUpdated),
		})

		var snapshot *AuthoritativeSnapshot
		if err := store.withTenantReadSnapshot(t.Context(), _TEST_TENANT, func(_ context.Context, got *AuthoritativeSnapshot) error {
			snapshot = got
			return nil
		}); err != nil {
			t.Fatalf("withTenantReadSnapshot() error = %v", err)
		}
		if snapshot == nil {
			t.Fatal("只读快照为空")
		}
		if len(snapshot.Accounts) != 1 {
			t.Fatalf("Accounts 数 = %d; want 1", len(snapshot.Accounts))
		}
		assertStoreTestMicros(t, "Accounts.CreatedAt", snapshot.Accounts[0].CreatedAt, account.CreatedAt)
		assertStoreTestMicros(t, "Accounts.UpdatedAt", snapshot.Accounts[0].UpdatedAt, account.UpdatedAt)
		assertStoreTestMicros(t, "Accounts.LastVerifiedAt", snapshot.Accounts[0].LastVerifiedAt, 0)
		if len(snapshot.RoleGroups) != 1 {
			t.Fatalf("RoleGroups 数 = %d; want 1", len(snapshot.RoleGroups))
		}
		assertStoreTestMicros(t, "RoleGroups.CreatedAt", snapshot.RoleGroups[0].CreatedAt, roleCreated)
		assertStoreTestMicros(t, "RoleGroups.UpdatedAt", snapshot.RoleGroups[0].UpdatedAt, roleUpdated)
		if len(snapshot.GroupPermissions) != 1 {
			t.Fatalf("GroupPermissions 数 = %d; want 1", len(snapshot.GroupPermissions))
		}
		assertStoreTestMicros(t, "GroupPermissions.CreatedAt", snapshot.GroupPermissions[0].CreatedAt, permissionCreated)
		if len(snapshot.GroupMembers) != 1 {
			t.Fatalf("GroupMembers 数 = %d; want 1", len(snapshot.GroupMembers))
		}
		assertStoreTestMicros(t, "GroupMembers.CreatedAt", snapshot.GroupMembers[0].CreatedAt, memberCreated)
		if len(snapshot.GroupDelegates) != 1 {
			t.Fatalf("GroupDelegates 数 = %d; want 1", len(snapshot.GroupDelegates))
		}
		assertStoreTestMicros(t, "GroupDelegates.CreatedAt", snapshot.GroupDelegates[0].CreatedAt, delegateCreated)
		if len(snapshot.Sessions) != 1 {
			t.Fatalf("Sessions 数 = %d; want 1", len(snapshot.Sessions))
		}
		sessionGot := snapshot.Sessions[0]
		assertStoreTestMicros(t, "Sessions.FirstLoginAt", sessionGot.FirstLoginAt, sessionFirst)
		assertStoreTestMicros(t, "Sessions.LastQualifiedActivityAt", sessionGot.LastQualifiedActivityAt, sessionLast)
		assertStoreTestMicros(t, "Sessions.AbsoluteExpiresAt", sessionGot.AbsoluteExpiresAt, sessionAbsolute)
		assertStoreTestMicros(t, "Sessions.RevokedAt", sessionGot.RevokedAt, 0)
		assertStoreTestMicros(t, "Sessions.AccessExpiresAt", sessionGot.AccessExpiresAt, sessionAccessExpires)
		assertStoreTestMicros(t, "Sessions.RefreshRotatedAt", sessionGot.RefreshRotatedAt, 0)
		assertStoreTestMicros(t, "Sessions.CreatedAt", sessionGot.CreatedAt, sessionFirst)
		assertStoreTestMicros(t, "Sessions.UpdatedAt", sessionGot.UpdatedAt, sessionUpdated)
		if string(sessionGot.CurrentAccessDigest) != string(accessDigest) ||
			string(sessionGot.CurrentRefreshDigest) != string(refreshDigest) {
			t.Error("会话摘要列未原样读出")
		}
		if len(snapshot.SecurityStates) != 1 {
			t.Fatalf("SecurityStates 数 = %d; want 1", len(snapshot.SecurityStates))
		}
		assertStoreTestMicros(t, "SecurityStates.ClosedAt", snapshot.SecurityStates[0].ClosedAt, 0)
		assertStoreTestMicros(t, "SecurityStates.CreatedAt", snapshot.SecurityStates[0].CreatedAt, stateCreated)
		assertStoreTestMicros(t, "SecurityStates.UpdatedAt", snapshot.SecurityStates[0].UpdatedAt, stateUpdated)
		if len(snapshot.SecurityEvidence) != 1 {
			t.Fatalf("SecurityEvidence 数 = %d; want 1", len(snapshot.SecurityEvidence))
		}
		assertStoreTestMicros(t, "SecurityEvidence.ObservedAt", snapshot.SecurityEvidence[0].ObservedAt, evidenceObserved)
		assertStoreTestMicros(t, "SecurityEvidence.CreatedAt", snapshot.SecurityEvidence[0].CreatedAt, evidenceCreated)
		assertStoreTestMicros(t, "SecurityEvidence.UpdatedAt", snapshot.SecurityEvidence[0].UpdatedAt, evidenceUpdated)

		if err := store.withAuditedTenantTx(t.Context(), _TEST_TENANT, func(ctx context.Context, tx *tenantTx) error {
			return tx.appendAudit(ctx, storeTestAudit())
		}); err != nil {
			t.Fatalf("withAuditedTenantTx() error = %v", err)
		}
		var occurredType, occurredText string
		if err := sqlDB.QueryRowContext(
			t.Context(),
			"SELECT typeof(occurred_at), CAST(occurred_at AS TEXT) FROM admin_audits WHERE id = ?",
			_TEST_AUDIT_ID,
		).Scan(&occurredType, &occurredText); err != nil {
			t.Fatalf("读取审计原始 DATETIME 失败: %v", err)
		}
		if occurredType != "text" || !strings.Contains(occurredText, "2026-12-16 08:30:00.123456") {
			t.Errorf("审计 occurred_at 原始存储 = type %q, text %q; want text 且含 2026-12-16 08:30:00.123456",
				occurredType, occurredText)
		}
		var tenantType, tenantText string
		if err := sqlDB.QueryRowContext(
			t.Context(),
			"SELECT typeof(created_at), CAST(created_at AS TEXT) FROM admin_tenant_serializations WHERE tenant_key = ?",
			_TEST_TENANT,
		).Scan(&tenantType, &tenantText); err != nil {
			t.Fatalf("读取租户串行化时间原始 DATETIME 失败: %v", err)
		}
		if tenantType != "text" || !strings.Contains(tenantText, "2026-12-16 08:30:00.123456") {
			t.Errorf("租户串行化 created_at 原始存储 = type %q, text %q; want text 且含 2026-12-16 08:30:00.123456",
				tenantType, tenantText)
		}
		storedAudit := &auditRow{}
		if err := db.Table("admin_audits").Where("id = ?", _TEST_AUDIT_ID).Take(storedAudit).Error; err != nil {
			t.Fatalf("通过 dbTime 读回审计失败: %v", err)
		}
		assertStoreTestMicros(t, "auditRow.OccurredAt", int64(storedAudit.OccurredAt), now.UnixMicro())
	})

	t.Run("[BR-18/AC-47] dbTime 解析 time.Time、MySQL 与 SQLite DATETIME 文本并拒绝整数", func(t *testing.T) {
		expected := storeTestNow().UnixMicro()
		cases := []struct {
			name    string
			src     any
			want    dbTime
			wantErr bool
		}{
			{name: "[BR-18/AC-47] time.Time 输入", src: storeTestNow(), want: dbTime(expected)},
			{name: "[BR-18/AC-47] MySQL 无时区文本字节", src: []byte("2026-12-16 08:30:00.123456"), want: dbTime(expected)},
			{name: "[BR-18/AC-47] SQLite 带时区文本", src: "2026-12-16 08:30:00.123456 +0000 UTC", want: dbTime(expected)},
			{name: "[BR-18/AC-47] SQL NULL", src: nil, want: 0},
			{name: "[BR-18/AC-47] 整数微秒错绑", src: expected, wantErr: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var got dbTime
				err := got.Scan(tc.src)
				if tc.wantErr {
					if err == nil {
						t.Fatalf("dbTime.Scan(%T) error = nil; want 拒绝整数错绑", tc.src)
					}
					return
				}
				if err != nil {
					t.Fatalf("dbTime.Scan(%T) error = %v", tc.src, err)
				}
				if got != tc.want {
					t.Errorf("dbTime.Scan(%T) = %d; want %d", tc.src, got, tc.want)
				}
			})
		}
		value, err := dbTime(expected).Value()
		if err != nil {
			t.Fatalf("dbTime.Value() error = %v", err)
		}
		asTime, ok := value.(time.Time)
		if !ok || !asTime.Equal(time.UnixMicro(expected).UTC()) || asTime.Location() != time.UTC {
			t.Errorf("dbTime.Value() = %#v (%T); want UTC time.Time %v", value, value, time.UnixMicro(expected).UTC())
		}
		nilValue, err := dbTime(0).Value()
		if err != nil || nilValue != nil {
			t.Errorf("dbTime(0).Value() = %#v, %v; want nil, nil", nilValue, err)
		}
		if _, err := dbTime(-1).Value(); err == nil {
			t.Error("dbTime(-1).Value() error = nil; want 拒绝负数")
		}
	})
}

func openStoreTestSQLiteAdminStore(t *testing.T, now time.Time) (*adminStore, *database.DBPool) {
	t.Helper()
	pool := database.NewDBPool(sqliteadapter.New)
	if err := pool.Init(t.Context(), &database.Config{DbName: "store-test", DSN: "unused"}); err != nil {
		t.Fatalf("初始化 SQLite 测试库失败: %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("关闭 SQLite 测试库失败: %v", err)
		}
	})
	client := pool.Get("store-test")
	if client == nil || client.DB() == nil {
		t.Fatal("SQLite 测试库客户端未就绪")
	}
	for _, statement := range storeTestSQLiteTables() {
		if err := client.DB().Exec(statement).Error; err != nil {
			t.Fatalf("创建 SQLite 测试表失败: %v\n%s", err, statement)
		}
	}
	store, err := newGormAdminStore(client.DB(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("newGormAdminStore() error = %v", err)
	}
	return store, pool
}

// assertStoreTestMicros 断言 protobuf 模型里的 UTC Unix 微秒值，并输出 got/want。
func assertStoreTestMicros(t *testing.T, name string, got, want int64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d; want %d", name, got, want)
	}
}

// storeTestDBTimeArg 用 UTC time.Time 或 NULL 写夹具，不把微秒整数直接绑定到 DATETIME 列。
func storeTestDBTimeArg(micros int64) any {
	if micros == 0 {
		return nil
	}
	return time.UnixMicro(micros).UTC()
}

// insertStoreTestRow 以固定列序执行测试夹具 INSERT，允许夹具显式提供 time.Time 或 NULL。
func insertStoreTestRow(t *testing.T, db *gorm.DB, table string, values map[string]any) {
	t.Helper()
	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	placeholders := make([]string, len(columns))
	args := make([]any, len(columns))
	for index, column := range columns {
		placeholders[index] = "?"
		args[index] = values[column]
	}
	statement := "INSERT INTO " + table + " (" + strings.Join(columns, ", ") + ") VALUES (" +
		strings.Join(placeholders, ", ") + ")"
	if err := db.WithContext(t.Context()).Exec(statement, args...).Error; err != nil {
		t.Fatalf("写入 %s 夹具失败: %v", table, err)
	}
}

// insertStoreTestAccount 把 protobuf 账号夹具的时间字段按 DATETIME(6) 绑定参数写入 SQLite。
func insertStoreTestAccount(t *testing.T, db *gorm.DB, account *pb.AdminAccountModel) {
	t.Helper()
	insertStoreTestRow(t, db, "admin_accounts", map[string]any{
		"id":                     account.Id,
		"tenant_key":             account.TenantKey,
		"union_id":               account.UnionId,
		"name":                   account.Name,
		"avatar_url":             account.AvatarUrl,
		"department":             account.Department,
		"job_title":              account.JobTitle,
		"manually_disabled":      account.ManuallyDisabled,
		"qualification_state":    int32(account.QualificationState),
		"super_admin_state":      int32(account.SuperAdminState),
		"last_verified_at":       storeTestDBTimeArg(account.LastVerifiedAt),
		"evidence_version":       account.EvidenceVersion,
		"account_generation":     account.AccountGeneration,
		"super_admin_generation": account.SuperAdminGeneration,
		"binding_version":        account.BindingVersion,
		"created_at":             storeTestDBTimeArg(account.CreatedAt),
		"updated_at":             storeTestDBTimeArg(account.UpdatedAt),
	})
}

// storeTestSQLiteTables 为 SQL 适配层提供与迁移时间列同名的 DATETIME(6) 严格表结构。
// CHECK(typeof=text) 拒绝 SQLite 弱类型下的微秒整数错绑；它不验证 MySQL 的行锁或隔离级别。
func storeTestSQLiteTables() []string {
	return []string{
		`CREATE TABLE admin_tenant_serializations (
			tenant_key VARCHAR(128) NOT NULL PRIMARY KEY,
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text')
		)`,
		`CREATE TABLE admin_accounts (
			id CHAR(32) NOT NULL PRIMARY KEY,
			tenant_key VARCHAR(128) NOT NULL,
			union_id VARCHAR(128) NOT NULL,
			name VARCHAR(255) NOT NULL DEFAULT '',
			avatar_url VARCHAR(1024) NOT NULL DEFAULT '',
			department VARCHAR(255) NOT NULL DEFAULT '',
			job_title VARCHAR(255) NOT NULL DEFAULT '',
			manually_disabled TINYINT(1) NOT NULL DEFAULT 0,
			qualification_state TINYINT UNSIGNED NOT NULL DEFAULT 0,
			super_admin_state TINYINT UNSIGNED NOT NULL DEFAULT 0,
			last_verified_at DATETIME(6) NULL CHECK (last_verified_at IS NULL OR typeof(last_verified_at) = 'text'),
			evidence_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
			account_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
			super_admin_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
			binding_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			updated_at DATETIME(6) NOT NULL CHECK (typeof(updated_at) = 'text')
		)`,
		`CREATE TABLE admin_audits (
			id CHAR(32) NOT NULL PRIMARY KEY,
			tenant_key VARCHAR(128) NOT NULL,
			source VARCHAR(64) NOT NULL,
			actor_type VARCHAR(32) NOT NULL,
			actor_id VARCHAR(128) NOT NULL,
			action VARCHAR(64) NOT NULL,
			target_type VARCHAR(64) NOT NULL,
			target_id VARCHAR(128) NOT NULL,
			before_snapshot LONGTEXT NULL,
			after_snapshot LONGTEXT NULL,
			occurred_at DATETIME(6) NOT NULL CHECK (typeof(occurred_at) = 'text'),
			trace_id VARCHAR(128) NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE admin_role_groups (
			id CHAR(32) NOT NULL PRIMARY KEY,
			tenant_key VARCHAR(128) NOT NULL,
			name VARCHAR(255) NOT NULL DEFAULT '',
			builtin_key VARCHAR(64) NULL,
			enabled TINYINT(1) NOT NULL DEFAULT 0,
			permission_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
			delegation_version BIGINT UNSIGNED NOT NULL DEFAULT 1,
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			updated_at DATETIME(6) NOT NULL CHECK (typeof(updated_at) = 'text')
		)`,
		`CREATE TABLE admin_group_permissions (
			tenant_key VARCHAR(128) NOT NULL,
			group_id CHAR(32) NOT NULL,
			permission_id VARCHAR(64) NOT NULL,
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			PRIMARY KEY (tenant_key, group_id, permission_id)
		)`,
		`CREATE TABLE admin_group_members (
			tenant_key VARCHAR(128) NOT NULL,
			group_id CHAR(32) NOT NULL,
			account_id CHAR(32) NOT NULL,
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			PRIMARY KEY (tenant_key, group_id, account_id)
		)`,
		`CREATE TABLE admin_group_delegates (
			tenant_key VARCHAR(128) NOT NULL,
			group_id CHAR(32) NOT NULL,
			account_id CHAR(32) NOT NULL,
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			PRIMARY KEY (tenant_key, group_id, account_id)
		)`,
		`CREATE TABLE admin_sessions (
			session_id CHAR(32) NOT NULL PRIMARY KEY,
			tenant_key VARCHAR(128) NOT NULL,
			account_id CHAR(32) NOT NULL,
			first_login_at DATETIME(6) NOT NULL CHECK (typeof(first_login_at) = 'text'),
			last_qualified_activity_at DATETIME(6) NOT NULL CHECK (typeof(last_qualified_activity_at) = 'text'),
			absolute_expires_at DATETIME(6) NOT NULL CHECK (typeof(absolute_expires_at) = 'text'),
			revoked_at DATETIME(6) NULL CHECK (revoked_at IS NULL OR typeof(revoked_at) = 'text'),
			revoke_reason VARCHAR(64) NOT NULL DEFAULT '',
			account_generation BIGINT UNSIGNED NOT NULL,
			super_admin_generation BIGINT UNSIGNED NOT NULL,
			security_generation BIGINT UNSIGNED NOT NULL,
			current_access_digest BINARY(32) NOT NULL,
			access_expires_at DATETIME(6) NOT NULL CHECK (typeof(access_expires_at) = 'text'),
			current_refresh_digest BINARY(32) NOT NULL,
			refresh_rotated_at DATETIME(6) NULL CHECK (refresh_rotated_at IS NULL OR typeof(refresh_rotated_at) = 'text'),
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			updated_at DATETIME(6) NOT NULL CHECK (typeof(updated_at) = 'text')
		)`,
		`CREATE TABLE admin_security_states (
			tenant_key VARCHAR(128) NOT NULL PRIMARY KEY,
			security_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
			closed_at DATETIME(6) NULL CHECK (closed_at IS NULL OR typeof(closed_at) = 'text'),
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			updated_at DATETIME(6) NOT NULL CHECK (typeof(updated_at) = 'text')
		)`,
		`CREATE TABLE admin_security_evidence (
			tenant_key VARCHAR(128) NOT NULL,
			subject_type TINYINT UNSIGNED NOT NULL DEFAULT 0,
			subject_id VARCHAR(128) NOT NULL,
			security_generation BIGINT UNSIGNED NOT NULL DEFAULT 0,
			accepts_traffic TINYINT(1) NOT NULL DEFAULT 0,
			rejects_old_credentials TINYINT(1) NOT NULL DEFAULT 0,
			can_reverify_qualification TINYINT(1) NOT NULL DEFAULT 0,
			observed_at DATETIME(6) NOT NULL CHECK (typeof(observed_at) = 'text'),
			created_at DATETIME(6) NOT NULL CHECK (typeof(created_at) = 'text'),
			updated_at DATETIME(6) NOT NULL CHECK (typeof(updated_at) = 'text'),
			PRIMARY KEY (tenant_key, subject_type, subject_id)
		)`,
	}
}

// Benchmark_WithTenantTx 记录一次完整租户事务边界在进程内替身上的本地开销。
func Benchmark_WithTenantTx(b *testing.B) {
	now := storeTestNow()
	fake := &storeTestFake{state: newStoreTestState(storeTestAccount("基准", 1)), quiet: true}
	store, err := newAdminStore(fake, func() time.Time { return now })
	if err != nil {
		b.Fatalf("newAdminStore() error = %v", err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.Logf("进程内事务替身；环境 %s %s/%s；本基准只测替身路径，不外推为 MySQL 行锁或生产容量",
		runtime.Version(), runtime.GOOS, runtime.GOARCH)

	// 预热一次后重置计时，循环体只包含一次完整 withTenantTx 边界。
	if err := store.withTenantTx(ctx, _TEST_TENANT, func(_ context.Context, _ *tenantTx) error {
		return nil
	}); err != nil {
		b.Fatalf("预热 withTenantTx() error = %v", err)
	}
	b.ResetTimer()
	b.ReportMetric(float64(runtime.GOMAXPROCS(0)), "gomaxprocs")
	b.ReportMetric(float64(runtime.NumCPU()), "cpus")
	var lastErr error
	for i := 0; i < b.N; i++ {
		lastErr = store.withTenantTx(ctx, _TEST_TENANT, func(_ context.Context, tx *tenantTx) error {
			if tx.snapshot == nil || tx.snapshot.TenantKey != _TEST_TENANT {
				return errStoreTestUnexpectedSnapshotState
			}
			return nil
		})
	}
	b.StopTimer()
	runtime.KeepAlive(lastErr)
	if lastErr != nil {
		b.Fatalf("withTenantTx() error = %v", lastErr)
	}
}
