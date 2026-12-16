// Package bootstrap 是 Gin 管理后台的唯一组合根：显式构造基础设施、业务模块与传输组件，
// 按基础设施→模块→传输的顺序注册生命周期，并在启动失败或停机时逆序释放已取得资源。
// 本包只做装配与部署适配，不实现业务规则，也不直接读写业务持久化表。
package bootstrap

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/framework/lifecycle"
	"platform-admin/framework/middleware"
	"platform-admin/framework/packet"
	"platform-admin/framework/transport"
	"platform-admin/internal/config"
	"platform-admin/internal/module/admin"
	"platform-admin/pkg/database"
	"platform-admin/pkg/database/adapter/mysql"
	"platform-admin/pkg/redispool"
	"platform-admin/pkg/redispool/adapter/goredis"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_REFRESH_PROTECTION_KEY_BYTES = 32
	_NONCE_KEY_PREFIX             = "gin-admin/bff/v1/nonce"
	// _WRITER_GENERATION_KEY 保存统一写端已证明的当前安全代次十进制值。
	// 部署在首次开放或切换后必须显式写入；安全恢复组件只在关闭代次证据完整后更新；缺失一律拒绝。
	_WRITER_GENERATION_KEY       = _NONCE_KEY_PREFIX + "/writer-generation"
	_RATE_LIMIT_MAX_ENTRIES      = 4096
	_COMPONENT_MYSQL             = "infra.mysql"
	_COMPONENT_REDIS             = "infra.redis"
	_COMPONENT_MODULE            = "module.admin"
	_COMPONENT_SECURITY_RECOVERY = "security.recovery"
	_COMPONENT_TRANSPORT_BFF     = "transport.bff"
	_COMPONENT_TRANSPORT_FEISHU  = "transport.feishu"
)

// Listeners 承载两个入口已绑定的监听器；Build 成功接管所有权，失败时关闭本次取得的监听器。
type Listeners struct {
	BFF      net.Listener // 受限 BFF 入口监听器
	Callback net.Listener // 飞书独立回调入口监听器
}

// BuildOptions 是组合根的显式装配输入；未注入的可选端口使用生产实现，必需运行参数来自配置。
type BuildOptions struct {
	Config              *config.Config                 // 已归一化的运行配置；Build 会再次校验
	Logger              *slog.Logger                   // 结构化日志；为空时使用 slog.Default
	Clock               middleware.IClock              // 注入时钟；为空时使用系统时钟
	Listeners           *Listeners                     // 可选监听器；为空时按配置地址监听
	DBFactory           func() database.IClient        // MySQL 客户端工厂；为空时使用生产适配器
	RedisFactory        func() redispool.IClient       // Redis 客户端工厂；为空时使用生产适配器
	Directory           admin.IDirectory               // 可选飞书通讯录端口；为空时构造生产客户端
	DirectoryHTTPClient *http.Client                   // 构造飞书客户端时的 HTTP 客户端，可为空
	DirectoryBaseURL    string                         // 构造飞书客户端时的基址，可为空使用开放平台
	SecurityEvidence    admin.ISecurityEvidence        // 部署恢复证据输入；可为空并保持关闭告警
	Opener              admin.ITenantTransactionOpener // 可选事务开启器覆盖；为空时绑定主写端连接池
	NonceBarrier        middleware.INonceBarrier       // 可选 Nonce 屏障覆盖；为空时构造 Redis 屏障

	decorate func(string, lifecycle.IComponent) lifecycle.IComponent // 测试注入的组件包装钩子
}

// Application 是完成装配但尚未启动的进程组合；启停由生命周期管理器统一调度。
type Application struct {
	manager        *lifecycle.Manager    // 生命周期管理器，持有全部已注册组件
	module         *admin.Module         // 后台业务模块组件
	bffEngine      *gin.Engine           // 只挂 BFF 路由的独立引擎
	feishuEngine   *gin.Engine           // 只挂飞书回调路由的独立引擎
	bffTLS         *tls.Config           // BFF 入口的 TLS 配置（可要求客户端证书）
	callbackTLS    *tls.Config           // 飞书入口的 TLS 配置（不要求 BFF 客户端证书）
	listeners      *Listeners            // 两个入口的监听器
	bffServer      *transport.HTTPServer // BFF HTTPS 传输组件
	callbackServer *transport.HTTPServer // 飞书回调 HTTPS 传输组件
	componentNames []string              // 按注册顺序记录组件名，供启动诊断
	dbPool         *database.DBPool      // MySQL 连接池
	redisPool      *redispool.RedisPool  // Redis 单写端连接池
}

// Build 校验配置并显式装配基础设施、admin 模块、安全恢复组件与两个独立 HTTPS 入口。
// 构造期不连接 MySQL/Redis/飞书；监听在此绑定但服务在 Start 时按基础设施→模块→传输顺序启动。
func Build(ctx context.Context, options BuildOptions) (*Application, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if options.Config == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "装配应用失败: 配置对象为空")
	}
	cfg := options.Config
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.ValidateRuntime(); err != nil {
		return nil, err
	}
	deps, err := newBuildDependencies(ctx, options, cfg)
	if err != nil {
		return nil, err
	}
	module, err := newAdminModule(deps, options)
	if err != nil {
		return nil, err
	}
	pipeline, err := newBFFPipeline(deps, module)
	if err != nil {
		return nil, err
	}
	bffEngine, feishuEngine, err := buildRouteEngines(cfg, module, pipeline)
	if err != nil {
		return nil, err
	}
	bffTLS, callbackTLS, err := buildTLSConfigs(cfg)
	if err != nil {
		return nil, err
	}
	listeners, err := acquireListeners(cfg, options.Listeners)
	if err != nil {
		return nil, err
	}
	cleanupListeners := true
	defer func() {
		if cleanupListeners {
			closeBuildListeners(listeners)
		}
	}()
	bffServer, callbackServer, err := newTransportServers(
		deps, listeners, bffEngine, feishuEngine, bffTLS, callbackTLS,
	)
	if err != nil {
		return nil, err
	}
	recovery, err := newSecurityRecoveryComponent(
		module.SecurityGate(),
		buildSecuritySubjects(cfg),
		cfg.Runtime.Security.RecoveryInterval,
		deps.logger,
		deps.publisher,
	)
	if err != nil {
		return nil, err
	}
	manager := lifecycle.NewManager(cfg.HTTP.ShutdownTimeout)
	app := &Application{
		manager:        manager,
		module:         module,
		bffEngine:      bffEngine,
		feishuEngine:   feishuEngine,
		bffTLS:         bffTLS,
		callbackTLS:    callbackTLS,
		listeners:      listeners,
		bffServer:      bffServer,
		callbackServer: callbackServer,
		dbPool:         deps.dbPool,
		redisPool:      deps.redisPool,
	}
	components := []namedComponent{
		{name: _COMPONENT_MYSQL, component: &databasePoolComponent{pool: deps.dbPool, cfg: deps.dbConfig}},
		{name: _COMPONENT_REDIS, component: &redisPoolComponent{pool: deps.redisPool, cfg: deps.redisConfig}},
		{name: _COMPONENT_MODULE, component: module},
		{name: _COMPONENT_SECURITY_RECOVERY, component: recovery},
		{name: _COMPONENT_TRANSPORT_BFF, component: bffServer},
		{name: _COMPONENT_TRANSPORT_FEISHU, component: callbackServer},
	}
	if err := registerComponents(manager, app, components, options.decorate); err != nil {
		return nil, err
	}
	cleanupListeners = false
	return app, nil
}

