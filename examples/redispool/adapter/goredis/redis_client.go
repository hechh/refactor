package goredis

import (
	"context"
	"fmt"
	"hash/crc32"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/hechh/framework/pkg/redispool"
)

var _ redispool.IClient = (*Client)(nil)

// Client Redis客户端封装，组合go-redis.Client并添加key前缀支持
type Client struct {
	uuid uint32
	*redis.Client
	prefix string
}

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

func normalizeResult[T any](value T, err error) (T, error) {
	return value, handleRedisError(err)
}

func (d *Client) UniqueId() uint32 { return d.uuid }

// Init replaces the connection only after the new one answers Ping.
// Init and Close must not run concurrently with other calls on this client.
func (d *Client) Init(cfg *redispool.Config) error {
	if cfg == nil {
		return fmt.Errorf("redis: nil config")
	}
	next := redis.NewClient(redisOptions(cfg))
	ctx, cancel := context.WithTimeout(d.Ctx(), 5*time.Second)
	defer cancel()
	if err := next.Ping(ctx).Err(); err != nil {
		_ = next.Close()
		return fmt.Errorf("redis ping: %w", err)
	}

	previous := d.Client
	*d = Client{
		Client: next,
		uuid:   crc32.ChecksumIEEE([]byte(fmt.Sprintf("%s-%d", cfg.DbName, cfg.Db))),
		prefix: cfg.Prefix,
	}
	if previous != nil {
		_ = previous.Close()
	}
	return nil
}

func redisOptions(cfg *redispool.Config) *redis.Options {
	return &redis.Options{
		IdleTimeout:        1 * time.Minute,
		MinIdleConns:       100,
		DB:                 int(cfg.Db),
		ReadTimeout:        -1,
		WriteTimeout:       -1,
		Addr:               fmt.Sprintf("%s:%d", cfg.Ip, cfg.Port),
		Username:           cfg.User,
		Password:           cfg.Password,
		OnConnect:          func(ctx context.Context, cn *redis.Conn) error { return nil },
		MaxRetries:         3,
		MinRetryBackoff:    8 * time.Millisecond,
		MaxRetryBackoff:    512 * time.Millisecond,
		PoolSize:           200,
		MaxConnAge:         0,
		PoolTimeout:        4 * time.Second,
		IdleCheckFrequency: 1 * time.Minute,
	}
}

// Close 关闭连接，将redis.Nil转换为nil
func (d *Client) Close() error {
	if d.Client == nil {
		return nil
	}
	return handleRedisError(d.Client.Close())
}

// GetRealKey 获取带前缀的key（供各领域操作使用）
func (c *Client) GetRealKey(key string) string {
	if c.prefix == "" {
		return key
	}
	return c.prefix + "_" + key
}

func (d *Client) realKeys(keys []string) []string {
	prefixed := make([]string, len(keys))
	for i, key := range keys {
		prefixed[i] = d.GetRealKey(key)
	}
	return prefixed
}

// Ctx 返回默认context（供内部使用）
func (*Client) Ctx() context.Context { return context.Background() }
