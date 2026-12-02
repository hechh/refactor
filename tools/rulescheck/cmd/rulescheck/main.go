// Command rulescheck 按可机械判定的子集检查仓库是否遵守 .agents/rules/ 的约定。
package main

import (
	"flag"
	"fmt"
	"os"

	"refactor/tools/rulescheck"
)

func main() {
	root := flag.String("root", ".", "仓库根目录")
	flag.Parse()

	violations, err := rulescheck.Analyze(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rulescheck:", err)
		os.Exit(2)
	}
	if len(violations) == 0 {
		fmt.Println("rulescheck: no violations")
		return
	}
	for _, violation := range violations {
		fmt.Println(violation)
	}
	os.Exit(1)
}
