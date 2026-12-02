// 本文件为白盒测试：需要访问包内未导出的写入、轮转与重试状态，按 code-standards §2 的例外保留在包内。
package logx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestLoggerWritesStructuredRecordsAndChangesLevel(t *testing.T) {
	dir := t.TempDir()
	logger, err := New(Config{
		Level:         "info",
		Dir:           dir,
		Filename:      "test.log",
		QueueSize:     32,
		FlushInterval: time.Hour,
		FlushBatch:    100,
		RollInterval:  "date",
		MaxSizeMB:     10,
		Format:        "json",
	})
	if err != nil {
		t.Fatal(err)
	}

	logger.Slog().Debug("filtered")
	logger.Slog().Info("started", "port", 8081)
	if err := logger.SetLevel("debug"); err != nil {
		t.Fatal(err)
	}
	logger.Slog().With("module", "rank").Debug("loaded", "count", 3)
	shutdownLogger(t, logger)

	records := readRecords(t, filepath.Join(dir, "test.log"))
	if len(records) != 2 {
		t.Fatalf("record count = %d, want 2", len(records))
	}
	if records[0]["msg"] != "started" || records[0]["port"] != float64(8081) {
		t.Fatalf("unexpected first record: %#v", records[0])
	}
	if records[1]["level"] != "DEBUG" || records[1]["module"] != "rank" || records[1]["count"] != float64(3) {
		t.Fatalf("unexpected second record: %#v", records[1])
	}
}

func TestLoggerConcurrentWriteAndIdempotentShutdown(t *testing.T) {
	dir := t.TempDir()
	logger, err := New(Config{
		Level:         "info",
		Dir:           dir,
		Filename:      "concurrent.log",
		QueueSize:     2048,
		FlushInterval: time.Millisecond,
		FlushBatch:    50,
		RollInterval:  "date",
		MaxSizeMB:     10,
		Format:        "json",
	})
	if err != nil {
		t.Fatal(err)
	}

	const workers = 16
	const perWorker = 50
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for sequence := 0; sequence < perWorker; sequence++ {
				logger.Slog().Info("event", "worker", worker, "sequence", sequence)
			}
		}(worker)
	}
	wg.Wait()
	shutdownLogger(t, logger)
	shutdownLogger(t, logger)

	records := readRecords(t, filepath.Join(dir, "concurrent.log"))
	if len(records) != workers*perWorker {
		t.Fatalf("record count = %d, want %d (dropped=%d)", len(records), workers*perWorker, logger.Dropped())
	}
}

func TestLoggerRejectsInvalidConfiguration(t *testing.T) {
	_, err := New(Config{Dir: t.TempDir(), Level: "verbose", RollInterval: "date"})
	if err == nil {
		t.Fatal("invalid level was accepted")
	}
	_, err = New(Config{Dir: t.TempDir(), Level: "info", RollInterval: "week"})
	if err == nil {
		t.Fatal("invalid roll interval was accepted")
	}
	_, err = New(Config{Dir: t.TempDir(), Level: "info", RollInterval: "date", Format: "JSON"})
	if err == nil {
		t.Fatal("invalid log format was accepted")
	}
}

func TestTextHandlerFormatsFatalAndGroups(t *testing.T) {
	var output bytes.Buffer
	handler := (&textHandler{
		writer:  &output,
		options: slog.HandlerOptions{},
	}).WithGroup("module").(*textHandler)
	record := slog.NewRecord(time.Unix(0, 0), LevelFatal, "failed", 0)
	record.AddAttrs(slog.String("name", "rank"))
	if err := handler.Handle(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	got := output.String()
	if !contains(got, "[FATAL]") || !contains(got, "module.name=\"rank\"") {
		t.Fatalf("unexpected text record: %q", got)
	}
}

func TestRollingFileUsesReadableDateAndIndexName(t *testing.T) {
	dir := t.TempDir()
	file, err := newRollingFile(Config{
		Dir: dir, Filename: "service.log", RollInterval: "date", MaxSizeMB: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("record\n")); err != nil {
		t.Fatal(err)
	}
	if err := file.rotate("20261020"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "service_20261020_0.log")); err != nil {
		t.Fatalf("readable archive name not found: %v", err)
	}
}

func TestHumanRuntimeLogFormat(t *testing.T) {
	dir := t.TempDir()
	l, err := New(Config{
		Level: "info", Dir: dir, Filename: "service.log", Format: "text",
		QueueSize: 32, FlushInterval: time.Hour, FlushBatch: 100, RollInterval: "date", MaxSizeMB: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Slog().Info("server started", "module", "pf", "port", 8081)
	shutdownLogger(t, l)

	logData, err := os.ReadFile(filepath.Join(dir, "service.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(logData); got == "" || got[0] != '[' || !contains(got, "[INFO ]") || !contains(got, "port=8081") {
		t.Fatalf("unexpected human log: %q", got)
	}
}

func contains(value, part string) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return true
		}
	}
	return false
}

func shutdownLogger(t *testing.T, logger *Logger) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := logger.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func readRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var records []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var record map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("decode log record: %v: %q", err, scanner.Text())
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return records
}
