package domain

import (
	"errors"
	"time"
)

// ErrInvalidCoupon 表示券的面额配置不合法。
var ErrInvalidCoupon = errors.New("券的面额必须大于零、不超过门槛且与门槛同币种")

// ErrCouponExpired 表示核销时券已到达或超过到期时刻。
var ErrCouponExpired = errors.New("券已过期")

// ErrCouponAlreadyUsed 表示券已经核销，不能再次使用。
var ErrCouponAlreadyUsed = errors.New("券已使用，不能重复核销")

// ErrCurrencyMismatch 表示订单金额币种与券币种不一致。
var ErrCurrencyMismatch = errors.New("订单金额币种与券币种不一致")

// ErrOrderBelowThreshold 表示订单金额未达到券门槛。
var ErrOrderBelowThreshold = errors.New("订单金额低于券门槛")

// Coupon 是满减券聚合根，守护面额、有效期与使用状态的不变量。
// 所有状态变更都经由聚合根完成，外部不能直接修改内部字段。
type Coupon struct {
	threshold Money
	faceValue Money
	expiresAt time.Time
	used      bool
}

// NewCoupon 创建未使用的满减券，拒绝面额不大于零、超过门槛或与门槛币种不一致的配置。
func NewCoupon(threshold, faceValue Money, expiresAt time.Time) (Coupon, error) {
	if faceValue.cents <= 0 || faceValue.cents > threshold.cents || faceValue.currency != threshold.currency {
		return Coupon{}, ErrInvalidCoupon
	}
	return Coupon{
		threshold: threshold,
		faceValue: faceValue,
		expiresAt: expiresAt,
	}, nil
}

// Used 报告券是否已经核销。
func (coupon Coupon) Used() bool { return coupon.used }

// Redeemed 是核销成功的结果，优惠金额与应付金额都以券币种计价。
type Redeemed struct {
	Discount Money
	Payable  Money
}

// Redeem 按「已使用、过期、币种、门槛」的顺序裁决核销：
// 已使用的券返回 ErrCouponAlreadyUsed；当前时间到达或超过到期时刻返回 ErrCouponExpired；
// 订单金额币种与券币种不一致返回 ErrCurrencyMismatch；订单金额低于门槛返回 ErrOrderBelowThreshold。
// 任一拒绝都返回零值核销结果且不改变券状态；允许时把券标记为已使用，
// 返回的优惠金额等于券面额，应付金额等于订单金额减券面额。
func (coupon *Coupon) Redeem(orderAmount Money, now time.Time) (Redeemed, error) {
	if coupon.used {
		return Redeemed{}, ErrCouponAlreadyUsed
	}
	if !now.Before(coupon.expiresAt) {
		return Redeemed{}, ErrCouponExpired
	}
	if orderAmount.currency != coupon.threshold.currency {
		return Redeemed{}, ErrCurrencyMismatch
	}
	if orderAmount.cents < coupon.threshold.cents {
		return Redeemed{}, ErrOrderBelowThreshold
	}

	coupon.used = true
	return Redeemed{
		Discount: coupon.faceValue,
		Payable: Money{
			cents:    orderAmount.cents - coupon.faceValue.cents,
			currency: coupon.threshold.currency,
		},
	}, nil
}
