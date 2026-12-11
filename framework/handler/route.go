package handler

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
)

// Level is the startup-selected admission profile for a route.
type Level uint8

const (
	_PROTECTED Level = iota
	_SESSION_ONLY
	_PUBLIC
)

// Group exposes registration without giving modules access to the Gin engine or fixed stages.
type Group struct {
	registrar  *Registrar
	prefix     string
	profile    Level
	middleware []gin.HandlerFunc
}

// Post binds one typed handler to POST at the group's relative path.
func Post[R any, T any](g *Group, path string, h Handler[R, T]) error {
	return bindRoute(g, http.MethodPost, path, h)
}

// Get binds one typed handler to GET at the group's relative path.
func Get[R any, T any](g *Group, path string, h Handler[R, T]) error {
	return bindRoute(g, http.MethodGet, path, h)
}

// Put binds one typed handler to PUT at the group's relative path.
func Put[R any, T any](g *Group, path string, h Handler[R, T]) error {
	return bindRoute(g, http.MethodPut, path, h)
}

// Patch binds one typed handler to PATCH at the group's relative path.
func Patch[R any, T any](g *Group, path string, h Handler[R, T]) error {
	return bindRoute(g, http.MethodPatch, path, h)
}

// Delete binds one typed handler to DELETE at the group's relative path.
func Delete[R any, T any](g *Group, path string, h Handler[R, T]) error {
	return bindRoute(g, http.MethodDelete, path, h)
}

// bindRoute validates the generic arguments at startup, not at the first request.
func bindRoute[R any, T any](g *Group, method, path string, h Handler[R, T]) error {
	if g == nil || g.registrar == nil {
		return errors.New("route group is missing")
	}
	r := g.registrar
	if h == nil {
		return r.reject(errors.New("typed handler is nil"))
	}
	if err := validateTypes[R, T](); err != nil {
		return r.reject(fmt.Errorf("%s %s: %w", method, path, err))
	}
	cfg := r.config
	prepare := func(c *gin.Context) {
		req := new(R)
		if err := bindEnvelope(c, any(req).(proto.Message), cfg.MaxBodyBytes); err != nil {
			Reject(c, cfg.ErrorMapper, cfg.Responder, err)
			return
		}
		c.Set(_REQUEST_KEY, req)
	}
	return r.register(g, method, path, prepare, func(c *gin.Context) {
		req, _ := c.Get(_REQUEST_KEY)
		prepared, ok := req.(*R)
		if !ok {
			Reject(c, cfg.ErrorMapper, cfg.Responder, ErrInternal)
			return
		}
		runHandler(c, cfg, prepared, h)
	})
}
