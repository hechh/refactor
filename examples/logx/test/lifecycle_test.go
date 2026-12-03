package logx_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"refactor/examples/logx"
)

func TestDefaultShutdownFallbackAndSavedEntry(t *testing.T) {
	const dirKey = "LOGX_LIFECYCLE_TEST_DIR"
	if dir := os.Getenv(dirKey); dir != "" {
		logx.Info("fallback-before")
		if err := logx.Init(logx.Config{Dir: dir}); err != nil {
			t.Fatal(err)
		}
		bound := logx.With("scope", "original")
		bound.Info("file-first")
		logx.Info("file-second")
		if err := logx.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		bound.Info("closed-old-target")
		logx.Info("fallback-after")
		return
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDefaultShutdownFallbackAndSavedEntry$")
	cmd.Env = append(os.Environ(), dirKey+"="+dir)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("子进程失败：%v\n%s\n%s", err, stdout, stderr.String())
	}
	if output := stderr.String(); !strings.Contains(output, "fallback-before") || !strings.Contains(output, "fallback-after") || strings.Contains(output, "closed-old-target") || strings.Contains(output, "file-first") || strings.Contains(output, "file-second") || strings.Contains(string(stdout), "fallback-") {
		t.Fatalf("回退目标错误：stdout=%q stderr=%q", stdout, output)
	}
	data, err := os.ReadFile(filepath.Join(dir, "service.log"))
	if err != nil {
		t.Fatal(err)
	}
	file := string(data)
	first, second := strings.Index(file, "file-first"), strings.Index(file, "file-second")
	if first < 0 || second <= first || strings.Contains(file, "fallback-") || strings.Contains(file, "closed-old-target") {
		t.Fatalf("关闭时落盘顺序或目标错误：%q", file)
	}
}
