package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	// errNotGitRepo 表示当前目录没有 git，依赖改动文件的检查会被跳过。
	errNotGitRepo = errors.New("不是 git 仓库")

	// linkPattern 匹配 Markdown 行内链接的目标，兼容尖括号写法与锚点。
	linkPattern = regexp.MustCompile(`\]\(\s*(<[^>]*>|[^)\s]+)\s*\)`)

	// testDirPattern 匹配 {模块}/test/xxx_test.go 这种黑盒测试位置。
	testDirPattern = regexp.MustCompile(`(^|/)test/[^/]+_test\.go$`)
)

// checker 汇总一次门禁检查的状态与输出。
type checker struct {
	root       string
	base       string
	skipTests  bool
	allowSkip  bool
	out        io.Writer
	violations []string
}

func newChecker(root, base string, skipTests, allowSkip bool, out io.Writer) *checker {
	return &checker{
		root:      root,
		base:      base,
		skipTests: skipTests,
		allowSkip: allowSkip,
		out:       out,
	}
}

func (c *checker) pass(format string, args ...any) {
	fmt.Fprintf(c.out, "  [√] "+format+"\n", args...)
}

func (c *checker) fail(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	c.violations = append(c.violations, message)
	fmt.Fprintf(c.out, "  [×] %s\n", message)
}

func (c *checker) warn(format string, args ...any) {
	fmt.Fprintf(c.out, "  [!] "+format+"\n", args...)
}

// run 依次执行四段检查，最后打印变更范围供人工核对。
func (c *checker) run() {
	c.checkLinks()
	c.checkArtifacts()
	c.checkTestLocations()
	if c.skipTests {
		fmt.Fprintln(c.out, "== 4. Go 测试证据 ==")
		c.warn("已跳过 go test，提交前请单独执行：go test -count=1 ./...")
	} else {
		c.checkGoTests()
	}
	c.writeScopeHint()
}

// checkLinks 校验规范与文档中的相对链接是否可达。
func (c *checker) checkLinks() {
	fmt.Fprintln(c.out, "== 1. 规范与文档链接 ==")
	before := len(c.violations)
	for _, file := range c.linkFiles() {
		content, err := os.ReadFile(file)
		if err != nil {
			c.fail("读取 %s 失败: %v", c.display(file), err)
			continue
		}
		for _, target := range linkTargets(string(content)) {
			resolved := filepath.Join(filepath.Dir(file), filepath.FromSlash(target))
			if _, err := os.Stat(resolved); err != nil {
				c.fail("失效链接 %s -> %s", c.display(file), target)
			}
		}
	}
	if len(c.violations) == before {
		c.pass("规范与文档链接全部可达")
	}
}

// linkFiles 收集需要检查链接的文件：AGENTS.md、规范目录与本项目文档。
func (c *checker) linkFiles() []string {
	var files []string
	agents := filepath.Join(c.root, "AGENTS.md")
	if _, err := os.Stat(agents); err == nil {
		files = append(files, agents)
	}

	ruleDir := filepath.Join(c.root, ".agents", "rules")
	entries, err := os.ReadDir(ruleDir)
	if err != nil {
		c.fail("缺少规范目录 .agents/rules")
	} else {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				files = append(files, filepath.Join(ruleDir, entry.Name()))
			}
		}
	}

	docsDir := filepath.Join(c.root, "docs")
	_ = filepath.WalkDir(docsDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// linkTargets 从 Markdown 中取出相对链接目标，忽略外链与纯锚点。
func linkTargets(markdown string) []string {
	var targets []string
	for _, match := range linkPattern.FindAllStringSubmatch(markdown, -1) {
		target := strings.TrimSpace(match[1])
		target = strings.TrimPrefix(target, "<")
		target = strings.TrimSuffix(target, ">")
		if index := strings.IndexAny(target, "#?"); index >= 0 {
			target = target[:index]
		}
		if target == "" || strings.Contains(target, "://") {
			continue
		}
		targets = append(targets, target)
	}
	return targets
}

// checkArtifacts 校验进行中的变更是否带上固定章节：
// OpenSpec 变更（openspec/changes/<名称>/）与无工具时的独立变更说明（changes/<名称>.md）。
func (c *checker) checkArtifacts() {
	fmt.Fprintln(c.out, "== 2. 工件章节（OpenSpec / 变更说明） ==")
	before := len(c.violations)
	openspecCount := c.checkOpenSpecArtifacts()
	noteCount := c.checkChangeNotes()

	switch {
	case openspecCount == 0 && noteCount == 0:
		c.pass("当前没有进行中的变更")
	case len(c.violations) == before:
		c.pass("工件章节齐全（OpenSpec 变更 %d 个，独立变更说明 %d 份）", openspecCount, noteCount)
	}
}

// checkOpenSpecArtifacts 校验 OpenSpec 变更，并返回进行中的变更数量。
func (c *checker) checkOpenSpecArtifacts() int {
	changesDir := filepath.Join(c.root, "openspec", "changes")
	entries, err := os.ReadDir(changesDir)
	if err != nil {
		return 0
	}

	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "archive" {
			continue
		}
		count++
		dir := filepath.Join(changesDir, entry.Name())
		c.requireSection(
			filepath.Join(dir, "proposal.md"),
			"## 边界与契约影响声明",
			fmt.Sprintf("变更 %s 缺少 proposal.md", entry.Name()),
			fmt.Sprintf("变更 %s 的 proposal.md 缺少「边界与契约影响声明」章节", entry.Name()),
		)
		c.requireSection(
			filepath.Join(dir, "tasks.md"),
			"## 契约验证清单",
			fmt.Sprintf("变更 %s 缺少 tasks.md", entry.Name()),
			fmt.Sprintf("变更 %s 的 tasks.md 缺少「契约验证清单」章节", entry.Name()),
		)
	}
	return count
}

