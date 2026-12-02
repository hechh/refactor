// 同包测试用于注入未导出的接收与文件故障。
package logx

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQueueOverflowCancellationAndClosed(t *testing.T) {
	l := &Logger{a: newAdmission(1, nil, nil)}
	_ = l.a.enqueue(t.Context(), slog.LevelInfo, nil)
	if err := l.a.enqueue(t.Context(), slog.LevelInfo, []byte("drop")); err != nil || l.Dropped() != 1 {
		t.Fatal("low-level drop", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.a.enqueue(ctx, slog.LevelError, []byte("cancelled")); !errors.Is(err, context.Canceled) || l.Dropped() != 2 {
		t.Fatal("cancelled error was not counted", err, l.Dropped())
	}
	l.a.stop()
	if err := l.a.enqueue(t.Context(), slog.LevelInfo, nil); err == nil {
		t.Fatal("enqueue after shutdown")
	}
}

func TestSinkRecoversWithoutLosingPendingBytes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dir: dir, Filename: "service.log", Format: "text", FlushBatch: 100, FlushInterval: time.Hour, RollInterval: "date"}
	f, err := newRollingFile(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sink, err := newLogSink(cfg, f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer sink.close()
	sink.write(record{level: slog.LevelInfo, data: []byte("pending\n")})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	sink.flush()
	sink.flush()
	if sink.buffer.String() != "pending\n" || sink.pending != 1 || sink.writeFailures.Load() != 2 || sink.err() == nil {
		t.Fatal("write failure lost pending data or error accounting")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	sink.flush()
	if sink.buffer.Len() != 0 || sink.pending != 0 || sink.failureActive {
		t.Fatal("sink did not recover")
	}
	data, err := os.ReadFile(f.path)
	if err != nil || string(data) != "pending\n" {
		t.Fatal(string(data), err)
	}
}

func TestRotationCompressionCleanupAndFailureRecovery(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Dir: dir, Filename: "service.log", MaxSizeMB: 1, RollInterval: "hour", Compress: true, MaxBackups: 2, MaxAgeDays: 1}
	f, err := newRollingFile(cfg, time.Date(2026, 1, 1, 1, 0, 0, 0, time.Local))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write([]byte("original\n")); err != nil {
		t.Fatal(err)
	}
	if err := f.rotate(time.Now()); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "service_2026010101_0.log.gz")
	input, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(input)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(gz)
	_ = gz.Close()
	_ = input.Close()
	if err != nil || string(data) != "original\n" {
		t.Fatal("compressed data", err)
	}
	for i, name := range []string{"service_old_1.log", "service_recent_1.log", "service_recent_2.log", "service_recent_3.log"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-time.Duration(10-i) * time.Hour)
		if i == 0 {
			when = time.Now().Add(-48 * time.Hour)
		}
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.cleanup(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "service_old_1.log")); !os.IsNotExist(err) {
		t.Fatal("expired backup retained")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	backups := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "service_") {
			backups++
		}
	}
	if backups != 2 {
		t.Fatal("backup count", backups)
	}
	if _, err := f.Write([]byte("before")); err != nil {
		t.Fatal(err)
	}
	originalDir := f.dir
	block := filepath.Join(dir, "not-directory")
	if err := os.WriteFile(block, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.dir = block
	if err := f.rotate(time.Now()); err == nil {
		t.Fatal("invalid archive directory accepted")
	}
	f.dir = originalDir
	if _, err := f.Write([]byte("after")); err != nil {
		t.Fatal("rotation failure left active file unusable", err)
	}
	if periodKey(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC), "hour") != "2026010203" {
		t.Fatal("hour period")
	}
}

func TestCompressionFailureDoesNotLeavePartialArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "directory")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := compressFile(path); err == nil {
		t.Fatal("directory compression succeeded")
	}
	if _, err := os.Stat(path + ".gz"); !os.IsNotExist(err) {
		t.Fatal("partial gzip retained")
	}
	if err := compressFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing source")
	}
}

