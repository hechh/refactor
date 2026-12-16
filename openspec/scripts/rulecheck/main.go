// Command rulecheck 执行可机械判定的代码规范检查。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type finding struct {
	path    string
	line    int
	message string
}

func main() {
	root := flag.String("root", ".", "需要检查的仓库根目录")
	flag.Parse()

	findings := checkRoot(*root)
	for _, item := range findings {
		fmt.Fprintf(os.Stderr, "%s:%d: %s\n", item.path, item.line, item.message)
	}
	if len(findings) > 0 {
		fmt.Fprintf(os.Stderr, "rulecheck: %d 项检查失败\n", len(findings))
		os.Exit(1)
	}
	fmt.Println("rulecheck: 通过")
}

// checkRoot 遍历仓库中的 Go 文件，跳过隐藏目录、依赖目录和测试夹具目录。
func checkRoot(root string) []finding {
	var findings []finding
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			findings = append(findings, finding{path: root, line: 1, message: fmt.Sprintf("遍历目录失败: %v", walkErr)})
			return nil
		}
		if entry.IsDir() {
			if path != root && shouldSkipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			findings = append(findings, finding{path: path, line: 1, message: fmt.Sprintf("计算相对路径失败: %v", relErr)})
			return nil
		}
		source, readErr := os.ReadFile(path)
		if readErr != nil {
			findings = append(findings, finding{path: filepath.ToSlash(relative), line: 1, message: fmt.Sprintf("读取文件失败: %v", readErr)})
			return nil
		}
		findings = append(findings, checkSource(filepath.ToSlash(relative), source)...)
		return nil
	})
	if err != nil {
		findings = append(findings, finding{path: root, line: 1, message: fmt.Sprintf("遍历仓库失败: %v", err)})
	}
	return findings
}

func shouldSkipDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "testdata"
}

// checkSource 检查单个 Go 源文件；代码规范 §5 始终检查，§3.1 检查非生成文件的导出文档。
func checkSource(relative string, source []byte) []finding {
	normalized := bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	formatted, formatErr := format.Source(normalized)
	if formatErr != nil {
		message := fmt.Sprintf("源码无法解析或格式化（代码规范 §5）: %v", formatErr)
		return []finding{{path: relative, line: 1, message: message}}
	}
	var findings []finding
	if !bytes.Equal(formatted, normalized) {
		findings = append(findings, finding{path: relative, line: 1, message: "代码格式不符合 gofmt（代码规范 §5）"})
	}
	if isGenerated(normalized) {
		return findings
	}

	fset := token.NewFileSet()
	file, parseErr := parser.ParseFile(fset, relative, normalized, parser.ParseComments)
	if parseErr != nil {
		findings = append(findings, finding{path: relative, line: 1, message: fmt.Sprintf("解析声明失败（代码规范 §5）: %v", parseErr)})
		return findings
	}
	return append(findings, collectDocFindings(relative, fset, file)...)
}

func isGenerated(source []byte) bool {
	for _, line := range strings.Split(string(source), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "package ") {
			return false
		}
		if strings.HasPrefix(trimmed, "// Code generated ") && strings.HasSuffix(trimmed, " DO NOT EDIT.") {
			return true
		}
	}
	return false
}

func collectDocFindings(relative string, fset *token.FileSet, file *ast.File) []finding {
	var findings []finding
	for _, declaration := range file.Decls {
		switch typed := declaration.(type) {
		case *ast.FuncDecl:
			if ast.IsExported(typed.Name.Name) {
				findings = append(findings, checkExportedDoc(relative, fset, typed.Pos(), typed.Name.Name, typed.Doc)...)
			}
		case *ast.GenDecl:
			if typed.Tok != token.TYPE {
				continue
			}
			findings = append(findings, collectTypeDocFindings(relative, fset, typed)...)
		}
	}
	return findings
}

func collectTypeDocFindings(relative string, fset *token.FileSet, declaration *ast.GenDecl) []finding {
	var findings []finding
	for _, specification := range declaration.Specs {
		typeSpec, ok := specification.(*ast.TypeSpec)
		if !ok || !ast.IsExported(typeSpec.Name.Name) {
			continue
		}
		doc := typeSpec.Doc
		if doc == nil {
			doc = declaration.Doc
		}
		findings = append(findings, checkExportedDoc(relative, fset, typeSpec.Pos(), typeSpec.Name.Name, doc)...)
		structType, ok := typeSpec.Type.(*ast.StructType)
		if ok {
			findings = append(findings, collectFieldDocFindings(relative, fset, structType)...)
		}
	}
	return findings
}

func collectFieldDocFindings(relative string, fset *token.FileSet, structType *ast.StructType) []finding {
	var findings []finding
	for _, field := range structType.Fields.List {
		if field.Doc != nil || field.Comment != nil {
			continue
		}
		for _, name := range field.Names {
			if ast.IsExported(name.Name) {
				message := fmt.Sprintf("导出字段 %s 缺少文档注释（代码规范 §3.1.6）", name.Name)
				findings = append(findings, finding{path: relative, line: fset.Position(name.Pos()).Line, message: message})
			}
		}
	}
	return findings
}

func checkExportedDoc(relative string, fset *token.FileSet, pos token.Pos, name string, doc *ast.CommentGroup) []finding {
	line := fset.Position(pos).Line
	if doc == nil || strings.TrimSpace(doc.Text()) == "" {
		message := fmt.Sprintf("导出声明 %s 缺少文档注释（代码规范 §3.1.1）", name)
		return []finding{{path: relative, line: line, message: message}}
	}
	words := strings.Fields(doc.Text())
	if len(words) == 0 || words[0] != name {
		message := fmt.Sprintf("导出声明 %s 的文档注释应以名称开头（代码规范 §3.1.1）", name)
		return []finding{{path: relative, line: line, message: message}}
	}
	return nil
}
