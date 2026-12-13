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

// Client 封装 go-redis 客户端并为键添加前缀；重新初始化时须停止使用该客户端。
type Client struct {
	*redis.Client
	prefix string
}

var _ redispool.IClient = (*Client)(nil)

const (
	_MAX_ACTIVE_CONNECTIONS = 201
	_DEFAULT_TIMEOUT        = 5 * time.Second
)

// New 返回一个尚未连接的客户端。
func New() *Client {
	return new(Client)
}

// handleRedisError 将 redis.Nil 转换为 nil，避免上层误判
func handleRedisError(err error) error {
	if err == nil || err == redis.Nil {
		return nil
	}
	return fmt.Errorf("redis error: %w", err)
}

// contextOrBackground 仅在 ctx 为 nil 时提供默认上下文。
func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Init 使用 ctx 和 cfg 的超时限制探测；探测失败时关闭新连接并保留已有连接。
func (d *Client) Init(ctx context.Context, cfg *redispool.Config) error {
	if d == nil {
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

	cli := redis.NewClient(options)
	probeCtx, cancel := context.WithTimeout(ctx, options.DialTimeout)
	defer cancel()
	if err := cli.Ping(probeCtx).Err(); err != nil {
		return errors.Join(fmt.Errorf("Redis 连接探测失败: %w", err), cli.Close())
	}
	if err := probeCtx.Err(); err != nil {
		return errors.Join(err, cli.Close())
	}

	old := d.Client
	d.Client = cli
	d.prefix = cfg.Prefix
	return closeRedisClient(old)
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
	if err != nil || portNumber == 0 {
		return nil, errors.New("Redis 端口必须在 1 到 65535 之间")
	}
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
		Protocol:              2,
		DialTimeout:           settings.timeout,
		ReadTimeout:           settings.timeout,
		WriteTimeout:          settings.timeout,
		ContextTimeoutEnabled: true,
		MaxRetries:            int(cfg.MaxRetries),
		MinRetryBackoff:       8 * time.Millisecond,
		MaxRetryBackoff:       512 * time.Millisecond,
		PoolSize:              _MAX_ACTIVE_CONNECTIONS,
		MaxActiveConns:        _MAX_ACTIVE_CONNECTIONS,
		MinIdleConns:          int(cfg.MinIdleConns),
		PoolTimeout:           4 * time.Second,
		ConnMaxIdleTime:       time.Minute,
	}, nil
}

// Close 关闭 Redis 连接；未初始化或已关闭时返回 nil。
func (d *Client) Close() error {
	if d == nil {
		return nil
	}
	return closeRedisClient(d.Client)
}

// closeRedisClient 释放 client；未初始化或已关闭不视为错误。
func closeRedisClient(client *redis.Client) error {
	if client == nil {
		return nil
	}
	if err := client.Close(); err != nil && !errors.Is(err, redis.ErrClosed) {
		return fmt.Errorf("关闭 Redis 客户端: %w", err)
	}
	return nil
}

// GetRealKey 获取带前缀的key（供各领域操作使用）
func (c *Client) GetRealKey(key string) string {
	if c.prefix == "" {
		return key
	}
	return c.prefix + "_" + key
}

// Pipeline 返回Pipeline
func (d *Client) Pipeline() redis.Pipeliner {
	return d.Client.Pipeline()
}

// TxPipeline 返回事务Pipeline
func (d *Client) TxPipeline() redis.Pipeliner {
	return d.Client.TxPipeline()
}

// Run 执行Lua脚本
func (d *Client) Run(ctx context.Context, script *redis.Script, key string, values ...any) (any, error) {
	return script.Run(contextOrBackground(ctx), d.Client, []string{d.GetRealKey(key)}, values...).Result()
}

// ClusterNodes 获取集群节点信息
func (d *Client) ClusterNodes(ctx context.Context) (string, error) {
	flag, err := d.Client.ClusterNodes(contextOrBackground(ctx)).Result()
	return flag, handleRedisError(err)
}

// Ping 检查连接
func (d *Client) Ping(ctx context.Context) (string, error) {
	return d.ping(ctx)
}

// Check 使用 ctx 探测 Redis；未连接或不可达时返回错误。
func (d *Client) Check(ctx context.Context) error {
	_, err := d.ping(ctx)
	return err
}

