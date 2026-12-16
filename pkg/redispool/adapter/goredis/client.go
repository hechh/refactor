package goredis

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"platform-admin/pkg/redispool"
)

// Client 的命令包装方法自动为键添加前缀；直接访问嵌入的 go-redis 客户端不会添加前缀。
// 调用方须在重新初始化前停止使用该客户端。
type Client struct {
	*redis.Client
	prefix string
}

var _ redispool.IClient = (*Client)(nil)

const (
	// 池大小与活跃连接上限使用同一限制，避免预留超过上限的空闲连接。
	_MAX_ACTIVE_CONNECTIONS = 201
	// 限制无响应节点在启动和探活时占用的时间。
	_DEFAULT_TIMEOUT = 5 * time.Second
	// 非集群客户端使用 RESP2，以保留驱动返回值的兼容格式。
	_RESP_PROTOCOL_VERSION = 2
	// 保留既有的重试退避窗口，避免连续失败时立即打满连接。
	_MIN_RETRY_BACKOFF = 8 * time.Millisecond
	_MAX_RETRY_BACKOFF = 512 * time.Millisecond
	// 等待池中空闲连接的时限独立于命令读写时限。
	_POOL_TIMEOUT = 4 * time.Second
	// 回收长期空闲的连接，避免在低流量时一直占用服务端资源。
	_MAX_IDLE_TIME = time.Minute
)

// New 返回一个尚未连接的客户端。
func New() *Client {
	return new(Client)
}

// handleRedisError 保留命令包装层的缺失值约定；只有驱动的空应答不视为失败。
func handleRedisError(err error) error {
	if err == nil || err == redis.Nil {
		return nil
	}
	return fmt.Errorf("Redis 命令执行失败: %w", err)
}

// contextOrBackground 仅在 ctx 为 nil 时提供默认上下文。
func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Init 使用 ctx 和 cfg 的超时限制探测；探测失败时关闭新连接并保留已有连接。
func (c *Client) Init(ctx context.Context, cfg *redispool.Config) error {
	if c == nil {
		return errors.New("Redis 客户端不能为空")
	}
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	options, err := clientOptions(cfg)
	if err != nil {
		return err
	}

	client, err := openClient(ctx, options)
	if err != nil {
		return err
	}

	previous := c.Client
	c.Client = client
	c.prefix = cfg.Prefix
	return closeRedisClient(previous)
}

// openClient 只在新客户端完成探活后移交关闭责任。
func openClient(ctx context.Context, options *redis.Options) (ready *redis.Client, err error) {
	client := redis.NewClient(options)
	defer func() {
		if ready == nil {
			// 不发布未探活的连接，同时保留探活失败与关闭失败两个原因。
			err = errors.Join(err, closeRedisClient(client))
		}
	}()

	// 探活使用拨号时限，不能无限延长调用方的初始化等待。
	probeCtx, cancel := context.WithTimeout(ctx, options.DialTimeout)
	defer cancel()
	if err := client.Ping(probeCtx).Err(); err != nil {
		return nil, fmt.Errorf("Redis 连接探测失败: %w", err)
	}
	if err := probeCtx.Err(); err != nil {
		return nil, err
	}
	return client, nil
}

// clientSettings 是校验后用于构造 go-redis 选项的连接参数。
type clientSettings struct {
	addr    string
	timeout time.Duration
}

