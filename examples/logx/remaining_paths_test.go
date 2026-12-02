// 同包测试用于控制未导出的并发和文件边界。
package logx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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

func TestLogxShutdown(t *testing.T) {
	t.Run("timeout_then_retry", func(t *testing.T) {
		l := &Logger{a: newAdmission(1, &bytes.Buffer{}, nil), done: make(chan struct{}), sink: &logSink{}}
		before := l.Dropped()
		ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer cancel()
		if err := l.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("关闭等待未返回截止错误：%v", err)
		}
		if got := l.Dropped(); got != before {
			t.Fatalf("等待超时改变了丢弃计数：原值 %d，现值 %d", before, got)
		}
		close(l.done)
		if err := l.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("concurrent", func(t *testing.T) {
		dir := t.TempDir()
		logger, err := New(Config{Dir: dir, Filename: "drain.log"})
		if err != nil {
			t.Fatal(err)
		}
		writer := blockedLogWriter{make(chan struct{}), make(chan struct{})}
		var release sync.Once
		defer func() { release.Do(func() { close(writer.release) }); _ = logger.Shutdown(context.Background()) }()
		logger.sink.console = writer
		logger.Info("accepted before close")
		awaitLogSignal(t, writer.entered)
		ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer cancel()
		if err := logger.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) || logger.Dropped() != 0 {
			t.Fatalf("关闭等待超时行为异常：%v，丢弃=%d", err, logger.Dropped())
		}
		logger.Info("rejected after close")
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- logger.Shutdown(t.Context()) }()
		}
		release.Do(func() { close(writer.release) })
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, "drain.log"))
		if err != nil || bytes.Count(data, []byte("accepted before close")) != 1 || bytes.Contains(data, []byte("rejected after close")) || bytes.Contains(data, []byte("log records dropped")) || logger.sink.file.file != nil {
			t.Fatalf("排空输出或资源关闭异常：%q，%v", data, err)
		}
	})
}

