package admin

// 本文件显式注册后台模块的 BFF 与飞书路由：BFF 路由全部经过注入的安全门中间件并按
// Method+注册路径绑定权限；飞书回调只登记独立 POST 路径，不经过 BFF 消息协议或信封。

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

// BFFBasePath 是冻结的 BFF v1 版本化基础路径。
const BFFBasePath = "/bff/v1"

// BFFRoutePermission 描述一条已注册 BFF 路由的 Method、Gin 路径模板与所需权限。
// Path 使用 Gin 参数写法（:account_id/:group_id），与契约文档的 {account_id}/{group_id} 一一对应。
type BFFRoutePermission struct {
	Method          string     // 冻结 HTTP 方法，始终大写
	Path            string     // 注册到 Gin 的完整路径模板
	Permission      Permission // 所需七项管理权限之一；空值表示只要求有效会话
	RequiresSession bool       // 是否要求已认证会话；登录与刷新为 false
}

// _bffRoutePermissions 是冻结的 BFF v1 二十条路由权限表；注册结果必须与其逐项一致。
var _bffRoutePermissions = []BFFRoutePermission{
	{Method: http.MethodPost, Path: BFFBasePath + "/login", Permission: "", RequiresSession: false},
	{Method: http.MethodPost, Path: BFFBasePath + "/refresh", Permission: "", RequiresSession: false},
	{Method: http.MethodPost, Path: BFFBasePath + "/logout", Permission: "", RequiresSession: true},
	{Method: http.MethodGet, Path: BFFBasePath + "/me", Permission: "", RequiresSession: true},
	{Method: http.MethodGet, Path: BFFBasePath + "/me/permissions", Permission: "", RequiresSession: true},
	{
		Method:          http.MethodGet,
		Path:            BFFBasePath + "/accounts",
		Permission:      PermissionViewAccountPermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodGet,
		Path:            BFFBasePath + "/accounts/:account_id",
		Permission:      PermissionViewAccountPermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodGet,
		Path:            BFFBasePath + "/accounts/:account_id/bindings",
		Permission:      PermissionViewAccountPermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPut,
		Path:            BFFBasePath + "/accounts/:account_id/bindings",
		Permission:      PermissionAssignAccountPermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPost,
		Path:            BFFBasePath + "/accounts/:account_id/enabled",
		Permission:      PermissionAssignAccountPermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodGet,
		Path:            BFFBasePath + "/role-groups",
		Permission:      PermissionViewRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPost,
		Path:            BFFBasePath + "/role-groups",
		Permission:      PermissionCreateRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodGet,
		Path:            BFFBasePath + "/role-groups/:group_id",
		Permission:      PermissionViewRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPut,
		Path:            BFFBasePath + "/role-groups/:group_id",
		Permission:      PermissionEditRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodDelete,
		Path:            BFFBasePath + "/role-groups/:group_id",
		Permission:      PermissionDeleteRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPost,
		Path:            BFFBasePath + "/role-groups/:group_id/enabled",
		Permission:      PermissionEditRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPost,
		Path:            BFFBasePath + "/role-groups/:group_id/copy",
		Permission:      PermissionCopyRolePermissions,
		RequiresSession: true,
	},
	{
		Method:          http.MethodPut,
		Path:            BFFBasePath + "/role-groups/:group_id/permissions",
		Permission:      PermissionEditRolePermissions,
		RequiresSession: true,
	},
	{
		// 「谁可分配」名单只能由有效超管维护，不属于七项普通权限；
		// 入站只要求会话，是否可写由 MutationService 在生效边界按超管资格重新裁决。
		Method:          http.MethodPut,
		Path:            BFFBasePath + "/role-groups/:group_id/delegates",
		Permission:      "",
		RequiresSession: true,
	},
	{
		Method:          http.MethodGet,
		Path:            BFFBasePath + "/audits",
		Permission:      PermissionViewAccountPermissions,
		RequiresSession: true,
	},
}

// BFFRoutePermissions 返回冻结路由权限表的副本，调用方修改不会影响模块注册。
func BFFRoutePermissions() []BFFRoutePermission {
	cloned := make([]BFFRoutePermission, len(_bffRoutePermissions))
	copy(cloned, _bffRoutePermissions)
	return cloned
}

// routePermission 按 Method 与注册路径查找所需权限；未登记的路由返回 false。
func routePermission(method, path string) (Permission, bool) {
	for _, entry := range _bffRoutePermissions {
		if entry.Method == method && entry.Path == path {
			return entry.Permission, true
		}
	}
	return "", false
}

