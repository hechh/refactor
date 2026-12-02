package reservation_test

import (
	"errors"
	"testing"
	"time"

	"example.com/reservation/domain"
)

// base 返回测试统一使用的基准时刻，避免依赖真实时钟。
func base() time.Time {
	return time.Date(2026, time.December, 3, 9, 0, 0, 0, time.UTC)
}

// mustRange 创建时段，失败时终止测试。
func mustRange(t *testing.T, start, end time.Time) domain.TimeRange {
	t.Helper()
	slot, err := domain.NewTimeRange(start, end)
	if err != nil {
		t.Fatalf("NewTimeRange() error = %v, want nil", err)
	}
	return slot
}

// TestNewTimeRangeRejectsNonPositiveSpan 验证结束时间不晚于开始时间时拒绝创建。
func TestNewTimeRangeRejectsNonPositiveSpan(t *testing.T) {
	cases := []struct {
		name  string
		start time.Time
		end   time.Time
	}{
		{name: "结束等于开始", start: base(), end: base()},
		{name: "结束早于开始", start: base(), end: base().Add(-time.Minute)},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := domain.NewTimeRange(testCase.start, testCase.end); !errors.Is(err, domain.ErrInvalidTimeRange) {
				t.Fatalf("NewTimeRange() error = %v, want %v", err, domain.ErrInvalidTimeRange)
			}
		})
	}
}

// TestTimeRangeKeepsBounds 验证时段保留开始与结束时刻。
func TestTimeRangeKeepsBounds(t *testing.T) {
	start := base()
	end := start.Add(time.Hour)
	slot := mustRange(t, start, end)

	if got := slot.Start(); !got.Equal(start) {
		t.Fatalf("Start() = %v, want %v", got, start)
	}
	if got := slot.End(); !got.Equal(end) {
		t.Fatalf("End() = %v, want %v", got, end)
	}
}

// TestTimeRangeOverlaps 验证半开区间重叠判定：分离与首尾相接不重叠，重叠一纳秒与包含算重叠。
func TestTimeRangeOverlaps(t *testing.T) {
	start := base()
	existing := mustRange(t, start, start.Add(time.Hour))

	cases := []struct {
		name  string
		other domain.TimeRange
		want  bool
	}{
		{name: "完全分离", other: mustRange(t, start.Add(2*time.Hour), start.Add(3*time.Hour)), want: false},
		{name: "首尾相接", other: mustRange(t, start.Add(time.Hour), start.Add(2*time.Hour)), want: false},
		{name: "重叠一纳秒", other: mustRange(t, start.Add(time.Hour-time.Nanosecond), start.Add(2*time.Hour)), want: true},
		{name: "完全包含", other: mustRange(t, start.Add(10*time.Minute), start.Add(20*time.Minute)), want: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := existing.Overlaps(testCase.other); got != testCase.want {
				t.Fatalf("Overlaps() = %v, want %v", got, testCase.want)
			}
		})
	}
}
