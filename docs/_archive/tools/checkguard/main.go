package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	base := flag.String("Base", "HEAD", "差异比较基准，CI 中可传 origin/main")
	rootFlag := flag.String("Root", "", "仓库根目录，默认从当前目录向上查找 AGENTS.md")
	skipTests := flag.Bool("SkipTests", false, "只做静态检查，不执行 go test")
	allowSkip := flag.Bool("AllowSkip", false, "允许存在跳过的用例（仍会打印清单）")
	flag.Parse()

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "定位仓库根目录失败: %v\n", err)
		os.Exit(2)
	}

	guard := newChecker(root, *base, *skipTests, *allowSkip, os.Stdout)
	fmt.Printf("仓库根目录: %s\n", root)
	guard.run()

	if len(guard.violations) > 0 {
		fmt.Printf("\n结果：未通过，共 %d 项问题。\n", len(guard.violations))
		os.Exit(1)
	}
	fmt.Println("\n结果：全部检查通过。")
}

// resolveRoot 定位仓库根目录：优先使用参数，否则从当前目录向上查找 AGENTS.md。
func resolveRoot(flagValue string) (string, error) {
	if flagValue != "" {
		return filepath.Abs(flagValue)
	}
	current, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return resolveRootFrom(current)
}

// resolveRootFrom 从指定目录向上查找包含 AGENTS.md 的仓库根目录。
func resolveRootFrom(start string) (string, error) {
	current, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(current, "AGENTS.md")); err == nil {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("从 %s 向上没有找到 AGENTS.md", start)
		}
		current = parent
	}
}
