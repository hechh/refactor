package admin

// 本文件实现 admin 模块的授权只读模型：账号、角色组与历史审计的稳定分页及本人资料/有效权限。
// 每次读取都在同一权威只读快照内按会话 ID 重验安全栅栏、会话期限、在职新鲜度和七项管理权限，
// 仅成功且用途为 interactive 的查询才通过活动记账推进活跃窗口；拒绝不返回条目也不记账。
// 历史审计独立于活表留存，读取不依赖目标仍存在；Q-13 未确认的快照结构、补记与保留策略不在此虚构。

import (
	"context"
	"sort"
	"strings"
	"time"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	// _QUERY_DEFAULT_PAGE_SIZE 是分页请求未给出 page_size 时的默认值。
	_QUERY_DEFAULT_PAGE_SIZE = 20
	// _QUERY_MAX_PAGE_SIZE 是分页请求允许的最大 page_size。
	_QUERY_MAX_PAGE_SIZE = 100
)

// PageRequest 是授权分页查询的输入；page 从 1 开始，page_size 默认 20、最大 100。
type PageRequest struct {
	Page     int // 页码，从 1 开始；0 表示缺省取 1，负数无效
	PageSize int // 每页大小；0 表示缺省取 20，其余有效范围为 1 到 100
}

// AccountView 是账号列表与详情共用的只读视图，不包含凭证、内部代次或资格证据版本。
type AccountView struct {
	AccountID        string // 32 位小写十六进制账号 ID
	UnionID          string // 飞书 union_id
	Name             string // 飞书资料姓名
	AvatarURL        string // 飞书资料头像地址
	Department       string // 飞书资料部门
	JobTitle         string // 飞书资料职位
	ManuallyDisabled bool   // 人工禁用标记，不等同于当前是否可登录
	SuperAdmin       bool   // 当前已核验的超管资格；资格暂不可核验时为 false
	BindingVersion   uint64 // 账号绑定配置版本根；初值 1
	LastVerifiedAt   int64  // 最近成功确认在职时间（UTC Unix 秒）；0 表示从未确认
	CreatedAt        int64  // 账号创建时间（UTC Unix 秒）
	UpdatedAt        int64  // 账号最近更新时间（UTC Unix 秒）
}

// AccountPage 是账号分页结果；items 固定按 created_at 降序、account_id 降序。
type AccountPage struct {
	Items    []AccountView // 当前页账号
	Total    int64         // 总账号条目数
	Page     int           // 实际生效页码
	PageSize int           // 实际生效每页大小
}

// AccountBindingsView 是账号当前绑定配置的只读结果。
type AccountBindingsView struct {
	BindingVersion uint64   // 账号当前绑定配置版本根
	GroupIDs       []string // 全部绑定的角色组 ID，按字典序升序且不重复
}

// RoleGroupView 是角色组列表与详情共用的只读摘要，不携带权限、成员或委派名单数组。
type RoleGroupView struct {
	GroupID           string // 32 位小写十六进制角色组 ID
	Name              string // 角色组展示名；不参与授权或内置判定
	BuiltIn           bool   // 是否为内置超管组
	Enabled           bool   // 组启停状态；停用组不贡献权限但保留成员绑定
	PermissionVersion uint64 // 该组权限项配置版本根；初值 1
	DelegationVersion uint64 // 该组委派名单配置版本根；初值 1
	CreatedAt         int64  // 角色组创建时间（UTC Unix 秒）
	UpdatedAt         int64  // 角色组最近更新时间（UTC Unix 秒）
}

// RoleGroupPage 是角色组分页结果；items 固定按 created_at 降序、group_id 降序。
type RoleGroupPage struct {
	Items    []RoleGroupView // 当前页角色组摘要
	Total    int64           // 总角色组条目数
	Page     int             // 实际生效页码
	PageSize int             // 实际生效每页大小
}