// Start 按注册顺序启动全部组件；失败时由生命周期管理器逆序回滚已启动前缀。
func (a *Application) Start(ctx context.Context) error {
	if a == nil || a.manager == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动应用失败: 应用未装配")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return a.manager.Start(ctx)
}

// Stop 逆序停止全部已启动组件；每个组件受注入停机预算约束，重复调用返回首次结果。
func (a *Application) Stop(ctx context.Context) error {
	if a == nil || a.manager == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "停止应用失败: 应用未装配")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return a.manager.Stop(ctx)
}

// Run 启动全部组件，等待 ctx 取消后逆序停机；取消本身不算错误。
func (a *Application) Run(ctx context.Context) error {
	if a == nil || a.manager == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "运行应用失败: 应用未装配")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return a.manager.Run(ctx)
}

// BFFHandler 返回只挂受限 BFF 路由的处理器，供进程内测试或接入检查使用。
func (a *Application) BFFHandler() http.Handler {
	if a == nil {
		return nil
	}
	return a.bffEngine
}

// FeishuHandler 返回只挂飞书独立回调路由的处理器，供进程内测试或接入检查使用。
func (a *Application) FeishuHandler() http.Handler {
	if a == nil {
		return nil
	}
	return a.feishuEngine
}

// Module 返回已装配的后台业务模块，供组合根或进程内测试显式获取。
func (a *Application) Module() *admin.Module {
	if a == nil {
		return nil
	}
	return a.module
}

// namedComponent 将诊断名称与生命周期组件绑定。
type namedComponent struct {
	name      string               // 组件在依赖图中的稳定诊断名称
	component lifecycle.IComponent // 受生命周期管理器托管的组件
}

// registerComponents 按顺序应用可选测试包装并注册组件。
func registerComponents(
	manager *lifecycle.Manager,
	app *Application,
	components []namedComponent,
	decorate func(string, lifecycle.IComponent) lifecycle.IComponent,
) error {
	for _, item := range components {
		component := item.component
		if decorate != nil {
			component = decorate(item.name, component)
		}
		if component == nil {
			return uerror.New(packet.ErrorCode_UNKNOWN, "装配应用失败: 生命周期组件为空")
		}
		if err := manager.Register(component); err != nil {
			return uerror.Errorf(packet.ErrorCode_UNKNOWN, "注册生命周期组件 %s 失败: %w", item.name, err)
		}
		app.componentNames = append(app.componentNames, item.name)
	}
	return nil
}

// newBuildDependencies 构造显式依赖图；构造期不访问外部服务。
func newBuildDependencies(ctx context.Context, options BuildOptions, cfg *config.Config) (*buildDependencies, error) {
	deps := &buildDependencies{cfg: cfg, logger: options.Logger, clock: options.Clock}
	if deps.logger == nil {
		deps.logger = slog.Default()
	}
	if deps.clock == nil {
		deps.clock = systemClock{}
	}
	adminOptions, err := admin.ParseOptions(cfg.Admin)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "解析 admin 配置失败: %w", err)
	}
	deps.adminOptions = adminOptions
	secrets, err := admin.LoadFeishuSecrets(ctx, adminOptions.Feishu)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "加载飞书密钥失败: %w", err)
	}
	deps.secrets = secrets
	directory := options.Directory
	if directory == nil {
		directory, err = admin.NewDirectoryClient(admin.DirectoryClientOptions{
			Feishu:     adminOptions.Feishu,
			Secrets:    secrets,
			HTTPClient: options.DirectoryHTTPClient,
			Now:        deps.clock.Now,
			BaseURL:    options.DirectoryBaseURL,
		})
		if err != nil {
			return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建飞书通讯录客户端失败: %w", err)
		}
	}
	deps.directory = directory
	responder, err := handler.NewErrorResponder(admin.BusinessErrorMapping())
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建统一响应器失败: %w", err)
	}
	deps.responder = responder
	if err := deps.buildSecurityDependencies(ctx, cfg); err != nil {
		return nil, err
	}
	if err := deps.buildInfrastructure(ctx, options, cfg); err != nil {
		return nil, err
	}
	return deps, nil
}

