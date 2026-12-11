package middleware

import (
	"log/slog"
	"runtime/debug"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
)

// Recover isolates handler panics; once a response is committed, it cannot append a second envelope.
func Recover(logger *slog.Logger, hooks ErrorHooks) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				// The recovered value can include secrets or raw input. Retain only the stack and correlation IDs.
				logger.ErrorContext(c.Request.Context(), "HTTP handler panic", "request_id", ID(c),
					"trace_id", TraceID(c), "stack", string(debug.Stack()))
				hooks.reject(c, handler.ErrInternal)
			}
		}()
		c.Next()
	}
}
