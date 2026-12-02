package domain

import (
	"errors"
	"time"
)

// ErrInvalidTimeRange 表示时段的结束时间不晚于开始时间。
var ErrInvalidTimeRange = errors.New("时段的结束时间必须晚于开始时间")

// TimeRange 是半开区间 [start, end) 的时段值对象。
// 字段不导出，创建后不能被外部原地修改。
type TimeRange struct {
	start time.Time
	end   time.Time
}

// NewTimeRange 创建时段，拒绝结束时间不晚于开始时间的输入。
func NewTimeRange(start, end time.Time) (TimeRange, error) {
	if !start.Before(end) {
		return TimeRange{}, ErrInvalidTimeRange
	}
	return TimeRange{start: start, end: end}, nil
}

// Start 返回开始时刻（含）。
func (slot TimeRange) Start() time.Time { return slot.start }

// End 返回结束时刻（不含）。
func (slot TimeRange) End() time.Time { return slot.end }

// Overlaps 报告两个半开区间是否有任意长度重叠；首尾相接不算重叠。
func (slot TimeRange) Overlaps(other TimeRange) bool {
	return slot.start.Before(other.end) && other.start.Before(slot.end)
}
