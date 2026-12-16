package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const (
	// TRACE_ID_HEADER 承载当前请求的链路关联标识。
	TRACE_ID_HEADER = "X-Trace-Id"
	// REQUEST_ID_HEADER 承载与链路标识等值的兼容请求标识。
	REQUEST_ID_HEADER = "X-Request-ID"

	_TRACE_ID_CONTEXT_KEY    = "platform-admin.framework.handler.trace-id"
	_JSON_CONTENT_TYPE       = "application/json; charset=utf-8"
	_INVALID_PARAM_MESSAGE   = "请求参数不合法"
	_INVALID_CONTEXT_MESSAGE = "请求上下文无效"
	_UNKNOWN_PUBLIC_MESSAGE  = "请求处理失败"
	_INTERNAL_PUBLIC_MESSAGE = "服务内部错误"
	// _MIN_BUSINESS_ERROR_FLOOR 是《项目规范》§1.2 规定的业务错误码区间下界，不是业务枚举值的镜像常量。
	_MIN_BUSINESS_ERROR_FLOOR = 10001
	_MIN_BUSINESS_HTTP_STATUS = 200
	_MAX_HTTP_STATUS          = 599
	_MIN_FAILURE_HTTP_STATUS  = 400
	_MAX_FAILURE_HTTP_STATUS  = 599
)

// ICodedError 是统一响应器从业务错误链中提取结构化错误码的接口；*uerror.UError 满足该契约。
type ICodedError interface {
	error
	GetCode() int32
}

// IPanicResponseTakeover 是缓冲响应写入器向统一 panic 响应让出尚未对外提交内容的最小接管契约。
// 实现必须在尚未真正对外提交时丢弃旧缓冲并恢复可写状态，使 RespondPanic 可写出统一 INTERNAL 错误；
// 已提交时必须保持原响应并返回 false。本包不依赖任何具体响应包装器实现。
type IPanicResponseTakeover interface {
	// TakeOverPanic 在尚未对外提交时接管已缓冲响应并返回 true；已提交时返回 false 且不改写。
	TakeOverPanic() bool
}

// PublicError 描述业务错误码对外的可公开结果，由组合根按契约冻结结果注入。
type PublicError struct {
	HTTPStatus int    // 对外的 HTTP 状态码；0 表示沿用成功状态 200。
	Msg        string // 可公开的固定兼容消息，不能为空。
}

// ErrorResponder 是统一的响应输出边界，按注入映射写出业务响应或框架错误信封。
// 构造后映射只读，可被多个请求并发使用；它不持有业务状态或业务错误码枚举。
type ErrorResponder struct {
	businessErrors map[int32]PublicError // 构造时复制的只读业务错误码映射。
}

// NewErrorResponder 复制并校验调用方注入的业务错误码映射后构造响应器。
//
// 业务错误码必须从 10001 起，公开消息不能为空，HTTP 状态码只能为 0 或 200~599。
// 非法映射返回使用框架 UNKNOWN 码的注册错误，避免响应器在运行期输出空文案或零错误码。
func NewErrorResponder(businessErrors map[int32]PublicError) (*ErrorResponder, error) {
	cloned := make(map[int32]PublicError, len(businessErrors))
	for code, public := range businessErrors {
		if code < _MIN_BUSINESS_ERROR_FLOOR {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建错误响应器失败: 业务错误码必须从 10001 起")
		}
		if strings.TrimSpace(public.Msg) == "" {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建错误响应器失败: 业务错误消息不能为空")
		}
		if public.HTTPStatus != 0 &&
			(public.HTTPStatus < _MIN_BUSINESS_HTTP_STATUS || public.HTTPStatus > _MAX_HTTP_STATUS) {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建错误响应器失败: HTTP 状态码不合法")
		}
		cloned[code] = public
	}
	return &ErrorResponder{businessErrors: cloned}, nil
}

// SetTraceID 把已确立的请求关联标识写入当前上下文，供统一响应器放置响应头及框架信封。
func SetTraceID(c *gin.Context, traceID string) {
	c.Set(_TRACE_ID_CONTEXT_KEY, traceID)
}

// TraceID 返回当前请求的关联标识：优先读取 SetTraceID 写入的值，其次兼容读取响应头。
func TraceID(c *gin.Context) string {
	if value, exists := c.Get(_TRACE_ID_CONTEXT_KEY); exists {
		if traceID, ok := value.(string); ok && traceID != "" {
			return traceID
		}
	}
	if traceID := c.Writer.Header().Get(TRACE_ID_HEADER); traceID != "" {
		return traceID
	}
	return c.Writer.Header().Get(REQUEST_ID_HEADER)
}

