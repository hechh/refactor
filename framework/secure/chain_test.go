package secure

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
)

type chainTestStore struct{ calls int }

func (f *chainTestStore) Resolve(context.Context, string, [32]byte) (Session, error) {
	f.calls++
	return Session{Subject: _TEST_USER, ID: _TEST_SESSION}, nil
}

func TestChainConfig_Reject_SessionCookies(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"[BR-05/AC-19] 已确认会话终止", errors.Join(ErrSessionInvalid, ErrSessionTerminated), 2},
		{"[BR-05/AC-16] 已确认到期", ErrSessionExpired, 2},
		{"[BR-05] 密值不匹配不清理", ErrSessionInvalid, 0},
		{"[BR-05] 存储结果不明不清理", ErrStoreUnavailable, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			cfg := ChainConfig{
				SessionCookie: Cookie{Name: "session", Path: "/"},
				RefreshCookie: Cookie{Name: "refresh", Path: "/refresh"},
				ErrorMapper: func(error) handler.ResponseError {
					return handler.ResponseError{Status: http.StatusUnauthorized, Code: 1202, Message: "denied"}
				},
				Responder: func(c *gin.Context, f handler.ResponseError) { c.Status(f.Status) },
			}
			cfg.reject(ctx, tc.err)
			if got := len(rec.Header().Values("Set-Cookie")); got != tc.want {
				t.Fatalf("清理 Cookie 数量 = %d，期望 %d", got, tc.want)
			}
		})
	}
}

func TestSessionChain(t *testing.T) {
	for _, tc := range []struct {
		name, origin, marker, cookie string
		code, calls                  int
	}{
		{"wrong origin", "null", "wrong", "", 1701, 0},
		{"wrong custom header", "https://local.test", "wrong", "", 1702, 0},
		{"missing session", "https://local.test", "XMLHttpRequest", "", 1201, 0},
		{"valid session", "https://local.test", "XMLHttpRequest", _TEST_SESSION + ".AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", 0, 1},
	} {
		t.Run("[BR-09/AC-10] "+tc.name, func(t *testing.T) {
			store := new(chainTestStore)
			cfg := ChainConfig{Sessions: store, SessionCookie: Cookie{Name: "session", Path: "/"}, Origin: "https://local.test", CSRFHeader: "X-Requested-With", CSRFValue: "XMLHttpRequest",
				ErrorMapper: func(err error) handler.ResponseError {
					code, status := 1201, 401
					switch {
					case errors.Is(err, ErrOrigin):
						code, status = 1701, 403
					case errors.Is(err, ErrCSRFHeader):
						code, status = 1702, 403
					}
					return handler.ResponseError{Status: status, Code: int32(code), Message: "denied"}
				}, Responder: func(c *gin.Context, f handler.ResponseError) { c.Status(f.Status) },
			}
			stage, err := SessionOnly(cfg)
			if err != nil {
				t.Fatal(err)
			}
			engine := gin.New()
			reached := false
			var code int
			engine.Use(func(c *gin.Context) { c.Next(); code = int(handler.FailureCode(c)) })
			engine.POST("/refresh", stage, func(c *gin.Context) {
				identity, ok := IdentityOf(c)
				reached = ok && identity.SessionID == _TEST_SESSION
				c.Status(204)
			})
			req := httptest.NewRequest(http.MethodPost, "/refresh", nil)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("X-Requested-With", tc.marker)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: "session", Value: tc.cookie})
			}
			engine.ServeHTTP(httptest.NewRecorder(), req)
			if reached != (tc.code == 0) || code != tc.code || store.calls != tc.calls {
				t.Fatalf("handler=%v code=%d store calls=%d", reached, code, store.calls)
			}
		})
	}
}
