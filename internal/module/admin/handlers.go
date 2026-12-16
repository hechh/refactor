package admin

// 本文件实现 admin 模块的协议转换层：把已验 BFF 请求视图转换为业务用例输入，
// 把用例结果转换为生成 ProtoJSON 响应，并复用统一响应器映射业务错误。
// 路径参数与分页查询来自安全链路写入的 handler.IRequestView，不回退读取 gin 原始输入；
// 本层不做业务授权裁决，仅在入口按 Method+注册路径执行路由权限表并发起用例。

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// handleFeishuEvent 把独立飞书回调委托给供应商协议服务并原样写出其确认回执，不复用 BFF 信封。
func (m *Module) handleFeishuEvent(c *gin.Context) {
	if m == nil || m.events == nil || c.Request == nil {
		c.Data(http.StatusInternalServerError, "application/json; charset=utf-8",
			[]byte(`{"code":500,"msg":"飞书事件处理失败"}`))
		return
	}
	result, err := m.events.HandleFeishuEvent(c.Request.Context(), c.Request)
	if err != nil && m.logger != nil {
		m.logger.Error("处理飞书回调失败", "error", err)
	}
	status := result.StatusCode
	body := result.Body
	if status < 100 || status > 599 || len(body) == 0 {
		status = http.StatusInternalServerError
		body = []byte(`{"code":500,"msg":"飞书事件处理失败"}`)
	}
	c.Data(status, "application/json; charset=utf-8", body)
}

// requireView 只从当前上下文已有的已验请求视图中读取路径与查询，缺失时视为内部装配错误。
func (m *Module) requireView(c *gin.Context) (handler.IRequestView, error) {
	for _, value := range c.Keys {
		if view, ok := value.(handler.IRequestView); ok && view != nil {
			return view, nil
		}
	}
	return nil, uerror.New(pb.ErrorCode_INTERNAL, "请求缺少已验视图")
}

// requireFence 从框架最小请求上下文中取出安全门签发的不透明栅栏；缺失即安全状态不可用。
func (m *Module) requireFence(c *gin.Context) (*SecurityFence, error) {
	requestContext, ok := middleware.RequestContextFrom(c)
	if !ok {
		return nil, securityUnavailable("请求上下文缺失")
	}
	fence, ok := requestContext.Fence.(*SecurityFence)
	if !ok || fence == nil {
		return nil, securityUnavailable("请求栅栏缺失")
	}
	return fence, nil
}

// validatedPurpose 读取中间件已验签名覆盖的 purpose，并按注册路由核对允许取值的用途组合。
// login/refresh 只接受本身用途，其余已登录业务路由只接受 background 或 interactive。
func (m *Module) validatedPurpose(c *gin.Context) (ActivityPurpose, error) {
	requestContext, ok := middleware.RequestContextFrom(c)
	if !ok {
		return "", securityUnavailable("请求上下文缺失")
	}
	purpose := ActivityPurpose(requestContext.Purpose)
	if !routeAllowsPurpose(c.FullPath(), purpose) {
		return "", bffInvalidRequest("请求用途与注册路由不匹配")
	}
	return purpose, nil
}

// routeAllowsPurpose 是 Q-09 路由与用途匹配规则的唯一判定点。
func routeAllowsPurpose(routePath string, purpose ActivityPurpose) bool {
	switch routePath {
	case BFFBasePath + "/login":
		return purpose == ActivityPurposeLogin
	case BFFBasePath + "/refresh":
		return purpose == ActivityPurposeRefresh
	default:
		return purpose == ActivityPurposeInteractive || purpose == ActivityPurposeBackground
	}
}

// securityUnavailable 构造安全状态不可用的内部语义拒绝，公开文案由统一错误映射固定。
func securityUnavailable(detail string) error {
	return uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "请求安全栅栏无效: "+detail)
}

