package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/pkg/uerror"
)

// 响应须输出 int32 类型的 error_code，并保留其零值。
type responsePointer[T any] interface {
	*T
	SetErrorCode(int32)
}

func writeOutcome[T any, P responsePointer[T]](c *gin.Context, response *T, err error) {
	if err == nil {
		P(response).SetErrorCode(0)
		writeJSON(c, response)
		return
	}
	var businessErr *uerror.UError
	if !errors.As(err, &businessErr) || businessErr == nil || businessErr.Code() == 0 {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	writeJSON(c, struct {
		ErrorCode int32 `json:"error_code"`
	}{ErrorCode: businessErr.Code()})
}

func writeJSON[T any](c *gin.Context, value T) {
	body, err := json.Marshal(value)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}
