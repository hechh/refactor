package redispool

import "sync/atomic"

var object atomic.Pointer[RedisPool]

// SetObject publishes the pool used by Get. A nil pool clears the lookup.
func SetObject(pool *RedisPool) {
	object.Store(pool)
}

// Get returns the named Redis client from the published pool, if any.
func Get(name string) IClient {
	if pool := object.Load(); pool != nil {
		return pool.Get(name)
	}
	return nil
}
