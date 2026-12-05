// testaudit 实现补测审计的机械核对部分。
//
// 工具只读不写，从三个来源收集证据：包级哨兵错误（errors.New 或 fmt.Errorf 声明的变量）、
// go test 覆盖率文件中的导出函数执行情况，以及技能自身产出的验收标准表格。
// 输出缺口清单，存在缺口时以退出码 1 结束。
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// 退出码约定：0 表示无缺口，1 表示存在缺口，2 表示参数或解析错误。
const (
	exitOK    = 0
	exitGap   = 1
	exitError = 2
)

// sentinelRef 描述一个哨兵错误及其是否被测试引用。
type sentinelRef struct {
	Pkg        string `json:"pkg"`
	Name       string `json:"name"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Exported   bool   `json:"exported"`
	Referenced bool   `json:"referenced"`
}

// funcRef 描述一个函数或方法在覆盖率文件中的执行情况。
type funcRef struct {
	Pkg        string `json:"pkg"`
	Recv       string `json:"recv,omitempty"`
	Name       string `json:"name"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Exported   bool   `json:"exported"`
	Statements int    `json:"statements"`
	Covered    int    `json:"covered"`

	// endLine 用于把覆盖率块归入所属函数，不参与 JSON 输出。
	endLine int
}

// criteriaGap 描述验收标准中某一行的不合格项。
type criteriaGap struct {
	Line   int      `json:"line"`
	Issues []string `json:"issues"`
}

// auditReport 是工具的完整输出，JSON 模式直接序列化该结构。
type auditReport struct {
	Sentinels      []sentinelRef `json:"sentinels"`
	UncoveredFuncs []funcRef     `json:"uncoveredFuncs"`
	CriteriaRows   int           `json:"criteriaRows"`
	CriteriaGaps   []criteriaGap `json:"criteriaGaps"`
	Summary        string        `json:"summary"`
	GapCount       int           `json:"gapCount"`
}

// coverBlock 表示覆盖率文件中的一段语句块。
type coverBlock struct {
	startLine int
	stmts     int
	count     int
}

// sourceFile 描述一个参与审计的 Go 源文件。
type sourceFile struct {
	absPath string
	relPath string
	dirRel  string
	pkg     string
	isTest  bool
}

// options 汇总命令行参数。
type options struct {
	dir      string
	criteria string
	cover    string
	jsonMode bool
}

// main 解析参数并执行审计，按缺口情况设置退出码。
func main() {
	os.Exit(run(os.Args[1:]))
}

// run 解析命令行参数、执行三类检查并输出结果。
//
// 入参 args 为命令行参数（不含程序名）；返回退出码。
func run(args []string) int {
	opts, err := parseOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		fmt.Fprintf(os.Stderr, "参数错误：%v\n", err)
		return exitError
	}

	absDir, err := filepath.Abs(opts.dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析目录失败：%v\n", err)
		return exitError
	}
	root, modulePath := findModuleRoot(absDir)

	files, err := collectFiles(root, absDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "遍历源码失败：%v\n", err)
		return exitError
	}

	sentinels, funcs := parseSources(files)
	idents, err := collectTestIdents(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析测试文件失败：%v\n", err)
		return exitError
	}
	for i := range sentinels {
		sentinels[i].Referenced = idents[sentinels[i].Name]
	}

	if opts.cover != "" {
		blocks, err := parseCoverProfile(opts.cover, modulePath, files)
		if err != nil {
			fmt.Fprintf(os.Stderr, "解析覆盖率文件失败：%v\n", err)
			return exitError
		}
		funcs = applyCoverage(funcs, blocks)
	}

	report, err := buildReport(sentinels, funcs, opts.criteria, opts.cover != "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "生成报告失败：%v\n", err)
		return exitError
	}
	if opts.jsonMode {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			fmt.Fprintf(os.Stderr, "输出 JSON 失败：%v\n", err)
			return exitError
		}
	} else {
		printReport(report)
	}

	if report.GapCount > 0 {
		return exitGap
	}
	return exitOK
}