// buildDependencies 持有装配期已构造的共享依赖，避免在函数间传递过长参数表。
type buildDependencies struct {
	cfg            *config.Config                 // 已校验的运行配置
	logger         *slog.Logger                   // 结构化日志
	clock          middleware.IClock              // 注入时钟
	adminOptions   admin.Options                  // admin 私有片段归一化结果
	secrets        admin.FeishuSecrets            // 已解析的飞书密钥
	directory      admin.IDirectory               // 飞书通讯录端口
	responder      *handler.ErrorResponder        // 统一响应器
	protector      admin.IRefreshResultProtector  // 刷新重试结果保护器
	alerts         admin.ISessionAlertSink        // 会话安全告警接收方
	limiter        middleware.IRateLimiter        // 请求限流器
	signingKeys    *middleware.KeyRing            // HMAC 签名密钥环
	encryptionKeys *middleware.KeyRing            // AES 加密密钥环
	dbPool         *database.DBPool               // MySQL 连接池
	redisPool      *redispool.RedisPool           // Redis 单写端连接池
	dbConfig       *database.Config               // MySQL 初始化配置（含解析后的 DSN，不得记录）
	redisConfig    *redispool.Config              // Redis 初始化配置（含解析后的密码，不得记录）
	opener         admin.ITenantTransactionOpener // 权威租户事务开启器
	barrier        middleware.INonceBarrier       // Nonce 占用屏障
	publisher      writerGenerationPublisher      // Redis 写端代次证据发布器
}

// buildSecurityDependencies 构造 BFF 密钥环、会话保护器、告警与限流机制。
func (d *buildDependencies) buildSecurityDependencies(ctx context.Context, cfg *config.Config) error {
	key, err := resolveSecretBytes(ctx, "session.protection_key_ref", cfg.Session.ProtectionKeyRef)
	if err != nil {
		return err
	}
	protector, err := newRefreshResultProtector(
		cfg.Session.ProtectionKeyID,
		[]refreshProtectorKey{{ID: cfg.Session.ProtectionKeyID, Secret: key}},
	)
	if err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: %w", err)
	}
	d.protector = protector
	d.alerts = newLogSessionAlertSink(d.logger)
	limiter, err := newFixedWindowRateLimiter(
		cfg.HTTP.RateLimit.Requests, cfg.HTTP.RateLimit.Window, d.clock,
	)
	if err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建限流器失败: %w", err)
	}
	d.limiter = limiter
	signing, err := buildSigningKeyRing(ctx, cfg.BFF)
	if err != nil {
		return err
	}
	d.signingKeys = signing
	encryption, err := buildEncryptionKeyRing(ctx, cfg.BFF)
	if err != nil {
		return err
	}
	d.encryptionKeys = encryption
	return nil
}

// buildSigningKeyRing 解析活跃与上一代 HMAC 密钥材料并构造签名密钥环。
func buildSigningKeyRing(ctx context.Context, cfg config.BFFConfig) (*middleware.KeyRing, error) {
	active, err := resolveSecretBytes(ctx, "bff.signature_key_ref", cfg.SignatureKeyRef)
	if err != nil {
		return nil, err
	}
	materials := []middleware.KeyMaterial{{ID: cfg.SigningKeyID, Secret: active}}
	if cfg.PreviousSignatureKeyRef != "" {
		previous, err := resolveSecretBytes(ctx, "bff.previous_signature_key_ref", cfg.PreviousSignatureKeyRef)
		if err != nil {
			return nil, err
		}
		materials = append(materials, middleware.KeyMaterial{ID: cfg.PreviousSigningKeyID, Secret: previous})
	}
	ring, err := middleware.NewSigningKeyRing(cfg.SigningKeyID, materials)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建 BFF 签名密钥环失败: %w", err)
	}
	return ring, nil
}

// buildEncryptionKeyRing 解析活跃与上一代 AES 密钥材料并构造加密密钥环。
func buildEncryptionKeyRing(ctx context.Context, cfg config.BFFConfig) (*middleware.KeyRing, error) {
	active, err := resolveSecretBytes(ctx, "bff.encryption_key_ref", cfg.EncryptionKeyRef)
	if err != nil {
		return nil, err
	}
	materials := []middleware.KeyMaterial{{ID: cfg.EncryptionKeyID, Secret: active}}
	if cfg.PreviousEncryptionKeyRef != "" {
		previous, err := resolveSecretBytes(ctx, "bff.previous_encryption_key_ref", cfg.PreviousEncryptionKeyRef)
		if err != nil {
			return nil, err
		}
		materials = append(materials, middleware.KeyMaterial{ID: cfg.PreviousEncryptionKeyID, Secret: previous})
	}
	ring, err := middleware.NewEncryptionKeyRing(cfg.EncryptionKeyID, materials)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建 BFF 加密密钥环失败: %w", err)
	}
	return ring, nil
}

// buildInfrastructure 解析连接凭据并构造 MySQL、Redis 连接池与事务开启器。
func (d *buildDependencies) buildInfrastructure(
	ctx context.Context,
	options BuildOptions,
	cfg *config.Config,
) error {
	dsn, err := resolveSecretBytes(ctx, "mysql.dsn_ref", cfg.MySQL.DSNRef)
	if err != nil {
		return err
	}
	d.dbConfig = &database.Config{
		DbName:          cfg.MySQL.Name,
		DSN:             string(dsn),
		Timeout:         cfg.MySQL.Timeout,
		MaxOpenConns:    cfg.MySQL.MaxOpenConns,
		MaxIdleConns:    cfg.MySQL.MaxIdleConns,
		ConnMaxLifetime: cfg.MySQL.ConnMaxLifetime,
		ConnMaxIdleTime: cfg.MySQL.ConnMaxIdleTime,
	}
	password := make([]byte, 0)
	if cfg.Redis.PasswordRef != "" {
		password, err = resolveSecretBytes(ctx, "redis.password_ref", cfg.Redis.PasswordRef)
		if err != nil {
			return err
		}
	}
	d.redisConfig = &redispool.Config{
		DbName:   cfg.Redis.Name,
		Db:       uint32(cfg.Redis.DB),
		User:     cfg.Redis.Username,
		Password: string(password),
		Addr:     cfg.Redis.Addr,
		Timeout:  cfg.Redis.Timeout,
	}
	if options.DBFactory != nil {
		d.dbPool = database.NewDBPool(options.DBFactory)
	} else {
		d.dbPool = database.NewDBPool(mysql.New)
	}
	if options.RedisFactory != nil {
		d.redisPool = redispool.NewRedisPool(options.RedisFactory)
	} else {
		d.redisPool = redispool.NewRedisPool(goredis.New)
	}
	d.opener = options.Opener
	if d.opener == nil {
		d.opener = &poolTenantTransactionOpener{pool: d.dbPool, name: cfg.MySQL.Name}
	}
	d.barrier = options.NonceBarrier
	if d.barrier == nil {
		barrier, err := newRedisNonceBarrier(d.redisPool, cfg.Redis.Name, d.clock)
		if err != nil {
			return uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建 Redis Nonce 屏障失败: %w", err)
		}
		d.barrier = barrier
		d.publisher = barrier
	}
	return nil
}

