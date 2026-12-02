// 本文件为白盒测试：需要访问包内未导出的写入、轮转与重试状态，按 code-standards §2 的例外保留在包内。
package logx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type observedContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *observedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

type failedWriter struct{ err error }

func (w failedWriter) Write([]byte) (int, error) { return 0, w.err }

func TestWaitingEnqueueAndShutdownCancellation(t *testing.T) {
	l := &Logger{queue: make(chan record, 1), done: make(chan struct{}), sink: &logSink{}}
	l.queue <- record{}
	ctx := &observedContext{Context: t.Context(), entered: make(chan struct{})}
	finished := make(chan error, 1)
	go func() { finished <- l.enqueue(ctx, slog.LevelError, []byte("queued")) }()
	select {
	case <-ctx.entered:
	case <-time.After(time.Second):
		t.Fatal("enqueue did not wait")
	}
	<-l.queue
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if string((<-l.queue).data) != "queued" || l.Dropped() != 0 {
		t.Fatal("waiting enqueue lost record")
	}
	l.queue <- record{}
	if err := l.enqueue(t.Context(), slog.LevelWarn, []byte("timeout fallback\n")); err != nil || l.Dropped() != 1 {
		t.Fatal("timeout drop not counted", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.Shutdown(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal("shutdown cancellation lost", err)
	}
	close(l.done)
	if err := l.Shutdown(t.Context()); err != nil {
		t.Fatal("subsequent shutdown failed", err)
	}
}

func TestHandlerAndConsoleErrors(t *testing.T) {
	injected := errors.New("injected writer error")
	h := &textHandler{writer: failedWriter{injected}}
	if !h.Enabled(t.Context(), slog.LevelDebug) {
		t.Fatal("nil level should enable all records")
	}
	if err := h.Handle(t.Context(), slog.NewRecord(time.Now(), slog.LevelError, "message", 0)); !errors.Is(err, injected) {
		t.Fatal("writer error lost", err)
	}
	var buffer bytes.Buffer
	writeTextAttr(&buffer, nil, slog.Attr{})
	if buffer.Len() != 0 {
		t.Fatal("empty attribute written")
	}
	for level, want := range map[slog.Level]string{slog.LevelDebug: "DEBUG", slog.LevelError: "ERROR", slog.LevelInfo + 1: "INFO+1"} {
		if got := textLevel(level); got != want {
			t.Fatalf("level = %q, want %q", got, want)
		}
	}
	a := &asyncHandler{}
	if a.WithGroup("") != a {
		t.Fatal("empty group should preserve handler")
	}
	cfg := Config{Dir: t.TempDir(), Filename: "service.log", RollInterval: "date", Console: true, FlushBatch: 1}
	f, err := newRollingFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newLogSink(cfg, f)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if s.console != os.Stdout {
		t.Fatal("console destination not configured")
	}
	s.console = failedWriter{injected}
	s.write(record{data: []byte("file survives console failure\n")})
	if !errors.Is(s.err(), injected) || s.writeFailures.Load() != 1 {
		t.Fatal("console failure not recorded")
	}
	data, err := os.ReadFile(f.path)
	if err != nil || string(data) != "file survives console failure\n" {
		t.Fatal("console failure prevented file output", err)
	}
	s.recordError(nil)
	if s.writeFailures.Load() != 1 {
		t.Fatal("nil error counted")
	}
}

func TestRotationFailurePathsRecover(t *testing.T) {
	for _, stage := range []string{"closed handle", "missing source", "compression target"} {
		t.Run(stage, func(t *testing.T) {
			cfg := Config{Dir: t.TempDir(), Filename: "service.log", RollInterval: "date", Compress: stage == "compression target"}
			f, err := newRollingFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.Write([]byte("original\n")); err != nil {
				t.Fatal(err)
			}
			switch stage {
			case "closed handle":
				if err := f.file.Close(); err != nil {
					t.Fatal(err)
				}
			case "missing source":
				// Windows 不允许删除仍被打开的句柄：先关闭并置空，rotate 会在 rename 阶段报告文件缺失。
				if err := f.file.Close(); err != nil {
					t.Fatal(err)
				}
				f.file = nil
				if err := os.Remove(f.path); err != nil {
					t.Fatal(err)
				}
			case "compression target":
				if err := os.Symlink(filepath.Join(cfg.Dir, "missing", "archive.gz"), filepath.Join(cfg.Dir, "service_failure_0.log.gz")); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.rotate("failure"); err == nil {
				t.Fatal("rotation failure not reported")
			}
			if _, err := f.Write([]byte("recovered\n")); err != nil {
				t.Fatal("rotation did not reopen file", err)
			}
		})
	}
}

func TestEmptyRotationArchiveCollisionsAndDirectoryErrors(t *testing.T) {
	cfg := Config{Dir: t.TempDir(), Filename: "service.log", RollInterval: "date"}
	f, err := newRollingFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.rotate("empty"); err != nil {
		t.Fatal("empty file not reopened", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal("close should be idempotent", err)
	}
	original := f.path
	f.path = filepath.Join(original, "not-a-directory")
	if err := f.rotate("empty"); err == nil {
		t.Fatal("empty rotate reopen error lost")
	}
	f.path = original
	for _, name := range []string{"service_collision_0.log", "service_collision_1.log.gz"} {
		if err := os.WriteFile(filepath.Join(cfg.Dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.rollIndex = 0
	path, err := f.nextArchive("collision")
	if err != nil || filepath.Base(path) != "service_collision_2.log" {
		t.Fatal(path, err)
	}
	loop := filepath.Join(cfg.Dir, "service_loop_0.log.gz")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	f.rollIndex = 0
	if _, err := f.nextArchive("loop"); err == nil {
		t.Fatal("gzip stat error lost")
	}
	f.dir = filepath.Join(cfg.Dir, "missing")
	if err := f.cleanup(); err == nil {
		t.Fatal("directory read error lost")
	}
	if err := compressFile(filepath.Join(cfg.Dir, "service_collision_0.log")); err != nil {
		t.Fatal(err)
	}
}

func TestSinkRecordsRotationAndCleanupErrors(t *testing.T) {
	for _, stage := range []string{"date", "size", "cleanup", "pending flush", "close"} {
		t.Run(stage, func(t *testing.T) {
			cfg := Config{Dir: t.TempDir(), Filename: "service.log", MaxSizeMB: 1, RollInterval: "date", FlushBatch: 100}
			f, err := newRollingFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			s, err := newLogSink(cfg, f)
			if err != nil {
				t.Fatal(err)
			}
			defer s.close()
			block := filepath.Join(cfg.Dir, "block")
			if err := os.WriteFile(block, nil, 0600); err != nil {
				t.Fatal(err)
			}
			switch stage {
			case "date", "size":
				payload := "x"
				if stage == "size" {
					payload = strings.Repeat("x", 1<<20)
				} else {
					s.period = "old"
				}
				if _, err := f.Write([]byte(payload)); err != nil {
					t.Fatal(err)
				}
				f.dir = block
				s.rotateIfNeeded()
			case "cleanup":
				f.dir = block
				s.period = "old"
				s.rotateIfNeeded()
			case "pending flush":
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				f.path = filepath.Join(block, "service.log")
				s.buffer.WriteString("pending")
				s.pending = 1
				s.period = "old"
				s.rotateIfNeeded()
				if s.buffer.String() != "pending" {
					t.Fatal("rotation discarded unwritten data")
				}
			case "close":
				if err := f.file.Close(); err != nil {
					t.Fatal(err)
				}
				s.close()
			}
			if s.err() == nil || s.writeFailures.Load() == 0 {
				t.Fatal("sink failure not observable")
			}
		})
	}
}

func TestStaleLogRotationFailureRejectsNewLogger(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service.log")
	if err := os.WriteFile(path, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	// A symlink loop produces a deterministic non-ENOENT archive stat error.
	loop := filepath.Join(dir, "service_20200101_0.log")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	if l, err := New(Config{Dir: dir, Compress: true}); err == nil {
		shutdownLogger(t, l)
		t.Fatal("stale rotation error ignored")
	}
}

func TestArchiveNamespaceExhaustion(t *testing.T) {
	dir := t.TempDir()
	f := &rollingFile{dir: dir, base: "service", ext: ".log"}
	for i := range 10000 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("service_full_%d.log", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.nextArchive("full"); err == nil || !strings.Contains(err.Error(), "name space exhausted") {
		t.Fatal("archive collision limit not enforced", err)
	}
	if f.rollIndex != 10000 {
		t.Fatal("archive search did not stop at bounded limit", f.rollIndex)
	}
}

func TestDefaultsAndCleanupIgnoreUnrelatedFiles(t *testing.T) {
	var cfg Config
	applyDefaults(&cfg)
	if cfg.Dir != "logs" || cfg.Filename != "service.log" || cfg.Format != "text" || cfg.RollInterval != "date" {
		t.Fatalf("defaults = %+v", cfg)
	}
	dir := t.TempDir()
	f := &rollingFile{dir: dir, base: "service", ext: ".log", maxBackups: 1, maxAgeDays: 1}
	if err := os.Mkdir(filepath.Join(dir, "service_directory.log"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "service_other.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.cleanup(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "service_other.txt")); err != nil || string(data) != "keep" {
		t.Fatal("cleanup deleted unrelated file", err)
	}
}