// routeBearer 只从 Authorization 头提取非空 Bearer 凭证，不接受 Cookie 或其他来源。
func routeBearer(authorization string) (string, bool) {
	parts := strings.Fields(authorization)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

// authenticatedCaller 为已登录入口建立最小会话身份与请求栅栏；认证错误保留原业务码链。
// 若组合根在 Ingress 之后追加了框架 Session 中间件，则复用其已写入上下文的最小身份；
// 否则由本模块使用同一安全栅栏调用 SessionService.Authenticate，保留 TOKEN_EXPIRED 等错误区分。
func (m *Module) authenticatedCaller(c *gin.Context) (QueryCaller, error) {
	purpose, err := m.validatedPurpose(c)
	if err != nil {
		return QueryCaller{}, err
	}
	fence, err := m.requireFence(c)
	if err != nil {
		return QueryCaller{}, err
	}
	requestContext, _ := middleware.RequestContextFrom(c)
	session := AuthenticatedSession{}
	identity := requestContext.Identity
	if identity.TenantKey == m.tenantKey && identity.TenantKey != "" &&
		identity.AccountID != "" && identity.SessionID != "" {
		session = AuthenticatedSession{
			TenantKey: identity.TenantKey,
			AccountID: identity.AccountID,
			SessionID: identity.SessionID,
		}
	} else {
		bearer, ok := routeBearer(c.GetHeader("Authorization"))
		if !ok {
			return QueryCaller{}, uerror.New(pb.ErrorCode_INVALID_CREDENTIAL, "缺少 Bearer 访问凭证")
		}
		verified, authErr := m.Authenticate(
			withSecurityFence(c.Request.Context(), fence), bearer,
		)
		if authErr != nil {
			return QueryCaller{}, authErr
		}
		if verified.TenantKey != m.tenantKey || verified.AccountID == "" || verified.SessionID == "" {
			return QueryCaller{}, uerror.New(pb.ErrorCode_INVALID_CREDENTIAL, "访问凭证未能建立会话身份")
		}
		session = AuthenticatedSession{
			TenantKey: verified.TenantKey,
			AccountID: verified.AccountID,
			SessionID: verified.SessionID,
		}
	}
	return QueryCaller{
		Session: session,
		Fence:   fence,
		Purpose: purpose,
	}, nil
}

// authorizeRouteAccess 按 Method+注册路径权限表检查当前有效权限；无权限要求的路由直接放行。
// 权限来自 QuerySelf 在权威只读快照内按当前会话重新计算的结果，拒绝时无成功活动记账。
func (m *Module) authorizeRouteAccess(c *gin.Context, caller QueryCaller) error {
	permission, ok := routePermission(c.Request.Method, c.FullPath())
	if !ok {
		return uerror.New(pb.ErrorCode_INTERNAL, "路由未登记 Method+Path 权限")
	}
	if permission == "" {
		return nil
	}
	// 权限探针固定使用后台用途，不推进任何会话活动；真正业务调用的用途由调用者实际传入。
	self, err := m.queries.QuerySelf(c.Request.Context(), QueryCaller{
		Session: caller.Session,
		Fence:   caller.Fence,
		Purpose: ActivityPurposeBackground,
	})
	if err != nil {
		return err
	}
	if !NewPermissionSet(self.Permissions...).Contains(permission) {
		return uerror.New(pb.ErrorCode_FORBIDDEN, "缺少路由所需管理权限: "+string(permission))
	}
	return nil
}

// ensureEmptyQuery 拒绝对不接受查询字段的路由提交未登记查询，避免签名与绑定之间产生二义输入。
func (m *Module) ensureEmptyQuery(c *gin.Context) error {
	view, err := m.requireView(c)
	if err != nil {
		return err
	}
	for name := range view.Query() {
		return bffInvalidRequest("请求不允许查询参数: " + name)
	}
	return nil
}

// bffInvalidRequest 构造业务 INVALID_REQUEST，公开消息由统一映射替换为固定兼容文案。
func bffInvalidRequest(detail string) error {
	return uerror.New(pb.ErrorCode_INVALID_REQUEST, "BFF 请求参数无效: "+detail)
}

// pageRequest 从已验查询视图读取分页字段；非分页路由传入的查询由 ensureEmptyQuery 拒绝。
func (m *Module) pageRequest(c *gin.Context) (PageRequest, error) {
	view, err := m.requireView(c)
	if err != nil {
		return PageRequest{}, err
	}
	return pageRequestFromQuery(view.Query())
}

// pageRequestFromQuery 按 Q-09 冻结语义解析 page 与 page_size，拒绝未知字段、重复值与非法数值。
func pageRequestFromQuery(query url.Values) (PageRequest, error) {
	page := 0
	pageSize := 0
	for name, values := range query {
		switch name {
		case "page":
			parsed, err := pageQueryValue(name, values)
			if err != nil {
				return PageRequest{}, err
			}
			page = parsed
		case "page_size":
			parsed, err := pageQueryValue(name, values)
			if err != nil {
				return PageRequest{}, err
			}
			pageSize = parsed
		default:
			return PageRequest{}, bffInvalidRequest("不允许的查询参数: " + name)
		}
	}
	return normalizeQueryPage(PageRequest{Page: page, PageSize: pageSize})
}

// pageQueryValue 要求分页查询恰有一个 32 位十进制整数；缺省由调用方保留零值默认语义。
func pageQueryValue(name string, values []string) (int, error) {
	if len(values) != 1 {
		return 0, bffInvalidRequest("查询参数必须唯一: " + name)
	}
	parsed, err := strconv.ParseInt(values[0], 10, 32)
	if err != nil {
		return 0, bffInvalidRequest("查询参数不是合法整数: " + name)
	}
	return int(parsed), nil
}

// pathParam 从已验路径视图读取并校验 32 位小写十六进制内部 ID 参数。
func (m *Module) pathParam(c *gin.Context, name string) (string, error) {
	view, err := m.requireView(c)
	if err != nil {
		return "", err
	}
	value, exists := view.PathParams()[name]
	if !exists || value == "" {
		return "", bffInvalidRequest("缺少路径参数: " + name)
	}
	if !isOpaqueHexID(value) {
		return "", bffInvalidRequest("路径参数不是 32 位小写十六进制: " + name)
	}
	return value, nil
}

// mutationCaller 把会话入口已验证的会话与栅栏转换为管理写入调用者，并携带当前链路标识。
func (m *Module) mutationCaller(c *gin.Context, caller QueryCaller) MutationCaller {
	return MutationCaller{
		Session: caller.Session,
		Fence:   caller.Fence,
		TraceID: handler.TraceID(c),
	}
}

// recordSuccessfulWrite 在管理写入确认成功后再提交交互活动记账；记账失败只记录日志，不改写已成功结果。
func (m *Module) recordSuccessfulWrite(c *gin.Context, caller QueryCaller) {
	if caller.Purpose != ActivityPurposeInteractive {
		return
	}
	if _, err := m.sessions.RecordActivity(c.Request.Context(), ActivityRequest{
		SessionID: caller.Session.SessionID,
		Fence:     caller.Fence,
		Purpose:   caller.Purpose,
		Succeeded: true,
	}); err != nil && m.logger != nil {
		m.logger.Error(
			"管理写入成功后活动记账失败",
			"trace_id", handler.TraceID(c),
			"error", err,
		)
	}
}

// accountToProto 把只读账号视图转换为生成的 AdminAccount 响应结构。
func accountToProto(view AccountView) *pb.AdminAccount {
	return &pb.AdminAccount{
		AccountId:        view.AccountID,
		UnionId:          view.UnionID,
		Name:             view.Name,
		AvatarUrl:        view.AvatarURL,
		Department:       view.Department,
		JobTitle:         view.JobTitle,
		ManuallyDisabled: view.ManuallyDisabled,
		SuperAdmin:       view.SuperAdmin,
		BindingVersion:   view.BindingVersion,
		LastVerifiedAt:   view.LastVerifiedAt,
		CreatedAt:        view.CreatedAt,
		UpdatedAt:        view.UpdatedAt,
	}
}

// roleGroupSummaryToProto 把角色组摘要视图转换为生成响应结构。
func roleGroupSummaryToProto(view RoleGroupView) *pb.AdminRoleGroupSummary {
	return &pb.AdminRoleGroupSummary{
		GroupId:           view.GroupID,
		Name:              view.Name,
		BuiltIn:           view.BuiltIn,
		Enabled:           view.Enabled,
		PermissionVersion: view.PermissionVersion,
		DelegationVersion: view.DelegationVersion,
		CreatedAt:         view.CreatedAt,
		UpdatedAt:         view.UpdatedAt,
	}
}

// roleGroupDetailToProto 把角色组详情视图转换为生成响应结构，成员与委派名单保持只读。
func roleGroupDetailToProto(view RoleGroupDetailView) *pb.AdminRoleGroupDetail {
	permissionIDs := append([]string(nil), view.PermissionIDs...)
	memberAccountIDs := append([]string(nil), view.MemberAccountIDs...)
	delegateAccountIDs := append([]string(nil), view.DelegateAccountIDs...)
	return &pb.AdminRoleGroupDetail{
		GroupId:            view.GroupID,
		Name:               view.Name,
		BuiltIn:            view.BuiltIn,
		Enabled:            view.Enabled,
		PermissionVersion:  view.PermissionVersion,
		DelegationVersion:  view.DelegationVersion,
		PermissionIds:      permissionIDs,
		MemberAccountIds:   memberAccountIDs,
		DelegateAccountIds: delegateAccountIDs,
		CreatedAt:          view.CreatedAt,
		UpdatedAt:          view.UpdatedAt,
	}
}

// auditToProto 把历史审计只读视图转换为生成响应结构。
func auditToProto(view AuditView) *pb.AdminAudit {
	return &pb.AdminAudit{
		AuditId:        view.AuditID,
		Source:         view.Source,
		ActorType:      view.ActorType,
		ActorId:        view.ActorID,
		Action:         view.Action,
		TargetType:     view.TargetType,
		TargetId:       view.TargetID,
		BeforeSnapshot: view.BeforeSnapshot,
		AfterSnapshot:  view.AfterSnapshot,
		OccurredAt:     view.OccurredAt,
		TraceId:        view.TraceID,
	}
}

// permissionStrings 把稳定权限集合转换为响应字符串切片，保持用例返回的排序。
func permissionStrings(values []Permission) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, string(value))
	}
	return out
}

