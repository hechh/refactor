package secure

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"platform-admin/pkg/uerror"
)

const (
	_TEST_USER    = "b2df6ae2-7338-45a9-b235-44e852122a7c"
	_TEST_SESSION = "04634816-b902-4107-ad23-00b063a10157"
)

func TestAccessTokens(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cfg := TokenConfig{
		Issuer: "admin", Audience: "web", KeyID: "v1", Key: strings.Repeat("a", 32),
		AccessTTL: time.Minute, Leeway: 30 * time.Second, Now: func() time.Time { return now },
	}
	tokens, err := NewAccessTokens(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, expires, err := tokens.Issue(_TEST_USER, _TEST_SESSION)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, raw string
		at        time.Time
		want      error
	}{
		{"valid", raw, now, nil},
		{"signed token changed", raw + "x", now, ErrAccessInvalid},
		{"before skew deadline", raw, expires.Add(29 * time.Second), nil},
		{"at skew deadline", raw, expires.Add(30 * time.Second), ErrAccessExpired},
		{"oversized", strings.Repeat("a", 4097), now, ErrAccessInvalid},
	} {
		t.Run("[BR-04/AC-05] "+tc.name, func(t *testing.T) {
			now = tc.at
			claims, err := tokens.Verify(tc.raw)
			if !errors.Is(err, tc.want) {
				t.Fatalf("verify error %v; want %v", err, tc.want)
			}
			var classified *uerror.UError
			if tc.want != nil && (!errors.As(err, &classified) || classified.GetCode() == 0) {
				t.Fatalf("验签拒绝未返回带非零技术码的错误：%T", err)
			}
			if tc.want == nil && (claims.Subject != _TEST_USER || claims.SessionID != _TEST_SESSION ||
				!claims.ExpiresAt.Equal(expires)) {
				t.Fatalf("unexpected claims %+v", claims)
			}
		})
	}
}

func TestRequestSignature(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	const timestamp = "1700000000000"
	const bearer = "example-access-for-local-test"
	key := []byte(strings.Repeat("k", 32))
	for _, tc := range []struct {
		name, target, sentBody string
		expected               error
	}{
		{"signed bytes unchanged", "/test?a=%2B&a=", `{"note":"v"}`, nil},
		{"changed body", "/test?a=%2B&a=", `{"note":"w"}`, ErrSignatureInvalid},
		{"changed query order", "/test?a=&a=%2B", `{"note":"v"}`, ErrSignatureInvalid},
		{"ambiguous encoded slash", "/test%2fother?a=%2B&a=", `{"note":"v"}`, ErrInvalidTarget},
	} {
		t.Run("[BR-07/AC-08] "+tc.name, func(t *testing.T) {
			mac := hmac.New(sha256.New, key)
			bodyHash := sha256.Sum256([]byte(`{"note":"v"}`))
			bearerHash := sha256.Sum256([]byte(bearer))
			lines := []string{"GM-HMAC-V1", "POST", "/test?a=%2B&a=", "application/json",
				hex.EncodeToString(bodyHash[:]), hex.EncodeToString(bearerHash[:]), timestamp, nonce}
			_, _ = mac.Write([]byte(strings.Join(lines, "\n")))
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.sentBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Timestamp", timestamp)
			req.Header.Set("X-Nonce", nonce)
			req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = req
			proof, err := VerifySignature(ctx, key, bearer, 1024)
			if !errors.Is(err, tc.expected) {
				t.Fatalf("signature error %v; want %v", err, tc.expected)
			}
			if tc.expected == nil && (proof.TimestampMillis != 1_700_000_000_000 || proof.Nonce != nonce) {
				t.Fatalf("proof %+v", proof)
			}
		})
	}
}

func TestCookies(t *testing.T) {
	t.Run("[BR-09/AC-10] narrow secure refresh and exact clearance", func(t *testing.T) {
		out := httptest.NewRecorder()
		cfg := Cookie{Name: "__Secure-admin_refresh", Path: "/api/v1/auth/refresh", Secure: true, SameSite: http.SameSiteStrictMode}
		if err := cfg.Set(out, "fixture", time.Minute); err != nil {
			t.Fatal(err)
		}
		cfg.Clear(out)
		cookies := out.Result().Cookies()
		if len(cookies) != 2 || cookies[0].Domain != "" || cookies[0].Path != cfg.Path || !cookies[0].HttpOnly ||
			!cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].MaxAge != 60 ||
			cookies[1].Name != cookies[0].Name || cookies[1].Path != cfg.Path || cookies[1].MaxAge >= 0 {
			t.Fatalf("wrong cookie attributes: %+v", cookies)
		}
		cfg.Name = "__Host-admin_refresh"
		if err := cfg.Set(out, "fixture", time.Minute); err == nil {
			t.Fatal("invalid host-prefix configuration accepted")
		}
	})
	t.Run("[BR-05/AC-06] duplicate cookies are not credentials", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Cookie", "session=one; session=two")
		if _, ok := CookieValue(req, "session"); ok {
			t.Fatal("duplicate cookie accepted")
		}
	})
}
