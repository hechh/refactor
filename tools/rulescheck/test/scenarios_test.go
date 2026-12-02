package rulescheck_test

import (
	"strings"
	"testing"

	"refactor/tools/rulescheck"
)

// taskDocument 生成结构完整的任务文档，missing 用来删除指定片段。
func taskDocument(t *testing.T, missing string) string {
	t.Helper()
	sections := map[string]string{
		"spec":       "**规范：** `.agents/rules/code-standards.md` §1\n",
		"boundary":   "**边界：** 无\n",
		"constraint": "**执行约束：** 按规范执行\n",
		"handoff":    "**上下文与交接：** 无\n",
		"contract":   "## 契约验证清单\n\n| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n| 契约 1 | 场景 1 | 结果 1 | 无 | 1.1 | 本地 |\n",
		"report":     "## 验收证据报告\n\n结论。\n",
	}
	order := []string{"spec", "boundary", "constraint", "handoff", "contract", "report"}
	var builder strings.Builder
	builder.WriteString("# 任务清单\n\n## 1. 组\n\n### Task 1: 完整\n\n")
	for _, key := range order {
		if key == missing {
			continue
		}
		builder.WriteString(sections[key])
		if key == "handoff" {
			builder.WriteString("\n- [ ] 1.1 动作；命令 `go test ./...`；预期通过\n\n")
		}
	}
	return builder.String()
}

// TestAnalyzeRejectsDomainLayerImport 验证 domain 包导入 application 路径时被 R2 报告。
func TestAnalyzeRejectsDomainLayerImport(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "examples/demo/domain/value.go", "package domain\n\nimport \"refactor/modules/order/application\"\n\nvar _ = application.Name\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R2"); got != 1 {
		t.Fatalf("R2 count = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsTasksWithoutTaskBlocks 验证缺少任务块时被 R3 报告。
func TestAnalyzeRejectsTasksWithoutTaskBlocks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "openspec/changes/demo/tasks.md", "# 任务清单\n\n## 1. 组\n\n- [ ] 1.1 做点什么\n")

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := countMessage(violations, "R3", "缺少 `### Task` 任务块"); got != 1 {
		t.Fatalf("R3 missing-task-blocks = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsTaskBlockMissingMarker 验证缺少单个四段字段时被精确报告。
func TestAnalyzeRejectsTaskBlockMissingMarker(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "openspec/changes/demo/tasks.md", taskDocument(t, "boundary"))

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := countMessage(violations, "R3", "**边界：**"); got != 1 {
		t.Fatalf("R3 missing-boundary = %d, want 1 (violations: %+v)", got, violations)
	}
	if got := violationsByRule(violations, "R3"); got != 1 {
		t.Fatalf("R3 total = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsContractTableWithoutDataRow 验证只有表头与分隔行时被 R3 报告。
func TestAnalyzeRejectsContractTableWithoutDataRow(t *testing.T) {
	root := t.TempDir()
	content := taskDocument(t, "")
	content = strings.Replace(content,
		"| 契约 1 | 场景 1 | 结果 1 | 无 | 1.1 | 本地 |\n", "", 1)
	writeFile(t, root, "openspec/changes/demo/tasks.md", content)

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := countMessage(violations, "R3", "契约验证清单没有数据行"); got != 1 {
		t.Fatalf("R3 empty-contract = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsContractTableInReportSection 验证验收报告中的表格不能冒充契约清单。
func TestAnalyzeRejectsContractTableInReportSection(t *testing.T) {
	root := t.TempDir()
	content := strings.Replace(taskDocument(t, ""),
		"## 契约验证清单\n\n| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n| 契约 1 | 场景 1 | 结果 1 | 无 | 1.1 | 本地 |\n",
		"## 契约验证清单\n\n（空）\n", 1)
	content = strings.Replace(content,
		"## 验收证据报告\n\n结论。\n",
		"## 验收证据报告\n\n| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |\n| :--- | :--- | :--- | :--- | :--- | :--- |\n| 契约 1 | 场景 1 | 结果 1 | 无 | 1.1 | 本地 |\n", 1)
	writeFile(t, root, "openspec/changes/demo/tasks.md", content)

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := countMessage(violations, "R3", "契约验证清单没有数据行"); got != 1 {
		t.Fatalf("R3 cross-section-table = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeRejectsMissingAcceptanceReport 验证缺少验收证据报告时被 R3 报告。
func TestAnalyzeRejectsMissingAcceptanceReport(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "openspec/changes/demo/tasks.md", taskDocument(t, "report"))

	violations, err := rulescheck.Analyze(root)
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := countMessage(violations, "R3", "缺少 `## 验收证据报告`"); got != 1 {
		t.Fatalf("R3 missing-report = %d, want 1 (violations: %+v)", got, violations)
	}
}

// TestAnalyzeAcceptsRelativeRootTestDirectory 验证以相对根扫描时 test/ 目录仍被放行。
func TestAnalyzeAcceptsRelativeRootTestDirectory(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "test/value_test.go", "package demo_test\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n")
	t.Chdir(root)

	violations, err := rulescheck.Analyze(".")
	if err != nil {
		t.Fatalf("Analyze() error = %v", err)
	}
	if got := violationsByRule(violations, "R1"); got != 0 {
		t.Fatalf("R1 count = %d, want 0 (violations: %+v)", got, violations)
	}
}

// countMessage 统计指定规则中消息包含 fragment 的违规数量。
func countMessage(violations []rulescheck.Violation, rule, fragment string) int {
	count := 0
	for _, violation := range violations {
		if violation.Rule == rule && strings.Contains(violation.Message, fragment) {
			count++
		}
	}
	return count
}
