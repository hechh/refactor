package admin

// 本文件覆盖 admin 模块授权只读入口：账号、角色组、历史审计分页与本人资料/权限。
// 测试只替换事务与时钟等外部依赖，保留真实会话校验、权限计算和成功活动记账入口。

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// queryTestFake 复用写入测试的事务替身与已提交状态，并让只读事务额外提供查询测试需要的原语。
type queryTestFake struct {
	*mutationTestFake
}

// BeginTenantTransaction 在既有暂存事务外包装查询测试需要的账本与审计读取原语。
func (f *queryTestFake) BeginTenantTransaction(
	ctx context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	tx, err := f.mutationTestFake.BeginTenantTransaction(ctx, readOnly)
	if err != nil {
		return nil, err
	}
	base, ok := tx.(*mutationTestTx)
	if !ok {
		return nil, errors.New("测试替身：未知的暂存事务类型")
	}
	return &queryTestTx{mutationTestTx: base}, nil
}

// queryTestTx 扩展现有暂存事务：活动记账只读取会话，历史审计按租户读取已提交审计。
type queryTestTx struct {
	*mutationTestTx
}

var (
	_ ITenantTransaction = (*queryTestTx)(nil)
	_ ISessionLedger     = (*queryTestTx)(nil)
	_ IAuditReader       = (*queryTestTx)(nil)
)

var errQueryTestLedgerUnused = errors.New("测试替身：查询用例不调用该会话账本写原语")

// UpdateSession 更新暂存会话并记录事件，用于观察活动记账是否真正写入。
func (t *queryTestTx) UpdateSession(_ context.Context, session *pb.AdminSessionModel) error {
	if session == nil || session.TenantKey != mutationTestTenant {
		return errors.New("测试替身：活动记账会话为空或租户不匹配")
	}
	t.owner.record("update-session")
	t.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	return nil
}

// ListTenantAudits 返回本租户暂存的全部历史审计副本；顺序由被测查询入口自行排序。
func (t *queryTestTx) ListTenantAudits(
	_ context.Context,
	tenantKey string,
) ([]*pb.AdminAuditModel, error) {
	t.owner.record("list-audits")
	audits := make([]*pb.AdminAuditModel, 0, len(t.state.audits))
	for _, audit := range t.state.audits {
		if audit != nil && audit.TenantKey == tenantKey {
			audits = append(audits, proto.Clone(audit).(*pb.AdminAuditModel))
		}
	}
	return audits, nil
}

// FindLoginConsumption 是查询测试不使用的登录消费读原语，固定返回未使用错误。
func (t *queryTestTx) FindLoginConsumption(
	context.Context, string, string,
) (*pb.AdminLoginConsumptionModel, error) {
	return nil, errQueryTestLedgerUnused
}

// InsertLoginConsumption 是查询测试不使用的登录消费写原语，固定返回未使用错误。
func (t *queryTestTx) InsertLoginConsumption(context.Context, *pb.AdminLoginConsumptionModel) error {
	return errQueryTestLedgerUnused
}

// InsertSession 是查询测试不使用的会话写原语，固定返回未使用错误。
func (t *queryTestTx) InsertSession(context.Context, *pb.AdminSessionModel) error {
	return errQueryTestLedgerUnused
}

// FindRefreshHistory 是查询测试不使用的刷新历史读原语，固定返回未使用错误。
func (t *queryTestTx) FindRefreshHistory(
	context.Context, string, []byte,
) (*pb.AdminRefreshHistoryModel, error) {
	return nil, errQueryTestLedgerUnused
}

// InsertRefreshHistory 是查询测试不使用的刷新历史写原语，固定返回未使用错误。
func (t *queryTestTx) InsertRefreshHistory(context.Context, *pb.AdminRefreshHistoryModel) error {
	return errQueryTestLedgerUnused
}

// RefreshAttemptUsed 是查询测试不使用的刷新尝试读原语，固定返回未使用错误。
func (t *queryTestTx) RefreshAttemptUsed(context.Context, string, string, string) (bool, error) {
	return false, errQueryTestLedgerUnused
}

// FindRefreshRetry 是查询测试不使用的刷新重试读原语，固定返回未使用错误。
func (t *queryTestTx) FindRefreshRetry(
	context.Context, string, string, string,
) (*pb.AdminRefreshRetryModel, error) {
	return nil, errQueryTestLedgerUnused
}

// InsertRefreshRetry 是查询测试不使用的刷新重试写原语，固定返回未使用错误。
func (t *queryTestTx) InsertRefreshRetry(context.Context, *pb.AdminRefreshRetryModel) error {
	return errQueryTestLedgerUnused
}

// DeleteExpiredRefreshRetries 是查询测试不使用的过期重试清理原语，固定返回未使用错误。
func (t *queryTestTx) DeleteExpiredRefreshRetries(
	context.Context, string, string, int64,
) error {
	return errQueryTestLedgerUnused
}

// queryTestEnv 在写入测试夹具之上提供共享提交状态的查询服务与真实活动记账会话服务。
type queryTestEnv struct {
	*mutationTestEnv
	queryStore *adminStore     // 以查询测试事务包装器构造的权威事务入口
	queries    *QueryService   // 被测授权只读入口
	activity   *SessionService // 与查询共用同一事务入口的真实活动记账服务
}

func newQueryTestEnv(t *testing.T) *queryTestEnv {
	t.Helper()
	base := newMutationTestEnv(t)
	fake := &queryTestFake{mutationTestFake: base.fake}
	store, err := newAdminStore(fake, base.clock.Now)
	if err != nil {
		t.Fatalf("newAdminStore() error = %v", err)
	}
	activity, err := newSessionService(store, sessionServiceDependencies{
		TenantKey:     mutationTestTenant,
		Qualification: mutationTestQualificationStub{},
		Protector:     mutationTestProtectorStub{},
		Alerts:        mutationTestAlertsStub{},
	})
	if err != nil {
		t.Fatalf("newSessionService() error = %v", err)
	}
	queries, err := newQueryService(store, mutationTestTenant, activity)
	if err != nil {
		t.Fatalf("newQueryService() error = %v", err)
	}
	return &queryTestEnv{
		mutationTestEnv: base,
		queryStore:      store,
		queries:         queries,
		activity:        activity,
	}
}

// queryCaller 通过真实会话入口取得最小身份，再按给定用途构造只读查询调用者。
func (e *queryTestEnv) queryCaller(
	t *testing.T,
	token string,
	purpose ActivityPurpose,
) QueryCaller {
	t.Helper()
	session, err := e.sessionSvc.Authenticate(context.Background(), token, e.fence)
	if err != nil {
		t.Fatalf("SessionService.Authenticate() error = %v", err)
	}
	return QueryCaller{Session: session, Fence: e.fence, Purpose: purpose}
}

// queryTestSessionFor 返回指定账号唯一的已提交会话，用于观察活动记账与拒绝时的不变量。
func queryTestSessionFor(
	t *testing.T,
	state *mutationTestState,
	accountID string,
) *pb.AdminSessionModel {
	t.Helper()
	var found *pb.AdminSessionModel
	for _, session := range state.sessions {
		if session.AccountId != accountID {
			continue
		}
		if found != nil {
			t.Fatalf("账号 %s 存在多条会话，无法唯一观察活动记账", accountID)
		}
		found = session
	}
	if found == nil {
		t.Fatalf("账号 %s 的会话不存在", accountID)
	}
	return found
}

// queryTestAssertSessionUnchanged 断言拒绝的查询没有推进活跃时间或滑动窗口，也没有改变吊销状态。
func queryTestAssertSessionUnchanged(
	t *testing.T,
	before, after *pb.AdminSessionModel,
) {
	t.Helper()
	if after.LastQualifiedActivityAt != before.LastQualifiedActivityAt {
		t.Errorf("LastQualifiedActivityAt = %d; want %d",
			after.LastQualifiedActivityAt, before.LastQualifiedActivityAt)
	}
	if after.AccessExpiresAt != before.AccessExpiresAt {
		t.Errorf("AccessExpiresAt = %d; want %d", after.AccessExpiresAt, before.AccessExpiresAt)
	}
	if after.RevokedAt != before.RevokedAt {
		t.Errorf("RevokedAt = %d; want %d", after.RevokedAt, before.RevokedAt)
	}
}

