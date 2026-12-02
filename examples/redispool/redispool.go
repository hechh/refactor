package redispool

import (
	"fmt"
	"sync"
)

// RedisPool owns its named clients. It must not be copied after first use.
type RedisPool struct {
	newClient   func() IClient
	lifecycleMu sync.Mutex // serializes initialization and resource cleanup
	clientsMu   sync.RWMutex
	clients     map[string]IClient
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
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	if p.newClient == nil {
		return fmt.Errorf("redispool: client factory is not set")
	}

	staged, err := p.stageClients(cfgs)
	if err != nil {
		closeClients(staged)
		return err
	}
	for _, client := range p.publishClients(staged) {
		_ = client.Close()
	}
	return nil
}

// stageClients returns only clients whose Init succeeded, even on failure.
// The factory's clients own their own cleanup on Init failure.
func (p *RedisPool) stageClients(cfgs map[string]*Config) (map[string]IClient, error) {
	staged := make(map[string]IClient, len(cfgs))
	for name, cfg := range cfgs {
		if cfg == nil {
			return staged, fmt.Errorf("redispool: nil config for %q", name)
		}
		client := p.newClient()
		if err := client.Init(cfg); err != nil {
			return staged, err
		}
		staged[name] = client
	}
	return staged, nil
}

// publishClients transfers the batch to the pool and returns the displaced clients.
func (p *RedisPool) publishClients(staged map[string]IClient) []IClient {
	p.clientsMu.Lock()
	defer p.clientsMu.Unlock()
	if p.clients == nil {
		p.clients = staged
		return nil
	}

	var displaced []IClient
	for name, client := range staged {
		if previous := p.clients[name]; previous != nil {
			displaced = append(displaced, previous)
		}
		p.clients[name] = client
	}
	return displaced
}

// Close removes the clients from lookup and closes each of them once.
func (p *RedisPool) Close() {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	p.clientsMu.Lock()
	clients := p.clients
	p.clients = nil
	p.clientsMu.Unlock()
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
	p.clientsMu.RLock()
	defer p.clientsMu.RUnlock()
	return p.clients[name]
}
