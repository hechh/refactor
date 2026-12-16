// 这组测试覆盖 handler.Register 的按方法绑定、参数拒绝、统一错误响应、
// 已提交边界与 panic 恢复，使用进程内 Gin 路由和本包夹具，不导入业务生成码。
package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const (
	_TEST_RESPONSE_FILE             = "handler_test_response.proto"
	_TEST_BUSINESS_CODE       int32 = 20001
	_TEST_UNKNOWN_CODE        int32 = 29999
	_TEST_JSON_CONTENT              = "application/json; charset=utf-8"
	_TEST_UNKNOWN_MSG               = "请求处理失败"
	_TEST_INTERNAL_MSG              = "服务内部错误"
	_TEST_INVALID_PARAM_MSG         = "请求参数不合法"
	_TEST_INVALID_CONTEXT_MSG       = "请求上下文无效"
)

// jsonRsp 是本包夹具，用来验证不实现 proto.Message 的结构化响应也能经统一响应器输出。
type jsonRsp struct {
	Code int32  `json:"code,omitempty"` // 业务错误码，成功时零值由 JSON 标签省略。
	Msg  string `json:"msg,omitempty"`  // 可公开的兼容消息。
	Data string `json:"data,omitempty"` // 响应数据，仅用于验证成功响应形状。
}

// SetErrorRsp 写入错误码与可公开消息。
func (r *jsonRsp) SetErrorRsp(code int32, msg string) {
	r.Code = code
	r.Msg = msg
}

// dynamicRsp 用动态描述符模拟生成响应，避免测试依赖业务生成码；零值在首次使用时创建动态消息。
type dynamicRsp struct {
	message *dynamicpb.Message
}

// ProtoReflect 在零值响应上延迟建立动态消息，满足统一响应器用 new(Rsp) 构造响应的约定。
func (r *dynamicRsp) ProtoReflect() protoreflect.Message {
	return r.ensureMessage()
}

// ensureMessage 返回动态消息；测试描述符构造失败只可能来自夹具本身，因此直接暴露为测试失败。
func (r *dynamicRsp) ensureMessage() *dynamicpb.Message {
	if r.message == nil {
		descriptor, err := buildDynamicResponseDescriptor()
		if err != nil {
			panic(err)
		}
		r.message = dynamicpb.NewMessage(descriptor)
	}
	return r.message
}

// SetErrorRsp 通过动态消息字段写入错误码与可公开消息。
func (r *dynamicRsp) SetErrorRsp(code int32, msg string) {
	message := r.ensureMessage()
	fields := message.Descriptor().Fields()
	message.Set(fields.ByName("code"), protoreflect.ValueOfInt32(code))
	message.Set(fields.ByName("msg"), protoreflect.ValueOfString(msg))
}

// newFieldDescriptor 构造测试响应字段，显式设置 proto 字段名与编号。
func newFieldDescriptor(
	name string,
	number int32,
	fieldType descriptorpb.FieldDescriptorProto_Type,
) *descriptorpb.FieldDescriptorProto {
	return &descriptorpb.FieldDescriptorProto{
		Name:     proto.String(name),
		Number:   proto.Int32(number),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     fieldType.Enum(),
		JsonName: proto.String(name),
	}
}

// buildDynamicResponseDescriptor 构造仅含 code、msg、data 三个字段的响应描述符。
func buildDynamicResponseDescriptor() (protoreflect.MessageDescriptor, error) {
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:    proto.String(_TEST_RESPONSE_FILE),
		Package: proto.String("handlertest"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Response"),
				Field: []*descriptorpb.FieldDescriptorProto{
					newFieldDescriptor("code", 1, descriptorpb.FieldDescriptorProto_TYPE_INT32),
					newFieldDescriptor("msg", 2, descriptorpb.FieldDescriptorProto_TYPE_STRING),
					newFieldDescriptor("data", 3, descriptorpb.FieldDescriptorProto_TYPE_STRING),
				},
			},
		},
	}, nil)
	if err != nil {
		return nil, err
	}
	return file.Messages().ByName("Response"), nil
}

// newDynamicResponseDescriptor 构造测试描述符并在夹具失败时终止当前子测试。
func newDynamicResponseDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	descriptor, err := buildDynamicResponseDescriptor()
	if err != nil {
		t.Fatalf("构造动态描述符失败: %v", err)
		return nil
	}
	return descriptor
}

// countingRequestView 记录绑定层对已验视图各方法的调用次数。
type countingRequestView struct {
	method         string
	pathParams     map[string]string
	query          url.Values
	body           []byte
	hasBody        bool
	methodCalls    int
	pathParamCalls int
	queryCalls     int
	hasBodyCalls   int
	bodyCalls      int
}

// Method 返回已验请求方法。
func (v *countingRequestView) Method() string {
	v.methodCalls++
	return v.method
}

// PathParams 返回已验路径参数。
func (v *countingRequestView) PathParams() map[string]string {
	v.pathParamCalls++
	return v.pathParams
}

// Query 返回已验查询参数。
func (v *countingRequestView) Query() url.Values {
	v.queryCalls++
	return v.query
}

// HasBody 返回已验请求是否含已解密请求体。
func (v *countingRequestView) HasBody() bool {
	v.hasBodyCalls++
	return v.hasBody
}

// Body 返回已解密且有界的请求体。
func (v *countingRequestView) Body() []byte {
	v.bodyCalls++
	return v.body
}

// countingReader 记录原始请求体被读取的次数，用来否定 GET 读取请求体。
type countingReader struct {
	reader io.Reader
	reads  int
}

// Read 把读取委托给底层 reader 并计数。
func (r *countingReader) Read(p []byte) (int, error) {
	r.reads++
	return r.reader.Read(p)
}

type getQueryRequest struct {
	ID      string `uri:"id" binding:"required"`
	Page    int    `form:"page" binding:"gte=1"`
	Keyword string `form:"keyword"`
}

type deleteRequest struct {
	ID   string `uri:"id" binding:"required"`
	Page int    `form:"page" binding:"omitempty,gte=1"`
	Name string `json:"name"`
}

type requiredBodyRequest struct {
	ID   string `uri:"id" binding:"required"`
	Name string `json:"name" binding:"required"`
	Age  int    `json:"age" binding:"omitempty,gte=0"`
}

// newTestResponder 用测试映射构造响应器。
func newTestResponder(t *testing.T, business map[int32]PublicError) *ErrorResponder {
	t.Helper()
	responder, err := NewErrorResponder(business)
	if err != nil {
		t.Fatalf("构造错误响应器失败: %v", err)
		return nil
	}
	return responder
}

// newTestEngine 创建注入已验视图与链路标识的进程内路由。
func newTestEngine(
	t *testing.T,
	view IRequestView,
	traceID string,
	register func(engine *gin.Engine) error,
) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if traceID != "" {
			SetTraceID(c, traceID)
		}
		SetRequestView(c, view)
		c.Next()
	})
	if err := register(engine); err != nil {
		t.Fatalf("注册测试路由失败: %v", err)
	}
	return engine
}

