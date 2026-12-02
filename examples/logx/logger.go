package logx

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"example.com/logx/internal/rollingfile"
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

	now := time.Now()
	rollingFile, err := openRollingFile(cfg, now)
	if err != nil {
		return nil, err
	}
	sink, err := newLogSink(cfg, rollingFile, now)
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
	go sink.run(logger.a, logger.done)
	return logger, nil
}

func openRollingFile(cfg Config, now time.Time) (*rollingfile.File, error) {
	return rollingfile.Open(rollingfile.Options{
		Dir: cfg.Dir, Filename: cfg.Filename, RollInterval: cfg.RollInterval,
		MaxSizeMB: cfg.MaxSizeMB, MaxBackups: cfg.MaxBackups, MaxAgeDays: cfg.MaxAgeDays, Compress: cfg.Compress,
	}, now)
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
