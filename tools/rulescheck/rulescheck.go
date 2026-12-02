// Package rulescheck 按可机械判定的子集检查仓库是否遵守 .agents/rules/ 的约定。
// 它只读扫描，不修改文件；违规以非空切片返回，由调用方决定退出码。
package rulescheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Violation 是一条规则违规。
type Violation struct {
	Path    string
	Line    int
	Rule    string
	Message string
}

// String 返回 path:line: [规则] 说明 形式的可读文本。
func (violation Violation) String() string {
	return fmt.Sprintf("%s:%d: [%s] %s", violation.Path, violation.Line, violation.Rule, violation.Message)
}

// Analyze 扫描 root 下的 go 文件与 OpenSpec 任务文档，返回按路径排序的违规列表。
func Analyze(root string) ([]Violation, error) {
	violations, err := checkTests(root)
	if err != nil {
		return nil, err
	}
	domainViolations, err := checkDomainImports(root)
	if err != nil {
		return nil, err
	}
	taskViolations, err := checkTasks(root)
	if err != nil {
		return nil, err
	}
	violations = append(violations, domainViolations...)
	violations = append(violations, taskViolations...)

	sort.Slice(violations, func(i, j int) bool {
		if violations[i].Path != violations[j].Path {
			return violations[i].Path < violations[j].Path
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		return violations[i].Rule < violations[j].Rule
	})
	return violations, nil
}

// checkTests 实现 R1：测试落位与白盒例外注释。
func checkTests(root string) ([]Violation, error) {
	files, err := collectGoFiles(root)
	if err != nil {
		return nil, err
	}

	byDir := make(map[string][]string)
	for _, file := range files {
		byDir[filepath.Dir(file)] = append(byDir[filepath.Dir(file)], file)
	}

	var violations []Violation
	for _, dirFiles := range byDir {
		var packageName string
		var production []string
		for _, file := range dirFiles {
			if !strings.HasSuffix(file, "_test.go") {
				production = append(production, file)
			}
		}
		if len(production) > 0 {
			name, err := packageNameOf(production[0])
			if err != nil {
				return nil, err
			}
			packageName = name
		}

		for _, file := range dirFiles {
			if !strings.HasSuffix(file, "_test.go") {
				continue
			}
			if isModuleTestDir(file) {
				continue
			}

			fset := token.NewFileSet()
			parsed, err := parser.ParseFile(fset, file, nil, parser.ParseComments)
			if err != nil {
				return nil, err
			}
			testPackage := parsed.Name.Name
			rel, relErr := filepath.Rel(root, file)
			if relErr != nil {
				return nil, relErr
			}
			line := fset.Position(parsed.Name.Pos()).Line

			switch {
			case packageName == "":
				violations = append(violations, Violation{
					Path: rel, Line: line, Rule: "R1",
					Message: "测试文件所在目录没有生产代码，无法判定落位",
				})
			case testPackage == packageName+"_test":
			case testPackage == packageName:
				if !hasWhiteBoxReason(parsed) {
					violations = append(violations, Violation{
						Path: rel, Line: line, Rule: "R1",
						Message: "白盒测试必须在 package 前注释说明原因（需访问未导出符号）",
					})
				}
			default:
				violations = append(violations, Violation{
					Path: rel, Line: line, Rule: "R1",
					Message: fmt.Sprintf("测试包 %q 与目录包 %q 不匹配", testPackage, packageName),
				})
			}
		}
	}
	return violations, nil
}

// hasWhiteBoxReason 判断 package 前是否有说明白盒原因的中文注释。
func hasWhiteBoxReason(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.End() > file.Package {
			continue
		}
		text := group.Text()
		if strings.Contains(text, "白盒") || strings.Contains(text, "未导出") || strings.Contains(text, "unexported") {
			return true
		}
	}
	return false
}

