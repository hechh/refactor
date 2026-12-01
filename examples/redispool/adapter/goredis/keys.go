package goredis

import "time"

// Del 删除keys
func (d *Client) Del(keys ...string) (int64, error) {
	return normalizeResult(d.Client.Del(d.Ctx(), d.realKeys(keys)...).Result())
}

// Exists 检查key是否存在
func (d *Client) Exists(key string) (int64, error) {
	return normalizeResult(d.Client.Exists(d.Ctx(), d.GetRealKey(key)).Result())
}

// Expire 设置key过期时间
func (d *Client) Expire(key string, expiration time.Duration) (bool, error) {
	return normalizeResult(d.Client.Expire(d.Ctx(), d.GetRealKey(key), expiration).Result())
}

// TTL 获取key剩余过期时间
func (d *Client) TTL(key string) (time.Duration, error) {
	return normalizeResult(d.Client.TTL(d.Ctx(), d.GetRealKey(key)).Result())
}
