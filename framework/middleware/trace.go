package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/gin-gonic/gin"
)

const _TRACE_ID_KEY = "platform-admin/middleware/trace-id"

// Trace extracts a valid version-00 trace ID or generates a local ID; invalid optional traces never block a request.
func Trace(enabled bool, header string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !enabled {
			return
		}
		values := c.Request.Header.Values(header)
		if len(values) == 1 {
			if trace := parseTrace(values[0]); trace != "" {
				c.Set(_TRACE_ID_KEY, trace)
				return
			}
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err == nil {
			c.Set(_TRACE_ID_KEY, hex.EncodeToString(id[:]))
		}
	}
}

// TraceID returns the validated or locally generated W3C trace identifier.
func TraceID(c *gin.Context) string { return c.GetString(_TRACE_ID_KEY) }

// parseTrace checks both nonzero identifier fields so a malformed parent cannot seed a trace.
func parseTrace(raw string) string {
	parts := strings.Split(raw, "-")
	if len(parts) != 4 || parts[0] != "00" || len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		return ""
	}
	if !isLowerHex(parts[1]) || !isLowerHex(parts[2]) || !isLowerHex(parts[3]) ||
		strings.Trim(parts[1], "0") == "" || strings.Trim(parts[2], "0") == "" {
		return ""
	}
	return parts[1]
}

func isLowerHex(value string) bool {
	for _, ch := range value {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return false
		}
	}
	return true
}
