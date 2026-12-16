// Package middleware 编排 Gin 请求的追踪、恢复、限流、消息保护与身份接力。
//
// 本包只拥有运行时机制：验签、防重放与解密的密钥、时间窗、Nonce 屏障、线格式与验证视图
// 全部由组合根注入；身份与入站栅栏由业务模块通过使用方接口提供。
// 中间件不解释栅栏、不保存业务权威状态，也不定义 BFF 线格式或生产容量默认值。
package middleware

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const (
	_REQUEST_CONTEXT_KEY          = "platform-admin.framework.middleware.request-context"
	_PROTECTION_STATE_CONTEXT_KEY = "platform-admin.framework.middleware.protection-state"
	_REQUEST_ID_BYTES             = 16

	_INVALID_REQUEST_MESSAGE       = "请求校验失败"
	_REQUEST_TOO_LARGE_MESSAGE     = "请求报文过大"
	_RATE_LIMITED_MESSAGE          = "请求过于频繁"
	_SECURITY_UNAVAILABLE_MESSAGE  = "安全状态不可用"
	_AUTHENTICATION_FAILED_MESSAGE = "认证失败"
	_INVALID_CONTEXT_MESSAGE       = "请求上下文无效"
	_RESPONSE_TOO_LARGE_MESSAGE    = "响应超过保护上限"
	_INTERNAL_PUBLIC_MESSAGE       = "服务内部错误"

	// _MAX_FRAMEWORK_FAILURE_BYTES 是固定框架错误信封的防御性结构上限，不是业务响应容量参数。
	_MAX_FRAMEWORK_FAILURE_BYTES = 1024
)

// errResponseTooLarge 表示响应缓冲已达到注入上限；捕获器不再保存后续字节。
var errResponseTooLarge = errors.New("middleware: 响应超过保护上限")

// errResponseCommitted 表示响应已真正写入外层 HTTP writer，不得再次写入。
var errResponseCommitted = errors.New("middleware: 响应已提交")

// IRateLimiter 是流量限制机制；限额与实现由组合根注入，本包不内置生产默认值。
type IRateLimiter interface {
	// Allow 返回是否允许继续处理以及依赖错误；错误按拒绝处理。
	Allow(ctx context.Context, key string) (bool, error)
}

// Identity 是业务模块验证后回传的最小身份标识。
type Identity struct {
	TenantKey string // 已验租户标识。
	AccountID string // 已验账号标识。
	SessionID string // 已验会话标识。
}

// RequestContext 是中间件向业务模块转交的最小请求上下文：请求标识、最小身份、不透明栅栏与已验用途。
type RequestContext struct {
	RequestID string   // 当前请求的服务器关联标识。
	Identity  Identity // 已验证的最小身份；登录等无会话入口保持零值。
	Fence     any      // 安全门返回的服务器内不透明请求栅栏；中间件不解释、不持久化。
	Purpose   string   // 已验签名覆盖的交互用途；业务按注册路由复核后传给活动记账。
}

// IIngressGate 将已验证的防重放凭据与业务安全门匹配，并返回只在当前服务器请求内使用的不透明栅栏。
type IIngressGate interface {
	// Admit 匹配防重放凭据与权威安全门；未知状态或错误必须返回错误而不是栅栏。
	Admit(ctx context.Context, receipt NonceReceipt) (any, error)
}

// IAuthenticator 校验指定的 Bearer Access Token 并返回最小身份；由业务模块实现。
type IAuthenticator interface {
	// Authenticate 校验访问凭证；错误或空身份均视为认证失败。
	Authenticate(ctx context.Context, bearer string) (Identity, error)
}

// PipelineOptions 汇总 BuildPipeline 的注入依赖与容量参数；本包不提供生产默认值。
type PipelineOptions struct {
	Clock            IClock                  // 用于时间窗与 Nonce 到期的注入时钟。
	Responder        *handler.ErrorResponder // 统一响应器；所有框架失败经它写出。
	Logger           *slog.Logger            // 结构化日志；为空时使用 slog.Default。
	RateLimiter      IRateLimiter            // 注入的限流器。
	MaxRequestBytes  int64                   // 预解密原始请求报文与明文请求体上限，必须大于 0。
	MaxResponseBytes int                     // 响应序列化、加密与明文输出缓冲上限，必须大于 0。
	Protection       ProtectionOptions       // BFF 专用的传输保护依赖与参数。
}

