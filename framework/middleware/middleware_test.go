package middleware

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
)

func testHooks() ErrorHooks {
	return ErrorHooks{
		Map: func(err error) handler.ResponseError {
			switch {
			case errors.Is(err, ErrRateLimited):
				return handler.ResponseError{Status: 429, Code: 1601, Message: "rate limit"}
			case errors.Is(err, ErrRequestID):
				return handler.ResponseError{Status: 503, Code: 1804, Message: "unavailable"}
			default:
				return handler.ResponseError{Status: 500, Code: 1803, Message: "internal"}
			}
		},
		Respond: func(c *gin.Context, failure handler.ResponseError) {
			c.AbortWithStatusJSON(failure.Status, gin.H{"code": failure.Code})
		},
	}
}

func TestRequestMetadata(t *testing.T) {
	const supplied = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, tc := range []struct {
		name, incoming string
		enabled        bool
		fail           bool
	}{
		{"valid trace reused", supplied, true, false}, {"invalid trace replaced", "bogus", true, false},
		{"disabled trace ignored", supplied, false, false}, {"no request ID fails closed", "", false, true},
	} {
		t.Run("[BR-13/AC-14] "+tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(RequestID(func() (string, error) {
				if tc.fail {
					return "", errors.New("private error")
				}
				return "4bf92f35-77b3-4da6-a3ce-929d0e0e4736", nil
			}, testHooks()), Trace(tc.enabled, "traceparent"))
			var calls int
			engine.GET("/ok", func(c *gin.Context) {
				calls++
				traceID := TraceID(c)
				if (traceID != "") != tc.enabled {
					t.Fatalf("trace id = %q", traceID)
				}
				if tc.enabled && (len(traceID) != 32 || tc.incoming == supplied && traceID != supplied[3:35]) {
					t.Fatalf("trace id = %q", traceID)
				}
				c.Status(204)
			})
			out := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/ok", nil)
			req.Header.Set("traceparent", tc.incoming)
			engine.ServeHTTP(out, req)
			if tc.fail {
				if out.Code != 503 || calls != 0 || strings.Contains(out.Body.String(), "private") {
					t.Fatalf("request ID failure: %d %s, calls=%d", out.Code, out.Body, calls)
				}
				return
			}
			if out.Code != 204 || calls != 1 || out.Header().Get("X-Request-ID") == "" ||
				out.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("request metadata: %d %v", out.Code, out.Header())
			}
		})
	}
}

func TestRecoveryAndAccessLog(t *testing.T) {
	t.Run("[BR-13/AC-14] panic and credentials stay off the wire and logs", func(t *testing.T) {
		var output bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&output, nil))
		engine := gin.New()
		engine.Use(AccessLog(logger), Recover(logger, testHooks()))
		engine.GET("/public/:id", func(*gin.Context) { panic("panic-private-value") })
		req := httptest.NewRequest(http.MethodGet, "/public/path-private-value?query-private-value", nil)
		req.Header.Set("Authorization", "header-private-value")
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		if out.Code != 500 || !strings.Contains(out.Body.String(), "1803") || strings.Contains(out.Body.String(), "private-value") {
			t.Fatalf("unexpected response %d %s", out.Code, out.Body)
		}
		logs := output.String()
		if strings.Contains(logs, "private-value") || !strings.Contains(logs, "/public/:id") ||
			!strings.Contains(logs, `"stack"`) {
			t.Fatalf("unexpected logs %s", logs)
		}
	})
}

func TestLimiter(t *testing.T) {
	t.Run("[BR-11/AC-12] concurrent limit and refill", func(t *testing.T) {
		now := time.Unix(1000, 0)
		limiter, err := NewLimiter(4, time.Second, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		var successes atomic.Int64
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if allowed, _ := limiter.Allow("same"); allowed {
					successes.Add(1)
				}
			})
		}
		wg.Wait()
		if successes.Load() != 4 {
			t.Fatalf("admitted %d", successes.Load())
		}
		if allowed, _ := limiter.Allow("other"); !allowed {
			t.Fatal("independent bucket throttled")
		}
		now = now.Add(250 * time.Millisecond)
		if allowed, _ := limiter.Allow("same"); !allowed {
			t.Fatal("refill did not allow one token")
		}
		if allowed, wait := limiter.Allow("same"); allowed || wait != 250*time.Millisecond {
			t.Fatalf("second request %v after %s", allowed, wait)
		}
	})
}
