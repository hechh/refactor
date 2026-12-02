package token_test

import (
	"errors"
	"testing"
	"time"

	"example.com/token/domain"
)

// TestVerifyAcceptsValidToken 验证有效期内的首次校验成功，并标记为已使用。
func TestVerifyAcceptsValidToken(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
	if err := store.Verify("token-1", base().Add(time.Minute)); err != nil {
		t.Fatalf("Verify() error = %v, want nil", err)
	}
	if err := store.Verify("token-1", base().Add(time.Minute)); !errors.Is(err, domain.ErrTokenAlreadyUsed) {
		t.Fatalf("Verify() after success error = %v, want %v", err, domain.ErrTokenAlreadyUsed)
	}
}

// TestVerifyAcceptsOneNanosecondBeforeExpiry 验证到期前一纳秒仍可校验（半开区间）。
func TestVerifyAcceptsOneNanosecondBeforeExpiry(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
	expiresAt := base().Add(time.Hour)
	if err := store.Verify("token-1", expiresAt.Add(-time.Nanosecond)); err != nil {
		t.Fatalf("Verify(到期前一纳秒) error = %v, want nil", err)
	}
}

// TestVerifyRejectsExpiredTokenAndKeepsUnused 验证到期时刻拒绝，且拒绝不消耗令牌。
func TestVerifyRejectsExpiredTokenAndKeepsUnused(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
	expiresAt := base().Add(time.Hour)

	if err := store.Verify("token-1", expiresAt); !errors.Is(err, domain.ErrTokenExpired) {
		t.Fatalf("Verify(到期时刻) error = %v, want %v", err, domain.ErrTokenExpired)
	}
	if err := store.Verify("token-1", expiresAt.Add(time.Second)); !errors.Is(err, domain.ErrTokenExpired) {
		t.Fatalf("Verify(到期之后) error = %v, want %v", err, domain.ErrTokenExpired)
	}
	// 若过期拒绝错误地消耗了令牌，这里会返回已使用；成功即证明拒绝未改状态。
	if err := store.Verify("token-1", base().Add(time.Minute)); err != nil {
		t.Fatalf("Verify(过期拒绝后) error = %v, want nil", err)
	}
}

// TestVerifyRejectsUnknownToken 验证不存在的令牌被拒绝，且拒绝不创建记录。
func TestVerifyRejectsUnknownToken(t *testing.T) {
	store := mustStore(t)
	if err := store.Verify("missing", base()); !errors.Is(err, domain.ErrTokenNotFound) {
		t.Fatalf("Verify(missing) error = %v, want %v", err, domain.ErrTokenNotFound)
	}
	if err := store.Issue("missing", time.Hour, base()); err != nil {
		t.Fatalf("Issue(missing) after rejected verify error = %v, want nil", err)
	}
}

// TestVerifyRejectsSecondUse 验证同一令牌只能校验一次。
func TestVerifyRejectsSecondUse(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
	if err := store.Verify("token-1", base().Add(time.Minute)); err != nil {
		t.Fatalf("首次 Verify() error = %v, want nil", err)
	}
	if err := store.Verify("token-1", base().Add(time.Minute)); !errors.Is(err, domain.ErrTokenAlreadyUsed) {
		t.Fatalf("重复 Verify() error = %v, want %v", err, domain.ErrTokenAlreadyUsed)
	}
}
