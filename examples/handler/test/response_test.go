package handler_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/framework/handler"
	"platform-admin/internal/pkg/uerror"
)

func TestResponseClassifiesAndEncodesHandlerOutcome(t *testing.T) {
	var nilCoded *uerror.UError
	for _, tc := range []struct {
		name   string
		result string
		err    error
		status int
		body   map[string]any
	}{
		{"success", "Ada", nil, 200, map[string]any{"error_code": float64(0), "result_name": "Ada"}},
		{"direct rejection", "partial", uerror.New(12, "secret"), 200, map[string]any{"error_code": float64(12)}},
		{"wrapped rejection", "partial", fmt.Errorf("private detail: %w", uerror.New(-42, "secret")), 200, map[string]any{"error_code": float64(-42)}},
		{"unrecognized error", "partial", errors.New("secret"), 500, nil},
		{"zero code", "partial", uerror.New(0, "secret"), 500, nil},
		{"nil coded pointer", "partial", nilCoded, 500, nil},
		{"encoding failure", "", nil, 500, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, registrar := newRouter()
			if err := handler.GET(registrar, "/outcome", "GET:/outcome", func(_ *gin.Context, _ *request, res *response) error {
				res.ResultName = tc.result
				res.ErrorCode = 99
				if tc.name == "encoding failure" {
					res.Failure = make(chan int)
				}
				return tc.err
			}); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/outcome", nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d (body %q)", w.Code, tc.status, w.Body.String())
			}
			if tc.body == nil {
				if w.Body.Len() != 0 {
					t.Fatalf("framework failure exposed a response body: %q", w.Body.String())
				}
				return
			}
			if w.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("content type = %q", w.Header().Get("Content-Type"))
			}
			var got map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(got, tc.body) {
				t.Fatalf("body = %v, want %v", got, tc.body)
			}
		})
	}
}