// RoleGroupDetailView 是角色组详情的只读视图，携带排序后的权限项、成员与委派名单。
type RoleGroupDetailView struct {
	GroupID            string   // 32 位小写十六进制角色组 ID
	Name               string   // 角色组展示名；不参与授权或内置判定
	BuiltIn            bool     // 是否为内置超管组
	Enabled            bool     // 组启停状态；停用组不贡献权限但保留成员绑定
	PermissionVersion  uint64   // 该组权限项配置版本根；初值 1
	DelegationVersion  uint64   // 该组委派名单配置版本根；初值 1
	PermissionIDs      []string // 该组权限项稳定标识，按字典序升序且不重复
	MemberAccountIDs   []string // 绑定到该组的账号 ID，按字典序升序且不重复
	DelegateAccountIDs []string // 该组「谁可分配」名单账号 ID，按字典序升序且不重复
	CreatedAt          int64    // 角色组创建时间（UTC Unix 秒）
	UpdatedAt          int64    // 角色组最近更新时间（UTC Unix 秒）
}

// AuditView 是历史审计列表的只读条目，快照文本原样取自允许字段的持久化结果。
type AuditView struct {
	AuditID        string // 32 位小写十六进制审计 ID
	Source         string // 操作来源标识
	ActorType      string // 操作人类型
	ActorID        string // 操作人账号 ID 或自动来源标识
	Action         string // 已执行动作的稳定标识
	TargetType     string // 目标对象类型
	TargetID       string // 目标对象稳定 ID；目标删除后仍保留
	BeforeSnapshot string // 生效前允许字段的快照文本；空串表示无前态
	AfterSnapshot  string // 生效后允许字段的快照文本；空串表示无后态
	OccurredAt     int64  // 动作生效时间（UTC Unix 秒）
	TraceID        string // 关联本次操作的链路标识
}

// AuditPage 是历史审计分页结果；items 固定按 occurred_at 降序、audit_id 降序。
type AuditPage struct {
	Items    []AuditView // 当前页历史操作记录
	Total    int64       // 总历史审计条目数
	Page     int         // 实际生效页码
	PageSize int         // 实际生效每页大小
}

// SelfView 是当前有效会话的本人资料与当前有效权限。
type SelfView struct {
	AccountID   string       // 当前会话所属账号的 32 位小写十六进制 ID
	UnionID     string       // 当前账号的飞书 union_id
	Name        string       // 飞书资料姓名
	AvatarURL   string       // 飞书资料头像地址
	Department  string       // 飞书资料部门
	JobTitle    string       // 飞书资料职位
	Permissions []Permission // 当前有效权限，按字典序升序且不重复
}

// QueryCaller 是已由会话入口验证的最小身份与服务器请求栅栏；读取快照内仍会按会话 ID 重验。
type QueryCaller struct {
	Session AuthenticatedSession // 已通过访问凭证查验的会话结果，仅作为身份定位输入
	Fence   *SecurityFence       // 该请求的安全门栅栏，读取时与权威快照重新匹配
	Purpose ActivityPurpose      // 经签名的请求用途；仅 interactive 成功查询计入活跃
}

// IQueryActivityRecorder 是成功查询结束后触发的活动记账端口；*SessionService 实现它。
type IQueryActivityRecorder interface {
	// RecordActivity 只对已确认成功且用途为 interactive 的操作更新活跃时间与 Access 窗口。
	RecordActivity(ctx context.Context, request ActivityRequest) (ActivityResult, error)
}

// QueryService 在权威只读快照内提供授权分页、只读详情和本人资料/权限查询。
type QueryService struct {
	store    *adminStore            // 权威租户事务入口（含注入时钟）
	tenant   string                 // 本部署租户标识
	activity IQueryActivityRecorder // 成功查询后的活动记账端口
}

var _ IQueryActivityRecorder = (*SessionService)(nil)

