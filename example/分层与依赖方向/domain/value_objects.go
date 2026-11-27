package domain

import (
	"errors"
	"strings"
)

var (
	ErrInvalidOrderID    = errors.New("订单编号不能为空")
	ErrInvalidCustomerID = errors.New("客户编号不能为空")
	ErrInvalidMoney      = errors.New("金额不能为负数，币种不能为空")
	ErrCurrencyMismatch  = errors.New("币种不一致，金额不能比较")
)

// OrderID 是订单标识值对象，相同文本表示同一个订单身份。
type OrderID struct {
	value string
}

// NewOrderID 保证系统中不会出现空订单编号。
func NewOrderID(value string) (OrderID, error) {
	if strings.TrimSpace(value) == "" {
		return OrderID{}, ErrInvalidOrderID
	}
	return OrderID{value: value}, nil
}

func (id OrderID) String() string { return id.value }

// CustomerID 是客户标识值对象，也是订单引用客户聚合的唯一方式。
type CustomerID struct {
	value string
}

// NewCustomerID 保证系统中不会出现空客户编号。
func NewCustomerID(value string) (CustomerID, error) {
	if strings.TrimSpace(value) == "" {
		return CustomerID{}, ErrInvalidCustomerID
	}
	return CustomerID{value: value}, nil
}

func (id CustomerID) String() string { return id.value }

// Money 封装金额的值语义；金额由最小货币单位和币种共同决定。
// 字段不导出，因此创建后不能被外部原地修改。
type Money struct {
	cents    int64
	currency string
}

// NewMoney 创建金额值对象。
func NewMoney(cents int64, currency string) (Money, error) {
	if cents < 0 || strings.TrimSpace(currency) == "" {
		return Money{}, ErrInvalidMoney
	}
	return Money{cents: cents, currency: currency}, nil
}

func (money Money) Cents() int64     { return money.cents }
func (money Money) Currency() string { return money.currency }

// LessThanOrEqual 比较两个同币种金额，不允许隐式汇率换算。
func (money Money) LessThanOrEqual(other Money) (bool, error) {
	if money.currency != other.currency {
		return false, ErrCurrencyMismatch
	}
	return money.cents <= other.cents, nil
}
