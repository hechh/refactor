// 本文件验证日志器实例之间的隔离，复用同包的 readRecords 和 shutdownLogger 测试助手。
package logx

import (
	"log/slog"
	"path/filepath"
	"testing"
)

func TestInstancesDoNotReplaceGlobalLoggerOrEachOther(t *testing.T) {
	global := slog.Default()
	dir := t.TempDir()
	first, err := New(Config{Dir: dir, Filename: "first.log", Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := New(Config{Dir: dir, Filename: "second.log", Format: "json"})
	if err != nil {
		shutdownLogger(t, first)
		t.Fatal(err)
	}
	first.Slog().Info("first")
	shutdownLogger(t, first)
	second.Slog().Info("second remains active")
	shutdownLogger(t, second)
	if slog.Default() != global {
		t.Fatal("creating an instance replaced the global logger")
	}
	if got := readRecords(t, filepath.Join(dir, "first.log")); len(got) != 1 || got[0]["msg"] != "first" {
		t.Fatal(got)
	}
	if got := readRecords(t, filepath.Join(dir, "second.log")); len(got) != 1 || got[0]["msg"] != "second remains active" {
		t.Fatal(got)
	}
}
