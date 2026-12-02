package domain

import (
	"errors"
	"strings"
)

// ErrInvalidMoney 表示金额的取值或币种不合法。
var ErrInvalidMoney = errors.New("金额不能为负数，币种不能为空")

// Money 是金额值对象，由最小货币单位整数与币种共同决定。
// 字段不导出，因此创建后不能被外部原地修改。
type Money struct {
	cents    int64
	currency string
}

// NewMoney 创建金额值对象，拒绝负数金额与空白币种。
func NewMoney(cents int64, currency string) (Money, error) {
	if cents < 0 || strings.TrimSpace(currency) == "" {
		return Money{}, ErrInvalidMoney
	}
	return Money{cents: cents, currency: currency}, nil
}

// Cents 返回以最小货币单位表示的金额。
func (money Money) Cents() int64 { return money.cents }

// Currency 返回金额的币种。
func (money Money) Currency() string { return money.currency }