// newAdminModule 以显式依赖构造后台模块；复核运行参数来自 Q-10 注入配置。
func newAdminModule(deps *buildDependencies, options BuildOptions) (*admin.Module, error) {
	module, err := admin.NewModule(admin.ModuleOptions{
		Options:          deps.adminOptions,
		Opener:           deps.opener,
		Now:              deps.clock.Now,
		Directory:        deps.directory,
		Protector:        deps.protector,
		Alerts:           deps.alerts,
		SecurityEvidence: options.SecurityEvidence,
		Secrets:          deps.secrets,
		Review: admin.ReviewRuntimeOptions{
			InstanceID:        deps.cfg.Runtime.InstanceID,
			LeaseDuration:     deps.cfg.Runtime.Review.LeaseDuration,
			DueAfter:          deps.cfg.Runtime.Review.DueAfter,
			PersistenceBudget: deps.cfg.Runtime.Review.PersistenceBudget,
			Interval:          deps.cfg.Runtime.Review.Interval,
		},
		Logger:    deps.logger,
		Responder: deps.responder,
	})
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "装配 admin 模块失败: %w", err)
	}
	return module, nil
}

// newBFFPipeline 注入 BFF v1 规范化器、编解码器、密钥环、Nonce 屏障与业务安全门。
func newBFFPipeline(deps *buildDependencies, module *admin.Module) (*middleware.Pipeline, error) {
	cfg := deps.cfg
	if cfg.HTTP.MaxResponseBytes > int64(maxInt()) {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建中间件管线失败: 响应上限超出平台整数范围")
	}
	pipeline, err := middleware.BuildPipeline(middleware.PipelineOptions{
		Clock:            deps.clock,
		Responder:        deps.responder,
		Logger:           deps.logger,
		RateLimiter:      deps.limiter,
		MaxRequestBytes:  cfg.HTTP.MaxBodyBytes,
		MaxResponseBytes: int(cfg.HTTP.MaxResponseBytes),
		Protection: middleware.ProtectionOptions{
			Scope:          middleware.BFFV1Scope,
			RequestWindow:  cfg.BFF.TimeWindow,
			NonceRetention: cfg.BFF.NonceRetention,
			SigningKeys:    deps.signingKeys,
			EncryptionKeys: deps.encryptionKeys,
			Canonicalizer:  middleware.NewBFFV1Canonicalizer(),
			Codec:          middleware.NewBFFV1Codec(),
			NonceBarrier:   deps.barrier,
			IngressGate:    module,
			Authenticator:  module,
		},
	})
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建 BFF 中间件管线失败: %w", err)
	}
	return pipeline, nil
}

// maxInt 返回当前平台 int 的最大值。
func maxInt() int {
	return int(^uint(0) >> 1)
}

// buildRouteEngines 构造两个独立路由集：BFF 只经过受限 Ingress，飞书只登记独立回调。
func buildRouteEngines(
	cfg *config.Config,
	module *admin.Module,
	pipeline *middleware.Pipeline,
) (*gin.Engine, *gin.Engine, error) {
	bffEngine := gin.New()
	if err := module.RegisterBFF(bffEngine, pipeline.Ingress()); err != nil {
		return nil, nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "装配 BFF 路由失败: %w", err)
	}
	feishuEngine := gin.New()
	if err := module.RegisterFeishu(feishuEngine, cfg.HTTP.FeishuCallbackPath); err != nil {
		return nil, nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "装配飞书回调路由失败: %w", err)
	}
	return bffEngine, feishuEngine, nil
}

// buildTLSConfigs 加载服务端证书；只有显式要求 mTLS 且 CA 可解析时为 BFF 入口启用客户端证书校验。
func buildTLSConfigs(cfg *config.Config) (*tls.Config, *tls.Config, error) {
	certificate, err := tls.LoadX509KeyPair(cfg.HTTP.TLS.CertFile, cfg.HTTP.TLS.KeyFile)
	if err != nil {
		return nil, nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "加载 HTTPS 服务端证书失败: %w", err)
	}
	base := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{certificate},
	}
	bffTLS := base.Clone()
	if cfg.BFF.MTLS.Required {
		caPEM, readErr := os.ReadFile(cfg.BFF.MTLS.ClientCAFile)
		if readErr != nil {
			return nil, nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "读取 BFF 客户端 CA 文件失败: %w", readErr)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, nil, uerror.New(packet.ErrorCode_UNKNOWN, "解析 BFF 客户端 CA 文件失败: 未包含有效证书")
		}
		bffTLS.ClientCAs = pool
		bffTLS.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return bffTLS, base.Clone(), nil
}

// acquireListeners 使用注入监听器或按配置地址监听两个独立入口。
func acquireListeners(cfg *config.Config, injected *Listeners) (*Listeners, error) {
	if injected != nil {
		if injected.BFF == nil || injected.Callback == nil {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "装配应用失败: 注入的监听器不完整")
		}
		return &Listeners{BFF: injected.BFF, Callback: injected.Callback}, nil
	}
	bff, err := net.Listen("tcp", cfg.HTTP.ListenAddr)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "监听 BFF 入口失败: %w", err)
	}
	callback, err := net.Listen("tcp", cfg.HTTP.CallbackListenAddr)
	if err != nil {
		// 第二个监听失败时关闭第一个；关闭失败不覆盖原始监听错误，故有意忽略。
		_ = bff.Close()
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "监听飞书回调入口失败: %w", err)
	}
	return &Listeners{BFF: bff, Callback: callback}, nil
}

