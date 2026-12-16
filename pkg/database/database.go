package database

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrConnectionUnavailable 表示指定连接未注册，或其客户端已关闭。
var ErrConnectionUnavailable = errors.New("数据库连接不可用")

// Config 配置一个命名连接；连接名称独立于 DSN 中的实际库名。
type Config struct {
	DbName string `yaml:"dbname,omitempty"` // 连接池中的注册名称
	DSN    string `yaml:"dsn,omitempty"`    // 驱动连接串，可能包含凭据

	Timeout         time.Duration `yaml:"timeout,omitempty"`            // 探活超时，0 使用适配器默认值
	MaxOpenConns    int           `yaml:"max_open_conns,omitempty"`     // 0 表示不限制连接总数
	MaxIdleConns    int           `yaml:"max_idle_conns,omitempty"`     // 0 保留 database/sql 的默认空闲连接上限
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime,omitempty"`  // 0 表示不按使用寿命回收
	ConnMaxIdleTime time.Duration `yaml:"conn_max_idle_time,omitempty"` // 0 表示不按空闲时间回收
}

// IClient 是连接池与适配器之间的生命周期契约。
// Init 失败时由适配器清理本次创建的连接；注册后，DB、Check 和 Close 须支持并发调用。
type IClient interface {
	Init(ctx context.Context, cfg *Config) error
	Check(ctx context.Context) error
	Close() error
	DB() *gorm.DB
}

// DBPool 按名称管理数据库客户端。替换或关闭连接前，应先停止向受影响的连接发起新操作。
type DBPool struct {
	newClient func() IClient
	mu        sync.RWMutex
	clients   map[string]IClient
}

// NewDBPool 创建空连接池；factory 每次须返回独立的未连接客户端，并支持并发调用。
func NewDBPool[T IClient](factory func() T) *DBPool {
	pool := &DBPool{}
	if factory != nil {
		pool.newClient = func() IClient { return factory() }
	}
	return pool
}

// Init 在全部新连接就绪后一次性注册或替换它们。失败或取消时保留已有连接。
// 如果成功替换后关闭旧连接失败，返回关闭错误，但新连接仍然可用。
func (p *DBPool) Init(ctx context.Context, cfgs ...*Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("初始化数据库连接池失败: %w", err)
	}
	if len(cfgs) == 0 {
		return nil
	}
	if p.newClient == nil {
		return errors.New("数据库客户端工厂未配置")
	}
	if err := validateConfigs(cfgs); err != nil {
		return err
	}

	pending := make(map[string]IClient, len(cfgs))
	for _, cfg := range cfgs {
		client, err := p.open(ctx, cfg)
		if err != nil {
			// 当前客户端负责清理自身；池负责释放此前已就绪的新连接。
			return errors.Join(err, closeClients(pending))
		}
		pending[cfg.DbName] = client
	}
	if err := ctx.Err(); err != nil {
		// 已就绪的连接尚未注册，取消时仍由本批负责释放。
		return errors.Join(fmt.Errorf("注册数据库连接失败: %w", err), closeClients(pending))
	}
	return closeClients(p.replace(pending))
}

// validateConfigs 在打开任何连接之前拒绝空配置、空名称和批内重名。
func validateConfigs(cfgs []*Config) error {
	names := make(map[string]struct{}, len(cfgs))
	for i, cfg := range cfgs {
		// 名称用来查找连接，空名称无法作为稳定的连接标识。
		if cfg == nil || strings.TrimSpace(cfg.DbName) == "" {
			return fmt.Errorf("第 %d 个数据库连接配置缺少名称", i+1)
		}
		if _, exists := names[cfg.DbName]; exists {
			return fmt.Errorf("数据库连接名称重复: %q", cfg.DbName)
		}
		names[cfg.DbName] = struct{}{}
	}
	return nil
}

// open 用单独的客户端尝试连接，避免失败影响同名的旧客户端。
func (p *DBPool) open(ctx context.Context, cfg *Config) (IClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("初始化数据库连接 %q 失败: %w", cfg.DbName, err)
	}
	client := p.newClient()
	if isNilClient(client) {
		return nil, fmt.Errorf("数据库客户端工厂未为 %q 创建客户端", cfg.DbName)
	}
	if err := client.Init(ctx, cfg); err != nil {
		return nil, fmt.Errorf("初始化数据库连接 %q 失败: %w", cfg.DbName, err)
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

// replace 只在锁内更新索引；释放被替换连接的操作由调用方在锁外执行。
func (p *DBPool) replace(pending map[string]IClient) map[string]IClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.clients == nil {
		p.clients = make(map[string]IClient, len(pending))
	}
	replaced := make(map[string]IClient)
	for name, client := range pending {
		if old, exists := p.clients[name]; exists {
			replaced[name] = old
		}
		p.clients[name] = client
	}
	return replaced
}

// Get 返回已注册的客户端；连接名称不存在时返回 nil。
func (p *DBPool) Get(name string) IClient {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.clients[name]
}

// Check 探测当前快照中的所有连接；空池、取消或任一连接不可用时返回错误。
func (p *DBPool) Check(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("检查数据库连接池失败: %w", err)
	}
	clients := p.snapshot()
	if len(clients) == 0 {
		return errors.New("数据库连接池尚未初始化")
	}
	for name, client := range clients {
		if err := client.Check(ctx); err != nil {
			return fmt.Errorf("数据库连接 %q 未就绪: %w", name, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("检查数据库连接池失败: %w", err)
	}
	return nil
}

// snapshot 保证探活期间不持锁，避免数据库延迟阻塞池的其他调用。
func (p *DBPool) snapshot() map[string]IClient {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return maps.Clone(p.clients)
}

// Close 注销并关闭当前全部连接；重复关闭空池不会产生错误。
func (p *DBPool) Close() error {
	// 先在锁内注销连接，再在锁外释放，避免关闭连接阻塞其他池操作。
	p.mu.Lock()
	clients := p.clients
	p.clients = nil
	p.mu.Unlock()
	return closeClients(clients)
}

// closeClients 尽力关闭全部客户端，即使其中一个关闭失败也继续清理。
func closeClients(clients map[string]IClient) error {
	var failures []error
	for name, client := range clients {
		if err := client.Close(); err != nil {
			failures = append(failures, fmt.Errorf("关闭数据库连接 %q 失败: %w", name, err))
		}
	}
	return errors.Join(failures...)
}

// Query 为指定连接创建 GORM 泛型查询入口；执行查询时由调用方传入上下文。
// 事务内应使用 gorm.G[T](tx)，避免重新从池中取连接而绕开事务。
func Query[T any](pool *DBPool, name string, opts ...clause.Expression) (gorm.Interface[T], error) {
	if pool == nil {
		return nil, fmt.Errorf("%w: %q", ErrConnectionUnavailable, name)
	}
	client := pool.Get(name)
	if client == nil {
		return nil, fmt.Errorf("%w: %q", ErrConnectionUnavailable, name)
	}
	db := client.DB()
	if db == nil {
		return nil, fmt.Errorf("%w: %q", ErrConnectionUnavailable, name)
	}
	return gorm.G[T](db, opts...), nil
}