// permissionValues 把请求中的权限标识转换为领域值；合法性与重复校验仍由写入用例裁决。
func permissionValues(values []string) []Permission {
	out := make([]Permission, 0, len(values))
	for _, value := range values {
		out = append(out, Permission(value))
	}
	return out
}

// handleLogin 把签名保护的短期声明交给会话用例裁决；传输签名不代替租户、时刻与消费校验。
func (m *Module) handleLogin(c *gin.Context, req *pb.AdminLoginReq, rsp *pb.AdminLoginRsp) error {
	if _, err := m.validatedPurpose(c); err != nil {
		return err
	}
	fence, err := m.requireFence(c)
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	credentials, err := m.sessions.Login(c.Request.Context(), LoginDeclaration{
		TenantKey:       req.TenantKey,
		UnionID:         req.UnionId,
		LoginResultID:   req.LoginResultId,
		AuthenticatedAt: time.Unix(req.AuthenticatedAt, 0).UTC(),
		Fence:           fence,
		TraceID:         handler.TraceID(c),
	})
	if err != nil {
		return err
	}
	rsp.AccessToken = credentials.AccessToken
	rsp.RefreshToken = credentials.RefreshToken
	rsp.SessionId = credentials.SessionID
	rsp.AccessTokenExpiresAt = credentials.AccessTokenExpiresAt.Unix()
	rsp.LastQualifiedActivityAt = credentials.LastQualifiedActivityAt.Unix()
	rsp.AbsoluteExpiresAt = credentials.AbsoluteExpiresAt.Unix()
	return nil
}