// newQueryService 以显式依赖创建授权只读入口；缺失安全或记账依赖时拒绝构造。
func newQueryService(
	store *adminStore,
	tenant string,
	activity IQueryActivityRecorder,
) (*QueryService, error) {
	if store == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建查询服务失败: 权威事务入口未配置")
	}
	if strings.TrimSpace(tenant) == "" {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建查询服务失败: 租户标识不能为空")
	}
	if activity == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建查询服务失败: 活动记账端口未配置")
	}
	return &QueryService{store: store, tenant: tenant, activity: activity}, nil
}

// IAuditReader 是权威只读事务按租户读取历史审计的存储原语；由当前事务实现。
type IAuditReader interface {
	// ListTenantAudits 读取租户内全部历史审计，目标删除后仍须返回。
	ListTenantAudits(ctx context.Context, tenantKey string) ([]*pb.AdminAuditModel, error)
}

var _ IAuditReader = (*gormTenantTransaction)(nil)

// ListTenantAudits 在同一只读事务内按租户读取全部历史审计行，不在读取时按未确认策略裁剪。
func (t *gormTenantTransaction) ListTenantAudits(
	ctx context.Context,
	tenantKey string,
) ([]*pb.AdminAuditModel, error) {
	if t == nil || t.tx == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "读取历史审计失败: 事务未就绪")
	}
	var rows []auditRow
	if err := t.tx.WithContext(nonNilContext(ctx)).
		Table(_TABLE_AUDITS).
		Where("tenant_key = ?", tenantKey).
		Order("occurred_at DESC").
		Order("id DESC").
		Find(&rows).Error; err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取历史审计失败: %w", err)
	}
	audits := make([]*pb.AdminAuditModel, 0, len(rows))
	for index := range rows {
		audits = append(audits, rows[index].toModel())
	}
	return audits, nil
}

// queryReadCapture 暂存本次只读事务句柄，使历史审计读取留在与权限判定相同的权威快照事务内。
type queryReadCapture struct {
	ITenantTransactionOpener
	tx ITenantTransaction
}

// BeginTenantTransaction 原样委托底层只读事务开启并记录返回的事务句柄。
func (c *queryReadCapture) BeginTenantTransaction(
	ctx context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	tx, err := c.ITenantTransactionOpener.BeginTenantTransaction(ctx, readOnly)
	if err != nil {
		return nil, err
	}
	c.tx = tx
	return tx, nil
}

// withReadView 复用既有只读快照边界，并在回调内同时给出同一事务句柄供审计读取使用。
func (s *QueryService) withReadView(
	ctx context.Context,
	fn func(context.Context, *AuthoritativeSnapshot, ITenantTransaction) error,
) error {
	if s == nil || s.store == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "查询失败: 查询服务未配置")
	}
	if fn == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "查询失败: 只读回调不能为空")
	}
	capture := &queryReadCapture{ITenantTransactionOpener: s.store.opener}
	readStore := &adminStore{opener: capture, now: s.store.now}
	return readStore.withTenantReadSnapshot(ctx, s.tenant, func(
		ctx context.Context,
		snapshot *AuthoritativeSnapshot,
	) error {
		if capture.tx == nil {
			return uerror.New(pb.ErrorCode_INTERNAL, "查询失败: 只读事务句柄缺失")
		}
		return fn(ctx, snapshot, capture.tx)
	})
}

// queryActor 是本次权威快照内重验通过的操作人会话、账号与实时有效权限。
type queryActor struct {
	session     *pb.AdminSessionModel // 按会话 ID 重读并已验证的会话
	account     *pb.AdminAccountModel // 会话所属且当前可用的账号
	permissions PermissionSet         // 快照内重新计算的有效权限
}

