// Package handler 提供按 HTTP 方法绑定已验请求、调用业务处理器并写出统一响应的 Gin 运行时机制。
//
// 本包只消费泛型结构化响应与框架通用错误契约，不持有业务状态或业务错误码枚举。
// 入站只读取安全链路写入上下文的 IRequestView，不回退读取 gin.Context 的原始输入。
package handler

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const _REQUEST_VIEW_CONTEXT_KEY = "platform-admin.framework.handler.request-view"

// IRsp 是统一响应器写入业务错误所需的结构化响应契约，由生成响应类型以指针接收者实现。
type IRsp interface {
	SetErrorRsp(code int32, msg string)
}

// IRspPtr 约束响应泛型参数必须让指针类型实现 IRsp，供 Register 在编译期校验。
type IRspPtr[Rsp any] interface {
	*Rsp
	IRsp
}

// Handler 是按方法绑定并调用业务处理器的泛型入口；返回 nil 表示成功，非 nil 错误交由统一错误映射。
type Handler[Req any, Rsp any] func(c *gin.Context, req *Req, rsp *Rsp) error

// Route 描述常规 JSON 路由的注册方法及 Gin 路径模板。
type Route struct {
	Method string // HTTP 方法，仅支持 GET、POST、PUT、PATCH、DELETE。
	Path   string // 以 / 开头的 Gin 路径模板。
}

// IRequestView 是安全链路完成验签、防重放与解密后写入上下文的只读请求视图。
// 绑定层只读取该视图，不得回退读取原始 HTTP 请求或重新解释外部输入。
type IRequestView interface {
	// Method 返回与注册方法比对的一致已验 HTTP 方法。
	Method() string
	// PathParams 返回已验路径模板参数，键为路由参数名。
	PathParams() map[string]string
	// Query 返回已验查询参数。
	Query() url.Values
	// HasBody 返回是否存在已解密请求体；GET 绑定不得调用。
	HasBody() bool
	// Body 返回已解密且有界的请求体字节；GET 绑定不得调用。
	Body() []byte
}

// SetRequestView 把安全链路产出的已验请求视图写入当前请求上下文，供 Register 的绑定层读取。
func SetRequestView(c *gin.Context, view IRequestView) {
	c.Set(_REQUEST_VIEW_CONTEXT_KEY, view)
}

// Register 校验注册参数，并把业务处理器挂载到 routes 的 route.Method 与 route.Path。
//
// 执行时只从当前上下文中的 IRequestView 绑定：GET 绑定路径与查询且绝不读取请求体；
// POST、PUT、PATCH 绑定路径与已解密 JSON；DELETE 绑定路径、查询及可选已解密 JSON。
// 绑定或校验失败、缺少已验视图与 panic 均通过 responder 写出统一错误，不调用业务处理器。
// 注册参数不合法时返回错误且不挂载路由。
func Register[Req any, Rsp any, _ IRspPtr[Rsp]](
	routes gin.IRoutes,
	route Route,
	handler Handler[Req, Rsp],
	responder *ErrorResponder,
) error {
	method := strings.ToUpper(route.Method)
	if routes == nil {
		return registrationError("路由接口不能为空")
	}
	if !isSupportedMethod(method) {
		return registrationError("HTTP 方法不支持: " + route.Method)
	}
	if !strings.HasPrefix(route.Path, "/") {
		return registrationError("注册路径必须以 / 开头")
	}
	if handler == nil {
		return registrationError("处理器不能为空")
	}
	if responder == nil {
		return registrationError("错误响应器不能为空")
	}

	routes.Handle(method, route.Path, func(c *gin.Context) {
		handleRegisteredRequest(c, method, handler, responder)
	})
	return nil
}

// isSupportedMethod 仅接受 BR-22 约定的五个常规 JSON 方法。
func isSupportedMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// registrationError 把注册期非法参数包装为框架 UNKNOWN 诊断错误。
func registrationError(detail string) error {
	return uerror.New(packet.ErrorCode_UNKNOWN, "注册常规处理器失败: "+detail)
}

