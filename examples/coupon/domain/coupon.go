package domain

import (
	"errors"
	"time"
)

// ErrInvalidCoupon 表示券的面额配置不合法。
var ErrInvalidCoupon = errors.New("券的面额必须大于零且不超过门槛")

// Coupon 是满减券聚合根，守护面额、有效期与使用状态的不变量。
// 所有状态变更都经由聚合根完成，外部不能直接修改内部字段。
type Coupon struct {
	id        string
	threshold Money
	faceValue Money
	expiresAt time.Time
	used      bool
}

// NewCoupon 创建未使用的满减券，拒绝面额不大于零或超过门槛的配置。
func NewCoupon(id string, threshold, faceValue Money, expiresAt time.Time) (Coupon, error) {
	if faceValue.cents <= 0 || faceValue.cents > threshold.cents {
		return Coupon{}, ErrInvalidCoupon
	}
	return Coupon{
		id:        id,
		threshold: threshold,
		faceValue: faceValue,
		expiresAt: expiresAt,
	}, nil
}

// Used 报告券是否已经核销。
func (coupon Coupon) Used() bool { return coupon.used }
