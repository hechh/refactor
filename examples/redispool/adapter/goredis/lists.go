package goredis

// LPush 左侧推入
func (d *Client) LPush(key string, values ...any) (int64, error) {
	return normalizeResult(d.Client.LPush(d.Ctx(), d.GetRealKey(key), values...).Result())
}

// RPush 右侧推入
func (d *Client) RPush(key string, values ...any) (int64, error) {
	return normalizeResult(d.Client.RPush(d.Ctx(), d.GetRealKey(key), values...).Result())
}

// LPop 左侧弹出
func (d *Client) LPop(key string) (string, error) {
	return normalizeResult(d.Client.LPop(d.Ctx(), d.GetRealKey(key)).Result())
}

// RPop 右侧弹出
func (d *Client) RPop(key string) (string, error) {
	return normalizeResult(d.Client.RPop(d.Ctx(), d.GetRealKey(key)).Result())
}

// LLen 获取列表长度
func (d *Client) LLen(key string) (int64, error) {
	return normalizeResult(d.Client.LLen(d.Ctx(), d.GetRealKey(key)).Result())
}

// LRange 获取列表范围
func (d *Client) LRange(key string, start, stop int64) ([]string, error) {
	return normalizeResult(d.Client.LRange(d.Ctx(), d.GetRealKey(key), start, stop).Result())
}

// LTrim 截断列表
func (d *Client) LTrim(key string, start, stop int64) error {
	return handleRedisError(d.Client.LTrim(d.Ctx(), d.GetRealKey(key), start, stop).Err())
}

// LRem 删除列表元素
func (d *Client) LRem(key string, count int64, value any) (int64, error) {
	return normalizeResult(d.Client.LRem(d.Ctx(), d.GetRealKey(key), count, value).Result())
}
