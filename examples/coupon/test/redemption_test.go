package coupon_test

import (
	"errors"
	"testing"
	"time"

	"example.com/coupon/domain"
)

const (
	// faceValueCents 是测试统一使用的券面额，单位为分，即 20 元。
	faceValueCents int64 = 2_000
	// otherCurrency 是与券币种不一致的订单币种。
	otherCurrency = "USD"
)

// beforeExpiry 返回到期时刻前 1 秒，用于表达“到期前”的核销时点。
func beforeExpiry() time.Time {
	return expiresAt().Add(-time.Second)
}

// mustCoupon 创建指定面额的未使用券，失败时终止测试。
func mustCoupon(t *testing.T, cents int64) domain.Coupon {
	t.Helper()
	coupon, err := domain.NewCoupon(
		mustMoney(t, thresholdCents, testCurrency),
		mustMoney(t, cents, testCurrency),
		expiresAt(),
	)
	if err != nil {
		t.Fatalf("NewCoupon(面额 %d) error = %v, want nil", cents, err)
	}
	return coupon
}

// TestRedeemReturnsDiscountAndPayable 验证达到门槛的券核销成功：
// 优惠金额等于券面额、应付金额等于订单金额减面额，且券变为已使用。
func TestRedeemReturnsDiscountAndPayable(t *testing.T) {
	cases := []struct {
		name          string
		faceValue     int64
		orderCents    int64
		orderCurrency string
		wantDiscount  int64
		wantPayable   int64
	}{
		{
			name:          "订单金额高于门槛",
			faceValue:     faceValueCents,
			orderCents:    thresholdCents + 500,
			orderCurrency: testCurrency,
			wantDiscount:  faceValueCents,
			wantPayable:   thresholdCents + 500 - faceValueCents,
		},
		{
			name:          "订单金额恰好等于门槛",
			faceValue:     faceValueCents,
			orderCents:    thresholdCents,
			orderCurrency: testCurrency,
			wantDiscount:  faceValueCents,
			wantPayable:   thresholdCents - faceValueCents,
		},
		{
			name:          "面额等于门槛且订单金额等于门槛时应付为零",
			faceValue:     thresholdCents,
			orderCents:    thresholdCents,
			orderCurrency: testCurrency,
			wantDiscount:  thresholdCents,
			wantPayable:   0,
		},
		{
			name:          "订单币种前后空格视为同币种",
			faceValue:     faceValueCents,
			orderCents:    thresholdCents,
			orderCurrency: " " + testCurrency + " ",
			wantDiscount:  faceValueCents,
			wantPayable:   thresholdCents - faceValueCents,
		},
		{
			name:          "订单币种小写视为同币种",
			faceValue:     faceValueCents,
			orderCents:    thresholdCents,
			orderCurrency: "cny",
			wantDiscount:  faceValueCents,
			wantPayable:   thresholdCents - faceValueCents,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			coupon := mustCoupon(t, testCase.faceValue)
			result, err := coupon.Redeem(mustMoney(t, testCase.orderCents, testCase.orderCurrency), beforeExpiry())
			if err != nil {
				t.Fatalf("Redeem(%d, %q) error = %v, want nil", testCase.orderCents, testCase.orderCurrency, err)
			}
			if got := result.Discount.Cents(); got != testCase.wantDiscount {
				t.Fatalf("Discount.Cents() = %d, want %d", got, testCase.wantDiscount)
			}
			if got := result.Discount.Currency(); got != testCurrency {
				t.Fatalf("Discount.Currency() = %q, want %q", got, testCurrency)
			}
			if got := result.Payable.Cents(); got != testCase.wantPayable {
				t.Fatalf("Payable.Cents() = %d, want %d", got, testCase.wantPayable)
			}
			if got := result.Payable.Currency(); got != testCurrency {
				t.Fatalf("Payable.Currency() = %q, want %q", got, testCurrency)
			}
			if !coupon.Used() {
				t.Fatalf("核销成功后 Used() = false, want true")
			}
		})
	}
}

// TestRedeemAcceptsOneNanosecondBeforeExpiry 验证有效期是半开区间：
// 到期前一纳秒仍允许核销。
func TestRedeemAcceptsOneNanosecondBeforeExpiry(t *testing.T) {
	coupon := mustCoupon(t, faceValueCents)
	if _, err := coupon.Redeem(mustMoney(t, thresholdCents, testCurrency), expiresAt().Add(-time.Nanosecond)); err != nil {
		t.Fatalf("Redeem(到期前一纳秒) error = %v, want nil", err)
	}
	if !coupon.Used() {
		t.Fatalf("核销成功后 Used() = false, want true")
	}
}

// TestRedeemRejectsOrderBelowThreshold 验证订单金额低于门槛时拒绝核销，
// 不返回核销结果且券保持未使用。
func TestRedeemRejectsOrderBelowThreshold(t *testing.T) {
	cases := []struct {
		name       string
		orderCents int64
	}{
		{name: "零金额", orderCents: 0},
		{name: "低于门槛一分", orderCents: thresholdCents - 1},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			coupon := mustCoupon(t, faceValueCents)
			result, err := coupon.Redeem(mustMoney(t, testCase.orderCents, testCurrency), beforeExpiry())
			if !errors.Is(err, domain.ErrOrderBelowThreshold) {
				t.Fatalf("Redeem(%d) error = %v, want %v", testCase.orderCents, err, domain.ErrOrderBelowThreshold)
			}
			if result != (domain.Redeemed{}) {
				t.Fatalf("Redeem(%d) result = %+v, want zero Redeemed", testCase.orderCents, result)
			}
			if coupon.Used() {
				t.Fatalf("拒绝核销后 Used() = true, want false")
			}
		})
	}
}

