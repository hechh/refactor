package timer_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.com/ddd/timer/application"
	"example.com/ddd/timer/infrastructure/component"
)

type blockingBackend struct {
	entered chan struct{}
	release chan struct{}
	closes  atomic.Int32
}

func (*blockingBackend) Init() error                           { return nil }
func (*blockingBackend) Schedule(application.Invocation) error { return nil }
func (b *blockingBackend) Close() {
	if b.closes.Add(1) == 1 {
		close(b.entered)
	}
	<-b.release
}

func TestConcurrentCloseWaitsForSameShutdown(t *testing.T) {
	for _, name := range []string{"service", "global entry", "component"} {
		t.Run(name, func(t *testing.T) {
			backend := &blockingBackend{entered: make(chan struct{}), release: make(chan struct{})}
			service := application.NewTimer(func() *blockingBackend { return backend }, &fakeClock{})
			if err := service.Init(); err != nil {
				t.Fatal(err)
			}
			closeService := service.Close
			if name == "global entry" {
				component.SetObject(service)
				defer component.SetObject(nil)
				closeService = component.Close
			}
			if name == "component" {
				c := &component.Component{Object: service}
				closeService = c.Close
			}
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(backend.release) }) }
			defer unblock()
			first := make(chan struct{})
			go func() { closeService(); close(first) }()
			select {
			case <-backend.entered:
			case <-time.After(time.Second):
				t.Fatal("shutdown did not start")
			}
			second := make(chan struct{})
			go func() { closeService(); close(second) }()
			select {
			case <-second:
				t.Error("concurrent Close returned before shutdown completed")
			case <-time.After(50 * time.Millisecond):
			}
			task := application.NewTask(taskID(1), time.Second, 1, func() {}, time.Now())
			if err := service.Register(task); !errors.Is(err, application.ErrNotInitialized) {
				t.Errorf("registration during shutdown: %v", err)
			}
			if err := service.Init(); err == nil {
				t.Error("Init succeeded during shutdown")
			}
			unblock()
			for _, done := range []chan struct{}{first, second} {
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("Close remained blocked")
				}
			}
			if backend.closes.Load() != 1 {
				t.Fatalf("backend closed %d times", backend.closes.Load())
			}
		})
	}
}

func TestServiceCanReinitializeAfterShutdown(t *testing.T) {
	var backends []*fakeBackend
	service := application.NewTimer(func() *fakeBackend {
		backend := &fakeBackend{}
		backends = append(backends, backend)
		return backend
	}, &fakeClock{})
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	service.Close()
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	task := application.NewTask(taskID(1), time.Second, 1, func() {}, time.Now())
	if err := service.Register(task); err != nil {
		t.Fatal(err)
	}
	if len(backends) != 2 || !backends[0].closed || backends[1].closed || len(backends[1].queued) != 1 {
		t.Fatal("service did not create a fresh backend after shutdown")
	}
}

func TestGlobalClosePreservesReplacement(t *testing.T) {
	defer component.SetObject(nil)
	backend := &blockingBackend{entered: make(chan struct{}), release: make(chan struct{})}
	service := application.NewTimer(func() *blockingBackend { return backend }, &fakeClock{})
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	component.SetObject(service)
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(backend.release) }) }
	defer unblock()
	done := make(chan struct{})
	go func() { component.Close(); close(done) }()
	select {
	case <-backend.entered:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not start")
	}
	replacement := application.NewTimer(func() *fakeBackend { return &fakeBackend{} }, &fakeClock{})
	component.SetObject(replacement)
	unblock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish")
	}
	if component.GetObject() != replacement {
		t.Fatal("shutdown cleared a newly installed service")
	}
}
