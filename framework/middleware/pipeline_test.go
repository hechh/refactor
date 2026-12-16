package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

// newTestEngine 创建不带默认中间件的 Gin 测试引擎。
func newTestEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	return gin.New()
}

// Test_BuildPipeline_RejectsInvalidOptions 校验缺失依赖、非法容量与时间参数及非法密钥环都在装配期被拒绝。
func Test_BuildPipeline_RejectsInvalidOptions(t *testing.T) {
	f := newTestFixture(t)
	base := f.options
	tests := []struct {
		name   string
		mutate func(*PipelineOptions)
	}{
		{name: "时钟为空", mutate: func(options *PipelineOptions) { options.Clock = nil }},
		{name: "响应器为空", mutate: func(options *PipelineOptions) { options.Responder = nil }},
		{name: "限流器为空", mutate: func(options *PipelineOptions) { options.RateLimiter = nil }},
		{name: "请求上限为零", mutate: func(options *PipelineOptions) { options.MaxRequestBytes = 0 }},
		{name: "请求上限为负", mutate: func(options *PipelineOptions) { options.MaxRequestBytes = -1 }},
		{name: "响应上限为零", mutate: func(options *PipelineOptions) { options.MaxResponseBytes = 0 }},
		{name: "响应上限为负", mutate: func(options *PipelineOptions) { options.MaxResponseBytes = -1 }},
		{name: "作用域为空", mutate: func(options *PipelineOptions) { options.Protection.Scope = "" }},
		{name: "作用域为空白", mutate: func(options *PipelineOptions) { options.Protection.Scope = "  " }},
		{name: "请求时间窗为零", mutate: func(options *PipelineOptions) { options.Protection.RequestWindow = 0 }},
		{name: "请求时间窗为负", mutate: func(options *PipelineOptions) { options.Protection.RequestWindow = -time.Second }},
		{name: "Nonce 保留期为零", mutate: func(options *PipelineOptions) { options.Protection.NonceRetention = 0 }},
		{name: "Nonce 保留期为负", mutate: func(options *PipelineOptions) { options.Protection.NonceRetention = -time.Second }},
		{name: "Nonce 保留期不足两倍时间窗", mutate: func(options *PipelineOptions) {
			options.Protection.RequestWindow = 30 * time.Second
			options.Protection.NonceRetention = 59 * time.Second
		}},
		{name: "签名密钥环为空", mutate: func(options *PipelineOptions) { options.Protection.SigningKeys = nil }},
		{name: "加密密钥环为空", mutate: func(options *PipelineOptions) { options.Protection.EncryptionKeys = nil }},
		{name: "规范化器为空", mutate: func(options *PipelineOptions) { options.Protection.Canonicalizer = nil }},
		{name: "编解码器为空", mutate: func(options *PipelineOptions) { options.Protection.Codec = nil }},
		{name: "Nonce 屏障为空", mutate: func(options *PipelineOptions) { options.Protection.NonceBarrier = nil }},
		{name: "入站安全门为空", mutate: func(options *PipelineOptions) { options.Protection.IngressGate = nil }},
		{name: "认证接口为空", mutate: func(options *PipelineOptions) { options.Protection.Authenticator = nil }},
	}
	for _, testCase := range tests {
		t.Run("[BR-20/AC-54] "+testCase.name, func(t *testing.T) {
			options := base
			testCase.mutate(&options)
			pipeline, err := BuildPipeline(options)
			if err == nil || pipeline != nil {
				t.Fatalf("非法选项应被拒绝: got pipeline=%v err=%v, want pipeline=nil err!=nil", pipeline, err)
			}
			var coded *uerror.UError
			if !errors.As(err, &coded) || coded.GetCode() != int32(packet.ErrorCode_UNKNOWN) {
				t.Fatalf("装配错误应使用 UNKNOWN 诊断码: got err=%v, want UNKNOWN coded error", err)
			}
		})
	}

	t.Run("[BR-20/AC-54] 密钥环校验", func(t *testing.T) {
		valid := []KeyMaterial{{ID: "k1", Secret: testSecret(0x31)}}
		ringCases := []struct {
			name string
			call func() (*KeyRing, error)
		}{
			{name: "签名活跃标识为空", call: func() (*KeyRing, error) {
				return NewSigningKeyRing("", valid)
			}},
			{name: "加密活跃标识为空", call: func() (*KeyRing, error) {
				return NewEncryptionKeyRing(" ", valid)
			}},
			{name: "没有密钥", call: func() (*KeyRing, error) {
				return NewSigningKeyRing("k1", nil)
			}},
			{name: "密钥标识为空", call: func() (*KeyRing, error) {
				return NewSigningKeyRing("k1", []KeyMaterial{{ID: "", Secret: testSecret(0x31)}})
			}},
			{name: "密钥标识重复", call: func() (*KeyRing, error) {
				return NewSigningKeyRing("k1", []KeyMaterial{
					{ID: "k1", Secret: testSecret(0x31)},
					{ID: "k1", Secret: testSecret(0x32)},
				})
			}},
			{name: "签名密钥过短", call: func() (*KeyRing, error) {
				return NewSigningKeyRing("k1", []KeyMaterial{{ID: "k1", Secret: testSecret(0x31)[:31]}})
			}},
			{name: "加密密钥长度错误", call: func() (*KeyRing, error) {
				return NewEncryptionKeyRing("k1", []KeyMaterial{{ID: "k1", Secret: testSecret(0x31)[:31]}})
			}},
			{name: "活跃密钥不在环中", call: func() (*KeyRing, error) {
				return NewSigningKeyRing("k2", valid)
			}},
		}
		for _, testCase := range ringCases {
			t.Run("[BR-20/AC-54] "+testCase.name, func(t *testing.T) {
				ring, err := testCase.call()
				if err == nil || ring != nil {
					t.Fatalf("非法密钥环应被拒绝: got ring=%v err=%v, want ring=nil err!=nil", ring, err)
				}
			})
		}
	})
}

