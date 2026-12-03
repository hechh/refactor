package logx_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"refactor/examples/logx"
)

func TestConfigurationRejectsInvalidInputWithoutCreatingDirectory(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  logx.Config
		want string
	}{
		{"级别", logx.Config{Level: "verbose"}, `invalid log level "verbose"`},
		{"格式", logx.Config{Format: "JSON"}, `invalid log format "JSON"`},
		{"周期", logx.Config{RollInterval: "week"}, `invalid log roll interval "week"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.Dir = filepath.Join(t.TempDir(), "absent")
			l, err := logx.New(tc.cfg)
			if l != nil || err == nil || err.Error() != tc.want {
				t.Fatalf("实例=%v，错误=%v，预期错误=%q", l, err, tc.want)
			}
			if _, err := os.Stat(tc.cfg.Dir); !os.IsNotExist(err) {
				t.Fatalf("非法配置创建了目录或无法核对目录：%v", err)
			}
		})
	}
}

func TestLevelInvalidUpdateKeepsFilter(t *testing.T) {
	dir := t.TempDir()
	l, err := logx.New(logx.Config{Dir: dir, Level: " WARNING "})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Shutdown(t.Context()) })
	if err := l.SetLevel("verbose"); err == nil || err.Error() != `invalid log level "verbose"` {
		t.Fatalf("非法级别未返回预期错误：%v", err)
	}
	if l.Level() != slog.LevelWarn {
		t.Fatalf("非法更新改变了级别：%v", l.Level())
	}
	l.Info("filtered-marker")
	l.Warn("threshold-marker")
	l.Slog().Error("above-marker")
	if err := l.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "service.log"))
	if err != nil {
		t.Fatal(err)
	}
	output := string(data)
	if strings.Contains(output, "filtered-marker") || !strings.Contains(output, "threshold-marker") || !strings.Contains(output, "above-marker") {
		t.Fatalf("输出与级别裁决不符：%q", output)
	}
}
