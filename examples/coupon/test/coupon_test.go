package coupon_test

import (
	"errors"
	"testing"
	"time"

	"example.com/coupon/domain"
)

const (
	// testCurrency 是测试统一使用的币种。
	testCurrency = "CNY"
	// thresholdCents 是券门槛，单位为分，即 100 元。
	thresholdCents int64 = 10_000
)

// expiresAt 返回固定的券到期时刻，避免测试依赖真实时钟。
func expiresAt() time.Time {
	return time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
}

// mustMoney 创建金额值对象，失败时终止测试。
func mustMoney(t *testing.T, cents int64, currency string) domain.Money {
	t.Helper()
	money, err := domain.NewMoney(cents, currency)
	if err != nil {
		t.Fatalf("NewMoney(%d, %q) error = %v, want nil", cents, currency, err)
	}
	return money
}

// TestNewCouponRejectsFaceValueNotPositive 验证面额为零的券不可创建（经由公开入口只能表达“不大于零”），
// 且不产生可用券。
func TestNewCouponRejectsFaceValueNotPositive(t *testing.T) {
	coupon, err := domain.NewCoupon(mustMoney(t, thresholdCents, testCurrency), mustMoney(t, 0, testCurrency), expiresAt())
	if !errors.Is(err, domain.ErrInvalidCoupon) {
		t.Fatalf("NewCoupon(面额为零) error = %v, want %v", err, domain.ErrInvalidCoupon)
	}
	if coupon != (domain.Coupon{}) {
		t.Fatalf("NewCoupon(面额为零) coupon = %+v, want zero Coupon", coupon)
	}
}

// TestNewCouponRejectsFaceValueAboveThreshold 验证面额超过门槛一分即不可创建，且不产生可用券。
func TestNewCouponRejectsFaceValueAboveThreshold(t *testing.T) {
	coupon, err := domain.NewCoupon(mustMoney(t, thresholdCents, testCurrency), mustMoney(t, thresholdCents+1, testCurrency), expiresAt())
	if !errors.Is(err, domain.ErrInvalidCoupon) {
		t.Fatalf("NewCoupon(面额超过门槛) error = %v, want %v", err, domain.ErrInvalidCoupon)
	}
	if coupon != (domain.Coupon{}) {
		t.Fatalf("NewCoupon(面额超过门槛) coupon = %+v, want zero Coupon", coupon)
	}
}

// TestNewCouponRejectsCurrencyMismatch 验证面额币种与门槛币种不一致的券不可创建，且不产生可用券。
func TestNewCouponRejectsCurrencyMismatch(t *testing.T) {
	coupon, err := domain.NewCoupon(mustMoney(t, thresholdCents, testCurrency), mustMoney(t, 500, "USD"), expiresAt())
	if !errors.Is(err, domain.ErrInvalidCoupon) {
		t.Fatalf("NewCoupon(币种不一致) error = %v, want %v", err, domain.ErrInvalidCoupon)
	}
	if coupon != (domain.Coupon{}) {
		t.Fatalf("NewCoupon(币种不一致) coupon = %+v, want zero Coupon", coupon)
	}
}

// TestNewCouponAcceptsFaceValueWithinThreshold 验证面额等于门槛（边界）或小于门槛时可创建，且初始未使用。
func TestNewCouponAcceptsFaceValueWithinThreshold(t *testing.T) {
	cases := []struct {
		name      string
		faceValue int64
	}{
		{name: "面额等于门槛边界", faceValue: thresholdCents},
		{name: "面额小于门槛", faceValue: thresholdCents - 1},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			coupon, err := domain.NewCoupon(mustMoney(t, thresholdCents, testCurrency), mustMoney(t, testCase.faceValue, testCurrency), expiresAt())
			if err != nil {
				t.Fatalf("NewCoupon(%d) error = %v, want nil", testCase.faceValue, err)
			}
			if coupon.Used() {
				t.Fatalf("Used() = true, want false for a newly created coupon")
			}
		})
	}
}