// TestRedeemRejectsExpiredCoupon 验证当前时间等于或晚于到期时刻时拒绝核销，
// 不返回核销结果且券保持未使用。
func TestRedeemRejectsExpiredCoupon(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
	}{
		{name: "恰好到达到期时刻", now: expiresAt()},
		{name: "到期时刻之后", now: expiresAt().Add(time.Second)},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			coupon := mustCoupon(t, faceValueCents)
			result, err := coupon.Redeem(mustMoney(t, thresholdCents, testCurrency), testCase.now)
			if !errors.Is(err, domain.ErrCouponExpired) {
				t.Fatalf("Redeem(now = %v) error = %v, want %v", testCase.now, err, domain.ErrCouponExpired)
			}
			if result != (domain.Redeemed{}) {
				t.Fatalf("Redeem(now = %v) result = %+v, want zero Redeemed", testCase.now, result)
			}
			if coupon.Used() {
				t.Fatalf("拒绝核销后 Used() = true, want false")
			}
		})
	}
}

// TestRedeemRejectsCurrencyMismatch 验证订单币种与券币种不一致时拒绝核销，
// 不返回核销结果且券保持未使用。
func TestRedeemRejectsCurrencyMismatch(t *testing.T) {
	coupon := mustCoupon(t, faceValueCents)
	result, err := coupon.Redeem(mustMoney(t, thresholdCents, otherCurrency), beforeExpiry())
	if !errors.Is(err, domain.ErrCurrencyMismatch) {
		t.Fatalf("Redeem(币种 %q) error = %v, want %v", otherCurrency, err, domain.ErrCurrencyMismatch)
	}
	if result != (domain.Redeemed{}) {
		t.Fatalf("Redeem(币种 %q) result = %+v, want zero Redeemed", otherCurrency, result)
	}
	if coupon.Used() {
		t.Fatalf("拒绝核销后 Used() = true, want false")
	}
}

// TestRedeemRejectsSecondUse 验证已核销的券再次核销返回重复使用错误，
// 不返回核销结果且券保持已使用。
func TestRedeemRejectsSecondUse(t *testing.T) {
	coupon := mustCoupon(t, faceValueCents)
	order := mustMoney(t, thresholdCents, testCurrency)
	if _, err := coupon.Redeem(order, beforeExpiry()); err != nil {
		t.Fatalf("首次核销 error = %v, want nil", err)
	}

	result, err := coupon.Redeem(order, beforeExpiry())
	if !errors.Is(err, domain.ErrCouponAlreadyUsed) {
		t.Fatalf("重复核销 error = %v, want %v", err, domain.ErrCouponAlreadyUsed)
	}
	if result != (domain.Redeemed{}) {
		t.Fatalf("重复核销 result = %+v, want zero Redeemed", result)
	}
	if !coupon.Used() {
		t.Fatalf("重复核销后 Used() = false, want true")
	}
}

// TestRedeemChecksRejectionReasonsInSpecifiedOrder 验证多个拒绝条件同时成立时，
// 按「已使用 → 过期 → 币种 → 门槛」的规格顺序返回第一个错误。
func TestRedeemChecksRejectionReasonsInSpecifiedOrder(t *testing.T) {
	t.Run("已使用优先于过期与币种不一致", func(t *testing.T) {
		coupon := mustCoupon(t, faceValueCents)
		if _, err := coupon.Redeem(mustMoney(t, thresholdCents, testCurrency), beforeExpiry()); err != nil {
			t.Fatalf("首次核销 error = %v, want nil", err)
		}

		_, err := coupon.Redeem(mustMoney(t, thresholdCents, otherCurrency), expiresAt().Add(time.Second))
		if !errors.Is(err, domain.ErrCouponAlreadyUsed) {
			t.Fatalf("重复核销 error = %v, want %v", err, domain.ErrCouponAlreadyUsed)
		}
		if !coupon.Used() {
			t.Fatalf("重复核销后 Used() = false, want true")
		}
	})

	t.Run("过期优先于币种不一致与门槛不足", func(t *testing.T) {
		coupon := mustCoupon(t, faceValueCents)
		_, err := coupon.Redeem(mustMoney(t, 0, otherCurrency), expiresAt())
		if !errors.Is(err, domain.ErrCouponExpired) {
			t.Fatalf("到期且币种不一致、金额不足时 error = %v, want %v", err, domain.ErrCouponExpired)
		}
		if coupon.Used() {
			t.Fatalf("拒绝核销后 Used() = true, want false")
		}
	})

	t.Run("币种不一致优先于门槛不足", func(t *testing.T) {
		coupon := mustCoupon(t, faceValueCents)
		_, err := coupon.Redeem(mustMoney(t, 0, otherCurrency), beforeExpiry())
		if !errors.Is(err, domain.ErrCurrencyMismatch) {
			t.Fatalf("币种不一致且金额不足时 error = %v, want %v", err, domain.ErrCurrencyMismatch)
		}
		if coupon.Used() {
			t.Fatalf("拒绝核销后 Used() = true, want false")
		}
	})
}
