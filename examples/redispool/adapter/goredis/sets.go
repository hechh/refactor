package goredis

// SAdd 添加集合元素
func (d *Client) SAdd(key string, members ...any) (int64, error) {
	return normalizeResult(d.Client.SAdd(d.Ctx(), d.GetRealKey(key), members...).Result())
}

// SRem 删除集合元素
func (d *Client) SRem(key string, members ...any) (int64, error) {
	return normalizeResult(d.Client.SRem(d.Ctx(), d.GetRealKey(key), members...).Result())
}

// SMembers 获取所有集合元素
func (d *Client) SMembers(key string) ([]string, error) {
	return normalizeResult(d.Client.SMembers(d.Ctx(), d.GetRealKey(key)).Result())
}

// SIsMember 检查元素是否在集合中
func (d *Client) SIsMember(key string, member any) (bool, error) {
	return normalizeResult(d.Client.SIsMember(d.Ctx(), d.GetRealKey(key), member).Result())
}

// SCard 获取集合元素数量
func (d *Client) SCard(key string) (int64, error) {
	return normalizeResult(d.Client.SCard(d.Ctx(), d.GetRealKey(key)).Result())
}

// SRandMemberN 随机获取指定数量的集合元素（不重复）
func (d *Client) SRandMemberN(key string, count int64) ([]string, error) {
	return normalizeResult(d.Client.SRandMemberN(d.Ctx(), d.GetRealKey(key), count).Result())
}