// Test_BuildPipeline_GeneralMiddleware 覆盖通用链的请求标识、脱敏日志、限流拒绝、panic 恢复与请求体上限。
func Test_BuildPipeline_GeneralMiddleware(t *testing.T) {
	t.Run("[BR-22/AC-59] 通用链请求标识与脱敏访问日志", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.Use(pipeline.General())
		var calls atomic.Int32
		var observedTrace string
		var hasRequestContext atomic.Bool
		router.GET("/plain", func(c *gin.Context) {
			calls.Add(1)
			observedTrace = handler.TraceID(c)
			_, hasRequestContextValue := RequestContextFrom(c)
			hasRequestContext.Store(hasRequestContextValue)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request := httptest.NewRequest(
			http.MethodGet,
			"/plain?token=SECRET-QUERY-VALUE",
			nil,
		)
		request.Header.Set("Authorization", "Bearer SECRET-HEADER-VALUE")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)

		if recorder.Code != http.StatusOK || calls.Load() != 1 {
			t.Fatalf("通用请求结果 = %d calls=%d, want 200/1", recorder.Code, calls.Load())
		}
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		if traceID == "" || traceID != recorder.Header().Get(handler.REQUEST_ID_HEADER) || traceID != observedTrace {
			t.Fatalf("请求标识未建立或未一致传播: got trace=%q request=%q observed=%q, want 三者非空且相等",
				traceID, recorder.Header().Get(handler.REQUEST_ID_HEADER), observedTrace)
		}
		if hasRequestContext.Load() {
			t.Fatalf("通用链不应建立 BFF 可信上下文: input method=GET path=/plain, got present=true, want present=false")
		}
		logs := f.logBuf.String()
		if !strings.Contains(logs, traceID) || !strings.Contains(logs, "/plain") {
			t.Fatalf("访问日志未关联请求标识或路由: got logs=%s, want 含 trace_id 与路由", logs)
		}
		for _, secret := range []string{"SECRET-QUERY-VALUE", "SECRET-HEADER-VALUE", "Bearer SECRET-HEADER-VALUE"} {
			if strings.Contains(logs, secret) {
				t.Fatalf("访问日志泄露敏感内容: input secret=%q, got logs=%s, want 不含该敏感值", secret, logs)
			}
		}
	})

	t.Run("[BR-22/AC-58] 限流拒绝和限流器错误不调用业务", func(t *testing.T) {
		tests := []struct {
			name       string
			arrange    func(*fakeLimiter)
			wantStatus int
			wantMsg    string
		}{
			{
				name:       "限流拒绝",
				arrange:    func(limiter *fakeLimiter) { limiter.allowed = false },
				wantStatus: http.StatusTooManyRequests,
				wantMsg:    _RATE_LIMITED_MESSAGE,
			},
			{
				name:       "限流器错误",
				arrange:    func(limiter *fakeLimiter) { limiter.err = errors.New("limiter unavailable") },
				wantStatus: http.StatusServiceUnavailable,
				wantMsg:    _SECURITY_UNAVAILABLE_MESSAGE,
			},
		}
		for _, testCase := range tests {
			t.Run("[BR-22/AC-58] "+testCase.name, func(t *testing.T) {
				f := newTestFixture(t)
				testCase.arrange(f.limiter)
				pipeline := f.pipeline(t)
				router := newTestEngine()
				router.Use(pipeline.General())
				var calls atomic.Int32
				router.GET("/limited", func(c *gin.Context) {
					calls.Add(1)
					c.Status(http.StatusOK)
				})
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/limited", nil))
				if recorder.Code != testCase.wantStatus || calls.Load() != 0 {
					t.Fatalf("限流结果 = %d calls=%d, want %d/0", recorder.Code, calls.Load(), testCase.wantStatus)
				}
				assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, testCase.wantMsg)
			})
		}
	})

	t.Run("[BR-22/AC-59] 未提交 panic 由统一响应器接管且日志不含 panic 文本", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.Use(pipeline.General())
		router.GET("/panic", func(c *gin.Context) {
			panic("SECRET-PANIC-TEXT")
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/panic", nil))
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("恢复后的状态码 = %d, want 500", recorder.Code)
		}
		assertFrameworkEnvelope(t, recorder.Body.Bytes(), 1, _INTERNAL_PUBLIC_MESSAGE)
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		if traceID == "" {
			t.Fatalf("panic 响应缺少请求标识: input method=GET path=/panic, got trace_id 为空, want non-empty")
		}
		logs := f.logBuf.String()
		if !strings.Contains(logs, traceID) || !strings.Contains(logs, "panic_type") {
			t.Fatalf("panic 日志未包含可关联的公开上下文: got logs=%s, want 含 trace_id 与 panic_type", logs)
		}
		if strings.Contains(logs, "SECRET-PANIC-TEXT") {
			t.Fatalf("panic 日志泄露异常文本: input panic=SECRET-PANIC-TEXT, got logs=%s, want 不含异常文本", logs)
		}
	})

	t.Run("[BR-22/AC-58] 通用链按注入上限截断过大请求体", func(t *testing.T) {
		f := newTestFixture(t)
		f.options.MaxRequestBytes = 8
		pipeline := buildTestPipeline(t, f.options)
		router := newTestEngine()
		router.Use(pipeline.General())
		var readErr atomic.Value
		router.POST("/echo", func(c *gin.Context) {
			_, err := io.ReadAll(c.Request.Body)
			readErr.Store(err)
			if err != nil {
				c.String(http.StatusRequestEntityTooLarge, "too large")
				return
			}
			c.String(http.StatusOK, "ok")
		})
		request := httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader("0123456789abcdef"))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("超限请求状态 = %d, want 413", recorder.Code)
		}
		err, _ := readErr.Load().(error)
		var maxBytesError *http.MaxBytesError
		if !errors.As(err, &maxBytesError) {
			t.Fatalf("请求体读取错误 = %v, want *http.MaxBytesError", err)
		}
	})
}

// Test_Recover_UncommittedAndCommitted 覆盖 Recover 对未提交和已提交响应的单次写入边界及脱敏日志。
func Test_Recover_UncommittedAndCommitted(t *testing.T) {
	t.Run("[BR-22/AC-59] 未提交异常由统一响应器接管", func(t *testing.T) {
		responder, err := handler.NewErrorResponder(nil)
		if err != nil {
			t.Fatalf("创建响应器失败: got err=%v, want err=nil", err)
		}
		buffer := &lockedBuffer{}
		logger := slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
		router := newTestEngine()
		router.GET("/recover", func(c *gin.Context) {
			handler.SetTraceID(c, "trace-recover-uncommitted")
			Recover(c, responder, logger, "SECRET-PANIC-VALUE")
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/recover", nil))
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("恢复后状态 = %d, want 500", recorder.Code)
		}
		assertFrameworkEnvelope(t, recorder.Body.Bytes(), 1, _INTERNAL_PUBLIC_MESSAGE)
		if !strings.Contains(recorder.Body.String(), "trace-recover-uncommitted") {
			t.Fatalf("框架错误信封缺少请求标识: input trace_id=trace-recover-uncommitted, "+
				"got body=%s, want 含该 trace_id", recorder.Body.String())
		}
		logs := buffer.String()
		if !strings.Contains(logs, "trace-recover-uncommitted") || !strings.Contains(logs, "panic_type") {
			t.Fatalf("恢复日志缺少可关联上下文: got logs=%s, want 含 trace_id 与 panic_type", logs)
		}
		if strings.Contains(logs, "SECRET-PANIC-VALUE") {
			t.Fatalf("恢复日志泄露 panic 文本: input panic=SECRET-PANIC-VALUE, got logs=%s, want 不含异常文本", logs)
		}
	})

	t.Run("[BR-22/AC-59] 已提交响应不重复写信封", func(t *testing.T) {
		responder, err := handler.NewErrorResponder(nil)
		if err != nil {
			t.Fatalf("创建响应器失败: got err=%v, want err=nil", err)
		}
		buffer := &lockedBuffer{}
		logger := slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
		router := newTestEngine()
		router.GET("/recover", func(c *gin.Context) {
			handler.SetTraceID(c, "trace-recover-committed")
			c.String(http.StatusOK, "already-committed")
			Recover(c, responder, logger, "SECRET-PANIC-2")
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/recover", nil))
		if recorder.Code != http.StatusOK || recorder.Body.String() != "already-committed" {
			t.Fatalf("已提交响应被改写: got code=%d body=%q, want code=200 body=already-committed",
				recorder.Code, recorder.Body.String())
		}
		logs := buffer.String()
		if !strings.Contains(logs, "trace-recover-committed") || !strings.Contains(logs, "panic_type") {
			t.Fatalf("已提交 panic 日志缺少可关联上下文: got logs=%s, want 含 trace_id 与 panic_type", logs)
		}
		if strings.Contains(logs, "SECRET-PANIC-2") {
			t.Fatalf("已提交 panic 日志泄露异常文本: input panic=SECRET-PANIC-2, got logs=%s, want 不含异常文本", logs)
		}
	})
}

// Test_BuildPipeline_SignatureClockAndTamperRejectBeforeBusiness 覆盖签名、请求体、查询、授权、用途、作用域与时间窗拒绝。
func Test_BuildPipeline_SignatureClockAndTamperRejectBeforeBusiness(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *testFixture) *http.Request
	}{
		{
			name: "[BR-20/AC-54] 签名被篡改",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-tamper-sig", Plaintext: []byte(`{}`)})
				meta := readTestMetadata(t, request)
				meta.Signature = append([]byte(nil), meta.Signature...)
				meta.Signature[0] ^= 0xFF
				writeTestMetadata(t, request, meta)
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 请求体被篡改",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-tamper-body", Plaintext: []byte(`{"name":"alice"}`)})
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Fatalf("读取测试请求体失败: got err=%v, want err=nil", err)
				}
				body[len(body)-1] ^= 0xFF
				request.Body = io.NopCloser(bytes.NewReader(body))
				request.ContentLength = int64(len(body))
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 查询被篡改",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{
					Nonce:     "nonce-tamper-query",
					Query:     url.Values{"page": {"1"}},
					Plaintext: []byte(`{}`),
				})
				request.URL.RawQuery = "page=2"
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 授权头被篡改",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{
					Nonce:         "nonce-tamper-auth",
					Authorization: "Bearer " + _testBearer,
					Plaintext:     []byte(`{}`),
				})
				request.Header.Set("Authorization", "Bearer other-token")
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 交互用途被篡改",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-tamper-purpose", Plaintext: []byte(`{}`)})
				meta := readTestMetadata(t, request)
				meta.Purpose = "background"
				writeTestMetadata(t, request, meta)
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 请求超过时间窗",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-expired", Plaintext: []byte(`{}`)})
				f.clock.advance(f.options.Protection.RequestWindow + time.Nanosecond)
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 签发时间位于未来时间窗外",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{
					Nonce:     "nonce-future",
					IssuedAt:  f.clock.Now().Add(f.options.Protection.RequestWindow + time.Nanosecond),
					Plaintext: []byte(`{}`),
				})
				return request
			},
		},
		{
			name: "[BR-20/AC-54] 作用域不匹配",
			prepare: func(t *testing.T, f *testFixture) *http.Request {
				request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-tamper-scope", Plaintext: []byte(`{}`)})
				meta := readTestMetadata(t, request)
				meta.Scope = "bff/other"
				writeTestMetadata(t, request, meta)
				return request
			},
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			f := newTestFixture(t)
			pipeline := f.pipeline(t)
			var businessCalls atomic.Int32
			router := newTestEngine()
			router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
				businessCalls.Add(1)
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			request := testCase.prepare(t, f)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("被篡改请求状态 = %d, want 400; body=%s", recorder.Code, recorder.Body.String())
			}
			if businessCalls.Load() != 0 {
				t.Fatalf("被篡改请求调用了业务: got calls=%d, want calls=0", businessCalls.Load())
			}
			if f.barrier.claimCount() != 0 || f.gate.callCount() != 0 || f.auth.callCount() != 0 {
				t.Fatalf("验签失败仍触发后续依赖: got barrier=%d gate=%d auth=%d, want 0/0/0",
					f.barrier.claimCount(), f.gate.callCount(), f.auth.callCount())
			}
			assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _INVALID_REQUEST_MESSAGE)
		})
	}
}

