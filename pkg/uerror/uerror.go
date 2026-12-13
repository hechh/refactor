package uerror

import (
	"errors"
	"fmt"
)

// INTERNAL_FAILURE_CODE 标记尚未归属业务码的内部失败，不得直接对外返回。
const INTERNAL_FAILURE_CODE int32 = -1

// UError 携带调用方提供的错误码，但错误文本不包含该错误码。
type UError struct {
	code  int32
	msg   string
	cause error
}

// Errorf 按 fmt.Errorf 的规则格式化消息，并保留通过 %w 包装的底层错误。
func Errorf(code int32, format string, args ...any) *UError {
	formatted := fmt.Errorf(format, args...)
	err := New(code, formatted.Error())
	switch wrapped := formatted.(type) {
	case interface{ Unwrap() error }:
		err.cause = wrapped.Unwrap()
	case interface{ Unwrap() []error }:
		// 保留聚合错误，使 errors.Is 和 errors.As 能遍历所有底层错误。
		err.cause = formatted
	}
	return err
}

// Wrap 保留原错误链并继承已有非零错误码；无可继承码时仅使用内部失败码兜底。
// 业务调用方掌握失败语义时应改用 Wrapf 或 Errorf 显式赋码。
func Wrap(err error) *UError {
	if err == nil {
		return nil
	}
	if existing, ok := err.(*UError); ok {
		return existing
	}

	var existing *UError
	var code int32
	if errors.As(err, &existing) && existing != nil {
		code = existing.code
	}
	return Wrapf(code, err)
}

// Wrapf 用显式错误码包装原错误，不改变原错误；输入为 nil 时返回 nil。
func Wrapf(code int32, err error) *UError {
	if err == nil {
		return nil
	}
	return &UError{
		code:  validCode(code),
		msg:   err.Error(),
		cause: err,
	}
}

// New 创建不带底层原因的错误；调用方漏传错误码时使用内部失败码。
func New(code int32, msg string) *UError {
	return &UError{code: validCode(code), msg: msg}
}

// validCode 防止调用方把非空错误构造成代表成功的零码。
func validCode(code int32) int32 {
	if code == 0 {
		return INTERNAL_FAILURE_CODE
	}
	return code
}

// Error 返回错误消息，不包含错误码。
func (e *UError) Error() string {
	return e.msg
}

// Unwrap 返回底层错误；有多个 %w 时返回聚合错误，未包装任何错误时返回 nil。
func (e *UError) Unwrap() error {
	return e.cause
}

// GetCode 返回非零错误码。
func (d *UError) GetCode() int32 {
	return d.code
}

// GetMsg 返回不包含错误码的安全消息。
func (d *UError) GetMsg() string {
	return d.msg
}
