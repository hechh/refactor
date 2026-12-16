// Package sqlite 为单元测试提供进程内数据库，不使用 MySQL 配置或外部服务。
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	gormsqlite "gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	sqlitedriver "modernc.org/sqlite"

	"platform-admin/pkg/database"
)

const (
	// 使用私有缓存，避免同一个进程内的多个客户端共享数据。
	_MEMORY_DSN = "file::memory:?cache=private&_pragma=foreign_keys(1)"
	// 探活有独立时限，避免在唯一连接被事务占用时无限等待。
	_CHECK_TIMEOUT = 5 * time.Second
)

// Client 使用独立的内存库，只适用于不依赖 MySQL 专有语义的测试。
type Client struct {
	current atomic.Pointer[connection]
}

var _ database.IClient = (*Client)(nil)

// connection 在发布后保持不可变；底层 SQL 连接由客户端统一关闭。
type connection struct {
	sqlDB  *sql.DB
	gormDB *gorm.DB
}

// New 返回尚未初始化的客户端，可替换 database.NewDBPool 的 MySQL 工厂。
func New() *Client {
	return new(Client)
}

// Init 忽略生产连接配置，创建空库；调用方负责建表和填充夹具。
// 初始化失败时保留旧库；成功替换后旧库中的数据随连接关闭而丢弃。
func (c *Client) Init(ctx context.Context, _ *database.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("初始化 SQLite 测试库失败: %w", err)
	}
	conn, err := openConnection(ctx)
	if err != nil {
		return err
	}
	return closeConnection(c.current.Swap(conn))
}

// openConnection 使用纯 Go 驱动，只在 GORM 和数据库均就绪后移交关闭责任。
func openConnection(ctx context.Context) (ready *connection, err error) {
	connector, err := sqlitedriver.NewConnector(_MEMORY_DSN)
	if err != nil {
		return nil, fmt.Errorf("创建 SQLite 测试库连接器失败: %w", err)
	}
	sqlDB := sql.OpenDB(connector)
	conn := &connection{sqlDB: sqlDB}
	defer func() {
		if ready == nil {
			// 初始化未移交连接，保留探测或装配错误，以及可能的关闭错误。
			err = errors.Join(err, closeConnection(conn))
		}
	}()

	// 每条物理连接都有独立内存库；保留一个空闲连接维持表和数据的生命周期。
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	conn.gormDB, err = gorm.Open(gormsqlite.New(gormsqlite.Config{Conn: sqlDB}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Discard,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化 GORM SQLite 会话失败: %w", err)
	}
	if err := conn.check(ctx); err != nil {
		return nil, err
	}
	return conn, nil
}

// DB 返回当前 GORM 入口；测试可用它建表，读写仍使用 database.Query[T]。
// 未初始化或已关闭时返回 nil。
func (c *Client) DB() *gorm.DB {
	if conn := c.current.Load(); conn != nil {
		return conn.gormDB
	}
	return nil
}

// Check 在有限时间内探活；未初始化或已关闭时返回连接不可用错误。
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

// check 保留调用方的取消语义，探活等待不会超过适配器的时限。
func (c *connection) check(ctx context.Context) error {
	probeCtx, cancel := context.WithTimeout(ctx, _CHECK_TIMEOUT)
	defer cancel()
	if err := c.sqlDB.PingContext(probeCtx); err != nil {
		return fmt.Errorf("探活 SQLite 测试库失败: %w", err)
	}
	if err := probeCtx.Err(); err != nil {
		return fmt.Errorf("探活 SQLite 测试库失败: %w", err)
	}
	return nil
}

// Close 释放当前内存库及其中的数据；重复调用不会产生错误。
func (c *Client) Close() error {
	return closeConnection(c.current.Swap(nil))
}

// closeConnection 也用于清理失败的初始化，不修改已经发布的连接。
func closeConnection(conn *connection) error {
	if conn == nil {
		return nil
	}
	if err := conn.sqlDB.Close(); err != nil {
		return fmt.Errorf("关闭 SQLite 测试库失败: %w", err)
	}
	return nil
}