// handleRefresh 在无会话但已有安全门栅栏的入口执行刷新轮换、同尝试取回或重用吊销。
func (m *Module) handleRefresh(c *gin.Context, req *pb.AdminRefreshReq, rsp *pb.AdminRefreshRsp) error {
	if _, err := m.validatedPurpose(c); err != nil {
		return err
	}
	fence, err := m.requireFence(c)
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	credentials, err := m.sessions.Refresh(
		c.Request.Context(), req.RefreshToken, req.RefreshAttemptId, fence,
	)
	if err != nil {
		return err
	}
	rsp.AccessToken = credentials.AccessToken
	rsp.RefreshToken = credentials.RefreshToken
	rsp.SessionId = credentials.SessionID
	rsp.RefreshAttemptId = credentials.RefreshAttemptID
	rsp.AccessTokenExpiresAt = credentials.AccessTokenExpiresAt.Unix()
	rsp.LastQualifiedActivityAt = credentials.LastQualifiedActivityAt.Unix()
	rsp.AbsoluteExpiresAt = credentials.AbsoluteExpiresAt.Unix()
	return nil
}

// handleLogout 只吊销 Authorization Bearer 对应的当前会话，不影响同账号其他会话。
func (m *Module) handleLogout(c *gin.Context, _ *pb.AdminLogoutReq, _ *pb.AdminLogoutRsp) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	bearer, ok := routeBearer(c.GetHeader("Authorization"))
	if !ok {
		return uerror.New(pb.ErrorCode_INVALID_CREDENTIAL, "缺少 Bearer 访问凭证")
	}
	return m.sessions.Logout(c.Request.Context(), bearer, caller.Fence)
}

