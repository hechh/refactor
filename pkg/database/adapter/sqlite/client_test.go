package sqlite_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"platform-admin/pkg/database"
	"platform-admin/pkg/database/adapter/sqlite"
)

const _TEST_DB_NAME = "test"

type testRecord struct {
	ID   int    // 记录主键
	Name string // 记录名称
}

// newTestPool 通过公开工厂创建独立库；建表只用于测试夹具。
func newTestPool(t *testing.T) *database.DBPool {
	t.Helper()
	pool := database.NewDBPool(sqlite.New)
	// 即使生产 DSN 无效，替代适配器也必须能启动自己的内存库。
	if err := pool.Init(t.Context(), &database.Config{DbName: _TEST_DB_NAME, DSN: "not-a-dsn"}); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	client := pool.Get(_TEST_DB_NAME)
	if client == nil || client.DB() == nil {
		t.Fatalf("Init() did not register a ready client for %q", _TEST_DB_NAME)
	}
	if err := client.DB().WithContext(t.Context()).AutoMigrate(&testRecord{}); err != nil {
		t.Fatalf("AutoMigrate() error = %v", err)
	}
	return pool
}

func records(t *testing.T, pool *database.DBPool) gorm.Interface[testRecord] {
	t.Helper()
	query, err := database.Query[testRecord](pool, _TEST_DB_NAME)
	if err != nil {
		t.Fatalf("Query(%q) error = %v", _TEST_DB_NAME, err)
	}
	return query
}

// Test_Query_CRUD 验证替换连接工厂后无需改变 GORM 泛型读写入口。
func Test_Query_CRUD(t *testing.T) {
	ctx := t.Context()
	query := records(t, newTestPool(t))
	row := testRecord{Name: "O'Reilly"}
	if err := query.Create(ctx, &row); err != nil || row.ID <= 0 {
		t.Fatalf("Create(%+v) error = %v, want a generated ID", row, err)
	}
	got, err := query.Where("name = ?", row.Name).First(ctx)
	if err != nil || got != row {
		t.Fatalf("First(%q) = %+v, %v; want %+v, nil", row.Name, got, err, row)
	}

	affected, err := query.Where("id = ?", row.ID).Update(ctx, "name", "")
	if err != nil || affected != 1 {
		t.Fatalf("Update(%d) = %d, %v; want 1, nil", row.ID, affected, err)
	}
	got, err = query.Where("id = ?", row.ID).First(ctx)
	if err != nil || got != (testRecord{ID: row.ID}) {
		t.Fatalf("First(%d) after update = %+v, %v; want an empty name", row.ID, got, err)
	}

	affected, err = query.Where("id = ?", row.ID).Delete(ctx)
	if err != nil || affected != 1 {
		t.Fatalf("Delete(%d) = %d, %v; want 1, nil", row.ID, affected, err)
	}
	if _, err := query.Where("id = ?", row.ID).First(ctx); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("First(%d) after delete error = %v; want ErrRecordNotFound", row.ID, err)
	}
}

// Test_Init_IsolatesSameName 证实不同测试可复用相同的连接名而不会共享数据。
func Test_Init_IsolatesSameName(t *testing.T) {
	first := records(t, newTestPool(t))
	second := records(t, newTestPool(t))
	row := testRecord{Name: "first-only"}
	if err := first.Create(t.Context(), &row); err != nil {
		t.Fatalf("Create(%+v) error = %v", row, err)
	}
	if _, err := second.Where("id = ?", row.ID).First(t.Context()); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("First(%d) on second pool error = %v; want ErrRecordNotFound", row.ID, err)
	}
}

