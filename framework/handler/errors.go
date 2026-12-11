package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"platform-admin/pkg/uerror"
)

var (
	ErrInvalidRequest = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid request envelope")
	ErrBodyTooLarge   = uerror.New(uerror.INTERNAL_FAILURE_CODE, "request body exceeds the configured limit")
	ErrContentType    = uerror.New(uerror.INTERNAL_FAILURE_CODE, "request content type is not application/json")
	ErrAdmission      = uerror.New(uerror.INTERNAL_FAILURE_CODE, "missing route admission marker")
	ErrInternal       = uerror.New(uerror.INTERNAL_FAILURE_CODE, "internal protocol failure")
)

// ResponseError contains only safe wire values selected by the application.
type ResponseError struct {
	Status  int
	Code    int32
	Message string
}

// ErrorMapper converts a framework or application error to a public failure.
type ErrorMapper func(error) ResponseError

// Responder writes a shared protocol error, including request metadata where available.
type Responder func(*gin.Context, ResponseError)

// Reject aborts the request before writing the shared error response.
func Reject(c *gin.Context, mapper ErrorMapper, responder Responder, err error) {
	c.Abort()
	if mapper == nil || responder == nil {
		if !c.Writer.Written() {
			c.Status(http.StatusInternalServerError)
		}
		return
	}
	failure := mapper(err)
	recordFailure(c, failure)
	// 已提交响应只留下关联诊断，不能改写原状态或拼接第二个响应体。
	if !c.Writer.Written() {
		responder(c, failure)
	}
}

const (
	_FAILURE_KEY       = "platform-admin/handler/failure"
	_FAILURE_CLASS_KEY = "platform-admin/handler/failure_class"
)

// FailureClass 只返回框架声明的故障类别，不含可能敏感的底层错误文本。
func FailureClass(c *gin.Context) string { return c.GetString(_FAILURE_CLASS_KEY) }

func setFailureClass(c *gin.Context, class string) { c.Set(_FAILURE_CLASS_KEY, class) }

func recordFailure(c *gin.Context, failure ResponseError) {
	c.Set(_FAILURE_KEY, failure.Code)
	if failure.Status >= http.StatusInternalServerError && FailureClass(c) == "" {
		setFailureClass(c, "internal_failure")
	}
}

// FailureCode returns the public error code, never the underlying error string.
func FailureCode(c *gin.Context) int32 {
	value, _ := c.Get(_FAILURE_KEY)
	code, _ := value.(int32)
	return code
}
