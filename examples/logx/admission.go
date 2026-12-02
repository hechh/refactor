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
	mu       sync.RWMutex
	queue    chan record
	space    atomic.Pointer[chan struct{}]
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
	var expired bool
	for {
		a.mu.RLock()
		if a.closed {
			a.mu.RUnlock()
			return errAdmissionClosed
		}
		if deadline != nil {
			select {
			case <-deadline:
				expired = true
			default:
			}
			err := ctx.Err()
			if err != nil || expired {
				a.recordDrop()
				a.mu.RUnlock()
				if err == nil {
					_, _ = a.stderr.Write(data)
				}
				return err
			}
		}
		if a.offer(level, data) {
			a.mu.RUnlock()
			return nil
		}
		if level < slog.LevelWarn {
			a.recordDrop()
			a.mu.RUnlock()
			return nil
		}
		var space *chan struct{}
		for space == nil {
			space = a.space.Load()
			if space == nil {
				ch := make(chan struct{})
				if a.space.CompareAndSwap(nil, &ch) {
					space = &ch
				}
			}
		}
		// 发布等待信号后重查容量，避免错过注册前腾出的空位。
		ready := len(a.queue) < cap(a.queue)
		a.mu.RUnlock()
		if deadline == nil {
			var stop func()
			deadline, stop = a.deadline()
			defer stop()
		}
		if ready {
			continue
		}
		select {
		case <-*space:
		case <-ctx.Done():
		case <-deadline:
			expired = true
		}
	}
}

func (a *admission) offer(level slog.Level, data []byte) bool {
	select {
	case a.queue <- record{level: level, data: bytes.Clone(data)}:
		return true
	default:
		return false
	}
}

func (a *admission) records() <-chan record { return a.queue }

func (a *admission) signalSpace() {
	if wait := a.space.Load(); wait != nil && a.space.CompareAndSwap(wait, nil) {
		close(*wait)
	}
}

func (a *admission) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.closed = true
		close(a.queue)
		a.signalSpace()
	}
}

func (a *admission) recordDrop() {
	a.total.Add(1)
	a.pending.Add(1)
}

func (a *admission) dropped() uint64 { return a.total.Load() }

func (a *admission) takePending() uint64 { return a.pending.Swap(0) }

func (a *admission) restorePending(n uint64) { a.pending.Add(n) }
