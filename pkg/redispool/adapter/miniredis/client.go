package miniredis

import (
	"context"
	"errors"
	"fmt"

	"github.com/alicebob/miniredis/v2"

	"platform-admin/pkg/redispool"
	"platform-admin/pkg/redispool/adapter/goredis"
)

// Client 是 miniredis 测试适配器：实现 redispool.IClient，并为每个实例启动隔离的 mock 服务。
type Client struct {
	*goredis.Client
	miniredis *miniredis.Miniredis
}

var _ redispool.IClient = (*Client)(nil)

// New 返回尚未启动 mock 服务的客户端。
func New() *Client {
	return new(Client)
}

// Init 启动并探活一个隔离的 mock 服务，忽略生产配置；启动失败不替换原客户端。
func (m *Client) Init(ctx context.Context, _ *redispool.Config) error {
	if m == nil {
		return errors.New("miniredis client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	server, err := miniredis.Run()
	if err != nil {
		return fmt.Errorf("start miniredis: %w", err)
	}
	client := goredis.New()
	if err := client.Init(ctx, &redispool.Config{
		Addr:   server.Addr(),
		Prefix: "mock",
	}); err != nil {
		server.Close()
		return err
	}
	if err := ctx.Err(); err != nil {
		defer server.Close()
		return errors.Join(err, client.Close())
	}

	previous := *m
	m.Client = client
	m.miniredis = server
	return previous.Close()
}

// Close 释放 Redis 客户端与 mock 服务。
func (m *Client) Close() error {
	if m.miniredis != nil {
		defer m.miniredis.Close()
		m.miniredis = nil
	}
	if m.Client != nil {
		return m.Client.Close()
	}
	return nil
}
