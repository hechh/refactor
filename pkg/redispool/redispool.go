package redispool

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Config 配置一个命名的 Redis 连接。
type Config struct {
	DbName       string            `yaml:"dbname,omitempty"`         // 数据库名称
	Db           uint32            `yaml:"db,omitempty"`             // 数据库编号
	User         string            `yaml:"user,omitempty"`           // 数据库用户名
	Password     string            `yaml:"password,omitempty"`       // 数据库密码
	Ip           string            `yaml:"ip,omitempty"`             // 数据库IP地址
	Port         uint32            `yaml:"port,omitempty"`           // 数据库端口
	Prefix       string            `yaml:"prefix,omitempty"`         // key 前缀
	Slaves       map[int32]*Config `yaml:"slaves,omitempty"`         // 从库配置列表
	MinIdleConns int32             `yaml:"min_idle_conns,omitempty"` // 最小空闲连接数，未配置或为 0 时不预热
	MaxRetries   int32             `yaml:"max_retries,omitempty"`    // 命令重试次数，0 使用默认的 3 次，-1 禁用重试
	Addr         string            `yaml:"addr,omitempty"`           // 非空时优先于 Ip 和 Port
	Timeout      time.Duration     `yaml:"timeout,omitempty"`        // 连接探测和单次网络读写超时，0 使用默认值
}

// IClient 是连接池返回的 Redis 客户端。传入 nil ctx 时使用 context.Background()。
// Init 失败时，客户端负责清理本次尝试创建的连接。
type IClient interface {
	Init(ctx context.Context, cfg *Config) error
	Close() error
	GetRealKey(key string) string

	// 创建管道不执行命令，调用方在入队和执行时提供 ctx。
	Pipeline() redis.Pipeliner
	TxPipeline() redis.Pipeliner
	Run(ctx context.Context, script *redis.Script, key string, values ...any) (any, error)
	ClusterNodes(ctx context.Context) (string, error)
	Ping(ctx context.Context) (string, error)
	Publish(ctx context.Context, channel string, message any) (int64, error)

	Del(ctx context.Context, keys ...string) (int64, error)
	Exists(ctx context.Context, key string) (int64, error)
	Expire(ctx context.Context, key string, expiration time.Duration) (bool, error)
	TTL(ctx context.Context, key string) (time.Duration, error)
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key string, val any, expiration time.Duration) error
	SetNX(ctx context.Context, key string, val any, expiration time.Duration) (bool, error)
	SetEX(ctx context.Context, key string, val any, expiration time.Duration) error
	Incr(ctx context.Context, key string) (int64, error)
	IncrBy(ctx context.Context, key string, val int64) (int64, error)
	Decr(ctx context.Context, key string) (int64, error)
	DecrBy(ctx context.Context, key string, value int64) (int64, error)
	MGet(ctx context.Context, keys ...string) ([]any, error)
	MSet(ctx context.Context, args ...any) error

	SAdd(ctx context.Context, key string, members ...any) (int64, error)
	SRem(ctx context.Context, key string, members ...any) (int64, error)
	SMembers(ctx context.Context, key string) ([]string, error)
	SIsMember(ctx context.Context, key string, member any) (bool, error)
	SCard(ctx context.Context, key string) (int64, error)
	SRandMemberN(ctx context.Context, key string, count int64) ([]string, error)

	ZAdd(ctx context.Context, key string, members ...*redis.Z) (int64, error)
	ZRemRangeByRank(ctx context.Context, key string, start, stop int64) (int64, error)
	ZRem(ctx context.Context, key string, members ...any) (int64, error)
	ZCard(ctx context.Context, key string) (int64, error)
	ZScore(ctx context.Context, key, member string) (float64, error)
	ZRange(ctx context.Context, key string, start, stop int64) ([]string, error)
	ZRevRange(ctx context.Context, key string, start, stop int64) ([]string, error)
	ZRangeWithScores(ctx context.Context, key string, start, stop int64) ([]redis.Z, error)
	ZRevRangeWithScores(ctx context.Context, key string, start, stop int64) ([]redis.Z, error)
	ZRevRangeByScore(ctx context.Context, key string, opt *redis.ZRangeBy) ([]string, error)
	ZRevRangeByScoreWithScores(ctx context.Context, key string, opt *redis.ZRangeBy) ([]redis.Z, error)
	ZRank(ctx context.Context, key, member string) (int64, error)
	ZRevRank(ctx context.Context, key, member string) (int64, error)

	LPush(ctx context.Context, key string, values ...any) (int64, error)
	RPush(ctx context.Context, key string, values ...any) (int64, error)
	LPop(ctx context.Context, key string) (string, error)
	RPop(ctx context.Context, key string) (string, error)
	LLen(ctx context.Context, key string) (int64, error)
	LRange(ctx context.Context, key string, start, stop int64) ([]string, error)
	LTrim(ctx context.Context, key string, start, stop int64) error
	LRem(ctx context.Context, key string, count int64, value any) (int64, error)

	HGet(ctx context.Context, key, field string) (string, error)
	HSet(ctx context.Context, key, field string, val any) error
	HMGet(ctx context.Context, key string, fields ...string) ([]any, error)
	HMSet(ctx context.Context, key string, vals ...any) error
	HGetAll(ctx context.Context, key string) (map[string]string, error)
	HDel(ctx context.Context, key string, fields ...string) (int64, error)
	HExists(ctx context.Context, key, field string) (bool, error)
	HIncrBy(ctx context.Context, key, field string, incr int64) (int64, error)
	HKeys(ctx context.Context, key string) ([]string, error)
	HLen(ctx context.Context, key string) (int64, error)
	HSetNX(ctx context.Context, key, field string, value any) (bool, error)
}

