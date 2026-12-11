package handler

import (
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
)

const _SUCCESS_KEY = "platform-admin/handler/success"

// Succeeded reports whether the successful response body was fully written.
func Succeeded(c *gin.Context) bool { return c.GetBool(_SUCCESS_KEY) }

// WriteFailure 写入应用注入的失败信封，短写后只留诊断，不追加另一个响应体。
func WriteFailure(c *gin.Context, response proto.Message, status int) {
	if c.Writer.Written() {
		return
	}
	if err := writeResponse(c, response, status, false); err != nil && !c.Writer.Written() {
		// 序列化失败时没有提交原响应；只发送状态，避免递归构造失败信封。
		c.Status(http.StatusInternalServerError)
	}
}

// writeResponse serializes before committing headers so a marshal failure cannot expose a partial reply.
func writeResponse(c *gin.Context, response proto.Message, status int, success bool) error {
	body, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(response)
	if err != nil {
		setFailureClass(c, "response_serialize")
		return uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "序列化响应：%w", err)
	}
	if len(body) < 2 || body[0] != '{' {
		setFailureClass(c, "response_serialize")
		return ErrInternal
	}
	if success {
		if len(body) == 2 {
			setFailureClass(c, "response_serialize")
			return ErrInternal
		}
		// ProtoJSON omits scalar zero values; inject only the required code, not unset business fields.
		body = append([]byte(`{"code":0,`), body[1:]...)
	}
	c.Header("Content-Type", "application/json")
	c.Header("Cache-Control", "no-store")
	// 明确长度，让标准 HTTP 传输能识别提前结束的响应，而不补写另一份 JSON。
	c.Header("Content-Length", strconv.Itoa(len(body)))
	c.Status(status)
	n, err := c.Writer.Write(body)
	if err == nil && n != len(body) {
		err = io.ErrShortWrite
	}
	if err != nil {
		setFailureClass(c, "response_write")
		return uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "写入响应：%w", err)
	}
	if success {
		c.Set(_SUCCESS_KEY, true)
	}
	return nil
}

// runHandler uses a fresh response for mapped errors so partial business fields cannot escape.
func runHandler[R any, T any](c *gin.Context, cfg Config, req *R, h Handler[R, T]) {
	rsp := new(T)
	if err := h(c, req, rsp); err != nil {
		if cfg.ErrorMapper == nil || c.Writer.Written() {
			Reject(c, cfg.ErrorMapper, cfg.Responder, ErrInternal)
			return
		}
		failure := cfg.ErrorMapper(err)
		recordFailure(c, failure)
		rsp = new(T)
		any(rsp).(IRsp).SetErrorRsp(failure.Code, failure.Message)
		c.Abort()
		if err := writeResponse(c, any(rsp).(proto.Message), failure.Status, false); err != nil {
			Reject(c, cfg.ErrorMapper, cfg.Responder, err)
		}
		return
	}
	if c.IsAborted() || c.Writer.Written() {
		return
	}
	any(rsp).(IRsp).SetErrorRsp(0, "OK")
	if err := writeResponse(c, any(rsp).(proto.Message), http.StatusOK, true); err != nil {
		Reject(c, cfg.ErrorMapper, cfg.Responder, err)
	}
}
