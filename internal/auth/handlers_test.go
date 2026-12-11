package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
	"platform-admin/framework/secure"
)

func TestModuleRoutes(t *testing.T) {
	t.Run("[BR-10/AC-11] 注册不写 Cookie 而登录写两个", func(t *testing.T) {
		store := NewMemoryStore(StoreConfig{IdleTTL: 30 * time.Minute})
		tokens, err := secure.NewAccessTokens(secure.TokenConfig{Issuer: "admin", Audience: "web", KeyID: "v1", Key: strings.Repeat("x", 32), AccessTTL: 15 * time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		svc, err := NewService(store, tokens, ServiceConfig{RegistrationEnabled: true, UsernamePattern: `^[A-Za-z0-9_]{3,32}$`, PasswordMin: 8, PasswordMax: 72, DisplayNameMax: 64, BcryptCost: 4, IdleTTL: 30 * time.Minute, AbsoluteTTL: 8 * time.Hour, RefreshTTL: 8 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		engine := gin.New()
		pass := func(*gin.Context) bool { return true }
		nop := func(*gin.Context) {}
		r := handler.NewRegistrar(engine, handler.Config{SessionOnly: []gin.HandlerFunc{nop}, Protected: []gin.HandlerFunc{nop}, SessionGate: pass, ProtectedGate: pass,
			ErrorMapper: func(error) handler.ResponseError {
				return handler.ResponseError{Status: 400, Code: 1001, Message: "bad request"}
			}, Responder: func(c *gin.Context, f handler.ResponseError) { c.Status(f.Status) }})
		mod := NewModule(svc, secure.Cookie{Name: "session", Path: "/", SameSite: http.SameSiteLaxMode}, secure.Cookie{Name: "refresh", Path: "/api/v1/auth/refresh", SameSite: http.SameSiteStrictMode})
		if err := mod.Register(r.Registration); err != nil {
			t.Fatal(err)
		}
		if err := r.Seal(); err != nil {
			t.Fatal(err)
		}
		if len(engine.Routes()) != 5 {
			t.Fatalf("routes = %d", len(engine.Routes()))
		}
		for _, name := range []string{"register", "login"} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/"+name, strings.NewReader(`{"username":"Example","password":"password123"}`))
			req.Header.Set("Content-Type", "application/json")
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			if out.Code != 200 || !strings.Contains(out.Body.String(), `"code":0`) {
				t.Fatalf("%s status %d: %s", name, out.Code, out.Body)
			}
			cookies := out.Result().Cookies()
			if name == "register" && len(cookies) != 0 {
				t.Fatal("registered account received cookies")
			}
			if name == "login" {
				if len(cookies) != 2 || !cookies[1].HttpOnly || cookies[1].Path != "/api/v1/auth/refresh" || !strings.Contains(out.Body.String(), `"expires_in":"`) {
					t.Fatal("login response missing cookie or protobuf expiry")
				}
				if strings.Contains(out.Body.String(), cookies[1].Value) {
					t.Fatal("refresh credential leaked in body")
				}
			}
		}
	})
}
