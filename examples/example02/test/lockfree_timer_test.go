package timer_test

import (
	"sync"
	"testing"
	"time"

	"example.com/ddd/timer/application"
	"example.com/ddd/timer/infrastructure/lockfree_timer"
)

func TestWheelRecognizesUnalignedSlotBoundary(t *testing.T) {
	wheel := lockfree_timer.NewWheel(512, 10)
	wheel.Refresh(1007)
	if wheel.Get(1024) == nil {
		t.Fatal("crossing a slot boundary was ignored")
	}
	if wheel.Get(1008) != nil {
		t.Fatal("same slot must not be drained again")
	}
}

func TestLockfreeConfigurationAndCapacity(t *testing.T) {
	for _, cfg := range []lockfree_timer.Config{
		{Size: 0},
		{Size: 1, MinPeriodBitNumber: -1},
		{Size: 6, MinPeriodBitNumber: 32},
	} {
		backend := lockfree_timer.NewTimer(cfg)
		if err := backend.Init(); err == nil {
			backend.Close()
			t.Fatalf("accepted invalid config: %+v", cfg)
		}
		backend.Close()
	}
	backend := lockfree_timer.NewTimer(lockfree_timer.Config{Size: 1})
	if err := backend.Init(); err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	for _, invocation := range []application.Invocation{
		{ExpiresAt: time.Now().Add(time.Second).UnixMilli(), Interval: 0},
		{ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), Interval: 1000},
	} {
		if err := backend.Schedule(invocation); err == nil {
			t.Fatal("accepted unsupported schedule")
		}
	}
}

func TestLockfreeCascadesAcrossLevels(t *testing.T) {
	backend := lockfree_timer.NewTimer(lockfree_timer.Config{Size: 3})
	if err := backend.Init(); err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	done := make(chan time.Time, 1)
	deadline := time.Now().Add(1100 * time.Millisecond).UnixMilli()
	if err := backend.Schedule(application.Invocation{ExpiresAt: deadline, Interval: 1100, Run: func() error {
		done <- time.Now()
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-done:
		if at.UnixMilli() < deadline {
			t.Fatal("cascaded notification fired early")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cascaded notification was lost")
	}
}

func TestLockfreeCloseWithFullDispatchQueue(t *testing.T) {
	backend := lockfree_timer.NewTimer(lockfree_timer.Config{Size: 1})
	if err := backend.Init(); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer backend.Close()
	defer unblock()
	entered := make(chan struct{}, 1)
	deadline := time.Now().Add(20 * time.Millisecond).UnixMilli()
	for range 250 {
		if err := backend.Schedule(application.Invocation{ExpiresAt: deadline, Interval: 20, Run: func() error {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			return nil
		}}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("callback missing")
	}
	// Let the ticker fill its bounded dispatch channel while the worker waits.
	time.Sleep(20 * time.Millisecond)
	done := make(chan struct{})
	go func() { backend.Close(); close(done) }()
	unblock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("close blocked on full dispatch channel")
	}
}
