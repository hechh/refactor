// Package handler 负责强类型接口注册、请求绑定和统一响应。
package handler

import (
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
)

// Handler 填充响应并返回错误，由适配器统一写入 HTTP 响应。
type Handler[R, T any] func(*gin.Context, *R, *T) error

// Registrar 为模块提供路由分组和强类型接口注册。
type Registrar struct {
	group    *gin.RouterGroup
	registry *endpointRegistry
}

// Endpoint 描述一个具有稳定权限标识的已注册接口。
type Endpoint struct {
	ID     string
	Method string
	Path   string
}

type endpointRegistry struct {
	byID    map[string]Endpoint
	byRoute map[string]Endpoint
}

// NewRegistrar 包装引擎并关闭路径重定向，未匹配路由返回 404。
// 每个引擎只创建一个根注册器，各模块通过该注册器及其子分组共享接口目录。
// 全局中间件须在创建分组前安装，所有注册须在处理请求前完成。
func NewRegistrar(engine *gin.Engine) *Registrar {
	engine.RedirectTrailingSlash = false
	engine.RedirectFixedPath = false
	return &Registrar{group: &engine.RouterGroup, registry: &endpointRegistry{
		byID:    make(map[string]Endpoint),
		byRoute: make(map[string]Endpoint),
	}}
}

// Group 创建子分组，并按传入顺序安装中间件。
func (r *Registrar) Group(prefix string, middleware ...gin.HandlerFunc) (*Registrar, error) {
	var group *gin.RouterGroup
	if err := ginRegistration(func() { group = r.group.Group(prefix, middleware...) }); err != nil {
		return nil, fmt.Errorf("group %s: %w", routePath(r.group.BasePath(), prefix), err)
	}
	return &Registrar{group: group, registry: r.registry}, nil
}

// Endpoints 返回整个注册器的接口目录副本，按标识排序。
// 注册须在开始处理请求前完成，运行期间只允许读取目录。
func (r *Registrar) Endpoints() []Endpoint {
	endpoints := make([]Endpoint, 0, len(r.registry.byID))
	for _, endpoint := range r.registry.byID {
		endpoints = append(endpoints, endpoint)
	}
	sort.Slice(endpoints, func(i, j int) bool { return endpoints[i].ID < endpoints[j].ID })
	return endpoints
}

// Endpoint 返回当前匹配路由的接口信息，可在全局或分组中间件调用 Next 前查询。
// 未匹配路由或未通过本注册器注册的路由返回 false。
func (r *Registrar) Endpoint(c *gin.Context) (Endpoint, bool) {
	if c.FullPath() == "" {
		return Endpoint{}, false
	}
	endpoint, ok := r.registry.byRoute[c.Request.Method+" "+c.FullPath()]
	return endpoint, ok
}

// GET 使用 form 标签绑定查询参数，使用 uri 标签绑定路径参数。
// id 是必填的稳定权限标识，在根注册器及其所有子分组中唯一。
func GET[R, T any, Out responsePointer[T]](r *Registrar, route, id string, handler Handler[R, T]) error {
	return register(r, http.MethodGet, route, id, handler, Wrap[R, T, Out](handler))
}

// POST 严格解码 JSON 对象，并使用 uri 标签绑定路径参数。
// id 是必填的稳定权限标识，不可与其他接口共用。
func POST[R, T any, Out responsePointer[T]](r *Registrar, route, id string, handler Handler[R, T]) error {
	return register(r, http.MethodPost, route, id, handler, Wrap[R, T, Out](handler))
}

func register[R, T any](r *Registrar, method, route, id string, handler Handler[R, T], wrapped gin.HandlerFunc) error {
	fullPath := routePath(r.group.BasePath(), route)
	if id == "" || strings.TrimSpace(id) != id {
		return fmt.Errorf("%s %s: invalid endpoint ID %q", method, fullPath, id)
	}
	if existing, exists := r.registry.byID[id]; exists {
		return fmt.Errorf("%s %s: endpoint ID %q already registered for %s %s", method, fullPath, id, existing.Method, existing.Path)
	}
	if handler == nil {
		return fmt.Errorf("%s %s: nil handler", method, routePath(r.group.BasePath(), route))
	}
	if err := ginRegistration(func() { r.group.Handle(method, route, wrapped) }); err != nil {
		return fmt.Errorf("%s %s: %w", method, routePath(r.group.BasePath(), route), err)
	}
	endpoint := Endpoint{ID: id, Method: method, Path: fullPath}
	r.registry.byID[id] = endpoint
	r.registry.byRoute[method+" "+fullPath] = endpoint
	return nil
}

func routePath(base, relative string) string {
	if relative == "" {
		return base
	}
	full := path.Join(base, relative)
	if strings.HasSuffix(relative, "/") && full != "/" {
		return full + "/"
	}
	return full
}

// 将路由冲突和非法中间件链导致的 panic 转为启动阶段的注册错误。
func ginRegistration(apply func()) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("Gin registration: %v", cause)
		}
	}()
	apply()
	return nil
}
