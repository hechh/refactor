package timer_test

import (
	"errors"
	"testing"
	"time"

	"example.com/ddd/timer/application"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

type fakeBackend struct {
	queued      []application.Invocation
	initErr     error
	scheduleErr error
	closed      bool
}

func (b *fakeBackend) Init() error { return b.initErr }
func (b *fakeBackend) Close()      { b.closed = true }
func (b *fakeBackend) Schedule(i application.Invocation) error {
	if b.scheduleErr != nil {
		return b.scheduleErr
	}
	if b.closed {
		return application.ErrNotInitialized
	}
	b.queued = append(b.queued, i)
	return nil
}

func TestApplicationReschedulesFromCallbackCompletion(t *testing.T) {
	backend := &fakeBackend{}
	clock := &fakeClock{now: time.UnixMilli(1000)}
	service := application.NewTimer(func() *fakeBackend { return backend }, clock)
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	calls := 0
	task := application.NewTask(taskID(1), 20*time.Millisecond, 2, func() {
		calls++
		clock.now = time.UnixMilli(2000)
	}, clock.Now())
	if err := service.Register(task); err != nil {
		t.Fatal(err)
	}
	if len(backend.queued) != 1 || backend.queued[0].ExpiresAt != 1020 {
		t.Fatal("wrong first schedule")
	}
	if err := backend.queued[0].Run(); err != nil {
		t.Fatal(err)
	}
	if len(backend.queued) != 2 || backend.queued[1].ExpiresAt != 2020 {
		t.Fatal("repeat must use completion time")
	}
	if err := backend.queued[1].Run(); err != nil {
		t.Fatal(err)
	}
	if len(backend.queued) != 2 || calls != 2 {
		t.Fatal("completed task was rescheduled")
	}
}

func TestApplicationPropagatesSchedulingFailures(t *testing.T) {
	backend := &fakeBackend{}
	clock := &fakeClock{now: time.UnixMilli(1000)}
	service := application.NewTimer(func() *fakeBackend { return backend }, clock)
	task := application.NewTask(taskID(1), time.Second, -1, func() {}, clock.Now())
	if err := service.Register(task); !errors.Is(err, application.ErrNotInitialized) {
		t.Fatal(err)
	}
	want := errors.New("backend failed")
	backend.initErr = want
	if err := service.Init(); !errors.Is(err, want) {
		t.Fatal(err)
	}
	backend.initErr = nil
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.Init(); err == nil {
		t.Fatal("double Init succeeded")
	}
	if err := service.Register(task); err != nil {
		t.Fatal(err)
	}
	backend.scheduleErr = want
	if err := service.Register(task); !errors.Is(err, want) {
		t.Fatal(err)
	}
	if err := backend.queued[0].Run(); !errors.Is(err, want) {
		t.Fatalf("repeat error lost: %v", err)
	}
}

func TestCancelledTaskIsNotRescheduled(t *testing.T) {
	backend := &fakeBackend{}
	clock := &fakeClock{now: time.UnixMilli(0)}
	service := application.NewTimer(func() *fakeBackend { return backend }, clock)
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	task := application.NewTask(new(uint64), time.Second, 3, func() { t.Fatal("cancelled task executed") }, clock.Now())
	if err := service.Register(task); err != nil {
		t.Fatal(err)
	}
	if err := backend.queued[0].Run(); err != nil {
		t.Fatal(err)
	}
	if len(backend.queued) != 1 {
		t.Fatal("cancelled task rescheduled")
	}
}

func TestApplicationRejectsMissingTaskOrCallback(t *testing.T) {
	backend := &fakeBackend{}
	service := application.NewTimer(func() *fakeBackend { return backend }, &fakeClock{})
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for _, task := range []*application.Task{nil, {}, application.NewTask(taskID(1), time.Second, 1, nil, time.Now())} {
		if err := service.Register(task); err == nil {
			t.Fatal("invalid task was scheduled")
		}
	}
	if len(backend.queued) != 0 {
		t.Fatal("invalid tasks reached the backend")
	}
}

func TestApplicationCancellationDuringCallbackStopsRepetition(t *testing.T) {
	backend := &fakeBackend{}
	clock := &fakeClock{now: time.UnixMilli(1000)}
	service := application.NewTimer(func() *fakeBackend { return backend }, clock)
	if err := service.Init(); err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	var task *application.Task
	task = application.NewTask(taskID(1), time.Second, -1, func() { task.Cancel() }, clock.Now())
	if err := service.Register(task); err != nil {
		t.Fatal(err)
	}
	if err := backend.queued[0].Run(); err != nil {
		t.Fatal(err)
	}
	if task.IsEnable() || len(backend.queued) != 1 {
		t.Fatal("cancelled task was rescheduled")
	}
}