// queryTestRequireCode 断言错误是带指定业务码的 UError，保留 got/want 供失败定位。
func queryTestRequireCode(t *testing.T, err error, want pb.ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil; want *uerror.UError code %v", want)
	}
	var target *uerror.UError
	if !errors.As(err, &target) {
		t.Fatalf("error = %v (%T); want *uerror.UError code %v", err, err, want)
	}
	if got := pb.ErrorCode(target.GetCode()); got != want {
		t.Fatalf("error code = %v; want %v; err = %v", got, want, err)
	}
}

// queryTestAuditModel 构造默认租户的历史审计夹具；发生时间以微秒保存、对外换算为秒。
func queryTestAuditModel(
	id int,
	at time.Time,
	targetID, before, after string,
) *pb.AdminAuditModel {
	return &pb.AdminAuditModel{
		Id:             mutationTestID(id),
		TenantKey:      mutationTestTenant,
		Source:         "admin_management",
		ActorType:      "account",
		ActorId:        mutationTestOperatorID,
		Action:         "admin.role_group.deleted",
		TargetType:     "role_group",
		TargetId:       targetID,
		BeforeSnapshot: before,
		AfterSnapshot:  after,
		OccurredAt:     at.UnixMicro(),
		TraceId:        fmt.Sprintf("trace-query-%d", id),
	}
}

// queryTestAllPermissionsSorted 返回七项权限按字典序升序的副本。
func queryTestAllPermissionsSorted() []Permission {
	permissions := mutationTestAllPermissions()
	slices.Sort(permissions)
	return permissions
}

// queryTestActivityRecorder 是可观察调用的活动记账端口替身，可注入失败并记录调用参数。
type queryTestActivityRecorder struct {
	calls int             // 收到的 RecordActivity 调用次数
	last  ActivityRequest // 最近一次调用参数
	err   error           // 非空时让活动记账返回该错误
}

// RecordActivity 记录调用参数并返回注入的错误。
func (r *queryTestActivityRecorder) RecordActivity(
	_ context.Context, request ActivityRequest,
) (ActivityResult, error) {
	r.calls++
	r.last = request
	return ActivityResult{}, r.err
}

var _ IQueryActivityRecorder = (*queryTestActivityRecorder)(nil)

// Test_QueryAccounts_PaginationStableOrder 验证账号列表的稳定排序、默认分页与越界空页。
func Test_QueryAccounts_PaginationStableOrder(t *testing.T) {
	t.Run("[BR-12/AC-49] 同创建时间按账号 ID 降序稳定分页并覆盖首/末/越界页", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		cases := []struct {
			name     string
			page     PageRequest
			wantIDs  []string
			wantPage int
			wantSize int
		}{
			{
				name:     "首页",
				page:     PageRequest{Page: 1, PageSize: 2},
				wantIDs:  []string{mutationTestID(7), mutationTestID(6)},
				wantPage: 1,
				wantSize: 2,
			},
			{
				name:     "第二页",
				page:     PageRequest{Page: 2, PageSize: 2},
				wantIDs:  []string{mutationTestID(5), mutationTestID(4)},
				wantPage: 2,
				wantSize: 2,
			},
			{
				name:     "末页部分",
				page:     PageRequest{Page: 4, PageSize: 2},
				wantIDs:  []string{mutationTestID(1)},
				wantPage: 4,
				wantSize: 2,
			},
			{
				name:     "越界页为空",
				page:     PageRequest{Page: 5, PageSize: 2},
				wantIDs:  []string{},
				wantPage: 5,
				wantSize: 2,
			},
			{
				name: "缺省参数取第 1 页 20 条",
				page: PageRequest{},
				wantIDs: []string{
					mutationTestID(7), mutationTestID(6), mutationTestID(5), mutationTestID(4),
					mutationTestID(3), mutationTestID(2), mutationTestID(1),
				},
				wantPage: 1,
				wantSize: 20,
			},
			{
				name:     "缺省 page_size 仍按页码切片",
				page:     PageRequest{Page: 2},
				wantIDs:  []string{},
				wantPage: 2,
				wantSize: 20,
			},
		}
		for _, tc := range cases {
			t.Run("[BR-12/AC-49] "+tc.name, func(t *testing.T) {
				got, err := env.queries.QueryAccounts(t.Context(), caller, tc.page)
				if err != nil {
					t.Fatalf("QueryAccounts() error = %v", err)
				}
				if got.Total != 7 {
					t.Errorf("Total = %d; want 7", got.Total)
				}
				if got.Page != tc.wantPage || got.PageSize != tc.wantSize {
					t.Errorf("页信息 = page %d/size %d; want page %d/size %d",
						got.Page, got.PageSize, tc.wantPage, tc.wantSize)
				}
				gotIDs := make([]string, 0, len(got.Items))
				for _, item := range got.Items {
					gotIDs = append(gotIDs, item.AccountID)
				}
				if !slices.Equal(gotIDs, tc.wantIDs) {
					t.Errorf("账号顺序 = %v; want %v", gotIDs, tc.wantIDs)
				}
				if tc.wantIDs != nil && len(tc.wantIDs) == 0 && got.Items == nil {
					t.Error("Items = nil; want 空切片")
				}
			})
		}
	})

	t.Run("[BR-12/AC-49] created_at 为主排序键且 ID 仅在相同时作次级键", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		env.setAccountField(mutationTestID(1), func(account *pb.AdminAccountModel) {
			account.CreatedAt = now.Add(-time.Hour).UnixMicro()
		})
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.CreatedAt = now.Add(-2 * time.Hour).UnixMicro()
		})
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 100})
		if err != nil {
			t.Fatalf("QueryAccounts() error = %v", err)
		}
		wantIDs := []string{
			mutationTestID(1), mutationTestID(2), mutationTestID(7), mutationTestID(6),
			mutationTestID(5), mutationTestID(4), mutationTestID(3),
		}
		gotIDs := make([]string, 0, len(got.Items))
		for _, item := range got.Items {
			gotIDs = append(gotIDs, item.AccountID)
		}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Errorf("账号顺序 = %v; want %v", gotIDs, wantIDs)
		}
	})

	t.Run("[BR-12/AC-49] 列表视图只暴露契约字段并正确换算秒与布尔值", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("QueryAccounts() error = %v", err)
		}
		byID := make(map[string]AccountView, len(got.Items))
		for _, item := range got.Items {
			byID[item.AccountID] = item
		}
		verifiedAt := mutationTestNow().Add(-time.Minute).Unix()
		createdAt := mutationTestNow().Add(-24 * time.Hour).Unix()
		wantAccount7 := AccountView{
			AccountID:        mutationTestID(7),
			UnionID:          "union-mutation-7",
			Name:             "员工-7",
			AvatarURL:        "",
			Department:       "",
			JobTitle:         "",
			ManuallyDisabled: false,
			SuperAdmin:       false,
			BindingVersion:   1,
			LastVerifiedAt:   verifiedAt,
			CreatedAt:        createdAt,
			UpdatedAt:        verifiedAt,
		}
		if gotView, ok := byID[mutationTestID(7)]; !ok || gotView != wantAccount7 {
			t.Errorf("账号 7 视图 = %+v (存在=%v); want %+v", gotView, ok, wantAccount7)
		}
		if !byID[mutationTestID(2)].SuperAdmin {
			t.Error("账号 2 的 super_admin = false; want true（已确认有效超管）")
		}
		if !byID[mutationTestID(5)].ManuallyDisabled {
			t.Error("账号 5 的 manually_disabled = false; want true")
		}
	})
}

// Test_QueryAccounts_PaginationValidation 验证账号分页拒绝负页码、负页大小与超过上限的页大小。
func Test_QueryAccounts_PaginationValidation(t *testing.T) {
	cases := []struct {
		name string
		page PageRequest
	}{
		{name: "[BR-12/AC-49] page 为负数被拒绝", page: PageRequest{Page: -1, PageSize: 20}},
		{name: "[BR-12/AC-49] page_size 为负数被拒绝", page: PageRequest{Page: 1, PageSize: -1}},
		{name: "[BR-12/AC-49] page_size 超过 100 被拒绝", page: PageRequest{Page: 1, PageSize: 101}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newQueryTestEnv(t)
			caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
			before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
			got, err := env.queries.QueryAccounts(t.Context(), caller, tc.page)
			queryTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
			if got.Total != 0 || got.Page != 0 || got.PageSize != 0 || len(got.Items) != 0 {
				t.Errorf("非法分页仍返回条目或页信息: %+v", got)
			}
			after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
			queryTestAssertSessionUnchanged(t, before, after)
		})
	}
}