// RedisPool 管理按名称索引的 Redis 客户端；调用方须把 Init、Close 与池的使用串行化。
type RedisPool struct {
	newFunc func() IClient     // new函数
	pools   map[string]IClient // 全局数据库连接池
}

// NewRedisPool 使用 f 创建各命名连接的独立客户端，返回尚未连接的池。
func NewRedisPool[T IClient](f func() T) *RedisPool {
	pool := &RedisPool{pools: make(map[string]IClient)}
	if f != nil {
		pool.newFunc = func() IClient { return f() }
	}
	return pool
}

// Init 使用 ctx 初始化 cfgs 指定的连接。新连接全部就绪才替换同名连接。
// 初始化失败或取消时，关闭本批新连接并保留已有连接。替换后返回的关闭错误来自旧连接。
func (d *RedisPool) Init(ctx context.Context, cfgs ...*Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(cfgs) == 0 {
		return nil
	}
	if d.newFunc == nil {
		return errors.New("Redis 客户端工厂未配置")
	}
	if err := validateConfigs(cfgs); err != nil {
		return err
	}

	pending := make(map[string]IClient, len(cfgs))
	for _, cfg := range cfgs {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, closeClients(pending))
		}
		cli := d.newFunc()
		if cli == nil {
			return errors.Join(fmt.Errorf("Redis 客户端工厂未为 %q 创建客户端", cfg.DbName), closeClients(pending))
		}
		if err := cli.Init(ctx, cfg); err != nil {
			return errors.Join(fmt.Errorf("初始化 Redis 连接 %q: %w", cfg.DbName, err), closeClients(pending))
		}
		pending[cfg.DbName] = cli
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, closeClients(pending))
	}

	replaced := make(map[string]IClient)
	for name, cli := range pending {
		if old := d.pools[name]; old != nil {
			replaced[name] = old
		}
		d.pools[name] = cli
	}
	return closeClients(replaced)
}

// validateConfigs 在创建连接前拒绝空配置和批内重名。
func validateConfigs(cfgs []*Config) error {
	names := make(map[string]struct{}, len(cfgs))
	for i, cfg := range cfgs {
		if cfg == nil {
			return fmt.Errorf("第 %d 个 Redis 连接配置为空", i+1)
		}
		if _, exists := names[cfg.DbName]; exists {
			return fmt.Errorf("Redis 连接名称重复: %q", cfg.DbName)
		}
		names[cfg.DbName] = struct{}{}
	}
	return nil
}

// Check 检查当前已初始化的连接，无可用连接组时返回错误。
func (d *RedisPool) Check(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(d.pools) == 0 {
		return errors.New("Redis 连接池尚未初始化")
	}
	for name, cli := range d.pools {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		if contextual, ok := cli.(interface{ Check(context.Context) error }); ok {
			err = contextual.Check(ctx)
		} else {
			_, err = cli.Ping(ctx)
		}
		if err != nil {
			return fmt.Errorf("Redis 连接 %q 未就绪: %w", name, err)
		}
	}
	return ctx.Err()
}

// Close 关闭全部客户端并清空连接池，返回汇总后的关闭错误。
func (d *RedisPool) Close() error {
	clients := d.pools
	d.pools = make(map[string]IClient)
	return closeClients(clients)
}

// closeClients 尽力关闭 clients 中的全部连接，按连接名称包装失败原因。
func closeClients(clients map[string]IClient) error {
	var failures []error
	for name, cli := range clients {
		if err := cli.Close(); err != nil {
			failures = append(failures, fmt.Errorf("关闭 Redis 连接 %q: %w", name, err))
		}
	}
	return errors.Join(failures...)
}

// Get 返回指定名称的连接；名称未注册时返回 nil。
func (d *RedisPool) Get(name string) IClient {
	return d.pools[name]
}
