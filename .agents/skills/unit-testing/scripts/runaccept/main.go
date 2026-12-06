// runaccept 执行验收清单：逐行运行 go test 选择器并汇总结果。
//
// 清单每行给出包与测试选择器；工具执行 go test，命中测试记为通过、失败记为失败、
// 选择器没有命中任何测试记为未验证。退出码 1 表示存在失败或未验证项。
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// 退出码约定：0 表示全部通过，1 表示存在失败或未验证，2 表示参数或解析错误。
const (
	exitOK    = 0
	exitFail  = 1
	exitError = 2
)

// row 表示验收清单中的一行。
type row struct {
	ID       string
	Pkg      string
	Selector string
	Line     int
}

// main 解析参数并逐行执行验收清单。
func main() {
	os.Exit(run(os.Args[1:]))
}

// run 解析命令行参数、执行清单并输出汇总。
//
// 入参 args 为命令行参数（不含程序名）；返回退出码。
func run(args []string) int {
	options, err := parseOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		fmt.Fprintf(os.Stderr, "参数错误：%v\n", err)
		return exitError
	}

	rows, err := parseIndex(options.index)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析验收清单失败：%v\n", err)
		return exitError
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "验收清单没有数据行")
		return exitError
	}

	passed, failed, unverified := 0, 0, 0
	fmt.Printf("%-8s %-8s %s\n", "ID", "结果", "选择器")
	for _, item := range rows {
		result, output := execute(options.dir, item)
		switch result {
		case "通过":
			passed++
		case "未验证":
			unverified++
		default:
			failed++
		}
		fmt.Printf("%-8s %-8s %s\n", item.ID, result, item.Selector)
		if result != "通过" {
			for _, line := range tailLines(output, 3) {
				fmt.Printf("         %s\n", line)
			}
		}
	}

	fmt.Printf("合计：%d 行，通过 %d，失败 %d，未验证 %d\n", len(rows), passed, failed, unverified)
	if failed > 0 || unverified > 0 {
		return exitFail
	}
	return exitOK
}

// parseOptions 校验并返回命令行参数。
//
// 入参 args 为命令行参数（不含程序名）；返回解析结果或参数错误。
func parseOptions(args []string) (struct{ index, dir string }, error) {
	result := struct{ index, dir string }{}
	fs := flag.NewFlagSet("runaccept", flag.ContinueOnError)
	index := fs.String("index", "", "验收清单 Markdown 文件")
	dir := fs.String("dir", ".", "go test 执行目录，通常是模块根")
	if err := fs.Parse(args); err != nil {
		return result, err
	}
	if *index == "" {
		return result, fmt.Errorf("-index 不能为空")
	}
	result.index = *index
	result.dir = *dir
	return result, nil
}

// parseIndex 解析验收清单中「## 验收清单」章节的表格。
//
// 入参 path 为清单路径；返回数据行，章节缺失或表格为空时返回错误。
func parseIndex(path string) ([]row, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// 兼容带 BOM 的 UTF-8 文件，否则标题行会因前缀字符匹配不上。
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	lines := strings.Split(string(data), "\n")
	start := -1
	for index, line := range lines {
		if strings.TrimSpace(line) == "## 验收清单" {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("未找到「## 验收清单」章节")
	}

	var rows []row
	for index := start; index < len(lines); index++ {
		line := strings.TrimSpace(lines[index])
		if strings.HasPrefix(line, "## ") {
			break
		}
		if !strings.HasPrefix(line, "|") || isSeparator(line) || isHeader(line) {
			continue
		}
		cells := splitRow(line)
		if len(cells) < 6 {
			return nil, fmt.Errorf("第 %d 行列数不足，至少需要验收项、场景、预期结果、禁止的副作用、包、测试选择器", index+1)
		}
		if cells[0] == "" || cells[4] == "" || cells[5] == "" {
			return nil, fmt.Errorf("第 %d 行缺少 ID、包或测试选择器", index+1)
		}
		rows = append(rows, row{ID: cells[0], Pkg: cells[4], Selector: cells[5], Line: index + 1})
	}
	return rows, nil
}

// execute 运行一行对应的 go test 选择器。
//
// 入参 dir 为执行目录，item 为清单行；返回“通过/失败/未验证”与命令输出。
func execute(dir string, item row) (string, string) {
	command := exec.Command("go", "test", "-run", exactPattern(item.Selector), "-count=1", item.Pkg)
	command.Dir = dir
	command.Env = os.Environ()
	output, err := command.CombinedOutput()
	text := string(output)

	// go test 在过滤条件没有命中、包内没有测试或用例被跳过时仍可能以 0 退出，
	// 必须单独识别，否则会把漏测当成通过（跳过与未命中均记为未验证）。
	if strings.Contains(text, "no tests to run") || strings.Contains(text, "no test files") {
		return "未验证", text
	}
	if err != nil {
		return "失败", text
	}
	if strings.Contains(text, "--- SKIP") {
		return "未验证", text
	}
	return "通过", text
}

// exactPattern 把选择器转换为全匹配正则，避免前缀误命中。
//
// 入参 selector 为 go test -run 选择器（可用斜杠分隔子测试）；返回逐段加锚点的正则。
func exactPattern(selector string) string {
	segments := strings.Split(selector, "/")
	for index, segment := range segments {
		if segment == "" {
			continue
		}
		if !strings.HasPrefix(segment, "^") {
			segment = "^" + segment
		}
		if !strings.HasSuffix(segment, "$") {
			segment += "$"
		}
		segments[index] = segment
	}
	return strings.Join(segments, "/")
}

// tailLines 取输出的最后若干行，避免把整个测试日志刷到终端。
//
// 入参 text 为命令输出，count 为行数；返回非空行列表。
func tailLines(text string, count int) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	if len(lines) <= count {
		return lines
	}
	return lines[len(lines)-count:]
}

// isSeparator 判断表格分隔行。
//
// 入参 line 为表格行；返回是否为分隔行。
func isSeparator(line string) bool {
	for _, char := range line {
		if char != '|' && char != '-' && char != ':' && char != ' ' && char != '\t' {
			return false
		}
	}
	return strings.Contains(line, "-")
}

// isHeader 判断表头行。
//
// 入参 line 为表格行；返回是否为表头。
func isHeader(line string) bool {
	return strings.Contains(line, "验收项") && strings.Contains(line, "测试选择器")
}

// splitRow 按竖线拆分表格行并去掉首尾空单元格。
//
// 入参 line 为表格行；返回单元格列表。
func splitRow(line string) []string {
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