// decodeObject 把响应体解码为 JSON 对象；失败时终止当前子测试。
func decodeObject(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是 JSON 对象: %v; body=%q", err, recorder.Body.String())
		return nil
	}
	return payload
}

// jsonCode 从 JSON 对象中读取整型错误码。
func jsonCode(t *testing.T, payload map[string]any) int32 {
	t.Helper()
	raw, ok := payload["code"]
	if !ok {
		t.Errorf("响应缺少 code 字段: %v", payload)
		return 0
	}
	value, ok := raw.(float64)
	if !ok {
		t.Errorf("响应 code 字段类型不合法: %T", raw)
		return 0
	}
	return int32(value)
}

// decodeDynamicResponse 用 ProtoJSON 把响应内容还原到动态消息。
func decodeDynamicResponse(t *testing.T, body []byte, descriptor protoreflect.MessageDescriptor) *dynamicpb.Message {
	t.Helper()
	message := dynamicpb.NewMessage(descriptor)
	if err := protojson.Unmarshal(body, message); err != nil {
		t.Errorf("响应不是合法 ProtoJSON: %v; body=%q", err, string(body))
		return message
	}
	return message
}

// Test_Register_BindingByMethod 验证 BR-22、AC-57 的方法绑定组合和 GET 不读请求体。
func Test_Register_BindingByMethod(t *testing.T) {
	t.Run("[BR-22/AC-57] GET 绑定路径与查询且不读取请求体", func(t *testing.T) {
		body := `{"name":"不应读取"}`
		reader := &countingReader{reader: strings.NewReader(body)}
		request := httptest.NewRequest(http.MethodGet, "/items/42?page=2&keyword=%E5%BC%A0%E4%B8%89", nil)
		request.Body = io.NopCloser(reader)
		request.ContentLength = int64(len(body))
		view := &countingRequestView{
			method:     http.MethodGet,
			pathParams: map[string]string{"id": "42"},
			query:      url.Values{"page": {"2"}, "keyword": {"张三"}},
			body:       []byte(body),
			hasBody:    true,
		}
		calls := 0
		var got getQueryRequest
		handler := Handler[getQueryRequest, jsonRsp](
			func(_ *gin.Context, req *getQueryRequest, rsp *jsonRsp) error {
				calls++
				got = *req
				rsp.Data = "查询成功"
				return nil
			},
		)
		engine := newTestEngine(t, view, "trace-get", func(engine *gin.Engine) error {
			return Register(engine, Route{Method: http.MethodGet, Path: "/items/:id"}, handler, newTestResponder(t, nil))
		})
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)

		if recorder.Code != http.StatusOK {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
		}
		if calls != 1 {
			t.Errorf("业务调用次数 = %d; 期望 1", calls)
		}
		if got.ID != "42" || got.Page != 2 || got.Keyword != "张三" {
			t.Errorf("绑定结果 = %+v; 期望 id=42 page=2 keyword=张三", got)
		}
		if view.bodyCalls != 0 || view.hasBodyCalls != 0 {
			t.Errorf("GET 读取已验请求体次数 = %d/%d; 期望 0/0", view.bodyCalls, view.hasBodyCalls)
		}
		if reader.reads != 0 {
			t.Errorf("GET 读取原始请求体次数 = %d; 期望 0", reader.reads)
		}
		payload := decodeObject(t, recorder)
		if payload["data"] != "查询成功" {
			t.Errorf("响应 data = %v; 期望 查询成功", payload["data"])
		}
		if _, exists := payload["code"]; exists {
			t.Errorf("成功响应不应包含非零 code: %v", payload)
		}
		if gotType := recorder.Header().Get("Content-Type"); gotType != _TEST_JSON_CONTENT {
			t.Errorf("Content-Type = %q; 期望 %q", gotType, _TEST_JSON_CONTENT)
		}
	})

	cases := []struct {
		name             string
		method           string
		view             *countingRequestView
		requestURL       string
		requestBody      string
		wantID           string
		wantPage         int
		wantName         string
		wantQueryCalls   int
		wantHasBodyCalls int
		wantBodyCalls    int
	}{
		{
			name:   "[BR-22/AC-57] POST 绑定路径与解密 JSON 且忽略查询",
			method: http.MethodPost,
			view: &countingRequestView{
				method:     http.MethodPost,
				pathParams: map[string]string{"id": "7"},
				query:      url.Values{"page": {"9"}},
				body:       []byte(`{"name":"新建"}`),
				hasBody:    true,
			},
			requestURL:    "/items/7",
			requestBody:   `{"name":"新建"}`,
			wantID:        "7",
			wantName:      "新建",
			wantBodyCalls: 1,
		},
		{
			name:   "[BR-22/AC-57] PUT 绑定路径与解密 JSON",
			method: http.MethodPut,
			view: &countingRequestView{
				method:     http.MethodPut,
				pathParams: map[string]string{"id": "8"},
				body:       []byte(`{"name":"更新"}`),
				hasBody:    true,
			},
			requestURL:    "/items/8",
			requestBody:   `{"name":"更新"}`,
			wantID:        "8",
			wantName:      "更新",
			wantBodyCalls: 1,
		},
		{
			name:   "[BR-22/AC-57] PATCH 绑定路径与解密 JSON",
			method: http.MethodPatch,
			view: &countingRequestView{
				method:     http.MethodPatch,
				pathParams: map[string]string{"id": "9"},
				body:       []byte(`{"name":"修补"}`),
				hasBody:    true,
			},
			requestURL:    "/items/9",
			requestBody:   `{"name":"修补"}`,
			wantID:        "9",
			wantName:      "修补",
			wantBodyCalls: 1,
		},
		{
			name:   "[BR-22/AC-57] DELETE 绑定路径与查询且不读取不存在的请求体",
			method: http.MethodDelete,
			view: &countingRequestView{
				method:     http.MethodDelete,
				pathParams: map[string]string{"id": "10"},
				query:      url.Values{"page": {"2"}},
			},
			requestURL:       "/items/10?page=2",
			wantID:           "10",
			wantPage:         2,
			wantQueryCalls:   1,
			wantHasBodyCalls: 1,
		},
		{
			name:   "[BR-22/AC-57] DELETE 绑定路径、查询与可选解密 JSON",
			method: http.MethodDelete,
			view: &countingRequestView{
				method:     http.MethodDelete,
				pathParams: map[string]string{"id": "11"},
				query:      url.Values{"page": {"3"}},
				body:       []byte(`{"name":"删除"}`),
				hasBody:    true,
			},
			requestURL:       "/items/11?page=3",
			requestBody:      `{"name":"删除"}`,
			wantID:           "11",
			wantPage:         3,
			wantName:         "删除",
			wantQueryCalls:   1,
			wantHasBodyCalls: 1,
			wantBodyCalls:    1,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			calls := 0
			var got deleteRequest
			handler := Handler[deleteRequest, jsonRsp](
				func(_ *gin.Context, req *deleteRequest, rsp *jsonRsp) error {
					calls++
					got = *req
					rsp.Data = "成功"
					return nil
				},
			)
			engine := newTestEngine(t, testCase.view, "trace-method", func(engine *gin.Engine) error {
				return Register(engine, Route{Method: testCase.method, Path: "/items/:id"}, handler, newTestResponder(t, nil))
			})
			var requestBody io.Reader
			if testCase.requestBody != "" {
				requestBody = strings.NewReader(testCase.requestBody)
			}
			request := httptest.NewRequest(testCase.method, testCase.requestURL, requestBody)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if recorder.Code != http.StatusOK {
				t.Errorf("状态码 = %d; 期望 %d; body=%s", recorder.Code, http.StatusOK, recorder.Body.String())
			}
			if calls != 1 {
				t.Errorf("业务调用次数 = %d; 期望 1", calls)
			}
			if got.ID != testCase.wantID || got.Page != testCase.wantPage || got.Name != testCase.wantName {
				t.Errorf("绑定结果 = %+v; 期望 id=%q page=%d name=%q", got, testCase.wantID, testCase.wantPage, testCase.wantName)
			}
			if testCase.view.queryCalls != testCase.wantQueryCalls {
				t.Errorf("Query 读取次数 = %d; 期望 %d", testCase.view.queryCalls, testCase.wantQueryCalls)
			}
			if testCase.view.hasBodyCalls != testCase.wantHasBodyCalls {
				t.Errorf("HasBody 读取次数 = %d; 期望 %d", testCase.view.hasBodyCalls, testCase.wantHasBodyCalls)
			}
			if testCase.view.bodyCalls != testCase.wantBodyCalls {
				t.Errorf("Body 读取次数 = %d; 期望 %d", testCase.view.bodyCalls, testCase.wantBodyCalls)
			}
		})
	}
}