// Test_QueryAccounts_PermissionScope 验证账号查询只看查看账号权限，并遵守超管资格暂停规则。
func Test_QueryAccounts_PermissionScope(t *testing.T) {
	t.Run("[BR-12/AC-49] 仅有查看角色权限时拒绝查询账号且不返回条目、不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("未授权查询返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-02/AC-01] 无任何权限的有效账号查询账号列表返回 403 且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		token := mutationTestToken(0x66)
		env.seedSession(mutationTestID(4), token)
		caller := env.queryCaller(t, token, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestID(4))
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("无权限查询返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestID(4))
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-12/AC-49] 只有查看账号权限即可查询，不要求其余六项", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestTargetTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("QueryAccounts() error = %v", err)
		}
		if got.Total != 7 || len(got.Items) != 7 {
			t.Errorf("授权查询结果 = total %d/items %d; want total 7/items 7", got.Total, len(got.Items))
		}
	})

	t.Run("[BR-08/AC-18] 超管资格暂不可核验时内置组不赋予查看账号权限", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
		})
		caller := env.queryCaller(t, mutationTestSuperTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestID(2))
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("资格暂停时返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestID(2))
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-08/AC-19] 重新确认超管资格后原会话恢复内置组查看权限", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
		})
		caller := env.queryCaller(t, mutationTestSuperTok, ActivityPurposeBackground)
		if _, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20}); err == nil {
			t.Fatal("资格暂停时 QueryAccounts() error = nil; want FORBIDDEN")
		}
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		})
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("资格恢复后 QueryAccounts() error = %v", err)
		}
		if got.Total != 7 {
			t.Errorf("资格恢复后 Total = %d; want 7", got.Total)
		}
	})
}

// Test_QueryAccounts_QualificationBoundary 验证在职确认恰满 15 分钟时拒绝且不破坏会话。
func Test_QueryAccounts_QualificationBoundary(t *testing.T) {
	t.Run("[BR-07/AC-16] 在职确认恰满 15 分钟时拒绝读取且不销毁会话、不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		env.setAccountField(mutationTestOperatorID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = now.Add(-_SESSION_QUALIFICATION_FRESHNESS).UnixMicro()
		})
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("资格满界时返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
		if after.RevokedAt != 0 {
			t.Errorf("RevokedAt = %d; want 0（满界只暂拒，不吊销）", after.RevokedAt)
		}
		account := env.current().accounts[mutationTestOperatorID]
		if account.ManuallyDisabled ||
			account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			t.Errorf("满界时账号被改写: manually_disabled=%v qualification=%v",
				account.ManuallyDisabled, account.QualificationState)
		}
		if len(env.current().audits) != 0 {
			t.Errorf("满界拒绝写入审计 %d 条; want 0", len(env.current().audits))
		}
	})

	t.Run("[BR-07/AC-17] 资格恢复后同一有效会话可继续读取并正常记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		env.setAccountField(mutationTestOperatorID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = now.Add(-_SESSION_QUALIFICATION_FRESHNESS).UnixMicro()
		})
		_, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		env.setAccountField(mutationTestOperatorID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = now.Add(-time.Minute).UnixMicro()
		})
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("资格恢复后 QueryAccounts() error = %v", err)
		}
		if got.Total != 7 {
			t.Errorf("资格恢复后 Total = %d; want 7", got.Total)
		}
		session := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		if session.RevokedAt != 0 {
			t.Errorf("RevokedAt = %d; want 0", session.RevokedAt)
		}
		if session.LastQualifiedActivityAt != now.UnixMicro() {
			t.Errorf("LastQualifiedActivityAt = %d; want %d",
				session.LastQualifiedActivityAt, now.UnixMicro())
		}
		if session.AccessExpiresAt != now.Add(_SESSION_ACCESS_WINDOW).UnixMicro() {
			t.Errorf("AccessExpiresAt = %d; want %d",
				session.AccessExpiresAt, now.Add(_SESSION_ACCESS_WINDOW).UnixMicro())
		}
	})
}

// Test_QueryAccounts_AccessExpiryDoesNotRenew 验证 Access 窗口过期的读取不续期也不返回数据。
func Test_QueryAccounts_AccessExpiryDoesNotRenew(t *testing.T) {
	t.Run("[BR-09/AC-23] Access 窗口过期时返回 TOKEN_EXPIRED 且不返回条目、不续期", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		expiredAt := now.Add(-time.Second).UnixMicro()
		env.updateState(func(state *mutationTestState) {
			for _, session := range state.sessions {
				if session.AccountId == mutationTestOperatorID {
					session.AccessExpiresAt = expiredAt
				}
			}
		})
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_TOKEN_EXPIRED)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("Access 过期时返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
		if after.AccessExpiresAt != expiredAt {
			t.Errorf("AccessExpiresAt = %d; want %d（拒绝不得续期）", after.AccessExpiresAt, expiredAt)
		}
	})
}

// Test_QueryAccounts_SecurityFence 验证缺失或失效的安全栅栏拒绝读取且不记账。
func Test_QueryAccounts_SecurityFence(t *testing.T) {
	t.Run("[BR-19/AC-50] 无可信安全栅栏时拒绝且不返回条目、不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		caller.Fence = nil
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("无栅栏时返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-19/AC-50] 安全代次变化后旧栅栏被拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		env.updateState(func(state *mutationTestState) {
			state.securityStates[mutationTestTenant] = &pb.AdminSecurityStateModel{
				TenantKey:          mutationTestTenant,
				SecurityGeneration: 1,
				ClosedAt:           0,
				CreatedAt:          now.UnixMicro(),
				UpdatedAt:          now.UnixMicro(),
			}
		})
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("旧栅栏被拒绝却返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})
}

// Test_QueryAccounts_ActivityRecording 验证活动记账仅在成功 interactive 查询后生效。
func Test_QueryAccounts_ActivityRecording(t *testing.T) {
	t.Run("[BR-09/AC-26] 成功 interactive 查询推进活跃时间，background 与 refresh 不推进", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		interactive := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		if _, err := env.queries.QueryAccounts(t.Context(), interactive, PageRequest{Page: 1, PageSize: 20}); err != nil {
			t.Fatalf("interactive QueryAccounts() error = %v", err)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		if after.LastQualifiedActivityAt != now.UnixMicro() {
			t.Errorf("LastQualifiedActivityAt = %d; want %d", after.LastQualifiedActivityAt, now.UnixMicro())
		}
		if after.AccessExpiresAt != now.Add(_SESSION_ACCESS_WINDOW).UnixMicro() {
			t.Errorf("AccessExpiresAt = %d; want %d",
				after.AccessExpiresAt, now.Add(_SESSION_ACCESS_WINDOW).UnixMicro())
		}
		if before.LastQualifiedActivityAt == after.LastQualifiedActivityAt {
			t.Error("成功 interactive 查询没有推进 LastQualifiedActivityAt")
		}

		env.clock.Advance(2 * time.Minute)
		recorded := after
		for _, purpose := range []ActivityPurpose{ActivityPurposeBackground, ActivityPurposeRefresh} {
			caller := env.queryCaller(t, mutationTestOperatorTok, purpose)
			if _, err := env.queries.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20}); err != nil {
				t.Fatalf("purpose=%s QueryAccounts() error = %v", purpose, err)
			}
			after = queryTestSessionFor(t, env.current(), mutationTestOperatorID)
			queryTestAssertSessionUnchanged(t, recorded, after)
		}
	})

	t.Run("[BR-09/AC-26] 非 interactive 的成功查询不调用活动记账端口", func(t *testing.T) {
		env := newQueryTestEnv(t)
		recorder := &queryTestActivityRecorder{}
		svc, err := newQueryService(env.queryStore, mutationTestTenant, recorder)
		if err != nil {
			t.Fatalf("newQueryService() error = %v", err)
		}
		for _, purpose := range []ActivityPurpose{
			ActivityPurposeBackground, ActivityPurposeRefresh, ActivityPurposeLogin,
		} {
			caller := env.queryCaller(t, mutationTestOperatorTok, purpose)
			if _, queryErr := svc.QueryAccounts(
				t.Context(), caller, PageRequest{Page: 1, PageSize: 20},
			); queryErr != nil {
				t.Fatalf("purpose=%s QueryAccounts() error = %v", purpose, queryErr)
			}
		}
		if recorder.calls != 0 {
			t.Errorf("RecordActivity 调用次数 = %d; want 0", recorder.calls)
		}
	})

	t.Run("[BR-09/AC-26] 成功查询的活动记账失败时丢弃已读结果并返回错误", func(t *testing.T) {
		env := newQueryTestEnv(t)
		recorder := &queryTestActivityRecorder{
			err: uerror.New(pb.ErrorCode_INTERNAL, "测试活动记账失败"),
		}
		svc, err := newQueryService(env.queryStore, mutationTestTenant, recorder)
		if err != nil {
			t.Fatalf("newQueryService() error = %v", err)
		}
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := svc.QueryAccounts(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_INTERNAL)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("活动记账失败仍返回条目: %+v", got)
		}
		if recorder.calls != 1 {
			t.Errorf("RecordActivity 调用次数 = %d; want 1", recorder.calls)
		}
		if recorder.last.SessionID != caller.Session.SessionID ||
			recorder.last.Purpose != ActivityPurposeInteractive || !recorder.last.Succeeded {
			t.Errorf("RecordActivity 参数 = %+v; want 当前会话、interactive、Succeeded=true", recorder.last)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})
}