// Pipeline 是构建后不可变的请求管线；可被多个请求并发使用。
type Pipeline struct {
	clock            IClock
	responder        *handler.ErrorResponder
	logger           *slog.Logger
	rateLimiter      IRateLimiter
	maxRequestBytes  int64
	maxResponseBytes int
	protection       ProtectionOptions
	requestSeq       atomic.Uint64
}

// BuildPipeline 校验注入依赖并构建管线；缺少依赖或容量/时间参数非正时拒绝构建。
func BuildPipeline(options PipelineOptions) (*Pipeline, error) {
	if err := validatePipelineOptions(options); err != nil {
		return nil, err
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Pipeline{
		clock:            options.Clock,
		responder:        options.Responder,
		logger:           logger,
		rateLimiter:      options.RateLimiter,
		maxRequestBytes:  options.MaxRequestBytes,
		maxResponseBytes: options.MaxResponseBytes,
		protection:       options.Protection,
	}, nil
}

// validatePipelineOptions 只做装配期校验，不补默认值，避免把未确认参数伪装成生产配置。
func validatePipelineOptions(options PipelineOptions) error {
	switch {
	case options.Clock == nil:
		return pipelineOptionError("时钟不能为空")
	case options.Responder == nil:
		return pipelineOptionError("统一响应器不能为空")
	case options.RateLimiter == nil:
		return pipelineOptionError("限流器不能为空")
	case options.MaxRequestBytes <= 0:
		return pipelineOptionError("请求报文上限必须大于 0")
	case options.MaxResponseBytes <= 0:
		return pipelineOptionError("响应上限必须大于 0")
	case strings.TrimSpace(options.Protection.Scope) == "":
		return pipelineOptionError("传输作用域不能为空")
	case options.Protection.RequestWindow <= 0:
		return pipelineOptionError("请求时间窗必须大于 0")
	case options.Protection.NonceRetention <= 0:
		return pipelineOptionError("Nonce 保留期必须大于 0")
	case options.Protection.RequestWindow > options.Protection.NonceRetention/2:
		return pipelineOptionError("Nonce 保留期必须至少覆盖两倍请求时间窗")
	case options.Protection.SigningKeys == nil:
		return pipelineOptionError("签名密钥环不能为空")
	case options.Protection.EncryptionKeys == nil:
		return pipelineOptionError("加密密钥环不能为空")
	case options.Protection.Canonicalizer == nil:
		return pipelineOptionError("签名规范化器不能为空")
	case options.Protection.Codec == nil:
		return pipelineOptionError("传输编解码器不能为空")
	case options.Protection.NonceBarrier == nil:
		return pipelineOptionError("Nonce 屏障不能为空")
	case options.Protection.IngressGate == nil:
		return pipelineOptionError("入站安全门不能为空")
	case options.Protection.Authenticator == nil:
		return pipelineOptionError("认证接口不能为空")
	default:
		return nil
	}
}

// pipelineOptionError 把装配期非法参数包装为框架 UNKNOWN 诊断错误。
func pipelineOptionError(detail string) error {
	return uerror.New(packet.ErrorCode_UNKNOWN, "创建中间件管线失败: "+detail)
}

// General 返回通用中间件：分配请求标识、限流、恢复 panic 并记录脱敏访问日志。
// 它不建立 BFF 可信上下文，也不写出受保护响应；BFF 入口应使用 Ingress。
func (p *Pipeline) General() gin.HandlerFunc {
	return func(c *gin.Context) {
		traceID := p.startRequest(c)
		start := time.Now()
		outcome := "ok"
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					outcome = "panic"
					Recover(c, p.responder, p.logger, recovered)
				}
			}()
			if !p.admitRate(c) {
				outcome = "rejected"
				return
			}
			if c.Request != nil && c.Request.Body != nil {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, p.maxRequestBytes)
			}
			c.Next()
		}()
		status := http.StatusOK
		if c.Writer != nil {
			status = c.Writer.Status()
		}
		p.logAccess(c, traceID, start, status, outcome)
	}
}