// Test_Register_InvalidParametersDoNotCallBusiness 验证参数失败进入统一错误且不调用业务。
func Test_Register_InvalidParametersDoNotCallBusiness(t *testing.T) {
	getCases := []struct {
		name       string
		pathParams map[string]string
		query      url.Values
	}{
		{
			name:       "[BR-22/AC-57] GET 缺少路径参数",
			pathParams: map[string]string{},
			query:      url.Values{"page": {"2"}},
		},
		{
			name:       "[BR-22/AC-57] GET 查询类型不合法",
			pathParams: map[string]string{"id": "42"},
			query:      url.Values{"page": {"secret-query-value"}},
		},
		{
			name:       "[BR-22/AC-57] GET 查询值低于边界",
			pathParams: map[string]string{"id": "42"},
			query:      url.Values{"page": {"0"}},
		},
	}
	for _, testCase := range getCases {
		t.Run(testCase.name, func(t *testing.T) {
			calls := 0
			view := &countingRequestView{
				method:     http.MethodGet,
				pathParams: testCase.pathParams,
				query:      testCase.query,
			}
			handler := Handler[getQueryRequest, jsonRsp](
				func(_ *gin.Context, _ *getQueryRequest, _ *jsonRsp) error {
					calls++
					return nil
				},
			)
			engine := newTestEngine(t, view, "trace-invalid-get", func(engine *gin.Engine) error {
				return Register(engine, Route{Method: http.MethodGet, Path: "/items/:id"}, handler, newTestResponder(t, nil))
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items/42?page=2", nil))

			if recorder.Code != http.StatusBadRequest {
				t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusBadRequest)
			}
			if calls != 0 {
				t.Errorf("参数失败后业务调用次数 = %d; 期望 0", calls)
			}
			payload := decodeObject(t, recorder)
			if got := jsonCode(t, payload); got != int32(packet.ErrorCode_UNKNOWN) {
				t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
			}
			if payload["msg"] != _TEST_INVALID_PARAM_MSG {
				t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_INVALID_PARAM_MSG)
			}
			if strings.Contains(recorder.Body.String(), "secret-query-value") {
				t.Errorf("错误响应泄露了原始输入: %s", recorder.Body.String())
			}
		})
	}

	bodyCases := []struct {
		name       string
		method     string
		pathParams map[string]string
		body       string
	}{
		{
			name:       "[BR-22/AC-57] POST 非法 JSON",
			method:     http.MethodPost,
			pathParams: map[string]string{"id": "7"},
			body:       `{"name":`,
		},
		{
			name:       "[BR-22/AC-57] PUT 缺少必填 JSON 字段",
			method:     http.MethodPut,
			pathParams: map[string]string{"id": "8"},
			body:       `{}`,
		},
		{
			name:       "[BR-22/AC-57] PATCH JSON 字段类型不合法",
			method:     http.MethodPatch,
			pathParams: map[string]string{"id": "9"},
			body:       `{"name":123}`,
		},
		{
			name:       "[BR-22/AC-57] POST 缺少路径参数",
			method:     http.MethodPost,
			pathParams: map[string]string{},
			body:       `{"name":"合法"}`,
		},
	}
	for _, testCase := range bodyCases {
		t.Run(testCase.name, func(t *testing.T) {
			calls := 0
			view := &countingRequestView{
				method:     testCase.method,
				pathParams: testCase.pathParams,
				body:       []byte(testCase.body),
				hasBody:    true,
			}
			handler := Handler[requiredBodyRequest, jsonRsp](
				func(_ *gin.Context, _ *requiredBodyRequest, _ *jsonRsp) error {
					calls++
					return nil
				},
			)
			engine := newTestEngine(t, view, "trace-invalid-body", func(engine *gin.Engine) error {
				return Register(engine, Route{Method: testCase.method, Path: "/items/:id"}, handler, newTestResponder(t, nil))
			})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(testCase.method, "/items/7", strings.NewReader(testCase.body))
			engine.ServeHTTP(recorder, request)

			if recorder.Code != http.StatusBadRequest {
				t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusBadRequest)
			}
			if calls != 0 {
				t.Errorf("参数失败后业务调用次数 = %d; 期望 0", calls)
			}
			payload := decodeObject(t, recorder)
			if got := jsonCode(t, payload); got != int32(packet.ErrorCode_UNKNOWN) {
				t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
			}
			if payload["msg"] != _TEST_INVALID_PARAM_MSG {
				t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_INVALID_PARAM_MSG)
			}
			if strings.Contains(recorder.Body.String(), "name") {
				t.Errorf("错误响应不应回显请求字段: %s", recorder.Body.String())
			}
		})
	}

	deleteCases := []struct {
		name       string
		pathParams map[string]string
		query      url.Values
		body       []byte
		hasBody    bool
	}{
		{
			name:       "[BR-22/AC-57] DELETE 查询类型不合法",
			pathParams: map[string]string{"id": "12"},
			query:      url.Values{"page": {"secret-delete-query"}},
		},
		{
			name:       "[BR-22/AC-57] DELETE 可选请求体非法 JSON",
			pathParams: map[string]string{"id": "12"},
			query:      url.Values{"page": {"2"}},
			body:       []byte(`{"name":`),
			hasBody:    true,
		},
		{
			name:       "[BR-22/AC-57] DELETE 缺少路径参数",
			pathParams: map[string]string{},
			query:      url.Values{"page": {"2"}},
		},
	}
	for _, testCase := range deleteCases {
		t.Run(testCase.name, func(t *testing.T) {
			calls := 0
			view := &countingRequestView{
				method:     http.MethodDelete,
				pathParams: testCase.pathParams,
				query:      testCase.query,
				body:       testCase.body,
				hasBody:    testCase.hasBody,
			}
			handler := Handler[deleteRequest, jsonRsp](
				func(_ *gin.Context, _ *deleteRequest, _ *jsonRsp) error {
					calls++
					return nil
				},
			)
			engine := newTestEngine(t, view, "trace-invalid-delete", func(engine *gin.Engine) error {
				return Register(engine, Route{Method: http.MethodDelete, Path: "/items/:id"}, handler, newTestResponder(t, nil))
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/items/12?page=2", nil))

			if recorder.Code != http.StatusBadRequest {
				t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusBadRequest)
			}
			if calls != 0 {
				t.Errorf("参数失败后业务调用次数 = %d; 期望 0", calls)
			}
			payload := decodeObject(t, recorder)
			if got := jsonCode(t, payload); got != int32(packet.ErrorCode_UNKNOWN) {
				t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
			}
			if payload["msg"] != _TEST_INVALID_PARAM_MSG {
				t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_INVALID_PARAM_MSG)
			}
			if strings.Contains(recorder.Body.String(), "secret-delete-query") {
				t.Errorf("错误响应泄露了原始输入: %s", recorder.Body.String())
			}
		})
	}
}

