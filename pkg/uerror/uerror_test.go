package uerror_test

import (
	"errors"
	"testing"

	"platform-admin/pkg/uerror"
)

type testCode int32

const (
	_ORIGINAL_CODE    testCode = 101
	_REPLACEMENT_CODE testCode = 102
)

// Test_Wrap_PreservesIdentity 验证透传不新建错误、不修改已有分类，也不把 nil 转成非空接口。
func Test_Wrap_PreservesIdentity(t *testing.T) {
	cause := errors.New("读入失败")
	coded := uerror.Errorf(_ORIGINAL_CODE, "读取记录: %w", cause)
	cases := []struct {
		name  string
		input error
	}{
		{name: "[BR-01/AC-02] 保留已赋码错误的实例和分类", input: coded},
		{name: "[BR-01/AC-02] 不为普通错误隐式赋码", input: cause},
		{name: "[BR-01/AC-02] 空输入保留成功语义", input: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got error = uerror.Wrap(tc.input)
			if got != tc.input {
				t.Errorf("Wrap(%T) = %T(%v), want same value %T(%v)", tc.input, got, got, tc.input, tc.input)
			}
			if tc.input == coded {
				if code := coded.GetCode(); code != int32(_ORIGINAL_CODE) {
					t.Errorf("Wrap(coded) 原错误码 got %d, want %d", code, _ORIGINAL_CODE)
				}
				if !errors.Is(got, cause) {
					t.Errorf("errors.Is(Wrap(coded), %v) = false, want true", cause)
				}
			}
		})
	}
}

// Test_Wrapf_ReplacesCode 验证改码发生在新载体上，原诊断和链仍可读取。
func Test_Wrapf_ReplacesCode(t *testing.T) {
	cause := errors.New("读入失败")
	original := uerror.Errorf(_ORIGINAL_CODE, "读取记录: %w", cause)
	cases := []struct {
		name    string
		input   error
		wantMsg string
	}{
		{
			name:    "[BR-01/AC-02] 为普通错误赋码",
			input:   cause,
			wantMsg: "读入失败",
		},
		{
			name:    "[BR-01/AC-02] 改码但保留原载体",
			input:   original,
			wantMsg: "读取记录: 读入失败",
		},
		{name: "[BR-01/AC-02] 空输入不生成错误", input: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got error = uerror.Wrapf(_REPLACEMENT_CODE, tc.input)
			if tc.input == nil {
				if got != nil {
					t.Errorf("Wrapf(%d, nil) = %T(%v), want nil error", _REPLACEMENT_CODE, got, got)
				}
				return
			}
			var wrapped *uerror.UError
			if !errors.As(got, &wrapped) || wrapped == nil {
				t.Errorf("Wrapf(%d, %T) = %T(%v), want non-nil *uerror.UError", _REPLACEMENT_CODE, tc.input, got, got)
				return
			}
			if code := wrapped.GetCode(); code != int32(_REPLACEMENT_CODE) {
				t.Errorf("Wrapf(%d, %T) 错误码 got %d, want %d", _REPLACEMENT_CODE, tc.input, code, _REPLACEMENT_CODE)
			}
			if msg := wrapped.GetMsg(); msg != tc.wantMsg {
				t.Errorf("Wrapf(%d, %T) 消息 got %q, want %q", _REPLACEMENT_CODE, tc.input, msg, tc.wantMsg)
			}
			if !errors.Is(got, cause) {
				t.Errorf("errors.Is(Wrapf(%d, %T), %v) = false, want true", _REPLACEMENT_CODE, tc.input, cause)
			}
			if tc.input == original {
				var inner *uerror.UError
				if !errors.As(errors.Unwrap(got), &inner) || inner != original {
					t.Errorf("Wrapf(%d, original) 链中的载体 got %p, want %p", _REPLACEMENT_CODE, inner, original)
				}
				if code := original.GetCode(); code != int32(_ORIGINAL_CODE) {
					t.Errorf("Wrapf(%d, original) 原错误码 got %d, want %d", _REPLACEMENT_CODE, code, _ORIGINAL_CODE)
				}
			}
		})
	}
}

// Test_Errorf_PreservesMultipleCauses 验证格式化后每个原因仍能被标准错误链找到。
func Test_Errorf_PreservesMultipleCauses(t *testing.T) {
	first := errors.New("读取失败")
	second := uerror.New(_ORIGINAL_CODE, "关闭失败")
	got := uerror.Errorf(_REPLACEMENT_CODE, "操作失败: %w; %w", first, second)
	const MESSAGE = "操作失败: 读取失败; 关闭失败"
	if msg := got.Error(); msg != MESSAGE {
		t.Errorf("Errorf(%d, first, second) 消息 got %q, want %q", _REPLACEMENT_CODE, msg, MESSAGE)
	}
	if !errors.Is(got, first) || !errors.Is(got, second) {
		t.Errorf("Errorf(%d, first, second) 链 got first=%t second=%t, want both true",
			_REPLACEMENT_CODE, errors.Is(got, first), errors.Is(got, second))
	}
	var inner *uerror.UError
	if !errors.As(errors.Unwrap(got), &inner) || inner != second {
		t.Errorf("Errorf(%d, first, second) 链中的载体 got %p, want %p", _REPLACEMENT_CODE, inner, second)
	}
}
