package timer_test

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"example.com/ddd/example04/timer"
)

func TestCancelBeforeAlarmPreventsRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 1)
		task, err := tm.After(time.Hour, emit(runs))
		if err != nil || task == nil {
			t.Fatalf("After = (%v, %v), want a task and no error", task, err)
		}
		if !task.Cancel() {
			t.Fatal("first Cancel must succeed")
		}
		if task.Cancel() {
			t.Fatal("second Cancel must fail")
		}

		time.Sleep(2 * time.Hour)
		requireNoRun(t, runs)
		if task.Cancel() {
			t.Fatal("Cancel after cancellation must fail")
		}
	})
}

func TestCancelAfterCompletionFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 1)
		start := time.Now()
		task, err := tm.After(time.Millisecond, emit(runs))
		if err != nil || task == nil {
			t.Fatalf("After = (%v, %v), want a task and no error", task, err)
		}

		time.Sleep(time.Millisecond)
		requireRunAt(t, runs, start, time.Millisecond)
		requireNoRun(t, runs)
		if task.Cancel() {
			t.Fatal("Cancel succeeded after the task ended")
		}
	})
}

func TestCancelDuringCallbackStopsRepetition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		started := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int64
		task, err := tm.Repeat(5*time.Millisecond, -1, func() {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
		})
		if err != nil || task == nil {
			t.Fatalf("Repeat = (%v, %v), want a task and no error", task, err)
		}

		time.Sleep(5 * time.Millisecond)
		<-started
		result := make(chan bool, 1)
		go func() { result <- task.Cancel() }()
		synctest.Wait()
		select {
		case canceled := <-result:
			if !canceled {
				t.Fatal("Cancel failed while the callback was running")
			}
		default:
			t.Fatal("Cancel waited for the running callback")
		}
		if task.Cancel() {
			t.Fatal("second Cancel must fail")
		}

		close(release)
		synctest.Wait()
		time.Sleep(20 * time.Millisecond)
		if got := calls.Load(); got != 1 {
			t.Fatalf("callback ran %d times, want 1", got)
		}
	})
}

func TestCancelRacesWithExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		for i := 0; i < 100; i++ {
			var runs atomic.Int64
			task, err := tm.After(time.Millisecond, func() { runs.Add(1) })
			if err != nil || task == nil {
				t.Fatalf("After = (%v, %v), want a task and no error", task, err)
			}

			time.Sleep(time.Millisecond)
			canceled := task.Cancel()
			synctest.Wait()
			if got := runs.Load(); got > 1 {
				t.Fatalf("iteration %d: callback ran %d times, want at most 1", i, got)
			}
			if !canceled && runs.Load() != 1 {
				t.Fatalf("iteration %d: Cancel returned false but the callback did not run", i)
			}

			time.Sleep(5 * time.Millisecond)
			if got := runs.Load(); got > 1 {
				t.Fatalf("iteration %d: callback ran again after cancellation", i)
			}
		}
	})
}
