package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerate(t *testing.T) {
	t.Run("[BR-15/AC-03] 生成结果包含方法且可重复", func(t *testing.T) {
		dir := t.TempDir()
		writeFixture(t, dir, "auth.pb.go", "package pb\ntype LoginRsp struct { Code int32; Msg string }\n")
		writeFixture(t, dir, "auth_grpc.pb.go", "not a Go file")
		writeFixture(t, dir, "ignored_test.go", "not a Go file")
		if err := generate(dir); err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(dir, "auth_rsp.pb.go")
		first, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(first), "func (x *LoginRsp) SetErrorRsp(code int32, msg string)") {
			t.Fatalf("缺少响应方法：%s", first)
		}
		if err := generate(dir); err != nil {
			t.Fatal(err)
		}
		second, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(first, second) {
			t.Fatalf("重复生成应字节一致：%v", err)
		}
	})

	for _, tc := range []struct{ name, fields string }{
		{"缺少 Msg", "Code int32"},
		{"Code 类型错误", "Code int64; Msg string"},
	} {
		t.Run("[BR-15/AC-03] "+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFixture(t, dir, "a.pb.go", "package pb\ntype GoodRsp struct { Code int32; Msg string }\n")
			writeFixture(t, dir, "z.pb.go", "package pb\ntype BadRsp struct { "+tc.fields+" }\n")
			if err := generate(dir); err == nil || !strings.Contains(err.Error(), "BadRsp") {
				t.Fatalf("期望定位错误响应类型，实际：%v", err)
			}
			outputs, err := filepath.Glob(filepath.Join(dir, "*_rsp.pb.go"))
			if err != nil || len(outputs) != 0 {
				t.Fatalf("契约检查失败不得提前写入：%v (%v)", outputs, err)
			}
		})
	}
}

// writeFixture 将输入保持在各子测试拥有的目录，避免共享生成文件。
func writeFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
