package rulescheck_test

import (
	"os"
	"path/filepath"
	"testing"

	"refactor/tools/rulescheck"
)

// writeFile 在 root 下写入文件，目录不存在时创建。
func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", rel, err)
	}
}

// violationsByRule 统计指定规则的违规数量。
func violationsByRule(violations []rulescheck.Violation, rule string) int {
	count := 0
	for _, violation := range violations {
		if violation.Rule == rule {
			count++
		}
	}
	return count
}

// TestAnalyzeRejectsWhiteBoxTestWithoutReason 验证白盒测试缺少原因注释时被 R1 报告。
func TestAnalyzeRejectsWhiteBoxTestWithoutReason(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "examples/demo/domain/value.go", "package domain\n\ntype Value int\n")
	writeFile(t, root, "examples/demo/domain/value_test.go", "package domain\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R1"); got != 1 {
		t.Fatalf("R1 count = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeAcceptsWhiteBoxTestWithReason 验证带原因注释的白盒测试不被报告。
func TestAnalyzeAcceptsWhiteBoxTestWithReason(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "examples/demo/domain/value.go", "package domain\n\ntype Value int\n")
	writeFile(t, root, "examples/demo/domain/value_test.go",
		"// 本文件为白盒测试：需要访问未导出字段。\npackage domain\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R1"); got != 0 {
		t.Fatalf("R1 count = %d, want 0 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeAcceptsTestDirectory 验证模块级 test/ 目录中的测试不被报告。
func TestAnalyzeAcceptsTestDirectory(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "examples/demo/domain/value.go", "package domain\n\ntype Value int\n")
	writeFile(t, root, "examples/demo/test/value_test.go", "package demo_test\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R1"); got != 0 {
		t.Fatalf("R1 count = %d, want 0 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsThirdPartyDomainImport 验证 domain 包导入第三方模块时被 R2 报告。
func TestAnalyzeRejectsThirdPartyDomainImport(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "examples/demo/domain/value.go", "package domain\n\nimport \"example.com/thirdparty\"\n\nvar _ = thirdparty.Name\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R2"); got != 1 {
		t.Fatalf("R2 count = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeAcceptsStdlibDomainImport 验证 domain 包只导入标准库时不报告。
func TestAnalyzeAcceptsStdlibDomainImport(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "examples/demo/domain/value.go", "package domain\n\nimport \"errors\"\n\nvar ErrValue = errors.New(\"无效\")\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R2"); got != 0 {
		t.Fatalf("R2 count = %d, want 0 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsIncompleteTasks 验证任务文档缺少四段正文与证据结构时被 R3 报告。
func TestAnalyzeRejectsIncompleteTasks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "openspec/changes/demo/tasks.md", "# 任务清单\n\n### Task 1: 缺字段\n\n- [ ] 1.1 做点什么\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R3"); got == 0 {
		t.Fatalf("R3 count = 0, want >0 (violations: %+v)", violations)
	}
}

// TestAnalyzeAcceptsCompleteTasks 验证结构完整的任务文档不被报告。
func TestAnalyzeAcceptsCompleteTasks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "openspec/changes/demo/tasks.md",
		"# 任务清单\n\n### Task 1: 完整\n\n"+
			"**规范：** `.agents/rules/code-standards.md` §1\n"+
			"**边界：** 无\n"+
			"**执行约束：** 按规范执行\n"+
			"**上下文与交接：** 无\n\n"+
			"- [ ] 1.1 动作；命令 `go test ./...`；预期通过\n\n"+
			"## 契约验证清单\n\n"+
			"| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |\n"+
			"| :--- | :--- | :--- | :--- | :--- | :--- |\n"+
			"| 契约 1 | 场景 1 | 结果 1 | 无 | 1.1 | 本地 |\n\n"+
			"## 验收证据报告\n\n结论。\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R3"); got != 0 {
		t.Fatalf("R3 count = %d, want 0 (violations: %+v)", got, violations)
	}
}