// Ingress 返回 BFF 入口中间件：通用编排、有界读取、验签、防重放、入站栅栏、解密、
// 已验请求视图与绑定原请求的响应保护。它不提取 Bearer；需要登录态的入口再追加 Session。
func (p *Pipeline) Ingress() gin.HandlerFunc {
	return func(c *gin.Context) {
		p.serveBFF(c)
	}
}

// Session 返回已登录会话入口的身份接力中间件；必须在 Ingress 之后执行。
// 它只从 Authorization 头提取 Bearer，绝不从 Cookie 取身份。
func (p *Pipeline) Session() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestContext, ok := RequestContextFrom(c)
		if c == nil || c.Request == nil || !ok || !isUsableFence(requestContext.Fence) {
			p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusInternalServerError, _INVALID_CONTEXT_MESSAGE)
			return
		}
		bearer, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusUnauthorized, _AUTHENTICATION_FAILED_MESSAGE)
			return
		}
		identity, err := p.protection.Authenticator.Authenticate(c.Request.Context(), bearer)
		if err != nil || identity.AccountID == "" {
			p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusUnauthorized, _AUTHENTICATION_FAILED_MESSAGE)
			return
		}
		requestContext.Identity = identity
		setRequestContext(c, requestContext)
		c.Next()
	}
}

// serveBFF 以缓冲响应包裹整个 BFF 链，失败时由统一响应器接管并统一受保护或拒发可信正文。
func (p *Pipeline) serveBFF(c *gin.Context) {
	traceID := p.startRequest(c)
	start := time.Now()
	original := c.Writer
	capture := newResponseCapture(original, p.maxResponseBytes)
	c.Writer = capture
	outcome := "ok"
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				outcome = "panic"
				Recover(c, p.responder, p.logger, recovered)
			}
		}()
		if !p.admitRate(c) {
			outcome = "rejected"
			return
		}
		if !p.admitBFF(c) {
			outcome = "rejected"
			return
		}
		c.Next()
	}()
	status := p.finalizeBFF(c, capture, original)
	c.Writer = original
	p.logAccess(c, traceID, start, status, outcome)
	c.Abort()
}

// admitRate 调用注入限流器；拒绝或依赖错误都不得进入后续处理或业务。
func (p *Pipeline) admitRate(c *gin.Context) bool {
	ctx := context.Background()
	if c.Request != nil {
		ctx = c.Request.Context()
	}
	allowed, err := p.rateLimiter.Allow(ctx, c.ClientIP())
	if err != nil {
		p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusServiceUnavailable, _SECURITY_UNAVAILABLE_MESSAGE)
		return false
	}
	if !allowed {
		p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusTooManyRequests, _RATE_LIMITED_MESSAGE)
		return false
	}
	return true
}

// admitBFF 按验签、防重放、入站栅栏、解密顺序建立可信上下文；任何失败都不进入业务。
func (p *Pipeline) admitBFF(c *gin.Context) bool {
	if c.Request == nil || c.Request.URL == nil {
		return p.rejectRequest(c)
	}
	raw, outcome := p.readRequestBody(c)
	switch outcome {
	case bodyReadTooLarge:
		p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusRequestEntityTooLarge, _REQUEST_TOO_LARGE_MESSAGE)
		return false
	case bodyReadFailed:
		return p.rejectRequest(c)
	}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return p.rejectRequest(c)
	}
	params := make(map[string]string, len(c.Params))
	for _, param := range c.Params {
		params[param.Key] = param.Value
	}
	input := TransportInput{
		Method:     c.Request.Method,
		Path:       c.Request.URL.Path,
		PathParams: params,
		Query:      query,
		Header:     c.Request.Header,
		Body:       raw,
	}
	envelope, err := p.protection.Codec.DecodeRequest(input)
	if err != nil {
		return p.rejectRequest(c)
	}
	verified, err := p.VerifyRequest(input, envelope)
	if err != nil {
		return p.rejectRequest(c)
	}
	ctx := c.Request.Context()
	receipt, err := p.ClaimNonce(ctx, verified)
	if err != nil {
		p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusServiceUnavailable, _SECURITY_UNAVAILABLE_MESSAGE)
		return false
	}
	fence, err := p.protection.IngressGate.Admit(ctx, receipt)
	if err != nil || !isUsableFence(fence) {
		p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusServiceUnavailable, _SECURITY_UNAVAILABLE_MESSAGE)
		return false
	}
	plaintext, ok := p.openRequestBody(envelope)
	if !ok {
		return p.rejectRequest(c)
	}
	handler.SetRequestView(c, &verifiedRequestView{
		method:     input.Method,
		pathParams: cloneStringMap(params),
		query:      cloneQuery(query),
		hasBody:    envelope.Body != nil,
		body:       plaintext,
	})
	setRequestContext(c, RequestContext{
		RequestID: handler.TraceID(c),
		Fence:     fence,
		Purpose:   verified.Scope.Purpose,
	})
	setProtectionState(c, protectionState{binding: ResponseBinding{
		Method:        verified.Scope.Method,
		Path:          verified.Scope.Path,
		Scope:         verified.Scope.Scope,
		Nonce:         verified.Scope.Nonce,
		RequestDigest: verified.Digest,
	}})
	return true
}

