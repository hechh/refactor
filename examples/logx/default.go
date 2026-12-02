package logx

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
)

var (
	defaultMu    sync.Mutex
	defaultLog   *Logger
	defaultEntry atomic.Pointer[Entry]
	fallback     = &Entry{logger: slog.New(slog.NewTextHandler(os.Stderr, nil))}
)

// Init configures the process log. A second Init requires a completed Shutdown.
// Failed initialization leaves the current output unchanged.
func Init(cfg Config) error {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultLog != nil {
		return errors.New("logx is already initialized")
	}
	logger, err := New(cfg)
	if err != nil {
		return err
	}
	defaultLog = logger
	defaultEntry.Store(logger.Entry)
	return nil
}

// Shutdown switches package logging to stderr, then drains the process log.
// Stop business workers first. Independent New instances are unaffected.
func Shutdown(ctx context.Context) error {
	defaultMu.Lock()
	l := defaultLog
	if l == nil {
		defaultMu.Unlock()
		return nil
	}
	defaultEntry.Store(nil)
	defaultMu.Unlock()

	err := l.Shutdown(ctx)
	select {
	case <-l.done:
		defaultMu.Lock()
		if defaultLog == l {
			defaultLog = nil
		}
		defaultMu.Unlock()
	default:
		// 等待超时后仍保留默认实例，供后续调用继续等待。
	}
	return err
}

func SetLevel(level string) error {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultLog == nil {
		return errors.New("logx is not initialized")
	}
	return defaultLog.SetLevel(level)
}

func current() *Entry {
	if entry := defaultEntry.Load(); entry != nil {
		return entry
	}
	return fallback
}

func Debug(msg string, args ...any) {
	current().output(context.Background(), slog.LevelDebug, msg, args...)
}
func Info(msg string, args ...any) {
	current().output(context.Background(), slog.LevelInfo, msg, args...)
}
func Warn(msg string, args ...any) {
	current().output(context.Background(), slog.LevelWarn, msg, args...)
}
func Error(msg string, args ...any) {
	current().output(context.Background(), slog.LevelError, msg, args...)
}

func DebugContext(ctx context.Context, msg string, args ...any) {
	current().output(ctx, slog.LevelDebug, msg, args...)
}
func InfoContext(ctx context.Context, msg string, args ...any) {
	current().output(ctx, slog.LevelInfo, msg, args...)
}
func WarnContext(ctx context.Context, msg string, args ...any) {
	current().output(ctx, slog.LevelWarn, msg, args...)
}
func ErrorContext(ctx context.Context, msg string, args ...any) {
	current().output(ctx, slog.LevelError, msg, args...)
}

// With binds fields to the current output. Create entries after Init and stop
// using them before Shutdown; they do not follow later initialization changes.
func With(args ...any) *Entry      { return current().With(args...) }
func WithGroup(name string) *Entry { return current().WithGroup(name) }