// Test_QueryAccounts_DetailAndBindings 验证账号详情与绑定只读视图的权限、错误和排序。
func Test_QueryAccounts_DetailAndBindings(t *testing.T) {
	t.Run("[BR-12/AC-49] 授权账号详情返回与列表一致的只读视图", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAccount(t.Context(), caller, mutationTestID(3))
		if err != nil {
			t.Fatalf("QueryAccount() error = %v", err)
		}
		if got.AccountID != mutationTestID(3) || got.UnionID != "union-mutation-3" ||
			got.Name != "员工-3" || got.BindingVersion != 1 {
			t.Errorf("账号详情 = %+v; want 账号 3 的只读视图", got)
		}
		gotSuper, err := env.queries.QueryAccount(t.Context(), caller, mutationTestID(2))
		if err != nil {
			t.Fatalf("QueryAccount(super) error = %v", err)
		}
		if !gotSuper.SuperAdmin {
			t.Error("超管账号详情 super_admin = false; want true")
		}
	})

	t.Run("[BR-12/AC-49] 账号不存在返回 RESOURCE_NOT_FOUND 且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QueryAccount(t.Context(), caller, mutationTestID(9999))
		queryTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		if got != (AccountView{}) {
			t.Errorf("不存在的账号详情 = %+v; want 零值", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-12/AC-49] 非法 account_id 返回 INVALID_REQUEST 且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		_, err := env.queries.QueryAccount(t.Context(), caller, "not-an-account-id")
		queryTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-12/AC-49] 缺少查看账号权限时详情与绑定均拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		if _, err := env.queries.QueryAccount(
			t.Context(), caller, mutationTestID(3),
		); err != nil {
			queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		} else {
			t.Fatal("无权限 QueryAccount() error = nil; want FORBIDDEN")
		}
		if _, err := env.queries.QueryAccountBindings(
			t.Context(), caller, mutationTestID(3),
		); err != nil {
			queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		} else {
			t.Fatal("无权限 QueryAccountBindings() error = nil; want FORBIDDEN")
		}
		after := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-12/AC-49] 账号绑定返回升序组 ID 与当前绑定版本", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.seedMember(104, 3)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAccountBindings(t.Context(), caller, mutationTestID(3))
		if err != nil {
			t.Fatalf("QueryAccountBindings() error = %v", err)
		}
		want := []string{mutationTestID(103), mutationTestID(104)}
		if got.BindingVersion != 1 {
			t.Errorf("BindingVersion = %d; want 1", got.BindingVersion)
		}
		if !slices.Equal(got.GroupIDs, want) {
			t.Errorf("GroupIDs = %v; want %v", got.GroupIDs, want)
		}
		empty, err := env.queries.QueryAccountBindings(t.Context(), caller, mutationTestID(4))
		if err != nil {
			t.Fatalf("QueryAccountBindings(无绑定) error = %v", err)
		}
		if empty.BindingVersion != 1 || len(empty.GroupIDs) != 0 {
			t.Errorf("无绑定账号 = %+v; want 版本 1 且空组集合", empty)
		}
		if _, err := env.queries.QueryAccountBindings(
			t.Context(), caller, mutationTestID(9999),
		); err != nil {
			queryTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		} else {
			t.Fatal("不存在账号 QueryAccountBindings() error = nil; want RESOURCE_NOT_FOUND")
		}
	})
}

// Test_QueryGroups_PaginationStableOrder 验证角色组列表的稳定排序、默认分页与摘要映射。
func Test_QueryGroups_PaginationStableOrder(t *testing.T) {
	t.Run("[BR-12/AC-49] 角色组按 created_at 与 group_id 降序稳定分页并覆盖首/末/越界页", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		newest := mutationTestGroup(90, "最新角色组", true, "")
		newest.CreatedAt = now.Add(-time.Hour).UnixMicro()
		newest.UpdatedAt = now.Add(-time.Minute).UnixMicro()
		env.seedGroup(newest)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeBackground)
		cases := []struct {
			name     string
			page     PageRequest
			wantIDs  []string
			wantPage int
			wantSize int
		}{
			{
				name:     "首页",
				page:     PageRequest{Page: 1, PageSize: 3},
				wantIDs:  []string{mutationTestID(90), mutationTestID(109), mutationTestID(108)},
				wantPage: 1,
				wantSize: 3,
			},
			{
				name:     "第二页",
				page:     PageRequest{Page: 2, PageSize: 3},
				wantIDs:  []string{mutationTestID(107), mutationTestID(106), mutationTestID(105)},
				wantPage: 2,
				wantSize: 3,
			},
			{
				name:     "第三页",
				page:     PageRequest{Page: 3, PageSize: 3},
				wantIDs:  []string{mutationTestID(104), mutationTestID(103), mutationTestID(102)},
				wantPage: 3,
				wantSize: 3,
			},
			{
				name:     "末页部分",
				page:     PageRequest{Page: 4, PageSize: 3},
				wantIDs:  []string{mutationTestID(101)},
				wantPage: 4,
				wantSize: 3,
			},
			{
				name:     "越界页为空",
				page:     PageRequest{Page: 5, PageSize: 3},
				wantIDs:  []string{},
				wantPage: 5,
				wantSize: 3,
			},
		}
		for _, tc := range cases {
			t.Run("[BR-12/AC-49] "+tc.name, func(t *testing.T) {
				got, err := env.queries.QueryGroups(t.Context(), caller, tc.page)
				if err != nil {
					t.Fatalf("QueryGroups() error = %v", err)
				}
				if got.Total != 10 {
					t.Errorf("Total = %d; want 10", got.Total)
				}
				if got.Page != tc.wantPage || got.PageSize != tc.wantSize {
					t.Errorf("页信息 = page %d/size %d; want page %d/size %d",
						got.Page, got.PageSize, tc.wantPage, tc.wantSize)
				}
				gotIDs := make([]string, 0, len(got.Items))
				for _, item := range got.Items {
					gotIDs = append(gotIDs, item.GroupID)
				}
				if !slices.Equal(gotIDs, tc.wantIDs) {
					t.Errorf("角色组顺序 = %v; want %v", gotIDs, tc.wantIDs)
				}
			})
		}
	})

	t.Run("[BR-12/AC-49] 角色组摘要映射版本、内置与启停状态", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeBackground)
		got, err := env.queries.QueryGroups(t.Context(), caller, PageRequest{Page: 1, PageSize: 100})
		if err != nil {
			t.Fatalf("QueryGroups() error = %v", err)
		}
		byID := make(map[string]RoleGroupView, len(got.Items))
		for _, item := range got.Items {
			byID[item.GroupID] = item
		}
		createdAt := mutationTestNow().Add(-24 * time.Hour).Unix()
		updatedAt := mutationTestNow().Add(-time.Minute).Unix()
		wantBuiltin := RoleGroupView{
			GroupID:           mutationTestID(101),
			Name:              "内置超管组",
			BuiltIn:           true,
			Enabled:           true,
			PermissionVersion: 1,
			DelegationVersion: 1,
			CreatedAt:         createdAt,
			UpdatedAt:         updatedAt,
		}
		if byID[mutationTestID(101)] != wantBuiltin {
			t.Errorf("内置组摘要 = %+v; want %+v", byID[mutationTestID(101)], wantBuiltin)
		}
		if byID[mutationTestID(105)].Enabled {
			t.Error("停用组 enabled = true; want false")
		}
		if byID[mutationTestID(102)].BuiltIn {
			t.Error("普通组 built_in = true; want false")
		}
	})
}

