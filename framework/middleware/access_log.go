package middleware

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
)

// AccessLog records route templates, not client-controlled URLs or credentials.
func AccessLog(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		class := handler.FailureClass(c)
		level := slog.LevelInfo
		if class != "" {
			level = slog.LevelError
		}
		logger.Log(c.Request.Context(), level, "HTTP 请求", "request_id", ID(c), "trace_id", TraceID(c),
			"route", c.FullPath(), "method", c.Request.Method, "status", c.Writer.Status(),
			"elapsed_ms", time.Since(started).Milliseconds(), "code", handler.FailureCode(c), "failure_class", class)
	}
}
