package timer

import (
	"errors"
	"sync"
	"time"
)

// ErrClosed is returned by After and Repeat once a Timer starts closing.
var ErrClosed = errors.New("timer: closed")

var (
	errInterval = errors.New("timer: delay or interval must be positive")
	errCallback = errors.New("timer: callback must not be nil")
	errCount    = errors.New("timer: count must be positive or -1")
)

// Timer owns the goroutines that run scheduled callbacks. Create it with New;
// its zero value is not usable, and it must not be copied after first use.
// All methods are safe for concurrent use.
type Timer struct {
	mu      sync.Mutex
	cond    *sync.Cond // signaled when a running callback finishes
	tasks   map[*Task]struct{}
	running int
	closed  bool
}

// New returns an open Timer.
func New() *Timer {
	t := &Timer{tasks: make(map[*Task]struct{})}
	t.cond = sync.NewCond(&t.mu)
	return t
}

// After accepts callback for a single run no earlier than delay from now.
// It returns ErrClosed if the Timer is closing, and an invalid-input error
// without a task if delay is not positive or callback is nil. An accepted
// task can still be canceled or discarded by Close before it runs.
func (t *Timer) After(delay time.Duration, callback func()) (*Task, error) {
	return t.schedule(delay, 1, callback)
}

// Repeat accepts callback for count runs, or for an unbounded number of runs
// when count is -1. The first call is no earlier than interval from now; each
// later call is no earlier than interval after the preceding call returns.
// Calls of the same task never overlap, and missed intervals are not replayed.
// It returns ErrClosed if the Timer is closing, and an invalid-input error
// without a task if interval is not positive, callback is nil, or count is
// neither positive nor -1.
func (t *Timer) Repeat(interval time.Duration, count int, callback func()) (*Task, error) {
	return t.schedule(interval, count, callback)
}

func (t *Timer) schedule(interval time.Duration, count int, callback func()) (*Task, error) {
	if interval <= 0 {
		return nil, errInterval
	}
	if callback == nil {
		return nil, errCallback
	}
	if count <= 0 && count != -1 {
		return nil, errCount
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	task := &Task{timer: t, state: taskPending}
	t.tasks[task] = struct{}{}
	task.arm(time.Now().Add(interval), interval, count, callback)
	return task, nil
}

// Close shuts down the Timer. It rejects later schedules with ErrClosed, drops
// tasks that have not begun an execution, and blocks until executions that
// have begun return. Callers that Close concurrently all wait for that same
// completion, and the Timer cannot be reopened. A callback must not call Close
// on its own Timer.
func (t *Timer) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.closed = true
		for task := range t.tasks {
			if task.state == taskPending {
				task.discard()
			}
		}
	}
	for t.running > 0 {
		t.cond.Wait()
	}
}
