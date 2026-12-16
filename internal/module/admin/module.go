package admin

// 本文件装配后台模块：以显式依赖构造权威事务、资格、会话、查询、写入、安全门与飞书回调，
// 托管可取消的复核循环，并把模块的安全门与会话用例适配为框架使用方接口。
// 装配失败使用框架 UNKNOWN 诊断，不产生线上业务错误码；模块不启动未托管的协程。

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"platform-admin/framework/handler"
	"platform-admin/framework/lifecycle"
	"platform-admin/framework/middleware"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// ReviewRuntimeOptions 是 module 托管复核循环所需的 Q-10 注入参数；
// 批次、超时、重试与预算仍来自已归一化的 Options.Review。
type ReviewRuntimeOptions struct {
	InstanceID        string        // 实例稳定标识，作为复核工作租约持有者前缀
	LeaseDuration     time.Duration // 复核工作项租约有效期，必须长于单批预算
	DueAfter          time.Duration // 最近成功核验后再次复核的间隔，必须大于 0
	PersistenceBudget time.Duration // 单员工落库与锁等待预留时间，必须大于 0
	Interval          time.Duration // 无立即续跑积压时的下一轮等待间隔，必须大于 0
}

// ModuleOptions 是 admin.Module 的显式装配输入；缺失依赖或非法参数由 NewModule 拒绝。
type ModuleOptions struct {
	Options          Options                  // 已归一化的 admin 配置片段
	Opener           ITenantTransactionOpener // 权威租户事务开启器
	Now              func() time.Time         // 注入时钟；为空时使用 time.Now
	Directory        IDirectory               // 飞书通讯录使用方端口
	Protector        IRefreshResultProtector  // 刷新重试结果服务端保护依赖
	Alerts           ISessionAlertSink        // 会话安全告警接收方
	SecurityEvidence ISecurityEvidence        // 部署恢复证据输入；可为空
	Secrets          FeishuSecrets            // 已解析的 Gin 自身飞书密钥与回调凭据
	Review           ReviewRuntimeOptions     // 复核循环运行参数
	Logger           *slog.Logger             // 结构化日志出口；为空时使用 slog.Default
	Responder        *handler.ErrorResponder  // 统一响应器；为空时按业务错误映射创建
}

// Module 是 admin 业务模块的组合对象：持有已装配用例、路由注册入口与受托管复核组件。
type Module struct {
	tenantKey     string                  // 本部署租户，来自归一化飞书配置
	store         *adminStore             // 权威租户事务入口
	qualification *QualificationService   // 账号资格与首次建号用例
	sessions      *SessionService         // 会话、刷新与活动用例
	queries       *QueryService           // 授权只读用例
	mutations     *MutationService        // 人工管理写入用例
	security      *SecurityGate           // 业务安全门
	events        *FeishuEventService     // 独立飞书事件回调服务
	review        *ReviewLoop             // 可取消的持续复核循环
	responder     *handler.ErrorResponder // 统一响应输出边界
	logger        *slog.Logger            // 结构化日志出口
}

var (
	_ lifecycle.IComponent      = (*Module)(nil)
	_ middleware.IIngressGate   = (*Module)(nil)
	_ middleware.IAuthenticator = (*Module)(nil)
)