// resolveClientSettings 校验 Redis 连接配置并解析地址与超时。
func resolveClientSettings(cfg *redispool.Config) (*clientSettings, error) {
	if cfg == nil {
		return nil, errors.New("Redis 连接配置不能为空")
	}
	addr := cfg.Addr
	if addr == "" {
		addr = net.JoinHostPort(cfg.Ip, strconv.FormatUint(uint64(cfg.Port), 10))
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errors.New("Redis 地址必须使用 host:port 格式")
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	// 远端端口必须是非零的 16 位无符号整数，0 仅用于本地动态绑定。
	if err != nil || portNumber == 0 {
		return nil, errors.New("Redis 端口必须在 1 到 65535 之间")
	}
	// go-redis 使用 int 表示数据库编号，转换前保留 32 位平台上的范围检查。
	if uint64(cfg.Db) > uint64(math.MaxInt) {
		return nil, errors.New("Redis 数据库编号超出 int 范围")
	}

	timeout := cfg.Timeout
	if timeout < 0 {
		return nil, errors.New("Redis 超时不能为负数")
	}
	if timeout == 0 {
		timeout = _DEFAULT_TIMEOUT
	}
	if cfg.MinIdleConns < 0 || cfg.MinIdleConns > _MAX_ACTIVE_CONNECTIONS {
		return nil, fmt.Errorf("Redis 最小空闲连接数必须在 0 到 %d 之间", _MAX_ACTIVE_CONNECTIONS)
	}
	if cfg.MaxRetries < -1 {
		return nil, errors.New("Redis 命令重试次数不能小于 -1")
	}

	return &clientSettings{addr: addr, timeout: timeout}, nil
}

// clientOptions 将 cfg 转为 go-redis 连接选项；无效配置在拨号前返回错误。
func clientOptions(cfg *redispool.Config) (*redis.Options, error) {
	settings, err := resolveClientSettings(cfg)
	if err != nil {
		return nil, err
	}

	return &redis.Options{
		Addr:                  settings.addr,
		Username:              cfg.User,
		Password:              cfg.Password,
		DB:                    int(cfg.Db),
		Protocol:              _RESP_PROTOCOL_VERSION,
		DialTimeout:           settings.timeout,
		ReadTimeout:           settings.timeout,
		WriteTimeout:          settings.timeout,
		ContextTimeoutEnabled: true,
		MaxRetries:            int(cfg.MaxRetries),
		MinRetryBackoff:       _MIN_RETRY_BACKOFF,
		MaxRetryBackoff:       _MAX_RETRY_BACKOFF,
		PoolSize:              _MAX_ACTIVE_CONNECTIONS,
		MaxActiveConns:        _MAX_ACTIVE_CONNECTIONS,
		MinIdleConns:          int(cfg.MinIdleConns),
		PoolTimeout:           _POOL_TIMEOUT,
		ConnMaxIdleTime:       _MAX_IDLE_TIME,
	}, nil
}

// Close 关闭 Redis 连接；未初始化或已关闭时返回 nil。
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	return closeRedisClient(c.Client)
}

// closeRedisClient 释放 client；未初始化或已关闭不视为错误。
func closeRedisClient(client *redis.Client) error {
	if client == nil {
		return nil
	}
	if err := client.Close(); err != nil && !errors.Is(err, redis.ErrClosed) {
		return fmt.Errorf("关闭 Redis 客户端失败: %w", err)
	}
	return nil
}

// GetRealKey 用于需要直接向 Redis 传入物理键的调用；未配置前缀时原样返回。
func (c *Client) GetRealKey(key string) string {
	if c.prefix == "" {
		return key
	}
	return c.prefix + "_" + key
}

// Pipeline 不会为入队的命令添加前缀；调用方需要时应先用 GetRealKey 转换键。
func (c *Client) Pipeline() redis.Pipeliner {
	return c.Client.Pipeline()
}

// TxPipeline 使用事务执行入队命令，键仍需由调用方使用 GetRealKey 转换。
func (c *Client) TxPipeline() redis.Pipeliner {
	return c.Client.TxPipeline()
}

// Run 仅向 Lua 脚本传入一个已加前缀的键，不修改其余参数，也不转换脚本返回的 redis.Nil。
func (c *Client) Run(ctx context.Context, script *redis.Script, key string, values ...any) (any, error) {
	if script == nil {
		return nil, errors.New("Redis Lua 脚本不能为空")
	}
	return script.Run(contextOrBackground(ctx), c.Client, []string{c.GetRealKey(key)}, values...).Result()
}

// ClusterNodes 仅适用于启用了 Redis 集群模式的服务，返回服务端的原始拓扑文本。
func (c *Client) ClusterNodes(ctx context.Context) (string, error) {
	nodes, err := c.Client.ClusterNodes(contextOrBackground(ctx)).Result()
	return nodes, handleRedisError(err)
}

// Ping 在调用方的期限和连接读超时内等待 Redis 应答。
func (c *Client) Ping(ctx context.Context) (string, error) {
	return c.ping(ctx)
}

// Check 使用 ctx 探测 Redis；未连接或不可达时返回错误。
func (c *Client) Check(ctx context.Context) error {
	_, err := c.ping(ctx)
	return err
}

