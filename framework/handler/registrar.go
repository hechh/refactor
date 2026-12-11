package handler

import (
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"platform-admin/pkg/uerror"
)

// Config holds the fixed stages for each route class, separate from module middleware.
type Config struct {
	Public        []gin.HandlerFunc
	SessionOnly   []gin.HandlerFunc
	Protected     []gin.HandlerFunc
	SessionGate   func(*gin.Context) bool
	ProtectedGate func(*gin.Context) bool
	ErrorMapper   ErrorMapper
	Responder     Responder
	MaxBodyBytes  int64
}

type routeKey struct{ method, path string }

// Registrar is owned by startup, before the HTTP server begins serving.
type Registrar struct {
	Registration
	mu     sync.Mutex
	engine *gin.Engine
	config Config
	routes map[routeKey]struct{}
	err    error
	sealed bool
}

// NewRegistrar snapshots the public stages so module registration cannot mutate the lists.
func NewRegistrar(engine *gin.Engine, cfg Config) *Registrar {
	cfg.Public = slices.Clone(cfg.Public)
	cfg.SessionOnly = slices.Clone(cfg.SessionOnly)
	cfg.Protected = slices.Clone(cfg.Protected)
	registrar := &Registrar{engine: engine, config: cfg, routes: make(map[routeKey]struct{})}
	registrar.Registration = Registration{owner: registrar}
	return registrar
}

// Registration 只提供路由声明；模块没有权限封存注册表或获取 Gin 引擎。
type Registration struct{ owner *Registrar }

// Public creates a module prefix for routes that explicitly accept anonymous callers.
func (r Registration) Public(prefix string, mws ...gin.HandlerFunc) *Group {
	return r.group(prefix, _PUBLIC, mws)
}

// SessionOnly creates a prefix for routes using the session and CSRF stages.
func (r Registration) SessionOnly(prefix string, mws ...gin.HandlerFunc) *Group {
	return r.group(prefix, _SESSION_ONLY, mws)
}

// Protected creates a prefix for routes requiring the full admission chain.
func (r Registration) Protected(prefix string, mws ...gin.HandlerFunc) *Group {
	return r.group(prefix, _PROTECTED, mws)
}

func (r Registration) group(prefix string, profile Level, mws []gin.HandlerFunc) *Group {
	return &Group{registrar: r.owner, prefix: prefix, profile: profile, middleware: slices.Clone(mws)}
}

// Raw permits a public protocol handler without a Protobuf envelope.
func (r Registration) Raw(g *Group, method, path string, h gin.HandlerFunc) error {
	if r.owner == nil {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "未绑定路由注册表")
	}
	if g == nil || g.registrar != r.owner || g.profile != _PUBLIC {
		return r.owner.reject(uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "%s %s: 裸路由必须由所属 Public 分组声明", method, path))
	}
	return r.owner.register(g, method, path, nil, h)
}

// Seal rejects routes registered outside this registrar before the process can listen.
func (r *Registrar) Seal() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	if r.engine == nil {
		return r.rejectLocked(uerror.New(uerror.INTERNAL_FAILURE_CODE, "route engine is missing"))
	}
	actual := r.engine.Routes()
	for _, route := range actual {
		if _, ok := r.routes[routeKey{route.Method, route.Path}]; !ok {
			return r.rejectLocked(uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "undeclared route %s %s", route.Method, route.Path))
		}
	}
	if len(actual) != len(r.routes) {
		return r.rejectLocked(uerror.New(uerror.INTERNAL_FAILURE_CODE, "实际路由少于登记声明"))
	}
	r.sealed = true
	return nil
}

// register uses a single commit point so successful Gin registrations match the ledger at Seal.
func (r *Registrar) register(g *Group, method, route string, before gin.HandlerFunc, h gin.HandlerFunc) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	fullPath := strings.TrimSuffix(g.prefix, "/") + route
	if r.sealed {
		return r.rejectLocked(uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "%s %s (%s): 路由已封存", method, fullPath, routeLevelName(g.profile)))
	}
	if r.err != nil {
		return r.err
	}
	if r.engine == nil || h == nil || !isMethod(method) || !validPrefix(g.prefix) || !validRoute(route) {
		return r.rejectLocked(uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "%s %s (%s): 路由声明无效", method, fullPath, routeLevelName(g.profile)))
	}
	key := routeKey{method, fullPath}
	if _, exists := r.routes[key]; exists {
		return r.rejectLocked(uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "duplicate route %s %s", method, fullPath))
	}
	chain, err := r.chain(g, before, h)
	if err != nil {
		return r.rejectLocked(uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "%s %s (%s): %w", method, fullPath, routeLevelName(g.profile), err))
	}
	if err := registerGin(r.engine, key, chain); err != nil {
		return r.rejectLocked(err)
	}
	r.routes[key] = struct{}{}
	return nil
}

// chain builds independent handler slices so one module cannot overwrite another module's stages.
func (r *Registrar) chain(g *Group, before, h gin.HandlerFunc) ([]gin.HandlerFunc, error) {
	var stages []gin.HandlerFunc
	switch g.profile {
	case _PUBLIC:
		stages = r.config.Public
	case _SESSION_ONLY:
		stages = r.config.SessionOnly
	case _PROTECTED:
		stages = r.config.Protected
	}
	chain := make([]gin.HandlerFunc, 0, len(stages)+len(g.middleware)+3)
	if g.profile != _PUBLIC {
		gate := gateFor(r.config, g.profile)
		if len(stages) == 0 || gate == nil || r.config.ErrorMapper == nil || r.config.Responder == nil {
			return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "auth route has incomplete admission dependencies")
		}
		if before != nil {
			chain = append(chain, before)
		}
		chain = append(chain, stages...)
		chain = append(chain, admissionGate(r.config, gate))
	} else {
		chain = append(chain, stages...)
	}
	chain = append(chain, g.middleware...)
	if g.profile == _PUBLIC && before != nil {
		chain = append(chain, before)
	}
	chain = append(chain, h)
	if slices.ContainsFunc(chain, func(stage gin.HandlerFunc) bool { return stage == nil }) {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "route contains a nil middleware")
	}
	return chain, nil
}

func (r *Registrar) reject(err error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rejectLocked(err)
}

// rejectLocked 保留第一个失败，即使模块忽略返回值也不能成功监听。
func (r *Registrar) rejectLocked(err error) error {
	if r.err == nil {
		r.err = err
	}
	return err
}

func routeLevelName(profile Level) string {
	switch profile {
	case _PUBLIC:
		return "Public"
	case _SESSION_ONLY:
		return "SessionOnly"
	case _PROTECTED:
		return "Protected"
	default:
		return "Unknown"
	}
}

func validPrefix(prefix string) bool { return prefix == "" || validRoute(prefix) }

func validRoute(route string) bool {
	return strings.HasPrefix(route, "/") && path.Clean(route) == route && !strings.ContainsAny(route, "?%#\\ \t\r\n")
}

func isMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
		http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// registerGin converts router-tree conflicts into startup errors; the registrar then refuses to Seal.
func registerGin(engine *gin.Engine, key routeKey, chain []gin.HandlerFunc) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "register %s %s: %v", key.method, key.path, value)
		}
	}()
	engine.Handle(key.method, key.path, chain...)
	return nil
}
