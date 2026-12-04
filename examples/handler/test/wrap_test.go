package handler_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/framework/handler"
)

func TestGETUsesGinQueryBinding(t *testing.T) {
	engine, registrar := newRouter()
	called := false
	if err := handler.GET(registrar, "/resources/:resource_id", "GET:/resources/:resource_id", func(_ *gin.Context, req *request, _ *response) error {
		called = true
		if req.ResourceID != 42 || req.UserName != "first" || len(req.Tags) != 2 || req.Tags[0] != "one" || req.Tags[1] != "two" {
			t.Errorf("unexpected query input: %+v", req)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/resources/42?user_name=first&user_name=second&tags=one&tags=two&unknown=ignored&resource_id=99", nil))
	if !called || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error_code":0`) {
		t.Fatalf("GET returned %d %s, called=%v", w.Code, w.Body.String(), called)
	}
}

func TestGETValidatesBindingTags(t *testing.T) {
	type query struct {
		ID   int `uri:"id" form:"-" binding:"required,min=1"`
		Page int `form:"page" binding:"required,min=1"`
	}
	engine, registrar := newRouter()
	if err := handler.GET(registrar, "/pages/:id", "GET:/pages/:id", func(_ *gin.Context, req *query, res *response) error {
		if req.Page < 1 || req.ID != 42 {
			t.Error("invalid query reached handler")
		}
		res.ResultName = "valid"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"?page=1", http.StatusOK},
		{"", http.StatusBadRequest},
		{"?page=0", http.StatusBadRequest},
		{"?page=-1", http.StatusBadRequest},
		{"?page=abc", http.StatusBadRequest},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pages/42"+tc.query, nil))
			if w.Code != tc.status || (tc.status == http.StatusBadRequest && w.Body.Len() != 0) {
				t.Fatalf("response = %d %s, want %d", w.Code, w.Body.String(), tc.status)
			}
		})
	}
}

func TestWrapSupportsDirectGinRegistration(t *testing.T) {
	engine, _ := newRouter()
	var inputs []*request
	var outputs []*response
	engine.Any("/direct", handler.Wrap(func(_ *gin.Context, req *request, res *response) error {
		inputs = append(inputs, req)
		outputs = append(outputs, res)
		res.ResultName = req.UserName
		return nil
	}))
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/direct?user_name=query", strings.NewReader(`{"user_name":"body"}`))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(w, req)
		if method == http.MethodPut {
			if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, POST" || w.Body.Len() != 0 {
				t.Fatalf("unsupported method returned %d %s", w.Code, w.Body.String())
			}
			continue
		}
		value := "query"
		if method == http.MethodPost {
			value = "body"
		}
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"result_name":"`+value+`"`) {
			t.Fatalf("%s returned %d %s", method, w.Code, w.Body.String())
		}
	}
	if len(inputs) != 2 || inputs[0] == inputs[1] || outputs[0] == outputs[1] {
		t.Fatal("requests did not receive separate input and output instances")
	}
}

func TestRegisterRejectsNilHandler(t *testing.T) {
	engine, registrar := newRouter()
	var endpoint handler.Handler[request, response]
	if err := handler.GET(registrar, "/nil", "GET:/nil", endpoint); err == nil || !strings.Contains(err.Error(), "GET /nil") {
		t.Fatalf("registration error = %v", err)
	}
	if len(engine.Routes()) != 0 {
		t.Fatal("nil handler added a route")
	}
}