// parseOptions 校验并返回命令行参数。
//
// 入参 args 为命令行参数（不含程序名）；返回解析结果或参数错误。
func parseOptions(args []string) (options, error) {
	fs := flag.NewFlagSet("testaudit", flag.ContinueOnError)
	dir := fs.String("dir", ".", "待审计的目录，通常是 Go 模块根或其中的子目录")
	criteria := fs.String("criteria", "", "验收标准文件（技能生成的 Markdown），用于核对用例与结果")
	cover := fs.String("cover", "", "go test 生成的覆盖率文件，启用零覆盖导出函数检查")
	jsonMode := fs.Bool("json", false, "以 JSON 输出结果")

	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if *dir == "" {
		return options{}, fmt.Errorf("-dir 不能为空")
	}
	return options{dir: *dir, criteria: *criteria, cover: *cover, jsonMode: *jsonMode}, nil
}

// findModuleRoot 从 start 向上查找 go.mod，返回模块根目录与模块路径。
//
// 入参 start 为绝对目录；返回模块根目录和模块路径，未找到时以 start 为根且模块路径为空。
func findModuleRoot(start string) (string, string) {
	current := start
	for {
		gomod := filepath.Join(current, "go.mod")
		if data, err := os.ReadFile(gomod); err == nil {
			return current, parseModulePath(string(data))
		}
		parent := filepath.Dir(current)
		if parent == current {
			return start, ""
		}
		current = parent
	}
}

// parseModulePath 从 go.mod 内容中提取模块路径。
//
// 入参 content 为 go.mod 文本；返回 module 行的值，缺失时返回空字符串。
func parseModulePath(content string) string {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			return fields[1]
		}
	}
	return ""
}

// collectFiles 遍历 auditRoot 下的 Go 源文件，跳过隐藏目录、vendor 与 testdata。
//
// 入参 root 为模块根目录，auditRoot 为本次审计范围；返回源文件列表。
func collectFiles(root, auditRoot string) ([]sourceFile, error) {
	var files []sourceFile
	err := filepath.WalkDir(auditRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != auditRoot && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}

		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, sourceFile{
			absPath: path,
			relPath: filepath.ToSlash(relPath),
			dirRel:  filepath.ToSlash(filepath.Dir(relPath)),
			isTest:  strings.HasSuffix(entry.Name(), "_test.go"),
		})
		return nil
	})
	return files, err
}

// parseSources 解析非测试文件，收集哨兵错误与函数声明。
//
// 入参 files 为源文件列表；返回哨兵列表与函数列表。
func parseSources(files []sourceFile) ([]sentinelRef, []funcRef) {
	var sentinels []sentinelRef
	var funcs []funcRef
	fset := token.NewFileSet()

	for _, file := range files {
		if file.isTest {
			continue
		}
		parsed, err := parser.ParseFile(fset, file.absPath, nil, parser.ParseComments)
		if err != nil {
			continue
		}
		pkgName := parsed.Name.Name
		for _, decl := range parsed.Decls {
			switch typed := decl.(type) {
			case *ast.GenDecl:
				if typed.Tok != token.VAR {
					continue
				}
				sentinels = append(sentinels, collectSentinels(fset, file, pkgName, typed)...)
			case *ast.FuncDecl:
				funcs = append(funcs, toFuncRef(fset, file, pkgName, typed))
			}
		}
	}
	return sentinels, funcs
}

// collectSentinels 从一个包级 var 声明中提取哨兵错误。
//
// 入参 fset 为文件集，file 为所属源文件，pkgName 为包名，decl 为 var 声明；
// 返回该声明中所有哨兵错误。
func collectSentinels(fset *token.FileSet, file sourceFile, pkgName string, decl *ast.GenDecl) []sentinelRef {
	var result []sentinelRef
	for _, spec := range decl.Specs {
		valueSpec, ok := spec.(*ast.ValueSpec)
		if !ok || !isSentinelValue(valueSpec) {
			continue
		}
		for _, name := range valueSpec.Names {
			result = append(result, sentinelRef{
				Pkg:      pkgName,
				Name:     name.Name,
				File:     file.relPath,
				Line:     fset.Position(name.Pos()).Line,
				Exported: ast.IsExported(name.Name),
			})
		}
	}
	return result
}