// checkDomainImports 实现 R2：domain 包不得导入第三方模块或外层路径。
func checkDomainImports(root string) ([]Violation, error) {
	var violations []Violation
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if skipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if filepath.Base(filepath.Dir(path)) != "domain" {
			return nil
		}

		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, imported := range parsed.Imports {
			target := strings.Trim(imported.Path.Value, `"`)
			firstSegment := strings.Split(target, "/")[0]
			switch {
			case strings.Contains(firstSegment, "."):
				violations = append(violations, Violation{
					Path: rel, Line: fset.Position(imported.Pos()).Line, Rule: "R2",
					Message: fmt.Sprintf("domain 包不得导入第三方模块 %q", target),
				})
			case hasLayerSegment(target):
				violations = append(violations, Violation{
					Path: rel, Line: fset.Position(imported.Pos()).Line, Rule: "R2",
					Message: fmt.Sprintf("domain 包不得依赖外层 %q", target),
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return violations, nil
}

// hasLayerSegment 判断导入路径是否包含外层路径段。
func hasLayerSegment(target string) bool {
	for _, segment := range strings.Split(target, "/") {
		switch segment {
		case "application", "infrastructure", "presentation":
			return true
		}
	}
	return false
}

// checkTasks 实现 R3：进行中的变更必须有结构完整的任务文档。
func checkTasks(root string) ([]Violation, error) {
	changesDir := filepath.Join(root, "openspec", "changes")
	entries, err := os.ReadDir(changesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var violations []Violation
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "archive" {
			continue
		}
		tasksPath := filepath.Join(changesDir, entry.Name(), "tasks.md")
		content, readErr := os.ReadFile(tasksPath)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				continue
			}
			return nil, readErr
		}
		rel, relErr := filepath.Rel(root, tasksPath)
		if relErr != nil {
			return nil, relErr
		}
		violations = append(violations, checkTaskDocument(rel, string(content))...)
	}
	return violations, nil
}

// checkTaskDocument 检查单个任务文档的四段正文与证据结构。
func checkTaskDocument(path string, content string) []Violation {
	lines := strings.Split(content, "\n")
	var violations []Violation

	taskIndexes := make([]int, 0, 8)
	for index, line := range lines {
		if strings.HasPrefix(line, "### Task ") {
			taskIndexes = append(taskIndexes, index)
		}
	}
	if len(taskIndexes) == 0 {
		return []Violation{{Path: path, Line: 1, Rule: "R3", Message: "缺少 `### Task` 任务块"}}
	}

	required := []string{"**规范：**", "**边界：**", "**执行约束：**", "**上下文与交接：**"}
	for _, start := range taskIndexes {
		end := nextHeadingIndex(lines, start+1)
		block := strings.Join(lines[start:end], "\n")
		for _, marker := range required {
			if !strings.Contains(block, marker) {
				violations = append(violations, Violation{
					Path: path, Line: start + 1, Rule: "R3",
					Message: fmt.Sprintf("任务块缺少 %s", marker),
				})
			}
		}
	}

	contractIndex := -1
	reportIndex := -1
	for index, line := range lines {
		if strings.HasPrefix(line, "## 契约验证清单") {
			contractIndex = index
		}
		if strings.HasPrefix(line, "## 验收证据报告") {
			reportIndex = index
		}
	}
	if contractIndex < 0 {
		violations = append(violations, Violation{Path: path, Line: 1, Rule: "R3", Message: "缺少 `## 契约验证清单`"})
	} else if !hasContractDataRow(lines[contractIndex+1 : nextHeadingIndex(lines, contractIndex+1)]) {
		violations = append(violations, Violation{
			Path: path, Line: contractIndex + 1, Rule: "R3",
			Message: "契约验证清单没有数据行",
		})
	}
	if reportIndex < 0 {
		violations = append(violations, Violation{Path: path, Line: 1, Rule: "R3", Message: "缺少 `## 验收证据报告`"})
	}
	return violations
}

// nextHeadingIndex 返回 from 起第一个二级或三级标题的行号，没有则返回行数。
func nextHeadingIndex(lines []string, from int) int {
	for index := from; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], "## ") || strings.HasPrefix(lines[index], "### ") {
			return index
		}
	}
	return len(lines)
}

// hasContractDataRow 判断表格是否有表头与分隔行之外、且为六列的数据行。
func hasContractDataRow(lines []string) bool {
	seenHeader := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		if !seenHeader {
			seenHeader = true
			continue
		}
		cells := strings.Split(strings.Trim(trimmed, "|"), "|")
		if isSeparatorCells(cells) {
			continue
		}
		if len(cells) == 6 {
			return true
		}
	}
	return false
}

// isSeparatorCells 判断表格分隔行的所有单元格是否只由分隔符组成。
func isSeparatorCells(cells []string) bool {
	for _, cell := range cells {
		trimmed := strings.TrimSpace(cell)
		if trimmed == "" {
			return false
		}
		for _, character := range trimmed {
			if character != '-' && character != ':' && character != ' ' {
				return false
			}
		}
	}
	return true
}

// isModuleTestDir 判断路径中是否包含名为 test 的目录段。
func isModuleTestDir(file string) bool {
	for _, segment := range strings.Split(filepath.ToSlash(file), "/") {
		if segment == "test" {
			return true
		}
	}
	return false
}

// collectGoFiles 收集 root 下需要检查的 go 文件（跳过忽略目录）。
func collectGoFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if skipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// packageNameOf 返回 go 文件的包名。
func packageNameOf(path string) (string, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.PackageClauseOnly)
	if err != nil {
		return "", err
	}
	return parsed.Name.Name, nil
}

// skipDir 判断扫描时应跳过的目录。
func skipDir(name string) bool {
	switch name {
	case ".git", ".superpowers", "node_modules", "vendor":
		return true
	}
	return false
}
