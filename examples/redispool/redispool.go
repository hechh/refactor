package redispool

import (
	"fmt"
	"sync"
)

// Config 数据库分片配置
type Config struct {
	DbName   string            `yaml:"dbname,omitempty"`   // 数据库名称
	Db       uint32            `yaml:"db,omitempty"`       // 数据库编号
	User     string            `yaml:"user,omitempty"`     // 数据库用户名
	Password string            `yaml:"password,omitempty"` // 数据库密码
	Ip       string            `yaml:"ip,omitempty"`       // 数据库IP地址
	Port     uint32            `yaml:"port,omitempty"`     // 数据库端口
	Prefix   string            `yaml:"prefix,omitempty"`   // key 前缀
	Slaves   map[int32]*Config `yaml:"slaves,omitempty"`   // 从库配置列表
}

// RedisPool owns its named clients. It must not be copied after first use.
type RedisPool struct {
	newClient func() IClient
	lifecycle sync.Mutex // serializes Init and Close, without blocking lookups
	mu        sync.RWMutex
	clients   map[string]IClient
}

// NewRedisPool takes a factory that returns a fresh client on every call.
func NewRedisPool[T IClient](factory func() T) *RedisPool {
	return &RedisPool{newClient: func() IClient { return factory() }}
}

// Init adds or replaces the specified clients together. If initialization fails,
// the previous set stays available. The pool can be initialized again after Close.
func (p *RedisPool) Init(cfgs map[string]*Config) error {
	if len(cfgs) == 0 {
		return nil
	}
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	if p.newClient == nil {
		return fmt.Errorf("redispool: client factory is not set")
	}

	ready := make(map[string]IClient, len(cfgs))
	for name, cfg := range cfgs {
		if cfg == nil {
			closeClients(ready)
			return fmt.Errorf("redispool: nil config for %q", name)
		}
		client := p.newClient()
		if err := client.Init(cfg); err != nil {
			closeClients(ready)
			return err
		}
		ready[name] = client
	}

	p.mu.Lock()
	if p.clients == nil {
		p.clients = make(map[string]IClient, len(ready))
	}
	for name, client := range ready {
		// Reuse the staging map to retain only the displaced clients for cleanup.
		ready[name], p.clients[name] = p.clients[name], client
	}
	p.mu.Unlock()
	closeClients(ready)
	return nil
}

// Close removes the clients from lookup and closes each of them once.
func (p *RedisPool) Close() {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	p.mu.Lock()
	clients := p.clients
	p.clients = nil
	p.mu.Unlock()
	closeClients(clients)
}

func closeClients(clients map[string]IClient) {
	for _, client := range clients {
		if client != nil {
			_ = client.Close()
		}
	}
}

// Get returns nil for an unavailable name. A returned client can later be
// closed by Close or by a successful Init replacing that name.
func (p *RedisPool) Get(name string) IClient {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.clients[name]
}