// isSentinelValue 判断 var 声明是否由 errors.New 或 fmt.Errorf 初始化。
//
// 入参 spec 为变量声明；返回是否属于哨兵错误。
func isSentinelValue(spec *ast.ValueSpec) bool {
	for _, value := range spec.Values {
		call, ok := value.(*ast.CallExpr)
		if !ok {
			continue
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		ident, ok := selector.X.(*ast.Ident)
		if !ok {
			continue
		}
		if (ident.Name == "errors" && selector.Sel.Name == "New") ||
			(ident.Name == "fmt" && selector.Sel.Name == "Errorf") {
			return true
		}
	}
	return false
}

// toFuncRef 把函数声明转换为覆盖率统计条目。
//
// 入参 fset 为文件集，file 为所属源文件，pkgName 为包名，decl 为函数声明；返回函数条目。
func toFuncRef(fset *token.FileSet, file sourceFile, pkgName string, decl *ast.FuncDecl) funcRef {
	ref := funcRef{
		Pkg:      pkgName,
		Name:     decl.Name.Name,
		File:     file.relPath,
		Line:     fset.Position(decl.Pos()).Line,
		Exported: ast.IsExported(decl.Name.Name),
		endLine:  fset.Position(decl.End()).Line,
	}
	if decl.Recv != nil && len(decl.Recv.List) > 0 {
		ref.Recv = receiverName(decl.Recv.List[0].Type)
	}
	return ref
}

// receiverName 提取方法接收者的类型名，忽略指针与泛型参数。
//
// 入参 expr 为接收者类型表达式；返回类型名。
func receiverName(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.StarExpr:
		return receiverName(typed.X)
	case *ast.IndexExpr:
		return receiverName(typed.X)
	case *ast.IndexListExpr:
		return receiverName(typed.X)
	case *ast.Ident:
		return typed.Name
	default:
		return ""
	}
}

// collectTestIdents 收集模块内所有测试文件出现过的标识符，用于判断哨兵是否被引用。
//
// 入参 root 为模块根目录；返回标识符集合。该判断是启发式的，跨包同名可能误判，报告中需说明。
func collectTestIdents(root string) (map[string]bool, error) {
	idents := make(map[string]bool)
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), "_test.go") {
			return nil
		}
		parsed, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			if ident, ok := node.(*ast.Ident); ok {
				idents[ident.Name] = true
			}
			return true
		})
		return nil
	})
	return idents, err
}

// parseCoverProfile 解析 go test 覆盖率文件，按模块内相对路径聚合语句块。
//
// 入参 path 为覆盖率文件，modulePath 为模块路径，files 为已收集的源文件；
// 返回相对路径到语句块的映射。
func parseCoverProfile(path, modulePath string, files []sourceFile) (map[string][]coverBlock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(files))
	for _, file := range files {
		known[file.relPath] = true
	}

	blocks := make(map[string][]coverBlock)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		block, relPath, ok := parseCoverLine(line, modulePath, known)
		if !ok {
			continue
		}
		blocks[relPath] = append(blocks[relPath], block)
	}
	return blocks, nil
}

// parseCoverLine 解析单行覆盖率记录，并把文件路径换算为模块内相对路径。
//
// 入参 line 为一行记录，modulePath 为模块路径，known 为已知相对路径集合；
// 返回语句块、相对路径与是否解析成功。
func parseCoverLine(line, modulePath string, known map[string]bool) (coverBlock, string, bool) {
	colon := strings.LastIndex(line, ":")
	if colon < 0 {
		return coverBlock{}, "", false
	}
	name := line[:colon]
	rest := strings.Fields(line[colon+1:])
	if len(rest) != 3 {
		return coverBlock{}, "", false
	}
	span := strings.Split(rest[0], ",")
	if len(span) != 2 {
		return coverBlock{}, "", false
	}
	startText := span[0]
	if dot := strings.Index(startText, "."); dot >= 0 {
		startText = startText[:dot]
	}
	startLine, err := strconv.Atoi(startText)
	if err != nil {
		return coverBlock{}, "", false
	}
	stmts, err := strconv.Atoi(rest[1])
	if err != nil {
		return coverBlock{}, "", false
	}
	count, err := strconv.Atoi(rest[2])
	if err != nil {
		return coverBlock{}, "", false
	}

	relPath := normalizeCoverPath(name, modulePath, known)
	if relPath == "" {
		return coverBlock{}, "", false
	}
	return coverBlock{startLine: startLine, stmts: stmts, count: count}, relPath, true
}