// Test_Register_RejectsInvalidRegistration 验证不合法注册被拒绝且不会挂载路由。
func Test_Register_RejectsInvalidRegistration(t *testing.T) {
	responder := newTestResponder(t, nil)
	handler := Handler[getQueryRequest, jsonRsp](
		func(_ *gin.Context, _ *getQueryRequest, _ *jsonRsp) error {
			return nil
		},
	)
	cases := []struct {
		name      string
		route     Route
		handler   Handler[getQueryRequest, jsonRsp]
		responder *ErrorResponder
	}{
		{
			name:      "[BR-22/AC-57] 不支持的 HTTP 方法",
			route:     Route{Method: http.MethodOptions, Path: "/items"},
			handler:   handler,
			responder: responder,
		},
		{
			name:      "[BR-22/AC-57] 空 HTTP 方法",
			route:     Route{Path: "/items"},
			handler:   handler,
			responder: responder,
		},
		{
			name:      "[BR-22/AC-57] 空注册路径",
			route:     Route{Method: http.MethodGet},
			handler:   handler,
			responder: responder,
		},
		{
			name:      "[BR-22/AC-57] 非绝对注册路径",
			route:     Route{Method: http.MethodGet, Path: "items"},
			handler:   handler,
			responder: responder,
		},
		{
			name:      "[BR-22/AC-57] 空处理器",
			route:     Route{Method: http.MethodGet, Path: "/items"},
			handler:   nil,
			responder: responder,
		},
		{
			name:      "[BR-22/AC-57] 空响应器",
			route:     Route{Method: http.MethodGet, Path: "/items"},
			handler:   handler,
			responder: nil,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			engine := gin.New()
			if err := Register(engine, testCase.route, testCase.handler, testCase.responder); err == nil {
				t.Errorf("注册错误 = nil; 期望非空错误")
			}
			if routes := engine.Routes(); len(routes) != 0 {
				t.Errorf("失败注册后挂载路由数 = %d; 期望 0", len(routes))
			}
		})
	}
}

// Test_Register_UnverifiedViewRejects 验证缺失或不匹配的已验视图不进入业务。
func Test_Register_UnverifiedViewRejects(t *testing.T) {
	cases := []struct {
		name string
		view IRequestView
	}{
		{
			name: "[BR-22/AC-57] 缺少已验请求视图",
			view: nil,
		},
		{
			name: "[BR-22/AC-57] 已验请求方法不匹配",
			view: &countingRequestView{
				method:     http.MethodPost,
				pathParams: map[string]string{"id": "42"},
				query:      url.Values{"page": {"2"}},
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			calls := 0
			handler := Handler[getQueryRequest, jsonRsp](
				func(_ *gin.Context, _ *getQueryRequest, _ *jsonRsp) error {
					calls++
					return nil
				},
			)
			engine := newTestEngine(t, testCase.view, "trace-context", func(engine *gin.Engine) error {
				return Register(engine, Route{Method: http.MethodGet, Path: "/items/:id"}, handler, newTestResponder(t, nil))
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items/42?page=2", nil))

			if recorder.Code != http.StatusInternalServerError {
				t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusInternalServerError)
			}
			if calls != 0 {
				t.Errorf("缺少可信视图后业务调用次数 = %d; 期望 0", calls)
			}
			payload := decodeObject(t, recorder)
			if got := jsonCode(t, payload); got != int32(packet.ErrorCode_INTERNAL) {
				t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_INTERNAL))
			}
			if payload["msg"] != _TEST_INVALID_CONTEXT_MSG {
				t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_INVALID_CONTEXT_MSG)
			}
			if payload["trace_id"] != "trace-context" {
				t.Errorf("框架信封 trace_id = %v; 期望 trace-context", payload["trace_id"])
			}
		})
	}
}

// Test_Register_SuccessResponseShape 验证成功响应使用 ProtoJSON 且省略零值 code。
func Test_Register_SuccessResponseShape(t *testing.T) {
	view := &countingRequestView{
		method:     http.MethodGet,
		pathParams: map[string]string{"id": "42"},
		query:      url.Values{"page": {"2"}},
	}
	handler := Handler[getQueryRequest, dynamicRsp](
		func(_ *gin.Context, _ *getQueryRequest, rsp *dynamicRsp) error {
			message := rsp.ProtoReflect()
			fields := message.Descriptor().Fields()
			message.Set(fields.ByName("data"), protoreflect.ValueOfString("成功数据"))
			return nil
		},
	)
	engine := newTestEngine(t, view, "trace-success", func(engine *gin.Engine) error {
		return Register(engine, Route{Method: http.MethodGet, Path: "/items/:id"}, handler, newTestResponder(t, nil))
	})
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items/42?page=2", nil))

	if recorder.Code != http.StatusOK {
		t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
	}
	payload := decodeObject(t, recorder)
	if payload["data"] != "成功数据" {
		t.Errorf("响应 data = %v; 期望 成功数据", payload["data"])
	}
	if _, exists := payload["code"]; exists {
		t.Errorf("成功响应不应包含零值 code: %v", payload)
	}
	if _, exists := payload["msg"]; exists {
		t.Errorf("成功响应不应包含空 msg: %v", payload)
	}
	message := decodeDynamicResponse(t, recorder.Body.Bytes(), newDynamicResponseDescriptor(t))
	dataField := message.Descriptor().Fields().ByName("data")
	if got := message.Get(dataField).String(); got != "成功数据" {
		t.Errorf("ProtoJSON 还原 data = %q; 期望 成功数据", got)
	}
}

