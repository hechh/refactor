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

// TestIssueRejectsEmptyID 验证空标识被拒绝。
func TestIssueRejectsEmptyID(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("", time.Hour, base()); !errors.Is(err, domain.ErrInvalidTokenID) {
		t.Fatalf("Issue(\"\") error = %v, want %v", err, domain.ErrInvalidTokenID)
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
		})
	}
}

// TestIssueRejectsDuplicateToken 验证重复标识被拒绝。
func TestIssueRejectsDuplicateToken(t *testing.T) {
	store := mustStore(t)
	if err := store.Issue("token-1", time.Hour, base()); err != nil {
		t.Fatalf("Issue() error = %v, want nil", err)
	}
	if err := store.Issue("token-1", time.Hour, base()); !errors.Is(err, domain.ErrDuplicateToken) {
		t.Fatalf("Issue(duplicate) error = %v, want %v", err, domain.ErrDuplicateToken)
	}
}