// bodyReadOutcome 区分有界读取成功、超限与读取失败。
type bodyReadOutcome int

const (
	bodyReadOK bodyReadOutcome = iota
	bodyReadTooLarge
	bodyReadFailed
)

// readRequestBody 在解密前有界读取原始报文；GET 不读取请求体并固定按无体语义处理。
func (p *Pipeline) readRequestBody(c *gin.Context) ([]byte, bodyReadOutcome) {
	if c.Request.Body == nil || c.Request.Body == http.NoBody {
		return nil, bodyReadOK
	}
	if c.Request.Method == http.MethodGet {
		_ = c.Request.Body.Close()
		c.Request.Body = http.NoBody
		return nil, bodyReadOK
	}
	original := c.Request.Body
	raw, err := io.ReadAll(io.LimitReader(original, p.maxRequestBytes+1))
	_ = original.Close()
	if err != nil {
		return nil, bodyReadFailed
	}
	if int64(len(raw)) > p.maxRequestBytes {
		return nil, bodyReadTooLarge
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, bodyReadOK
}

// openRequestBody 在签名、防重放与安全门通过后才解密请求体，并再次执行上限检查。
func (p *Pipeline) openRequestBody(envelope RequestEnvelope) ([]byte, bool) {
	if envelope.Body == nil {
		return nil, true
	}
	if int64(len(envelope.Body.Ciphertext)) > p.maxRequestBytes {
		return nil, false
	}
	plaintext, err := p.decryptBody(envelope.Body, int(p.maxRequestBytes))
	if err != nil {
		return nil, false
	}
	return plaintext, true
}

// verifiedRequestView 是安全链路写入上下文、供 handler.Register 绑定的只读已验请求视图。
type verifiedRequestView struct {
	method     string
	pathParams map[string]string
	query      url.Values
	hasBody    bool
	body       []byte
}

// Method 返回已验 HTTP 方法。
func (v *verifiedRequestView) Method() string { return v.method }

// PathParams 返回已验路径模板参数。
func (v *verifiedRequestView) PathParams() map[string]string { return v.pathParams }

// Query 返回已验查询参数。
func (v *verifiedRequestView) Query() url.Values { return v.query }

// HasBody 返回是否存在已解密请求体。
func (v *verifiedRequestView) HasBody() bool { return v.hasBody }

// Body 返回已解密且有界的请求体字节。
func (v *verifiedRequestView) Body() []byte { return v.body }

var _ handler.IRequestView = (*verifiedRequestView)(nil)

// protectionState 只在服务器请求内保存响应绑定，不进入业务可见的 RequestContext。
type protectionState struct {
	binding ResponseBinding
}

// RequestContextFrom 读取 Ingress 建立的当前请求最小上下文；尚未建立或类型不符时返回 false。
func RequestContextFrom(c *gin.Context) (RequestContext, bool) {
	if c == nil {
		return RequestContext{}, false
	}
	value, exists := c.Get(_REQUEST_CONTEXT_KEY)
	if !exists {
		return RequestContext{}, false
	}
	requestContext, ok := value.(RequestContext)
	return requestContext, ok
}

// setRequestContext 写入最小请求上下文。
func setRequestContext(c *gin.Context, requestContext RequestContext) {
	c.Set(_REQUEST_CONTEXT_KEY, requestContext)
}

// protectionStateFrom 读取当前请求的响应绑定；只有 Ingress 成功建立可信上下文后才存在。
func protectionStateFrom(c *gin.Context) (protectionState, bool) {
	value, exists := c.Get(_PROTECTION_STATE_CONTEXT_KEY)
	if !exists {
		return protectionState{}, false
	}
	state, ok := value.(protectionState)
	return state, ok
}

// setProtectionState 保存当前请求的响应绑定。
func setProtectionState(c *gin.Context, state protectionState) {
	c.Set(_PROTECTION_STATE_CONTEXT_KEY, state)
}

// respondFailure 经统一响应器写出框架错误信封并中止后续处理器。
func (p *Pipeline) respondFailure(c *gin.Context, code packet.ErrorCode, status int, msg string) {
	p.responder.RespondFrameworkError(c, code, status, msg)
	c.Abort()
}

// rejectRequest 以固定公开文案拒绝不可信或超限请求，不泄露底层原因。
func (p *Pipeline) rejectRequest(c *gin.Context) bool {
	p.respondFailure(c, packet.ErrorCode_UNKNOWN, http.StatusBadRequest, _INVALID_REQUEST_MESSAGE)
	return false
}

// isBFFMethod 只接受 handler.Register 支持的五个常规 HTTP 方法。
func isBFFMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// isUsableFence 拒绝 nil 接口及其底层的 typed-nil，确保可信上下文确实携带安全门栅栏。
func isUsableFence(fence any) bool {
	if fence == nil {
		return false
	}
	value := reflect.ValueOf(fence)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return !value.IsNil()
	default:
		return true
	}
}

