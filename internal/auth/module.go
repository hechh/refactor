package auth

import (
	"time"

	"platform-admin/framework/handler"
	"platform-admin/framework/secure"
	"platform-admin/pkg/uerror"
)

// Module owns the HTTP policy and adapters for the local authentication service.
type Module struct {
	service          *Service
	session, refresh secure.Cookie
	now              func() time.Time
}

func NewModule(svc *Service, session, refresh secure.Cookie) *Module {
	return &Module{service: svc, session: session, refresh: refresh, now: time.Now}
}

func (*Module) Name() string { return "auth" }

func (m *Module) Register(r handler.Registration) error {
	if m.service == nil || m.session.Name == "" || m.refresh.Name == "" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "认证模块依赖不完整")
	}
	m.now = m.service.cfg.Now
	return m.registerRoutes(r)
}
