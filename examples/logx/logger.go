package logx

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

const LevelFatal = slog.LevelError + 4

const maxBufferedBytes = 4 << 20

type record struct {
	level slog.Level
	data  []byte
}

type Logger struct {
	*Entry
	level slog.LevelVar
	a     *admission
	done  chan struct{}
	sink  *logSink
}

var recordBufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func New(cfg Config) (*Logger, error) {
	cfg, level, err := resolveConfig(cfg)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Dir, 0755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	rollingFile, err := newRollingFile(cfg)
	if err != nil {
		return nil, err
	}
	sink, err := newLogSink(cfg, rollingFile)
	if err != nil {
		_ = rollingFile.Close()
		return nil, err
	}
	logger := &Logger{
		a:    newAdmission(cfg.QueueSize, os.Stderr, nil),
		done: make(chan struct{}),
		sink: sink,
	}
	logger.level.Set(level)

	logger.Entry = &Entry{logger: slog.New(&asyncHandler{
		submit: logger.a.enqueue,
		format: cfg.Format,
		options: slog.HandlerOptions{
			AddSource: cfg.AddSource,
			Level:     &logger.level,
			ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
				if attr.Key == slog.LevelKey && attr.Value.Any() == LevelFatal {
					return slog.String(slog.LevelKey, "FATAL")
				}
				return attr
			},
		},
	})}
	go logger.run()
	return logger, nil
}

func (l *Logger) Slog() *slog.Logger { return l.Entry.logger }

func (l *Logger) SetLevel(level string) error {
	parsed, err := parseLevel(level)
	if err != nil {
		return err
	}
	l.level.Set(parsed)
	return nil
}

func (l *Logger) Level() slog.Level { return l.level.Level() }

func (l *Logger) Dropped() uint64 {
	var count uint64
	if l.a != nil {
		count = l.a.dropped()
	}
	if l.sink != nil {
		count += l.sink.droppedTotal.Load()
	}
	return count
}

func (l *Logger) WriteFailures() uint64 { return l.sink.writeFailures.Load() }

func (l *Logger) Shutdown(ctx context.Context) error {
	l.a.stop()
	select {
	case <-l.done:
		return l.sink.err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Logger) run() {
	defer close(l.done)
	ticker := time.NewTicker(l.sink.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case item, ok := <-l.a.records():
			if !ok {
				l.sink.flush()
				l.reportDropped()
				l.sink.close()
				return
			}
			l.a.signalSpace()
			l.sink.write(item)
		case <-ticker.C:
			l.sink.rotateIfNeeded()
			l.reportDropped()
			l.sink.flush()
		}
	}
}

func (l *Logger) reportDropped() {
	count := l.a.takePending() + l.sink.droppedPending
	l.sink.droppedPending = 0
	if !l.sink.reportDropped(count) {
		l.a.restorePending(count)
	}
}