// authorizeQuery 在同一权威快照内重验栅栏、会话期限、在职新鲜度与所需权限。
func (s *QueryService) authorizeQuery(
	snapshot *AuthoritativeSnapshot,
	caller QueryCaller,
	required Permission,
) (*queryActor, error) {
	if caller.Session.TenantKey != s.tenant || caller.Session.AccountID == "" ||
		caller.Session.SessionID == "" {
		return nil, sessionInvalidCredential("查询的会话身份不完整")
	}
	session := findSessionByID(snapshot, caller.Session.SessionID)
	if session == nil || session.TenantKey != s.tenant ||
		session.AccountId != caller.Session.AccountID {
		return nil, sessionInvalidCredential("查询的会话不存在或身份不匹配")
	}
	account, err := validateSessionSnapshot(snapshot, session, caller.Fence, snapshot.ReadAt)
	if err != nil {
		return nil, err
	}
	if !snapshot.ReadAt.Before(time.UnixMicro(session.AccessExpiresAt)) {
		return nil, uerror.New(pb.ErrorCode_TOKEN_EXPIRED, "访问凭证已过期，请刷新后重试")
	}
	state, err := permissionStateFromSnapshot(snapshot, snapshot.ReadAt)
	if err != nil {
		return nil, err
	}
	permissions := ResolvePermissions(state, PermissionSession{
		AccountID:              session.AccountId,
		HasSuperAdminPrivilege: hasSuperAdminPrivilege(account, session),
	})
	if required != "" && !permissions.Contains(required) {
		return nil, queryDenied()
	}
	return &queryActor{session: session, account: account, permissions: permissions}, nil
}

// queryDenied 返回统一的查询越权业务码，不泄漏所需权限的具体种类。
func queryDenied() error {
	return uerror.New(pb.ErrorCode_FORBIDDEN, "查询被拒绝: 缺少所需管理权限")
}

// normalizeQueryPage 按 Q-09 冻结语义归一化分页参数并拒绝负值或越界 page_size。
func normalizeQueryPage(page PageRequest) (PageRequest, error) {
	if page.Page < 0 {
		return PageRequest{}, uerror.New(pb.ErrorCode_INVALID_REQUEST, "分页参数无效: page 不能为负数")
	}
	if page.PageSize < 0 || page.PageSize > _QUERY_MAX_PAGE_SIZE {
		return PageRequest{}, uerror.New(
			pb.ErrorCode_INVALID_REQUEST,
			"分页参数无效: page_size 必须在 1 到 100 之间",
		)
	}
	normalized := page
	if normalized.Page == 0 {
		normalized.Page = 1
	}
	if normalized.PageSize == 0 {
		normalized.PageSize = _QUERY_DEFAULT_PAGE_SIZE
	}
	return normalized, nil
}

// queryPageWindow 计算越界页为空、末页截断的半开区间，先比较页数避免乘法溢出。
func queryPageWindow(total int, page PageRequest) (int, int) {
	if total <= 0 || page.Page <= 0 || page.PageSize <= 0 {
		return 0, 0
	}
	first := page.Page - 1
	if first > (total-1)/page.PageSize {
		return 0, 0
	}
	start := first * page.PageSize
	end := start + page.PageSize
	if end > total {
		end = total
	}
	return start, end
}

// recordQueryActivity 只在已确认成功且用途为 interactive 时提交活动记账；错误向上返回。
func (s *QueryService) recordQueryActivity(ctx context.Context, caller QueryCaller) error {
	if caller.Purpose != ActivityPurposeInteractive {
		return nil
	}
	_, err := s.activity.RecordActivity(ctx, ActivityRequest{
		SessionID: caller.Session.SessionID,
		Fence:     caller.Fence,
		Purpose:   caller.Purpose,
		Succeeded: true,
	})
	return err
}

// QueryAccounts 在权威只读快照内按查看账号权限分页返回账号只读视图。
func (s *QueryService) QueryAccounts(
	ctx context.Context,
	caller QueryCaller,
	page PageRequest,
) (AccountPage, error) {
	normalized, err := normalizeQueryPage(page)
	if err != nil {
		return AccountPage{}, err
	}
	var result AccountPage
	err = s.withReadView(ctx, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
		_ ITenantTransaction,
	) error {
		if _, authErr := s.authorizeQuery(
			snapshot, caller, PermissionViewAccountPermissions,
		); authErr != nil {
			return authErr
		}
		accounts := make([]*pb.AdminAccountModel, 0, len(snapshot.Accounts))
		for _, account := range snapshot.Accounts {
			if account != nil && account.TenantKey == snapshot.TenantKey {
				accounts = append(accounts, account)
			}
		}
		sortQueryAccounts(accounts)
		start, end := queryPageWindow(len(accounts), normalized)
		items := make([]AccountView, 0, end-start)
		for _, account := range accounts[start:end] {
			items = append(items, accountViewFromModel(account))
		}
		result = AccountPage{
			Items:    items,
			Total:    int64(len(accounts)),
			Page:     normalized.Page,
			PageSize: normalized.PageSize,
		}
		return nil
	})
	if err != nil {
		return AccountPage{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return AccountPage{}, err
	}
	return result, nil
}