// closeBuildListeners 释放装配失败前已取得的监听器。
func closeBuildListeners(listeners *Listeners) {
	if listeners == nil {
		return
	}
	if listeners.BFF != nil {
		// 装配失败清理：关闭失败不覆盖原始装配错误，故有意忽略。
		_ = listeners.BFF.Close()
	}
	if listeners.Callback != nil {
		// 装配失败清理：关闭失败不覆盖原始装配错误，故有意忽略。
		_ = listeners.Callback.Close()
	}
}

// newTransportServers 使用同一服务端证书构造两个独立 HTTPS 传输；回调入口不启用 BFF mTLS。
func newTransportServers(
	deps *buildDependencies,
	listeners *Listeners,
	bffEngine, feishuEngine http.Handler,
	bffTLS, callbackTLS *tls.Config,
) (*transport.HTTPServer, *transport.HTTPServer, error) {
	cfg := deps.cfg
	bffServer, err := transport.NewHTTPServer(transport.HTTPOptions{
		Listener:          listeners.BFF,
		Handler:           bffEngine,
		TLSConfig:         bffTLS,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
		Logger:            deps.logger,
	})
	if err != nil {
		return nil, nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建 BFF HTTPS 传输失败: %w", err)
	}
	callbackServer, err := transport.NewHTTPServer(transport.HTTPOptions{
		Listener:          listeners.Callback,
		Handler:           feishuEngine,
		TLSConfig:         callbackTLS,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
		Logger:            deps.logger,
	})
	if err != nil {
		return nil, nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "创建飞书回调 HTTPS 传输失败: %w", err)
	}
	return bffServer, callbackServer, nil
}

// buildSecuritySubjects 按配置构造安全恢复所需的完整写端与实例主体集合。
func buildSecuritySubjects(cfg *config.Config) []admin.SecuritySubject {
	subjects := make([]admin.SecuritySubject, 0, len(cfg.Runtime.Security.InstanceIDs)+1)
	subjects = append(subjects, admin.SecuritySubject{
		Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
		ID:   cfg.Runtime.Security.WriterID,
	})
	for _, instanceID := range cfg.Runtime.Security.InstanceIDs {
		subjects = append(subjects, admin.SecuritySubject{
			Type: pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE,
			ID:   instanceID,
		})
	}
	return subjects
}

// systemClock 是未注入受控时钟时使用的系统时钟。
type systemClock struct{}

var _ middleware.IClock = systemClock{}

// Now 返回当前时间。
func (systemClock) Now() time.Time { return time.Now() }

// resolveSecretBytes 按 env:/file: 引用读取秘密材料；错误只包含字段名，不回显秘密值。
func resolveSecretBytes(ctx context.Context, field string, ref config.SecretRef) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "读取 %s 失败: %w", field, err)
		}
	}
	text := string(ref)
	if name, ok := strings.CutPrefix(text, "env:"); ok {
		value, exists := os.LookupEnv(name)
		if !exists || strings.TrimSpace(value) == "" {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "读取 "+field+" 失败: 环境变量缺失或为空")
		}
		return []byte(value), nil
	}
	if file, ok := strings.CutPrefix(text, "file:"); ok {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "读取 %s 引用的文件失败: %w", field, err)
		}
		value := bytes.TrimSpace(raw)
		if len(value) == 0 {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "读取 "+field+" 失败: 引用的文件为空")
		}
		return append([]byte(nil), value...), nil
	}
	return nil, uerror.New(packet.ErrorCode_UNKNOWN, "读取 "+field+" 失败: 必须使用 env: 或 file: 引用")
}

// poolTenantTransactionOpener 在每次开启事务时读取已初始化连接池的 GORM 句柄，
// 使装配期不连数据库且使用始终发生在基础设施 Start 之后。
type poolTenantTransactionOpener struct {
	pool *database.DBPool // 主写端连接池
	name string           // 连接池中的 MySQL 连接名
}

var _ admin.ITenantTransactionOpener = (*poolTenantTransactionOpener)(nil)

// BeginTenantTransaction 延迟解析数据库句柄并委托给 admin 提供的 GORM 开启器。
func (o *poolTenantTransactionOpener) BeginTenantTransaction(
	ctx context.Context,
	readOnly bool,
) (admin.ITenantTransaction, error) {
	if o == nil || o.pool == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "开启租户事务失败: 数据库连接池未配置")
	}
	client := o.pool.Get(o.name)
	if client == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "开启租户事务失败: 数据库连接尚未就绪")
	}
	db := client.DB()
	if db == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "开启租户事务失败: 数据库句柄尚未就绪")
	}
	opener, err := admin.NewTenantTransactionOpener(db)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "开启租户事务失败: %w", err)
	}
	tx, err := opener.BeginTenantTransaction(ctx, readOnly)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "开启租户事务失败: %w", err)
	}
	if tx == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "开启租户事务失败: 事务开启器返回空事务")
	}
	return tx, nil
}

// databasePoolComponent 把数据库连接池的 Init/Close 适配为生命周期组件。
type databasePoolComponent struct {
	pool *database.DBPool // 连接池；Init 成功前不含任何连接
	cfg  *database.Config // 已解析的初始化配置
}

var _ lifecycle.IComponent = (*databasePoolComponent)(nil)

// Start 在生命周期正序起点初始化并探活 MySQL 连接池。
func (c *databasePoolComponent) Start(ctx context.Context) error {
	if c == nil || c.pool == nil || c.cfg == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动 MySQL 连接池失败: 组件未配置")
	}
	if err := c.pool.Init(ctx, c.cfg); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "初始化 MySQL 连接池失败: %w", err)
	}
	return nil
}

// Stop 在全部使用方停止后关闭 MySQL 连接池。
func (c *databasePoolComponent) Stop(context.Context) error {
	if c == nil || c.pool == nil {
		return nil
	}
	if err := c.pool.Close(); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "关闭 MySQL 连接池失败: %w", err)
	}
	return nil
}

// redisPoolComponent 把 Redis 单写端连接池的 Init/Close 适配为生命周期组件。
type redisPoolComponent struct {
	pool *redispool.RedisPool // Redis 连接池
	cfg  *redispool.Config    // 已解析的初始化配置
}

var _ lifecycle.IComponent = (*redisPoolComponent)(nil)

