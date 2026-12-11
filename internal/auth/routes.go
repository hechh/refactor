package auth

import (
	"errors"

	"platform-admin/framework/handler"
)

// Prefix is the versioned authentication API path.
const Prefix = "/api/v1/auth"

func (m *Module) registerRoutes(r handler.Registration) error {
	public := r.Public(Prefix)
	session := r.SessionOnly(Prefix)
	protected := r.Protected(Prefix)
	return errors.Join(handler.Post(public, "/register", m.register), handler.Post(public, "/login", m.login),
		handler.Post(session, "/logout", m.logout), handler.Post(session, "/refresh", m.refreshSession), handler.Get(protected, "/me", m.me))
}
