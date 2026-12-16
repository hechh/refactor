package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"platform-admin/pkg/database"
)

// 连接探测默认只等 5 秒，避免不可达节点长期阻塞启动和健康检查。
const _DEFAULT_TIMEOUT = 5 * time.Second

// Client 持有一个 MySQL 连接池；关闭或替换不会改写已交给调用方的 GORM 会话。
type Client struct {
	current atomic.Pointer[connection]
}

var _ database.IClient = (*Client)(nil)

// connection 在发布后不可变，方便探活和查询读取一致的连接状态。
type connection struct {
	sqlDB   *sql.DB
	gormDB  *gorm.DB
	timeout time.Duration
}

// New 返回尚未连接的 MySQL 客户端，可直接用作连接池的工厂。
func New() *Client {
	return new(Client)
}

// Init 验证并探测新连接，成功后才替换旧连接；不执行迁移或业务 SQL。
// 旧连接关闭失败不会撤销已经生效的替换。
func (c *Client) Init(ctx context.Context, cfg *database.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("初始化 MySQL 连接失败: %w", err)
	}
	conn, err := openConnection(ctx, cfg)
	if err != nil {
		return err
	}
	return closeConnection(c.current.Swap(conn))
}

// openConnection 建连并探活，失败时只释放本次创建的 SQL 连接池。
func openConnection(ctx context.Context, cfg *database.Config) (ready *connection, err error) {
	timeout, err := connectionTimeout(cfg)
	if err != nil {
		return nil, err
	}
	driverConfig, err := mysqldriver.ParseDSN(cfg.DSN)
	if err != nil {
		// 驱动的解析错误可能原样包含连接串片段，不在错误中返回它。
		return nil, errors.New("MySQL DSN 格式无效")
	}
	if driverConfig.Timeout == 0 {
		// DSN 未指定拨号时限时沿用探活时限，避免后续建立新连接时无限等待。
		driverConfig.Timeout = timeout
	}
	connector, err := mysqldriver.NewConnector(driverConfig)
	if err != nil {
		return nil, fmt.Errorf("创建 MySQL 连接器失败: %w", err)
	}

	conn := &connection{
		sqlDB:   sql.OpenDB(connector),
		timeout: timeout,
	}
	defer func() {
		if ready == nil {
			// 失败时连接池仍归本函数所有，同时保留初始化及关闭失败的原因。
			err = errors.Join(err, closeConnection(conn))
		}
	}()

	sqlDB := conn.sqlDB
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	if cfg.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)

	if err := attachGORM(ctx, conn); err != nil {
		return nil, err
	}
	return conn, nil
}

// connectionTimeout 在实际拨号前拒绝无效的连接数和时长配置。
func connectionTimeout(cfg *database.Config) (time.Duration, error) {
	if cfg == nil || cfg.DSN == "" {
		return 0, errors.New("MySQL 连接配置必须提供 DSN")
	}
	if cfg.Timeout < 0 || cfg.ConnMaxLifetime < 0 || cfg.ConnMaxIdleTime < 0 {
		return 0, errors.New("MySQL 连接时长不能为负数")
	}
	if cfg.MaxOpenConns < 0 || cfg.MaxIdleConns < 0 {
		return 0, errors.New("MySQL 连接数不能为负数")
	}
	if cfg.MaxOpenConns > 0 && cfg.MaxIdleConns > cfg.MaxOpenConns {
		return 0, errors.New("MySQL 最大空闲连接数不能超过连接总数上限")
	}
	if cfg.Timeout == 0 {
		return _DEFAULT_TIMEOUT, nil
	}
	return cfg.Timeout, nil
}

// attachGORM 禁用驱动的无上下文探测，改为显式使用调用方的取消信号和超时。
func attachGORM(ctx context.Context, conn *connection) error {
	db, err := gorm.Open(gormmysql.New(gormmysql.Config{
		Conn:                      conn.sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Discard,
	})
	if err != nil {
		return fmt.Errorf("初始化 GORM MySQL 会话失败: %w", err)
	}
	conn.gormDB = db
	return conn.check(ctx)
}

// DB 返回当前连接的 GORM 入口；未初始化或已关闭时返回 nil。
func (c *Client) DB() *gorm.DB {
	if conn := c.current.Load(); conn != nil {
		return conn.gormDB
	}
	return nil
}

// Check 在配置的时限内探活，不开启新连接池，也不执行重试。
func (c *Client) Check(ctx context.Context) error {
	conn := c.current.Load()
	if conn == nil {
		return database.ErrConnectionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return conn.check(ctx)
}

// check 用带期限的 SQL Ping 验证连接，同时保留超时及取消的错误链。
func (c *connection) check(ctx context.Context) error {
	probeCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if err := c.sqlDB.PingContext(probeCtx); err != nil {
		return fmt.Errorf("MySQL 探活失败: %w", err)
	}
	if err := probeCtx.Err(); err != nil {
		return fmt.Errorf("MySQL 探活未完成: %w", err)
	}
	return nil
}

// Close 释放当前连接池；未初始化或重复关闭时返回 nil。
func (c *Client) Close() error {
	return closeConnection(c.current.Swap(nil))
}

// closeConnection 允许关闭未初始化的客户端，并为关闭失败附加上下文。
func closeConnection(conn *connection) error {
	if conn == nil {
		return nil
	}
	if err := conn.sqlDB.Close(); err != nil {
		return fmt.Errorf("关闭 MySQL 连接池失败: %w", err)
	}
	return nil
}