// handleProfile 返回当前会话所属账号的本人资料。
func (m *Module) handleProfile(c *gin.Context, _ *pb.AdminProfileReq, rsp *pb.AdminProfileRsp) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	self, err := m.queries.QuerySelf(c.Request.Context(), caller)
	if err != nil {
		return err
	}
	rsp.AccountId = self.AccountID
	rsp.UnionId = self.UnionID
	rsp.Name = self.Name
	rsp.AvatarUrl = self.AvatarURL
	rsp.Department = self.Department
	rsp.JobTitle = self.JobTitle
	return nil
}

// handleEffectivePermissions 返回当前会话在权威快照内计算出的七项有效权限。
func (m *Module) handleEffectivePermissions(
	c *gin.Context,
	_ *pb.AdminEffectivePermissionsReq,
	rsp *pb.AdminEffectivePermissionsRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	self, err := m.queries.QuerySelf(c.Request.Context(), caller)
	if err != nil {
		return err
	}
	rsp.Permissions = permissionStrings(self.Permissions)
	return nil
}

// handleListAccounts 返回账号稳定分页只读列表。
func (m *Module) handleListAccounts(c *gin.Context, _ *pb.AdminListAccountsReq, rsp *pb.AdminListAccountsRsp) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	page, err := m.pageRequest(c)
	if err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	result, err := m.queries.QueryAccounts(c.Request.Context(), caller, page)
	if err != nil {
		return err
	}
	items := make([]*pb.AdminAccount, 0, len(result.Items))
	for _, item := range result.Items {
		items = append(items, accountToProto(item))
	}
	rsp.Items = items
	rsp.Total = result.Total
	rsp.Page = int32(result.Page)
	rsp.PageSize = int32(result.PageSize)
	return nil
}

// handleGetAccount 返回单个账号只读视图。
func (m *Module) handleGetAccount(c *gin.Context, _ *pb.AdminGetAccountReq, rsp *pb.AdminGetAccountRsp) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	accountID, err := m.pathParam(c, "account_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	result, err := m.queries.QueryAccount(c.Request.Context(), caller, accountID)
	if err != nil {
		return err
	}
	rsp.Account = accountToProto(result)
	return nil
}

