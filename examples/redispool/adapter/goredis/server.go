package goredis

import (
	"context"

	"github.com/go-redis/redis/v8"
)

// Pipeline 返回Pipeline
func (d *Client) Pipeline() redis.Pipeliner {
	return d.Client.Pipeline()
}

// TxPipeline 返回事务Pipeline
func (d *Client) TxPipeline() redis.Pipeliner {
	return d.Client.TxPipeline()
}

// Run 执行Lua脚本，直接返回 Redis 的结果和错误。
func (d *Client) Run(script *redis.Script, key string, values ...any) (any, error) {
	return script.Run(context.Background(), d.Client, []string{d.GetRealKey(key)}, values...).Result()
}

// ClusterNodes 获取集群节点信息
func (d *Client) ClusterNodes() (string, error) {
	return normalizeResult(d.Client.ClusterNodes(context.Background()).Result())
}

// Ping 检查连接
func (d *Client) Ping() (string, error) {
	return normalizeResult(d.Client.Ping(context.Background()).Result())
}

// Publish 发布消息到channel
func (d *Client) Publish(channel string, message any) (int64, error) {
	return normalizeResult(d.Client.Publish(context.Background(), d.GetRealKey(channel), message).Result())
}
