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
	if _, err := os.Stat(strings.TrimSuffix(archive, ".gz")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("压缩完成后轮转原件仍在：%v", err)
	}
	if _, err := f.Write([]byte("continued\n")); err != nil {
		t.Fatal(err)
	}
	if active, err := os.ReadFile(f.path); err != nil || string(active) != "continued\n" {
		t.Fatalf("活动日志没有正常续写：%q，%v", active, err)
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

type archiveReader struct {
	io.ReadCloser
	read  func([]byte) (int, error)
	close func() error
}

func (r archiveReader) Read(p []byte) (int, error) { return r.read(p) }
func (r archiveReader) Close() error               { return r.close() }

type archiveOutput struct {
	archiveTemp
	write func([]byte) (int, error)
	close func() error
}

func (w archiveOutput) Write(p []byte) (int, error) { return w.write(p) }
func (w archiveOutput) Close() error                { return w.close() }

func TestLogxArchiveFailure(t *testing.T) {
	fault := errors.New("注入归档故障")
	for _, stage := range []string{"create", "copy", "gzip_close", "output_close", "input_close", "publish", "remove_original"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "service_old_0.log")
			if err := os.WriteFile(path, []byte("original\n"), 0600); err != nil {
				t.Fatal(err)
			}
			untouched := filepath.Join(dir, "service_old_1.log.gz")
			if err := os.WriteFile(untouched, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			var events []string
			ops := localGzipOps()
			ops.open = func(path string) (io.ReadCloser, error) {
				f, err := os.Open(path)
				if err != nil {
					return nil, err
				}
				r := archiveReader{ReadCloser: f, read: f.Read, close: func() error {
					events = append(events, "close_input")
					err := f.Close()
					if stage == "input_close" {
						return errors.Join(err, fault)
					}
					return err
				}}
				if stage == "copy" {
					r.read = func([]byte) (int, error) { return 0, fault }
				}
				return r, nil
			}
			create := ops.createTemp
			ops.createTemp = func(dir, pattern string) (archiveTemp, error) {
				if stage == "create" {
					return nil, fault
				}
				f, err := create(dir, pattern)
				if err != nil {
					return nil, err
				}
				writes := 0
				return archiveOutput{archiveTemp: f, write: func(p []byte) (int, error) {
					writes++
					// 小输入的首次写是 gzip 头，随后的写发生在完成压缩流时。
					if stage == "gzip_close" && writes > 1 {
						return 0, fault
					}
					return f.Write(p)
				}, close: func() error {
					events = append(events, "close_output")
					err := f.Close()
					if stage == "output_close" {
						return errors.Join(err, fault)
					}
					return err
				}}, nil
			}
			ops.rename = func(src, dst string) error {
				events = append(events, "publish")
				if stage == "publish" {
					return fault
				}
				return os.Rename(src, dst)
			}
			ops.remove = func(target string) error {
				if target == path {
					events = append(events, "remove_original")
					return fault
				}
				return os.Remove(target)
			}
			if err := compressFile(path, ops); !errors.Is(err, fault) {
				t.Fatalf("归档故障未报告：%v", err)
			}
			for file, want := range map[string]string{path: "original\n", untouched: "keep"} {
				if data, err := os.ReadFile(file); err != nil || string(data) != want {
					t.Fatalf("已有数据被改变：%s = %q，%v", file, data, err)
				}
			}
			wantOrder := "close_output,close_input"
			switch stage {
			case "create":
				wantOrder = "close_input"
			case "publish":
				wantOrder += ",publish"
			case "remove_original":
				wantOrder += ",publish,remove_original"
			}
			if got := strings.Join(events, ","); got != wantOrder {
				t.Fatalf("归档操作顺序 = %s，预期 %s", got, wantOrder)
			}
			if stage == "remove_original" {
				data, err := os.ReadFile(path + ".gz")
				if err != nil {
					t.Fatal(err)
				}
				reader, err := gzip.NewReader(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				if plain, err := io.ReadAll(reader); err != nil || string(plain) != "original\n" {
					t.Fatalf("已发布归档不可读：%q，%v", plain, err)
				}
			} else if _, err := os.Stat(path + ".gz"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("未完成的归档被发布：%v", err)
			}
			if temps, err := filepath.Glob(filepath.Join(dir, ".logx-gzip-*.tmp")); err != nil || len(temps) != 0 {
				t.Fatalf("未发布的临时归档未清理：%v，%v", temps, err)
			}
		})
	}
}

func TestLogxGzipKeepsArchiveCreationMode(t *testing.T) {
	dir := t.TempDir()
	reference := filepath.Join(dir, "reference")
	f, err := os.Create(reference)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(reference)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "archive.log")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := compressFile(path, localGzipOps()); err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(path + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode().Perm() != want.Mode().Perm() {
		t.Fatalf("gzip 权限 = %o，预期 %o", got.Mode().Perm(), want.Mode().Perm())
	}
}

func TestCompressionFailureDoesNotLeavePartialArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "directory")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := compressFile(path, localGzipOps()); err == nil {
		t.Fatal("directory compression succeeded")
	}
	if _, err := os.Stat(path + ".gz"); !os.IsNotExist(err) {
		t.Fatal("partial gzip retained")
	}
	if err := compressFile(filepath.Join(t.TempDir(), "missing"), localGzipOps()); err == nil {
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