// Start 初始化 Redis 单写端连接；连接成功不等于安全状态可信。
func (c *redisPoolComponent) Start(ctx context.Context) error {
	if c == nil || c.pool == nil || c.cfg == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动 Redis 连接池失败: 组件未配置")
	}
	if err := c.pool.Init(ctx, c.cfg); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "初始化 Redis 连接池失败: %w", err)
	}
	return nil
}

// Stop 在使用方停止后关闭 Redis 连接池。
func (c *redisPoolComponent) Stop(context.Context) error {
	if c == nil || c.pool == nil {
		return nil
	}
	if err := c.pool.Close(); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "关闭 Redis 连接池失败: %w", err)
	}
	return nil
}

// refreshProtectorKey 是一枚刷新重试结果保护密钥。
type refreshProtectorKey struct {
	ID     string // 保护密钥标识
	Secret []byte // 32 字节 AES-256 密钥材料
}

// refreshResultProtector 用 AES-256-GCM 保护刷新重试结果；解密只按记录中的密钥标识选择，不回落。
type refreshResultProtector struct {
	activeID string            // 当前封装使用的密钥标识
	keys     map[string][]byte // 只读密钥环
}

var _ admin.IRefreshResultProtector = (*refreshResultProtector)(nil)

// newRefreshResultProtector 校验密钥环后构造保护器；不提供默认密钥。
func newRefreshResultProtector(activeID string, materials []refreshProtectorKey) (*refreshResultProtector, error) {
	if strings.TrimSpace(activeID) == "" || activeID != strings.TrimSpace(activeID) {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: 活跃密钥标识无效")
	}
	if len(materials) == 0 {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: 至少需要一枚保护密钥")
	}
	keys := make(map[string][]byte, len(materials))
	for _, material := range materials {
		if strings.TrimSpace(material.ID) == "" || material.ID != strings.TrimSpace(material.ID) {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: 保护密钥标识无效")
		}
		if _, exists := keys[material.ID]; exists {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: 保护密钥标识重复")
		}
		if len(material.Secret) != _REFRESH_PROTECTION_KEY_BYTES {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: 保护密钥长度必须为 32 字节")
		}
		keys[material.ID] = append([]byte(nil), material.Secret...)
	}
	if _, exists := keys[activeID]; !exists {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建刷新结果保护器失败: 活跃密钥不在密钥环中")
	}
	return &refreshResultProtector{activeID: activeID, keys: keys}, nil
}

// Seal 用活跃密钥封装明文，返回保护密钥标识与 nonce||密文。
func (p *refreshResultProtector) Seal(
	ctx context.Context,
	plaintext []byte,
) (string, []byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "封装刷新重试结果失败: %w", err)
		}
	}
	if p == nil {
		return "", nil, uerror.New(packet.ErrorCode_UNKNOWN, "封装刷新重试结果失败: 保护器未配置")
	}
	key, exists := p.keys[p.activeID]
	if !exists {
		return "", nil, uerror.New(packet.ErrorCode_UNKNOWN, "封装刷新重试结果失败: 活跃密钥缺失")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "封装刷新重试结果失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "封装刷新重试结果失败: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "封装刷新重试结果失败: %w", err)
	}
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	output := make([]byte, 0, len(nonce)+len(sealed))
	output = append(output, nonce...)
	output = append(output, sealed...)
	return p.activeID, output, nil
}

// Unseal 按保护密钥标识解封并认证密文；未知标识、损坏密文都不返回部分结果。
func (p *refreshResultProtector) Unseal(
	ctx context.Context,
	protectionKeyID string,
	ciphertext []byte,
) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: %w", err)
		}
	}
	if p == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: 保护器未配置")
	}
	key, exists := p.keys[protectionKeyID]
	if !exists || protectionKeyID == "" {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: 保护密钥标识未知")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: %w", err)
	}
	if len(ciphertext) < gcm.NonceSize()+gcm.Overhead() {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: 密文长度无效")
	}
	nonce := ciphertext[:gcm.NonceSize()]
	sealed := ciphertext[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "解封刷新重试结果失败: 密文认证失败: %w", err)
	}
	return plaintext, nil
}

// logSessionAlertSink 把会话安全告警写入结构化日志；不记录 Token 或声明原文。
type logSessionAlertSink struct {
	logger *slog.Logger // 结构化日志出口
}

var _ admin.ISessionAlertSink = (*logSessionAlertSink)(nil)

// newLogSessionAlertSink 以给定日志出口构造告警接收方。
func newLogSessionAlertSink(logger *slog.Logger) *logSessionAlertSink {
	if logger == nil {
		logger = slog.Default()
	}
	return &logSessionAlertSink{logger: logger}
}

// RecordSessionAlert 以 WARN 级别记录告警类别、租户、会话与尝试标识。
func (s *logSessionAlertSink) RecordSessionAlert(ctx context.Context, alert admin.SessionSecurityAlert) {
	if s == nil || s.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.logger.WarnContext(ctx, "会话安全告警",
		"kind", string(alert.Kind),
		"tenant_key", alert.TenantKey,
		"session_id", alert.SessionID,
		"refresh_attempt_id", alert.RefreshAttemptID,
		"occurred_at", alert.OccurredAt.UTC().Format(time.RFC3339Nano),
	)
}

// rateLimitWindow 是某个限流键在当前固定窗口内的计数。
type rateLimitWindow struct {
	start time.Time // 固定窗口起点
	count int       // 已计入窗口的请求数
}

// fixedWindowRateLimiter 是按注入时钟对齐窗口的进程内限流器。
type fixedWindowRateLimiter struct {
	mu       sync.Mutex                 // 保护窗口表
	requests int                        // 每窗口允许的请求数
	window   time.Duration              // 窗口时长
	clock    middleware.IClock          // 注入时钟
	windows  map[string]rateLimitWindow // 键→窗口计数
}

var _ middleware.IRateLimiter = (*fixedWindowRateLimiter)(nil)

