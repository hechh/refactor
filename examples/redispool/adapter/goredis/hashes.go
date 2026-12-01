package goredis

// HGet 获取hash字段值
func (d *Client) HGet(key string, field string) (string, error) {
	return normalizeResult(d.Client.HGet(d.Ctx(), d.GetRealKey(key), field).Result())
}

// HSet 设置hash字段值
func (d *Client) HSet(key string, field string, val any) error {
	return handleRedisError(d.Client.HSet(d.Ctx(), d.GetRealKey(key), field, val).Err())
}

// HMGet 批量获取hash字段值
func (d *Client) HMGet(key string, fields ...string) ([]any, error) {
	return normalizeResult(d.Client.HMGet(d.Ctx(), d.GetRealKey(key), fields...).Result())
}

// HMSet 批量设置hash字段值
func (d *Client) HMSet(key string, vals ...any) error {
	return handleRedisError(d.Client.HMSet(d.Ctx(), d.GetRealKey(key), vals...).Err())
}

// HGetAll 获取所有hash字段
func (d *Client) HGetAll(key string) (map[string]string, error) {
	return normalizeResult(d.Client.HGetAll(d.Ctx(), d.GetRealKey(key)).Result())
}

// HDel 删除hash字段
func (d *Client) HDel(key string, fields ...string) (int64, error) {
	return normalizeResult(d.Client.HDel(d.Ctx(), d.GetRealKey(key), fields...).Result())
}

// HExists 检查hash字段是否存在
func (d *Client) HExists(key, field string) (bool, error) {
	return normalizeResult(d.Client.HExists(d.Ctx(), d.GetRealKey(key), field).Result())
}

// HIncrBy hash字段自增
func (d *Client) HIncrBy(key, field string, incr int64) (int64, error) {
	return normalizeResult(d.Client.HIncrBy(d.Ctx(), d.GetRealKey(key), field, incr).Result())
}

// HKeys 获取所有hash字段名
func (d *Client) HKeys(key string) ([]string, error) {
	return normalizeResult(d.Client.HKeys(d.Ctx(), d.GetRealKey(key)).Result())
}

// HLen 获取hash字段数量
func (d *Client) HLen(key string) (int64, error) {
	return normalizeResult(d.Client.HLen(d.Ctx(), d.GetRealKey(key)).Result())
}

// HSetNX hash字段不存在时设置
func (d *Client) HSetNX(key, field string, value any) (bool, error) {
	return normalizeResult(d.Client.HSetNX(d.Ctx(), d.GetRealKey(key), field, value).Result())
}
