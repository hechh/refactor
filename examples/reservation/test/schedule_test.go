package reservation_test

import (
	"errors"
	"testing"
	"time"

	"example.com/reservation/domain"
)

// mustSchedule 创建会议室日程，失败时终止测试。
func mustSchedule(t *testing.T, roomID string) *domain.Schedule {
	t.Helper()
	schedule, err := domain.NewSchedule(roomID)
	if err != nil {
		t.Fatalf("NewSchedule(%q) error = %v, want nil", roomID, err)
	}
	return schedule
}

// TestNewScheduleRejectsEmptyRoomID 验证空会议室标识不能创建日程。
func TestNewScheduleRejectsEmptyRoomID(t *testing.T) {
	if _, err := domain.NewSchedule(""); !errors.Is(err, domain.ErrInvalidSchedule) {
		t.Fatalf("NewSchedule(\"\") error = %v, want %v", err, domain.ErrInvalidSchedule)
	}
}

// TestBookAcceptsFutureSlot 验证未来时段预订成功且状态为有效。
func TestBookAcceptsFutureSlot(t *testing.T) {
	schedule := mustSchedule(t, "room-1")
	slot := mustRange(t, base().Add(time.Hour), base().Add(2*time.Hour))

	if err := schedule.Book("booking-1", slot, base()); err != nil {
		t.Fatalf("Book() error = %v, want nil", err)
	}
	status, ok := schedule.Status("booking-1")
	if !ok {
		t.Fatalf("Status() ok = false, want true")
	}
	if status != domain.Active {
		t.Fatalf("Status() = %q, want %q", status, domain.Active)
	}
}

// TestBookRejectsPastSlot 验证开始时刻不晚于当前时间的时段不能预订。
func TestBookRejectsPastSlot(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
	}{
		{name: "当前时间等于开始时刻", now: base()},
		{name: "当前时间晚于开始时刻", now: base().Add(time.Minute)},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			schedule := mustSchedule(t, "room-1")
			slot := mustRange(t, base(), base().Add(time.Hour))

			if err := schedule.Book("booking-1", slot, testCase.now); !errors.Is(err, domain.ErrPastBooking) {
				t.Fatalf("Book() error = %v, want %v", err, domain.ErrPastBooking)
			}
			if _, ok := schedule.Status("booking-1"); ok {
				t.Fatalf("Status() ok = true, want false after rejected booking")
			}
		})
	}
}

// TestBookRejectsOverlap 验证与已有有效预订重叠的时段被拒绝，已有预订保持不变。
func TestBookRejectsOverlap(t *testing.T) {
	schedule := mustSchedule(t, "room-1")
	existing := mustRange(t, base(), base().Add(time.Hour))
	if err := schedule.Book("booking-1", existing, base().Add(-time.Hour)); err != nil {
		t.Fatalf("Book(existing) error = %v, want nil", err)
	}

	overlapping := mustRange(t, base().Add(30*time.Minute), base().Add(90*time.Minute))
	if err := schedule.Book("booking-2", overlapping, base().Add(-time.Hour)); !errors.Is(err, domain.ErrSlotOverlap) {
		t.Fatalf("Book(overlapping) error = %v, want %v", err, domain.ErrSlotOverlap)
	}
	if _, ok := schedule.Status("booking-2"); ok {
		t.Fatalf("Status(booking-2) ok = true, want false")
	}
	if status, ok := schedule.Status("booking-1"); !ok || status != domain.Active {
		t.Fatalf("Status(booking-1) = %q, %v; want %q, true", status, ok, domain.Active)
	}
}

// TestBookAllowsAdjacentSlot 验证首尾相接的时段不算重叠。
func TestBookAllowsAdjacentSlot(t *testing.T) {
	schedule := mustSchedule(t, "room-1")
	first := mustRange(t, base(), base().Add(time.Hour))
	second := mustRange(t, base().Add(time.Hour), base().Add(2*time.Hour))

	if err := schedule.Book("booking-1", first, base().Add(-time.Hour)); err != nil {
		t.Fatalf("Book(first) error = %v, want nil", err)
	}
	if err := schedule.Book("booking-2", second, base().Add(-time.Hour)); err != nil {
		t.Fatalf("Book(adjacent) error = %v, want nil", err)
	}
}