// sortQueryAccounts 按创建时间微秒降序、账号 ID 降序排序，使同一秒内也有稳定分页键。
func sortQueryAccounts(accounts []*pb.AdminAccountModel) {
	sort.Slice(accounts, func(i, j int) bool {
		if accounts[i].CreatedAt != accounts[j].CreatedAt {
			return accounts[i].CreatedAt > accounts[j].CreatedAt
		}
		return accounts[i].Id > accounts[j].Id
	})
}

// QueryAccount 在权威只读快照内按查看账号权限返回单个账号只读视图。
func (s *QueryService) QueryAccount(
	ctx context.Context,
	caller QueryCaller,
	accountID string,
) (AccountView, error) {
	if !isOpaqueHexID(accountID) {
		return AccountView{}, invalidQueryID("account_id")
	}
	var result AccountView
	err := s.withReadView(ctx, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
		_ ITenantTransaction,
	) error {
		if _, authErr := s.authorizeQuery(
			snapshot, caller, PermissionViewAccountPermissions,
		); authErr != nil {
			return authErr
		}
		account := findSessionAccountByID(snapshot, accountID)
		if account == nil {
			return uerror.New(pb.ErrorCode_RESOURCE_NOT_FOUND, "查询账号失败: 账号不存在")
		}
		result = accountViewFromModel(account)
		return nil
	})
	if err != nil {
		return AccountView{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return AccountView{}, err
	}
	return result, nil
}

// QueryAccountBindings 在权威只读快照内返回账号当前绑定版本与升序组 ID 集合。
func (s *QueryService) QueryAccountBindings(
	ctx context.Context,
	caller QueryCaller,
	accountID string,
) (AccountBindingsView, error) {
	if !isOpaqueHexID(accountID) {
		return AccountBindingsView{}, invalidQueryID("account_id")
	}
	var result AccountBindingsView
	err := s.withReadView(ctx, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
		_ ITenantTransaction,
	) error {
		if _, authErr := s.authorizeQuery(
			snapshot, caller, PermissionViewAccountPermissions,
		); authErr != nil {
			return authErr
		}
		account := findSessionAccountByID(snapshot, accountID)
		if account == nil {
			return uerror.New(pb.ErrorCode_RESOURCE_NOT_FOUND, "查询账号绑定失败: 账号不存在")
		}
		groupIDs := make([]string, 0)
		for _, member := range snapshot.GroupMembers {
			if member != nil && member.TenantKey == snapshot.TenantKey &&
				member.AccountId == accountID {
				groupIDs = append(groupIDs, member.GroupId)
			}
		}
		result = AccountBindingsView{
			BindingVersion: account.BindingVersion,
			GroupIDs:       sortedQueryUniqueStrings(groupIDs),
		}
		return nil
	})
	if err != nil {
		return AccountBindingsView{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return AccountBindingsView{}, err
	}
	return result, nil
}

