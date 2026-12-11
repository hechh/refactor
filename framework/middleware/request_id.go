package middleware

import (
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"platform-admin/framework/handler"
)

const _REQUEST_ID_KEY = "platform-admin/middleware/request-id"

// ErrRequestID indicates that a request cannot safely proceed without a correlation ID.
var ErrRequestID = errors.New("request identifier unavailable")

// ErrorHooks decouples global middleware failures from project response codes.
type ErrorHooks struct {
	Map     handler.ErrorMapper
	Respond handler.Responder
}

func (h ErrorHooks) reject(c *gin.Context, err error) {
	handler.Reject(c, h.Map, h.Respond, err)
}

// RequestID always generates the identifier locally, never trusting an inbound header.
func RequestID(generate func() (string, error), hooks ErrorHooks) gin.HandlerFunc {
	if generate == nil {
		generate = func() (string, error) {
			id, err := uuid.NewRandom()
			return id.String(), err
		}
	}
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		id, err := generate()
		if err != nil || id == "" {
			hooks.reject(c, ErrRequestID)
			return
		}
		c.Set(_REQUEST_ID_KEY, id)
		c.Header("X-Request-ID", id)
	}
}

// ID returns the correlation identifier assigned by RequestID, or empty before assignment.
func ID(c *gin.Context) string { return c.GetString(_REQUEST_ID_KEY) }