// captureLogger 把默认结构化日志临时重定向到内存缓冲。
func captureLogger(t *testing.T) *bytes.Buffer {
	t.Helper()
	previous := slog.Default()
	var buffer bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
	})
	return &buffer
}

// Test_Register_PanicRecovery 验证 AC-59 的未提交恢复与已提交不重复写边界。
func Test_Register_PanicRecovery(t *testing.T) {
	t.Run("[BR-22/AC-59] 未提交时 panic 恢复为 INTERNAL 且日志可关联请求", func(t *testing.T) {
		logs := captureLogger(t)
		view := &countingRequestView{
			method:     http.MethodPost,
			pathParams: map[string]string{"id": "1"},
			body:       []byte(`{"name":"触发异常"}`),
			hasBody:    true,
		}
		calls := 0
		handler := Handler[deleteRequest, jsonRsp](
			func(_ *gin.Context, _ *deleteRequest, _ *jsonRsp) error {
				calls++
				panic("token=secret-panic")
			},
		)
		engine := newTestEngine(t, view, "trace-panic", func(engine *gin.Engine) error {
			return Register(engine, Route{Method: http.MethodPost, Path: "/items/:id"}, handler, newTestResponder(t, nil))
		})
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/items/1", strings.NewReader(`{"name":"触发异常"}`)))

		if recorder.Code != http.StatusInternalServerError {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusInternalServerError)
		}
		if calls != 1 {
			t.Errorf("业务调用次数 = %d; 期望 1", calls)
		}
		payload := decodeObject(t, recorder)
		if got := jsonCode(t, payload); got != int32(packet.ErrorCode_INTERNAL) {
			t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_INTERNAL))
		}
		if payload["msg"] != _TEST_INTERNAL_MSG {
			t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_INTERNAL_MSG)
		}
		if payload["trace_id"] != "trace-panic" {
			t.Errorf("框架信封 trace_id = %v; 期望 trace-panic", payload["trace_id"])
		}
		if strings.Contains(recorder.Body.String(), "secret-panic") {
			t.Errorf("panic 恢复响应泄露了内部信息: %s", recorder.Body.String())
		}
		logText := logs.String()
		if !strings.Contains(logText, "trace-panic") {
			t.Errorf("panic 日志未关联请求: %s", logText)
		}
		if strings.Contains(logText, "secret-panic") {
			t.Errorf("panic 日志包含敏感 panic 文本: %s", logText)
		}
	})

	t.Run("[BR-22/AC-59] 已提交后 panic 不重复写信封", func(t *testing.T) {
		logs := captureLogger(t)
		const committed = `{"code":0,"data":"已提交"}`
		view := &countingRequestView{
			method:     http.MethodPost,
			pathParams: map[string]string{"id": "1"},
			body:       []byte(`{"name":"触发异常"}`),
			hasBody:    true,
		}
		handler := Handler[deleteRequest, jsonRsp](
			func(c *gin.Context, _ *deleteRequest, _ *jsonRsp) error {
				c.Header("Content-Type", _TEST_JSON_CONTENT)
				c.Status(http.StatusAccepted)
				_, err := c.Writer.Write([]byte(committed))
				if err != nil {
					return err
				}
				panic("token=secret-committed")
			},
		)
		engine := newTestEngine(t, view, "trace-committed-panic", func(engine *gin.Engine) error {
			return Register(engine, Route{Method: http.MethodPost, Path: "/items/:id"}, handler, newTestResponder(t, nil))
		})
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/items/1", strings.NewReader(`{"name":"触发异常"}`)))

		if recorder.Code != http.StatusAccepted {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusAccepted)
		}
		if got := recorder.Body.String(); got != committed {
			t.Errorf("已提交响应被改写为 %q; 期望 %q", got, committed)
		}
		if !strings.Contains(logs.String(), "trace-committed-panic") {
			t.Errorf("已提交后 panic 日志未关联请求: %s", logs.String())
		}
	})
}

// panicTakeoverWriter 是测试中的缓冲响应写入器替身，用于验证 RespondPanic 的 panic 接管契约。
type panicTakeoverWriter struct {
	gin.ResponseWriter
	status         int
	body           []byte
	committed      bool
	takeoverCalls  int
	takeoverResult bool
}

var _ gin.ResponseWriter = (*panicTakeoverWriter)(nil)
var _ IPanicResponseTakeover = (*panicTakeoverWriter)(nil)

// newPanicTakeoverWriter 在给定底层 Gin ResponseWriter 上构造缓冲替身。
func newPanicTakeoverWriter(base gin.ResponseWriter) *panicTakeoverWriter {
	return &panicTakeoverWriter{ResponseWriter: base, status: http.StatusOK}
}

// Written 按标准语义报告正文是否已写入（包括仅写入私有缓冲）。
func (w *panicTakeoverWriter) Written() bool { return w.committed || len(w.body) > 0 }

// Write 把响应体写入私有缓冲；已提交后拒绝再写。
func (w *panicTakeoverWriter) Write(p []byte) (int, error) {
	if w.committed {
		return 0, io.ErrClosedPipe
	}
	w.body = append(w.body, p...)
	return len(p), nil
}

// WriteHeader 仅在尚未写正文时记录状态。
func (w *panicTakeoverWriter) WriteHeader(code int) {
	if code <= 0 || w.Written() {
		return
	}
	w.status = code
}

// WriteHeaderNow 保持缓冲，不提前对外提交。
func (w *panicTakeoverWriter) WriteHeaderNow() {}

