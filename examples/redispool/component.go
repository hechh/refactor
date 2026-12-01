package redispool

import (
	"fmt"
	"log/slog"

	"gopkg.in/yaml.v3"
)

// Component adapts the application's configuration and publishes its pool.
// The caller must serialize changes to Object and calls to Init and Close.
type Component struct {
	Object *RedisPool
}

func (c *Component) Init(data map[string]any) error {
	cfg, err := decodeConfig(data)
	if err != nil {
		slog.Error("[redispool] 配置加载失败", "error", err)
		return err
	}
	if c.Object == nil {
		return fmt.Errorf("redispool: component has no pool")
	}
	if err := c.Object.Init(cfg); err != nil {
		slog.Error("[redispool] 初始化失败", "error", err)
		return err
	}
	SetObject(c.Object)
	slog.Info("[redispool] 初始化成功")
	return nil
}

func decodeConfig(data map[string]any) (map[string]*Config, error) {
	section, ok := data["redispool"]
	if !ok {
		return nil, fmt.Errorf("字段不存在, path:redispool")
	}
	encoded, err := yaml.Marshal(section)
	if err != nil {
		return nil, err
	}
	var cfg map[string]*Config
	if err := yaml.Unmarshal(encoded, &cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Component) Close() {
	if pool := c.Object; pool != nil {
		object.CompareAndSwap(pool, nil)
		pool.Close()
		c.Object = nil
	}
	slog.Info("[redispool] 关闭成功")
}
