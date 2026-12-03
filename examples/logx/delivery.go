package logx

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type record struct {
	level slog.Level
	data  []byte
}

type delivery struct {
	queue          chan record
	done           chan struct{}
	sink           *logSink
	closing        sync.RWMutex
	closed         bool
	droppedTotal   atomic.Uint64
	droppedPending atomic.Uint64
	once           sync.Once
}

func (l *delivery) dropped() uint64 {
	count := l.droppedTotal.Load()
	if l.sink != nil {
		count += l.sink.droppedTotal.Load()
	}
	return count
}

func (l *delivery) shutdown(ctx context.Context) error {
	l.once.Do(func() {
		l.closing.Lock()
		l.closed = true
		close(l.queue)
		l.closing.Unlock()
	})
	var err error
	select {
	case <-l.done:
		err = l.sink.err()
	case <-ctx.Done():
		l.recordDrop()
		return ctx.Err()
	}
	return err
}

func (l *delivery) enqueue(ctx context.Context, level slog.Level, data []byte) error {
	l.closing.RLock()
	defer l.closing.RUnlock()
	if l.closed {
		return errors.New("logger is closed")
	}

	item := record{level: level, data: append([]byte(nil), data...)}
	select {
	case l.queue <- item:
		return nil
	default:
	}

	if level < slog.LevelWarn {
		l.recordDrop()
		return nil
	}

	timer := time.NewTimer(defaultEnqueueTimeout)
	defer timer.Stop()
	select {
	case l.queue <- item:
		return nil
	case <-ctx.Done():
		l.recordDrop()
		return ctx.Err()
	case <-timer.C:
		l.recordDrop()
		_, _ = os.Stderr.Write(data)
		return nil
	}
}

func (l *delivery) recordDrop() {
	l.droppedTotal.Add(1)
	l.droppedPending.Add(1)
}

func (l *delivery) run() {
	defer close(l.done)
	ticker := time.NewTicker(l.sink.flushInterval)
	defer ticker.Stop()
	l.consume(ticker.C)
}

func (l *delivery) consume(ticks <-chan time.Time) {
	for {
		select {
		case item, ok := <-l.queue:
			if !ok {
				l.sink.flush()
				l.reportDropped()
				l.sink.close()
				return
			}
			l.sink.write(item)
		case <-ticks:
			l.sink.rotateIfNeeded()
			l.reportDropped()
			l.sink.flush()
		}
	}
}

func (l *delivery) reportDropped() {
	count := l.droppedPending.Swap(0) + l.sink.takeDropped()
	if !l.sink.reportDropped(count) {
		l.droppedPending.Add(count)
	}
}

func (l *delivery) finished() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}