// normalizeCoverPath 把覆盖率文件中的包路径换算为模块内相对路径。
//
// 入参 name 为覆盖率记录中的文件标识，modulePath 为模块路径，known 为已知相对路径集合；
// 返回相对路径，无法匹配时返回空字符串。
func normalizeCoverPath(name, modulePath string, known map[string]bool) string {
	name = filepath.ToSlash(name)
	if modulePath != "" && strings.HasPrefix(name, modulePath+"/") {
		return strings.TrimPrefix(name, modulePath+"/")
	}
	if known[name] {
		return name
	}
	for relPath := range known {
		if strings.HasSuffix(name, "/"+relPath) || strings.HasSuffix(name, relPath) {
			return relPath
		}
	}
	return ""
}

// applyCoverage 把语句块统计填入函数条目，只保留已执行语句数。
//
// 入参 funcs 为函数列表，blocks 为相对路径到语句块的映射；返回带覆盖统计的函数列表。
func applyCoverage(funcs []funcRef, blocks map[string][]coverBlock) []funcRef {
	for i := range funcs {
		total, covered := 0, 0
		for _, block := range blocks[funcs[i].File] {
			if block.startLine < funcs[i].Line || block.startLine > funcs[i].endLine {
				continue
			}
			total += block.stmts
			if block.count > 0 {
				covered += block.stmts
			}
		}
		funcs[i].Statements = total
		funcs[i].Covered = covered
	}
	return funcs
}

// buildReport 汇总三类检查结果并生成缺口计数与摘要。
//
// 入参 sentinels 为哨兵列表，funcs 为函数列表，criteriaPath 为验收标准文件，hasCover 表示是否提供覆盖率；
// 返回审计报告；验收标准文件无法解析时返回错误，避免把“没读到”误当成通过。
func buildReport(sentinels []sentinelRef, funcs []funcRef, criteriaPath string, hasCover bool) (auditReport, error) {
	report := auditReport{Sentinels: sentinels}

	unreferenced := 0
	for _, sentinel := range sentinels {
		if !sentinel.Referenced {
			unreferenced++
		}
	}
	for _, fn := range funcs {
		if !hasCover || !fn.Exported || fn.Statements == 0 {
			continue
		}
		if fn.Covered == 0 {
			report.UncoveredFuncs = append(report.UncoveredFuncs, fn)
		}
	}

	if criteriaPath != "" {
		rows, gaps, err := parseCriteria(criteriaPath)
		if err != nil {
			return auditReport{}, fmt.Errorf("解析验收标准失败：%w", err)
		}
		if rows == 0 {
			gaps = append(gaps, criteriaGap{Line: 0, Issues: []string{"验收标准没有数据行"}})
		}
		report.CriteriaRows = rows
		report.CriteriaGaps = gaps
	}

	report.GapCount = unreferenced + len(report.UncoveredFuncs) + len(report.CriteriaGaps)
	report.Summary = fmt.Sprintf(
		"补测审计：哨兵 %d（未断言 %d），导出函数 %d（零覆盖 %d），验收标准 %d 行（不合格 %d）；缺口 %d",
		len(sentinels), unreferenced, countExported(funcs), len(report.UncoveredFuncs),
		report.CriteriaRows, len(report.CriteriaGaps), report.GapCount,
	)
	return report, nil
}

// countExported 统计导出函数数量。
//
// 入参 funcs 为函数列表；返回导出函数个数。
func countExported(funcs []funcRef) int {
	count := 0
	for _, fn := range funcs {
		if fn.Exported {
			count++
		}
	}
	return count
}

// parseCriteria 解析技能产出的验收标准表格，登记缺少用例或结果不合格的行。
//
// 入参 path 为验收标准文件路径；返回数据行数、缺口列表与解析错误。
func parseCriteria(path string) (int, []criteriaGap, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, err
	}

	lines := strings.Split(string(data), "\n")
	start := -1
	for index, line := range lines {
		if strings.TrimSpace(line) == "## 验收标准" {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return 0, nil, fmt.Errorf("未找到「## 验收标准」章节")
	}

	rows := 0
	var gaps []criteriaGap
	for index := start; index < len(lines); index++ {
		line := strings.TrimSpace(lines[index])
		if strings.HasPrefix(line, "## ") {
			break
		}
		if !strings.HasPrefix(line, "|") || isTableSeparator(line) || isTableHeader(line) {
			continue
		}
		rows++
		cells := splitTableRow(line)
		issues := criteriaIssues(cells)
		if len(issues) > 0 {
			gaps = append(gaps, criteriaGap{Line: index + 1, Issues: issues})
		}
	}
	return rows, gaps, nil
}