// checkChangeNotes 校验 changes/ 下的独立变更说明，并返回参与检查的文件数量。
// 以 _ 开头的文件视为模板不参与检查，子目录（如 archive）整体跳过。
func (c *checker) checkChangeNotes() int {
	notesDir := filepath.Join(c.root, "changes")
	entries, err := os.ReadDir(notesDir)
	if err != nil {
		return 0
	}

	count := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".md") || strings.HasPrefix(name, "_") {
			continue
		}
		count++
		content, err := os.ReadFile(filepath.Join(notesDir, name))
		if err != nil {
			c.fail("读取变更说明 %s 失败: %v", name, err)
			continue
		}
		if !hasHeading(string(content), "## 边界与契约影响声明") {
			c.fail("变更说明 %s 缺少「边界与契约影响声明」章节", name)
		}
		if !hasHeading(string(content), "## 契约验证清单") {
			c.fail("变更说明 %s 缺少「契约验证清单」章节", name)
		}
	}
	return count
}

// requireSection 要求文件存在且包含指定二级标题。
func (c *checker) requireSection(path, heading, missingMessage, noHeadingMessage string) {
	content, err := os.ReadFile(path)
	if err != nil {
		c.fail("%s", missingMessage)
		return
	}
	if !hasHeading(string(content), heading) {
		c.fail("%s", noHeadingMessage)
	}
}

// hasHeading 判断内容中是否存在以指定文本开头的二级标题行。
func hasHeading(content, heading string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), heading) {
			return true
		}
	}
	return false
}

// checkTestLocations 校验改动的测试文件是否放在 {模块}/test/ 下。
func (c *checker) checkTestLocations() {
	fmt.Fprintln(c.out, "== 3. Go 测试文件位置 ==")
	before := len(c.violations)
	changed, err := c.changedFiles()
	if errors.Is(err, errNotGitRepo) {
		c.pass("当前目录不是 git 仓库，跳过")
		return
	}
	if err != nil {
		c.fail("读取改动文件失败: %v", err)
		return
	}

	checked := 0
	for _, file := range changed {
		if !strings.HasSuffix(file, "_test.go") {
			continue
		}
		checked++
		content, _ := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(file)))
		if misplacedTestFile(file, string(content)) {
			c.fail("测试文件不在 {模块}/test/ 下且未注明白盒理由: %s", file)
		}
	}

	switch {
	case checked == 0:
		c.pass("本次没有改动 Go 测试文件")
	case len(c.violations) == before:
		c.pass("测试文件位置合规（检查 %d 个测试文件）", checked)
	}
}

// misplacedTestFile 判断测试文件是否既不在 test 目录下、又未注明白盒理由。
func misplacedTestFile(path, content string) bool {
	if !strings.HasSuffix(path, "_test.go") {
		return false
	}
	if testDirPattern.MatchString(filepath.ToSlash(path)) {
		return false
	}
	return !strings.Contains(headLines(content, 20), "白盒")
}

// checkGoTests 逐个模块执行 go test 并核对执行记录。
func (c *checker) checkGoTests() {
	fmt.Fprintln(c.out, "== 4. Go 测试证据 ==")
	modules, err := findModules(c.root)
	if err != nil {
		c.fail("扫描 Go 模块失败: %v", err)
		return
	}
	if len(modules) == 0 {
		c.pass("没有找到 Go 模块，跳过")
		return
	}

	for _, module := range modules {
		name := c.display(module)
		summary, exitCode, err := runGoTest(module)
		if err != nil {
			c.fail("模块 %s 执行 go test 失败: %v", name, err)
			continue
		}
		switch {
		case len(summary.failed) > 0:
			c.fail("模块 %s 有用例失败: %s", name, joinLimited(summary.failed))
		case exitCode != 0 || summary.packageFailed:
			c.fail("模块 %s 的 go test 未通过（退出码 %d，可能是编译错误）: %s", name, exitCode, tailLines(summary.raw, 3))
		case len(summary.skipped) > 0:
			if c.allowSkip {
				c.warn("模块 %s 跳过用例（按约定视为「未验证」）: %s", name, joinLimited(summary.skipped))
			} else {
				c.fail("模块 %s 有用例被跳过，按约定计为未验证: %s（确认可接受后加 -AllowSkip）", name, joinLimited(summary.skipped))
			}
		default:
			c.pass("模块 %s 测试通过（%d 个用例）", name, len(summary.passed))
		}
	}
}

