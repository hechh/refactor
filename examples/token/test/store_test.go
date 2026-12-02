package token_test

import (
	"errors"
	"testing"
	"time"

	"example.com/token/domain"
)

// base 返回测试统一使用的基准时刻，避免依赖真实时钟。
func base() time.Time {
	return time.Date(2026, time.December, 3, 9, 0, 0, 0, time.UTC)
}

// mustStore 创建令牌存储。
func mustStore(t *testing.T) *domain.Store {
	t.Helper()
	return domain.NewStore()
}

// TestIssueAcceptsValidToken 验证合法参数可以签发令牌。
func TestIssueAcceptsValidToken(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
}

// TestIssueRejectsEmptyID 验证空标识被拒绝，且不产生令牌。
func TestIssueRejectsEmptyID(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("", time.Hour, base()); !errors.Is(err, domain.ErrInvalidTokenID) {
		t.Fatalf("Issue(\"\") error = %v, want %v", err, domain.ErrInvalidTokenID)
	}
	if err := store.Verify("", base()); !errors.Is(err, domain.ErrTokenNotFound) {
		t.Fatalf("Verify(\"\") after rejected issue error = %v, want %v", err, domain.ErrTokenNotFound)
	}
}

// TestIssueRejectsNonPositiveTTL 验证零与负有效期被拒绝。
func TestIssueRejectsNonPositiveTTL(t *testing.T) {
	cases := []struct {
		name string
		ttl  time.Duration
	}{
		{name: "零有效期", ttl: 0},
		{name: "负有效期", ttl: -time.Second},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := mustStore(t)
			if err := store.Issue("token-1", testCase.ttl, base()); !errors.Is(err, domain.ErrInvalidTTL) {
				t.Fatalf("Issue(ttl=%v) error = %v, want %v", testCase.ttl, err, domain.ErrInvalidTTL)
			}
			if err := store.Verify("token-1", base()); !errors.Is(err, domain.ErrTokenNotFound) {
				t.Fatalf("Verify() after rejected issue error = %v, want %v", err, domain.ErrTokenNotFound)
			}
		})
	}
}

// TestIssueRejectsDuplicateToken 验证重复标识被拒绝，且不覆盖已有令牌。
func TestIssueRejectsDuplicateToken(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
	if err := store.Verify("token-1", base().Add(time.Minute)); err != nil {
		t.Fatalf("Verify() error = %v, want nil", err)
	}

	if err := store.Issue("token-1", 2*time.Hour, base()); !errors.Is(err, domain.ErrDuplicateToken) {
		t.Fatalf("Issue(duplicate) error = %v, want %v", err, domain.ErrDuplicateToken)
	}
	// 若重复签发覆盖了原记录，新记录应处于未使用状态；返回已使用证明未被覆盖。
	if err := store.Verify("token-1", base().Add(2*time.Minute)); !errors.Is(err, domain.ErrTokenAlreadyUsed) {
		t.Fatalf("Verify() after duplicate issue error = %v, want %v", err, domain.ErrTokenAlreadyUsed)
	}
}