// RegisterBFF 在独立路由集的根上注册冻结的 BFF v1 路由：先挂接注入的安全门中间件，
// 再把 20 条 Method+Path 经统一处理器挂载。全部路由都经过同一 Ingress，不允许普通路由跳过。
func (m *Module) RegisterBFF(routes gin.IRoutes, ingress gin.HandlerFunc) error {
	if m == nil || m.responder == nil {
		return routeRegistrationError("模块或统一响应器未配置")
	}
	if routes == nil {
		return routeRegistrationError("BFF 路由接口不能为空")
	}
	if ingress == nil {
		return routeRegistrationError("BFF 安全门中间件不能为空")
	}
	if err := validateBFFRouteTable(); err != nil {
		return err
	}
	routes.Use(ingress)
	// 把已入站栅栏转交到请求 context，使按框架约定追加的认证中间件适配器能读取同一栅栏。
	routes.Use(m.forwardSecurityFence)

	registrations := []struct {
		method string
		path   string
		handle func(gin.IRoutes) error
	}{
		{http.MethodPost, BFFBasePath + "/login", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodPost, BFFBasePath+"/login", m.handleLogin)
		}},
		{http.MethodPost, BFFBasePath + "/refresh", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodPost, BFFBasePath+"/refresh", m.handleRefresh)
		}},
		{http.MethodPost, BFFBasePath + "/logout", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodPost, BFFBasePath+"/logout", m.handleLogout)
		}},
		{http.MethodGet, BFFBasePath + "/me", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodGet, BFFBasePath+"/me", m.handleProfile)
		}},
		{http.MethodGet, BFFBasePath + "/me/permissions", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodGet, BFFBasePath+"/me/permissions", m.handleEffectivePermissions,
			)
		}},
		{http.MethodGet, BFFBasePath + "/accounts", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodGet, BFFBasePath+"/accounts", m.handleListAccounts)
		}},
		{http.MethodGet, BFFBasePath + "/accounts/:account_id", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodGet, BFFBasePath+"/accounts/:account_id", m.handleGetAccount,
			)
		}},
		{http.MethodGet, BFFBasePath + "/accounts/:account_id/bindings", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodGet, BFFBasePath+"/accounts/:account_id/bindings", m.handleGetAccountBindings,
			)
		}},
		{http.MethodPut, BFFBasePath + "/accounts/:account_id/bindings", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPut, BFFBasePath+"/accounts/:account_id/bindings", m.handleReplaceAccountBindings,
			)
		}},
		{http.MethodPost, BFFBasePath + "/accounts/:account_id/enabled", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPost, BFFBasePath+"/accounts/:account_id/enabled", m.handleSetAccountEnabled,
			)
		}},
		{http.MethodGet, BFFBasePath + "/role-groups", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodGet, BFFBasePath+"/role-groups", m.handleListRoleGroups)
		}},
		{http.MethodPost, BFFBasePath + "/role-groups", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodPost, BFFBasePath+"/role-groups", m.handleCreateRoleGroup)
		}},
		{http.MethodGet, BFFBasePath + "/role-groups/:group_id", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodGet, BFFBasePath+"/role-groups/:group_id", m.handleGetRoleGroup,
			)
		}},
		{http.MethodPut, BFFBasePath + "/role-groups/:group_id", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPut, BFFBasePath+"/role-groups/:group_id", m.handleUpdateRoleGroup,
			)
		}},
		{http.MethodDelete, BFFBasePath + "/role-groups/:group_id", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodDelete, BFFBasePath+"/role-groups/:group_id", m.handleDeleteRoleGroup,
			)
		}},
		{http.MethodPost, BFFBasePath + "/role-groups/:group_id/enabled", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPost, BFFBasePath+"/role-groups/:group_id/enabled", m.handleSetRoleGroupEnabled,
			)
		}},
		{http.MethodPost, BFFBasePath + "/role-groups/:group_id/copy", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPost, BFFBasePath+"/role-groups/:group_id/copy", m.handleCopyRoleGroup,
			)
		}},
		{http.MethodPut, BFFBasePath + "/role-groups/:group_id/permissions", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPut, BFFBasePath+"/role-groups/:group_id/permissions", m.handleReplaceRoleGroupPermissions,
			)
		}},
		{http.MethodPut, BFFBasePath + "/role-groups/:group_id/delegates", func(r gin.IRoutes) error {
			return registerBFFRoute(
				r, m.responder, http.MethodPut, BFFBasePath+"/role-groups/:group_id/delegates", m.handleReplaceRoleGroupDelegates,
			)
		}},
		{http.MethodGet, BFFBasePath + "/audits", func(r gin.IRoutes) error {
			return registerBFFRoute(r, m.responder, http.MethodGet, BFFBasePath+"/audits", m.handleListAudits)
		}},
	}
	for _, registration := range registrations {
		if err := registration.handle(routes); err != nil {
			return err
		}
	}
	return nil
}

