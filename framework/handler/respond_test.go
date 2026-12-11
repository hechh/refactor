package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/types/known/emptypb"
)

func testConfig() Config {
	return Config{
		ErrorMapper: func(err error) ResponseError {
			switch {
			case errors.Is(err, ErrInvalidRequest):
				return ResponseError{400, 1001, "invalid request"}
			case errors.Is(err, ErrBodyTooLarge):
				return ResponseError{413, 1004, "too large"}
			case errors.Is(err, ErrContentType):
				return ResponseError{415, 1005, "bad content type"}
			case errors.Is(err, ErrAdmission):
				return ResponseError{500, 1801, "invalid chain"}
			default:
				return ResponseError{500, 1803, "internal error"}
			}
		},
		Responder: func(c *gin.Context, failure ResponseError) {
			c.AbortWithStatusJSON(failure.Status, gin.H{"code": failure.Code, "msg": failure.Message})
		},
	}
}

func TestResponse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		status  int
		code    string
		message string
	}{
		{"explicit success envelope", nil, 200, `"code":0`, `"msg":"OK"`},
		{"handler error is mapped", errors.New("secret private detail"), 500, `"code":1803`, `"msg":"internal error"`},
	} {
		t.Run("[BR-02/AC-02] "+tc.name, func(t *testing.T) {
			engine := gin.New()
			var failureClass string
			engine.Use(func(c *gin.Context) {
				c.Next()
				failureClass = FailureClass(c)
			})
			registrar := NewRegistrar(engine, testConfig())
			if err := Get(registrar.Public("/a"), "/result", func(_ *gin.Context, _ *emptypb.Empty, rsp *testRsp) error {
				rsp.SetErrorRsp(90, "secret private partial field")
				return tc.err
			}); err != nil {
				t.Fatal(err)
			}
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/a/result", nil))
			body := out.Body.String()
			if tc.status >= http.StatusInternalServerError && failureClass != "internal_failure" {
				t.Fatalf("内部失败缺少可公开记录的类别：%q", failureClass)
			}
			if out.Code != tc.status || !strings.Contains(body, tc.code) || !strings.Contains(body, tc.message) ||
				strings.Contains(body, "secret") {
				t.Fatalf("unexpected envelope: %d %s", out.Code, body)
			}
		})
	}
}

// shortResponseWriter simulates an interrupted transfer after headers are sent.
type shortResponseWriter struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *shortResponseWriter) Write(body []byte) (int, error) {
	w.writes++
	return w.ResponseRecorder.Write(body[:len(body)/2])
}

func TestWriteResponse_ShortWrite_NotSuccessful(t *testing.T) {
	engine := gin.New()
	var success bool
	var failureCode int32
	engine.Use(func(c *gin.Context) {
		c.Next()
		success = Succeeded(c)
		failureCode = FailureCode(c)
	})
	registrar := NewRegistrar(engine, testConfig())
	err := Get(registrar.Public("/a"), "/result", func(*gin.Context, *emptypb.Empty, *testRsp) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	writer := &shortResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	engine.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/a/result", nil))
	if success || failureCode != 1803 || writer.writes != 1 || writer.Header().Get("Content-Length") == "" {
		t.Fatalf("短写后应保留传输长度、记录失败且不补写：success=%v code=%d writes=%d", success, failureCode, writer.writes)
	}
}

func TestProtectedGate(t *testing.T) {
	t.Run("[BR-03/AC-04] a missing marker blocks the module", func(t *testing.T) {
		engine := gin.New()
		cfg := testConfig()
		cfg.Protected = []gin.HandlerFunc{noop}
		cfg.ProtectedGate = func(*gin.Context) bool { return false }
		r := NewRegistrar(engine, cfg)
		var moduleCalled, handlerCalled bool
		group := r.Protected("/private", func(*gin.Context) { moduleCalled = true })
		if err := Get(group, "/resource", func(*gin.Context, *emptypb.Empty, *testRsp) error {
			handlerCalled = true
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/private/resource", nil))
		if out.Code != 500 || !strings.Contains(out.Body.String(), `"code":1801`) || moduleCalled || handlerCalled {
			t.Fatalf("gate was bypassed: %d %s, module=%v handler=%v", out.Code, out.Body, moduleCalled, handlerCalled)
		}
	})
}
