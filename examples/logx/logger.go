package logx

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
)

const LevelFatal = slog.LevelError + 4

const maxBufferedBytes = 4 << 20

type Logger struct {
	*Entry
	level    slog.LevelVar
	delivery delivery
}

var recordBufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func New(cfg Config) (*Logger, error) {
	level, err := normalizeConfig(&cfg)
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
	logger := &Logger{delivery: delivery{
		queue: make(chan record, cfg.QueueSize),
		done:  make(chan struct{}),
		sink:  sink,
	}}
	logger.level.Set(level)

	logger.Entry = &Entry{logger: slog.New(&asyncHandler{
		deliver: logger.delivery.enqueue,
		format:  cfg.Format,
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
	go logger.delivery.run()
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

func (l *Logger) Dropped() uint64 { return l.delivery.dropped() }

func (l *Logger) WriteFailures() uint64 { return l.delivery.sink.writeFailures.Load() }

func (l *Logger) Shutdown(ctx context.Context) error { return l.delivery.shutdown(ctx) }

func (l *Logger) finished() bool { return l.delivery.finished() }