// Test_BuildPipeline_SecurityGateFailuresStopBeforeBusiness 覆盖屏障错误、残缺回执和安全门失败在业务之前拒绝。
func Test_BuildPipeline_SecurityGateFailuresStopBeforeBusiness(t *testing.T) {
	tests := []struct {
		name     string
		arrange  func(*testFixture)
		wantGate int
	}{
		{
			name: "Nonce 屏障错误",
			arrange: func(f *testFixture) {
				f.barrier.claimErr = errors.New("redis security state unknown")
			},
			wantGate: 0,
		},
		{
			name: "Nonce 回执缺少写端代次",
			arrange: func(f *testFixture) {
				f.barrier.receiptMutator = func(receipt *NonceReceipt) { receipt.WriterGeneration = "" }
			},
			wantGate: 0,
		},
		{
			name: "入站安全门错误",
			arrange: func(f *testFixture) {
				f.gate.err = errors.New("gate closed")
			},
			wantGate: 1,
		},
		{
			name: "入站安全门未返回栅栏",
			arrange: func(f *testFixture) {
				f.gate.nilFence = true
			},
			wantGate: 1,
		},
		{
			name: "入站安全门返回 typed-nil 栅栏",
			arrange: func(f *testFixture) {
				f.gate.typedNilFence = true
			},
			wantGate: 1,
		},
	}
	for _, testCase := range tests {
		t.Run("[BR-19/AC-50] "+testCase.name, func(t *testing.T) {
			f := newTestFixture(t)
			testCase.arrange(f)
			pipeline := f.pipeline(t)
			var businessCalls atomic.Int32
			router := newTestEngine()
			router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
				businessCalls.Add(1)
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-gate-failure", Plaintext: []byte(`{}`)})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusServiceUnavailable {
				t.Fatalf("安全状态不可用时状态 = %d, want 503; body=%s", recorder.Code, recorder.Body.String())
			}
			if businessCalls.Load() != 0 || f.auth.callCount() != 0 {
				t.Fatalf("安全状态不可用仍调用业务或认证: got business=%d auth=%d, want 0/0", businessCalls.Load(), f.auth.callCount())
			}
			if f.barrier.claimCount() != 1 || f.gate.callCount() != testCase.wantGate {
				t.Fatalf("占用 %d 次、安全门 %d 次, want 1/%d",
					f.barrier.claimCount(), f.gate.callCount(), testCase.wantGate)
			}
			assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _SECURITY_UNAVAILABLE_MESSAGE)
		})
	}

	t.Run("[BR-20/AC-54] 传输解码失败不占用 Nonce 也不调用业务", func(t *testing.T) {
		f := newTestFixture(t)
		f.codec.decodeErr = errors.New("malformed envelope")
		pipeline := f.pipeline(t)
		var businessCalls atomic.Int32
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			businessCalls.Add(1)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, _ := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-decode-error",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{}`),
		})
		canonicalBefore := f.canonicalizer.requestCount()
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest || businessCalls.Load() != 0 {
			t.Fatalf("解码失败结果 = %d business=%d, want 400/0", recorder.Code, businessCalls.Load())
		}
		if f.barrier.claimCount() != 0 || f.gate.callCount() != 0 || f.auth.callCount() != 0 ||
			f.canonicalizer.requestCount() != canonicalBefore {
			t.Fatalf("解码失败仍触发验证或安全依赖: got barrier=%d gate=%d auth=%d canonical=%d/%d, want 0/0/0 canonical 不变",
				f.barrier.claimCount(), f.gate.callCount(), f.auth.callCount(),
				f.canonicalizer.requestCount(), canonicalBefore)
		}
		assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _INVALID_REQUEST_MESSAGE)
	})
}

// Test_BuildPipeline_DecryptFailureStopsBeforeBusiness 覆盖验签与安全门通过后解密失败仍不进入业务或认证。
func Test_BuildPipeline_DecryptFailureStopsBeforeBusiness(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	var businessCalls atomic.Int32
	router := newTestEngine()
	router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
		businessCalls.Add(1)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	request, _ := f.httpRequest(t, testRequestSpec{
		Nonce:         "nonce-corrupt-ciphertext",
		Plaintext:     []byte(`{"name":"alice"}`),
		CorruptSealed: true,
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("解密失败状态 = %d, want 400; body=%s", recorder.Code, recorder.Body.String())
	}
	if businessCalls.Load() != 0 || f.auth.callCount() != 0 {
		t.Fatalf("解密失败仍调用业务或认证: got business=%d auth=%d, want 0/0", businessCalls.Load(), f.auth.callCount())
	}
	if f.barrier.claimCount() != 1 || f.gate.callCount() != 1 {
		t.Fatalf("验签通过后应占用并经安全门: got barrier=%d gate=%d, want 1/1", f.barrier.claimCount(), f.gate.callCount())
	}
	assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _INVALID_REQUEST_MESSAGE)
}