// writeScopeHint 打印变更范围与人工核对提醒。
func (c *checker) writeScopeHint() {
	fmt.Fprintln(c.out, "== 变更范围（供人工核对边界与契约） ==")
	if _, err := os.Stat(filepath.Join(c.root, ".git")); err != nil {
		fmt.Fprintln(c.out, "  非 git 仓库，跳过")
		return
	}
	if stat, err := runGit(c.root, "diff", "--stat", c.base, "--"); err == nil {
		for _, line := range nonEmptyLines(stat) {
			fmt.Fprintf(c.out, "  %s\n", line)
		}
	}
	if status, err := runGit(c.root, "status", "--short"); err == nil {
		for _, line := range nonEmptyLines(status) {
			fmt.Fprintf(c.out, "  %s\n", line)
		}
	}
	fmt.Fprintln(c.out, "  提醒：逐条回答「边界四问」，并确认契约验证清单（tasks.md 或 changes/*.md）已按真实执行记录填写。")
}

// display 把绝对路径转成相对仓库根目录的形式。
func (c *checker) display(path string) string {
	relative, err := filepath.Rel(c.root, path)
	if err != nil || relative == "." {
		return path
	}
	return filepath.ToSlash(relative)
}

// changedFiles 返回相对比较基准改动过的文件，包含未跟踪文件。
func (c *checker) changedFiles() ([]string, error) {
	if _, err := os.Stat(filepath.Join(c.root, ".git")); err != nil {
		return nil, errNotGitRepo
	}
	diff, err := runGit(c.root, "diff", "--name-only", "--diff-filter=ACMR", c.base, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := runGit(c.root, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	for _, line := range nonEmptyLines(diff + "\n" + untracked) {
		seen[strings.TrimSpace(line)] = true
	}
	files := make([]string, 0, len(seen))
	for file := range seen {
		files = append(files, file)
	}
	sort.Strings(files)
	return files, nil
}

// testSummary 是 go test -json 的事件汇总。
type testSummary struct {
	passed        []string
	failed        []string
	skipped       []string
	packageFailed bool
	raw           string
}

// testEvent 对应 go test -json 的单行事件。
type testEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// parseGoTestJSON 解析 go test -json 输出，只统计用例级事件。
func parseGoTestJSON(raw string) testSummary {
	summary := testSummary{raw: raw}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event testEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		switch event.Action {
		case "pass":
			if event.Test != "" {
				summary.passed = append(summary.passed, event.Test)
			}
		case "fail":
			if event.Test != "" {
				summary.failed = append(summary.failed, event.Test)
			} else {
				// 包级失败通常意味着编译错误。
				summary.packageFailed = true
			}
		case "skip":
			// 包级 skip 表示该包没有测试文件，不算“跳过用例”。
			if event.Test != "" {
				summary.skipped = append(summary.skipped, event.Test)
			}
		}
	}
	return summary
}

// runGoTest 在模块目录执行 go test -json。
func runGoTest(moduleDir string) (testSummary, int, error) {
	command := exec.Command("go", "test", "-count=1", "-json", "./...")
	command.Dir = moduleDir
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	exitCode := 0
	if err := command.Run(); err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			return testSummary{}, 0, err
		}
		exitCode = exitError.ExitCode()
	}

	raw := stdout.String()
	if stderr.Len() > 0 {
		raw += stderr.String()
	}
	return parseGoTestJSON(raw), exitCode, nil
}

// findModules 找出仓库内的 Go 模块目录，限制在两层以内并跳过隐藏目录与 vendor。
func findModules(root string) ([]string, error) {
	var modules []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			name := entry.Name()
			if name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			relative, _ := filepath.Rel(root, path)
			if strings.Count(filepath.ToSlash(relative), "/") >= 3 {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == "go.mod" {
			modules = append(modules, filepath.Dir(path))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(modules)
	return modules, nil
}

// runGit 在指定目录执行 git 命令并返回标准输出。
func runGit(dir string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout bytes.Buffer
	command.Stdout = &stdout
	if err := command.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// headLines 返回内容的前 n 行。
func headLines(content string, n int) string {
	lines := strings.Split(content, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// tailLines 返回内容的后 n 行，用于展示编译错误。
func tailLines(content string, n int) string {
	lines := nonEmptyLines(content)
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// nonEmptyLines 按行拆分并去掉空行与首尾空白。
func nonEmptyLines(content string) []string {
	var lines []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// joinLimited 拼接名称列表，最多展示 5 项。
func joinLimited(items []string) string {
	const limit = 5
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:limit], ", ") + fmt.Sprintf(" 等 %d 项", len(items))
}