// Test_QueryGroups_DetailAndScope 验证角色组详情的名单排序、权限分离与错误映射。
func Test_QueryGroups_DetailAndScope(t *testing.T) {
	t.Run("[BR-12/AC-49] 角色组详情返回排序去重的权限、成员与委派名单", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.seedMember(102, 3)
		env.seedMember(102, 7)
		env.seedDelegate(102, 1)
		env.seedDelegate(102, 2)
		env.seedDelegate(102, 7)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryGroup(t.Context(), caller, mutationTestID(102))
		if err != nil {
			t.Fatalf("QueryGroup() error = %v", err)
		}
		if got.GroupID != mutationTestID(102) || got.Name != "操作员组" ||
			got.BuiltIn || !got.Enabled || got.PermissionVersion != 1 || got.DelegationVersion != 1 {
			t.Errorf("角色组详情主体 = %+v; want 操作员组摘要字段", got)
		}
		wantPermissions := mutationTestPermissionStrings(mutationTestAllPermissions()...)
		if !slices.Equal(got.PermissionIDs, wantPermissions) {
			t.Errorf("PermissionIDs = %v; want %v", got.PermissionIDs, wantPermissions)
		}
		wantMembers := []string{mutationTestID(1), mutationTestID(3), mutationTestID(7)}
		if !slices.Equal(got.MemberAccountIDs, wantMembers) {
			t.Errorf("MemberAccountIDs = %v; want %v", got.MemberAccountIDs, wantMembers)
		}
		wantDelegates := []string{mutationTestID(1), mutationTestID(2), mutationTestID(7)}
		if !slices.Equal(got.DelegateAccountIDs, wantDelegates) {
			t.Errorf("DelegateAccountIDs = %v; want %v", got.DelegateAccountIDs, wantDelegates)
		}
	})

	t.Run("[BR-12/AC-49] 仅有查看账号权限时拒绝角色组列表与详情且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestTargetTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestID(3))
		got, err := env.queries.QueryGroups(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("未授权角色组列表返回了条目: %+v", got)
		}
		detail, err := env.queries.QueryGroup(t.Context(), caller, mutationTestID(102))
		queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if detail.GroupID != "" || len(detail.PermissionIDs) != 0 {
			t.Errorf("未授权角色组详情返回了数据: %+v", detail)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestID(3))
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-12/AC-49] 角色组不存在返回 RESOURCE_NOT_FOUND，非法 ID 返回 INVALID_REQUEST", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		if _, err := env.queries.QueryGroup(
			t.Context(), caller, mutationTestID(9999),
		); err != nil {
			queryTestRequireCode(t, err, pb.ErrorCode_RESOURCE_NOT_FOUND)
		} else {
			t.Fatal("不存在组 QueryGroup() error = nil; want RESOURCE_NOT_FOUND")
		}
		if _, err := env.queries.QueryGroup(
			t.Context(), caller, "not-a-group-id",
		); err != nil {
			queryTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
		} else {
			t.Fatal("非法组 ID QueryGroup() error = nil; want INVALID_REQUEST")
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-12/AC-49] 角色组分页非法参数被拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		for _, page := range []PageRequest{
			{Page: -1, PageSize: 20},
			{Page: 1, PageSize: -1},
			{Page: 1, PageSize: 101},
		} {
			got, err := env.queries.QueryGroups(t.Context(), caller, page)
			queryTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
			if got.Total != 0 || len(got.Items) != 0 {
				t.Errorf("非法分页 %+v 返回了条目: %+v", page, got)
			}
		}
		after := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		queryTestAssertSessionUnchanged(t, before, after)
	})
}

// Test_QueryGroups_QualificationAndActivity 验证角色组读取的在职边界与成功活动记账。
func Test_QueryGroups_QualificationAndActivity(t *testing.T) {
	t.Run("[BR-07/AC-16] 资格恰满 15 分钟时角色组分页拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeInteractive)
		env.setAccountField(mutationTestLimitedID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = now.Add(-_SESSION_QUALIFICATION_FRESHNESS).UnixMicro()
		})
		before := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		got, err := env.queries.QueryGroups(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("资格满界时返回了角色组条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		queryTestAssertSessionUnchanged(t, before, after)
		if after.RevokedAt != 0 {
			t.Errorf("RevokedAt = %d; want 0", after.RevokedAt)
		}
	})

	t.Run("[BR-09/AC-26] 成功 interactive 角色组查询记账，background 不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		before := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeInteractive)
		if _, err := env.queries.QueryGroups(
			t.Context(), caller, PageRequest{Page: 1, PageSize: 1},
		); err != nil {
			t.Fatalf("interactive QueryGroups() error = %v", err)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		if after.LastQualifiedActivityAt != now.UnixMicro() {
			t.Errorf("LastQualifiedActivityAt = %d; want %d", after.LastQualifiedActivityAt, now.UnixMicro())
		}
		if after.AccessExpiresAt != now.Add(_SESSION_ACCESS_WINDOW).UnixMicro() {
			t.Errorf("AccessExpiresAt = %d; want %d",
				after.AccessExpiresAt, now.Add(_SESSION_ACCESS_WINDOW).UnixMicro())
		}
		if before.LastQualifiedActivityAt == after.LastQualifiedActivityAt {
			t.Error("成功 interactive 角色组查询没有推进 LastQualifiedActivityAt")
		}
		env.clock.Advance(2 * time.Minute)
		recorded := after
		background := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeBackground)
		if _, err := env.queries.QueryGroups(
			t.Context(), background, PageRequest{Page: 1, PageSize: 1},
		); err != nil {
			t.Fatalf("background QueryGroups() error = %v", err)
		}
		after = queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		queryTestAssertSessionUnchanged(t, recorded, after)
	})
}