// Test_BuildPipeline_SessionRequiresHeaderBearer 覆盖 Cookie 不认证、只接受 Authorization Bearer 及认证失败不进入业务。
func Test_BuildPipeline_SessionRequiresHeaderBearer(t *testing.T) {
	tests := []struct {
		name          string
		prepare       func(t *testing.T, f *testFixture) (*http.Request, ResponseBinding)
		wantStatus    int
		wantAuthCalls int
		wantPlainMsg  string
	}{
		{
			name: "只有 Cookie 不认证",
			prepare: func(t *testing.T, f *testFixture) (*http.Request, ResponseBinding) {
				return f.httpRequest(t, testRequestSpec{
					Nonce:     "nonce-cookie-only",
					Plaintext: []byte(`{}`),
					Cookie:    "session=SECRET-COOKIE-VALUE",
				})
			},
			wantStatus:    http.StatusUnauthorized,
			wantAuthCalls: 0,
			wantPlainMsg:  _AUTHENTICATION_FAILED_MESSAGE,
		},
		{
			name: "非 Bearer 授权方案不认证",
			prepare: func(t *testing.T, f *testFixture) (*http.Request, ResponseBinding) {
				return f.httpRequest(t, testRequestSpec{
					Nonce:         "nonce-basic-auth",
					Authorization: "Basic dXNlcjpwYXNz",
					Plaintext:     []byte(`{}`),
				})
			},
			wantStatus:    http.StatusUnauthorized,
			wantAuthCalls: 0,
			wantPlainMsg:  _AUTHENTICATION_FAILED_MESSAGE,
		},
		{
			name: "认证器错误拒绝",
			prepare: func(t *testing.T, f *testFixture) (*http.Request, ResponseBinding) {
				f.auth.err = errors.New("session revoked")
				return f.httpRequest(t, testRequestSpec{
					Nonce:         "nonce-auth-error",
					Authorization: "Bearer " + _testBearer,
					Plaintext:     []byte(`{}`),
				})
			},
			wantStatus:    http.StatusUnauthorized,
			wantAuthCalls: 1,
			wantPlainMsg:  _AUTHENTICATION_FAILED_MESSAGE,
		},
		{
			name: "认证器返回空身份拒绝",
			prepare: func(t *testing.T, f *testFixture) (*http.Request, ResponseBinding) {
				f.auth.tokens[_testBearer] = Identity{}
				return f.httpRequest(t, testRequestSpec{
					Nonce:         "nonce-empty-identity",
					Authorization: "Bearer " + _testBearer,
					Plaintext:     []byte(`{}`),
				})
			},
			wantStatus:    http.StatusUnauthorized,
			wantAuthCalls: 1,
			wantPlainMsg:  _AUTHENTICATION_FAILED_MESSAGE,
		},
	}
	for _, testCase := range tests {
		t.Run("[BR-09/AC-53] "+testCase.name, func(t *testing.T) {
			f := newTestFixture(t)
			pipeline := f.pipeline(t)
			var businessCalls atomic.Int32
			router := newTestEngine()
			router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
				businessCalls.Add(1)
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			request, binding := testCase.prepare(t, f)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != testCase.wantStatus {
				t.Fatalf("状态 = %d, want %d; body=%s", recorder.Code, testCase.wantStatus, recorder.Body.String())
			}
			if businessCalls.Load() != 0 {
				t.Fatalf("认证失败仍调用业务: got calls=%d, want calls=0", businessCalls.Load())
			}
			if f.auth.callCount() != testCase.wantAuthCalls {
				t.Fatalf("认证调用 %d 次, want %d", f.auth.callCount(), testCase.wantAuthCalls)
			}
			if f.gate.callCount() != 1 || f.barrier.claimCount() != 1 {
				t.Fatalf("认证前必须先经入站安全门: got barrier=%d gate=%d, want 1/1", f.barrier.claimCount(), f.gate.callCount())
			}
			status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
			if status != testCase.wantStatus {
				t.Fatalf("受保护响应状态 = %d, want %d", status, testCase.wantStatus)
			}
			assertFrameworkEnvelope(t, plaintext, -1, testCase.wantPlainMsg)
		})
	}

	t.Run("[BR-09/AC-53] 认证通过后写入身份且安全门先于认证", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		var businessCalls atomic.Int32
		var captured RequestContext
		var capturedOK bool
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			businessCalls.Add(1)
			captured, capturedOK = RequestContextFrom(c)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-auth-ok",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || businessCalls.Load() != 1 {
			t.Fatalf("认证成功结果 = %d calls=%d, want 200/1", recorder.Code, businessCalls.Load())
		}
		if !capturedOK || captured.Identity.AccountID != "account-1" || captured.Identity.SessionID != "session-1" ||
			captured.Identity.TenantKey != "tenant-1" {
			t.Fatalf("业务未读到验证后的最小身份: got identity=%+v ok=%v, "+
				"want identity={tenant-1 account-1 session-1} ok=true", captured.Identity, capturedOK)
		}
		if captured.Fence != "fence-token-1" || captured.RequestID == "" ||
			captured.Purpose != _testPurpose ||
			captured.RequestID != recorder.Header().Get(handler.TRACE_ID_HEADER) {
			t.Fatalf("业务上下文缺少不透明栅栏、请求标识或已验用途: got context=%+v, want Fence=fence-token-1 RequestID 非空 Purpose=%s",
				captured, _testPurpose)
		}
		if events := f.events.snapshot(); len(events) != 2 || events[0] != "gate" || events[1] != "auth" {
			t.Fatalf("安全门与认证顺序 = %v, want [gate auth]", events)
		}
		if status, plaintext := verifyTestResponse(t, pipeline, recorder, binding); status != http.StatusOK ||
			string(plaintext) != `{"ok":true}` {
			t.Fatalf("受保护成功响应: got status=%d plaintext=%q, want status=200 且 ok=true", status, plaintext)
		}
	})

	t.Run("[BR-09/AC-53] 非会话入口不提取 Bearer", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		var businessCalls atomic.Int32
		var captured RequestContext
		var capturedOK bool
		router := newTestEngine()
		router.POST("/v1/login", pipeline.Ingress(), func(c *gin.Context) {
			businessCalls.Add(1)
			captured, capturedOK = RequestContextFrom(c)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, _ := f.httpRequest(t, testRequestSpec{
			Path:          "/v1/login",
			Nonce:         "nonce-login-no-auth",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || businessCalls.Load() != 1 {
			t.Fatalf("登录类入口结果 = %d calls=%d, want 200/1", recorder.Code, businessCalls.Load())
		}
		if f.auth.callCount() != 0 {
			t.Fatalf("非会话入口不应调用认证器: got calls=%d, want calls=0", f.auth.callCount())
		}
		if !capturedOK || captured.Fence != "fence-token-1" || captured.Identity != (Identity{}) ||
			captured.Purpose != _testPurpose {
			t.Fatalf("非会话入口上下文: got context=%+v ok=%v, want Fence=fence-token-1 Identity 零值 Purpose=%s ok=true",
				captured, capturedOK, _testPurpose)
		}
	})
}

type relayPostReq struct {
	Name string `json:"name" binding:"required"`
}

type relayPostRsp struct {
	Code int32  `json:"code,omitempty"`
	Msg  string `json:"msg,omitempty"`
	Data string `json:"data,omitempty"`
}

var _ handler.IRsp = (*relayPostRsp)(nil)

// SetErrorRsp 写入测试响应错误码与公开消息。
func (r *relayPostRsp) SetErrorRsp(code int32, msg string) {
	r.Code = code
	r.Msg = msg
}

type relayGetReq struct {
	Page int `form:"page" binding:"required,min=1"`
}

// countingReadCloser 记录是否被读取；用于断言 GET 请求体不被读取。
type countingReadCloser struct {
	reader io.Reader
	reads  atomic.Int32
	closed atomic.Bool
}

var _ io.ReadCloser = (*countingReadCloser)(nil)

// Read 记录并透传对请求体的读取。
func (c *countingReadCloser) Read(p []byte) (int, error) {
	c.reads.Add(1)
	return c.reader.Read(p)
}

// Close 记录请求体已关闭。
func (c *countingReadCloser) Close() error {
	c.closed.Store(true)
	return nil
}

// Test_BuildPipeline_RequestContextCarriesVerifiedPurpose 验证已验用途写入 RequestContext 且非法用途在业务前拒绝。
func Test_BuildPipeline_RequestContextCarriesVerifiedPurpose(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		purpose string
	}{
		{name: "login", path: "/v1/login", purpose: "login"},
		{name: "refresh", path: "/v1/refresh", purpose: "refresh"},
		{name: "background", path: "/v1/background-poll", purpose: "background"},
		{name: "interactive", path: "/v1/interactive", purpose: "interactive"},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run("[BR-09/AC-26] 入口转交已验 "+testCase.name+" 用途", func(t *testing.T) {
			f := newTestFixture(t)
			pipeline := f.pipeline(t)
			router := newTestEngine()
			var businessCalls atomic.Int32
			var captured RequestContext
			var capturedOK bool
			router.POST(testCase.path, pipeline.Ingress(), func(c *gin.Context) {
				businessCalls.Add(1)
				captured, capturedOK = RequestContextFrom(c)
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
			request, _ := f.httpRequest(t, testRequestSpec{
				Path:      testCase.path,
				Nonce:     "nonce-purpose-relay-" + testCase.name,
				Purpose:   testCase.purpose,
				Plaintext: []byte(`{}`),
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusOK || businessCalls.Load() != 1 {
				t.Fatalf("用途转交结果: got status=%d calls=%d body=%s, want 200/1",
					recorder.Code, businessCalls.Load(), recorder.Body.String())
			}
			if !capturedOK || captured.Purpose != testCase.purpose {
				t.Fatalf("已验用途上下文: got ok=%v context=%+v, want Purpose=%q",
					capturedOK, captured, testCase.purpose)
			}
			if captured.Fence == nil {
				t.Fatalf("用途转交上下文缺少不透明栅栏: got %+v, want Fence 非 nil", captured)
			}
		})
	}

	t.Run("[BR-20/AC-54] 非法用途即使签名正确也在占用 Nonce 与安全门前拒绝", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		var businessCalls atomic.Int32
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			businessCalls.Add(1)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, _ := f.httpRequest(t, testRequestSpec{
			Nonce:     "nonce-purpose-invalid",
			Purpose:   "admin.write",
			Plaintext: []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("非法用途请求状态 = %d; want 400; body=%s", recorder.Code, recorder.Body.String())
		}
		if businessCalls.Load() != 0 {
			t.Fatalf("非法用途仍调用业务 %d 次; want 0", businessCalls.Load())
		}
		if f.barrier.claimCount() != 0 || f.gate.callCount() != 0 {
			t.Fatalf("非法用途提前占用或入门: barrier=%d gate=%d; want 0/0",
				f.barrier.claimCount(), f.gate.callCount())
		}
	})
}

// Test_BuildPipeline_SessionRelaysIdentityFenceAndVerifiedView 覆盖已验视图绑定、身份与栅栏转交及 GET 不读体。
func Test_BuildPipeline_SessionRelaysIdentityFenceAndVerifiedView(t *testing.T) {
	t.Run("[BR-22/AC-57] 已验请求视图供统一处理器按方法绑定并转交身份与栅栏", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		group := router.Group("", pipeline.Ingress(), pipeline.Session())
		var businessCalls atomic.Int32
		var captured RequestContext
		var capturedOK bool
		var capturedName string
		err := handler.Register(group, handler.Route{Method: http.MethodPost, Path: "/v1/relay"},
			func(c *gin.Context, req *relayPostReq, rsp *relayPostRsp) error {
				businessCalls.Add(1)
				captured, capturedOK = RequestContextFrom(c)
				capturedName = req.Name
				rsp.Data = req.Name
				return nil
			}, f.responder)
		if err != nil {
			t.Fatalf("注册统一处理器失败: got err=%v, want err=nil", err)
		}
		request, binding := f.httpRequest(t, testRequestSpec{
			Path:          "/v1/relay",
			Query:         url.Values{"page": {"2"}},
			Nonce:         "nonce-relay",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{"name":"alice"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || businessCalls.Load() != 1 {
			t.Fatalf("已验请求结果: got code=%d calls=%d body=%s, want code=200 calls=1",
				recorder.Code, businessCalls.Load(), recorder.Body.String())
		}
		if capturedName != "alice" {
			t.Fatalf("绑定到的请求体字段 = %q, want %q", capturedName, "alice")
		}
		wantIdentity := Identity{TenantKey: "tenant-1", AccountID: "account-1", SessionID: "session-1"}
		if !capturedOK || captured.Identity != wantIdentity {
			t.Fatalf("转交身份: got identity=%+v ok=%v, "+
				"want identity={tenant-1 account-1 session-1} ok=true", captured.Identity, capturedOK)
		}
		if captured.Purpose != _testPurpose {
			t.Fatalf("会话后用途 = %q; want 保持 %q", captured.Purpose, _testPurpose)
		}
		if captured.Fence != "fence-token-1" || captured.RequestID == "" {
			t.Fatalf("转交栅栏或请求标识不完整: got context=%+v, want Fence=fence-token-1 RequestID 非空", captured)
		}
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusOK {
			t.Fatalf("受保护响应状态 = %d, want 200", status)
		}
		var response relayPostRsp
		if err := json.Unmarshal(plaintext, &response); err != nil {
			t.Fatalf("解析受保护业务响应失败: got err=%v body=%q, want valid JSON", err, plaintext)
		}
		if response.Data != "alice" || response.Code != 0 || response.Msg != "" {
			t.Fatalf("业务响应 = %+v, want data=alice 且无错误", response)
		}
		receipt, ok := f.gate.lastReceipt()
		if !ok || receipt.WriterGeneration != "writer-generation-7" || string(receipt.Evidence) != "write-fence-evidence" {
			t.Fatalf("安全门未收到绑定写端代次的凭据: got receipt=%+v, "+
				"want WriterGeneration=writer-generation-7 Evidence=write-fence-evidence", receipt)
		}
	})

	t.Run("[BR-22/AC-57] GET 不读取携带的请求体且按查询绑定", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		group := router.Group("", pipeline.Ingress(), pipeline.Session())
		var businessCalls atomic.Int32
		var capturedPage int
		err := handler.Register(group, handler.Route{Method: http.MethodGet, Path: "/v1/get"},
			func(c *gin.Context, req *relayGetReq, rsp *relayPostRsp) error {
				businessCalls.Add(1)
				capturedPage = req.Page
				rsp.Data = "get-ok"
				return nil
			}, f.responder)
		if err != nil {
			t.Fatalf("注册 GET 统一处理器失败: got err=%v, want err=nil", err)
		}
		request, binding := f.httpRequest(t, testRequestSpec{
			Method:        http.MethodGet,
			Path:          "/v1/get",
			Query:         url.Values{"page": {"2"}},
			Nonce:         "nonce-get",
			Authorization: "Bearer " + _testBearer,
		})
		body := &countingReadCloser{reader: strings.NewReader("SECRET-GET-BODY")}
		request.Body = body
		request.ContentLength = int64(len("SECRET-GET-BODY"))
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || businessCalls.Load() != 1 {
			t.Fatalf("GET 请求结果: got code=%d calls=%d body=%s, want code=200 calls=1",
				recorder.Code, businessCalls.Load(), recorder.Body.String())
		}
		if capturedPage != 2 {
			t.Fatalf("GET 查询绑定 page = %d, want 2", capturedPage)
		}
		if body.reads.Load() != 0 {
			t.Fatalf("GET 请求体被读取: got reads=%d, want reads=0", body.reads.Load())
		}
		if !body.closed.Load() {
			t.Fatalf("GET 请求体未被关闭释放: got closed=false, want closed=true")
		}
		if status, plaintext := verifyTestResponse(t, pipeline, recorder, binding); status != http.StatusOK ||
			!strings.Contains(string(plaintext), `"get-ok"`) {
			t.Fatalf("GET 受保护响应: got status=%d plaintext=%q, want status=200 且含 get-ok", status, plaintext)
		}
	})

	t.Run("[BR-22/AC-57] 业务自行写出成功响应后统一处理器不追加默认信封", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		group := router.Group("", pipeline.Ingress(), pipeline.Session())
		const custom = `{"code":0,"data":"custom"}`
		var businessCalls atomic.Int32
		err := handler.Register(group, handler.Route{Method: http.MethodPost, Path: "/v1/relay"},
			func(c *gin.Context, req *relayPostReq, rsp *relayPostRsp) error {
				businessCalls.Add(1)
				c.Header("Content-Type", "application/json; charset=utf-8")
				_, writeErr := c.Writer.Write([]byte(custom))
				return writeErr
			}, f.responder)
		if err != nil {
			t.Fatalf("注册统一处理器失败: got err=%v, want err=nil", err)
		}
		request, binding := f.httpRequest(t, testRequestSpec{
			Path:          "/v1/relay",
			Authorization: "Bearer " + _testBearer,
			Nonce:         "nonce-register-custom-success",
			Plaintext:     []byte(`{"name":"alice"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if businessCalls.Load() != 1 {
			t.Fatalf("业务调用次数: got=%d want=1", businessCalls.Load())
		}
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusOK || string(plaintext) != custom {
			t.Fatalf("业务自定义成功响应: got status=%d body=%q, want status=%d body=%q",
				status, plaintext, http.StatusOK, custom)
		}
	})
}

// Test_BuildPipeline_NonceReplayConcurrentOnlyOneBusiness 覆盖同一 Nonce 并发竞用时只有一个请求进入业务。
func Test_BuildPipeline_NonceReplayConcurrentOnlyOneBusiness(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	var businessCalls atomic.Int32
	router := newTestEngine()
	router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
		businessCalls.Add(1)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	spec := testRequestSpec{
		Nonce:         "nonce-replay-race",
		Authorization: "Bearer " + _testBearer,
		Plaintext:     []byte(`{"name":"alice"}`),
	}
	requests := make([]*http.Request, 2)
	bindings := make([]ResponseBinding, 2)
	for index := range requests {
		requests[index], bindings[index] = f.httpRequest(t, spec)
	}
	var arrived sync.WaitGroup
	arrived.Add(len(requests))
	release := make(chan struct{})
	f.barrier.beforeClaim = func(NonceClaim) {
		arrived.Done()
		<-release
	}
	recorders := make([]*httptest.ResponseRecorder, len(requests))
	var waitGroup sync.WaitGroup
	waitGroup.Add(len(requests))
	for index := range requests {
		go func(index int) {
			defer waitGroup.Done()
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, requests[index])
			recorders[index] = recorder
		}(index)
	}
	arrived.Wait()
	close(release)
	waitGroup.Wait()

	successes := 0
	rejections := 0
	for index, recorder := range recorders {
		if recorder.Code == http.StatusOK {
			successes++
			if status, plaintext := verifyTestResponse(t, pipeline, recorder, bindings[index]); status != http.StatusOK ||
				string(plaintext) != `{"ok":true}` {
				t.Fatalf("成功响应: got status=%d plaintext=%q, want status=200 且 ok=true", status, plaintext)
			}
			continue
		}
		rejections++
		if !strings.Contains(recorder.Body.String(), `"msg"`) {
			t.Fatalf("重放拒绝没有统一错误信封: got body=%s, want 含 JSON msg 字段", recorder.Body.String())
		}
	}
	if successes != 1 || rejections != 1 {
		t.Fatalf("并发同 Nonce 结果: 成功=%d 拒绝=%d, want 1/1", successes, rejections)
	}
	if businessCalls.Load() != 1 {
		t.Fatalf("同 Nonce 并发请求调用业务 %d 次, want 1", businessCalls.Load())
	}
	if f.gate.callCount() != 1 || f.barrier.claimCount() != 2 {
		t.Fatalf("安全门 %d 次、占用尝试 %d 次, want 1/2", f.gate.callCount(), f.barrier.claimCount())
	}
}

// Test_BuildPipeline_ResponseProtectedBoundAndFailuresProtected 覆盖成功与失败响应均受保护并绑定原请求。
func Test_BuildPipeline_ResponseProtectedBoundAndFailuresProtected(t *testing.T) {
	t.Run("[BR-20/AC-55] 成功响应只适配原请求", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"data": "ok"})
		})
		requestA, bindingA := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-response-a",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, requestA)
		if recorder.Code != http.StatusOK {
			t.Fatalf("成功响应状态: got code=%d body=%s, want code=200", recorder.Code, recorder.Body.String())
		}
		response := decodeProtectedResponse(t, recorder.Body.Bytes())
		status, plaintext, err := pipeline.VerifyResponse(bindingA, response)
		if err != nil || status != http.StatusOK || string(plaintext) != `{"data":"ok"}` {
			t.Fatalf("合法响应验证: got status=%d plaintext=%q err=%v, want status=%d plaintext=%q err=nil",
				status, plaintext, err, http.StatusOK, `{"data":"ok"}`)
		}
		_, _, bindingB := f.parts(t, testRequestSpec{
			Nonce:         "nonce-response-b",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{}`),
		})
		if _, _, err := pipeline.VerifyResponse(bindingB, response); err == nil ||
			!strings.Contains(err.Error(), "不匹配") {
			t.Fatalf("另一原请求不应接纳此响应: input binding=%+v, got err=%v, want error containing %q",
				bindingB, err, "不匹配")
		}
		tampered := response
		tampered.Signature = append([]byte(nil), response.Signature...)
		tampered.Signature[0] ^= 0xFF
		if _, _, err := pipeline.VerifyResponse(bindingA, tampered); err == nil ||
			!strings.Contains(err.Error(), "签名不匹配") {
			t.Fatalf("响应签名篡改应被拒绝: input binding=%+v, got err=%v, want error containing %q",
				bindingA, err, "签名不匹配")
		}
	})

	t.Run("[BR-22/AC-59] 失败响应同样受限长保护并绑定原请求", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:     "nonce-failure-protected",
			Plaintext: []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("失败响应状态 = %d, want 401", recorder.Code)
		}
		response := decodeProtectedResponse(t, recorder.Body.Bytes())
		status, plaintext, err := pipeline.VerifyResponse(binding, response)
		if err != nil || status != http.StatusUnauthorized {
			t.Fatalf("失败响应保护校验: got status=%d err=%v, want status=%d err=nil",
				status, err, http.StatusUnauthorized)
		}
		assertFrameworkEnvelope(t, plaintext, -1, _AUTHENTICATION_FAILED_MESSAGE)
	})
}

// Test_BuildPipeline_ResponseStatusSemantics 覆盖正文写入后的状态设置与标准 ResponseWriter 语义。
func Test_BuildPipeline_ResponseStatusSemantics(t *testing.T) {
	t.Run("[BR-22/AC-59] 正文已写后同状态 200 后置设置不清空正文", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			c.String(http.StatusOK, "BODY-AFTER-200")
			c.Status(http.StatusOK)
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:     "nonce-status-same-200",
			Plaintext: []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusOK || string(plaintext) != "BODY-AFTER-200" {
			t.Fatalf("后置同状态响应: got status=%d body=%q, want status=%d body=%q",
				status, plaintext, http.StatusOK, "BODY-AFTER-200")
		}
	})

	t.Run("[BR-22/AC-59] 正文写入后更改状态被忽略且不清空正文", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			c.Status(http.StatusAccepted)
			_, _ = c.Writer.Write([]byte("BODY-ACCEPTED"))
			c.Status(http.StatusOK)
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:     "nonce-status-after-write",
			Plaintext: []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusAccepted || string(plaintext) != "BODY-ACCEPTED" {
			t.Fatalf("正文已写后状态变更: got status=%d body=%q, want status=%d body=%q",
				status, plaintext, http.StatusAccepted, "BODY-ACCEPTED")
		}
	})

	t.Run("[BR-22/AC-59] 未写正文前重复设置状态取最后一次", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			c.Status(http.StatusCreated)
			c.Status(http.StatusAccepted)
			_, _ = c.Writer.Write([]byte("BODY-202"))
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:     "nonce-status-before-write",
			Plaintext: []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusAccepted || string(plaintext) != "BODY-202" {
			t.Fatalf("写正文前重复状态: got status=%d body=%q, want status=%d body=%q",
				status, plaintext, http.StatusAccepted, "BODY-202")
		}
	})
}