// BusinessErrorMapping 返回冻结的业务错误码到公开 HTTP 结果与兼容消息的唯一映射；
// 调用方可把它复制后注入 framework/handler 的统一响应器。
func BusinessErrorMapping() map[int32]handler.PublicError {
	return map[int32]handler.PublicError{
		int32(pb.ErrorCode_TOKEN_EXPIRED): {
			HTTPStatus: http.StatusUnauthorized,
			Msg:        "访问凭证已过期，请刷新后重试",
		},
		int32(pb.ErrorCode_INVALID_CREDENTIAL): {
			HTTPStatus: http.StatusUnauthorized,
			Msg:        "登录凭证无效",
		},
		int32(pb.ErrorCode_FORBIDDEN): {
			HTTPStatus: http.StatusForbidden,
			Msg:        "无权执行该操作",
		},
		int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE): {
			HTTPStatus: http.StatusServiceUnavailable,
			Msg:        "账号资格暂时无法核验，请稍后重试",
		},
		int32(pb.ErrorCode_VERSION_CONFLICT): {
			HTTPStatus: http.StatusConflict,
			Msg:        "配置版本已变化，请重新读取后重试",
		},
		int32(pb.ErrorCode_REFRESH_RETRY_REJECTED): {
			HTTPStatus: http.StatusConflict,
			Msg:        "刷新尝试被拒绝，请重新读取会话状态",
		},
		int32(pb.ErrorCode_SECURITY_UNAVAILABLE): {
			HTTPStatus: http.StatusServiceUnavailable,
			Msg:        "安全状态暂时不可用，请稍后重试",
		},
		int32(pb.ErrorCode_INVALID_REQUEST): {
			HTTPStatus: http.StatusBadRequest,
			Msg:        "请求参数无效",
		},
		int32(pb.ErrorCode_ACCOUNT_DISABLED): {
			HTTPStatus: http.StatusUnauthorized,
			Msg:        "账号已被禁用",
		},
		int32(pb.ErrorCode_LOGIN_DECLARATION_REJECTED): {
			HTTPStatus: http.StatusUnauthorized,
			Msg:        "登录声明无效或已过期",
		},
		int32(pb.ErrorCode_RESOURCE_NOT_FOUND): {
			HTTPStatus: http.StatusNotFound,
			Msg:        "请求的资源不存在",
		},
		int32(pb.ErrorCode_INTERNAL): {
			HTTPStatus: http.StatusInternalServerError,
			Msg:        "服务内部错误",
		},
		int32(pb.ErrorCode_REFRESH_REUSED): {
			HTTPStatus: http.StatusUnauthorized,
			Msg:        "刷新凭证已被重复使用，请重新登录",
		},
	}
}

// NewModule 校验显式依赖并装配 admin 模块；构造不启动复核协程、不访问网络或数据库。
func NewModule(options ModuleOptions) (*Module, error) {
	if err := options.Options.Validate(); err != nil {
		return nil, err
	}
	if options.Opener == nil {
		return nil, moduleAssemblyError("权威事务入口不能为空")
	}
	if options.Directory == nil {
		return nil, moduleAssemblyError("飞书通讯录端口不能为空")
	}
	if options.Protector == nil {
		return nil, moduleAssemblyError("刷新结果保护依赖不能为空")
	}
	if options.Alerts == nil {
		return nil, moduleAssemblyError("会话安全告警接收方不能为空")
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	responder := options.Responder
	if responder == nil {
		created, err := handler.NewErrorResponder(BusinessErrorMapping())
		if err != nil {
			return nil, moduleAssemblyError("创建统一响应器失败: %w", err)
		}
		responder = created
	}
	tenantKey := options.Options.Feishu.TenantKey

	store, err := newAdminStore(options.Opener, now)
	if err != nil {
		return nil, moduleAssemblyError("创建权威事务入口失败: %w", err)
	}
	qualification, err := newQualificationService(store, options.Directory)
	if err != nil {
		return nil, moduleAssemblyError("创建资格用例失败: %w", err)
	}
	sessions, err := newSessionService(store, sessionServiceDependencies{
		TenantKey:     tenantKey,
		Qualification: qualification,
		Protector:     options.Protector,
		Alerts:        options.Alerts,
	})
	if err != nil {
		return nil, moduleAssemblyError("创建会话用例失败: %w", err)
	}
	queries, err := newQueryService(store, tenantKey, sessions)
	if err != nil {
		return nil, moduleAssemblyError("创建查询用例失败: %w", err)
	}
	mutations, err := newMutationService(store, tenantKey)
	if err != nil {
		return nil, moduleAssemblyError("创建管理写入用例失败: %w", err)
	}
	security, err := newSecurityGate(store, tenantKey, options.SecurityEvidence)
	if err != nil {
		return nil, moduleAssemblyError("创建业务安全门失败: %w", err)
	}
	reviewService, err := newReviewService(store, qualification, options.Directory, ReviewConfig{
		TenantKey:         tenantKey,
		InstanceID:        options.Review.InstanceID,
		LeaseDuration:     options.Review.LeaseDuration,
		DueAfter:          options.Review.DueAfter,
		PersistenceBudget: options.Review.PersistenceBudget,
		Options:           options.Options.Review,
	})
	if err != nil {
		return nil, moduleAssemblyError("创建复核用例失败: %w", err)
	}
	reviewLoop, err := newReviewLoop(reviewService, options.Review.Interval, logger)
	if err != nil {
		return nil, moduleAssemblyError("创建复核循环失败: %w", err)
	}
	events, err := NewFeishuEventService(FeishuEventServiceOptions{
		Feishu:        options.Options.Feishu,
		Secrets:       options.Secrets,
		Qualification: qualification,
		Directory:     options.Directory,
		Now:           now,
		QueryTimeout:  options.Options.Review.QueryTimeout,
	})
	if err != nil {
		return nil, moduleAssemblyError("创建飞书回调服务失败: %w", err)
	}

	return &Module{
		tenantKey:     tenantKey,
		store:         store,
		qualification: qualification,
		sessions:      sessions,
		queries:       queries,
		mutations:     mutations,
		security:      security,
		events:        events,
		review:        reviewLoop,
		responder:     responder,
		logger:        logger,
	}, nil
}

// moduleAssemblyError 以框架 UNKNOWN 诊断装配失败，不把启动期问题伪装成线上业务码。
func moduleAssemblyError(format string, args ...any) error {
	return uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建后台模块失败: "+format, args...)
}

// Start 启动受托管的复核循环；组件启动后由 lifecycle 管理器按注册顺序调用。
func (m *Module) Start(ctx context.Context) error {
	if m == nil || m.review == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动后台模块失败: 复核组件未配置")
	}
	if err := m.review.Start(ctx); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "启动后台模块失败: %w", err)
	}
	return nil
}

