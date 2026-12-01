package timer_test

import (
	"testing"
	"time"

	"example.com/ddd/timer/application"
	"example.com/ddd/timer/infrastructure/component"
	"example.com/ddd/timer/infrastructure/lockfree_timer"
)

func TestComponentLoadsConfigAndOwnsGlobalLifecycle(t *testing.T) {
	defer component.SetObject(nil)
	backend := &fakeBackend{}
	service := application.NewTimer(func() *fakeBackend { return backend }, &fakeClock{now: time.UnixMilli(0)})
	c := &component.Component{Object: service}
	if _, err := component.LoadLockfreeConfig(map[string]any{}); err == nil {
		t.Fatal("missing configuration accepted")
	}
	if _, err := component.LoadLockfreeConfig(map[string]any{"timer": "invalid"}); err == nil {
		t.Fatal("invalid configuration accepted")
	}
	config, err := component.LoadLockfreeConfig(map[string]any{"timer": map[string]any{"size": 4, "min_period_bit_number": 3}})
	if err != nil {
		t.Fatal(err)
	}
	if config.Size != 4 || config.MinPeriodBitNumber != 3 {
		t.Fatalf("incorrect backend configuration: %+v", config)
	}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	if component.GetObject() != service {
		t.Fatal("component did not install service")
	}
	c.Close()
	c.Close()
	if component.GetObject() != nil || !backend.closed {
		t.Fatal("component did not close service")
	}
}

func TestLoadedConfigControlsLockfreeBackend(t *testing.T) {
	config, err := component.LoadLockfreeConfig(map[string]any{
		"timer": map[string]any{"size": 2, "min_period_bit_number": 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewTimer(func() *lockfree_timer.Timer {
		return lockfree_timer.NewTimer(config)
	}, component.SystemClock{})
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	tooShort := application.NewTask(taskID(1), time.Millisecond, 1, func() {}, time.Now())
	if err := service.Register(tooShort); err == nil {
		t.Fatal("configured 8ms minimum was ignored")
	}
	valid := application.NewTask(taskID(2), 16*time.Millisecond, 1, func() {}, time.Now())
	if err := service.Register(valid); err != nil {
		t.Fatal(err)
	}
}

func TestComponentClosePreservesAnotherGlobalService(t *testing.T) {
	defer component.SetObject(nil)
	backend := &fakeBackend{}
	service := application.NewTimer(func() *fakeBackend { return backend }, &fakeClock{})
	c := &component.Component{Object: service}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	replacement := application.NewTimer(func() *fakeBackend { return &fakeBackend{} }, &fakeClock{})
	component.SetObject(replacement)
	c.Close()
	if !backend.closed || component.GetObject() != replacement {
		t.Fatal("component closed or detached another service")
	}
}