// Test_QueryAudit_HistoricalOrderAndPagination 验证历史审计的稳定分页、历史留存与租户隔离。
func Test_QueryAudit_HistoricalOrderAndPagination(t *testing.T) {
	t.Run("[BR-18/AC-49] 历史审计按 occurred_at 与 audit_id 降序分页，删除目标后仍可查", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		time600 := now.Add(-3 * time.Hour)
		time601 := now.Add(-2 * time.Hour)
		time603 := now.Add(-time.Hour)
		time604 := now.Add(-30 * time.Minute)
		env.seedAudit(queryTestAuditModel(0x600, time600, mutationTestID(108), `{"id":"108"}`, ""))
		env.seedAudit(queryTestAuditModel(0x601, time601, mutationTestID(5), "", `{"disabled":true}`))
		env.seedAudit(queryTestAuditModel(0x602, time601, mutationTestID(5), "", `{"disabled":true}`))
		env.seedAudit(queryTestAuditModel(0x603, time603, mutationTestID(9999), `{"before":1}`, `{"after":2}`))
		env.seedAudit(queryTestAuditModel(0x604, time604, mutationTestID(1), "", ""))
		otherTenant := queryTestAuditModel(0x605, now, mutationTestID(1), "", "")
		otherTenant.TenantKey = "tenant-query-other"
		env.seedAudit(otherTenant)
		env.updateState(func(state *mutationTestState) {
			delete(state.groups, mutationTestID(108))
		})
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)

		cases := []struct {
			page    PageRequest
			wantIDs []string
		}{
			{PageRequest{Page: 1, PageSize: 2}, []string{mutationTestID(0x604), mutationTestID(0x603)}},
			{PageRequest{Page: 2, PageSize: 2}, []string{mutationTestID(0x602), mutationTestID(0x601)}},
			{PageRequest{Page: 3, PageSize: 2}, []string{mutationTestID(0x600)}},
			{PageRequest{Page: 4, PageSize: 2}, []string{}},
		}
		for _, tc := range cases {
			got, err := env.queries.QueryAudit(t.Context(), caller, tc.page)
			if err != nil {
				t.Fatalf("QueryAudit(%+v) error = %v", tc.page, err)
			}
			if got.Total != 5 {
				t.Errorf("分页 %+v Total = %d; want 5（跨租户记录不得计入）", tc.page, got.Total)
			}
			if got.Page != tc.page.Page || got.PageSize != tc.page.PageSize {
				t.Errorf("页信息 = %d/%d; want %d/%d",
					got.Page, got.PageSize, tc.page.Page, tc.page.PageSize)
			}
			gotIDs := make([]string, 0, len(got.Items))
			for _, item := range got.Items {
				gotIDs = append(gotIDs, item.AuditID)
			}
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Errorf("审计顺序 = %v; want %v", gotIDs, tc.wantIDs)
			}
		}

		got, err := env.queries.QueryAudit(t.Context(), caller, PageRequest{Page: 1, PageSize: 2})
		if err != nil {
			t.Fatalf("QueryAudit() error = %v", err)
		}
		wantView := AuditView{
			AuditID:        mutationTestID(0x603),
			Source:         "admin_management",
			ActorType:      "account",
			ActorID:        mutationTestOperatorID,
			Action:         "admin.role_group.deleted",
			TargetType:     "role_group",
			TargetID:       mutationTestID(9999),
			BeforeSnapshot: `{"before":1}`,
			AfterSnapshot:  `{"after":2}`,
			OccurredAt:     time603.Unix(),
			TraceID:        fmt.Sprintf("trace-query-%d", 0x603),
		}
		if got.Items[1] != wantView {
			t.Errorf("审计视图 = %+v; want %+v", got.Items[1], wantView)
		}
	})

	t.Run("[BR-18/AC-49] Q-13 未确认策略下原样返回已持久化快照并保留全部历史", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		before := `{"group_id":"` + mutationTestID(103) + `","name":"旧名"}`
		after := `{"group_id":"` + mutationTestID(103) + `","name":"新名"}`
		env.seedAudit(queryTestAuditModel(0x610, now.Add(-2*time.Hour),
			mutationTestID(103), before, after))
		env.seedAudit(queryTestAuditModel(0x611, now.Add(-365*24*time.Hour),
			mutationTestID(104), "", ""))
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAudit(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("QueryAudit() error = %v", err)
		}
		if got.Total != 2 || len(got.Items) != 2 {
			t.Fatalf("历史审计 = total %d/items %d; want 2/2（不得按未确认保留策略提前删除）",
				got.Total, len(got.Items))
		}
		if got.Items[0].AuditID != mutationTestID(0x610) ||
			got.Items[0].BeforeSnapshot != before || got.Items[0].AfterSnapshot != after {
			t.Errorf("审计 %s 的快照 = %q/%q; want 原样 %q/%q",
				got.Items[0].AuditID, got.Items[0].BeforeSnapshot, got.Items[0].AfterSnapshot, before, after)
		}
		if got.Items[1].AuditID != mutationTestID(0x611) ||
			got.Items[1].BeforeSnapshot != "" || got.Items[1].AfterSnapshot != "" {
			t.Errorf("空快照被改写: %+v; want 保持空串", got.Items[1])
		}
	})
}

// Test_QueryAudit_PermissionAndValidation 验证审计查询的权限、分页参数和空列表行为。
func Test_QueryAudit_PermissionAndValidation(t *testing.T) {
	t.Run("[BR-18/AC-49] 缺少查看账号权限时拒绝审计查询且不返回条目、不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.seedAudit(queryTestAuditModel(0x620, env.clock.now, mutationTestID(1), "", ""))
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		got, err := env.queries.QueryAudit(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		queryTestRequireCode(t, err, pb.ErrorCode_FORBIDDEN)
		if got.Total != 0 || len(got.Items) != 0 {
			t.Errorf("未授权审计查询返回了条目: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestLimitedID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-18/AC-49] 只有查看账号权限即可读取历史审计", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.seedAudit(queryTestAuditModel(0x621, env.clock.now, mutationTestID(1), "", ""))
		caller := env.queryCaller(t, mutationTestTargetTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAudit(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("QueryAudit() error = %v", err)
		}
		if got.Total != 1 || len(got.Items) != 1 {
			t.Errorf("审计查询 = total %d/items %d; want 1/1", got.Total, len(got.Items))
		}
	})

	t.Run("[BR-18/AC-49] 非法分页参数被拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		for _, page := range []PageRequest{
			{Page: -1, PageSize: 20},
			{Page: 1, PageSize: -1},
			{Page: 1, PageSize: 101},
		} {
			got, err := env.queries.QueryAudit(t.Context(), caller, page)
			queryTestRequireCode(t, err, pb.ErrorCode_INVALID_REQUEST)
			if got.Total != 0 || len(got.Items) != 0 {
				t.Errorf("非法分页 %+v 返回了审计条目: %+v", page, got)
			}
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-18/AC-49] 无审计记录时返回空页和实际生效页信息", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QueryAudit(t.Context(), caller, PageRequest{})
		if err != nil {
			t.Fatalf("QueryAudit() error = %v", err)
		}
		if got.Total != 0 || len(got.Items) != 0 || got.Page != 1 || got.PageSize != 20 {
			t.Errorf("空审计页 = %+v; want total 0、空 items、page 1/size 20", got)
		}
	})
}

// Test_QueryAudit_ActivityRecording 验证成功 interactive 审计查询记账且查询不改变历史审计。
func Test_QueryAudit_ActivityRecording(t *testing.T) {
	t.Run("[BR-09/AC-26] 成功 interactive 审计查询记账，background 不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		env.seedAudit(queryTestAuditModel(0x630, now, mutationTestID(1), "", ""))
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		if _, err := env.queries.QueryAudit(
			t.Context(), caller, PageRequest{Page: 1, PageSize: 20},
		); err != nil {
			t.Fatalf("interactive QueryAudit() error = %v", err)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		if after.LastQualifiedActivityAt != now.UnixMicro() {
			t.Errorf("LastQualifiedActivityAt = %d; want %d", after.LastQualifiedActivityAt, now.UnixMicro())
		}
		if after.AccessExpiresAt != now.Add(_SESSION_ACCESS_WINDOW).UnixMicro() {
			t.Errorf("AccessExpiresAt = %d; want %d",
				after.AccessExpiresAt, now.Add(_SESSION_ACCESS_WINDOW).UnixMicro())
		}
		if before.LastQualifiedActivityAt == after.LastQualifiedActivityAt {
			t.Error("成功 interactive 审计查询没有推进 LastQualifiedActivityAt")
		}
		env.clock.Advance(2 * time.Minute)
		recorded := after
		background := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		if _, err := env.queries.QueryAudit(
			t.Context(), background, PageRequest{Page: 1, PageSize: 20},
		); err != nil {
			t.Fatalf("background QueryAudit() error = %v", err)
		}
		after = queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, recorded, after)
		if len(env.current().audits) != 1 {
			t.Errorf("查询改变了历史审计条数 = %d; want 1", len(env.current().audits))
		}
	})
}