// criteriaIssues 检查一行验收标准是否具备用例与执行结果。
//
// 入参 cells 为表格单元格；返回问题描述列表。
func criteriaIssues(cells []string) []string {
	if len(cells) < 6 {
		return []string{"列数不足，至少需要验收项、场景、预期结果、禁止的副作用、用例、结果"}
	}

	var issues []string
	if cellEmpty(cells[1]) {
		issues = append(issues, "缺少场景")
	}

	// 不适用项按验收规范登记状态与依据，不要求用例；其余项必须有用例且结果为通过。
	switch {
	case strings.Contains(cells[5], "不适用"):
		if !strings.Contains(cells[5], "依据") {
			issues = append(issues, "不适用项未写明依据")
		}
		return issues
	case strings.Contains(cells[5], "未通过"):
		issues = append(issues, "结果未通过")
	case strings.Contains(cells[5], "未验证"):
		issues = append(issues, "结果未验证")
	case !strings.Contains(cells[5], "通过"):
		issues = append(issues, "结果未登记")
	}

	if cellEmpty(cells[4]) || strings.Contains(cells[4], "<") {
		issues = append(issues, "缺少用例")
	}
	return issues
}

// cellEmpty 判断单元格是否为空或仍是模板占位。
//
// 入参 cell 为单元格文本；返回是否为空。
func cellEmpty(cell string) bool {
	trimmed := strings.TrimSpace(cell)
	return trimmed == "" || trimmed == "-" || trimmed == "—"
}

// isTableSeparator 判断表格分隔行，例如 | :--- | --- |。
//
// 入参 line 为表格行；返回是否为分隔行。
func isTableSeparator(line string) bool {
	for _, char := range line {
		if char != '|' && char != '-' && char != ':' && char != ' ' && char != '\t' {
			return false
		}
	}
	return strings.Contains(line, "-")
}

// isTableHeader 判断表头行，表头包含验收项、场景与预期结果等列名。
//
// 入参 line 为表格行；返回是否为表头。
func isTableHeader(line string) bool {
	return strings.Contains(line, "验收项") && strings.Contains(line, "场景") && strings.Contains(line, "预期结果")
}

// splitTableRow 按竖线拆分表格行并去掉首尾空单元格。
//
// 入参 line 为表格行；返回单元格列表。
func splitTableRow(line string) []string {
	parts := strings.Split(line, "|")
	if len(parts) > 0 && strings.TrimSpace(parts[0]) == "" {
		parts = parts[1:]
	}
	if len(parts) > 0 && strings.TrimSpace(parts[len(parts)-1]) == "" {
		parts = parts[:len(parts)-1]
	}
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cells = append(cells, strings.TrimSpace(part))
	}
	return cells
}

// printReport 以人类可读格式输出报告与缺口明细。
//
// 入参 report 为审计结果；无返回值。
func printReport(report auditReport) {
	fmt.Println(report.Summary)
	if report.GapCount == 0 {
		return
	}

	fmt.Println("缺口：")
	for _, sentinel := range report.Sentinels {
		if sentinel.Referenced {
			continue
		}
		fmt.Printf("- 哨兵 %s.%s（%s:%d）未被任何测试引用\n",
			sentinel.Pkg, sentinel.Name, sentinel.File, sentinel.Line)
	}
	sort.Slice(report.UncoveredFuncs, func(i, j int) bool {
		if report.UncoveredFuncs[i].File != report.UncoveredFuncs[j].File {
			return report.UncoveredFuncs[i].File < report.UncoveredFuncs[j].File
		}
		return report.UncoveredFuncs[i].Line < report.UncoveredFuncs[j].Line
	})
	for _, fn := range report.UncoveredFuncs {
		name := fn.Name
		if fn.Recv != "" {
			name = fn.Recv + "." + fn.Name
		}
		fmt.Printf("- 导出函数 %s.%s（%s:%d）覆盖率 0.0%%（语句 %d）\n",
			fn.Pkg, name, fn.File, fn.Line, fn.Statements)
	}
	for _, gap := range report.CriteriaGaps {
		fmt.Printf("- 验收标准第 %d 行：%s\n", gap.Line, strings.Join(gap.Issues, "；"))
	}
}