// ping 使用 ctx 执行 PING，返回 Redis 的应答或错误。
func (c *Client) ping(ctx context.Context) (string, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c == nil || c.Client == nil {
		return "", redis.ErrClosed
	}
	timeout := c.Client.Options().ReadTimeout
	if timeout <= 0 {
		timeout = _DEFAULT_TIMEOUT
	}
	// 探活不应无限等待；调用方的更早期限仍然优先。
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply, err := c.Client.Ping(probeCtx).Result()
	if err != nil {
		return "", fmt.Errorf("Redis 探测失败: %w", err)
	}
	return reply, probeCtx.Err()
}

// Publish 使用与键相同的前缀隔离订阅频道，返回收到消息的订阅者数量。
func (c *Client) Publish(ctx context.Context, channel string, message any) (int64, error) {
	subscriberCount, err := c.Client.Publish(contextOrBackground(ctx), c.GetRealKey(channel), message).Result()
	return subscriberCount, handleRedisError(err)
}

// Del 返回实际删除的键数；不存在的键不计数。
func (c *Client) Del(ctx context.Context, keys ...string) (int64, error) {
	realKeys := make([]string, len(keys))
	for i, key := range keys {
		realKeys[i] = c.GetRealKey(key)
	}
	deletedCount, err := c.Client.Del(contextOrBackground(ctx), realKeys...).Result()
	return deletedCount, handleRedisError(err)
}