// WriteString 以缓冲方式写入字符串。
func (w *panicTakeoverWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// Status 返回当前缓冲状态码。
func (w *panicTakeoverWriter) Status() int { return w.status }

// Size 返回当前缓冲字节数。
func (w *panicTakeoverWriter) Size() int { return len(w.body) }

// Flush 保持缓冲，不提前对外提交。
func (w *panicTakeoverWriter) Flush() {}

// TakeOverPanic 在尚未提交时丢弃旧缓冲并返回 true；已提交时返回 false 且不改写。
func (w *panicTakeoverWriter) TakeOverPanic() bool {
	w.takeoverCalls++
	if w.committed {
		w.takeoverResult = false
		return false
	}
	w.body = nil
	w.status = http.StatusOK
	w.takeoverResult = true
	return true
}

// Test_ErrorResponder_PanicResponseTakeover 验证 RespondPanic 在 Written 检查前通过最小接口接管未提交缓冲。
func Test_ErrorResponder_PanicResponseTakeover(t *testing.T) {
	t.Run("[BR-22/AC-59] 缓冲已写未提交时接口接管并写 INTERNAL", func(t *testing.T) {
		captureLogger(t)
		responder := newTestResponder(t, nil)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/panic", nil)
		writer := newPanicTakeoverWriter(c.Writer)
		c.Writer = writer
		if _, err := writer.Write([]byte(`{"code":0,"data":"old-buffer"}`)); err != nil {
			t.Fatalf("写入旧缓冲失败: got err=%v, want err=nil", err)
		}
		responder.RespondPanic(c, "SECRET-PANIC-VALUE")
		if writer.takeoverCalls != 1 || !writer.takeoverResult {
			t.Fatalf("接口接管结果: got calls=%d result=%v, want calls=1 result=true",
				writer.takeoverCalls, writer.takeoverResult)
		}
		if writer.status != http.StatusInternalServerError {
			t.Fatalf("接管后状态码: got=%d want=%d", writer.status, http.StatusInternalServerError)
		}
		var payload map[string]any
		if err := json.Unmarshal(writer.body, &payload); err != nil {
			t.Fatalf("接管后响应不是 JSON 框架信封: got err=%v body=%q, want JSON object", err, writer.body)
		}
		if payload["code"] != float64(int32(packet.ErrorCode_INTERNAL)) {
			t.Fatalf("接管后错误码: got=%v want=%d", payload["code"], int32(packet.ErrorCode_INTERNAL))
		}
		if payload["msg"] != _INTERNAL_PUBLIC_MESSAGE {
			t.Fatalf("接管后公开消息: got=%v want=%q", payload["msg"], _INTERNAL_PUBLIC_MESSAGE)
		}
		bodyText := string(writer.body)
		if strings.Contains(bodyText, "old-buffer") || strings.Contains(bodyText, "SECRET-PANIC-VALUE") {
			t.Fatalf("接管后响应泄露旧缓冲或 panic 文本: got=%q want 不包含两者", bodyText)
		}
	})

	t.Run("[BR-22/AC-59] 已对外提交时接管返回 false 且不重写", func(t *testing.T) {
		captureLogger(t)
		responder := newTestResponder(t, nil)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/panic", nil)
		writer := newPanicTakeoverWriter(c.Writer)
		writer.committed = true
		writer.status = http.StatusAccepted
		writer.body = []byte(`{"code":0,"data":"committed"}`)
		c.Writer = writer
		responder.RespondPanic(c, "SECRET-PANIC-VALUE")
		if writer.takeoverCalls != 1 || writer.takeoverResult {
			t.Fatalf("已提交接口接管结果: got calls=%d result=%v, want calls=1 result=false",
				writer.takeoverCalls, writer.takeoverResult)
		}
		if writer.status != http.StatusAccepted || string(writer.body) != `{"code":0,"data":"committed"}` {
			t.Fatalf("已提交响应被改写: got status=%d body=%q, want status=%d body=%q",
				writer.status, writer.body, http.StatusAccepted, `{"code":0,"data":"committed"}`)
		}
	})
}

// Test_ErrorResponder_BusinessErrorMapping 验证数据驱动业务码映射、公开文案和 UNKNOWN 兜底。
func Test_ErrorResponder_BusinessErrorMapping(t *testing.T) {
	responder := newTestResponder(t, map[int32]PublicError{
		_TEST_BUSINESS_CODE: {HTTPStatus: http.StatusConflict, Msg: "账号状态已变更"},
	})
	cases := []struct {
		name              string
		handlerErr        error
		wantStatus        int
		wantCode          int32
		wantMsg           string
		wantTraceInBody   string
		wantBusinessShape bool
	}{
		{
			name:              "[BR-22/AC-57] 已映射业务码输出公开文案",
			handlerErr:        uerror.New(_TEST_BUSINESS_CODE, "内部原因 token=secret"),
			wantStatus:        http.StatusConflict,
			wantCode:          _TEST_BUSINESS_CODE,
			wantMsg:           "账号状态已变更",
			wantBusinessShape: true,
		},
		{
			name: "[BR-22/AC-57] 包装后的业务错误保留错误码",
			handlerErr: uerror.Errorf(
				_TEST_BUSINESS_CODE,
				"补充上下文: %w",
				uerror.New(_TEST_BUSINESS_CODE, "内部原因 token=secret"),
			),
			wantStatus:        http.StatusConflict,
			wantCode:          _TEST_BUSINESS_CODE,
			wantMsg:           "账号状态已变更",
			wantBusinessShape: true,
		},
		{
			name:              "[BR-22/AC-59] 未映射业务码回落 UNKNOWN 框架信封",
			handlerErr:        uerror.New(_TEST_UNKNOWN_CODE, "内部原因 token=secret"),
			wantStatus:        http.StatusInternalServerError,
			wantCode:          int32(packet.ErrorCode_UNKNOWN),
			wantMsg:           _TEST_UNKNOWN_MSG,
			wantTraceInBody:   "trace-business",
			wantBusinessShape: false,
		},
		{
			name:              "[BR-22/AC-59] 未赋码错误回落 UNKNOWN 框架信封",
			handlerErr:        io.ErrUnexpectedEOF,
			wantStatus:        http.StatusInternalServerError,
			wantCode:          int32(packet.ErrorCode_UNKNOWN),
			wantMsg:           _TEST_UNKNOWN_MSG,
			wantTraceInBody:   "trace-business",
			wantBusinessShape: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			calls := 0
			view := &countingRequestView{
				method:     http.MethodPost,
				pathParams: map[string]string{"id": "7"},
				body:       []byte(`{"name":"业务"}`),
				hasBody:    true,
			}
			handler := Handler[deleteRequest, dynamicRsp](
				func(_ *gin.Context, _ *deleteRequest, _ *dynamicRsp) error {
					calls++
					return testCase.handlerErr
				},
			)
			engine := newTestEngine(t, view, "trace-business", func(engine *gin.Engine) error {
				return Register(engine, Route{Method: http.MethodPost, Path: "/items/:id"}, handler, responder)
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(
				recorder,
				httptest.NewRequest(http.MethodPost, "/items/7", strings.NewReader(`{"name":"业务"}`)),
			)

			if recorder.Code != testCase.wantStatus {
				t.Errorf("状态码 = %d; 期望 %d", recorder.Code, testCase.wantStatus)
			}
			if calls != 1 {
				t.Errorf("业务调用次数 = %d; 期望 1", calls)
			}
			payload := decodeObject(t, recorder)
			if got := jsonCode(t, payload); got != testCase.wantCode {
				t.Errorf("错误码 = %d; 期望 %d", got, testCase.wantCode)
			}
			if payload["msg"] != testCase.wantMsg {
				t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], testCase.wantMsg)
			}
			if got := recorder.Header().Get("X-Trace-Id"); got != "trace-business" {
				t.Errorf("X-Trace-Id = %q; 期望 trace-business", got)
			}
			if got := recorder.Header().Get("X-Request-ID"); got != "trace-business" {
				t.Errorf("X-Request-ID = %q; 期望 trace-business", got)
			}
			if strings.Contains(recorder.Body.String(), "token=secret") {
				t.Errorf("错误响应泄露了内部原因: %s", recorder.Body.String())
			}
			if testCase.wantBusinessShape {
				if _, exists := payload["trace_id"]; exists {
					t.Errorf("业务响应不应在 body 中携带 trace_id: %v", payload)
				}
				if _, exists := payload["traceId"]; exists {
					t.Errorf("业务响应不应在 body 中携带 traceId: %v", payload)
				}
				if _, exists := payload["data"]; exists {
					t.Errorf("业务失败响应不应包含业务数据: %v", payload)
				}
			} else if payload["trace_id"] != testCase.wantTraceInBody {
				t.Errorf("框架信封 trace_id = %v; 期望 %q", payload["trace_id"], testCase.wantTraceInBody)
			}
		})
	}
}

