package domain

import (
	"errors"
	"time"
)

var (
	// ErrInvalidSchedule 表示会议室标识不合法。
	ErrInvalidSchedule = errors.New("会议室标识不能为空")
	// ErrPastBooking 表示预订时段已经开始或已经过去。
	ErrPastBooking = errors.New("只能预订尚未开始的时段")
	// ErrDuplicateBookingID 表示预订标识已经存在。
	ErrDuplicateBookingID = errors.New("预订标识已存在")
	// ErrSlotOverlap 表示时段与已有有效预订重叠。
	ErrSlotOverlap = errors.New("时段与已有有效预订重叠")
	// ErrBookingNotFound 表示要操作的预订不存在。
	ErrBookingNotFound = errors.New("预订不存在")
	// ErrBookingAlreadyCancelled 表示预订已经取消，不能重复取消。
	ErrBookingAlreadyCancelled = errors.New("预订已取消，不能重复取消")
	// ErrCancellationWindowClosed 表示距开始不足取消窗口，不能取消。
	ErrCancellationWindowClosed = errors.New("距开始不足 2 小时，取消窗口已关闭")
)

// cancellationWindow 是开始前允许取消的最小时长。
const cancellationWindow = 2 * time.Hour

// BookingStatus 表示预订的生命周期状态。
type BookingStatus string

const (
	// Active 表示预订有效占用时段。
	Active BookingStatus = "active"
	// Cancelled 表示预订已取消，不再占用时段。
	Cancelled BookingStatus = "cancelled"
)

// booking 是聚合内部的预订记录。
type booking struct {
	slot   TimeRange
	status BookingStatus
}

// Schedule 是会议室预订聚合根，守护时段不重叠与取消窗口的不变量。
// 所有状态变更都经由聚合根完成，外部不能直接修改内部记录。
type Schedule struct {
	roomID   string
	bookings map[string]booking
}

// NewSchedule 创建空日程，拒绝空会议室标识。
func NewSchedule(roomID string) (*Schedule, error) {
	if roomID == "" {
		return nil, ErrInvalidSchedule
	}
	return &Schedule{roomID: roomID, bookings: map[string]booking{}}, nil
}

// Book 预订时段：按顺序拒绝已过去的时段、重复的预订标识与和有效预订重叠的时段。
func (schedule *Schedule) Book(id string, slot TimeRange, now time.Time) error {
	if !now.Before(slot.Start()) {
		return ErrPastBooking
	}
	if _, exists := schedule.bookings[id]; exists {
		return ErrDuplicateBookingID
	}
	for _, existing := range schedule.bookings {
		if existing.status == Active && existing.slot.Overlaps(slot) {
			return ErrSlotOverlap
		}
	}

	schedule.bookings[id] = booking{slot: slot, status: Active}
	return nil
}

// Cancel 取消预订：按顺序拒绝不存在的预订、已取消的预订与已进入取消窗口的预订。
func (schedule *Schedule) Cancel(id string, now time.Time) error {
	current, exists := schedule.bookings[id]
	if !exists {
		return ErrBookingNotFound
	}
	if current.status == Cancelled {
		return ErrBookingAlreadyCancelled
	}
	if now.After(current.slot.Start().Add(-cancellationWindow)) {
		return ErrCancellationWindowClosed
	}

	current.status = Cancelled
	schedule.bookings[id] = current
	return nil
}

// Status 返回预订状态与是否存在。
func (schedule *Schedule) Status(id string) (BookingStatus, bool) {
	current, exists := schedule.bookings[id]
	if !exists {
		return "", false
	}
	return current.status, true
}
