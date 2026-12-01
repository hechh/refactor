package goredis

import "time"

// Get 获取string值
func (d *Client) Get(key string) (string, error) {
	return normalizeResult(d.Client.Get(d.Ctx(), d.GetRealKey(key)).Result())
}

// Set 设置string值
func (d *Client) Set(key string, val any, expiration time.Duration) error {
	return handleRedisError(d.Client.Set(d.Ctx(), d.GetRealKey(key), val, expiration).Err())
}

// SetNX 不存在key时设置值
func (d *Client) SetNX(key string, val any, expiration time.Duration) (bool, error) {
	return normalizeResult(d.Client.SetNX(d.Ctx(), d.GetRealKey(key), val, expiration).Result())
}

// SetEX 设置值并设置过期时间
func (d *Client) SetEX(key string, val any, expiration time.Duration) error {
	return handleRedisError(d.Client.SetEX(d.Ctx(), d.GetRealKey(key), val, expiration).Err())
}

// Incr 自增
func (d *Client) Incr(key string) (int64, error) {
	return normalizeResult(d.Client.Incr(d.Ctx(), d.GetRealKey(key)).Result())
}

// IncrBy 自增指定值
func (d *Client) IncrBy(key string, val int64) (int64, error) {
	return normalizeResult(d.Client.IncrBy(d.Ctx(), d.GetRealKey(key), val).Result())
}

// Decr 自减
func (d *Client) Decr(key string) (int64, error) {
	return normalizeResult(d.Client.Decr(d.Ctx(), d.GetRealKey(key)).Result())
}

// DecrBy 自减指定值
func (d *Client) DecrBy(key string, value int64) (int64, error) {
	return normalizeResult(d.Client.DecrBy(d.Ctx(), d.GetRealKey(key), value).Result())
}

// MGet 批量获取string值
func (d *Client) MGet(keys ...string) ([]any, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	return normalizeResult(d.Client.MGet(d.Ctx(), d.realKeys(keys)...).Result())
}

// MSet 批量设置string值
func (d *Client) MSet(args ...any) error {
	if len(args) == 0 {
		return nil
	}
	realArgs := make([]any, len(args))
	for i, arg := range args {
		if i%2 == 0 {
			realArgs[i] = d.GetRealKey(arg.(string))
		} else {
			realArgs[i] = arg
		}
	}
	return handleRedisError(d.Client.MSet(d.Ctx(), realArgs...).Err())
}
