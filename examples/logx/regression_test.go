// 同包测试用于控制未导出的写入错误与恢复条件。
package logx

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPersistentWriteFailureIsBoundedAndRecovers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dir: dir, Filename: "service.log", Format: "text", FlushBatch: 1, FlushInterval: time.Hour, RollInterval: "date"}
	f, err := newRollingFile(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s, err := newLogSink(cfg, f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	item := record{level: slog.LevelError, data: bytes.Repeat([]byte("x"), 1024)}
	for range maxBufferedBytes/len(item.data) + 20 {
		s.write(item)
	}
	l := &Logger{a: newAdmission(1, nil, nil), sink: s}
	if s.buffer.Len() != maxBufferedBytes || l.Dropped() != 20 || l.WriteFailures() != 1 {
		t.Fatalf("buffer=%d drops=%d failures=%d", s.buffer.Len(), l.Dropped(), l.WriteFailures())
	}
	s.reportPendingDrops(l.a)
	s.reportPendingDrops(l.a)
	if l.Dropped() != 20 || s.droppedPending != 20 || l.a.pending.Load() != 0 {
		t.Fatal("failed warning lost or inflated pending drop count")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	s.flush()
	if s.buffer.Len() != 0 || s.err() != nil || s.failureActive || !s.retryAfter.IsZero() {
		t.Fatal("successful flush did not clear failure state")
	}
	s.write(record{level: slog.LevelError, data: []byte("recovered\n")})
	data, err := os.ReadFile(f.path)
	if err != nil || len(data) != maxBufferedBytes+len("recovered\n") || !bytes.HasSuffix(data, []byte("recovered\n")) {
		t.Fatal("retained records or recovery record lost", err)
	}
	s.reportPendingDrops(l.a)
	data, err = os.ReadFile(f.path)
	if err != nil || bytes.Count(data, []byte("log records dropped count=20")) != 1 {
		t.Fatal("disk overflow not reported", err)
	}
}

func TestOversizedRecordDoesNotExceedBufferLimit(t *testing.T) {
	cfg := Config{Dir: t.TempDir()}
	applyDefaults(&cfg)
	f, err := newRollingFile(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sink, err := newLogSink(cfg, f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer sink.close()
	l := &Logger{sink: sink}
	l.sink.write(record{data: make([]byte, maxBufferedBytes+1)})
	if l.Dropped() != 1 || l.sink.buffer.Len() != 0 {
		t.Fatal("oversized record retained")
	}
}

func TestWithAttrsKeepsOriginalGroupScope(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			l, err := New(Config{Dir: dir, Format: format})
			if err != nil {
				t.Fatal(err)
			}
			base := l.Slog().With("outer", 1)
			grouped := base.WithGroup("g").With("middle", 2).WithGroup("h")
			grouped.Info("nested", "inner", 3)
			base.Info("base", "sibling", 4)
			if err := l.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "service.log"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 2 {
				t.Fatal(string(data))
			}
			if format == "text" {
				if !strings.Contains(lines[0], " outer=1 g.middle=2 g.h.inner=3") || strings.Contains(lines[1], "g.") {
					t.Fatal("incorrect text scopes:", string(data))
				}
				return
			}
			var nested, sibling map[string]any
			if err := json.Unmarshal([]byte(lines[0]), &nested); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(lines[1]), &sibling); err != nil {
				t.Fatal(err)
			}
			g, ok := nested["g"].(map[string]any)
			if !ok || nested["outer"] != float64(1) || g["middle"] != float64(2) {
				t.Fatal("incorrect JSON scopes:", nested)
			}
			h, ok := g["h"].(map[string]any)
			if !ok || h["inner"] != float64(3) || sibling["outer"] != float64(1) || sibling["g"] != nil {
				t.Fatal("incorrect nested or sibling scopes:", nested, sibling)
			}
		})
	}
}