// Test_QueryAudit_SQLiteAdapter 验证 SQL 只读事务内审计读取与账号、组、本人视图的授权结果。
func Test_QueryAudit_SQLiteAdapter(t *testing.T) {
	t.Run("[BR-18/AC-49] SQL 适配器在同一只读事务内按权限返回历史审计与只读视图", func(t *testing.T) {
		now := storeTestNow()
		store, pool := openStoreTestSQLiteAdminStore(t, now)
		db := pool.Get("store-test").DB()
		if db == nil {
			t.Fatal("SQLite 测试库 GORM 句柄为空")
		}
		const (
			groupID   = "cccccccccccccccccccccccccccccccc"
			sessionID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
			auditID1  = "10000000000000000000000000000001"
			auditID2  = "10000000000000000000000000000002"
			auditID3  = "10000000000000000000000000000003"
		)
		account := storeTestAccount("查询员", 1)
		account.LastVerifiedAt = now.Add(-time.Minute).UnixMicro()
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE
		insertStoreTestAccount(t, db, account)
		roleCreated := now.Add(-3 * time.Hour).UnixMicro()
		roleUpdated := now.Add(-2 * time.Hour).UnixMicro()
		permissionCreated := now.Add(-3 * time.Hour).UnixMicro()
		memberCreated := now.Add(-3 * time.Hour).UnixMicro()
		insertStoreTestRow(t, db, "admin_role_groups", map[string]any{
			"id":                 groupID,
			"tenant_key":         _TEST_TENANT,
			"name":               "查询角色组",
			"builtin_key":        "",
			"enabled":            true,
			"permission_version": uint64(1),
			"delegation_version": uint64(1),
			"created_at":         storeTestDBTimeArg(roleCreated),
			"updated_at":         storeTestDBTimeArg(roleUpdated),
		})
		insertStoreTestRow(t, db, "admin_group_permissions", map[string]any{
			"tenant_key":    _TEST_TENANT,
			"group_id":      groupID,
			"permission_id": "view_account_permissions",
			"created_at":    storeTestDBTimeArg(permissionCreated),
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
		token := mutationTestToken(0x66)
		refreshDigest := make([]byte, 32)
		refreshDigest[0] = 2
		insertStoreTestRow(t, db, "admin_sessions", map[string]any{
			"session_id":                 sessionID,
			"tenant_key":                 _TEST_TENANT,
			"account_id":                 _TEST_ACCOUNT_ID,
			"first_login_at":             storeTestDBTimeArg(now.Add(-time.Hour).UnixMicro()),
			"last_qualified_activity_at": storeTestDBTimeArg(now.Add(-5 * time.Minute).UnixMicro()),
			"absolute_expires_at":        storeTestDBTimeArg(now.Add(24 * time.Hour).UnixMicro()),
			"revoked_at":                 nil,
			"revoke_reason":              "",
			"account_generation":         uint64(0),
			"super_admin_generation":     uint64(0),
			"security_generation":        uint64(0),
			"current_access_digest":      sessionTokenDigest(token),
			"access_expires_at":          storeTestDBTimeArg(now.Add(time.Hour).UnixMicro()),
			"current_refresh_digest":     refreshDigest,
			"refresh_rotated_at":         nil,
			"created_at":                 storeTestDBTimeArg(now.Add(-time.Hour).UnixMicro()),
			"updated_at":                 storeTestDBTimeArg(now.Add(-5 * time.Minute).UnixMicro()),
		})
		beforeSnapshot := `{"group_id":"` + groupID + `"}`
		insertStoreTestRow(t, db, "admin_audits", map[string]any{
			"id":              auditID1,
			"tenant_key":      _TEST_TENANT,
			"source":          "admin_management",
			"actor_type":      "account",
			"actor_id":        _TEST_ACCOUNT_ID,
			"action":          "admin.role_group.deleted",
			"target_type":     "role_group",
			"target_id":       groupID,
			"before_snapshot": beforeSnapshot,
			"after_snapshot":  "",
			"occurred_at":     storeTestDBTimeArg(now.Add(-time.Hour).UnixMicro()),
			"trace_id":        "trace-query-sqlite-1",
		})
		insertStoreTestRow(t, db, "admin_audits", map[string]any{
			"id":              auditID2,
			"tenant_key":      _TEST_TENANT,
			"source":          "admin_management",
			"actor_type":      "account",
			"actor_id":        _TEST_ACCOUNT_ID,
			"action":          "admin.role_group.renamed",
			"target_type":     "role_group",
			"target_id":       groupID,
			"before_snapshot": "",
			"after_snapshot":  `{"name":"新名"}`,
			"occurred_at":     storeTestDBTimeArg(now.Add(-2 * time.Hour).UnixMicro()),
			"trace_id":        "trace-query-sqlite-2",
		})
		insertStoreTestRow(t, db, "admin_audits", map[string]any{
			"id":              auditID3,
			"tenant_key":      "tenant-store-other",
			"source":          "admin_management",
			"actor_type":      "account",
			"actor_id":        _TEST_ACCOUNT_ID,
			"action":          "admin.role_group.deleted",
			"target_type":     "role_group",
			"target_id":       groupID,
			"before_snapshot": "",
			"after_snapshot":  "",
			"occurred_at":     storeTestDBTimeArg(now.UnixMicro()),
			"trace_id":        "trace-query-sqlite-other",
		})

		gate, err := newSecurityGate(store, _TEST_TENANT, nil)
		if err != nil {
			t.Fatalf("newSecurityGate() error = %v", err)
		}
		fence, err := gate.Admit(t.Context(), SecurityReceipt{
			Scope:            "gin-admin/bff/v1",
			Nonce:            "nonce-query-sqlite",
			ExpiresAt:        now.Add(time.Hour),
			WriterGeneration: 0,
			Evidence:         []byte("synthetic-query-proof"),
		})
		if err != nil {
			t.Fatalf("SecurityGate.Admit() error = %v", err)
		}
		sessions, err := newSessionService(store, sessionServiceDependencies{
			TenantKey:     _TEST_TENANT,
			Qualification: mutationTestQualificationStub{},
			Protector:     mutationTestProtectorStub{},
			Alerts:        mutationTestAlertsStub{},
		})
		if err != nil {
			t.Fatalf("newSessionService() error = %v", err)
		}
		session, err := sessions.Authenticate(t.Context(), token, fence)
		if err != nil {
			t.Fatalf("SessionService.Authenticate() error = %v", err)
		}
		queries, err := newQueryService(store, _TEST_TENANT, sessions)
		if err != nil {
			t.Fatalf("newQueryService() error = %v", err)
		}
		caller := QueryCaller{
			Session: session,
			Fence:   fence,
			Purpose: ActivityPurposeBackground,
		}

		audits, err := queries.QueryAudit(t.Context(), caller, PageRequest{Page: 1, PageSize: 20})
		if err != nil {
			t.Fatalf("QueryAudit() error = %v", err)
		}
		if audits.Total != 2 || len(audits.Items) != 2 {
			t.Fatalf("SQLite 审计 = total %d/items %d; want 2/2", audits.Total, len(audits.Items))
		}
		if audits.Items[0].AuditID != auditID1 || audits.Items[1].AuditID != auditID2 {
			t.Errorf("SQLite 审计顺序 = %s,%s; want %s,%s",
				audits.Items[0].AuditID, audits.Items[1].AuditID, auditID1, auditID2)
		}
		if audits.Items[0].BeforeSnapshot != beforeSnapshot ||
			audits.Items[0].OccurredAt != now.Add(-time.Hour).Unix() ||
			audits.Items[0].TraceID != "trace-query-sqlite-1" {
			t.Errorf("SQLite 审计映射 = %+v; want 快照、秒时间与 trace 原样", audits.Items[0])
		}

		accounts, err := queries.QueryAccounts(
			t.Context(), caller, PageRequest{Page: 1, PageSize: 20},
		)
		if err != nil {
			t.Fatalf("SQLite QueryAccounts() error = %v", err)
		}
		if accounts.Total != 1 || len(accounts.Items) != 1 ||
			accounts.Items[0].AccountID != _TEST_ACCOUNT_ID ||
			accounts.Items[0].Name != "查询员" {
			t.Errorf("SQLite 账号分页 = %+v; want 唯一查询员账号", accounts)
		}

		group, err := queries.QueryGroup(t.Context(), caller, groupID)
		if err != nil {
			t.Fatalf("SQLite QueryGroup() error = %v", err)
		}
		if !slices.Equal(group.PermissionIDs, []string{
			"view_account_permissions", "view_role_permissions",
		}) ||
			!slices.Equal(group.MemberAccountIDs, []string{_TEST_ACCOUNT_ID}) {
			t.Errorf("SQLite 角色组详情 = %+v; want 权限与成员", group)
		}

		self, err := queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("SQLite QuerySelf() error = %v", err)
		}
		if self.AccountID != _TEST_ACCOUNT_ID ||
			!slices.Equal(self.Permissions, []Permission{
				PermissionViewAccountPermissions, PermissionViewRolePermissions,
			}) {
			t.Errorf("SQLite 本人查询 = %+v; want 查询员与两项查看权限", self)
		}
	})
}

// Test_QuerySelf_ProfileAndPermissions 验证本人资料与有效权限的返回和空权限账号。
func Test_QuerySelf_ProfileAndPermissions(t *testing.T) {
	t.Run("[BR-12/AC-49] 本人查询返回资料与按字典序排序的七项有效权限", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		got, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("QuerySelf() error = %v", err)
		}
		if got.AccountID != mutationTestOperatorID || got.UnionID != "union-mutation-1" ||
			got.Name != "员工-1" || got.AvatarURL != "" || got.Department != "" || got.JobTitle != "" {
			t.Errorf("本人资料 = %+v; want 账号 1 的资料字段", got)
		}
		if !slices.Equal(got.Permissions, queryTestAllPermissionsSorted()) {
			t.Errorf("Permissions = %v; want 七项权限按字典序升序", got.Permissions)
		}
	})

	t.Run("[BR-02/AC-01] 无权限的有效账号仍可查询本人资料，权限集合为空", func(t *testing.T) {
		env := newQueryTestEnv(t)
		token := mutationTestToken(0x66)
		env.seedSession(mutationTestID(4), token)
		caller := env.queryCaller(t, token, ActivityPurposeBackground)
		got, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("QuerySelf() error = %v", err)
		}
		if got.AccountID != mutationTestID(4) || got.Name != "员工-4" ||
			got.UnionID != "union-mutation-4" {
			t.Errorf("本人资料 = %+v; want 账号 4 的资料字段", got)
		}
		if len(got.Permissions) != 0 {
			t.Errorf("Permissions = %v; want 空集合", got.Permissions)
		}
	})
}

