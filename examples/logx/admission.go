package logx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

var errAdmissionClosed = errors.New("logger is closed")

type admission struct {
	mu       sync.Mutex
	queue    chan record
	space    chan struct{}
	closed   bool
	stderr   io.Writer
	deadline func() (<-chan time.Time, func())
	total    atomic.Uint64
	pending  atomic.Uint64
}

func newAdmission(size int, stderr io.Writer, deadline func() (<-chan time.Time, func())) *admission {
	if deadline == nil {
		deadline = func() (<-chan time.Time, func()) {
			timer := time.NewTimer(defaultEnqueueTimeout)
			return timer.C, func() { timer.Stop() }
		}
	}
	return &admission{queue: make(chan record, size), stderr: stderr, deadline: deadline}
}

func (a *admission) enqueue(ctx context.Context, level slog.Level, data []byte) error {
	var deadline <-chan time.Time
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return errAdmissionClosed
		}
		// 只有持锁的接收者能填入队列，后台只会腾出空位。
		if len(a.queue) < cap(a.queue) {
			a.queue <- record{level: level, data: bytes.Clone(data)}
			a.mu.Unlock()
			return nil
		}
		if level < slog.LevelWarn {
			a.recordDrop()
			a.mu.Unlock()
			return nil
		}
		if a.space == nil {
			a.space = make(chan struct{})
		}
		space := a.space
		a.mu.Unlock()

		if deadline == nil {
			var stop func()
			deadline, stop = a.deadline()
			defer stop()
		}
		var fallback bool
		var err error
		select {
		case <-space:
			continue
		case <-ctx.Done():
			err = ctx.Err()
		case <-deadline:
			fallback = true
		}
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return errAdmissionClosed
		}
		a.recordDrop()
		a.mu.Unlock()
		if fallback {
			_, _ = a.stderr.Write(data)
		}
		return err
	}
}

func (a *admission) records() <-chan record { return a.queue }

func (a *admission) signalSpace() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed && a.space != nil {
		close(a.space)
		a.space = nil
	}
}

func (a *admission) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.closed = true
		close(a.queue)
		if a.space != nil {
			close(a.space)
			a.space = nil
		}
	}
}

func (a *admission) recordDrop() {
	a.total.Add(1)
	a.pending.Add(1)
}

func (a *admission) dropped() uint64 { return a.total.Load() }

func (a *admission) takePending() uint64 { return a.pending.Swap(0) }

func (a *admission) restorePending(n uint64) { a.pending.Add(n) }
