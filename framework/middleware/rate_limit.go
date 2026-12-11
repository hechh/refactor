package middleware

import (
	"errors"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// ErrRateLimited indicates that the corresponding request budget is exhausted.
var ErrRateLimited = errors.New("rate limited")

type bucket struct {
	tokens float64
	at     time.Time
}

// Limiter assigns a separate token bucket to each caller-supplied key.
type Limiter struct {
	mu       sync.Mutex
	buckets  map[string]bucket
	capacity float64
	window   time.Duration
	now      func() time.Time
	pruneAt  time.Time
}

// NewLimiter creates a continuous refill budget with an initial burst of capacity tokens.
func NewLimiter(capacity int, window time.Duration, now func() time.Time) (*Limiter, error) {
	if capacity <= 0 || window <= 0 {
		return nil, errors.New("rate limit capacity and window must be positive")
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{buckets: make(map[string]bucket), capacity: float64(capacity), window: window, now: now}, nil
}

// Allow refills and decrements atomically, returning the delay until another token on rejection.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.prune(now)
	state, exists := l.buckets[key]
	if !exists {
		state = bucket{tokens: l.capacity, at: now}
	}
	if elapsed := now.Sub(state.at); elapsed > 0 {
		state.tokens = min(l.capacity, state.tokens+float64(elapsed)/float64(l.window)*l.capacity)
		state.at = now
	}
	if state.tokens >= 1 {
		state.tokens--
		l.buckets[key] = state
		return true, 0
	}
	l.buckets[key] = state
	wait := time.Duration(math.Ceil(float64(l.window) * (1 - state.tokens) / l.capacity))
	// A backward clock jump cannot manufacture a fresh burst.
	if now.Before(state.at) {
		wait += state.at.Sub(now)
	}
	return false, max(wait, time.Nanosecond)
}

// prune discards only entries that could have naturally refilled all the way.
func (l *Limiter) prune(now time.Time) {
	if now.Before(l.pruneAt) {
		return
	}
	for key, value := range l.buckets {
		if now.Sub(value.at) >= l.window {
			delete(l.buckets, key)
		}
	}
	l.pruneAt = now.Add(l.window)
}

// RouteLimit binds one IP budget to a registered HTTP method and route template.
type RouteLimit struct {
	Method  string
	Path    string
	Limiter *Limiter
}

// RateLimit selects a policy by the registered route, never from query or body parameters.
func RateLimit(policies []RouteLimit, hooks ErrorHooks) gin.HandlerFunc {
	type route struct{ method, path string }
	limits := make(map[route]*Limiter, len(policies))
	for _, policy := range policies {
		limits[route{policy.Method, policy.Path}] = policy.Limiter
	}
	return func(c *gin.Context) {
		limiter, configured := limits[route{c.Request.Method, c.FullPath()}]
		if !configured {
			return
		}
		if limiter == nil {
			hooks.reject(c, ErrRateLimited)
			return
		}
		if ok, wait := limiter.Allow(c.ClientIP()); !ok {
			SetRetryAfter(c, wait)
			hooks.reject(c, ErrRateLimited)
		}
	}
}

// SetRetryAfter writes a positive integral number of seconds, rounded up.
func SetRetryAfter(c *gin.Context, delay time.Duration) {
	seconds := delay / time.Second
	if delay%time.Second != 0 {
		seconds++
	}
	c.Header("Retry-After", strconv.FormatInt(max(int64(seconds), 1), 10))
}