// TestBookRejectsDuplicateID 验证重复预订标识被拒绝。
func TestBookRejectsDuplicateID(t *testing.T) {
	schedule := mustSchedule(t, "room-1")
	first := mustRange(t, base(), base().Add(time.Hour))
	second := mustRange(t, base().Add(2*time.Hour), base().Add(3*time.Hour))

	if err := schedule.Book("booking-1", first, base().Add(-time.Hour)); err != nil {
		t.Fatalf("Book(first) error = %v, want nil", err)
	}
	if err := schedule.Book("booking-1", second, base().Add(-time.Hour)); !errors.Is(err, domain.ErrDuplicateBookingID) {
		t.Fatalf("Book(duplicate id) error = %v, want %v", err, domain.ErrDuplicateBookingID)
	}
	if status, ok := schedule.Status("booking-1"); !ok || status != domain.Active {
		t.Fatalf("Status(booking-1) = %q, %v; want %q, true after rejected duplicate", status, ok, domain.Active)
	}
}

// TestCancelledBookingDoesNotBlockSlot 验证取消后的时段可以重新预订。
func TestCancelledBookingDoesNotBlockSlot(t *testing.T) {
	schedule := mustSchedule(t, "room-1")
	slot := mustRange(t, base(), base().Add(time.Hour))
	if err := schedule.Book("booking-1", slot, base().Add(-3*time.Hour)); err != nil {
		t.Fatalf("Book() error = %v, want nil", err)
	}
	if err := schedule.Cancel("booking-1", base().Add(-2*time.Hour)); err != nil {
		t.Fatalf("Cancel() error = %v, want nil", err)
	}
	if err := schedule.Book("booking-2", slot, base().Add(-3*time.Hour)); err != nil {
		t.Fatalf("Book(after cancel) error = %v, want nil", err)
	}
}

// TestCancelWindowBoundary 验证取消窗口包含恰好提前 2 小时的边界，晚一纳秒即拒绝。
func TestCancelWindowBoundary(t *testing.T) {
	cases := []struct {
		name    string
		now     time.Time
		wantErr error
	}{
		{name: "恰好提前两小时允许", now: base().Add(-2 * time.Hour), wantErr: nil},
		{name: "晚一纳秒拒绝", now: base().Add(-2*time.Hour + time.Nanosecond), wantErr: domain.ErrCancellationWindowClosed},
		{name: "已开始拒绝", now: base().Add(time.Minute), wantErr: domain.ErrCancellationWindowClosed},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			schedule := mustSchedule(t, "room-1")
			slot := mustRange(t, base(), base().Add(time.Hour))
			if err := schedule.Book("booking-1", slot, base().Add(-3*time.Hour)); err != nil {
				t.Fatalf("Book() error = %v, want nil", err)
			}

			err := schedule.Cancel("booking-1", testCase.now)
			if testCase.wantErr == nil {
				if err != nil {
					t.Fatalf("Cancel() error = %v, want nil", err)
				}
				status, _ := schedule.Status("booking-1")
				if status != domain.Cancelled {
					t.Fatalf("Status() = %q, want %q", status, domain.Cancelled)
				}
				return
			}
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("Cancel() error = %v, want %v", err, testCase.wantErr)
			}
			status, _ := schedule.Status("booking-1")
			if status != domain.Active {
				t.Fatalf("Status() = %q, want %q after rejected cancellation", status, domain.Active)
			}
		})
	}
}

// TestCancelRejectsUnknownAndRepeated 验证取消不存在的预订与重复取消都被拒绝。
func TestCancelRejectsUnknownAndRepeated(t *testing.T) {
	schedule := mustSchedule(t, "room-1")
	if err := schedule.Cancel("missing", base()); !errors.Is(err, domain.ErrBookingNotFound) {
		t.Fatalf("Cancel(missing) error = %v, want %v", err, domain.ErrBookingNotFound)
	}

	slot := mustRange(t, base(), base().Add(time.Hour))
	if err := schedule.Book("booking-1", slot, base().Add(-3*time.Hour)); err != nil {
		t.Fatalf("Book() error = %v, want nil", err)
	}
	if err := schedule.Cancel("booking-1", base().Add(-2*time.Hour)); err != nil {
		t.Fatalf("Cancel(first) error = %v, want nil", err)
	}
	if err := schedule.Cancel("booking-1", base().Add(-2*time.Hour)); !errors.Is(err, domain.ErrBookingAlreadyCancelled) {
		t.Fatalf("Cancel(second) error = %v, want %v", err, domain.ErrBookingAlreadyCancelled)
	}
	if status, _ := schedule.Status("booking-1"); status != domain.Cancelled {
		t.Fatalf("Status() = %q, want %q", status, domain.Cancelled)
	}
}