// ping 使用 ctx 执行 PING，返回 Redis 的应答或错误。
func (d *Client) ping(ctx context.Context) (string, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if d == nil || d.Client == nil {
		return "", redis.ErrClosed
	}
	timeout := d.Client.Options().ReadTimeout
	if timeout <= 0 {
		timeout = _DEFAULT_TIMEOUT
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply, err := d.Client.Ping(probeCtx).Result()
	if err != nil {
		return "", fmt.Errorf("Redis 探测失败: %w", err)
	}
	return reply, probeCtx.Err()
}

// Publish 发布消息到channel
func (d *Client) Publish(ctx context.Context, channel string, message any) (int64, error) {
	flag, err := d.Client.Publish(contextOrBackground(ctx), d.GetRealKey(channel), message).Result()
	return flag, handleRedisError(err)
}

// Del 删除keys
func (d *Client) Del(ctx context.Context, keys ...string) (int64, error) {
	realKeys := make([]string, len(keys))
	for i, key := range keys {
		realKeys[i] = d.GetRealKey(key)
	}
	flag, err := d.Client.Del(contextOrBackground(ctx), realKeys...).Result()
	return flag, handleRedisError(err)
}

// Exists 检查key是否存在
func (d *Client) Exists(ctx context.Context, key string) (int64, error) {
	flag, err := d.Client.Exists(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// Expire 设置key过期时间
func (d *Client) Expire(ctx context.Context, key string, expiration time.Duration) (bool, error) {
	flag, err := d.Client.Expire(contextOrBackground(ctx), d.GetRealKey(key), expiration).Result()
	return flag, handleRedisError(err)
}

// TTL 获取key剩余过期时间
func (d *Client) TTL(ctx context.Context, key string) (time.Duration, error) {
	ttl, err := d.Client.TTL(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return ttl, handleRedisError(err)
}

// Get 获取string值
func (d *Client) Get(ctx context.Context, key string) (str string, err error) {
	str, err = d.Client.Get(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return str, handleRedisError(err)
}

// Set 设置string值
func (d *Client) Set(ctx context.Context, key string, val any, expiration time.Duration) (err error) {
	_, err = d.Client.Set(contextOrBackground(ctx), d.GetRealKey(key), val, expiration).Result()
	return handleRedisError(err)
}

// SetNX 不存在key时设置值
func (d *Client) SetNX(ctx context.Context, key string, val any, expiration time.Duration) (exist bool, err error) {
	exist, err = d.Client.SetNX(contextOrBackground(ctx), d.GetRealKey(key), val, expiration).Result()
	return exist, handleRedisError(err)
}

// SetEX 设置值并设置过期时间
func (d *Client) SetEX(ctx context.Context, key string, val any, expiration time.Duration) (err error) {
	_, err = d.Client.SetEx(contextOrBackground(ctx), d.GetRealKey(key), val, expiration).Result()
	return handleRedisError(err)
}

// Incr 自增
func (d *Client) Incr(ctx context.Context, key string) (ret int64, err error) {
	ret, err = d.Client.Incr(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return ret, handleRedisError(err)
}

// IncrBy 自增指定值
func (d *Client) IncrBy(ctx context.Context, key string, val int64) (ret int64, err error) {
	ret, err = d.Client.IncrBy(contextOrBackground(ctx), d.GetRealKey(key), val).Result()
	return ret, handleRedisError(err)
}

// Decr 自减
func (d *Client) Decr(ctx context.Context, key string) (int64, error) {
	flag, err := d.Client.Decr(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// DecrBy 自减指定值
func (d *Client) DecrBy(ctx context.Context, key string, value int64) (int64, error) {
	flag, err := d.Client.DecrBy(contextOrBackground(ctx), d.GetRealKey(key), value).Result()
	return flag, handleRedisError(err)
}

// MGet 批量获取string值
func (d *Client) MGet(ctx context.Context, keys ...string) (rets []any, err error) {
	if len(keys) <= 0 {
		return
	}
	realKeys := make([]string, len(keys))
	for i, k := range keys {
		realKeys[i] = d.GetRealKey(k)
	}
	rets, err = d.Client.MGet(contextOrBackground(ctx), realKeys...).Result()
	return rets, handleRedisError(err)
}

// MSet 按字符串键和值交替传入的方式批量写入；参数不成对或键不是字符串时返回错误。
func (d *Client) MSet(ctx context.Context, args ...any) (err error) {
	if len(args) == 0 {
		return nil
	}
	if len(args)%2 != 0 {
		return errors.New("Redis MSet 要求键和值成对传入")
	}
	realArgs := append([]any(nil), args...)
	for i := 0; i < len(realArgs); i += 2 {
		key, ok := args[i].(string)
		if !ok {
			return fmt.Errorf("Redis MSet 第 %d 个键必须是字符串", i/2+1)
		}
		realArgs[i] = d.GetRealKey(key)
	}
	_, err = d.Client.MSet(contextOrBackground(ctx), realArgs...).Result()
	return handleRedisError(err)
}

// SAdd 添加集合元素
func (d *Client) SAdd(ctx context.Context, key string, members ...any) (int64, error) {
	flag, err := d.Client.SAdd(contextOrBackground(ctx), d.GetRealKey(key), members...).Result()
	return flag, handleRedisError(err)
}

// SRem 删除集合元素
func (d *Client) SRem(ctx context.Context, key string, members ...any) (int64, error) {
	flag, err := d.Client.SRem(contextOrBackground(ctx), d.GetRealKey(key), members...).Result()
	return flag, handleRedisError(err)
}

// SMembers 获取所有集合元素
func (d *Client) SMembers(ctx context.Context, key string) ([]string, error) {
	flag, err := d.Client.SMembers(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// SIsMember 检查元素是否在集合中
func (d *Client) SIsMember(ctx context.Context, key string, member any) (bool, error) {
	flag, err := d.Client.SIsMember(contextOrBackground(ctx), d.GetRealKey(key), member).Result()
	return flag, handleRedisError(err)
}

// SCard 获取集合元素数量
func (d *Client) SCard(ctx context.Context, key string) (int64, error) {
	flag, err := d.Client.SCard(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// SRandMemberN 随机获取指定数量的集合元素（不重复）
func (d *Client) SRandMemberN(ctx context.Context, key string, count int64) ([]string, error) {
	flag, err := d.Client.SRandMemberN(contextOrBackground(ctx), d.GetRealKey(key), count).Result()
	return flag, handleRedisError(err)
}

// ZAdd 将非空成员指针对应的元素写入有序集合，返回新增元素数量。
func (d *Client) ZAdd(ctx context.Context, key string, members ...*redis.Z) (int64, error) {
	values := make([]redis.Z, len(members))
	for i, member := range members {
		if member == nil {
			return 0, fmt.Errorf("Redis ZAdd 第 %d 个成员不能为空", i+1)
		}
		values[i] = *member
	}
	flag, err := d.Client.ZAdd(contextOrBackground(ctx), d.GetRealKey(key), values...).Result()
	return flag, handleRedisError(err)
}

// ZRemRangeByRank 按排名范围删除有序集合元素
func (d *Client) ZRemRangeByRank(ctx context.Context, key string, start, stop int64) (int64, error) {
	flag, err := d.Client.ZRemRangeByRank(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return flag, handleRedisError(err)
}

// ZRem 删除有序集合元素
func (d *Client) ZRem(ctx context.Context, key string, members ...any) (int64, error) {
	flag, err := d.Client.ZRem(contextOrBackground(ctx), d.GetRealKey(key), members...).Result()
	return flag, handleRedisError(err)
}

// ZCard 获取有序集合元素数量
func (d *Client) ZCard(ctx context.Context, key string) (int64, error) {
	flag, err := d.Client.ZCard(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// ZScore 获取元素分数
func (d *Client) ZScore(ctx context.Context, key, member string) (float64, error) {
	flag, err := d.Client.ZScore(contextOrBackground(ctx), d.GetRealKey(key), member).Result()
	return flag, handleRedisError(err)
}

// ZRange 获取有序集合范围
func (d *Client) ZRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	flag, err := d.Client.ZRange(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return flag, handleRedisError(err)
}

// ZRevRange 获取有序集合反向范围
func (d *Client) ZRevRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	flag, err := d.Client.ZRevRange(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return flag, handleRedisError(err)
}

// ZRangeWithScores 获取有序集合范围（带分数）
func (d *Client) ZRangeWithScores(ctx context.Context, key string, start, stop int64) ([]redis.Z, error) {
	flag, err := d.Client.ZRangeWithScores(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return flag, handleRedisError(err)
}

// ZRevRangeWithScores 获取有序集合反向范围（带分数）
func (d *Client) ZRevRangeWithScores(ctx context.Context, key string, start, stop int64) ([]redis.Z, error) {
	flag, err := d.Client.ZRevRangeWithScores(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return flag, handleRedisError(err)
}

// ZRevRangeByScore 按分数范围反向获取有序集合元素
func (d *Client) ZRevRangeByScore(ctx context.Context, key string, opt *redis.ZRangeBy) ([]string, error) {
	flag, err := d.Client.ZRevRangeByScore(contextOrBackground(ctx), d.GetRealKey(key), opt).Result()
	return flag, handleRedisError(err)
}

// ZRevRangeByScoreWithScores 按分数范围反向获取有序集合元素（带分数）
func (d *Client) ZRevRangeByScoreWithScores(ctx context.Context, key string, opt *redis.ZRangeBy) ([]redis.Z, error) {
	flag, err := d.Client.ZRevRangeByScoreWithScores(contextOrBackground(ctx), d.GetRealKey(key), opt).Result()
	return flag, handleRedisError(err)
}

// ZRank 获取元素排名
func (d *Client) ZRank(ctx context.Context, key, member string) (int64, error) {
	flag, err := d.Client.ZRank(contextOrBackground(ctx), d.GetRealKey(key), member).Result()
	return flag, handleRedisError(err)
}

// ZRevRank 获取元素反向排名
func (d *Client) ZRevRank(ctx context.Context, key, member string) (int64, error) {
	flag, err := d.Client.ZRevRank(contextOrBackground(ctx), d.GetRealKey(key), member).Result()
	return flag, handleRedisError(err)
}

// LPush 左侧推入
func (d *Client) LPush(ctx context.Context, key string, values ...any) (int64, error) {
	flag, err := d.Client.LPush(contextOrBackground(ctx), d.GetRealKey(key), values...).Result()
	return flag, handleRedisError(err)
}

// RPush 右侧推入
func (d *Client) RPush(ctx context.Context, key string, values ...any) (int64, error) {
	flag, err := d.Client.RPush(contextOrBackground(ctx), d.GetRealKey(key), values...).Result()
	return flag, handleRedisError(err)
}

// LPop 左侧弹出
func (d *Client) LPop(ctx context.Context, key string) (string, error) {
	flag, err := d.Client.LPop(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// RPop 右侧弹出
func (d *Client) RPop(ctx context.Context, key string) (string, error) {
	flag, err := d.Client.RPop(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// LLen 获取列表长度
func (d *Client) LLen(ctx context.Context, key string) (int64, error) {
	flag, err := d.Client.LLen(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// LRange 获取列表范围
func (d *Client) LRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	flag, err := d.Client.LRange(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return flag, handleRedisError(err)
}

// LTrim 截断列表
func (d *Client) LTrim(ctx context.Context, key string, start, stop int64) error {
	_, err := d.Client.LTrim(contextOrBackground(ctx), d.GetRealKey(key), start, stop).Result()
	return handleRedisError(err)
}

// LRem 删除列表元素
func (d *Client) LRem(ctx context.Context, key string, count int64, value any) (int64, error) {
	flag, err := d.Client.LRem(contextOrBackground(ctx), d.GetRealKey(key), count, value).Result()
	return flag, handleRedisError(err)
}

// HGet 获取hash字段值
func (d *Client) HGet(ctx context.Context, key string, field string) (ret string, err error) {
	ret, err = d.Client.HGet(contextOrBackground(ctx), d.GetRealKey(key), field).Result()
	return ret, handleRedisError(err)
}

// HSet 设置hash字段值
func (d *Client) HSet(ctx context.Context, key string, field string, val any) (err error) {
	_, err = d.Client.HSet(contextOrBackground(ctx), d.GetRealKey(key), field, val).Result()
	return handleRedisError(err)
}

// HMGet 批量获取hash字段值
func (d *Client) HMGet(ctx context.Context, key string, fields ...string) ([]any, error) {
	rets, err := d.Client.HMGet(contextOrBackground(ctx), d.GetRealKey(key), fields...).Result()
	return rets, handleRedisError(err)
}

// HMSet 批量设置hash字段值
func (d *Client) HMSet(ctx context.Context, key string, vals ...any) (err error) {
	_, err = d.Client.HMSet(contextOrBackground(ctx), d.GetRealKey(key), vals...).Result()
	return handleRedisError(err)
}

// HGetAll 获取所有hash字段
func (d *Client) HGetAll(ctx context.Context, key string) (ret map[string]string, err error) {
	ret, err = d.Client.HGetAll(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return ret, handleRedisError(err)
}

// HDel 删除hash字段
func (d *Client) HDel(ctx context.Context, key string, fields ...string) (int64, error) {
	flag, err := d.Client.HDel(contextOrBackground(ctx), d.GetRealKey(key), fields...).Result()
	return flag, handleRedisError(err)
}

// HExists 检查hash字段是否存在
func (d *Client) HExists(ctx context.Context, key, field string) (bool, error) {
	flag, err := d.Client.HExists(contextOrBackground(ctx), d.GetRealKey(key), field).Result()
	return flag, handleRedisError(err)
}

// HIncrBy hash字段自增
func (d *Client) HIncrBy(ctx context.Context, key, field string, incr int64) (int64, error) {
	flag, err := d.Client.HIncrBy(contextOrBackground(ctx), d.GetRealKey(key), field, incr).Result()
	return flag, handleRedisError(err)
}

// HKeys 获取所有hash字段名
func (d *Client) HKeys(ctx context.Context, key string) ([]string, error) {
	rets, err := d.Client.HKeys(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return rets, handleRedisError(err)
}

// HLen 获取hash字段数量
func (d *Client) HLen(ctx context.Context, key string) (int64, error) {
	flag, err := d.Client.HLen(contextOrBackground(ctx), d.GetRealKey(key)).Result()
	return flag, handleRedisError(err)
}

// HSetNX hash字段不存在时设置
func (d *Client) HSetNX(ctx context.Context, key, field string, value any) (bool, error) {
	flag, err := d.Client.HSetNX(contextOrBackground(ctx), d.GetRealKey(key), field, value).Result()
	return flag, handleRedisError(err)
}
