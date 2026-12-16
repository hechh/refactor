package redispool

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Config 配置一个命名的 Redis 连接；连接名称独立于服务端数据库编号。
type Config struct {
	// DbName 是连接池中的注册名称；去除首尾空白后必须非空，合法名称保留原值，不裁剪或重命名。
	DbName string `yaml:"dbname,omitempty"`
	Db     uint32 `yaml:"db,omitempty"` // 服务端逻辑数据库编号

	User     string `yaml:"user,omitempty"`     // Redis 认证用户名
	Password string `yaml:"password,omitempty"` // Redis 认证密码
	Ip       string `yaml:"ip,omitempty"`       // Redis 主机地址
	Port     uint32 `yaml:"port,omitempty"`     // Redis 端口
	Addr     string `yaml:"addr,omitempty"`     // 非空时优先于 Ip 和 Port

	Prefix       string            `yaml:"prefix,omitempty"`         // 非空时用下划线与逻辑键分隔
	Slaves       map[int32]*Config `yaml:"slaves,omitempty"`         // 从库配置，不由池自动连接
	MinIdleConns int32             `yaml:"min_idle_conns,omitempty"` // 未配置或为 0 时不预热
	MaxRetries   int32             `yaml:"max_retries,omitempty"`    // 0 使用驱动默认重试次数，-1 禁用重试
	Timeout      time.Duration     `yaml:"timeout,omitempty"`        // 连接探测和单次网络读写超时，0 使用默认值
}

// IClient 是连接池返回的 Redis 客户端；命令须在成功初始化后、关闭前使用。
// 传入 nil ctx 时使用 context.Background()。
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
	Set(ctx context.Context, key string, value any, expiration time.Duration) error
	SetNX(ctx context.Context, key string, value any, expiration time.Duration) (bool, error)
	SetEX(ctx context.Context, key string, value any, expiration time.Duration) error
	Incr(ctx context.Context, key string) (int64, error)
	IncrBy(ctx context.Context, key string, value int64) (int64, error)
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
	HSet(ctx context.Context, key, field string, value any) error
	HMGet(ctx context.Context, key string, fields ...string) ([]any, error)
	HMSet(ctx context.Context, key string, values ...any) error
	HGetAll(ctx context.Context, key string) (map[string]string, error)
	HDel(ctx context.Context, key string, fields ...string) (int64, error)
	HExists(ctx context.Context, key, field string) (bool, error)
	HIncrBy(ctx context.Context, key, field string, increment int64) (int64, error)
	HKeys(ctx context.Context, key string) ([]string, error)
	HLen(ctx context.Context, key string) (int64, error)
	HSetNX(ctx context.Context, key, field string, value any) (bool, error)
}

// RedisPool 管理按名称索引的 Redis 客户端；调用方须把 Init、Close 与池的使用串行化。
type RedisPool struct {
	newClient func() IClient
	clients   map[string]IClient
}

// NewRedisPool 创建空连接池；factory 每次须返回独立的未连接客户端。
func NewRedisPool[T IClient](factory func() T) *RedisPool {
	pool := &RedisPool{}
	if factory != nil {
		pool.newClient = func() IClient { return factory() }
	}
	return pool
}

// Init 使用 ctx 初始化 cfgs 指定的连接。每个配置的 DbName 去除首尾空白后必须非空，
// 合法名称保留原值，不裁剪或重命名；配置校验失败时不创建客户端，也不改动已有连接。
// 新连接全部就绪才替换同名连接。初始化失败或取消时，关闭本批新连接并保留已有连接。
// 替换后返回的关闭错误来自旧连接。
func (p *RedisPool) Init(ctx context.Context, cfgs ...*Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(cfgs) == 0 {
		return nil
	}
	if p.newClient == nil {
		return errors.New("Redis 客户端工厂未配置")
	}
	if err := validateConfigs(cfgs); err != nil {
		return err
	}

	pending := make(map[string]IClient, len(cfgs))
	for _, cfg := range cfgs {
		client, err := p.open(ctx, cfg)
		if err != nil {
			// 当前客户端清理自己的初始化尝试，池只关闭此前已就绪的新连接。
			return errors.Join(err, closeClients(pending))
		}
		pending[cfg.DbName] = client
	}
	if err := ctx.Err(); err != nil {
		// 批次尚未发布；取消时关闭新连接并保留已有连接。
		return errors.Join(err, closeClients(pending))
	}

	if p.clients == nil {
		p.clients = make(map[string]IClient, len(pending))
	}
	replaced := make(map[string]IClient)
	for name, client := range pending {
		if old := p.clients[name]; old != nil {
			replaced[name] = old
		}
		p.clients[name] = client
	}
	return closeClients(replaced)
}

// open 在初始化前检查工厂结果，避免在带类型 nil 的客户端上调用 Init。
func (p *RedisPool) open(ctx context.Context, cfg *Config) (IClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client := p.newClient()
	if isNilClient(client) {
		return nil, fmt.Errorf("Redis 客户端工厂未为 %q 创建客户端", cfg.DbName)
	}
	if err := client.Init(ctx, cfg); err != nil {
		return nil, fmt.Errorf("初始化 Redis 连接 %q 失败: %w", cfg.DbName, err)
	}
	return client, nil
}

// isNilClient 同时识别空接口和工厂返回的带类型 nil。
func isNilClient(client IClient) bool {
	if client == nil {
		return true
	}
	value := reflect.ValueOf(client)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// iChecker 允许适配器用独立时限探活，不要求旧客户端增加方法。
type iChecker interface {
	Check(ctx context.Context) error
}

// validateConfigs 在创建连接前拒绝空配置、缺少名称和批内重名。
func validateConfigs(cfgs []*Config) error {
	names := make(map[string]struct{}, len(cfgs))
	for i, cfg := range cfgs {
		if cfg == nil {
			return fmt.Errorf("第 %d 个 Redis 连接配置为空", i+1)
		}
		// 连接名称是连接的查找键，空或仅空白的名称无法形成可区分的注册项，必须在创建客户端前拒绝。
		if strings.TrimSpace(cfg.DbName) == "" {
			return fmt.Errorf("第 %d 个 Redis 连接配置缺少名称", i+1)
		}
		if _, exists := names[cfg.DbName]; exists {
			return fmt.Errorf("Redis 连接名称重复: %q", cfg.DbName)
		}
		names[cfg.DbName] = struct{}{}
	}
	return nil
}

// Check 检查当前已初始化的连接，无可用连接组时返回错误。
func (p *RedisPool) Check(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(p.clients) == 0 {
		return errors.New("Redis 连接池尚未初始化")
	}
	for name, client := range p.clients {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		if checker, ok := client.(iChecker); ok {
			err = checker.Check(ctx)
		} else {
			_, err = client.Ping(ctx)
		}
		if err != nil {
			return fmt.Errorf("Redis 连接 %q 未就绪: %w", name, err)
		}
	}
	return ctx.Err()
}

// Close 关闭全部客户端并清空连接池，返回汇总后的关闭错误。
func (p *RedisPool) Close() error {
	clients := p.clients
	p.clients = nil
	return closeClients(clients)
}

// closeClients 尽力关闭 clients 中的全部连接，按连接名称包装失败原因。
func closeClients(clients map[string]IClient) error {
	var failures []error
	for name, client := range clients {
		if err := client.Close(); err != nil {
			failures = append(failures, fmt.Errorf("关闭 Redis 连接 %q 失败: %w", name, err))
		}
	}
	return errors.Join(failures...)
}

// Get 返回指定名称的连接；名称未注册时返回 nil。
func (p *RedisPool) Get(name string) IClient {
	return p.clients[name]
}