// handleRegisteredRequest 执行单次已注册请求：恢复 panic、读取已验视图、绑定、调用业务并输出响应。
func handleRegisteredRequest[Req any, Rsp any](
	c *gin.Context,
	method string,
	handler Handler[Req, Rsp],
	responder *ErrorResponder,
) {
	defer func() {
		if recovered := recover(); recovered != nil {
			responder.RespondPanic(c, recovered)
		}
	}()

	if c.Writer.Written() {
		return
	}
	view := requestViewFromContext(c)
	if view == nil || view.Method() != method {
		responder.RespondFrameworkError(
			c,
			packet.ErrorCode_INTERNAL,
			http.StatusInternalServerError,
			_INVALID_CONTEXT_MESSAGE,
		)
		return
	}
	request := new(Req)
	if err := bindRequest(view, method, request); err != nil {
		// 绑定错误仅留给日志管道诊断，对外只输出固定公开消息，不回显输入或底层原因。
		c.Error(err)
		responder.RespondFrameworkError(
			c,
			packet.ErrorCode_UNKNOWN,
			http.StatusBadRequest,
			_INVALID_PARAM_MESSAGE,
		)
		return
	}
	response := new(Rsp)
	rsp, ok := any(response).(IRsp)
	if !ok {
		responder.RespondFrameworkError(
			c,
			packet.ErrorCode_INTERNAL,
			http.StatusInternalServerError,
			_INVALID_CONTEXT_MESSAGE,
		)
		return
	}
	if err := handler(c, request, response); err != nil {
		responder.RespondError(c, rsp, err)
		return
	}
	responder.writeSuccess(c, rsp)
}

// requestViewFromContext 只读取安全链路写入的已验视图，缺失时返回 nil 而不回退原始请求。
func requestViewFromContext(c *gin.Context) IRequestView {
	value, exists := c.Get(_REQUEST_VIEW_CONTEXT_KEY)
	if !exists {
		return nil
	}
	view, _ := value.(IRequestView)
	return view
}

// bindRequest 按 BR-22 的方法组合从已验视图绑定请求并统一校验；GET 不触碰请求体。
func bindRequest(view IRequestView, method string, request any) error {
	if err := binding.Uri.BindUri(pathParamValues(view.PathParams()), request); err != nil &&
		!isValidationError(err) {
		return err
	}
	switch method {
	case http.MethodGet:
		if err := bindQuery(view.Query(), request); err != nil && !isValidationError(err) {
			return err
		}
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		if err := binding.JSON.BindBody(view.Body(), request); err != nil &&
			!isValidationError(err) {
			return err
		}
	case http.MethodDelete:
		if err := bindQuery(view.Query(), request); err != nil && !isValidationError(err) {
			return err
		}
		if view.HasBody() {
			if body := view.Body(); len(body) > 0 {
				if err := binding.JSON.BindBody(body, request); err != nil &&
					!isValidationError(err) {
					return err
				}
			}
		}
	default:
		return uerror.New(packet.ErrorCode_UNKNOWN, "绑定常规请求失败: 不支持的 HTTP 方法")
	}
	// 分来源绑定会提前触发对其它来源字段的校验，因此把校验错误延迟到全部字段绑定完成后统一返回。
	return binding.Validator.ValidateStruct(request)
}

// pathParamValues 把已验路径参数转换为 Gin URI 绑定需要的值切片映射。
func pathParamValues(params map[string]string) map[string][]string {
	if len(params) == 0 {
		return nil
	}
	values := make(map[string][]string, len(params))
	for name, value := range params {
		values[name] = []string{value}
	}
	return values
}

// bindQuery 用已验查询值构造只含查询串的临时请求，交给 Gin 的查询绑定器映射和校验。
func bindQuery(query url.Values, request any) error {
	temporary := &http.Request{URL: &url.URL{RawQuery: query.Encode()}}
	return binding.Query.Bind(temporary, request)
}

// isValidationError 识别 Gin 绑定器返回的校验错误，以区分映射失败与待最终统一校验的字段缺失。
func isValidationError(err error) bool {
	var validationErrors validator.ValidationErrors
	return errors.As(err, &validationErrors)
}