// Test_QuerySelf_EffectivePermissionRules 验证超管资格暂停/恢复与停用角色组的权限贡献。
func Test_QuerySelf_EffectivePermissionRules(t *testing.T) {
	t.Run("[BR-08/AC-18] 超管资格暂不可核验时本人查询成功但内置组权限暂停", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
		})
		caller := env.queryCaller(t, mutationTestSuperTok, ActivityPurposeBackground)
		got, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("QuerySelf() error = %v", err)
		}
		if got.AccountID != mutationTestID(2) || got.Name != "员工-2" {
			t.Errorf("本人资料 = %+v; want 账号 2 的资料字段", got)
		}
		if len(got.Permissions) != 0 {
			t.Errorf("资格暂停时 Permissions = %v; want 空集合", got.Permissions)
		}
	})

	t.Run("[BR-08/AC-19] 重新确认超管资格后原会话恢复全部内置组权限", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
		})
		caller := env.queryCaller(t, mutationTestSuperTok, ActivityPurposeBackground)
		if _, err := env.queries.QuerySelf(t.Context(), caller); err != nil {
			t.Fatalf("资格暂停时 QuerySelf() error = %v", err)
		}
		env.setAccountField(mutationTestID(2), func(account *pb.AdminAccountModel) {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		})
		got, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("资格恢复后 QuerySelf() error = %v", err)
		}
		if !slices.Equal(got.Permissions, queryTestAllPermissionsSorted()) {
			t.Errorf("资格恢复后 Permissions = %v; want 七项权限", got.Permissions)
		}
	})

	t.Run("[BR-12/AC-33] 停用组不贡献权限，其他启用组的相同权限保留", func(t *testing.T) {
		env := newQueryTestEnv(t)
		env.seedGroup(mutationTestGroup(110, "账号查看组", true, ""))
		env.seedPermission(110, PermissionViewAccountPermissions)
		env.seedMember(110, 7)
		caller := env.queryCaller(t, mutationTestLimitedToken(), ActivityPurposeBackground)
		all, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("QuerySelf() error = %v", err)
		}
		if !slices.Equal(all.Permissions, queryTestAllPermissionsSorted()) {
			t.Errorf("两组启用时 Permissions = %v; want 七项权限", all.Permissions)
		}
		env.updateState(func(state *mutationTestState) {
			state.groups[mutationTestID(109)].Enabled = false
		})
		remaining, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("停用一组后 QuerySelf() error = %v", err)
		}
		if !slices.Equal(remaining.Permissions, []Permission{PermissionViewAccountPermissions}) {
			t.Errorf("停用一组后 Permissions = %v; want 仅查看账号权限", remaining.Permissions)
		}
		env.updateState(func(state *mutationTestState) {
			state.groups[mutationTestID(110)].Enabled = false
		})
		none, err := env.queries.QuerySelf(t.Context(), caller)
		if err != nil {
			t.Fatalf("停用两组后 QuerySelf() error = %v", err)
		}
		if len(none.Permissions) != 0 {
			t.Errorf("停用全部组后 Permissions = %v; want 空集合", none.Permissions)
		}
	})
}

// Test_QuerySelf_RejectionsAndActivity 验证本人查询的拒绝副作用、资格边界与成功活动记账。
func Test_QuerySelf_RejectionsAndActivity(t *testing.T) {
	t.Run("[BR-09/AC-26] 成功 interactive 本人查询记账，background 不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		if _, err := env.queries.QuerySelf(t.Context(), caller); err != nil {
			t.Fatalf("interactive QuerySelf() error = %v", err)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		if after.LastQualifiedActivityAt != now.UnixMicro() {
			t.Errorf("LastQualifiedActivityAt = %d; want %d", after.LastQualifiedActivityAt, now.UnixMicro())
		}
		if after.AccessExpiresAt != now.Add(_SESSION_ACCESS_WINDOW).UnixMicro() {
			t.Errorf("AccessExpiresAt = %d; want %d",
				after.AccessExpiresAt, now.Add(_SESSION_ACCESS_WINDOW).UnixMicro())
		}
		if before.LastQualifiedActivityAt == after.LastQualifiedActivityAt {
			t.Error("成功 interactive 本人查询没有推进 LastQualifiedActivityAt")
		}
		env.clock.Advance(2 * time.Minute)
		recorded := after
		background := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeBackground)
		if _, err := env.queries.QuerySelf(t.Context(), background); err != nil {
			t.Fatalf("background QuerySelf() error = %v", err)
		}
		after = queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, recorded, after)
	})

	t.Run("[BR-07/AC-16] 资格恰满 15 分钟时本人查询被拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		now := env.clock.now
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		env.setAccountField(mutationTestOperatorID, func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = now.Add(-_SESSION_QUALIFICATION_FRESHNESS).UnixMicro()
		})
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QuerySelf(t.Context(), caller)
		queryTestRequireCode(t, err, pb.ErrorCode_QUALIFICATION_UNAVAILABLE)
		if got.AccountID != "" || got.Name != "" || len(got.Permissions) != 0 {
			t.Errorf("资格满界时返回了本人数据: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
		if after.RevokedAt != 0 {
			t.Errorf("RevokedAt = %d; want 0", after.RevokedAt)
		}
	})

	t.Run("[BR-19/AC-50] 无栅栏时本人查询被拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		caller.Fence = nil
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QuerySelf(t.Context(), caller)
		queryTestRequireCode(t, err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if got.AccountID != "" || len(got.Permissions) != 0 {
			t.Errorf("无栅栏时返回了本人数据: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})

	t.Run("[BR-03/AC-07] 账号被人工禁用后本人查询被拒绝且不记账", func(t *testing.T) {
		env := newQueryTestEnv(t)
		caller := env.queryCaller(t, mutationTestOperatorTok, ActivityPurposeInteractive)
		env.setAccountField(mutationTestOperatorID, func(account *pb.AdminAccountModel) {
			account.ManuallyDisabled = true
		})
		before := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		got, err := env.queries.QuerySelf(t.Context(), caller)
		queryTestRequireCode(t, err, pb.ErrorCode_ACCOUNT_DISABLED)
		if got.AccountID != "" || len(got.Permissions) != 0 {
			t.Errorf("账号禁用后返回了本人数据: %+v", got)
		}
		after := queryTestSessionFor(t, env.current(), mutationTestOperatorID)
		queryTestAssertSessionUnchanged(t, before, after)
	})
}
