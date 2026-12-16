// 直接验证私有生成入口，以隔离命令行环境并观察暂存文件的实际变化。
package main

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

// Test_RewriteResponses_Eligibility 验证仅符合契约的响应类型获得 SetErrorRsp 适配，其余类型及字段不符的结构保持不变，覆盖 BR-22、AC-62。
func Test_RewriteResponses_Eligibility(t *testing.T) {
	cases := []struct {
		name       string
		typeName   string
		fields     string
		wantSetter bool
	}{
		{
			name:       "[BR-22/AC-62] 符合约定的响应获得错误适配",
			typeName:   "AdminRsp",
			fields:     "Code int32; Msg string; Data []byte",
			wantSetter: true,
		},
		{
			name:     "[BR-22/AC-62] 非响应保持不变",
			typeName: "AdminReq",
			fields:   "Code int32; Msg string",
		},
		{
			name:     "[BR-22/AC-62] 码类型不符时不生成",
			typeName: "AdminRsp",
			fields:   "Code int64; Msg string",
		},
		{
			name:     "[BR-22/AC-62] 消息类型不符时不生成",
			typeName: "AdminRsp",
			fields:   "Code int32; Msg *string",
		},
		{
			name:     "[BR-22/AC-62] 消息字段缺失时不生成",
			typeName: "AdminRsp",
			fields:   "Code int32",
		},
		{
			name:     "[BR-22/AC-62] 码字段缺失时不生成",
			typeName: "AdminRsp",
			fields:   "Msg string",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := "package pb\n\ntype " + tc.typeName + " struct { " + tc.fields + " }\n"
			path := writeFixture(t, input)
			if err := rewriteResponses(t.Context(), path); err != nil {
				t.Fatalf("rewriteResponses(%s): got %v; want nil", tc.typeName, err)
			}
			got := readFixture(t, path)
			if !tc.wantSetter {
				if got != input {
					t.Errorf("rewriteResponses(%s): got %q; want unchanged %q", tc.typeName, got, input)
				}
				return
			}
			assertSetter(t, tc.typeName, got)
		})
	}
}

// Test_RewriteResponses_PreservesFileOnFailure 验证解析失败或上下文取消时不替换暂存文件，覆盖 BR-22、AC-62。
func Test_RewriteResponses_PreservesFileOnFailure(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		cancel   bool
		wantErr  error
		wantType string
	}{
		{
			name:     "[BR-22/AC-62] 输入含合法响应但后续语法错误不替换文件",
			input:    "package pb\ntype AdminRsp struct { Code int32; Msg string }; type Broken struct {\n",
			wantType: "parse",
		},
		{
			name:    "[BR-22/AC-62] 取消时不替换文件",
			input:   "package pb\ntype AdminRsp struct { Code int32; Msg string }\n",
			cancel:  true,
			wantErr: context.Canceled,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, tc.input)
			ctx := t.Context()
			if tc.cancel {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			err := rewriteResponses(ctx, path)
			if tc.wantType == "parse" {
				var parseErrors interface{ Len() int }
				if !errors.As(err, &parseErrors) || parseErrors.Len() == 0 {
					t.Errorf("rewriteResponses(%q): got %v; want parser diagnostics", tc.input, err)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Errorf("rewriteResponses(%q): got %v; want %v", tc.input, err, tc.wantErr)
			}
			if got := readFixture(t, path); got != tc.input {
				t.Errorf("rewriteResponses failure: got %q; want original %q", got, tc.input)
			}
		})
	}
}

// assertSetter 核对方法签名和两个字段的赋值方向，避免只凭方法名称判定接口兼容。
func assertSetter(t *testing.T, typeName, source string) {
	t.Helper()
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "fixture.pb.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("解析 %s 输出: got %v; want valid Go", typeName, err)
	}
	var methods []string
	for _, decl := range file.Decls {
		if function, ok := decl.(*ast.FuncDecl); ok && function.Recv != nil {
			start := files.Position(function.Pos()).Offset
			end := files.Position(function.End()).Offset
			methods = append(methods, source[start:end])
		}
	}
	want := "func (r *" + typeName + ") SetErrorRsp(code int32, msg string) {\n\tr.Code = code\n\tr.Msg = msg\n}"
	if len(methods) != 1 || methods[0] != want {
		t.Errorf("rewriteResponses(%s): got %q; want exactly %q", typeName, methods, want)
	}
}

func writeFixture(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.pb.go")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatalf("写入测试夹具: got %v; want nil", err)
	}
	return path
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s: got %v; want nil", path, err)
	}
	return string(source)
}