// bearerToken 只从 Authorization 值中提取非空 Bearer 凭证，不接收 Cookie 或其它来源。
func bearerToken(authorization string) (string, bool) {
	parts := strings.Fields(authorization)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

// startRequest 复用已有链路标识或生成服务器请求标识，并同步两个约定响应头。
func (p *Pipeline) startRequest(c *gin.Context) string {
	traceID := handler.TraceID(c)
	if traceID == "" {
		traceID = p.newRequestID()
		handler.SetTraceID(c, traceID)
	}
	c.Header(handler.TRACE_ID_HEADER, traceID)
	c.Header(handler.REQUEST_ID_HEADER, traceID)
	return traceID
}

// newRequestID 优先使用密码学随机数生成链路标识；随机源不可用时退回时间与单调序号。
func (p *Pipeline) newRequestID() string {
	var raw [_REQUEST_ID_BYTES]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("%x%x", time.Now().UnixNano(), p.requestSeq.Add(1))
}

// Recover 是 panic 恢复边界：记录只含链路标识、panic 类型与堆栈的 ERROR 日志，
// 未提交时由统一响应器写 INTERNAL 框架错误，已提交时不再写响应。
func Recover(c *gin.Context, responder *handler.ErrorResponder, logger *slog.Logger, recovered any) {
	if c == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	traceID := ""
	if c.Writer != nil {
		traceID = handler.TraceID(c)
	}
	logger.Error(
		"处理请求发生异常",
		"trace_id", traceID,
		"panic_type", fmt.Sprintf("%T", recovered),
		"stack", string(debug.Stack()),
	)
	if takeover, ok := c.Writer.(handler.IPanicResponseTakeover); ok {
		takeover.TakeOverPanic()
	}
	if responder == nil {
		c.Abort()
		return
	}
	responder.RespondFrameworkError(
		c,
		packet.ErrorCode_INTERNAL,
		http.StatusInternalServerError,
		_INTERNAL_PUBLIC_MESSAGE,
	)
}

// logAccess 只记录可公开上下文：链路标识、方法、路由模板、状态、耗时与结果分类。
func (p *Pipeline) logAccess(c *gin.Context, traceID string, start time.Time, status int, outcome string) {
	method := ""
	route := ""
	if c.Request != nil {
		method = c.Request.Method
		route = c.FullPath()
	}
	p.logger.Info(
		"请求处理完成",
		"trace_id", traceID,
		"method", method,
		"route", route,
		"status", status,
		"duration_ms", time.Since(start).Milliseconds(),
		"outcome", outcome,
	)
}

// finalizeBFF 根据是否建立可信上下文处理缓冲响应：可信时保护并绑定原请求，
// 未建立时只原样交出统一响应器写出的框架错误，不产生可被当作可信业务结果的正文。
func (p *Pipeline) finalizeBFF(c *gin.Context, capture *responseCapture, original gin.ResponseWriter) int {
	state, trusted := protectionStateFrom(c)
	if !trusted {
		return capture.commit(original)
	}
	if capture.overflow {
		capture.reset()
		capture.limit = p.failureEnvelopeLimit()
		p.responder.RespondFrameworkError(
			c,
			packet.ErrorCode_INTERNAL,
			http.StatusInternalServerError,
			_RESPONSE_TOO_LARGE_MESSAGE,
		)
	}
	protected, err := p.protectResponse(state.binding, capture.status, capture.body, capture.limit)
	if err != nil {
		return p.finishWithFrameworkFailure(c, capture)
	}
	encoded, err := p.protection.Codec.EncodeResponse(protected)
	if err != nil || len(encoded.Body) == 0 {
		return p.finishWithFrameworkFailure(c, capture)
	}
	writer := capture.ResponseWriter
	capture.restoreBaseHeader()
	applyTraceHeaders(writer, handler.TraceID(c))
	if encoded.ContentType != "" {
		writer.Header().Set("Content-Type", encoded.ContentType)
	}
	writer.Header().Del("Content-Length")
	writer.WriteHeader(capture.status)
	capture.markCommitted()
	if _, writeErr := writer.Write(encoded.Body); writeErr != nil {
		p.logger.Error("写出受保护响应失败", "trace_id", handler.TraceID(c))
	}
	return capture.status
}

// finishWithFrameworkFailure 丢弃已缓冲的响应明文，只经统一响应器写出脱敏的框架错误。
func (p *Pipeline) finishWithFrameworkFailure(c *gin.Context, capture *responseCapture) int {
	capture.reset()
	capture.limit = p.failureEnvelopeLimit()
	p.responder.RespondFrameworkError(
		c,
		packet.ErrorCode_INTERNAL,
		http.StatusInternalServerError,
		_INTERNAL_PUBLIC_MESSAGE,
	)
	return capture.commit(capture.ResponseWriter)
}

// failureEnvelopeLimit 允许固定框架错误信封越过业务响应上限，但仍受结构上限约束。
func (p *Pipeline) failureEnvelopeLimit() int {
	if p.maxResponseBytes > _MAX_FRAMEWORK_FAILURE_BYTES {
		return p.maxResponseBytes
	}
	return _MAX_FRAMEWORK_FAILURE_BYTES
}

// applyTraceHeaders 把链路标识写入两个约定响应头；空标识不写空头。
func applyTraceHeaders(writer gin.ResponseWriter, traceID string) {
	if traceID == "" {
		return
	}
	writer.Header().Set(handler.TRACE_ID_HEADER, traceID)
	writer.Header().Set(handler.REQUEST_ID_HEADER, traceID)
}

// responseCapture 在统一提交前缓冲 Gin 响应并限制明文大小。
// 它区分“已写入私有缓冲”（尚未对外提交）与“已对外层 HTTP writer 提交”两种状态。
type responseCapture struct {
	gin.ResponseWriter
	status     int
	size       int
	buffered   bool
	committed  bool
	overflow   bool
	body       []byte
	limit      int
	baseHeader http.Header
}

// newResponseCapture 包装原始响应写入器并记录基线响应头，供保护输出时恢复到基线。
func newResponseCapture(writer gin.ResponseWriter, limit int) *responseCapture {
	return &responseCapture{
		ResponseWriter: writer,
		status:         http.StatusOK,
		limit:          limit,
		baseHeader:     cloneHeader(writer.Header()),
	}
}

var _ gin.ResponseWriter = (*responseCapture)(nil)
var _ handler.IPanicResponseTakeover = (*responseCapture)(nil)

// Header 返回底层响应头映射；保护输出前会恢复到构造时的基线。
func (w *responseCapture) Header() http.Header { return w.ResponseWriter.Header() }

// WriteHeader 按标准 ResponseWriter 语义记录状态码；正文写入后的状态设置被忽略且不清空正文。
func (w *responseCapture) WriteHeader(code int) {
	if code <= 0 || w.committed || w.Written() {
		return
	}
	w.status = code
}

// WriteHeaderNow 保持缓冲，不提前提交。
func (w *responseCapture) WriteHeaderNow() {}

// Write 在注入上限内缓冲响应；超限后丢弃缓冲并不再保存后续字节。
func (w *responseCapture) Write(p []byte) (int, error) {
	if w.committed {
		return 0, errResponseCommitted
	}
	if w.overflow {
		return 0, errResponseTooLarge
	}
	if len(w.body)+len(p) > w.limit {
		w.overflow = true
		w.buffered = false
		w.body = nil
		w.size = 0
		return 0, errResponseTooLarge
	}
	w.body = append(w.body, p...)
	w.size = len(w.body)
	w.buffered = len(w.body) > 0
	return len(p), nil
}

// WriteString 以缓冲写入字符串。
func (w *responseCapture) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// Status 返回当前缓冲的状态码。
func (w *responseCapture) Status() int { return w.status }

// Size 返回当前缓冲的字节数。
func (w *responseCapture) Size() int { return w.size }

// Written 返回正文是否已写入响应（包括仅写入私有缓冲），保持标准 ResponseWriter 语义。
// 是否真正对外提交由 committed 区分，不能把缓冲写入直接当作外部提交。
func (w *responseCapture) Written() bool { return w.buffered || w.committed || w.overflow }

// Flush 保持缓冲，不提前提交。
func (w *responseCapture) Flush() {}

// Hijack 在受保护缓冲区中不可用。
func (w *responseCapture) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, fmt.Errorf("受保护响应不支持连接劫持")
}