// newFixedWindowRateLimiter 校验显式容量与窗口参数后构造限流器。
func newFixedWindowRateLimiter(
	requests int,
	window time.Duration,
	clock middleware.IClock,
) (*fixedWindowRateLimiter, error) {
	if requests <= 0 {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建限流器失败: 窗口请求数必须大于 0")
	}
	if window <= 0 {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建限流器失败: 窗口时长必须大于 0")
	}
	if clock == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建限流器失败: 时钟不能为空")
	}
	return &fixedWindowRateLimiter{
		requests: requests,
		window:   window,
		clock:    clock,
		windows:  make(map[string]rateLimitWindow),
	}, nil
}

// Allow 判断当前键在固定窗口内是否仍有配额；依赖错误或容量耗尽按拒绝处理。
func (l *fixedWindowRateLimiter) Allow(ctx context.Context, key string) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	if l == nil {
		return false, uerror.New(packet.ErrorCode_UNKNOWN, "限流器未配置")
	}
	start := l.clock.Now().UTC().Truncate(l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.windows) >= _RATE_LIMIT_MAX_ENTRIES {
		l.pruneStale(start)
	}
	entry, exists := l.windows[key]
	if !exists && len(l.windows) >= _RATE_LIMIT_MAX_ENTRIES {
		// 防御性容量上限：拒绝新键避免状态无界增长，已跟踪键继续按窗口判定。
		return false, uerror.New(packet.ErrorCode_UNKNOWN, "限流状态容量已满")
	}
	if !exists || !entry.start.Equal(start) {
		entry = rateLimitWindow{start: start}
	}
	entry.count++
	l.windows[key] = entry
	return entry.count <= l.requests, nil
}

// pruneStale 删除不属于当前固定窗口的过期键，使窗口推进后可回收容量。
func (l *fixedWindowRateLimiter) pruneStale(start time.Time) {
	for entryKey, entry := range l.windows {
		if !entry.start.Equal(start) {
			delete(l.windows, entryKey)
		}
	}
}

// writerGenerationPublisher 把已验证的写端安全代次同步到 Redis 屏障证据键。
type writerGenerationPublisher interface {
	PublishWriterGeneration(ctx context.Context, generation uint64) error
}

// redisClientProvider 按名称提供已初始化的 Redis 客户端。
type redisClientProvider interface {
	Get(name string) redispool.IClient
}

// redisNonceBarrier 以 Redis 单写端原子脚本完成 Nonce 占用与写端代次证据读取。
type redisNonceBarrier struct {
	clients redisClientProvider // Redis 连接池
	name    string              // 连接池中的连接名
	clock   middleware.IClock   // 注入时钟
}

var (
	_ middleware.INonceBarrier  = (*redisNonceBarrier)(nil)
	_ writerGenerationPublisher = (*redisNonceBarrier)(nil)
)

// _nonceClaimScript 原子读取写端代次证据并执行带过期时间的 SET NX：
// 写端代次键缺失或非十进制时先拒绝，绝不把空 Redis 当作可信状态。
const _nonceClaimScript = `
local generation = redis.call('GET', KEYS[2])
if not generation then
  return {'missing_generation'}
end
if not string.match(generation, '^%d+$') then
  return {'bad_generation'}
end
local claimed = redis.call('SET', KEYS[1], '1', 'NX', 'PX', ARGV[1])
if not claimed then
  return {'replayed'}
end
return {'ok', generation}
`

// newRedisNonceBarrier 校验显式依赖后构造 Redis Nonce 屏障。
func newRedisNonceBarrier(
	clients redisClientProvider,
	name string,
	clock middleware.IClock,
) (*redisNonceBarrier, error) {
	if clients == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建 Redis Nonce 屏障失败: Redis 连接池不能为空")
	}
	if strings.TrimSpace(name) == "" {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建 Redis Nonce 屏障失败: Redis 连接名不能为空")
	}
	if clock == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建 Redis Nonce 屏障失败: 时钟不能为空")
	}
	return &redisNonceBarrier{clients: clients, name: name, clock: clock}, nil
}

// client 返回当前已初始化的 Redis 客户端；连接未就绪时拒绝而不是回落本地状态。
func (b *redisNonceBarrier) client() (redispool.IClient, error) {
	if b == nil || b.clients == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "Redis Nonce 屏障未配置")
	}
	client := b.clients.Get(b.name)
	if client == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "Redis Nonce 屏障不可用: 连接未就绪")
	}
	return client, nil
}

// nonceStorageKey 以作用域与 Nonce 的 SHA-256 摘要生成固定长度键，避免键空间注入。
func nonceStorageKey(scope, nonce string) string {
	digest := sha256.Sum256([]byte(scope + "\x00" + nonce))
	return _NONCE_KEY_PREFIX + "/" + hex.EncodeToString(digest[:])
}

// Claim 原子占用 Nonce 并返回 Redis 中当前写端代次证据；重复、缺失或未知状态全部拒绝。
func (b *redisNonceBarrier) Claim(
	ctx context.Context,
	claim middleware.NonceClaim,
) (middleware.NonceReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return middleware.NonceReceipt{}, uerror.Errorf(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: %w", err)
	}
	if claim.Scope == "" || claim.Nonce == "" {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 作用域或 Nonce 缺失")
	}
	if b == nil || b.clock == nil {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 屏障未配置")
	}
	now := b.clock.Now()
	if !claim.ExpiresAt.After(now) {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 到期时间必须晚于当前时间")
	}
	client, err := b.client()
	if err != nil {
		return middleware.NonceReceipt{}, err
	}
	ttlMillis := int64((claim.ExpiresAt.Sub(now) + time.Millisecond - 1) / time.Millisecond)
	keys := []string{
		client.GetRealKey(nonceStorageKey(claim.Scope, claim.Nonce)),
		client.GetRealKey(_WRITER_GENERATION_KEY),
	}
	pipe := client.Pipeline()
	command := pipe.Eval(ctx, _nonceClaimScript, keys, ttlMillis)
	if _, err := pipe.Exec(ctx); err != nil {
		return middleware.NonceReceipt{}, uerror.Errorf(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: %w", err)
	}
	values, err := command.Slice()
	if err != nil {
		return middleware.NonceReceipt{}, uerror.Errorf(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: %w", err)
	}
	if len(values) == 0 {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 屏障返回空结果")
	}
	status, ok := values[0].(string)
	if !ok {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 屏障返回非法状态")
	}
	switch status {
	case "missing_generation":
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 写端代次证据缺失")
	case "bad_generation":
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 写端代次证据无效")
	case "replayed":
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: Nonce 已在保留期内占用")
	case "ok":
	default:
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 屏障返回未知状态")
	}
	if len(values) < 2 {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 屏障未返回写端代次")
	}
	generation, ok := values[1].(string)
	if !ok {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 写端代次格式无效")
	}
	if _, err := strconv.ParseUint(generation, 10, 64); err != nil {
		return middleware.NonceReceipt{}, uerror.New(packet.ErrorCode_UNKNOWN, "占用 Nonce 失败: 写端代次格式无效")
	}
	return middleware.NonceReceipt{
		Scope:            claim.Scope,
		Nonce:            claim.Nonce,
		ExpiresAt:        claim.ExpiresAt,
		WriterGeneration: generation,
		Evidence:         []byte("redis-writer-generation:" + generation),
	}, nil
}

// PublishWriterGeneration 在恢复证据确认后把当前写端代次写入 Redis 标记键。
func (b *redisNonceBarrier) PublishWriterGeneration(ctx context.Context, generation uint64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "同步 Redis 写端代次证据失败: %w", err)
	}
	client, err := b.client()
	if err != nil {
		return err
	}
	value := strconv.FormatUint(generation, 10)
	if err := client.Set(ctx, client.GetRealKey(_WRITER_GENERATION_KEY), value, 0); err != nil {
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "同步 Redis 写端代次证据失败: %w", err)
	}
	return nil
}