// Test_ErrorResponder_FrameworkEnvelope 验证框架错误信封的公开字段与兜底规则。
func Test_ErrorResponder_FrameworkEnvelope(t *testing.T) {
	t.Run("[BR-22/AC-59] 框架错误信封显式输出非零 code、公开 msg 与 trace_id", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodGet, "/items/42", nil)
		SetTraceID(context, "trace-envelope")
		newTestResponder(t, nil).RespondFrameworkError(
			context,
			packet.ErrorCode_UNKNOWN,
			http.StatusBadRequest,
			"请求参数不合法",
		)

		if recorder.Code != http.StatusBadRequest {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusBadRequest)
		}
		payload := decodeObject(t, recorder)
		if got := jsonCode(t, payload); got != int32(packet.ErrorCode_UNKNOWN) {
			t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
		}
		if payload["msg"] != "请求参数不合法" {
			t.Errorf("公开消息 = %v; 期望 请求参数不合法", payload["msg"])
		}
		if payload["trace_id"] != "trace-envelope" {
			t.Errorf("trace_id = %v; 期望 trace-envelope", payload["trace_id"])
		}
		if got := recorder.Header().Get("X-Trace-Id"); got != "trace-envelope" {
			t.Errorf("X-Trace-Id = %q; 期望 trace-envelope", got)
		}
		if got := recorder.Header().Get("X-Request-ID"); got != "trace-envelope" {
			t.Errorf("X-Request-ID = %q; 期望 trace-envelope", got)
		}
		if got := recorder.Header().Get("Content-Type"); got != _TEST_JSON_CONTENT {
			t.Errorf("Content-Type = %q; 期望 %q", got, _TEST_JSON_CONTENT)
		}
	})

	t.Run("[BR-22/AC-59] 空错误码与空消息使用 UNKNOWN 兜底", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodGet, "/items/42", nil)
		SetTraceID(context, "trace-fallback")
		newTestResponder(t, nil).RespondFrameworkError(
			context,
			packet.ErrorCode_OK,
			http.StatusOK,
			"   ",
		)

		if recorder.Code != http.StatusInternalServerError {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusInternalServerError)
		}
		payload := decodeObject(t, recorder)
		if got := jsonCode(t, payload); got != int32(packet.ErrorCode_UNKNOWN) {
			t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
		}
		if payload["msg"] != _TEST_UNKNOWN_MSG {
			t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_UNKNOWN_MSG)
		}
	})

	t.Run("[BR-22/AC-59] panic 响应使用 INTERNAL 且不暴露内部文本", func(t *testing.T) {
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
		t.Cleanup(func() {
			slog.SetDefault(old)
		})
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodGet, "/items/42", nil)
		SetTraceID(context, "trace-internal")
		newTestResponder(t, nil).RespondPanic(context, "token=secret-panic")

		if recorder.Code != http.StatusInternalServerError {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusInternalServerError)
		}
		payload := decodeObject(t, recorder)
		if got := jsonCode(t, payload); got != int32(packet.ErrorCode_INTERNAL) {
			t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_INTERNAL))
		}
		if payload["msg"] != _TEST_INTERNAL_MSG {
			t.Errorf("公开消息 = %v; 期望 %q", payload["msg"], _TEST_INTERNAL_MSG)
		}
		if strings.Contains(recorder.Body.String(), "secret-panic") {
			t.Errorf("panic 响应泄露了内部文本: %s", recorder.Body.String())
		}
	})
}

// Test_ErrorResponder_CommittedBoundary 验证设置状态码不算提交，已提交后不重复写。
func Test_ErrorResponder_CommittedBoundary(t *testing.T) {
	t.Run("[BR-22/AC-59] 仅设置状态码不算提交并写出错误信封", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodGet, "/items/42", nil)
		SetTraceID(context, "trace-status-only")
		context.Status(http.StatusTeapot)
		if context.Writer.Written() {
			t.Errorf("仅调用 Status 后 Written = true; 期望 false")
		}
		newTestResponder(t, nil).RespondFrameworkError(
			context,
			packet.ErrorCode_UNKNOWN,
			http.StatusBadRequest,
			"请求参数不合法",
		)

		if recorder.Code != http.StatusBadRequest {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusBadRequest)
		}
		payload := decodeObject(t, recorder)
		if got := jsonCode(t, payload); got != int32(packet.ErrorCode_UNKNOWN) {
			t.Errorf("错误码 = %d; 期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
		}
	})

	t.Run("[BR-22/AC-59] 已提交后错误响应器不追加信封", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodGet, "/items/42", nil)
		SetTraceID(context, "trace-written")
		const committed = `{"code":0,"data":"已提交"}`
		if _, err := context.Writer.Write([]byte(committed)); err != nil {
			t.Fatalf("准备已提交响应失败: %v", err)
		}
		newTestResponder(t, nil).RespondFrameworkError(
			context,
			packet.ErrorCode_UNKNOWN,
			http.StatusBadRequest,
			"请求参数不合法",
		)

		if got := recorder.Body.String(); got != committed {
			t.Errorf("已提交响应被改写为 %q; 期望 %q", got, committed)
		}
		if recorder.Code != http.StatusOK {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
		}
	})

	t.Run("[BR-22/AC-57] 仅设置状态码后成功仍写出成功信封", func(t *testing.T) {
		view := &countingRequestView{
			method:     http.MethodGet,
			pathParams: map[string]string{"id": "42"},
			query:      url.Values{"page": {"2"}},
		}
		handler := Handler[getQueryRequest, jsonRsp](
			func(c *gin.Context, _ *getQueryRequest, rsp *jsonRsp) error {
				c.Status(http.StatusAccepted)
				rsp.Data = "成功"
				return nil
			},
		)
		engine := newTestEngine(t, view, "trace-late-success", func(engine *gin.Engine) error {
			return Register(engine, Route{Method: http.MethodGet, Path: "/items/:id"}, handler, newTestResponder(t, nil))
		})
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items/42?page=2", nil))

		if recorder.Code != http.StatusOK {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
		}
		payload := decodeObject(t, recorder)
		if payload["data"] != "成功" {
			t.Errorf("响应 data = %v; 期望 成功", payload["data"])
		}
	})

	t.Run("[BR-22/AC-59] 业务处理器已提交后返回错误不追加信封", func(t *testing.T) {
		const committed = `{"code":0,"data":"已提交"}`
		view := &countingRequestView{
			method:     http.MethodPost,
			pathParams: map[string]string{"id": "7"},
			body:       []byte(`{"name":"业务"}`),
			hasBody:    true,
		}
		calls := 0
		handler := Handler[deleteRequest, jsonRsp](
			func(c *gin.Context, _ *deleteRequest, _ *jsonRsp) error {
				calls++
				c.Header("Content-Type", _TEST_JSON_CONTENT)
				if _, err := c.Writer.Write([]byte(committed)); err != nil {
					return err
				}
				return uerror.New(_TEST_BUSINESS_CODE, "内部原因 token=secret")
			},
		)
		responder := newTestResponder(t, map[int32]PublicError{
			_TEST_BUSINESS_CODE: {HTTPStatus: http.StatusConflict, Msg: "账号状态已变更"},
		})
		engine := newTestEngine(t, view, "trace-committed-error", func(engine *gin.Engine) error {
			return Register(engine, Route{Method: http.MethodPost, Path: "/items/:id"}, handler, responder)
		})
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(
			recorder,
			httptest.NewRequest(http.MethodPost, "/items/7", strings.NewReader(`{"name":"业务"}`)),
		)

		if calls != 1 {
			t.Errorf("业务调用次数 = %d; 期望 1", calls)
		}
		if got := recorder.Body.String(); got != committed {
			t.Errorf("已提交响应被追加为 %q; 期望 %q", got, committed)
		}
		if recorder.Code != http.StatusOK {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
		}
	})

	t.Run("[BR-22/AC-57] 业务处理器已提交后返回成功不追加信封", func(t *testing.T) {
		const committed = `{"code":0,"data":"已提交"}`
		view := &countingRequestView{
			method:     http.MethodGet,
			pathParams: map[string]string{"id": "42"},
			query:      url.Values{"page": {"2"}},
		}
		handler := Handler[getQueryRequest, jsonRsp](
			func(c *gin.Context, _ *getQueryRequest, _ *jsonRsp) error {
				c.Header("Content-Type", _TEST_JSON_CONTENT)
				_, err := c.Writer.Write([]byte(committed))
				return err
			},
		)
		engine := newTestEngine(t, view, "trace-committed-success", func(engine *gin.Engine) error {
			return Register(engine, Route{Method: http.MethodGet, Path: "/items/:id"}, handler, newTestResponder(t, nil))
		})
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items/42?page=2", nil))

		if got := recorder.Body.String(); got != committed {
			t.Errorf("已提交响应被追加为 %q; 期望 %q", got, committed)
		}
	})
}