// registerBFFRoute 通过框架统一处理器注册一条路由，并把注册期错误转为 UNKNOWN 诊断。
func registerBFFRoute[Req any, Rsp any, P handler.IRspPtr[Rsp]](
	routes gin.IRoutes,
	responder *handler.ErrorResponder,
	method, path string,
	handle handler.Handler[Req, Rsp],
) error {
	if err := handler.Register[Req, Rsp, P](
		routes, handler.Route{Method: method, Path: path}, handle, responder,
	); err != nil {
		return routeRegistrationError("注册 %s %s 失败: %w", method, path, err)
	}
	return nil
}

// validateBFFRouteTable 检查冻结权限表内部没有重复、未知方法、未登记权限或越界路径。
func validateBFFRouteTable() error {
	seen := make(map[string]struct{}, len(_bffRoutePermissions))
	for _, entry := range _bffRoutePermissions {
		key := entry.Method + " " + entry.Path
		if _, duplicate := seen[key]; duplicate {
			return routeRegistrationError("权限表存在重复路由: %s", key)
		}
		seen[key] = struct{}{}
		if entry.Method != strings.ToUpper(entry.Method) || entry.Method == "" {
			return routeRegistrationError("权限表方法不是大写冻结值: %q", entry.Method)
		}
		if !strings.HasPrefix(entry.Path, BFFBasePath+"/") {
			return routeRegistrationError("权限表路径不在 %s 下: %s", BFFBasePath, entry.Path)
		}
		if entry.Permission != "" && !isKnownMutationPermission(entry.Permission) {
			return routeRegistrationError("权限表路由 %s 使用未登记权限: %q", key, entry.Permission)
		}
		if !entry.RequiresSession && entry.Method != http.MethodPost {
			return routeRegistrationError("只有登录与刷新可为无会话入口: %s", key)
		}
		if !entry.RequiresSession && entry.Path != BFFBasePath+"/login" && entry.Path != BFFBasePath+"/refresh" {
			return routeRegistrationError("只有登录与刷新可为无会话入口: %s", key)
		}
	}
	if len(seen) != 20 {
		return routeRegistrationError("冻结 BFF 路由数 = %d; want 20", len(seen))
	}
	return nil
}

// forwardSecurityFence 把 Ingress 写入的最小上下文中的不透明栅栏复制到请求 context，
// 使 IAuthenticator 适配器在框架追加认证中间件时能读取同一栅栏；它不解释栅栏内容。
func (m *Module) forwardSecurityFence(c *gin.Context) {
	if c.Request != nil {
		if requestContext, ok := middleware.RequestContextFrom(c); ok {
			if fence, ok := requestContext.Fence.(*SecurityFence); ok && fence != nil {
				c.Request = c.Request.WithContext(withSecurityFence(c.Request.Context(), fence))
			}
		}
	}
	c.Next()
}

// RegisterFeishu 在独立入口登记唯一 POST 回调路径；它不经过 BFF 安全门，也不复用 BFF 信封。
// callbackPath 必须是调用方配置的 Gin 自身应用回调路径，不能位于 BFF 版本命名空间下。
func (m *Module) RegisterFeishu(routes gin.IRoutes, callbackPath string) error {
	if m == nil || m.events == nil {
		return routeRegistrationError("飞书回调服务未配置")
	}
	if routes == nil {
		return routeRegistrationError("飞书路由接口不能为空")
	}
	if err := validateFeishuCallbackPath(callbackPath); err != nil {
		return err
	}
	routes.Handle(http.MethodPost, callbackPath, m.handleFeishuEvent)
	return nil
}

// validateFeishuCallbackPath 只接受精确的独立回调路径，拒绝参数通配与 BFF 命名空间混用。
func validateFeishuCallbackPath(path string) error {
	if path == "" || path == "/" || !strings.HasPrefix(path, "/") {
		return routeRegistrationError("飞书回调路径必须是以 / 开头的精确路径")
	}
	if strings.ContainsAny(path, ":*? \t\r\n") || strings.Contains(path, "//") {
		return routeRegistrationError("飞书回调路径不能包含参数、通配或空白")
	}
	if path == BFFBasePath || strings.HasPrefix(path, BFFBasePath+"/") {
		return routeRegistrationError("飞书回调路径不能位于 BFF 命名空间")
	}
	return nil
}

// routeRegistrationError 以框架 UNKNOWN 诊断注册期错误，不在启动阶段产生线上业务码。
func routeRegistrationError(format string, args ...any) error {
	return uerror.Errorf(packet.ErrorCode_UNKNOWN, "注册后台路由失败: "+format, args...)
}