// securityRecoveryComponent 周期评估已关闭安全门的恢复证据，并在证据不全时告警保持关闭。
type securityRecoveryComponent struct {
	gate      *admin.SecurityGate       // 业务安全门
	subjects  []admin.SecuritySubject   // 本轮部署的完整写端/实例主体集合
	interval  time.Duration             // 恢复评估轮询间隔
	logger    *slog.Logger              // 结构化日志
	publisher writerGenerationPublisher // Redis 写端代次同步器，可为空

	mu      sync.Mutex         // 保护启停状态
	cancel  context.CancelFunc // 取消后台评估循环
	done    chan struct{}      // 后台循环退出后关闭
	started bool               // 是否已启动
	stopped bool               // 是否已停止
}

var _ lifecycle.IComponent = (*securityRecoveryComponent)(nil)

// newSecurityRecoveryComponent 校验显式依赖后构造安全恢复组件。
func newSecurityRecoveryComponent(
	gate *admin.SecurityGate,
	subjects []admin.SecuritySubject,
	interval time.Duration,
	logger *slog.Logger,
	publisher writerGenerationPublisher,
) (*securityRecoveryComponent, error) {
	if gate == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建安全恢复组件失败: 安全门不能为空")
	}
	if len(subjects) == 0 {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建安全恢复组件失败: 主体集合不能为空")
	}
	if interval <= 0 {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建安全恢复组件失败: 恢复评估间隔必须大于 0")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &securityRecoveryComponent{
		gate:      gate,
		subjects:  append([]admin.SecuritySubject(nil), subjects...),
		interval:  interval,
		logger:    logger,
		publisher: publisher,
	}, nil
}

// Start 启动受控后台评估循环；首次评估在后台立即执行，证据不全只告警并保持关闭。
func (c *securityRecoveryComponent) Start(_ context.Context) error {
	if c == nil || c.gate == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动安全恢复组件失败: 组件未配置")
	}
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动安全恢复组件失败: 组件已启动")
	}
	if c.stopped {
		c.mu.Unlock()
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动安全恢复组件失败: 组件已停止")
	}
	loopCtx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.done = make(chan struct{})
	c.started = true
	c.mu.Unlock()
	go c.loop(loopCtx)
	return nil
}

// loop 在取消前按间隔执行恢复评估，并在入口记录 panic 后退出。
func (c *securityRecoveryComponent) loop(ctx context.Context) {
	defer close(c.done)
	defer func() {
		if recovered := recover(); recovered != nil {
			c.logger.Error("安全门恢复协程异常", "panic", recovered, "stack", string(debug.Stack()))
		}
	}()
	c.check(ctx)
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.check(ctx)
		}
	}
}

// check 执行一次恢复评估：证据不全或来源错误时保持关闭并告警，完整恢复后同步写端代次。
func (c *securityRecoveryComponent) check(ctx context.Context) {
	result, err := c.gate.RecoverSecurity(ctx, append([]admin.SecuritySubject(nil), c.subjects...))
	if err != nil {
		c.logger.Error("安全门恢复评估失败", "error", err)
		return
	}
	if result.Alert {
		c.logger.Warn("安全门保持关闭: 恢复证据不完整",
			"generation", result.Generation,
			"closed_at", result.ClosedAt,
			"reasons", recoveryReasonStrings(result.Reasons),
		)
		return
	}
	if !result.Open {
		return
	}
	if result.ClosedAt != 0 && c.publisher != nil {
		if err := c.publisher.PublishWriterGeneration(ctx, result.Generation); err != nil {
			c.logger.Error("同步 Redis 写端代次证据失败", "generation", result.Generation, "error", err)
			return
		}
	}
	c.logger.Info("安全门处于开放状态", "generation", result.Generation, "closed_at", result.ClosedAt)
}

// recoveryReasonStrings 把稳定原因枚举转成可记录的字符串列表。
func recoveryReasonStrings(reasons []admin.SecurityRecoveryReason) []string {
	items := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		items = append(items, string(reason))
	}
	return items
}

// Stop 取消评估循环并在调用方期限内等待其退出；重复调用不重复释放。
func (c *securityRecoveryComponent) Stop(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if !c.started {
		c.stopped = true
		c.mu.Unlock()
		return nil
	}
	alreadyStopped := c.stopped
	c.stopped = true
	cancel, done := c.cancel, c.done
	c.mu.Unlock()
	if !alreadyStopped && cancel != nil {
		cancel()
	}
	if done == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return uerror.Errorf(packet.ErrorCode_UNKNOWN, "停止安全门恢复评估超时: %w", ctx.Err())
	}
}
