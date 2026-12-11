package auth_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"platform-admin/internal/bootstrap"
	"platform-admin/internal/config"
)

const _BASE = "https://admin.test"
const _PATH = "/api/v1/auth/"

type reply struct {
	Code     int    `json:"code"`
	Access   string `json:"access_token"`
	Signing  string `json:"signing_key"`
	Username string `json:"username"`
}

func TestAuthFlow(t *testing.T) {
	t.Setenv("ADMIN_ENV", "test")
	t.Setenv("ADMIN_JWT_KEY", strings.Repeat("f", 32))
	cfg, err := config.Load(context.Background(), "../../../assets/local/config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Auth.BcryptCost = 4
	cfg.Server.PublicOrigin = _BASE
	cfg.Security.Cookies.Secure = true
	cfg.Security.Session.CookieName = "__Host-admin_session"
	cfg.Security.Refresh.CookieName = "__Secure-admin_refresh"
	app, err := bootstrap.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(t *testing.T, method, route, body string, status, code int, decorate func(*http.Request)) (reply, *http.Response) {
		t.Helper()
		req := httptest.NewRequest(method, _PATH+route, strings.NewReader(body))
		jarURL, err := url.Parse(_BASE + _PATH + route)
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range jar.Cookies(jarURL) {
			req.AddCookie(cookie)
		}
		if decorate != nil {
			decorate(req)
		}
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		res := rec.Result()
		t.Cleanup(func() { res.Body.Close() })
		var got reply
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s decode: %v", route, err)
		}
		if res.StatusCode != status || got.Code != code {
			t.Fatalf("%s = HTTP %d code %d, want %d/%d", route, res.StatusCode, got.Code, status, code)
		}
		if res.Header.Get("X-Request-ID") == "" || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("request metadata missing")
		}
		jar.SetCookies(jarURL, res.Cookies())
		return got, res
	}
	const identity = `{"username":"Demo_User","password":"fixture-pass-wd"}`
	t.Run("[BR-10/AC-11] 注册和登录", func(t *testing.T) {
		_, registration := call(t, http.MethodPost, "register", identity, 200, 0, nil)
		if len(registration.Cookies()) != 0 {
			t.Fatal("registration returned credential cookies")
		}
	})
	login, res := call(t, http.MethodPost, "login", identity, 200, 0, nil)
	session, refreshCookie := assertCredentialCookies(t, res, false)
	originalRefresh := refreshCookie.Value
	meURL, err := url.Parse(_BASE + _PATH + "me")
	if err != nil {
		t.Fatal(err)
	}
	if cookies := jar.Cookies(meURL); len(cookies) != 1 || cookies[0].Name != session.Name {
		t.Fatal("refresh Cookie escaped its endpoint Path")
	}
	t.Run("[BR-04/AC-05] 签名准入与重放", func(t *testing.T) {
		call(t, http.MethodGet, "me", "", 401, 1301, nil)
		goal := signedGet(t, login, 1)
		got, _ := call(t, http.MethodGet, "me", "", 200, 0, goal)
		if got.Username != "Demo_User" {
			t.Fatal("wrong current user")
		}
		call(t, http.MethodGet, "me", "", 409, 1505, goal)
	})
	t.Run("[BR-06/AC-07] 刷新轮换及重放后撤销", func(t *testing.T) {
		call(t, http.MethodPost, "refresh", "", 403, 1701, nil)
		call(t, http.MethodPost, "refresh", "", 403, 1702, func(r *http.Request) { r.Header.Set("Origin", _BASE) })
		refresh, response := call(t, http.MethodPost, "refresh", "", 200, 0, sameOrigin)
		if refresh.Access == "" || refresh.Access == login.Access || refresh.Signing != login.Signing ||
			len(response.Cookies()) != 1 || response.Cookies()[0].Value == originalRefresh {
			t.Fatal("rotation did not issue distinct refresh credential")
		}
		call(t, http.MethodGet, "me", "", 200, 0, signedGet(t, refresh, 2))
		_, replay := call(t, http.MethodPost, "refresh", "", 401, 1404, func(r *http.Request) {
			sameOrigin(r)
			currentSession, err := r.Cookie("__Host-admin_session")
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Del("Cookie")
			r.AddCookie(currentSession)
			r.AddCookie(&http.Cookie{Name: "__Secure-admin_refresh", Value: originalRefresh})
		})
		if len(replay.Cookies()) != 2 || replay.Cookies()[0].MaxAge >= 0 || replay.Cookies()[1].MaxAge >= 0 {
			t.Fatal("replay failed to clear both cookies")
		}
		call(t, http.MethodGet, "me", "", 401, 1201, signedGet(t, refresh, 3))
	})
}

func sameOrigin(r *http.Request) {
	r.Header.Set("Origin", _BASE)
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
}

func signedGet(t *testing.T, credentials reply, index int) func(*http.Request) {
	t.Helper()
	key, err := base64.RawURLEncoding.DecodeString(credentials.Signing)
	if err != nil || len(key) != 32 {
		t.Fatal("invalid signing key fixture")
	}
	return func(r *http.Request) {
		timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
		nonce := fmt.Sprintf("%032x", index)
		empty := sha256.Sum256(nil)
		token := sha256.Sum256([]byte(credentials.Access))
		mac := hmac.New(sha256.New, key)
		_, _ = io.WriteString(mac, strings.Join([]string{"GM-HMAC-V1", r.Method, r.RequestURI, "", hex.EncodeToString(empty[:]), hex.EncodeToString(token[:]), timestamp, nonce}, "\n"))
		r.Header.Set("Authorization", "Bearer "+credentials.Access)
		r.Header.Set("X-Timestamp", timestamp)
		r.Header.Set("X-Nonce", nonce)
		r.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	}
}
