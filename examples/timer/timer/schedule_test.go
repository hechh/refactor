package timer_test

import (
	"testing"
	"testing/synctest"
	"time"

	"example.com/ddd/example04/timer"
)

func TestOneShotRunsOnceNotBeforeDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 2)
		start := time.Now()
		task, err := tm.After(5*time.Millisecond, emit(runs))
		if err != nil || task == nil {
			t.Fatalf("After = (%v, %v), want a task and no error", task, err)
		}

		time.Sleep(4 * time.Millisecond)
		requireNoRun(t, runs)
		time.Sleep(time.Millisecond)
		requireRunAt(t, runs, start, 5*time.Millisecond)
		time.Sleep(10 * time.Millisecond)
		requireNoRun(t, runs)
	})
}

func TestRepeatMeasuresIntervalAfterPreviousReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interval = 10 * time.Millisecond
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 3)
		start := time.Now()
		if _, err := tm.Repeat(interval, 3, func() {
			runs <- time.Now()
			time.Sleep(15 * time.Millisecond)
		}); err != nil {
			t.Fatal(err)
		}

		time.Sleep(interval)
		requireRunAt(t, runs, start, interval)

		// The first callback sleeps longer than the interval. It must not be
		// overlapped, and the next interval starts when it returns.
		time.Sleep(20 * time.Millisecond)
		requireNoRun(t, runs)
		time.Sleep(5 * time.Millisecond)
		requireRunAt(t, runs, start, 35*time.Millisecond)

		time.Sleep(20 * time.Millisecond)
		requireNoRun(t, runs)
		time.Sleep(5 * time.Millisecond)
		requireRunAt(t, runs, start, 60*time.Millisecond)

		time.Sleep(20 * time.Millisecond)
		requireNoRun(t, runs)
	})
}

func TestRepeatUnlimitedStopsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interval = time.Millisecond
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 4)
		start := time.Now()
		task, err := tm.Repeat(interval, -1, emit(runs))
		if err != nil || task == nil {
			t.Fatalf("Repeat = (%v, %v), want a task and no error", task, err)
		}

		for i := 1; i <= 4; i++ {
			time.Sleep(interval)
			requireRunAt(t, runs, start, time.Duration(i)*interval)
		}
		if !task.Cancel() {
			t.Fatal("Cancel did not stop an unlimited task")
		}
		time.Sleep(10 * time.Millisecond)
		requireNoRun(t, runs)
	})
}

func TestRepeatWithCountOneRunsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 2)
		start := time.Now()
		if _, err := tm.Repeat(2*time.Millisecond, 1, emit(runs)); err != nil {
			t.Fatal(err)
		}

		time.Sleep(2 * time.Millisecond)
		requireRunAt(t, runs, start, 2*time.Millisecond)
		time.Sleep(5 * time.Millisecond)
		requireNoRun(t, runs)
	})
}

func TestInvalidSchedulesAreRejected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		runs := make(chan time.Time, 2)
		callback := emit(runs)
		cases := []struct {
			name     string
			repeat   bool
			interval time.Duration
			count    int
			callback func()
		}{
			{"After zero delay", false, 0, 0, callback},
			{"After negative delay", false, -time.Nanosecond, 0, callback},
			{"After nil callback", false, time.Second, 0, nil},
			{"Repeat zero interval", true, 0, 1, callback},
			{"Repeat negative interval", true, -time.Second, 1, callback},
			{"Repeat nil callback", true, time.Second, 1, nil},
			{"Repeat zero count", true, time.Second, 0, callback},
			{"Repeat count below -1", true, time.Second, -2, callback},
		}

		for _, tc := range cases {
			var task *timer.Task
			var err error
			if tc.repeat {
				task, err = tm.Repeat(tc.interval, tc.count, tc.callback)
			} else {
				task, err = tm.After(tc.interval, tc.callback)
			}
			if err == nil || task != nil {
				t.Errorf("%s: got (%v, %v), want a nil task and an error", tc.name, task, err)
			}
		}
		time.Sleep(10 * time.Millisecond)
		requireNoRun(t, runs)

		validStart := time.Now()
		if _, err := tm.After(time.Millisecond, callback); err != nil {
			t.Fatalf("valid schedule after rejected inputs: %v", err)
		}
		time.Sleep(time.Millisecond)
		requireRunAt(t, runs, validStart, time.Millisecond)
	})
}

func TestDifferentTasksRunConcurrently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := timer.New()
		defer tm.Close()
		started := make(chan struct{})
		release := make(chan struct{})
		if _, err := tm.After(5*time.Millisecond, func() {
			close(started)
			<-release
		}); err != nil {
			t.Fatal(err)
		}
		runs := make(chan time.Time, 1)
		start := time.Now()
		if _, err := tm.After(10*time.Millisecond, emit(runs)); err != nil {
			t.Fatal(err)
		}

		time.Sleep(5 * time.Millisecond)
		<-started
		time.Sleep(5 * time.Millisecond)
		requireRunAt(t, runs, start, 10*time.Millisecond)
		close(release)
	})
}

func emit(runs chan<- time.Time) func() {
	return func() { runs <- time.Now() }
}

func requireRunAt(t *testing.T, runs <-chan time.Time, start time.Time, offset time.Duration) {
	t.Helper()
	synctest.Wait()
	select {
	case ranAt := <-runs:
		if elapsed := ranAt.Sub(start); elapsed != offset {
			t.Fatalf("callback ran after %v, want %v", elapsed, offset)
		}
	default:
		t.Fatalf("callback did not run after %v", offset)
	}
}

func requireNoRun(t *testing.T, runs <-chan time.Time) {
	t.Helper()
	synctest.Wait()
	select {
	case ranAt := <-runs:
		t.Fatalf("unexpected callback at %v", ranAt)
	default:
	}
}
