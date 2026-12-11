package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"platform-admin/framework/secure"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

func TestService(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	store := NewMemoryStore(StoreConfig{Now: clock, IdleTTL: 30 * time.Minute})
	tokens, err := secure.NewAccessTokens(secure.TokenConfig{Issuer: "admin", Audience: "web", KeyID: "test", Key: strings.Repeat("k", 32), AccessTTL: 15 * time.Minute, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(store, tokens, ServiceConfig{RegistrationEnabled: true, UsernamePattern: `^[A-Za-z0-9_]{3,32}$`, PasswordMin: 8, PasswordMax: 72, DisplayNameMax: 64, BcryptCost: 4, IdleTTL: 30 * time.Minute, AbsoluteTTL: 8 * time.Hour, RefreshTTL: 8 * time.Hour, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("[BR-10/AC-11] 注册仅建账号", func(t *testing.T) {
		_, weakPassword := svc.Register(ctx, "User", "short", "")
		var failure *uerror.UError
		if !errors.Is(weakPassword, ErrWeakPassword) || !errors.As(weakPassword, &failure) ||
			failure.GetCode() != int32(pb.ErrorCode_ERROR_CODE_WEAK_PASSWORD) {
			t.Fatalf("注册服务未赋予密码错误码：%v", weakPassword)
		}
		id, err := svc.Register(ctx, " User ", "password123", "")
		if err != nil || id == "" {
			t.Fatalf("register: %v", err)
		}
		user, err := store.GetUser(ctx, id)
		if err != nil || user.GetDisplayName() != "User" || strings.Contains(user.GetPasswordHash(), "password123") {
			t.Fatal("wrong account persistence")
		}
		if len(store.sessions) != 0 {
			t.Fatal("registration created a session")
		}
	})
	t.Run("[BR-06/AC-07] 登录和刷新保持会话与签名密钥", func(t *testing.T) {
		if _, err := svc.Login(ctx, "User", "mismatch"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("login error: %v", err)
		}
		login, err := svc.Login(ctx, "User", "password123")
		if err != nil || login.SessionCookie == "" || login.RefreshCookie == "" || login.SigningKey == "" {
			t.Fatalf("login: %v", err)
		}
		claims, err := tokens.Verify(login.AccessToken)
		if err != nil {
			t.Fatal(err)
		}
		id := secure.Identity{Subject: claims.Subject, SessionID: claims.SessionID}
		oldIdle := store.sessions[id.SessionID].GetIdleExpiresAt()
		// 固定签发时钟，确保同一秒的刷新也返回新的 access token。
		refresh, err := svc.Refresh(ctx, id, login.RefreshCookie)
		if err != nil || refresh.RefreshCookie == login.RefreshCookie || refresh.AccessToken == login.AccessToken || refresh.SigningKey != login.SigningKey {
			t.Fatalf("refresh: %v", err)
		}
		if oldIdle != store.sessions[id.SessionID].GetIdleExpiresAt() {
			t.Fatal("refresh changed idle deadline")
		}
		if _, err := svc.Refresh(ctx, id, login.RefreshCookie); !errors.Is(err, ErrRefreshReused) {
			t.Fatalf("reuse error: %v", err)
		}
	})
}
