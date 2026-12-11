package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

func TestRespondError_ShortWrite_RecordsFailure(t *testing.T) {
	writer := &interruptedWriter{ResponseRecorder: httptest.NewRecorder()}
	engine := gin.New()
	var failureClass string
	engine.GET("/denial", func(c *gin.Context) {
		handler.Reject(c, mapError, respondError, handler.ErrInvalidRequest)
		failureClass = handler.FailureClass(c)
	})
	engine.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/denial", nil))
	if writer.Code != http.StatusBadRequest || writer.writes != 1 || failureClass != "response_write" ||
		writer.Header().Get("Content-Length") == "" {
		t.Fatalf("共享错误响应短写未保留失败事实：status=%d writes=%d class=%q", writer.Code, writer.writes, failureClass)
	}
}

type interruptedWriter struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *interruptedWriter) Write(body []byte) (int, error) {
	w.writes++
	return w.ResponseRecorder.Write(body[:len(body)/2])
}

func TestMapError_CodedFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     pb.ErrorCode
		wantCode pb.ErrorCode
		status   int
	}{
		{"已赋业务码", pb.ErrorCode_ERROR_CODE_WEAK_PASSWORD, pb.ErrorCode_ERROR_CODE_WEAK_PASSWORD, http.StatusBadRequest},
		{"未注册错误码", pb.ErrorCode(9999), pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mapError(uerror.New(int32(tc.code), "private fixture detail"))
			if got.Status != tc.status || got.Code != int32(tc.wantCode) || got.Message == "private fixture detail" {
				t.Fatalf("错误响应未按公开码映射：%+v", got)
			}
		})
	}
}
