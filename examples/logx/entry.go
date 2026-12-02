package logx

import (
	"context"
	"log/slog"
	"runtime"
	"time"
)

// Entry writes to a logger with optional fixed fields. It does not own resources.
type Entry struct {
	logger *slog.Logger
}

func (e *Entry) Debug(msg string, args ...any) {
	e.output(context.Background(), slog.LevelDebug, msg, args...)
}
func (e *Entry) Info(msg string, args ...any) {
	e.output(context.Background(), slog.LevelInfo, msg, args...)
}
func (e *Entry) Warn(msg string, args ...any) {
	e.output(context.Background(), slog.LevelWarn, msg, args...)
}
func (e *Entry) Error(msg string, args ...any) {
	e.output(context.Background(), slog.LevelError, msg, args...)
}

func (e *Entry) DebugContext(ctx context.Context, msg string, args ...any) {
	e.output(ctx, slog.LevelDebug, msg, args...)
}
func (e *Entry) InfoContext(ctx context.Context, msg string, args ...any) {
	e.output(ctx, slog.LevelInfo, msg, args...)
}
func (e *Entry) WarnContext(ctx context.Context, msg string, args ...any) {
	e.output(ctx, slog.LevelWarn, msg, args...)
}
func (e *Entry) ErrorContext(ctx context.Context, msg string, args ...any) {
	e.output(ctx, slog.LevelError, msg, args...)
}

func (e *Entry) With(args ...any) *Entry      { return &Entry{logger: e.logger.With(args...)} }
func (e *Entry) WithGroup(name string) *Entry { return &Entry{logger: e.logger.WithGroup(name)} }

func (e *Entry) output(ctx context.Context, level slog.Level, msg string, args ...any) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.logger.Enabled(ctx, level) {
		return
	}
	// Skip this helper and the public method so source points to the caller.
	var pcs [1]uintptr
	runtime.Callers(3, pcs[:])
	record := slog.NewRecord(time.Now(), level, msg, pcs[0])
	record.Add(args...)
	_ = e.logger.Handler().Handle(ctx, record)
}