func TestDroppedFormatLevelsAndTextValues(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		cfg := Config{Dir: t.TempDir(), Filename: "service.log", Format: format, FlushBatch: 1, FlushInterval: time.Hour, RollInterval: "date"}
		f, err := newRollingFile(cfg, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		s, err := newLogSink(cfg, f, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		s.reportDropped(0)
		s.reportDropped(3)
		s.close()
		data, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		if format == "text" && !bytes.Contains(data, []byte("[WARN ]")) || format == "json" && !bytes.Contains(data, []byte(`"level":"WARN"`)) {
			t.Fatal("mixed dropped-record format", string(data))
		}
	}
	for _, level := range []string{"DEBUG", "info", "warning", "err", "fatal"} {
		if _, err := parseLevel(level); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []slog.Value{slog.StringValue("a b"), slog.BoolValue(true), slog.Int64Value(7), slog.Uint64Value(8), slog.Float64Value(1.5), slog.DurationValue(time.Second), slog.TimeValue(time.Unix(0, 0)), slog.AnyValue(errors.New("error"))} {
		if textValue(value) == "" {
			t.Fatal("empty text value")
		}
	}
	var output bytes.Buffer
	h := (&textHandler{writer: &output, options: slog.HandlerOptions{Level: slog.LevelWarn}}).WithAttrs([]slog.Attr{slog.Group("parent", slog.Int("value", 3))}).(*textHandler)
	if h.Enabled(t.Context(), slog.LevelInfo) || !h.Enabled(t.Context(), slog.LevelError) || h.WithGroup("") != h {
		t.Fatal("text handler filtering")
	}
	r := slog.NewRecord(time.Time{}, slog.LevelWarn, "message", 0)
	if err := h.Handle(t.Context(), r); err != nil || !strings.Contains(output.String(), "parent.value=3") {
		t.Fatal(output.String(), err)
	}
}

func TestSinkPeriodAndSizeRotation(t *testing.T) {
	for _, periodChange := range []bool{false, true} {
		t.Run(map[bool]string{false: "size", true: "date"}[periodChange], func(t *testing.T) {
			cfg := Config{Dir: t.TempDir(), Filename: "service.log", MaxSizeMB: 1, RollInterval: "date", FlushBatch: 1}
			now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.Local)
			f, err := newRollingFile(cfg, now)
			if err != nil {
				t.Fatal(err)
			}
			s, err := newLogSink(cfg, f, now)
			if err != nil {
				t.Fatal(err)
			}
			defer s.close()
			s.now = func() time.Time { return now }
			payload := []byte("previous\n")
			if !periodChange {
				payload = bytes.Repeat([]byte("x"), 1<<20)
			}
			s.write(record{data: payload})
			oldPeriod := f.period
			if periodChange {
				now = now.Add(time.Hour)
			}
			s.write(record{data: []byte("current\n")})
			archived, err := os.ReadFile(filepath.Join(cfg.Dir, "service_"+oldPeriod+"_0.log"))
			if err != nil || !bytes.Equal(archived, payload) {
				t.Fatalf("archive length = %d, error = %v", len(archived), err)
			}
			current, err := os.ReadFile(f.path)
			if err != nil || string(current) != "current\n" {
				t.Fatalf("current = %q, error = %v", current, err)
			}
		})
	}
}

func TestStaleLogIsRotatedOnStartup(t *testing.T) {
	cfg := Config{Dir: t.TempDir(), Filename: "service.log", RollInterval: "date"}
	path := filepath.Join(cfg.Dir, cfg.Filename)
	if err := os.WriteFile(path, []byte("stale\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	f, err := newRollingFile(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, err := newLogSink(cfg, f, time.Now())
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	defer s.close()
	if data, err := os.ReadFile(filepath.Join(cfg.Dir, "service_20200101_0.log")); err != nil || string(data) != "stale\n" {
		t.Fatal("stale log not archived", err)
	}
	if (&Logger{sink: s}).WriteFailures() != 0 {
		t.Fatal("unexpected write failures")
	}
}
