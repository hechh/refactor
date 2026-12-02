package goredis

import (
	"fmt"

	"github.com/go-redis/redis/v8"
)

// GetRealKey returns the key used on the wire by wrapped commands.
func (c *Client) GetRealKey(key string) string {
	if c.prefix == "" {
		return key
	}
	return c.prefix + "_" + key
}

func (c *Client) realKeys(keys []string) []string {
	prefixed := make([]string, len(keys))
	for i, key := range keys {
		prefixed[i] = c.GetRealKey(key)
	}
	return prefixed
}

func handleRedisError(err error) error {
	if err == nil || err == redis.Nil {
		return nil
	}
	return fmt.Errorf("redis error: %w", err)
}

func normalizeResult[T any](value T, err error) (T, error) {
	return value, handleRedisError(err)
}
