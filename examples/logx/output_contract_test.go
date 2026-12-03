// 白盒测试：需要控制定时信号、轮转时点和底层部分写入。
package logx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSinkFlushRetriesOnlyUnwrittenBytes(t *testing.T) {
	s := &logSink{flushInterval: time.Hour, pending: 1, failureActive: true}
	s.buffer.WriteString("message\n")
	var target bytes.Buffer
	partialErr := errors.New("partial write")
	s.flushTo(func(data []byte) (int, error) {
		n, _ := target.Write(data[:3])
		return n, partialErr
	})
	if s.buffer.String() != "sage\n" || !errors.Is(s.err(), partialErr) || s.writeFailures.Load() != 1 {
		t.Fatalf("部分写入后的状态不符：剩余=%q，错误=%v", s.buffer.String(), s.err())
	}
	s.flushTo(target.Write)
	if target.String() != "message\n" || s.buffer.Len() != 0 || s.pending != 0 || s.err() != nil {
		t.Fatalf("恢复后输出=%q，剩余=%q，错误=%v", target.String(), s.buffer.String(), s.err())
	}
}

func TestSinkFlushAtBatchThresholdOrError(t *testing.T) {
	for _, tc := range []struct {
		name  string
		batch int
		level slog.Level
	}{
		{"批次达到阈值", 2, slog.LevelInfo},
		{"错误提前刷写", 3, slog.LevelError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newOutputFixture(t, tc.batch, "date")
			s.write(record{level: slog.LevelInfo, data: []byte("first\n")})
			assertOutputFile(t, s.file.path, "")
			s.write(record{level: tc.level, data: []byte("second\n")})
			assertOutputFile(t, s.file.path, "first\nsecond\n")
		})
	}
}

func TestSinkFlushOnWorkerTick(t *testing.T) {
	s := newOutputFixture(t, 10, "date")
	s.write(record{data: []byte("buffered\n")})
	assertOutputFile(t, s.file.path, "")
	d := &delivery{queue: make(chan record), sink: s}
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); d.consume(ticks) }()
	defer func() { close(d.queue); <-done }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// 第二次交接只有在上一次刷写结束并回到选择循环后才能发生。
	for range 2 {
		select {
		case ticks <- time.Time{}:
		case <-ctx.Done():
			t.Fatalf("等待定时刷写：%v", ctx.Err())
		}
	}
	assertOutputFile(t, s.file.path, "buffered\n")
}

func TestSinkHourRotationUsesCurrentPeriod(t *testing.T) {
	s := newOutputFixture(t, 1, "hour")
	s.write(record{data: []byte("previous hour\n")})
	s.period, s.file.date = "2020123123", "2020123123"
	archive := filepath.Join(s.file.dir, "service_2020123123_0.log")
	s.rotateAt(time.Date(2020, 12, 31, 23, 59, 59, 0, time.Local))
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatalf("同周期不应归档：%v", err)
	}
	s.rotateAt(time.Date(2021, 1, 1, 0, 0, 0, 0, time.Local))
	assertOutputFile(t, archive, "previous hour\n")
	assertOutputFile(t, s.file.path, "")
}

func newOutputFixture(t *testing.T, batch int, interval string) *logSink {
	t.Helper()
	cfg := Config{Dir: t.TempDir(), Filename: "service.log", Format: "text", FlushBatch: batch, FlushInterval: time.Hour, RollInterval: interval}
	f, err := newRollingFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	s, err := newLogSink(cfg, f)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func assertOutputFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("文件内容=%q，预期=%q，错误=%v", got, want, err)
	}
}