// Test_BuildPipeline_OversizeRequestResponseAndRateLimit 覆盖限流、请求超限与响应超限的拒绝副作用。
func Test_BuildPipeline_OversizeRequestResponseAndRateLimit(t *testing.T) {
	t.Run("[BR-22/AC-58] 限流在解码与占用之前拒绝且无业务副作用", func(t *testing.T) {
		f := newTestFixture(t)
		f.limiter.allowed = false
		pipeline := f.pipeline(t)
		var businessCalls atomic.Int32
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			businessCalls.Add(1)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-limited", Plaintext: []byte(`{}`)})
		canonicalBefore := f.canonicalizer.requestCount()
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusTooManyRequests || businessCalls.Load() != 0 {
			t.Fatalf("限流结果 = %d business=%d, want 429/0", recorder.Code, businessCalls.Load())
		}
		if f.codec.decodeCount() != 0 || f.canonicalizer.requestCount() != canonicalBefore {
			t.Fatalf("限流后仍解码或规范化请求: got decode=%d canonical=%d/%d, want decode=0 canonical 不变",
				f.codec.decodeCount(), f.canonicalizer.requestCount(), canonicalBefore)
		}
		if f.barrier.claimCount() != 0 || f.gate.callCount() != 0 || f.auth.callCount() != 0 {
			t.Fatalf("限流后仍触发安全管理: got barrier=%d gate=%d auth=%d, want 0/0/0",
				f.barrier.claimCount(), f.gate.callCount(), f.auth.callCount())
		}
		assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _RATE_LIMITED_MESSAGE)
	})

	t.Run("[BR-22/AC-58] 请求超限在解码、解密与占用之前拒绝", func(t *testing.T) {
		f := newTestFixture(t)
		f.options.MaxRequestBytes = 64
		pipeline := buildTestPipeline(t, f.options)
		var businessCalls atomic.Int32
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			businessCalls.Add(1)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		request, _ := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-oversize-request",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(strings.Repeat("SECRET-BODY-MARKER-", 40)),
		})
		canonicalBefore := f.canonicalizer.requestCount()
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge || businessCalls.Load() != 0 {
			t.Fatalf("请求超限结果 = %d business=%d, want 413/0", recorder.Code, businessCalls.Load())
		}
		if f.codec.decodeCount() != 0 || f.canonicalizer.requestCount() != canonicalBefore {
			t.Fatalf("请求超限后仍解码或规范化: got decode=%d canonical=%d/%d, want decode=0 canonical 不变",
				f.codec.decodeCount(), f.canonicalizer.requestCount(), canonicalBefore)
		}
		if f.barrier.claimCount() != 0 || f.gate.callCount() != 0 || f.auth.callCount() != 0 {
			t.Fatalf("请求超限后仍触发安全管理: got barrier=%d gate=%d auth=%d, want 0/0/0",
				f.barrier.claimCount(), f.gate.callCount(), f.auth.callCount())
		}
		if strings.Contains(recorder.Body.String(), "SECRET-BODY-MARKER-") {
			t.Fatalf("请求超限响应泄露请求明文: got body=%s, want 不含 SECRET-BODY-MARKER-", recorder.Body.String())
		}
		assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _REQUEST_TOO_LARGE_MESSAGE)
	})

	t.Run("[BR-22/AC-58] 响应超限不泄露明文且返回受保护的错误", func(t *testing.T) {
		f := newTestFixture(t)
		f.options.MaxResponseBytes = 64
		pipeline := buildTestPipeline(t, f.options)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"data": strings.Repeat("SECRET-RESPONSE-MARKER-", 20)})
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-oversize-response",
			Authorization: "Bearer " + _testBearer,
			Plaintext:     []byte(`{}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("响应超限状态 = %d, want 500; body=%s", recorder.Code, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "SECRET-RESPONSE-MARKER-") {
			t.Fatalf("响应超限泄露明文: got body=%s, want 不含 SECRET-RESPONSE-MARKER-", recorder.Body.String())
		}
		response := decodeProtectedResponse(t, recorder.Body.Bytes())
		status, plaintext, err := pipeline.VerifyResponse(binding, response)
		if err != nil || status != http.StatusInternalServerError {
			t.Fatalf("响应超限错误保护校验: got status=%d err=%v, want status=%d err=nil",
				status, err, http.StatusInternalServerError)
		}
		if strings.Contains(string(plaintext), "SECRET-RESPONSE-MARKER-") {
			t.Fatalf("受保护错误明文仍含原响应: got plaintext=%q, want 不含 SECRET-RESPONSE-MARKER-", plaintext)
		}
		assertFrameworkEnvelope(t, plaintext, 1, _RESPONSE_TOO_LARGE_MESSAGE)
	})

	t.Run("[BR-22/AC-59] 响应编码失败丢弃明文并只写脱敏框架错误", func(t *testing.T) {
		f := newTestFixture(t)
		f.codec.encodeErr = errors.New("codec unavailable")
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"secret": "SECRET-ENCODE-FAILURE-VALUE"})
		})
		request, _ := f.httpRequest(t, testRequestSpec{Nonce: "nonce-encode-error", Plaintext: []byte(`{}`)})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("编码失败状态 = %d, want 500; body=%s", recorder.Code, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "SECRET-ENCODE-FAILURE-VALUE") {
			t.Fatalf("编码失败泄露业务明文: got body=%s, want 不含 SECRET-ENCODE-FAILURE-VALUE", recorder.Body.String())
		}
		assertFrameworkEnvelope(t, recorder.Body.Bytes(), 1, _INTERNAL_PUBLIC_MESSAGE)
	})
}

// Test_BuildPipeline_RecoveryLoggingAndNoSecrets 覆盖可信上下文 panic 恢复、单次写入与日志脱敏。
func Test_BuildPipeline_RecoveryLoggingAndNoSecrets(t *testing.T) {
	t.Run("[BR-22/AC-59] 未提交 panic 在可信上下文中受协议保护且日志不含敏感内容", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			panic("SECRET-PANIC-VALUE")
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-panic-protected",
			Authorization: "Bearer " + _testBearer,
			Cookie:        "session=SECRET-COOKIE-VALUE",
			Plaintext:     []byte(`{"secret":"SECRET-BODY-VALUE"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusInternalServerError {
			t.Fatalf("受保护 panic 响应状态 = %d, want 500", status)
		}
		assertFrameworkEnvelope(t, plaintext, 1, _INTERNAL_PUBLIC_MESSAGE)
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		logs := f.logBuf.String()
		if traceID == "" || !strings.Contains(logs, traceID) || !strings.Contains(logs, "panic_type") {
			t.Fatalf("panic 日志缺少可关联上下文: got trace_id=%q logs=%s, want 含 trace_id 与 panic_type", traceID, logs)
		}
		for _, secret := range []string{"SECRET-PANIC-VALUE", "SECRET-BODY-VALUE", _testBearer, "SECRET-COOKIE-VALUE"} {
			if strings.Contains(logs, secret) {
				t.Fatalf("日志泄露敏感内容: input secret=%q, got logs=%s, want 不含该敏感值", secret, logs)
			}
		}
	})

	t.Run("[BR-22/AC-59] 缓冲已写但未对外提交时 panic 由 INTERNAL 错误接管且不泄漏旧缓冲", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), func(c *gin.Context) {
			c.String(http.StatusOK, "SECRET-BUFFERED-BODY")
			panic("SECRET-PANIC-2")
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:     "nonce-panic-buffered",
			Plaintext: []byte(`{"secret":"SECRET-BODY-VALUE"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusInternalServerError {
			t.Fatalf("缓冲未提交 panic 响应 status: got=%d want=%d", status, http.StatusInternalServerError)
		}
		assertFrameworkEnvelope(t, plaintext, 1, _INTERNAL_PUBLIC_MESSAGE)
		for _, forbidden := range []string{"SECRET-BUFFERED-BODY", "SECRET-PANIC-2"} {
			if strings.Contains(string(plaintext), forbidden) || strings.Contains(recorder.Body.String(), forbidden) {
				t.Fatalf("缓冲未提交错误响应泄露旧缓冲或异常: input forbidden=%q, got plaintext=%q raw=%s, want 不包含 forbidden",
					forbidden, plaintext, recorder.Body.String())
			}
		}
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		logs := f.logBuf.String()
		if traceID == "" || !strings.Contains(logs, traceID) || !strings.Contains(logs, "panic_type") {
			t.Fatalf("缓冲未提交 panic 日志缺少可关联上下文: got trace_id=%q logs=%s, want 含 trace_id 与 panic_type", traceID, logs)
		}
		for _, secret := range []string{"SECRET-PANIC-2", "SECRET-BODY-VALUE"} {
			if strings.Contains(logs, secret) {
				t.Fatalf("日志泄露敏感内容: input secret=%q, got logs=%s, want 不含该敏感值", secret, logs)
			}
		}
	})

	t.Run("[BR-22/AC-59] 统一处理器未提交 panic 由 INTERNAL 错误接管且不泄漏异常文本", func(t *testing.T) {
		f := newTestFixture(t)
		previousLogger := slog.Default()
		slog.SetDefault(f.options.Logger)
		defer slog.SetDefault(previousLogger)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		group := router.Group("", pipeline.Ingress(), pipeline.Session())
		err := handler.Register(group, handler.Route{Method: http.MethodPost, Path: "/v1/relay"},
			func(c *gin.Context, req *relayPostReq, rsp *relayPostRsp) error {
				panic("SECRET-PANIC-REGISTERED")
			}, f.responder)
		if err != nil {
			t.Fatalf("注册统一处理器失败: got err=%v, want err=nil", err)
		}
		request, binding := f.httpRequest(t, testRequestSpec{
			Path:          "/v1/relay",
			Authorization: "Bearer " + _testBearer,
			Nonce:         "nonce-panic-registered",
			Plaintext:     []byte(`{"name":"alice"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusInternalServerError {
			t.Fatalf("统一处理器缓冲未提交 panic 响应 status: got=%d want=%d", status, http.StatusInternalServerError)
		}
		assertFrameworkEnvelope(t, plaintext, 1, _INTERNAL_PUBLIC_MESSAGE)
		for _, forbidden := range []string{"SECRET-PANIC-REGISTERED"} {
			if strings.Contains(string(plaintext), forbidden) || strings.Contains(recorder.Body.String(), forbidden) {
				t.Fatalf("统一处理器错误响应泄露旧缓冲或异常: input forbidden=%q, got plaintext=%q raw=%s, want 不包含 forbidden",
					forbidden, plaintext, recorder.Body.String())
			}
		}
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		logs := f.logBuf.String()
		if traceID == "" || !strings.Contains(logs, traceID) || !strings.Contains(logs, "panic_type") {
			t.Fatalf("统一处理器 panic 日志缺少可关联上下文: got trace_id=%q logs=%s, want 含 trace_id 与 panic_type", traceID, logs)
		}
		if strings.Contains(logs, "SECRET-PANIC-REGISTERED") {
			t.Fatalf("统一处理器 panic 日志泄露异常文本: input panic=SECRET-PANIC-REGISTERED, got logs=%s, want 不含异常文本", logs)
		}
	})

	t.Run("[BR-22/AC-59] 统一处理器缓冲已写后 panic 由 INTERNAL 错误接管且不泄漏旧缓冲", func(t *testing.T) {
		f := newTestFixture(t)
		previousLogger := slog.Default()
		slog.SetDefault(f.options.Logger)
		defer slog.SetDefault(previousLogger)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		group := router.Group("", pipeline.Ingress(), pipeline.Session())
		err := handler.Register(group, handler.Route{Method: http.MethodPost, Path: "/v1/relay"},
			func(c *gin.Context, req *relayPostReq, rsp *relayPostRsp) error {
				c.String(http.StatusOK, "SECRET-PARTIAL-REGISTERED")
				panic("SECRET-PANIC-REGISTERED")
			}, f.responder)
		if err != nil {
			t.Fatalf("注册统一处理器失败: got err=%v, want err=nil", err)
		}
		request, binding := f.httpRequest(t, testRequestSpec{
			Path:          "/v1/relay",
			Authorization: "Bearer " + _testBearer,
			Nonce:         "nonce-panic-register-buffered",
			Plaintext:     []byte(`{"name":"alice"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusInternalServerError {
			t.Fatalf("统一处理器缓冲已写 panic 响应: got status=%d, want status=%d", status, http.StatusInternalServerError)
		}
		assertFrameworkEnvelope(t, plaintext, 1, _INTERNAL_PUBLIC_MESSAGE)
		for _, forbidden := range []string{"SECRET-PARTIAL-REGISTERED", "SECRET-PANIC-REGISTERED"} {
			if strings.Contains(string(plaintext), forbidden) || strings.Contains(recorder.Body.String(), forbidden) {
				t.Fatalf("统一处理器错误响应泄露旧缓冲或异常: input forbidden=%q, got plaintext=%q raw=%s, want 不包含 forbidden",
					forbidden, plaintext, recorder.Body.String())
			}
		}
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		logs := f.logBuf.String()
		if traceID == "" || !strings.Contains(logs, traceID) || !strings.Contains(logs, "panic_type") {
			t.Fatalf("统一处理器缓冲已写 panic 日志缺少可关联上下文: got trace_id=%q logs=%s, want 含 trace_id 与 panic_type", traceID, logs)
		}
		if strings.Contains(logs, "SECRET-PANIC-REGISTERED") {
			t.Fatalf("统一处理器缓冲已写 panic 日志泄露异常文本: input panic=SECRET-PANIC-REGISTERED, got logs=%s, want 不含异常文本", logs)
		}
	})

	t.Run("[BR-22/AC-59] 已对外层 writer 提交后 panic 不重复写响应", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.Use(pipeline.General())
		router.POST("/committed", func(c *gin.Context) {
			c.String(http.StatusOK, "COMMITTED-BODY")
			panic("SECRET-COMMITTED-PANIC")
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/committed", nil))
		if recorder.Code != http.StatusOK || recorder.Body.String() != "COMMITTED-BODY" {
			t.Fatalf("已对外提交响应被改写: got code=%d body=%q, want code=%d body=%q",
				recorder.Code, recorder.Body.String(), http.StatusOK, "COMMITTED-BODY")
		}
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		logs := f.logBuf.String()
		if traceID == "" || !strings.Contains(logs, traceID) || !strings.Contains(logs, "panic_type") {
			t.Fatalf("已对外提交 panic 日志缺少可关联上下文: got trace_id=%q logs=%s, want 含 trace_id 与 panic_type", traceID, logs)
		}
		if strings.Contains(logs, "SECRET-COMMITTED-PANIC") {
			t.Fatalf("已对外提交 panic 日志泄露异常文本: input panic=SECRET-COMMITTED-PANIC, got logs=%s, want 不含异常文本", logs)
		}
	})

	t.Run("[BR-22/AC-59] 正常请求日志可关联且不含凭证和敏感报文", func(t *testing.T) {
		f := newTestFixture(t)
		pipeline := f.pipeline(t)
		router := newTestEngine()
		router.POST("/v1/test", pipeline.Ingress(), pipeline.Session(), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": "SECRET-RESPONSE-VALUE"})
		})
		request, binding := f.httpRequest(t, testRequestSpec{
			Nonce:         "nonce-log-normal",
			Authorization: "Bearer " + _testBearer,
			Cookie:        "session=SECRET-COOKIE-VALUE",
			Query:         url.Values{"token": {"SECRET-QUERY-VALUE"}},
			Plaintext:     []byte(`{"secret":"SECRET-REQUEST-VALUE"}`),
		})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		status, plaintext := verifyTestResponse(t, pipeline, recorder, binding)
		if status != http.StatusOK || !strings.Contains(string(plaintext), "SECRET-RESPONSE-VALUE") {
			t.Fatalf("正常受保护响应: got status=%d plaintext=%q, want status=200 且含 SECRET-RESPONSE-VALUE", status, plaintext)
		}
		traceID := recorder.Header().Get(handler.TRACE_ID_HEADER)
		logs := f.logBuf.String()
		if traceID == "" || !strings.Contains(logs, traceID) || !strings.Contains(logs, "/v1/test") {
			t.Fatalf("访问日志缺少链路标识或路由: got trace_id=%q logs=%s, want 含 trace_id 与 /v1/test", traceID, logs)
		}
		for _, secret := range []string{
			_testBearer,
			"SECRET-COOKIE-VALUE",
			"SECRET-QUERY-VALUE",
			"SECRET-REQUEST-VALUE",
			"SECRET-RESPONSE-VALUE",
		} {
			if strings.Contains(logs, secret) {
				t.Fatalf("访问日志泄露敏感内容: input secret=%q, got logs=%s, want 不含该敏感值", secret, logs)
			}
		}
	})
}

// Test_BuildPipeline_KeyRotationAcceptance 覆盖轮换重叠期旧密钥请求被接纳且响应使用当前活跃密钥。
func Test_BuildPipeline_KeyRotationAcceptance(t *testing.T) {
	f := newTestFixture(t)
	rotated := rotatedPipeline(t, f, _testSignB, _testEncB)
	var businessCalls atomic.Int32
	router := newTestEngine()
	router.POST("/v1/test", rotated.Ingress(), func(c *gin.Context) {
		businessCalls.Add(1)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	request, binding := f.httpRequest(t, testRequestSpec{
		Nonce:           "nonce-rotation-http",
		SigningKeyID:    _testSignOld,
		EncryptionKeyID: _testEncOld,
		Authorization:   "Bearer " + _testBearer,
		Plaintext:       []byte(`{"name":"alice"}`),
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || businessCalls.Load() != 1 {
		t.Fatalf("轮换重叠期请求结果: got code=%d calls=%d body=%s, want code=200 calls=1",
			recorder.Code, businessCalls.Load(), recorder.Body.String())
	}
	response := decodeProtectedResponse(t, recorder.Body.Bytes())
	status, plaintext, err := rotated.VerifyResponse(binding, response)
	if err != nil || status != http.StatusOK || string(plaintext) != `{"ok":true}` {
		t.Fatalf("轮换响应校验: got status=%d plaintext=%q err=%v, want status=%d plaintext=%q err=nil",
			status, plaintext, err, http.StatusOK, `{"ok":true}`)
	}
	if response.SigningKeyID != _testSignB || response.Body == nil || response.Body.KeyID != _testEncB {
		t.Fatalf("轮换后响应密钥 = %q/%v, want %q/%q", response.SigningKeyID, response.Body, _testSignB, _testEncB)
	}
	base := f.pipeline(t)
	if _, _, err := base.VerifyResponse(binding, response); err != nil {
		t.Fatalf("保留新密钥的原管线应可验证轮换响应: got err=%v, want err=nil", err)
	}
}

// Test_BuildPipeline_SessionWithoutIngressFailsClosed 覆盖缺少 Ingress 可信上下文时 Session 拒绝。
func Test_BuildPipeline_SessionWithoutIngressFailsClosed(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	var businessCalls atomic.Int32
	router := newTestEngine()
	router.POST("/v1/session-only", pipeline.Session(), func(c *gin.Context) {
		businessCalls.Add(1)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/session-only", nil)
	request.Header.Set("Authorization", "Bearer "+_testBearer)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError || businessCalls.Load() != 0 {
		t.Fatalf("缺少可信上下文结果 = %d calls=%d, want 500/0", recorder.Code, businessCalls.Load())
	}
	if f.auth.callCount() != 0 {
		t.Fatalf("缺少可信上下文仍调用认证器: got calls=%d, want calls=0", f.auth.callCount())
	}
	assertFrameworkEnvelope(t, recorder.Body.Bytes(), -1, _INVALID_CONTEXT_MESSAGE)
}