// handleGetAccountBindings 返回账号当前绑定版本与升序组 ID 集合。
func (m *Module) handleGetAccountBindings(
	c *gin.Context,
	_ *pb.AdminGetAccountBindingsReq,
	rsp *pb.AdminGetAccountBindingsRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	accountID, err := m.pathParam(c, "account_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	result, err := m.queries.QueryAccountBindings(c.Request.Context(), caller, accountID)
	if err != nil {
		return err
	}
	rsp.BindingVersion = result.BindingVersion
	rsp.GroupIds = append([]string(nil), result.GroupIDs...)
	return nil
}

// handleReplaceAccountBindings 以整份绑定差集替换账号角色组绑定并返回新版本。
func (m *Module) handleReplaceAccountBindings(
	c *gin.Context,
	req *pb.AdminReplaceAccountBindingsReq,
	rsp *pb.AdminReplaceAccountBindingsRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	accountID, err := m.pathParam(c, "account_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	newVersion, err := m.mutations.ReplaceBindings(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		ReplaceBindingsInput{
			AccountID:      accountID,
			BindingVersion: req.BindingVersion,
			AddGroupIDs:    append([]string(nil), req.AddGroupIds...),
			RemoveGroupIDs: append([]string(nil), req.RemoveGroupIds...),
		},
	)
	if err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	rsp.BindingVersion = newVersion
	return nil
}

// handleSetAccountEnabled 人工启停目标账号并返回空成功响应。
func (m *Module) handleSetAccountEnabled(
	c *gin.Context,
	req *pb.AdminSetAccountEnabledReq,
	_ *pb.AdminSetAccountEnabledRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	accountID, err := m.pathParam(c, "account_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	if err := m.mutations.SetAccountEnabled(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		SetAccountEnabledInput{AccountID: accountID, Enabled: req.Enabled},
	); err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	return nil
}

// handleListRoleGroups 返回角色组稳定分页摘要列表。
func (m *Module) handleListRoleGroups(
	c *gin.Context,
	_ *pb.AdminListRoleGroupsReq,
	rsp *pb.AdminListRoleGroupsRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	page, err := m.pageRequest(c)
	if err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	result, err := m.queries.QueryGroups(c.Request.Context(), caller, page)
	if err != nil {
		return err
	}
	items := make([]*pb.AdminRoleGroupSummary, 0, len(result.Items))
	for _, item := range result.Items {
		items = append(items, roleGroupSummaryToProto(item))
	}
	rsp.Items = items
	rsp.Total = result.Total
	rsp.Page = int32(result.Page)
	rsp.PageSize = int32(result.PageSize)
	return nil
}

// handleCreateRoleGroup 新建普通角色组并返回服务端生成的组 ID。
func (m *Module) handleCreateRoleGroup(
	c *gin.Context,
	req *pb.AdminCreateRoleGroupReq,
	rsp *pb.AdminCreateRoleGroupRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	groupID, err := m.mutations.CreateRole(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		CreateRoleInput{
			Name:        req.Name,
			Permissions: permissionValues(req.PermissionIds),
			Enabled:     req.Enabled,
		},
	)
	if err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	rsp.GroupId = groupID
	return nil
}

// handleGetRoleGroup 返回角色组只读详情，携带权限项、成员与委派名单。
func (m *Module) handleGetRoleGroup(
	c *gin.Context,
	_ *pb.AdminGetRoleGroupReq,
	rsp *pb.AdminGetRoleGroupRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	result, err := m.queries.QueryGroup(c.Request.Context(), caller, groupID)
	if err != nil {
		return err
	}
	rsp.Group = roleGroupDetailToProto(result)
	return nil
}

// handleUpdateRoleGroup 只编辑角色组展示名。
func (m *Module) handleUpdateRoleGroup(
	c *gin.Context,
	req *pb.AdminUpdateRoleGroupReq,
	_ *pb.AdminUpdateRoleGroupRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	if err := m.mutations.EditRole(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		EditRoleInput{GroupID: groupID, Name: req.Name},
	); err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	return nil
}

