package goredis

import "github.com/go-redis/redis/v8"

// ZAdd 添加有序集合元素
func (d *Client) ZAdd(key string, members ...*redis.Z) (int64, error) {
	return normalizeResult(d.Client.ZAdd(d.Ctx(), d.GetRealKey(key), members...).Result())
}

// ZRemRangeByRank 按排名范围删除有序集合元素
func (d *Client) ZRemRangeByRank(key string, start, stop int64) (int64, error) {
	return normalizeResult(d.Client.ZRemRangeByRank(d.Ctx(), d.GetRealKey(key), start, stop).Result())
}

// ZRem 删除有序集合元素
func (d *Client) ZRem(key string, members ...any) (int64, error) {
	return normalizeResult(d.Client.ZRem(d.Ctx(), d.GetRealKey(key), members...).Result())
}

// ZCard 获取有序集合元素数量
func (d *Client) ZCard(key string) (int64, error) {
	return normalizeResult(d.Client.ZCard(d.Ctx(), d.GetRealKey(key)).Result())
}

// ZScore 获取元素分数
func (d *Client) ZScore(key, member string) (float64, error) {
	return normalizeResult(d.Client.ZScore(d.Ctx(), d.GetRealKey(key), member).Result())
}

// ZRange 获取有序集合范围
func (d *Client) ZRange(key string, start, stop int64) ([]string, error) {
	return normalizeResult(d.Client.ZRange(d.Ctx(), d.GetRealKey(key), start, stop).Result())
}

// ZRevRange 获取有序集合反向范围
func (d *Client) ZRevRange(key string, start, stop int64) ([]string, error) {
	return normalizeResult(d.Client.ZRevRange(d.Ctx(), d.GetRealKey(key), start, stop).Result())
}

// ZRangeWithScores 获取有序集合范围（带分数）
func (d *Client) ZRangeWithScores(key string, start, stop int64) ([]redis.Z, error) {
	return normalizeResult(d.Client.ZRangeWithScores(d.Ctx(), d.GetRealKey(key), start, stop).Result())
}

// ZRevRangeWithScores 获取有序集合反向范围（带分数）
func (d *Client) ZRevRangeWithScores(key string, start, stop int64) ([]redis.Z, error) {
	return normalizeResult(d.Client.ZRevRangeWithScores(d.Ctx(), d.GetRealKey(key), start, stop).Result())
}

// ZRevRangeByScore 按分数范围反向获取有序集合元素
func (d *Client) ZRevRangeByScore(key string, opt *redis.ZRangeBy) ([]string, error) {
	return normalizeResult(d.Client.ZRevRangeByScore(d.Ctx(), d.GetRealKey(key), opt).Result())
}

// ZRevRangeByScoreWithScores 按分数范围反向获取有序集合元素（带分数）
func (d *Client) ZRevRangeByScoreWithScores(key string, opt *redis.ZRangeBy) ([]redis.Z, error) {
	return normalizeResult(d.Client.ZRevRangeByScoreWithScores(d.Ctx(), d.GetRealKey(key), opt).Result())
}

// ZRank 获取元素排名
func (d *Client) ZRank(key, member string) (int64, error) {
	return normalizeResult(d.Client.ZRank(d.Ctx(), d.GetRealKey(key), member).Result())
}

// ZRevRank 获取元素反向排名
func (d *Client) ZRevRank(key, member string) (int64, error) {
	return normalizeResult(d.Client.ZRevRank(d.Ctx(), d.GetRealKey(key), member).Result())
}