// Stop 取消复核循环并在调用方期限内等待其退出；重复停止返回首次结果且不重复释放。
func (m *Module) Stop(ctx context.Context) error {
	if m == nil || m.review == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "停止后台模块失败: 复核组件未配置")
	}
	if err := m.review.Stop(ctx); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "停止后台模块失败: %w", err)
	}
	return nil
}

// SecurityGate 返回模块已装配的业务安全门，供组合根显式触发恢复评估与关闭。
// 返回 nil 表示模块或安全门未正确构造，调用方不得据此放行。
func (m *Module) SecurityGate() *SecurityGate {
	if m == nil {
		return nil
	}
	return m.security
}

// Admit 适配框架使用方安全门接口：把已占 Nonce 的写端代次回执交给业务安全门匹配 MySQL 当前代次。
// 写端代次按十进制无符号整数注入；无法解释或安全门拒绝都返回 SECURITY_UNAVAILABLE，不签发栅栏。
func (m *Module) Admit(ctx context.Context, receipt middleware.NonceReceipt) (any, error) {
	if m == nil || m.security == nil {
		return nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "业务安全门未配置")
	}
	generation, err := strconv.ParseUint(receipt.WriterGeneration, 10, 64)
	if err != nil {
		return nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "防重放回执的写端代次无法解释")
	}
	fence, err := m.security.Admit(ctx, SecurityReceipt{
		Scope:            receipt.Scope,
		Nonce:            receipt.Nonce,
		ExpiresAt:        receipt.ExpiresAt,
		WriterGeneration: generation,
		Evidence:         receipt.Evidence,
	})
	if err != nil {
		return nil, err
	}
	if fence == nil {
		return nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "业务安全门未签发请求栅栏")
	}
	return fence, nil
}

// securityFenceContextKey 只在本模块请求内把已入站栅栏转交给认证适配器。
type securityFenceContextKey struct{}

// withSecurityFence 把安全门栅栏放入当前请求派生的 context，供 IAuthenticator 适配器读取。
func withSecurityFence(ctx context.Context, fence *SecurityFence) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, securityFenceContextKey{}, fence)
}

// securityFenceFromContext 只接受当前请求已入站的 *SecurityFence；缺失或类型不符均拒绝。
func securityFenceFromContext(ctx context.Context) (*SecurityFence, bool) {
	if ctx == nil {
		return nil, false
	}
	fence, ok := ctx.Value(securityFenceContextKey{}).(*SecurityFence)
	if !ok || fence == nil {
		return nil, false
	}
	return fence, true
}

// Authenticate 适配框架认证接口：在已入站栅栏下校验 Bearer 访问凭证并返回最小身份。
// 适配器只完成凭证到最小身份的转换，不代替各用例在权威快照或写入锁内的期限、资格与授权重验。
func (m *Module) Authenticate(ctx context.Context, bearer string) (middleware.Identity, error) {
	if m == nil || m.sessions == nil {
		return middleware.Identity{}, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "会话认证服务未配置")
	}
	fence, ok := securityFenceFromContext(ctx)
	if !ok {
		return middleware.Identity{}, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "认证请求缺少可信安全栅栏")
	}
	session, err := m.sessions.Authenticate(ctx, bearer, fence)
	if err != nil {
		return middleware.Identity{}, err
	}
	return middleware.Identity{
		TenantKey: session.TenantKey,
		AccountID: session.AccountID,
		SessionID: session.SessionID,
	}, nil
}