// QueryGroups 在权威只读快照内按查看角色权限分页返回角色组摘要。
func (s *QueryService) QueryGroups(
	ctx context.Context,
	caller QueryCaller,
	page PageRequest,
) (RoleGroupPage, error) {
	normalized, err := normalizeQueryPage(page)
	if err != nil {
		return RoleGroupPage{}, err
	}
	var result RoleGroupPage
	err = s.withReadView(ctx, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
		_ ITenantTransaction,
	) error {
		if _, authErr := s.authorizeQuery(
			snapshot, caller, PermissionViewRolePermissions,
		); authErr != nil {
			return authErr
		}
		groups := make([]*pb.AdminRoleGroupModel, 0, len(snapshot.RoleGroups))
		for _, group := range snapshot.RoleGroups {
			if group != nil && group.TenantKey == snapshot.TenantKey {
				groups = append(groups, group)
			}
		}
		sortQueryRoleGroups(groups)
		start, end := queryPageWindow(len(groups), normalized)
		items := make([]RoleGroupView, 0, end-start)
		for _, group := range groups[start:end] {
			items = append(items, roleGroupViewFromModel(group))
		}
		result = RoleGroupPage{
			Items:    items,
			Total:    int64(len(groups)),
			Page:     normalized.Page,
			PageSize: normalized.PageSize,
		}
		return nil
	})
	if err != nil {
		return RoleGroupPage{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return RoleGroupPage{}, err
	}
	return result, nil
}

// sortQueryRoleGroups 按创建时间微秒降序、角色组 ID 降序排序，使同一秒内也有稳定分页键。
func sortQueryRoleGroups(groups []*pb.AdminRoleGroupModel) {
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].CreatedAt != groups[j].CreatedAt {
			return groups[i].CreatedAt > groups[j].CreatedAt
		}
		return groups[i].Id > groups[j].Id
	})
}

// QueryGroup 在权威只读快照内按查看角色权限返回一个角色组及其排序后的关联名单。
func (s *QueryService) QueryGroup(
	ctx context.Context,
	caller QueryCaller,
	groupID string,
) (RoleGroupDetailView, error) {
	if !isOpaqueHexID(groupID) {
		return RoleGroupDetailView{}, invalidQueryID("group_id")
	}
	var result RoleGroupDetailView
	err := s.withReadView(ctx, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
		_ ITenantTransaction,
	) error {
		if _, authErr := s.authorizeQuery(
			snapshot, caller, PermissionViewRolePermissions,
		); authErr != nil {
			return authErr
		}
		group := findQueryRoleGroup(snapshot, groupID)
		if group == nil {
			return uerror.New(pb.ErrorCode_RESOURCE_NOT_FOUND, "查询角色组失败: 角色组不存在")
		}
		result = roleGroupDetailFromSnapshot(snapshot, group)
		return nil
	})
	if err != nil {
		return RoleGroupDetailView{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return RoleGroupDetailView{}, err
	}
	return result, nil
}

// findQueryRoleGroup 在当前租户权威快照中按稳定 ID 定位角色组。
func findQueryRoleGroup(
	snapshot *AuthoritativeSnapshot,
	groupID string,
) *pb.AdminRoleGroupModel {
	for _, group := range snapshot.RoleGroups {
		if group != nil && group.TenantKey == snapshot.TenantKey && group.Id == groupID {
			return group
		}
	}
	return nil
}