func TestLogxWriterRecovery(t *testing.T) {
	injected := errors.New("注入写入错误")
	for _, name := range []string{"tick_during_backoff", "zero_progress", "close_failure"} {
		t.Run(name, func(t *testing.T) {
			cfg, _, err := resolveConfig(Config{Dir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			file, err := newRollingFile(cfg, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			s, err := newLogSink(cfg, file, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			s.now = func() time.Time { return now }
			var got bytes.Buffer
			attempts := 0
			s.writeFile = func(p []byte) (int, error) {
				attempts++
				switch {
				case name == "zero_progress":
					return 0, nil
				case name == "close_failure":
					return 0, injected
				case attempts == 1:
					got.Write(p[:1])
					return 1, injected
				default:
					return got.Write(p)
				}
			}
			s.write(record{level: slog.LevelError, data: []byte("abc")})
			switch name {
			case "zero_progress":
				if attempts != 1 || !errors.Is(s.err(), io.ErrShortWrite) || s.buffer.String() != "abc" {
					t.Fatalf("零字节写入处理异常：attempts=%d，err=%v，buffer=%q", attempts, s.err(), s.buffer.String())
				}
			case "close_failure":
				s.close()
				if attempts != 2 || !errors.Is(s.err(), injected) || s.buffer.String() != "abc" {
					t.Fatalf("关闭持续写入失败的结果异常：attempts=%d，err=%v，buffer=%q", attempts, s.err(), s.buffer.String())
				}
			default:
				a := newAdmission(1, nil, nil)
				s.tick(a)
				if attempts != 1 || s.buffer.String() != "bc" {
					t.Fatalf("退避期间发生了写入：attempts=%d，buffer=%q", attempts, s.buffer.String())
				}
				now = now.Add(cfg.FlushInterval)
				s.tick(a)
				if attempts != 2 || got.String() != "abc" || s.buffer.Len() != 0 || s.err() != nil {
					t.Fatalf("恢复未从剩余字节继续：attempts=%d，got=%q，err=%v", attempts, got.String(), s.err())
				}
			}
		})
	}
}

type blockedLogWriter struct {
	entered chan struct{}
	release chan struct{}
}

func (w blockedLogWriter) Write(p []byte) (int, error) {
	close(w.entered)
	<-w.release
	return len(p), nil
}

func awaitLogSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("未收到预期同步信号")
	}
}

func TestLogxAdmissionNoWaiterSignalDoesNotLock(t *testing.T) {
	a := newAdmission(1, nil, nil)
	a.mu.Lock()
	defer a.mu.Unlock()
	done := make(chan struct{})
	go func() { a.signalSpace(); close(done) }()
	awaitLogSignal(t, done)
}

func TestLogxAdmissionExpiredWaitDoesNotTakeNewSpace(t *testing.T) {
	for range 64 {
		var stderr bytes.Buffer
		expired := make(chan time.Time, 1)
		entered, release := make(chan struct{}), make(chan struct{})
		a := newAdmission(1, &stderr, func() (<-chan time.Time, func()) {
			close(entered)
			<-release
			return expired, func() {}
		})
		_ = a.enqueue(t.Context(), slog.LevelInfo, []byte("first"))
		result := make(chan error, 1)
		go func() { result <- a.enqueue(t.Context(), slog.LevelWarn, []byte("expired")) }()
		awaitLogSignal(t, entered)
		expired <- time.Unix(1, 0)
		<-a.records()
		a.signalSpace()
		close(release)
		select {
		case err := <-result:
			if err != nil || a.dropped() != 1 || stderr.String() != "expired" || len(a.queue) != 0 {
				t.Fatalf("等待到期后仍占用空位：%v，丢弃=%d，回退=%q", err, a.dropped(), stderr.String())
			}
		case <-time.After(time.Second):
			t.Fatal("到期的接收未结束")
		}
		a.stop()
	}
}

func TestLogxAdmission(t *testing.T) {
	for _, name := range []string{"low", "space", "cancel", "expiry", "stop_while_waiting", "blocked_fallback"} {
		t.Run(name, func(t *testing.T) {
			expired := make(chan time.Time, 1)
			var stderr bytes.Buffer
			blocked := blockedLogWriter{make(chan struct{}), make(chan struct{})}
			var out io.Writer = &stderr
			if name == "blocked_fallback" {
				out = blocked
				defer close(blocked.release)
			}
			a := newAdmission(1, out, func() (<-chan time.Time, func()) { return expired, func() {} })
			defer a.stop()
			if err := a.enqueue(t.Context(), slog.LevelInfo, []byte("first")); err != nil {
				t.Fatal(err)
			}
			if name == "low" {
				if err := a.enqueue(t.Context(), slog.LevelInfo, []byte("drop")); err != nil || a.dropped() != 1 || stderr.Len() != 0 || len(a.queue) != 1 {
					t.Fatalf("低级别过载行为异常：%v", err)
				}
				return
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			observed := &observedContext{Context: ctx, entered: make(chan struct{})}
			data := []byte("queued")
			result := make(chan error, 1)
			go func() { result <- a.enqueue(observed, slog.LevelWarn, data) }()
			awaitLogSignal(t, observed.entered)
			switch name {
			case "space":
				<-a.records()
				a.signalSpace()
			case "cancel":
				cancel()
			case "expiry", "blocked_fallback":
				expired <- time.Unix(1, 0)
			case "stop_while_waiting":
				a.stop()
			}
			if name == "blocked_fallback" {
				awaitLogSignal(t, blocked.entered)
				stopped := make(chan struct{})
				go func() { a.stop(); close(stopped) }()
				awaitLogSignal(t, stopped)
				if a.dropped() != 1 {
					t.Fatal("降级未计入丢弃")
				}
				return
			}
			var err error
			select {
			case err = <-result:
			case <-time.After(2 * time.Second):
				t.Fatal("等待入队未结束")
			}
			switch name {
			case "space":
				data[0] = 'X'
				if err != nil || string((<-a.records()).data) != "queued" || a.dropped() != 0 || stderr.Len() != 0 {
					t.Fatalf("等待入队或字节所有权异常：%v", err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || a.dropped() != 1 || stderr.Len() != 0 || len(a.queue) != 1 {
					t.Fatalf("调用取消行为异常：%v", err)
				}
			case "expiry":
				if err != nil || a.dropped() != 1 || stderr.String() != "queued" || len(a.queue) != 1 {
					t.Fatalf("过期降级行为异常：%v", err)
				}
			case "stop_while_waiting":
				first := <-a.records()
				_, more := <-a.records()
				if !errors.Is(err, errAdmissionClosed) || string(first.data) != "first" || more || stderr.Len() != 0 || a.dropped() != 0 {
					t.Fatalf("关闭边界之后仍有接收副作用：%v", err)
				}
			}
		})
	}
}

func TestWaitingEnqueueAndShutdownCancellation(t *testing.T) {
	l := &Logger{a: newAdmission(1, &bytes.Buffer{}, nil), done: make(chan struct{}), sink: &logSink{}}
	_ = l.a.enqueue(t.Context(), slog.LevelInfo, nil)
	ctx := &observedContext{Context: t.Context(), entered: make(chan struct{})}
	finished := make(chan error, 1)
	go func() { finished <- l.a.enqueue(ctx, slog.LevelError, []byte("queued")) }()
	select {
	case <-ctx.entered:
	case <-time.After(time.Second):
		t.Fatal("enqueue did not wait")
	}
	<-l.a.records()
	l.a.signalSpace()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if string((<-l.a.records()).data) != "queued" || l.Dropped() != 0 {
		t.Fatal("waiting enqueue lost record")
	}
	_ = l.a.enqueue(t.Context(), slog.LevelInfo, nil)
	if err := l.a.enqueue(t.Context(), slog.LevelWarn, []byte("timeout fallback\n")); err != nil || l.Dropped() != 1 {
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
	f, err := newRollingFile(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, err := newLogSink(cfg, f, time.Now())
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
			f, err := newRollingFile(cfg, time.Date(2026, 1, 2, 0, 0, 0, 0, time.Local))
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
				f.renameArchive = func(string, string) error { return os.ErrNotExist }
			case "compression target":
				f.compressArchive = func(string) error { return os.ErrPermission }
			}
			if err := f.rotate(time.Now()); err == nil {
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
	f, err := newRollingFile(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.rotate(time.Now()); err != nil {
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
	if err := f.rotate(time.Now()); err == nil {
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
	f.statArchive = func(path string) (os.FileInfo, error) {
		if strings.HasSuffix(path, ".gz") {
			return nil, os.ErrPermission
		}
		return nil, os.ErrNotExist
	}
	f.rollIndex = 0
	if _, err := f.nextArchive("loop"); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("归档探测错误未报告：%v", err)
	}
	f.dir = filepath.Join(cfg.Dir, "missing")
	if err := f.cleanup(time.Now()); err == nil {
		t.Fatal("directory read error lost")
	}
	if err := compressFile(filepath.Join(cfg.Dir, "service_collision_0.log"), localGzipOps()); err != nil {
		t.Fatal(err)
	}
}

func TestSinkRecordsRotationAndCleanupErrors(t *testing.T) {
	for _, stage := range []string{"date", "size", "cleanup", "pending flush", "close"} {
		t.Run(stage, func(t *testing.T) {
			cfg := Config{Dir: t.TempDir(), Filename: "service.log", MaxSizeMB: 1, RollInterval: "date", FlushBatch: 100}
			f, err := newRollingFile(cfg, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			s, err := newLogSink(cfg, f, time.Now())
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
					s.now = func() time.Time { return time.Now().AddDate(0, 0, 1) }
				}
				if _, err := f.Write([]byte(payload)); err != nil {
					t.Fatal(err)
				}
				f.dir = block
				s.rotateIfNeeded()
			case "cleanup":
				f.dir = block
				s.now = func() time.Time { return time.Now().AddDate(0, 0, 1) }
				s.rotateIfNeeded()
			case "pending flush":
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				f.path = filepath.Join(block, "service.log")
				s.buffer.WriteString("pending")
				s.pending = 1
				s.now = func() time.Time { return time.Now().AddDate(0, 0, 1) }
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
	cfg, _, err := resolveConfig(Config{Dir: dir, Compress: true})
	if err != nil {
		t.Fatal(err)
	}
	now := old.AddDate(1, 0, 0)
	f, err := newRollingFile(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.statArchive = func(string) (os.FileInfo, error) { return nil, os.ErrPermission }
	if s, err := newLogSink(cfg, f, now); s != nil || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("启动轮转错误被忽略：%v", err)
	}
	if active, err := os.ReadFile(path); err != nil || string(active) != "stale" {
		t.Fatalf("启动轮转失败改变了活动记录：%q，%v", active, err)
	}
}

func TestArchiveNamespaceExhaustion(t *testing.T) {
	dir := t.TempDir()
	f := &rollingFile{dir: dir, base: "service", ext: ".log", statArchive: os.Stat}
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

func TestLogxRotationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int64
		want bool
	}{
		{"below", (1 << 20) - 1, false},
		{"equal", 1 << 20, true},
		{"above", (1 << 20) + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &rollingFile{maxBytes: 1 << 20, period: "00010101"}
			if got := f.needsRotation(time.Time{}, tc.n); got != tc.want {
				t.Fatalf("大小 %d 的轮转判定 = %t，预期 %t", tc.n, got, tc.want)
			}
		})
	}
}

func TestLogxRotationAcrossPeriods(t *testing.T) {
	for _, tc := range []struct {
		name, interval, oldPeriod, newPeriod string
		day, hour                            int
		empty                                bool
	}{
		{"hour", "hour", "2026123115", "2026123116", 31, 15, false},
		{"year", "date", "20261231", "20270101", 31, 23, false},
		{"empty_period", "hour", "2026123115", "2026123116", 31, 15, true},
		{"empty_period_day", "date", "20261231", "20270101", 31, 23, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zone := time.FixedZone("UTC+8", 8*60*60)
			now := time.Date(2026, 12, tc.day, tc.hour, 59, 59, 0, zone)
			cfg := Config{Dir: t.TempDir(), Filename: "service.log", RollInterval: tc.interval, FlushBatch: 1}
			f, err := newRollingFile(cfg, now)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			s, err := newLogSink(cfg, f, now)
			if err != nil {
				t.Fatal(err)
			}
			s.now = func() time.Time { return now }
			read := func(name, want string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(cfg.Dir, name))
				if err != nil || string(data) != want {
					t.Fatalf("%s = %q，预期 %q，err=%v", name, data, want, err)
				}
			}
			prefix := "service_" + tc.oldPeriod
			if !tc.empty {
				for _, name := range []string{prefix + "_0.log", prefix + "_1.log.gz"} {
					if err := os.WriteFile(filepath.Join(cfg.Dir, name), []byte("keep"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				s.write(record{data: []byte("old")})
			}
			now = now.Add(time.Second)
			s.write(record{data: []byte("new")})
			read("service.log", "new")
			if tc.empty {
				entries, err := os.ReadDir(cfg.Dir)
				if err != nil || len(entries) != 1 {
					t.Fatalf("空活动文件在切期时生成了归档：%v，%v", entries, err)
				}
				if tc.interval == "date" {
					now = now.AddDate(0, 0, 1)
				} else {
					now = now.Add(time.Hour)
				}
				s.write(record{data: []byte("next")})
				read("service_"+tc.newPeriod+"_0.log", "new")
				read("service.log", "next")
			} else {
				read(prefix+"_0.log", "keep")
				read(prefix+"_1.log.gz", "keep")
				read(prefix+"_2.log", "old")
			}
			if s.err() != nil {
				t.Fatal(s.err())
			}
		})
	}
}

func TestLogxRetentionBoundaries(t *testing.T) {
	now := time.Date(2028, 3, 1, 9, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	for _, tc := range []struct {
		name       string
		age, limit int
		offsets    []time.Duration
		want       string
	}{
		{"age", 1, 0, []time.Duration{-time.Second, 0, time.Second}, "12"},
		{"below_limit", 0, 2, []time.Duration{-time.Second}, "0"},
		{"at_limit", 0, 2, []time.Duration{-time.Second, 0}, "01"},
		{"above_limit", 0, 2, []time.Duration{-time.Second, 0, time.Second}, "12"},
		{"disabled", 0, 0, []time.Duration{-time.Second, 0, time.Second}, "012"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &rollingFile{dir: t.TempDir(), base: "service", ext: ".log", maxAgeDays: tc.age, maxBackups: tc.limit}
			for i, offset := range tc.offsets {
				path := filepath.Join(f.dir, fmt.Sprintf("service_20280229_%d.log", i))
				if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
				stamp := now.AddDate(0, 0, -1).Add(offset)
				if err := os.Chtimes(path, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			unrelated := filepath.Join(f.dir, "unrelated.log")
			if err := os.WriteFile(unrelated, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := f.cleanup(now); err != nil {
				t.Fatal(err)
			}
			var kept strings.Builder
			for i := range tc.offsets {
				data, err := os.ReadFile(filepath.Join(f.dir, fmt.Sprintf("service_20280229_%d.log", i)))
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil || string(data) != "original" {
					t.Fatalf("保留归档数据异常：%q，%v", data, err)
				}
				fmt.Fprint(&kept, i)
			}
			if data, err := os.ReadFile(unrelated); err != nil || string(data) != "keep" || kept.String() != tc.want {
				t.Fatalf("保留清理结果 = %q，预期 %q；无关文件 = %q，%v", kept.String(), tc.want, data, err)
			}
		})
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
	if err := f.cleanup(time.Now()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "service_other.txt")); err != nil || string(data) != "keep" {
		t.Fatal("cleanup deleted unrelated file", err)
	}
}
