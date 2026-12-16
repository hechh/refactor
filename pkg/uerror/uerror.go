package uerror

import (
	"fmt"
)

type iErrorCode interface{ ~int32 }

// UError 分开保存调用方提供的错误码、消息和底层原因，不参与协议错误码映射。
type UError struct {
	code  int32
	msg   string
	cause error
}

// Errorf 要求调用方传入非零错误码，按 fmt.Errorf 的规则格式化消息并保留通过 %w 包装的底层错误。
func Errorf[C iErrorCode](code C, format string, args ...any) *UError {
	formatted := fmt.Errorf(format, args...)
	err := New(int32(code), formatted.Error())
	switch wrapped := formatted.(type) {
	case interface{ Unwrap() error }:
		err.cause = wrapped.Unwrap()
	case interface{ Unwrap() []error }:
		// 保留聚合错误，使 errors.Is 和 errors.As 能遍历所有底层错误。
		err.cause = formatted
	}
	return err
}

// Wrap 原样透传错误，不赋码或创建新载体；输入为 nil 时返回 nil。
func Wrap(err error) error {
	if err == nil {
		return nil
	}

	return err
}

// Wrapf 以调用方给定的非零码包装原错误，保留消息和原因链；输入为 nil 时返回 nil。
func Wrapf[C iErrorCode](code C, err error) error {
	if err == nil {
		return nil
	}

	return &UError{
		code:  int32(code),
		msg:   err.Error(),
		cause: err,
	}
}

// New 创建不带底层原因的错误；调用方须传入非零错误码，成功时应直接返回 nil。
func New[C iErrorCode](code C, msg string) *UError {
	return &UError{
		code: int32(code),
		msg:  msg,
	}
}

// Error 返回不含错误码的消息；nil 接收者返回空字符串。
func (e *UError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

// Unwrap 返回底层错误；有多个 %w 时返回聚合错误，未包装任何错误时返回 nil。
func (e *UError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// GetCode 返回调用方提供的错误码；nil 接收者或尚未赋码的错误返回 0。
func (e *UError) GetCode() int32 {
	if e == nil {
		return 0
	}
	return e.code
}

// GetMsg 返回内部诊断消息，不包含错误码，不应直接用于对外响应。
func (e *UError) GetMsg() string {
	if e == nil {
		return ""
	}
	return e.Error()
}