// QueryAudit 在权威只读快照内按查看账号权限分页返回历史审计，目标删除后仍可查询。
func (s *QueryService) QueryAudit(
	ctx context.Context,
	caller QueryCaller,
	page PageRequest,
) (AuditPage, error) {
	normalized, err := normalizeQueryPage(page)
	if err != nil {
		return AuditPage{}, err
	}
	var result AuditPage
	err = s.withReadView(ctx, func(
		ctx context.Context,
		snapshot *AuthoritativeSnapshot,
		tx ITenantTransaction,
	) error {
		if _, authErr := s.authorizeQuery(
			snapshot, caller, PermissionViewAccountPermissions,
		); authErr != nil {
			return authErr
		}
		auditPage, pageErr := queryAuditPage(ctx, snapshot, tx, normalized)
		if pageErr != nil {
			return pageErr
		}
		result = auditPage
		return nil
	})
	if err != nil {
		return AuditPage{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return AuditPage{}, err
	}
	return result, nil
}

// queryAuditPage 在同一只读事务内读取、按租户筛选、稳定排序并切出历史审计页。
func queryAuditPage(
	ctx context.Context,
	snapshot *AuthoritativeSnapshot,
	tx ITenantTransaction,
	page PageRequest,
) (AuditPage, error) {
	reader, ok := tx.(IAuditReader)
	if !ok {
		return AuditPage{}, uerror.New(
			pb.ErrorCode_INTERNAL,
			"查询审计失败: 权威事务未提供历史审计读取原语",
		)
	}
	audits, err := reader.ListTenantAudits(ctx, snapshot.TenantKey)
	if err != nil {
		return AuditPage{}, err
	}
	filtered := make([]*pb.AdminAuditModel, 0, len(audits))
	for _, audit := range audits {
		if audit != nil && audit.TenantKey == snapshot.TenantKey {
			filtered = append(filtered, audit)
		}
	}
	sortQueryAudits(filtered)
	start, end := queryPageWindow(len(filtered), page)
	items := make([]AuditView, 0, end-start)
	for _, audit := range filtered[start:end] {
		items = append(items, auditViewFromModel(audit))
	}
	return AuditPage{
		Items:    items,
		Total:    int64(len(filtered)),
		Page:     page.Page,
		PageSize: page.PageSize,
	}, nil
}

// sortQueryAudits 按发生时间微秒降序、审计 ID 降序排序，使同一秒内也有稳定分页键。
func sortQueryAudits(audits []*pb.AdminAuditModel) {
	sort.Slice(audits, func(i, j int) bool {
		if audits[i].OccurredAt != audits[j].OccurredAt {
			return audits[i].OccurredAt > audits[j].OccurredAt
		}
		return audits[i].Id > audits[j].Id
	})
}

// QuerySelf 在权威只读快照内返回当前会话所属账号的本人资料与实时有效权限。
func (s *QueryService) QuerySelf(
	ctx context.Context,
	caller QueryCaller,
) (SelfView, error) {
	var result SelfView
	err := s.withReadView(ctx, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
		_ ITenantTransaction,
	) error {
		actor, authErr := s.authorizeQuery(snapshot, caller, "")
		if authErr != nil {
			return authErr
		}
		result = SelfView{
			AccountID:   actor.account.Id,
			UnionID:     actor.account.UnionId,
			Name:        actor.account.Name,
			AvatarURL:   actor.account.AvatarUrl,
			Department:  actor.account.Department,
			JobTitle:    actor.account.JobTitle,
			Permissions: sortedQueryPermissions(actor.permissions),
		}
		return nil
	})
	if err != nil {
		return SelfView{}, err
	}
	if err := s.recordQueryActivity(ctx, caller); err != nil {
		return SelfView{}, err
	}
	return result, nil
}

// accountViewFromModel 把持久化账号映射为只读视图；超管仅取当前已确认有效资格。
func accountViewFromModel(account *pb.AdminAccountModel) AccountView {
	if account == nil {
		return AccountView{}
	}
	return AccountView{
		AccountID:        account.Id,
		UnionID:          account.UnionId,
		Name:             account.Name,
		AvatarURL:        account.AvatarUrl,
		Department:       account.Department,
		JobTitle:         account.JobTitle,
		ManuallyDisabled: account.ManuallyDisabled,
		SuperAdmin: account.SuperAdminState ==
			pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE,
		BindingVersion: account.BindingVersion,
		LastVerifiedAt: queryUnixSeconds(account.LastVerifiedAt),
		CreatedAt:      queryUnixSeconds(account.CreatedAt),
		UpdatedAt:      queryUnixSeconds(account.UpdatedAt),
	}
}

