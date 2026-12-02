// 同包测试用于阻塞默认实例的后台写入并验证关闭期归属。
package logx

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestDefaultLifecycle(t *testing.T) {
	before := slog.Default()
	dir := t.TempDir()
	cfg := Config{Dir: dir, Filename: "runtime.log", Format: "json", Level: "debug", AddSource: true}
	if err := Init(Config{Format: "invalid"}); err == nil {
		t.Fatal("invalid configuration accepted")
	}
	if err := Init(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background()) })
	if err := Init(cfg); err == nil {
		t.Fatal("duplicate initialization accepted")
	}
	independent, err := New(Config{Dir: dir, Filename: "events.log", Format: "json", AddSource: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = independent.Shutdown(context.Background()) })

	_, _, globalLine, _ := runtime.Caller(0)
	Info("global source", "account_id", "player")
	bound := With("module", "account").WithGroup("request")
	_, _, boundLine, _ := runtime.Caller(0)
	bound.WarnContext(t.Context(), "bound source", "id", 42)
	_, _, instanceLine, _ := runtime.Caller(0)
	independent.Info("instance source")
	Debug("debug")
	Warn("warn")
	Error("error")
	DebugContext(t.Context(), "debug context")
	InfoContext(t.Context(), "info context")
	WarnContext(t.Context(), "warn context")
	ErrorContext(t.Context(), "error context")
	if err := SetLevel("error"); err != nil {
		t.Fatal(err)
	}
	Info("filtered")
	bound.Warn("also filtered")
	Error("after level change")
	if err := Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := SetLevel("info"); err == nil {
		t.Fatal("level changed without initialization")
	}
	independent.Info("independent after shutdown")
	if err := independent.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if slog.Default() != before {
		t.Fatal("logx changed the standard logger")
	}

	records := readRecords(t, filepath.Join(dir, "runtime.log"))
	if len(records) != 10 {
		t.Fatalf("unexpected record count: %d", len(records))
	}
	assertSource(t, records[0], globalLine+1)
	assertSource(t, records[1], boundLine+1)
	if records[0]["account_id"] != "player" || records[1]["module"] != "account" {
		t.Fatalf("missing fields: %v", records[:2])
	}
	if records[1]["request"].(map[string]any)["id"] != float64(42) {
		t.Fatalf("missing group: %v", records[1])
	}
	events := readRecords(t, filepath.Join(dir, "events.log"))
	if len(events) != 2 || events[1]["msg"] != "independent after shutdown" {
		t.Fatalf("independent log affected by default shutdown: %v", events)
	}
	assertSource(t, events[0], instanceLine+1)

	cfg.Filename = "reinitialized.log"
	if err := Init(cfg); err != nil {
		t.Fatal(err)
	}
	Info("reinitialized")
	if err := Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(t, filepath.Join(dir, cfg.Filename)); len(got) != 1 || got[0]["msg"] != "reinitialized" {
		t.Fatalf("reinitialization failed: %v", got)
	}
}

func TestInitRejectsDuringActiveShutdown(t *testing.T) {
	dir := t.TempDir()
	if err := Init(Config{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	writer := blockedLogWriter{make(chan struct{}), make(chan struct{})}
	defer func() { _ = Shutdown(context.Background()) }()
	defer close(writer.release)
	defaultLog.sink.console = writer
	Info("drain")
	awaitLogSignal(t, writer.entered)
	ctx := &observedContext{Context: t.Context(), entered: make(chan struct{})}
	go func() { _ = Shutdown(ctx) }()
	awaitLogSignal(t, ctx.entered)
	candidate := filepath.Join(dir, "next")
	result := make(chan error, 1)
	go func() { result <- Init(Config{Dir: candidate}) }()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("排空期间允许了重叠初始化")
		}
	case <-time.After(time.Second):
		t.Fatal("排空期间初始化未立即拒绝")
	}
	if _, err := os.Stat(candidate); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("重叠初始化创建了资源：%v", err)
	}
}

func TestLogxDefaultLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := Init(Config{Dir: dir, Format: "json"}); err != nil {
		t.Fatal(err)
	}
	writer := blockedLogWriter{make(chan struct{}), make(chan struct{})}
	var release sync.Once
	defer func() { release.Do(func() { close(writer.release) }); _ = Shutdown(context.Background()) }()
	defaultLog.sink.console = writer
	old := With("bound", true)
	old.Info("before close")
	awaitLogSignal(t, writer.entered)
	candidate := Config{Dir: filepath.Join(dir, "next"), Format: "json"}
	reject := func() {
		t.Helper()
		if err := Init(candidate); err == nil {
			t.Fatal("重叠初始化未被拒绝")
		}
		if _, err := os.Stat(candidate.Dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("重叠初始化创建了资源：%v", err)
		}
	}
	reject()
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	if err := Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) || current() != fallback {
		t.Fatalf("等待超时未切回标准错误：%v", err)
	}
	reject()
	release.Do(func() { close(writer.release) })
	if err := Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := Init(candidate); err != nil {
		t.Fatal(err)
	}
	old.Info("must not migrate")
	Info("new owner")
	if err := Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(t, filepath.Join(candidate.Dir, "service.log")); len(got) != 1 || got[0]["msg"] != "new owner" {
		t.Fatalf("旧条目迁移到了新实例：%v", got)
	}
}

func TestDefaultConcurrentShutdown(t *testing.T) {
	if err := Init(Config{Dir: t.TempDir(), Format: "json"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Shutdown(context.Background()) })
	var workers sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		workers.Go(func() {
			<-start
			for range 20 {
				Debug("concurrent writer")
				_ = SetLevel("info")
			}
		})
	}
	close(start)
	if err := Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	workers.Wait()
}

func assertSource(t *testing.T, record map[string]any, line int) {
	t.Helper()
	source := record["source"].(map[string]any)
	if filepath.Base(source["file"].(string)) != "default_test.go" || source["line"] != float64(line) {
		t.Fatalf("source does not point to caller: %v, want line %d", source, line)
	}
}
