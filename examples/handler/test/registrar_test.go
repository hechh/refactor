package handler_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/framework/handler"
)

func TestRegisterRejectsConflictingMethodAndPath(t *testing.T) {
	engine, registrar := newRouter()
	g := group(t, registrar, "/resources/:resource_id")
	if err := handler.GET(g, "/details", "GET:/details", noopHandler); err != nil {
		t.Fatal(err)
	}
	if err := handler.GET(g, "/details", "GET:/details:conflict", noopHandler); err == nil || !strings.Contains(err.Error(), "GET /resources/:resource_id/details") {
		t.Fatalf("conflict error = %v, want method and full path", err)
	}
	if err := handler.POST(g, "/details", "POST:/details", noopHandler); err != nil {
		t.Fatalf("different method on same path: %v", err)
	}
	if got := len(engine.Routes()); got != 2 {
		t.Fatalf("registered %d routes, want one per method", got)
	}
}

func TestRegisterAcceptsGinEscapedColonBeforePathParam(t *testing.T) {
	engine, registrar := newRouter()
	g := group(t, registrar, `/reports\:export`)
	called := false
	if err := handler.GET(g, "/:resource_id", "GET:/:resource_id", func(_ *gin.Context, req *request, _ *response) error {
		called = true
		if got := req.ResourceID; got != 11 {
			t.Errorf("resource_id = %d, want 11", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/reports%5C:export/11", nil))
	if w.Code != http.StatusOK || !called {
		t.Fatalf("escaped route returned %d, handler called: %v", w.Code, called)
	}
}

func TestModuleMiddlewareOrderIsolationAndAbort(t *testing.T) {
	engine, _ := newRouter()
	var trace []string
	middleware := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) {
			trace = append(trace, name)
			c.Next()
		}
	}
	engine.Use(middleware("global"))
	registrar := handler.NewRegistrar(engine)
	first := group(t, registrar, "/first", middleware("first"), middleware("second"))
	blocked := group(t, registrar, "/blocked", func(c *gin.Context) {
		trace = append(trace, "blocked")
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"blocked": true})
	})
	endpoint := func(*gin.Context, *request, *response) error {
		trace = append(trace, "endpoint")
		return nil
	}
	for i, g := range []*handler.Registrar{first, blocked} {
		if err := handler.GET(g, "/action", []string{"first.action", "blocked.action"}[i], endpoint); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		path  string
		trace []string
	}{
		{"/first/action", []string{"global", "first", "second", "endpoint"}},
		{"/blocked/action", []string{"global", "blocked"}},
		{"/missing", []string{"global"}},
		{"/first/action/", []string{"global"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			trace = nil
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if !slices.Equal(trace, tc.trace) {
				t.Fatalf("trace = %v, want %v", trace, tc.trace)
			}
			switch tc.path {
			case "/blocked/action":
				if w.Code != http.StatusForbidden || w.Body.String() != `{"blocked":true}` {
					t.Fatalf("abort response was replaced: %d %s", w.Code, w.Body.String())
				}
			case "/missing", "/first/action/":
				if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "error_code") {
					t.Fatalf("unregistered route returned %d %s", w.Code, w.Body.String())
				}
			}
		})
	}
}