// Test_ErrorResponder_MappingValidation 验证业务码映射的构造校验与复制语义。
func Test_ErrorResponder_MappingValidation(t *testing.T) {
	cases := []struct {
		name     string
		business map[int32]PublicError
	}{
		{
			name:     "[BR-22/AC-57] 业务码为零",
			business: map[int32]PublicError{0: {Msg: "不合法"}},
		},
		{
			name:     "[BR-22/AC-57] 业务码位于框架保留段",
			business: map[int32]PublicError{10000: {Msg: "不合法"}},
		},
		{
			name:     "[BR-22/AC-57] 公开消息为空白",
			business: map[int32]PublicError{_TEST_BUSINESS_CODE: {Msg: "   "}},
		},
		{
			name:     "[BR-22/AC-57] HTTP 状态码过小",
			business: map[int32]PublicError{_TEST_BUSINESS_CODE: {Msg: "不合法", HTTPStatus: 199}},
		},
		{
			name:     "[BR-22/AC-57] HTTP 状态码过大",
			business: map[int32]PublicError{_TEST_BUSINESS_CODE: {Msg: "不合法", HTTPStatus: 600}},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			responder, err := NewErrorResponder(testCase.business)
			if err == nil {
				t.Errorf("构造错误 = nil; 期望非空错误")
			}
			if responder != nil {
				t.Errorf("非法映射仍返回响应器: %#v", responder)
			}
		})
	}

	t.Run("[BR-22/AC-57] 构造后修改调用方映射不影响已复制规则", func(t *testing.T) {
		business := map[int32]PublicError{
			_TEST_BUSINESS_CODE: {HTTPStatus: http.StatusConflict, Msg: "账户状态已变更"},
		}
		responder := newTestResponder(t, business)
		business[_TEST_BUSINESS_CODE] = PublicError{HTTPStatus: http.StatusBadRequest, Msg: "已被篡改"}

		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodPost, "/items/7", nil)
		SetTraceID(context, "trace-copy")
		response := &jsonRsp{}
		responder.RespondError(context, response, uerror.New(_TEST_BUSINESS_CODE, "内部原因"))

		if response.Code != _TEST_BUSINESS_CODE || response.Msg != "账户状态已变更" {
			t.Errorf("业务错误结果 = code %d msg %q; 期望 %d/账户状态已变更", response.Code, response.Msg, _TEST_BUSINESS_CODE)
		}
		if recorder.Code != http.StatusConflict {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusConflict)
		}
	})

	t.Run("[BR-22/AC-57] 零 HTTP 状态码按 200 输出已映射业务错误", func(t *testing.T) {
		responder := newTestResponder(t, map[int32]PublicError{
			_TEST_BUSINESS_CODE: {Msg: "账号状态已变更"},
		})

		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest(http.MethodPost, "/items/7", nil)
		SetTraceID(context, "trace-default-status")
		response := &jsonRsp{}
		responder.RespondError(context, response, uerror.New(_TEST_BUSINESS_CODE, "内部原因"))

		if response.Code != _TEST_BUSINESS_CODE || response.Msg != "账号状态已变更" {
			t.Errorf("业务错误结果 = code %d msg %q; 期望 %d/账号状态已变更", response.Code, response.Msg, _TEST_BUSINESS_CODE)
		}
		if recorder.Code != http.StatusOK {
			t.Errorf("状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
		}
	})
}

// Benchmark_Register 记录进程内路径/JSON 绑定与结构化响应序列化的资源成本。
func Benchmark_Register(b *testing.B) {
	gin.SetMode(gin.TestMode)
	responder, err := NewErrorResponder(nil)
	if err != nil {
		b.Fatalf("构造错误响应器失败: %v", err)
		return
	}
	view := &countingRequestView{
		method:     http.MethodPost,
		pathParams: map[string]string{"id": "42"},
		query:      url.Values{"page": {"2"}},
		body:       []byte(`{"name":"基准"}`),
		hasBody:    true,
	}
	handler := Handler[deleteRequest, jsonRsp](
		func(_ *gin.Context, _ *deleteRequest, rsp *jsonRsp) error {
			rsp.Data = "基准响应"
			return nil
		},
	)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		SetTraceID(c, "trace-benchmark")
		SetRequestView(c, view)
		c.Next()
	})
	if err := Register(
		engine,
		Route{Method: http.MethodPost, Path: "/bench/:id"},
		handler,
		responder,
	); err != nil {
		b.Fatalf("注册基准路由失败: %v", err)
	}
	const requestBody = `{"name":"基准"}`
	engine.ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/bench/42", strings.NewReader(requestBody)),
	)
	b.SetBytes(int64(len(requestBody)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/bench/42", strings.NewReader(requestBody))
		engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			b.Fatalf("基准请求状态码 = %d; 期望 %d", recorder.Code, http.StatusOK)
		}
	}
}