// Pusher 在提交前不可用。
func (w *responseCapture) Pusher() http.Pusher { return nil }

// CloseNotify 透传底层连接的关闭通知，仅用于兼容 gin.ResponseWriter。
func (w *responseCapture) CloseNotify() <-chan bool { return w.ResponseWriter.CloseNotify() }

// reset 丢弃已缓冲明文并恢复到基线响应头和初始状态，供统一响应器写脱敏错误。
func (w *responseCapture) reset() {
	w.status = http.StatusOK
	w.size = 0
	w.buffered = false
	w.committed = false
	w.overflow = false
	w.body = nil
	w.restoreBaseHeader()
}

// markCommitted 标记响应已写入外层 HTTP writer；此后不得再次写入或改写状态。
func (w *responseCapture) markCommitted() {
	w.committed = true
	w.buffered = false
}

// TakeOverPanic 实现 handler.IPanicResponseTakeover：仅在尚未真正对外提交时丢弃私有缓冲并恢复可写状态，
// 让统一响应器写出 INTERNAL 错误；已提交时返回 false 且不改写任何状态。
func (w *responseCapture) TakeOverPanic() bool {
	if w.committed {
		return false
	}
	w.reset()
	return true
}

// restoreBaseHeader 删除处理过程中新增的响应头并恢复构造时基线。
func (w *responseCapture) restoreBaseHeader() {
	header := w.ResponseWriter.Header()
	for key := range header {
		delete(header, key)
	}
	for key, values := range w.baseHeader {
		header[key] = append([]string(nil), values...)
	}
}

// commit 把当前缓冲区原样提交到底层写入器，只写一次并返回最终状态码。
func (w *responseCapture) commit(writer gin.ResponseWriter) int {
	status := w.status
	if status < 100 || status > 599 {
		status = http.StatusOK
	}
	if w.committed {
		return status
	}
	writer.WriteHeader(status)
	w.markCommitted()
	if len(w.body) > 0 {
		_, _ = writer.Write(w.body)
	}
	return status
}

// cloneHeader 深拷贝响应头；nil 头返回空映射以简化恢复逻辑。
func cloneHeader(header http.Header) http.Header {
	cloned := make(http.Header, len(header))
	for key, values := range header {
		cloned[key] = append([]string(nil), values...)
	}
	return cloned
}