// handleDeleteRoleGroup 删除普通角色组；普通管理员仅可删除零绑定组，超管可连带解绑。
func (m *Module) handleDeleteRoleGroup(
	c *gin.Context,
	_ *pb.AdminDeleteRoleGroupReq,
	_ *pb.AdminDeleteRoleGroupRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	if err := m.mutations.DeleteRole(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		DeleteRoleInput{GroupID: groupID},
	); err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	return nil
}

// handleSetRoleGroupEnabled 启停普通角色组，停用只取消权限贡献并保留成员绑定。
func (m *Module) handleSetRoleGroupEnabled(
	c *gin.Context,
	req *pb.AdminSetRoleGroupEnabledReq,
	_ *pb.AdminSetRoleGroupEnabledRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	if err := m.mutations.SetRoleEnabled(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		SetRoleEnabledInput{GroupID: groupID, Enabled: req.Enabled},
	); err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	return nil
}

// handleCopyRoleGroup 复制普通源组为新组，新组权限项从源组复制、委派名单为空。
func (m *Module) handleCopyRoleGroup(
	c *gin.Context,
	req *pb.AdminCopyRoleGroupReq,
	rsp *pb.AdminCopyRoleGroupRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	newGroupID, err := m.mutations.CopyRole(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		CopyRoleInput{SourceGroupID: groupID, Name: req.Name, Enabled: req.Enabled},
	)
	if err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	rsp.GroupId = newGroupID
	return nil
}

// handleReplaceRoleGroupPermissions 以整份目标集合替换角色组权限项并返回新版本。
func (m *Module) handleReplaceRoleGroupPermissions(
	c *gin.Context,
	req *pb.AdminReplaceRoleGroupPermissionsReq,
	rsp *pb.AdminReplaceRoleGroupPermissionsRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	newVersion, err := m.mutations.ReplaceGroupPermissions(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		ReplaceGroupPermissionsInput{
			GroupID:           groupID,
			PermissionVersion: req.PermissionVersion,
			Permissions:       permissionValues(req.PermissionIds),
		},
	)
	if err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	rsp.PermissionVersion = newVersion
	return nil
}

// handleReplaceRoleGroupDelegates 替换角色组「谁可分配」名单并返回新版本，仅有效超管可执行。
func (m *Module) handleReplaceRoleGroupDelegates(
	c *gin.Context,
	req *pb.AdminReplaceRoleGroupDelegatesReq,
	rsp *pb.AdminReplaceRoleGroupDelegatesRsp,
) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	groupID, err := m.pathParam(c, "group_id")
	if err != nil {
		return err
	}
	if err := m.ensureEmptyQuery(c); err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	newVersion, err := m.mutations.ReplaceDelegates(
		c.Request.Context(),
		m.mutationCaller(c, caller),
		ReplaceDelegatesInput{
			GroupID:            groupID,
			DelegationVersion:  req.DelegationVersion,
			DelegateAccountIDs: append([]string(nil), req.DelegateAccountIds...),
		},
	)
	if err != nil {
		return err
	}
	m.recordSuccessfulWrite(c, caller)
	rsp.DelegationVersion = newVersion
	return nil
}

// handleListAudits 返回历史审计稳定分页只读列表。
func (m *Module) handleListAudits(c *gin.Context, _ *pb.AdminListAuditsReq, rsp *pb.AdminListAuditsRsp) error {
	caller, err := m.authenticatedCaller(c)
	if err != nil {
		return err
	}
	page, err := m.pageRequest(c)
	if err != nil {
		return err
	}
	if err := m.authorizeRouteAccess(c, caller); err != nil {
		return err
	}
	result, err := m.queries.QueryAudit(c.Request.Context(), caller, page)
	if err != nil {
		return err
	}
	items := make([]*pb.AdminAudit, 0, len(result.Items))
	for _, item := range result.Items {
		items = append(items, auditToProto(item))
	}
	rsp.Items = items
	rsp.Total = result.Total
	rsp.Page = int32(result.Page)
	rsp.PageSize = int32(result.PageSize)
	return nil
}