// Test_Init_ReplacesOnlyOnSuccess 检查取消后仍能访问旧数据，成功重建则得到空库。
func Test_Init_ReplacesOnlyOnSuccess(t *testing.T) {
	pool := newTestPool(t)
	ctx := t.Context()
	client := pool.Get(_TEST_DB_NAME)
	before := client.DB()
	want := testRecord{Name: "keep"}
	if err := records(t, pool).Create(ctx, &want); err != nil {
		t.Fatalf("Create(%+v) error = %v", want, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := client.Init(canceled, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Init(canceled) error = %v; want context.Canceled", err)
	}
	got, err := records(t, pool).First(ctx)
	if err != nil || got != want || client.DB() != before {
		t.Fatalf("after canceled Init: First() = %+v, %v; want old connection and %+v", got, err, want)
	}

	if err := client.Init(ctx, nil); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if after := client.DB(); after == nil || after == before ||
		after.WithContext(ctx).Migrator().HasTable(&testRecord{}) {
		t.Error("after successful Init: want a new database without the fixture table")
	}
}

// Test_Check_LifecycleAndCancellation 验证探活状态及关闭后不再返回 GORM 句柄。
func Test_Check_LifecycleAndCancellation(t *testing.T) {
	client := sqlite.New()
	if err := client.Check(nil); !errors.Is(err, database.ErrConnectionUnavailable) || client.DB() != nil {
		t.Errorf("before Init: Check() = %v, DB() = %v; want unavailable and nil", err, client.DB())
	}
	if err := client.Init(nil, nil); err != nil {
		t.Fatalf("Init(nil, nil) error = %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	if err := client.Check(nil); err != nil {
		t.Errorf("Check(nil) error = %v; want nil", err)
	}
	expired, cancel := context.WithDeadline(t.Context(), time.Time{})
	defer cancel()
	if err := client.Check(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Check(expired) error = %v; want context.DeadlineExceeded", err)
	}
	db := client.DB()
	if db == nil {
		t.Fatal("DB() after Init = nil; want a GORM handle")
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("DB().DB() error = %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := client.Check(nil); !errors.Is(err, database.ErrConnectionUnavailable) || client.DB() != nil {
		t.Errorf("after Close: Check() = %v, DB() = %v; want unavailable and nil", err, client.DB())
	}
	if err := sqlDB.PingContext(t.Context()); err == nil {
		t.Error("underlying SQL pool still responds after Close()")
	}
}

// Test_DB_RollsBack 验证在同一事务句柄上执行的泛型写入可随事务回滚。
func Test_DB_RollsBack(t *testing.T) {
	pool := newTestPool(t)
	ctx := t.Context()
	abort := errors.New("测试主动回滚")
	err := pool.Get(_TEST_DB_NAME).DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := gorm.G[testRecord](tx).Create(ctx, &testRecord{Name: "rollback"}); err != nil {
			return fmt.Errorf("事务内写入夹具: %w", err)
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatalf("Transaction() error = %v; want %v", err, abort)
	}
	if _, err := records(t, pool).First(ctx); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("First() after rollback error = %v; want ErrRecordNotFound", err)
	}
}

// Test_Query_ConcurrentWrites 使用屏障令多个调用共享同一连接池，检查所有写入可见。
func Test_Query_ConcurrentWrites(t *testing.T) {
	query := records(t, newTestPool(t))
	// 若连接未释放，给等待单一物理连接的操作设定退出期限。
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const WORKERS = 8
	var group sync.WaitGroup
	start := make(chan struct{})
	for id := 1; id <= WORKERS; id++ {
		group.Go(func() {
			<-start
			if err := query.Create(ctx, &testRecord{ID: id}); err != nil {
				t.Errorf("Create(%d) error = %v", id, err)
			}
		})
	}
	close(start)
	group.Wait()
	rows, err := query.Order("id").Find(ctx)
	if err != nil || len(rows) != WORKERS {
		t.Fatalf("Find() = %d rows, %v; want %d rows", len(rows), err, WORKERS)
	}
	for i, row := range rows {
		if row.ID != i+1 {
			t.Errorf("rows[%d].ID = %d; want %d", i, row.ID, i+1)
		}
	}
}
