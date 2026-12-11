package bootstrap

import (
	"context"
	"log/slog"
	"net/http"

	"platform-admin/framework/handler"
	"platform-admin/framework/lifecycle"
	"platform-admin/framework/transport"
	"platform-admin/internal/config"
	"platform-admin/internal/module"
	"platform-admin/pkg/uerror"
)

// App 封装封存后的路由和组件生命周期。
type App struct {
	handler http.Handler
	manager *lifecycle.Manager
	server  *transport.Server
}

// New 装配依赖并封存路由，此时不绑定监听套接字。
func New(cfg *config.Config, logger *slog.Logger, extra ...module.IModule) (*App, error) {
	if cfg == nil {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "missing application configuration")
	}
	if logger == nil {
		logger = slog.Default()
	}
	router, modules, err := newRouter(cfg, logger, extra)
	if err != nil {
		return nil, err
	}
	server := transport.NewServer(transport.Config{Addr: cfg.Server.Addr, ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		ReadTimeout: cfg.Server.ReadTimeout, WriteTimeout: cfg.Server.WriteTimeout, IdleTimeout: cfg.Server.IdleTimeout}, router, logger)
	manager := lifecycle.NewManager(cfg.Server.ShutdownTimeout)
	for _, mod := range modules {
		if component, ok := mod.(lifecycle.Component); ok {
			if err := manager.Register(component); err != nil {
				return nil, err
			}
		}
	}
	if err := manager.Register(&guardedServer{Server: server, registrar: router.registrar}); err != nil {
		return nil, err
	}
	return &App{handler: router, manager: manager, server: server}, nil
}

// Handler 返回封存路由的标准 HTTP 视图，供不绑定端口的测试使用。
func (a *App) Handler() http.Handler { return a.handler }

// Run 启动应用直到停止信号、取消或传输错误。
func (a *App) Run(ctx context.Context) error { return a.manager.Run(ctx, a.server.Done()) }

type sealedHandler struct {
	router    http.Handler
	registrar *handler.Registrar
}

func (h sealedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.router.ServeHTTP(w, r) }

type guardedServer struct {
	*transport.Server
	registrar *handler.Registrar
}

// Start 在 HTTP 组件最后启动时复核封存，确保模块启动阶段的晚注册也未触达监听。
func (s *guardedServer) Start(ctx context.Context) error {
	if err := s.registrar.Seal(); err != nil {
		return err
	}
	return s.Server.Start(ctx)
}
