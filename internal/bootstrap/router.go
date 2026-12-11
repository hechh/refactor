package bootstrap

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"
	"platform-admin/framework/secure"
	"platform-admin/internal/auth"
	"platform-admin/internal/config"
	"platform-admin/internal/module"
	"platform-admin/pkg/uerror"
)

func newRouter(cfg *config.Config, logger *slog.Logger, extra []module.IModule) (*sealedHandler, []module.IModule, error) {
	engine := gin.New()
	engine.RedirectTrailingSlash = false
	engine.RedirectFixedPath = false
	if err := engine.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return nil, nil, err
	}
	hooks := middleware.ErrorHooks{Map: mapError, Respond: respondError}
	engine.Use(middleware.AccessLog(logger), middleware.Recover(logger, hooks), middleware.RequestID(nil, hooks), middleware.Trace(cfg.Trace.Enabled, cfg.Trace.Header))
	engine.NoRoute(func(c *gin.Context) {
		if origins := c.Request.Header.Values("Origin"); len(origins) > 0 && (len(origins) > 1 || origins[0] != cfg.Server.PublicOrigin) {
			handler.Reject(c, mapError, respondError, secure.ErrOrigin)
			return
		}
		c.Status(http.StatusNotFound)
	})
	enable, err := assembleAuth(cfg, logger)
	if err != nil {
		return nil, nil, err
	}
	registrar := handler.NewRegistrar(engine, enable.router)
	modules := make([]module.IModule, 0, len(extra)+1)
	modules = append(modules, enable.module)
	modules = append(modules, extra...)
	names := make(map[string]bool, len(modules))
	for _, mod := range modules {
		if mod == nil || mod.Name() == "" || names[mod.Name()] {
			return nil, nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid or duplicate module name")
		}
		names[mod.Name()] = true
		if err := mod.Register(registrar.Registration); err != nil {
			return nil, nil, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "register module %s: %w", mod.Name(), err)
		}
	}
	if err := registrar.Seal(); err != nil {
		return nil, nil, err
	}
	return &sealedHandler{router: engine, registrar: registrar}, modules, nil
}

func publicStages(cfg *config.Config) ([]gin.HandlerFunc, error) {
	login, err := limiter(cfg.RateLimit.Login.PerIP)
	if err != nil {
		return nil, err
	}
	registration, err := limiter(cfg.RateLimit.Register.PerIP)
	if err != nil {
		return nil, err
	}
	hooks := middleware.ErrorHooks{Map: mapError, Respond: respondError}
	limiterStage := middleware.RateLimit([]middleware.RouteLimit{
		{Method: http.MethodPost, Path: auth.Prefix + "/login", Limiter: login},
		{Method: http.MethodPost, Path: auth.Prefix + "/register", Limiter: registration},
	}, hooks)
	return []gin.HandlerFunc{limiterStage}, nil
}

func limiter(raw string) (*middleware.Limiter, error) {
	count, window, err := config.ParseRate(raw)
	if err != nil {
		return nil, err
	}
	return middleware.NewLimiter(count, window, nil)
}
