// Package miniredis 为测试提供独立的 Redis 替身，不连接外部服务。
package miniredis

import (
	"context"
	"errors"
	"fmt"

	"github.com/alicebob/miniredis/v2"

	"platform-admin/pkg/redispool"
	"platform-admin/pkg/redispool/adapter/goredis"
)

// Client 复用生产适配器的命令语义；初始化和关闭必须与命令调用串行化。
type Client struct {
	*goredis.Client
	miniredis *miniredis.Miniredis
}

var _ redispool.IClient = (*Client)(nil)

// New 返回尚未启动测试服务的客户端，可用作 Redis 连接池的工厂。
func New() *Client {
	return new(Client)
}

// Init 忽略生产配置，创建独立的测试服务；启动失败时保留已有连接。
// 替换成功后若旧连接关闭失败，返回关闭错误，新连接仍然可用。
func (m *Client) Init(ctx context.Context, _ *redispool.Config) error {
	if m == nil {
		return errors.New("Redis 测试客户端不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	candidate, err := openClient(ctx)
	if err != nil {
		return err
	}

	previous := &Client{
		Client:    m.Client,
		miniredis: m.miniredis,
	}
	m.Client = candidate.Client
	m.miniredis = candidate.miniredis
	return previous.Close()
}

// openClient 在告知调用方新服务已就绪前，对测试服务和 Redis 连接负责。
func openClient(ctx context.Context) (ready *Client, err error) {
	server, err := miniredis.Run()
	if err != nil {
		return nil, fmt.Errorf("启动 Redis 测试服务失败: %w", err)
	}
	candidate := &Client{
		Client:    goredis.New(),
		miniredis: server,
	}
	defer func() {
		if ready == nil {
			// 初始化未完成，先关客户端再停服务，并保留初始失败与清理失败。
			err = errors.Join(err, candidate.Close())
		}
	}()

	if err := candidate.Client.Init(ctx, &redispool.Config{
		Addr:   server.Addr(),
		Prefix: "mock",
	}); err != nil {
		return nil, err
	}
	// 启动和探活都已完成，此时取消也不能发布新连接。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return candidate, nil
}

// Close 先释放 Redis 连接，再停止测试服务；重复关闭不报错。
func (m *Client) Close() error {
	if m == nil {
		return nil
	}
	if m.miniredis != nil {
		// 即使客户端关闭失败，也要停止本实例拥有的测试服务。
		defer m.miniredis.Close()
		m.miniredis = nil
	}
	if m.Client != nil {
		return m.Client.Close()
	}
	return nil
}
