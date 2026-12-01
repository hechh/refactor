package timer_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"example.com/ddd/timer/application"
	"example.com/ddd/timer/infrastructure/component"
	"example.com/ddd/timer/infrastructure/lockfree_timer"
)

func TestLockfreeTimer(t *testing.T) {
	testBackend(t, func() application.ITimer {
		return lockfree_timer.NewTimer(lockfree_timer.Config{Size: 4, MinPeriodBitNumber: 0})
	})
}

func testBackend(t *testing.T, factory func() application.ITimer) {
	newTimer := func(t *testing.T) *application.Timer {
		t.Helper()
		service := application.NewTimer(factory, component.SystemClock{})
		if err := service.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(service.Close)
		return service
	}

	t.Run("finite repetitions remain independent", func(t *testing.T) {
		service := newTimer(t)
		const total = 16
		counts := make([]atomic.Int32, total)
		done := make(chan struct{}, total)
		for i := range counts {
			id := uint64(i + 1)
			task := application.NewTask(&id, 20*time.Millisecond, 3, func() {
				if counts[i].Add(1) == 3 {
					done <- struct{}{}
				}
			}, time.Now())
			if err := service.Register(task); err != nil {
				t.Fatal(err)
			}
		}
		timeout := time.After(3 * time.Second)
		for range total {
			select {
			case <-done:
			case <-timeout:
				t.Fatal("not all tasks completed")
			}
		}
		time.Sleep(60 * time.Millisecond)
		service.Close()
		for i := range counts {
			if got := counts[i].Load(); got != 3 {
				t.Fatalf("task %d ran %d times", i, got)
			}
		}
	})

	t.Run("cancel before deadline and after first execution", func(t *testing.T) {
		service := newTimer(t)
		var calls atomic.Int32
		id := uint64(1)
		task := application.NewTask(&id, 30*time.Millisecond, -1, func() { calls.Add(1) }, time.Now())
		if err := service.Register(task); err != nil {
			t.Fatal(err)
		}
		atomic.StoreUint64(&id, 0)

		id2 := uint64(2)
		done := make(chan struct{}, 4)
		task2 := application.NewTask(&id2, 20*time.Millisecond, -1, func() {
			calls.Add(1)
			atomic.StoreUint64(&id2, 0)
			done <- struct{}{}
		}, time.Now())
		if err := service.Register(task2); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("callback missing")
		}
		time.Sleep(80 * time.Millisecond)
		service.Close()
		if got := calls.Load(); got != 1 {
			t.Fatalf("cancelled tasks ran: %d callbacks", got)
		}
	})

	t.Run("honors absolute deadline", func(t *testing.T) {
		service := newTimer(t)
		done := make(chan time.Time, 1)
		id := uint64(1)
		task := application.NewTask(&id, 200*time.Millisecond, 1, func() { done <- time.Now() }, time.Now())
		// Register later than construction; the deadline must not restart.
		time.Sleep(120 * time.Millisecond)
		if err := service.Register(task); err != nil {
			t.Fatal(err)
		}
		select {
		case at := <-done:
			if at.UnixMilli() < task.GetExpire() {
				t.Fatal("callback ran before its deadline")
			}
			if at.UnixMilli() > task.GetExpire()+100 {
				t.Fatal("registration restarted the full interval")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("callback missing")
		}
	})

	t.Run("short deadlines never fire early", func(t *testing.T) {
		service := newTimer(t)
		type delivery struct{ actual, deadline int64 }
		const count = 32
		results := make(chan delivery, count)
		for i := range count {
			now := time.Now()
			ttl := time.Duration(i+1) * time.Millisecond
			deadline := now.UnixMilli() + int64(ttl/time.Millisecond)
			task := application.NewTask(taskID(uint64(i+1)), ttl, 1, func() {
				results <- delivery{time.Now().UnixMilli(), deadline}
			}, now)
			if err := service.Register(task); err != nil {
				t.Fatal(err)
			}
		}
		timeout := time.After(3 * time.Second)
		for range count {
			select {
			case result := <-results:
				if result.actual < result.deadline {
					t.Fatalf("callback fired %dms early", result.deadline-result.actual)
				}
			case <-timeout:
				t.Fatal("short-deadline notification was lost")
			}
		}
	})

	t.Run("expired deadline and lifecycle", func(t *testing.T) {
		service := newTimer(t)
		done := make(chan struct{}, 1)
		id := uint64(1)
		task := application.NewTask(&id, 10*time.Millisecond, 1, func() { done <- struct{}{} }, time.Now().Add(-time.Second))
		if err := service.Register(task); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("overdue callback missing")
		}
		service.Close()
		service.Close()
		if err := service.Register(task); !errors.Is(err, application.ErrNotInitialized) {
			t.Fatalf("register after close: %v", err)
		}
	})

	t.Run("close waits for running callback", func(t *testing.T) {
		service := newTimer(t)
		entered, release := make(chan struct{}), make(chan struct{})
		id := uint64(1)
		task := application.NewTask(&id, 10*time.Millisecond, -1, func() {
			close(entered)
			<-release
		}, time.Now())
		if err := service.Register(task); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("callback missing")
		}
		done := make(chan struct{})
		go func() { service.Close(); close(done) }()
		secondDone := make(chan struct{})
		go func() { service.Close(); close(secondDone) }()
		select {
		case <-done:
			close(release)
			t.Fatal("close returned before callback completed")
		case <-secondDone:
			close(release)
			t.Fatal("concurrent close returned before callback completed")
		case <-time.After(20 * time.Millisecond):
		}
		close(release)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("close blocked")
		}
		select {
		case <-secondDone:
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent close blocked")
		}
	})
}
