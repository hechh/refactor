package main

// 白盒测试：断言对象是本包内的纯函数（链接解析、章节判定、测试位置规则、
// go test 事件解析），必须访问未导出符号，因此测试文件与被测代码同目录。

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// mustWrite 写入测试用的临时文件，失败时终止测试。
func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入 %s 失败: %v", path, err)
	}
}

func TestLinkTargets(t *testing.T) {
	markdown := strings.Join([]string{
		"- [规范](rules/a.md)",
		"- [带锚点](<.agents/rules/b.md#L10>)",
		"- [外链](https://example.com/x)",
		"- [纯锚点](#section)",
		"- [相对路径](../openspec/config.yaml)",
	}, "\n")

	got := linkTargets(markdown)
	want := []string{"rules/a.md", ".agents/rules/b.md", "../openspec/config.yaml"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("linkTargets() = %v, want %v", got, want)
	}
}

func TestCheckLinksReportsBrokenLink(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "AGENTS.md"), "[ok](.agents/rules/a.md)\n[bad](.agents/rules/missing.md)\n")
	mustWrite(t, filepath.Join(root, ".agents", "rules", "a.md"), "# 规范\n")

	var out bytes.Buffer
	guard := newChecker(root, "HEAD", false, false, &out)
	guard.checkLinks()

	if len(guard.violations) != 1 {
		t.Fatalf("violations = %v, want 1 项", guard.violations)
	}
	if !strings.Contains(guard.violations[0], "missing.md") {
		t.Fatalf("violations = %v, want 指向 missing.md", guard.violations)
	}
}

func TestCheckArtifactsRequiresSections(t *testing.T) {
	root := t.TempDir()
	changeDir := filepath.Join(root, "openspec", "changes", "demo")
	mustWrite(t, filepath.Join(changeDir, "proposal.md"), "# Proposal\n\n## Why\n")
	mustWrite(t, filepath.Join(changeDir, "tasks.md"), "# Tasks\n\n- [ ] 1.1 做点什么\n")

	var out bytes.Buffer
	guard := newChecker(root, "HEAD", false, false, &out)
	guard.checkArtifacts()
	if len(guard.violations) != 2 {
		t.Fatalf("violations = %v, want 2 项", guard.violations)
	}

	mustWrite(t, filepath.Join(changeDir, "proposal.md"), "# Proposal\n\n## 边界与契约影响声明\n")
	mustWrite(t, filepath.Join(changeDir, "tasks.md"), "# Tasks\n\n## 契约验证清单\n")
	var fixed bytes.Buffer
	guard = newChecker(root, "HEAD", false, false, &fixed)
	guard.checkArtifacts()
	if len(guard.violations) != 0 {
		t.Fatalf("violations = %v, want 0 项", guard.violations)
	}
}

func TestCheckChangeNotesRequiresSections(t *testing.T) {
	root := t.TempDir()
	notesDir := filepath.Join(root, "changes")
	note := filepath.Join(notesDir, "20260101-demo.md")
	mustWrite(t, note, "# 演示变更\n\n## 背景\n")
	// 以 _ 开头的模板不参与检查。
	mustWrite(t, filepath.Join(notesDir, "_template.md"), "# 模板\n")

	var out bytes.Buffer
	guard := newChecker(root, "HEAD", false, false, &out)
	guard.checkArtifacts()
	if len(guard.violations) != 2 {
		t.Fatalf("violations = %v, want 2 项（模板不计入）", guard.violations)
	}

	mustWrite(t, note, "# 演示变更\n\n## 边界与契约影响声明\n\n## 契约验证清单\n")
	var fixed bytes.Buffer
	guard = newChecker(root, "HEAD", false, false, &fixed)
	guard.checkArtifacts()
	if len(guard.violations) != 0 {
		t.Fatalf("violations = %v, want 0 项", guard.violations)
	}
}

func TestMisplacedTestFile(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		content string
		want    bool
	}{
		{name: "test 目录下", path: "examples/order/test/cancel_test.go", want: false},
		{name: "生产包内且无说明", path: "examples/order/domain/cancel_test.go", content: "package domain\n", want: true},
		{name: "生产包内注明理由", path: "examples/order/domain/cancel_test.go", content: "package domain\n\n// 白盒测试：需要访问未导出字段。\n", want: false},
		{name: "非测试文件", path: "examples/order/domain/cancel.go", want: false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := misplacedTestFile(testCase.path, testCase.content); got != testCase.want {
				t.Fatalf("misplacedTestFile(%q) = %v, want %v", testCase.path, got, testCase.want)
			}
		})
	}
}

func TestParseGoTestJSON(t *testing.T) {
	raw := strings.Join([]string{
		`{"Action":"start","Package":"p"}`,
		`{"Action":"run","Package":"p","Test":"TestA"}`,
		`{"Action":"pass","Package":"p","Test":"TestA"}`,
		`{"Action":"skip","Package":"p"}`,
		`{"Action":"fail","Package":"q","Test":"TestB"}`,
		`{"Action":"output","Package":"q","Output":"boom"}`,
		`not json`,
	}, "\n")

	summary := parseGoTestJSON(raw)
	if !reflect.DeepEqual(summary.passed, []string{"TestA"}) {
		t.Fatalf("passed = %v, want [TestA]", summary.passed)
	}
	if !reflect.DeepEqual(summary.failed, []string{"TestB"}) {
		t.Fatalf("failed = %v, want [TestB]", summary.failed)
	}
	if len(summary.skipped) != 0 {
		t.Fatalf("skipped = %v, want 空（包级 skip 不算用例）", summary.skipped)
	}
	if summary.packageFailed {
		t.Fatal("packageFailed = true, want false")
	}

	packageFail := parseGoTestJSON(`{"Action":"fail","Package":"q"}`)
	if !packageFail.packageFailed {
		t.Fatal("packageFailed = false, want true（编译错误场景）")
	}
}

func TestFindModules(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.mod"), "module example.com/root\n")
	mustWrite(t, filepath.Join(root, "examples", "a", "go.mod"), "module example.com/a\n")
	mustWrite(t, filepath.Join(root, "examples", "a", "cmd", "deep", "go.mod"), "module example.com/deep\n")
	mustWrite(t, filepath.Join(root, "vendor", "v", "go.mod"), "module example.com/v\n")

	modules, err := findModules(root)
	if err != nil {
		t.Fatalf("findModules() error = %v", err)
	}
	var relative []string
	for _, module := range modules {
		rel, err := filepath.Rel(root, module)
		if err != nil {
			t.Fatalf("filepath.Rel() error = %v", err)
		}
		relative = append(relative, filepath.ToSlash(rel))
	}
	want := []string{".", "examples/a"}
	if !reflect.DeepEqual(relative, want) {
		t.Fatalf("findModules() = %v, want %v", relative, want)
	}
}

func TestResolveRootFrom(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "AGENTS.md"), "# AGENTS.md\n")
	nested := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}

	got, err := resolveRootFrom(nested)
	if err != nil {
		t.Fatalf("resolveRootFrom() error = %v", err)
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(root)) {
		t.Fatalf("resolveRootFrom() = %s, want %s", got, root)
	}

	empty := t.TempDir()
	if _, err := resolveRootFrom(empty); err == nil {
		t.Fatal("resolveRootFrom() error = nil, want 找不到 AGENTS.md")
	}
}
