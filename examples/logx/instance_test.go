// 本文件为白盒测试：与同包测试共享未导出的测试助手（readRecords、shutdownLogger），按 code-standards §2 的例外保留在包内。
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
