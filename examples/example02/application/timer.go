package application

import (
	"errors"
	"sync"
	"time"
)

var ErrNotInitialized = errors.New("timer not initialized")

// Clock belongs to the application, which needs time when rescheduling.
type Clock interface{ Now() time.Time }

// Invocation is a one-shot notification, with no domain task exposed.
// Backends invoke Run once after ExpiresAt and report its errors.
type Invocation struct {
	ExpiresAt int64
	Interval  int64
	Run       func() error
}

type ITimer interface {
	// Init starts a fresh backend already configured by its constructor.
	Init() error
	// Close waits for running callbacks; call it from outside those callbacks.
	Close()
	// Schedule queues one notification and must not call Run synchronously.
	Schedule(Invocation) error
}

// Timer orchestrates execution without knowing the timing-wheel implementation.
type Timer struct {
	mu      sync.RWMutex
	inner   ITimer
	newFun  func() ITimer
	clock   Clock
	closing chan struct{}
}

func NewTimer[T ITimer](f func() T, clock Clock) *Timer {
	return &Timer{newFun: func() ITimer { return f() }, clock: clock}
}

func (d *Timer) Register(task *Task) error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.inner == nil {
		return ErrNotInitialized
	}
	if task == nil || task.state == nil || task.run == nil {
		return errors.New("task and callback are required")
	}
	return d.inner.Schedule(d.invocation(task, d.inner))
}

func (d *Timer) invocation(task *Task, backend ITimer) Invocation {
	return Invocation{ExpiresAt: task.GetExpire(), Interval: task.GetTTL(), Run: func() error {
		if !task.state.Begin() {
			return nil
		}
		task.run()
		if !task.state.Complete(d.clock.Now().UnixMilli()) {
			return nil
		}
		// Keep repetitions on their original backend across a later Init.
		return backend.Schedule(d.invocation(task, backend))
	}}
}

func (d *Timer) Init() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing != nil {
		return errors.New("timer is closing")
	}
	if d.inner != nil {
		return errors.New("timer already initialized")
	}
	if d.clock == nil {
		return errors.New("timer clock is required")
	}
	obj := d.newFun()
	if err := obj.Init(); err != nil {
		return err
	}
	d.inner = obj
	return nil
}

func (d *Timer) Close() {
	d.mu.Lock()
	if done := d.closing; done != nil {
		d.mu.Unlock()
		<-done
		return
	}
	obj := d.inner
	if obj == nil {
		d.mu.Unlock()
		return
	}
	done := make(chan struct{})
	d.closing = done
	d.inner = nil
	d.mu.Unlock()
	// Callbacks may still use the service while the backend drains.
	obj.Close()
	d.mu.Lock()
	close(done)
	d.closing = nil
	d.mu.Unlock()
}
