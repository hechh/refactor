package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestBind(t *testing.T) {
	for _, tc := range []struct {
		name, body, contentType string
		status                  int
		wantName                string
	}{
		{"legal body", `{"name":"x"}`, "application/json", 200, "x"},
		{"empty body", "", "application/json", 200, ""},
		{"unknown field", `{"unknown":0}`, "application/json", 400, ""},
		{"wrong type", `{"name":1}`, "application/json", 400, ""},
		{"size limit", strings.Repeat(" ", 33), "application/json", 413, ""},
		{"content type", `{}`, "application/json; charset=utf-8", 415, ""},
	} {
		t.Run("[BR-02/AC-02] "+tc.name, func(t *testing.T) {
			engine := gin.New()
			cfg := testConfig()
			cfg.MaxBodyBytes = 32
			r := NewRegistrar(engine, cfg)
			var calls int
			if err := Post(r.Public("/a"), "/bind",
				func(_ *gin.Context, req *descriptorpb.FileDescriptorProto, _ *testRsp) error {
					calls++
					if req.GetName() != tc.wantName {
						t.Fatalf("bound name = %q", req.GetName())
					}
					return nil
				}); err != nil {
				t.Fatal(err)
			}
			if err := r.Seal(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/a/bind", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			wantCalls := 0
			if tc.status == http.StatusOK {
				wantCalls = 1
			}
			if out.Code != tc.status || calls != wantCalls {
				t.Fatalf("status %d, calls %d, body %s", out.Code, calls, out.Body)
			}
		})
	}
}
