package timer_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"example.com/ddd/example04/timer"
)

func TestCloseDiscardsWaitingTasks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		runs := make(chan time.Time, 1)
		task, err := tm.After(time.Hour, emit(runs))
		if err != nil || task == nil {
			t.Fatalf("After = (%v, %v), want a task and no error", task, err)
		}

		tm.Close()
		if task.Cancel() {
			t.Fatal("Close left a waiting task active")
		}
		time.Sleep(2 * time.Hour)
		requireNoRun(t, runs)
		tm.Close()

		task, err = tm.After(time.Second, emit(runs))
		if task != nil || !errors.Is(err, timer.ErrClosed) {
			t.Fatalf("After after Close = (%v, %v), want (nil, ErrClosed)", task, err)
		}
	})
}

func TestCloseBlocksUntilRunningCallbackReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		started := make(chan struct{})
		release := make(chan struct{})
		if _, err := tm.After(5*time.Millisecond, func() {
			close(started)
			<-release
		}); err != nil {
			t.Fatal(err)
		}
		pendingRuns := make(chan time.Time, 1)
		pending, err := tm.After(time.Hour, emit(pendingRuns))
		if err != nil || pending == nil {
			t.Fatalf("After = (%v, %v), want a task and no error", pending, err)
		}

		time.Sleep(5 * time.Millisecond)
		<-started
		closed := make(chan struct{})
		go func() {
			tm.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("Close returned while a callback was still running")
		default:
		}
		if pending.Cancel() {
			t.Fatal("Close did not discard the waiting task")
		}

		close(release)
		<-closed
		time.Sleep(time.Hour)
		requireNoRun(t, pendingRuns)
	})
}

func TestConcurrentCloseCallersShareShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		started := make(chan struct{})
		release := make(chan struct{})
		if _, err := tm.After(5*time.Millisecond, func() {
			close(started)
			<-release
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
		<-started

		closed := make(chan struct{}, 2)
		for i := 0; i < 2; i++ {
			go func() {
				tm.Close()
				closed <- struct{}{}
			}()
		}
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("Close returned before the callback returned")
		default:
		}

		close(release)
		<-closed
		<-closed
	})
}

func TestCloseWaitsForCanceledRunningCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		started := make(chan struct{})
		release := make(chan struct{})
		task, err := tm.After(5*time.Millisecond, func() {
			close(started)
			<-release
		})
		if err != nil || task == nil {
			t.Fatalf("After = (%v, %v), want a task and no error", task, err)
		}
		time.Sleep(5 * time.Millisecond)
		<-started
		if !task.Cancel() {
			t.Fatal("Cancel failed while the callback was running")
		}

		closed := make(chan struct{})
		go func() {
			tm.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("Close returned while a canceled callback was still running")
		default:
		}

		close(release)
		<-closed
	})
}

func TestCloseRejectsSchedulesAfterItBegins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		started := make(chan struct{})
		release := make(chan struct{})
		if _, err := tm.After(5*time.Millisecond, func() {
			close(started)
			<-release
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
		<-started

		closed := make(chan struct{})
		go func() {
			tm.Close()
			close(closed)
		}()
		synctest.Wait()

		if task, err := tm.After(time.Second, func() {}); task != nil || !errors.Is(err, timer.ErrClosed) {
			t.Fatalf("After during Close = (%v, %v), want (nil, ErrClosed)", task, err)
		}
		if task, err := tm.Repeat(time.Second, 1, func() {}); task != nil || !errors.Is(err, timer.ErrClosed) {
			t.Fatalf("Repeat during Close = (%v, %v), want (nil, ErrClosed)", task, err)
		}

		close(release)
		<-closed
	})
}

func TestNoCallbackAfterCloseCompletes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		var calls atomic.Int64
		for i := 0; i < 50; i++ {
			if _, err := tm.After(time.Millisecond, func() { calls.Add(1) }); err != nil {
				t.Fatal(err)
			}
		}

		tm.Close()
		if got := calls.Load(); got != 0 {
			t.Fatalf("%d callbacks ran before Close returned", got)
		}
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()
		if got := calls.Load(); got != 0 {
			t.Fatalf("%d callbacks ran after Close returned", got)
		}
	})
}

func TestCloseRacesWithExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i := 0; i < 100; i++ {
			tm := timer.New()
			var calls atomic.Int64
			if _, err := tm.After(time.Millisecond, func() { calls.Add(1) }); err != nil {
				t.Fatal(err)
			}

			time.Sleep(time.Millisecond)
			tm.Close()
			synctest.Wait()
			before := calls.Load()
			if before > 1 {
				t.Fatalf("iteration %d: callback ran %d times, want at most 1", i, before)
			}
			time.Sleep(5 * time.Millisecond)
			synctest.Wait()
			if after := calls.Load(); after != before {
				t.Fatalf("iteration %d: callback count changed from %d to %d after Close", i, before, after)
			}
		}
	})
}

func TestSchedulesDuringCloseAreAcceptedOrRejected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		const workers = 20
		begin := make(chan struct{})
		var wg sync.WaitGroup
		var accepted, rejected, failed, calls atomic.Int64
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-begin
				_, err := tm.After(time.Hour, func() { calls.Add(1) })
				switch {
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, timer.ErrClosed):
					rejected.Add(1)
				default:
					failed.Add(1)
				}
			}()
		}

		close(begin)
		tm.Close()
		wg.Wait()
		synctest.Wait()
		if got := failed.Load(); got != 0 {
			t.Fatalf("%d schedules failed with an unexpected error", got)
		}
		if got := accepted.Load() + rejected.Load(); got != workers {
			t.Fatalf("%d schedules were classified, want %d", got, workers)
		}
		time.Sleep(time.Hour)
		if got := calls.Load(); got != 0 {
			t.Fatalf("%d callbacks ran after Close", got)
		}
	})
}