// Exists 返回 0 或 1，以便保留 Redis 命令的计数语义。
func (c *Client) Exists(ctx context.Context, key string) (int64, error) {
	keyCount, err := c.Client.Exists(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return keyCount, handleRedisError(err)
}

// Expire 返回 false 时说明目标键不存在，未设置过期时间。
func (c *Client) Expire(ctx context.Context, key string, expiration time.Duration) (bool, error) {
	isUpdated, err := c.Client.Expire(contextOrBackground(ctx), c.GetRealKey(key), expiration).Result()
	return isUpdated, handleRedisError(err)
}

// TTL 保留 Redis 的特殊返回值，以区分键不存在和键没有过期时间。
func (c *Client) TTL(ctx context.Context, key string) (time.Duration, error) {
	ttl, err := c.Client.TTL(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return ttl, handleRedisError(err)
}

// Get 在键不存在时返回空字符串及 nil 错误，与存储空字符串的返回值相同。
func (c *Client) Get(ctx context.Context, key string) (string, error) {
	value, err := c.Client.Get(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return value, handleRedisError(err)
}

// Set 覆盖键的旧值和过期设置；过期时间为 0 时不设置过期。
func (c *Client) Set(ctx context.Context, key string, value any, expiration time.Duration) error {
	return handleRedisError(c.Client.Set(contextOrBackground(ctx), c.GetRealKey(key), value, expiration).Err())
}

// SetNX 仅在键不存在时写入并返回 true；已有值及其过期设置保持不变。
func (c *Client) SetNX(ctx context.Context, key string, value any, expiration time.Duration) (bool, error) {
	isSet, err := c.Client.SetNX(contextOrBackground(ctx), c.GetRealKey(key), value, expiration).Result()
	return isSet, handleRedisError(err)
}

// SetEX 覆盖键值并设置以秒为单位的过期时间，过期时间须大于 0。
func (c *Client) SetEX(ctx context.Context, key string, value any, expiration time.Duration) error {
	return handleRedisError(c.Client.SetEx(contextOrBackground(ctx), c.GetRealKey(key), value, expiration).Err())
}

// Incr 将缺失的键视为 0，返回增加后的整数。
func (c *Client) Incr(ctx context.Context, key string) (int64, error) {
	value, err := c.Client.Incr(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return value, handleRedisError(err)
}

// IncrBy 返回增加后的值；缺失的键从 0 开始计算。
func (c *Client) IncrBy(ctx context.Context, key string, value int64) (int64, error) {
	result, err := c.Client.IncrBy(contextOrBackground(ctx), c.GetRealKey(key), value).Result()
	return result, handleRedisError(err)
}

// Decr 将缺失的键视为 0，返回减少后的整数。
func (c *Client) Decr(ctx context.Context, key string) (int64, error) {
	value, err := c.Client.Decr(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return value, handleRedisError(err)
}

// DecrBy 返回减少后的值；缺失的键从 0 开始计算。
func (c *Client) DecrBy(ctx context.Context, key string, value int64) (int64, error) {
	result, err := c.Client.DecrBy(contextOrBackground(ctx), c.GetRealKey(key), value).Result()
	return result, handleRedisError(err)
}

// MGet 按传入的键顺序返回结果，用 nil 占位表示缺失值；没有键时不发送命令。
func (c *Client) MGet(ctx context.Context, keys ...string) ([]any, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	realKeys := make([]string, len(keys))
	for i, key := range keys {
		realKeys[i] = c.GetRealKey(key)
	}
	values, err := c.Client.MGet(contextOrBackground(ctx), realKeys...).Result()
	return values, handleRedisError(err)
}

// MSet 按字符串键和值交替传入的方式批量写入；参数不成对或键不是字符串时返回错误。
func (c *Client) MSet(ctx context.Context, args ...any) error {
	if len(args) == 0 {
		return nil
	}
	// Redis MSET 使用交替排列的键和值；先校验参数，以免发出部分准备好的写入。
	if len(args)%2 != 0 {
		return errors.New("Redis MSet 要求键和值成对传入")
	}

	// 调用方可能复用展开的切片，添加前缀时不修改原参数。
	realArgs := append([]any(nil), args...)
	for i := 0; i < len(realArgs); i += 2 {
		key, ok := args[i].(string)
		if !ok {
			return fmt.Errorf("Redis MSet 第 %d 个键必须是字符串", i/2+1)
		}
		realArgs[i] = c.GetRealKey(key)
	}
	return handleRedisError(c.Client.MSet(contextOrBackground(ctx), realArgs...).Err())
}

// SAdd 返回新加入的成员数，已属于集合的成员不计数。
func (c *Client) SAdd(ctx context.Context, key string, members ...any) (int64, error) {
	addedCount, err := c.Client.SAdd(contextOrBackground(ctx), c.GetRealKey(key), members...).Result()
	return addedCount, handleRedisError(err)
}

// SRem 返回实际移除的成员数，不计入原本不存在的成员。
func (c *Client) SRem(ctx context.Context, key string, members ...any) (int64, error) {
	removedCount, err := c.Client.SRem(contextOrBackground(ctx), c.GetRealKey(key), members...).Result()
	return removedCount, handleRedisError(err)
}

// SMembers 不保证结果顺序；不存在的键按空集合处理。
func (c *Client) SMembers(ctx context.Context, key string) ([]string, error) {
	members, err := c.Client.SMembers(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return members, handleRedisError(err)
}

// SIsMember 在键或成员不存在时返回 false。
func (c *Client) SIsMember(ctx context.Context, key string, member any) (bool, error) {
	isMember, err := c.Client.SIsMember(contextOrBackground(ctx), c.GetRealKey(key), member).Result()
	return isMember, handleRedisError(err)
}

// SCard 在键不存在时返回 0。
func (c *Client) SCard(ctx context.Context, key string) (int64, error) {
	size, err := c.Client.SCard(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return size, handleRedisError(err)
}

// SRandMemberN 正数数量最多返回该数量的不同成员，负数数量允许重复抽取。
func (c *Client) SRandMemberN(ctx context.Context, key string, count int64) ([]string, error) {
	members, err := c.Client.SRandMemberN(contextOrBackground(ctx), c.GetRealKey(key), count).Result()
	return members, handleRedisError(err)
}

// ZAdd 返回新增成员数，不计入只更新分数的成员。
func (c *Client) ZAdd(ctx context.Context, key string, members ...*redis.Z) (int64, error) {
	values := make([]redis.Z, len(members))
	for i, member := range members {
		// 驱动需要具体成员值，空指针没有可写入的分数和成员。
		if member == nil {
			return 0, fmt.Errorf("Redis ZAdd 第 %d 个成员不能为空", i+1)
		}
		values[i] = *member
	}
	addedCount, err := c.Client.ZAdd(contextOrBackground(ctx), c.GetRealKey(key), values...).Result()
	return addedCount, handleRedisError(err)
}

// ZRemRangeByRank 删除从 0 开始的指定排名区间，包含两个端点。
func (c *Client) ZRemRangeByRank(ctx context.Context, key string, start, stop int64) (int64, error) {
	removedCount, err := c.Client.ZRemRangeByRank(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Result()
	return removedCount, handleRedisError(err)
}

// ZRem 返回实际删除的成员数，不计入原本不存在的成员。
func (c *Client) ZRem(ctx context.Context, key string, members ...any) (int64, error) {
	removedCount, err := c.Client.ZRem(contextOrBackground(ctx), c.GetRealKey(key), members...).Result()
	return removedCount, handleRedisError(err)
}

// ZCard 在键不存在时返回 0。
func (c *Client) ZCard(ctx context.Context, key string) (int64, error) {
	size, err := c.Client.ZCard(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return size, handleRedisError(err)
}

// ZScore 在成员不存在时返回 0 及 nil 错误，与实际的零分相同。
func (c *Client) ZScore(ctx context.Context, key, member string) (float64, error) {
	score, err := c.Client.ZScore(contextOrBackground(ctx), c.GetRealKey(key), member).Result()
	return score, handleRedisError(err)
}

// ZRange 按分数从低到高列出指定排名区间，包含两个端点。
func (c *Client) ZRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	members, err := c.Client.ZRange(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Result()
	return members, handleRedisError(err)
}

// ZRevRange 按分数从高到低列出指定排名区间，包含两个端点。
func (c *Client) ZRevRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	members, err := c.Client.ZRevRange(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Result()
	return members, handleRedisError(err)
}

// ZRangeWithScores 按升序排名返回指定区间内的成员及其分数，包含两个端点。
func (c *Client) ZRangeWithScores(ctx context.Context, key string, start, stop int64) ([]redis.Z, error) {
	members, err := c.Client.ZRangeWithScores(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Result()
	return members, handleRedisError(err)
}

// ZRevRangeWithScores 按降序排名返回指定区间内的成员及其分数，包含两个端点。
func (c *Client) ZRevRangeWithScores(ctx context.Context, key string, start, stop int64) ([]redis.Z, error) {
	members, err := c.Client.ZRevRangeWithScores(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Result()
	return members, handleRedisError(err)
}

// ZRevRangeByScore 按分数从高到低返回匹配项，分数范围选项不能为空。
func (c *Client) ZRevRangeByScore(ctx context.Context, key string, options *redis.ZRangeBy) ([]string, error) {
	if options == nil {
		return nil, errors.New("Redis 分数范围选项不能为空")
	}
	members, err := c.Client.ZRevRangeByScore(contextOrBackground(ctx), c.GetRealKey(key), options).Result()
	return members, handleRedisError(err)
}

// ZRevRangeByScoreWithScores 按分数从高到低返回匹配项及其分数，分数范围选项不能为空。
func (c *Client) ZRevRangeByScoreWithScores(ctx context.Context, key string, options *redis.ZRangeBy) ([]redis.Z, error) {
	if options == nil {
		return nil, errors.New("Redis 分数范围选项不能为空")
	}
	members, err := c.Client.ZRevRangeByScoreWithScores(contextOrBackground(ctx), c.GetRealKey(key), options).Result()
	return members, handleRedisError(err)
}

// ZRank 返回从 0 开始的升序排名；成员不存在时也返回 0 及 nil 错误。
func (c *Client) ZRank(ctx context.Context, key, member string) (int64, error) {
	rank, err := c.Client.ZRank(contextOrBackground(ctx), c.GetRealKey(key), member).Result()
	return rank, handleRedisError(err)
}

// ZRevRank 返回从 0 开始的降序排名；成员不存在时也返回 0 及 nil 错误。
func (c *Client) ZRevRank(ctx context.Context, key, member string) (int64, error) {
	rank, err := c.Client.ZRevRank(contextOrBackground(ctx), c.GetRealKey(key), member).Result()
	return rank, handleRedisError(err)
}

// LPush 从列表左端逐个加入值，返回写入后的列表长度。
func (c *Client) LPush(ctx context.Context, key string, values ...any) (int64, error) {
	length, err := c.Client.LPush(contextOrBackground(ctx), c.GetRealKey(key), values...).Result()
	return length, handleRedisError(err)
}

// RPush 从列表右端逐个加入值，返回写入后的列表长度。
func (c *Client) RPush(ctx context.Context, key string, values ...any) (int64, error) {
	length, err := c.Client.RPush(contextOrBackground(ctx), c.GetRealKey(key), values...).Result()
	return length, handleRedisError(err)
}

// LPop 移除并返回左端元素；列表为空或不存在时返回空字符串及 nil 错误。
func (c *Client) LPop(ctx context.Context, key string) (string, error) {
	value, err := c.Client.LPop(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return value, handleRedisError(err)
}

// RPop 移除并返回右端元素；列表为空或不存在时返回空字符串及 nil 错误。
func (c *Client) RPop(ctx context.Context, key string) (string, error) {
	value, err := c.Client.RPop(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return value, handleRedisError(err)
}

// LLen 在键不存在时返回 0。
func (c *Client) LLen(ctx context.Context, key string) (int64, error) {
	length, err := c.Client.LLen(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return length, handleRedisError(err)
}

// LRange 按从 0 开始的索引读取范围，包含两个端点，负索引从尾部计数。
func (c *Client) LRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	values, err := c.Client.LRange(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Result()
	return values, handleRedisError(err)
}

// LTrim 仅保留指定索引范围内的元素，包含两个端点；范围为空时删除列表。
func (c *Client) LTrim(ctx context.Context, key string, start, stop int64) error {
	return handleRedisError(c.Client.LTrim(contextOrBackground(ctx), c.GetRealKey(key), start, stop).Err())
}

// LRem 返回删除的元素数量；count 的正负决定查找方向，0 表示删除全部匹配项。
func (c *Client) LRem(ctx context.Context, key string, count int64, value any) (int64, error) {
	removedCount, err := c.Client.LRem(contextOrBackground(ctx), c.GetRealKey(key), count, value).Result()
	return removedCount, handleRedisError(err)
}

// HGet 在字段不存在时返回空字符串及 nil 错误，与存储空字符串的返回值相同。
func (c *Client) HGet(ctx context.Context, key string, field string) (string, error) {
	value, err := c.Client.HGet(contextOrBackground(ctx), c.GetRealKey(key), field).Result()
	return value, handleRedisError(err)
}

// HSet 覆盖指定字段，不改动其他字段。
func (c *Client) HSet(ctx context.Context, key string, field string, value any) error {
	return handleRedisError(c.Client.HSet(contextOrBackground(ctx), c.GetRealKey(key), field, value).Err())
}

// HMGet 按传入的字段顺序返回结果，用 nil 占位表示缺失值。
func (c *Client) HMGet(ctx context.Context, key string, fields ...string) ([]any, error) {
	values, err := c.Client.HMGet(contextOrBackground(ctx), c.GetRealKey(key), fields...).Result()
	return values, handleRedisError(err)
}

// HMSet 在同一个哈希键中批量写入字段，字段和值通常成对传入。
func (c *Client) HMSet(ctx context.Context, key string, values ...any) error {
	return handleRedisError(c.Client.HMSet(contextOrBackground(ctx), c.GetRealKey(key), values...).Err())
}

// HGetAll 在哈希键不存在时返回空映射，不视为错误。
func (c *Client) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	fields, err := c.Client.HGetAll(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return fields, handleRedisError(err)
}

// HDel 返回实际删除的字段数量，不计入原本不存在的字段。
func (c *Client) HDel(ctx context.Context, key string, fields ...string) (int64, error) {
	deletedCount, err := c.Client.HDel(contextOrBackground(ctx), c.GetRealKey(key), fields...).Result()
	return deletedCount, handleRedisError(err)
}

// HExists 在哈希键或字段不存在时返回 false。
func (c *Client) HExists(ctx context.Context, key, field string) (bool, error) {
	isPresent, err := c.Client.HExists(contextOrBackground(ctx), c.GetRealKey(key), field).Result()
	return isPresent, handleRedisError(err)
}

// HIncrBy 将缺失字段视为 0，返回增加后的整数。
func (c *Client) HIncrBy(ctx context.Context, key, field string, increment int64) (int64, error) {
	value, err := c.Client.HIncrBy(contextOrBackground(ctx), c.GetRealKey(key), field, increment).Result()
	return value, handleRedisError(err)
}

// HKeys 不保证字段名的返回顺序。
func (c *Client) HKeys(ctx context.Context, key string) ([]string, error) {
	fields, err := c.Client.HKeys(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return fields, handleRedisError(err)
}

// HLen 在哈希键不存在时返回 0。
func (c *Client) HLen(ctx context.Context, key string) (int64, error) {
	fieldCount, err := c.Client.HLen(contextOrBackground(ctx), c.GetRealKey(key)).Result()
	return fieldCount, handleRedisError(err)
}

// HSetNX 仅在字段不存在时写入并返回 true，不覆盖已有值。
func (c *Client) HSetNX(ctx context.Context, key, field string, value any) (bool, error) {
	isSet, err := c.Client.HSetNX(contextOrBackground(ctx), c.GetRealKey(key), field, value).Result()
	return isSet, handleRedisError(err)
}