// RespondError 把业务处理器返回的错误映射为公开业务响应。
//
// 只有错误链中带已注入业务码的错误才写成结构化业务响应；缺少映射或错误未赋码时，
// 按框架 UNKNOWN 错误信封兜底，避免公开内部原因。响应已提交时不再写信封。
func (r *ErrorResponder) RespondError(c *gin.Context, rsp IRsp, err error) {
	if c == nil || c.Writer == nil || err == nil {
		return
	}
	if c.Writer.Written() {
		c.Abort()
		return
	}
	var coded ICodedError
	if r != nil && rsp != nil && errors.As(err, &coded) {
		if public, exists := r.businessErrors[coded.GetCode()]; exists {
			status := public.HTTPStatus
			if status == 0 {
				status = http.StatusOK
			}
			rsp.SetErrorRsp(coded.GetCode(), public.Msg)
			if r.writeJSON(c, status, rsp) {
				c.Abort()
				return
			}
		}
	}
	r.RespondFrameworkError(
		c,
		packet.ErrorCode_UNKNOWN,
		http.StatusInternalServerError,
		_UNKNOWN_PUBLIC_MESSAGE,
	)
}

// RespondFrameworkError 按框架错误码、HTTP 状态码和可公开消息写出框架错误信封。
//
// 只在响应尚未提交时输出；先前仅设置的状态码不算提交，会被本次错误状态码替换。
// 零错误码或空消息会按 UNKNOWN 与默认公开消息兜底，非法 HTTP 状态码回落为 500。
func (r *ErrorResponder) RespondFrameworkError(
	c *gin.Context,
	code packet.ErrorCode,
	httpStatus int,
	msg string,
) {
	if c == nil || c.Writer == nil {
		return
	}
	if c.Writer.Written() {
		c.Abort()
		return
	}
	if code == packet.ErrorCode_OK {
		code = packet.ErrorCode_UNKNOWN
	}
	if strings.TrimSpace(msg) == "" {
		msg = _UNKNOWN_PUBLIC_MESSAGE
	}
	if httpStatus < _MIN_FAILURE_HTTP_STATUS || httpStatus > _MAX_FAILURE_HTTP_STATUS {
		httpStatus = http.StatusInternalServerError
	}
	envelope := &packet.ErrorEnvelope{
		Code:    int32(code),
		Msg:     msg,
		TraceId: TraceID(c),
	}
	if !r.writeJSON(c, httpStatus, envelope) {
		c.Abort()
		return
	}
	c.Abort()
}

// RespondPanic 记录已恢复的 panic，并在响应未提交时写出 INTERNAL 框架错误信封。
//
// 日志只包含链路标识、panic 类型与堆栈，不记录 panic 文本或请求内容，避免凭证与敏感报文进入日志。
// 已提交的响应不重复写信封，但仍记录可关联请求的异常日志。
func (r *ErrorResponder) RespondPanic(c *gin.Context, recovered any) {
	if c == nil || c.Writer == nil {
		return
	}
	slog.Error(
		"处理请求发生异常",
		"trace_id", TraceID(c),
		"panic_type", fmt.Sprintf("%T", recovered),
		"stack", string(debug.Stack()),
	)
	if takeover, ok := c.Writer.(IPanicResponseTakeover); ok {
		takeover.TakeOverPanic()
	}
	r.RespondFrameworkError(
		c,
		packet.ErrorCode_INTERNAL,
		http.StatusInternalServerError,
		_INTERNAL_PUBLIC_MESSAGE,
	)
}

// writeSuccess 在业务成功且响应未提交时写出 200 业务响应；已提交时不重复输出。
func (r *ErrorResponder) writeSuccess(c *gin.Context, rsp IRsp) {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return
	}
	if !r.writeJSON(c, http.StatusOK, rsp) {
		r.RespondFrameworkError(
			c,
			packet.ErrorCode_INTERNAL,
			http.StatusInternalServerError,
			_INTERNAL_PUBLIC_MESSAGE,
		)
	}
}

// writeJSON 只在响应未提交时序列化并写出一次响应，成功写出返回 true。
func (r *ErrorResponder) writeJSON(c *gin.Context, status int, payload any) bool {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return false
	}
	encoded, err := marshalResponseJSON(payload)
	if err != nil {
		c.Error(err)
		return false
	}
	applyTraceHeaders(c)
	c.Header("Content-Type", _JSON_CONTENT_TYPE)
	c.Status(status)
	if _, err := c.Writer.Write(encoded); err != nil {
		c.Error(err)
		return false
	}
	return true
}

// marshalResponseJSON 对 Protobuf 响应使用保留 proto 字段名的 ProtoJSON，对普通夹具退回 encoding/json。
func marshalResponseJSON(payload any) ([]byte, error) {
	if message, ok := payload.(proto.Message); ok {
		return protojson.MarshalOptions{UseProtoNames: true}.Marshal(message)
	}
	return json.Marshal(payload)
}

// applyTraceHeaders 把当前关联标识同步到两个约定响应头；不存在标识时不写空头。
func applyTraceHeaders(c *gin.Context) {
	traceID := TraceID(c)
	if traceID == "" {
		return
	}
	c.Header(TRACE_ID_HEADER, traceID)
	c.Header(REQUEST_ID_HEADER, traceID)
}
