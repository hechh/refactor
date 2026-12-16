// rspgen 只修改生成流程传入的单个暂存文件，不扫描业务包或发布生成产物。
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const _SETTER_SOURCE = `
// SetErrorRsp 写入错误码及可公开的兼容消息，供统一响应器调用。
func (r *%s) SetErrorRsp(code int32, msg string) {
	r.Code = code
	r.Msg = msg
}
`

func main() {
	if len(os.Args) != 2 {
		slog.Error("用法：rspgen <暂存的协议生成文件>")
		os.Exit(2)
	}
	if err := rewriteResponses(context.Background(), os.Args[1]); err != nil {
		slog.Error("生成响应适配失败", "path", os.Args[1], "error", err)
		os.Exit(1)
	}
}

// rewriteResponses 先解析完整输入，再替换暂存文件；失败不会发布部分改写。
func rewriteResponses(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	input, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, input, parser.SkipObjectResolution)
	if err != nil {
		return err
	}

	var setters bytes.Buffer
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, spec := range group.Specs {
			response := spec.(*ast.TypeSpec)
			if isResponse(response) {
				// 字节缓冲写入不会返回错误，保留原文件字节仅在末尾追加方法。
				_, _ = fmt.Fprintf(&setters, _SETTER_SOURCE, response.Name.Name)
			}
		}
	}
	if setters.Len() == 0 {
		return ctx.Err()
	}

	return replaceFile(ctx, path, append(input, setters.Bytes()...), info.Mode().Perm())
}

// isResponse 只接受生成器可直接赋值的字段；别名、泛型和内嵌字段不属于当前协议。
func isResponse(spec *ast.TypeSpec) bool {
	if spec.Assign.IsValid() || spec.TypeParams != nil || !strings.HasSuffix(spec.Name.Name, "Rsp") {
		return false
	}
	structure, ok := spec.Type.(*ast.StructType)
	if !ok {
		return false
	}

	var hasCode, hasMsg bool
	for _, field := range structure.Fields.List {
		kind, ok := field.Type.(*ast.Ident)
		if !ok || len(field.Names) != 1 {
			continue
		}
		name := field.Names[0].Name
		hasCode = hasCode || (name == "Code" && kind.Name == "int32")
		hasMsg = hasMsg || (name == "Msg" && kind.Name == "string")
	}
	return hasCode && hasMsg
}

// replaceFile 把完整结果写到同目录，关闭文件后才尝试替换，以兼容 Windows 文件句柄语义。
func replaceFile(ctx context.Context, path string, content []byte, mode os.FileMode) (err error) {
	staged, err := os.CreateTemp(filepath.Dir(path), ".rspgen-*")
	if err != nil {
		return err
	}
	defer func() {
		// 必须先关闭再删除；清理失败时保留产生失败的原始原因。
		if closeErr := staged.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
		if removeErr := os.Remove(staged.Name()); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	if err := staged.Chmod(mode); err != nil {
		return err
	}
	if _, err := staged.Write(content); err != nil {
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	return os.Rename(staged.Name(), path)
}
