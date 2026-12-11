package bootstrap

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
	"platform-admin/internal/config"
)

type fixtureModule struct {
	name, prefix string
	hits         *int
}

func (m fixtureModule) Name() string { return m.name }
func (m fixtureModule) Register(r handler.Registration) error {
	g := r.Public(m.prefix, func(*gin.Context) { *m.hits++ })
	return r.Raw(g, http.MethodGet, "/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })
}

type lateFixture struct {
	late func() error
}

func (*lateFixture) Name() string { return "late-fixture" }

func (m *lateFixture) Register(r handler.Registration) error {
	group := r.Public("/late")
	m.late = func() error {
		return r.Raw(group, http.MethodGet, "/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	}
	return nil
}

func TestRouter(t *testing.T) {
	t.Setenv("ADMIN_ENV", "test")
	t.Setenv("ADMIN_JWT_KEY", strings.Repeat("k", 32))
	cfg, err := config.Load(context.Background(), "../../assets/local/config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Auth.BcryptCost = 4
	t.Run("[BR-01/AC-01] modules have separate middleware", func(t *testing.T) {
		var a, b int
		app, err := New(cfg, nil, fixtureModule{"a", "/a", &a}, fixtureModule{"b", "/b", &b})
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		app.Handler().ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/b/probe", nil))
		if out.Code != 204 || a != 0 || b != 1 || out.Header().Get("X-Request-ID") == "" {
			t.Fatalf("status=%d a=%d b=%d", out.Code, a, b)
		}
	})
	t.Run("[BR-16/AC-18] duplicate route blocks assembly", func(t *testing.T) {
		var a, b int
		app, err := New(cfg, nil, fixtureModule{"a", "/a", &a}, fixtureModule{"b", "/a", &b})
		if err == nil || app != nil {
			t.Fatal("invalid router returned application")
		}
	})
	t.Run("[BR-16/AC-18] 晚注册失败阻断监听", func(t *testing.T) {
		candidate := *cfg
		candidate.Server.Addr = "127.0.0.1:0"
		module := new(lateFixture)
		app, err := New(&candidate, nil, module)
		if err != nil {
			t.Fatal(err)
		}
		if err := module.late(); err == nil {
			t.Fatal("模块在封存后仍能注册")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err = app.Run(ctx)
		if err == nil || !strings.Contains(err.Error(), "GET /late/probe") || app.server.Addr() != "" {
			t.Fatalf("封存失效后不应监听：addr=%q err=%v", app.server.Addr(), err)
		}
	})
	t.Run("[BR-04/AC-05] anonymous protected request is rejected", func(t *testing.T) {
		app, err := New(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		app.Handler().ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
		if out.Code != 401 || !strings.Contains(out.Body.String(), `"code":1301`) {
			t.Fatalf("status=%d body=%s", out.Code, out.Body)
		}
	})
}