// roleGroupViewFromModel 把持久化角色组映射为只读摘要；内置判定只取稳定内置标识。
func roleGroupViewFromModel(group *pb.AdminRoleGroupModel) RoleGroupView {
	if group == nil {
		return RoleGroupView{}
	}
	return RoleGroupView{
		GroupID:           group.Id,
		Name:              group.Name,
		BuiltIn:           group.BuiltinKey != "",
		Enabled:           group.Enabled,
		PermissionVersion: group.PermissionVersion,
		DelegationVersion: group.DelegationVersion,
		CreatedAt:         queryUnixSeconds(group.CreatedAt),
		UpdatedAt:         queryUnixSeconds(group.UpdatedAt),
	}
}

// roleGroupDetailFromSnapshot 汇总同一快照内该组的权限项、成员与委派名单并排序去重。
func roleGroupDetailFromSnapshot(
	snapshot *AuthoritativeSnapshot,
	group *pb.AdminRoleGroupModel,
) RoleGroupDetailView {
	summary := roleGroupViewFromModel(group)
	permissionIDs := make([]string, 0)
	for _, permission := range snapshot.GroupPermissions {
		if permission != nil && permission.TenantKey == snapshot.TenantKey &&
			permission.GroupId == group.Id {
			permissionIDs = append(permissionIDs, permission.PermissionId)
		}
	}
	memberIDs := make([]string, 0)
	for _, member := range snapshot.GroupMembers {
		if member != nil && member.TenantKey == snapshot.TenantKey &&
			member.GroupId == group.Id {
			memberIDs = append(memberIDs, member.AccountId)
		}
	}
	delegateIDs := make([]string, 0)
	for _, delegate := range snapshot.GroupDelegates {
		if delegate != nil && delegate.TenantKey == snapshot.TenantKey &&
			delegate.GroupId == group.Id {
			delegateIDs = append(delegateIDs, delegate.AccountId)
		}
	}
	return RoleGroupDetailView{
		GroupID:            summary.GroupID,
		Name:               summary.Name,
		BuiltIn:            summary.BuiltIn,
		Enabled:            summary.Enabled,
		PermissionVersion:  summary.PermissionVersion,
		DelegationVersion:  summary.DelegationVersion,
		PermissionIDs:      sortedQueryUniqueStrings(permissionIDs),
		MemberAccountIDs:   sortedQueryUniqueStrings(memberIDs),
		DelegateAccountIDs: sortedQueryUniqueStrings(delegateIDs),
		CreatedAt:          summary.CreatedAt,
		UpdatedAt:          summary.UpdatedAt,
	}
}

// auditViewFromModel 把持久化审计映射为只读条目，快照文本不做改写或补造。
func auditViewFromModel(audit *pb.AdminAuditModel) AuditView {
	if audit == nil {
		return AuditView{}
	}
	return AuditView{
		AuditID:        audit.Id,
		Source:         audit.Source,
		ActorType:      audit.ActorType,
		ActorID:        audit.ActorId,
		Action:         audit.Action,
		TargetType:     audit.TargetType,
		TargetID:       audit.TargetId,
		BeforeSnapshot: audit.BeforeSnapshot,
		AfterSnapshot:  audit.AfterSnapshot,
		OccurredAt:     queryUnixSeconds(audit.OccurredAt),
		TraceID:        audit.TraceId,
	}
}

// sortedQueryPermissions 返回仅含七项已登记权限、按字典序升序且不重复的切片。
func sortedQueryPermissions(permissions PermissionSet) []Permission {
	out := make([]Permission, 0, len(permissions))
	for permission := range permissions {
		if isKnownMutationPermission(permission) {
			out = append(out, permission)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// queryUnixSeconds 把持久化 UTC 微秒换算为对外的 UTC Unix 秒。
func queryUnixSeconds(micros int64) int64 {
	return time.UnixMicro(micros).UTC().Unix()
}

// sortedQueryUniqueStrings 返回去重并按字典序升序的字符串副本；空输入返回非 nil 空切片。
func sortedQueryUniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// invalidQueryID 为非法内部标识返回统一的 INVALID_REQUEST 错误。
func invalidQueryID(field string) error {
	return uerror.New(
		pb.ErrorCode_INVALID_REQUEST,
		"查询参数无效: "+field+" 必须是 32 位小写十六进制",
	)
}
