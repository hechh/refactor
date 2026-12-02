package coupon_test

import (
	"errors"
	"testing"

	"example.com/coupon/domain"
)

// TestNewMoneyRejectsInvalidInput 验证金额构造拒绝负数金额与空白币种。
func TestNewMoneyRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name     string
		cents    int64
		currency string
	}{
		{name: "负一分金额", cents: -1, currency: "CNY"},
		{name: "空币种", cents: 0, currency: ""},
		{name: "仅空白币种", cents: 100, currency: "  "},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := domain.NewMoney(testCase.cents, testCase.currency); !errors.Is(err, domain.ErrInvalidMoney) {
				t.Fatalf("NewMoney(%d, %q) error = %v, want %v", testCase.cents, testCase.currency, err, domain.ErrInvalidMoney)
			}
		})
	}
}

// TestNewMoneyKeepsCentsAndCurrency 验证金额构造保留最小货币单位与币种；
// 币种在存储前去除首尾空白并统一大写，零金额属于合法边界。
func TestNewMoneyKeepsCentsAndCurrency(t *testing.T) {
	cases := []struct {
		name         string
		cents        int64
		currency     string
		wantCurrency string
	}{
		{name: "零金额边界", cents: 0, currency: "CNY", wantCurrency: "CNY"},
		{name: "一分金额", cents: 1, currency: "CNY", wantCurrency: "CNY"},
		{name: "其他币种大额", cents: 999_999_999, currency: "USD", wantCurrency: "USD"},
		{name: "前后空格币种", cents: 100, currency: " CNY ", wantCurrency: "CNY"},
		{name: "小写币种统一大写", cents: 100, currency: "cny", wantCurrency: "CNY"},
		{name: "前后空格且小写币种", cents: 100, currency: " cny ", wantCurrency: "CNY"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			money, err := domain.NewMoney(testCase.cents, testCase.currency)
			if err != nil {
				t.Fatalf("NewMoney(%d, %q) error = %v, want nil", testCase.cents, testCase.currency, err)
			}
			if got := money.Cents(); got != testCase.cents {
				t.Fatalf("Cents() = %d, want %d", got, testCase.cents)
			}
			if got := money.Currency(); got != testCase.wantCurrency {
				t.Fatalf("Currency() = %q, want %q", got, testCase.wantCurrency)
			}
		})
	}
}
