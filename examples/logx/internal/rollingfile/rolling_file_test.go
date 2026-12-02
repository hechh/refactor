// 同包测试需要访问未导出的文件状态与归档故障注入点。
package rollingfile

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRotationFailurePathsRecover(t *testing.T) {
	for _, stage := range []string{"closed handle", "missing source", "compression target"} {
		t.Run(stage, func(t *testing.T) {
			cfg := Options{Dir: t.TempDir(), Filename: "service.log", RollInterval: "date", Compress: stage == "compression target"}
			f, err := Open(cfg, time.Date(2026, 1, 2, 0, 0, 0, 0, time.Local))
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
			if err := f.Rotate(time.Now()); err == nil {
				t.Fatal("rotation failure not reported")
			}
			if _, err := f.Write([]byte("recovered\n")); err != nil {
				t.Fatal("rotation did not reopen file", err)
			}
		})
	}
}

func TestEmptyRotationArchiveCollisionsAndDirectoryErrors(t *testing.T) {
	cfg := Options{Dir: t.TempDir(), Filename: "service.log", RollInterval: "date"}
	f, err := Open(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Rotate(time.Now()); err != nil {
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
	if err := f.Rotate(time.Now()); err == nil {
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
	if err := f.Cleanup(time.Now()); err == nil {
		t.Fatal("directory read error lost")
	}
	if err := compressFile(filepath.Join(cfg.Dir, "service_collision_0.log"), localGzipOps()); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveNamespaceExhaustion(t *testing.T) {
	dir := t.TempDir()
	f := &File{dir: dir, base: "service", ext: ".log", statArchive: os.Stat}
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
			f := &File{maxBytes: 1 << 20, period: "00010101"}
			if got := f.NeedsRotation(time.Time{}, tc.n); got != tc.want {
				t.Fatalf("大小 %d 的轮转判定 = %t，预期 %t", tc.n, got, tc.want)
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
			f := &File{dir: t.TempDir(), base: "service", ext: ".log", maxAgeDays: tc.age, maxBackups: tc.limit}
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
			if err := f.Cleanup(now); err != nil {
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

func TestRollingFileUsesReadableDateAndIndexName(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 10, 20, 0, 0, 0, 0, time.Local)
	file, err := Open(Options{
		Dir: dir, Filename: "service.log", RollInterval: "date", MaxSizeMB: 1,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("record\n")); err != nil {
		t.Fatal(err)
	}
	if err := file.Rotate(now); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "service_20261020_0.log")); err != nil {
		t.Fatalf("readable archive name not found: %v", err)
	}
}

func TestRotationCompressionCleanupAndFailureRecovery(t *testing.T) {
	dir := t.TempDir()
	cfg := Options{Dir: dir, Filename: "service.log", MaxSizeMB: 1, RollInterval: "hour", Compress: true, MaxBackups: 2, MaxAgeDays: 1}
	f, err := Open(cfg, time.Date(2026, 1, 1, 1, 0, 0, 0, time.Local))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write([]byte("original\n")); err != nil {
		t.Fatal(err)
	}
	if err := f.Rotate(time.Now()); err != nil {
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
	if err := f.Cleanup(time.Now()); err != nil {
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
	if err := f.Rotate(time.Now()); err == nil {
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

func (r archiveReader) Close() error { return r.close() }

type archiveOutput struct {
	archiveTemp
	write func([]byte) (int, error)
	close func() error
}

func (w archiveOutput) Write(p []byte) (int, error) { return w.write(p) }

func (w archiveOutput) Close() error { return w.close() }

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
