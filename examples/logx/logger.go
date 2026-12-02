package logx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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
	level          slog.LevelVar
	queue          chan record
	done           chan struct{}
	sink           *logSink
	closing        sync.RWMutex
	closed         bool
	droppedTotal   atomic.Uint64
	droppedPending atomic.Uint64
	once           sync.Once
}

var recordBufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func New(cfg Config) (*Logger, error) {
	applyDefaults(&cfg)
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return nil, err
	}
	if cfg.RollInterval != "date" && cfg.RollInterval != "hour" {
		return nil, fmt.Errorf("invalid log roll interval %q", cfg.RollInterval)
	}
	if cfg.Format != "text" && cfg.Format != "json" {
		return nil, fmt.Errorf("invalid log format %q", cfg.Format)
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
		queue: make(chan record, cfg.QueueSize),
		done:  make(chan struct{}),
		sink:  sink,
	}
	logger.level.Set(level)

	logger.Entry = &Entry{logger: slog.New(&asyncHandler{
		logger: logger,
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
	count := l.droppedTotal.Load()
	if l.sink != nil {
		count += l.sink.droppedTotal.Load()
	}
	return count
}

func (l *Logger) WriteFailures() uint64 { return l.sink.writeFailures.Load() }

func (l *Logger) Shutdown(ctx context.Context) error {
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

func (l *Logger) enqueue(ctx context.Context, level slog.Level, data []byte) error {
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

func (l *Logger) recordDrop() {
	l.droppedTotal.Add(1)
	l.droppedPending.Add(1)
}

func (l *Logger) run() {
	defer close(l.done)
	ticker := time.NewTicker(l.sink.flushInterval)
	defer ticker.Stop()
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
		case <-ticker.C:
			l.sink.rotateIfNeeded()
			l.reportDropped()
			l.sink.flush()
		}
	}
}

func (l *Logger) reportDropped() {
	count := l.droppedPending.Swap(0) + l.sink.droppedPending
	l.sink.droppedPending = 0
	if !l.sink.reportDropped(count) {
		l.droppedPending.Add(count)
	}
}

func applyDefaults(cfg *Config) {
	if cfg.Level == "" {
		cfg.Level = "info"
	}
	if cfg.Dir == "" {
		cfg.Dir = "logs"
	}
	if cfg.Filename == "" {
		cfg.Filename = "service.log"
	}
	if cfg.MaxSizeMB <= 0 {
		cfg.MaxSizeMB = DefaultMaxSizeMB
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = DefaultQueueSize
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}
	if cfg.FlushBatch <= 0 {
		cfg.FlushBatch = DefaultFlushBatch
	}
	if cfg.RollInterval == "" {
		cfg.RollInterval = "date"
	}
	if cfg.Format == "" {
		cfg.Format = "text"
	}
}

func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error", "err":
		return slog.LevelError, nil
	case "fatal":
		return LevelFatal, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level %q", raw)
	}
}
