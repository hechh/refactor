// Package redispool_test 以黑盒方式验证 RedisPool.Init 的连接名称校验与失败副作用。
// 测试使用进程内 miniredis 适配器隔离外部 Redis 服务，并记录客户端工厂的调用次数。
package redispool_test

import (
	"strings"
	"testing"

	"platform-admin/pkg/redispool"
	"platform-admin/pkg/redispool/adapter/miniredis"
)

const (
	_PRIMARY_NAME       = "primary"
	_MISSING_NAME       = "missing"
	_ERR_MISSING_NAME   = "连接配置缺少名称"
	_ERR_EMPTY_CONFIG   = "连接配置为空"
	_ERR_DUPLICATE_NAME = "连接名称重复"
)

// testPool 记录客户端工厂调用次数，并在用例结束时关闭池内全部连接。
type testPool struct {
	pool         *redispool.RedisPool
	factoryCalls int
}

// newTestPool 通过公开构造函数注入进程内 Redis 替身；调用计数用于断言拒绝前未创建任何客户端。
func newTestPool(t *testing.T) *testPool {
	t.Helper()
	tp := &testPool{}
	tp.pool = redispool.NewRedisPool(func() *miniredis.Client {
		tp.factoryCalls++
		return miniredis.New()
	})
	t.Cleanup(func() {
		if err := tp.pool.Close(); err != nil {
			t.Errorf("Close() error = %v; want nil", err)
		}
	})
	return tp
}

// assertInitError 校验 Init 返回值：wantSubstring 为空表示必须成功，否则必须返回包含该文本的错误。
func assertInitError(t *testing.T, err error, wantSubstring string) {
	t.Helper()
	if wantSubstring == "" {
		if err != nil {
			t.Errorf("Init() error = %v; want nil", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), wantSubstring) {
		t.Errorf("Init() error = %v; want error containing %q", err, wantSubstring)
	}
}

// assertPoolReady 断言指定名称均已注册且可 ping 通，同时 Check 认为整个池可用。
func assertPoolReady(t *testing.T, pool *redispool.RedisPool, names ...string) {
	t.Helper()
	ctx := t.Context()
	for _, name := range names {
		client := pool.Get(name)
		if client == nil {
			t.Errorf("Get(%q) = nil; want the initialized client", name)
			continue
		}
		reply, err := client.Ping(ctx)
		if err != nil || reply != "PONG" {
			t.Errorf("client %q Ping() = %q, %v; want %q, nil", name, reply, err, "PONG")
		}
	}
	if err := pool.Check(ctx); err != nil {
		t.Errorf("Check() error = %v; want nil", err)
	}
}

// assertPoolEmpty 断言池内没有任何可查询连接且尚未初始化，拒绝时全部名称都应不可见。
func assertPoolEmpty(t *testing.T, pool *redispool.RedisPool, names ...string) {
	t.Helper()
	ctx := t.Context()
	candidates := append([]string{"", _PRIMARY_NAME, _MISSING_NAME}, names...)
	seen := make(map[string]struct{}, len(candidates))
	for _, name := range candidates {
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		if got := pool.Get(name); got != nil {
			t.Errorf("Get(%q) = %v; want nil", name, got)
		}
	}
	if err := pool.Check(ctx); err == nil {
		t.Error("Check() error = nil; want non-nil for an empty pool")
	}
}

// Test_Init_ConfigValidation 用表驱动验证 BR-01 的合法注册、空/空白拒绝、nil 配置、
// 批内重名与空配置切片允许边界，并断言工厂调用次数和池状态。
func Test_Init_ConfigValidation(t *testing.T) {
	cases := []struct {
		name          string
		configs       []*redispool.Config
		wantErr       string
		wantCalls     int
		wantReady     []string
		wantAbsent    []string
		wantEmptyPool bool
	}{
		{
			name:       "[BR-01/AC-01] 合法名称初始化并注册连接",
			configs:    []*redispool.Config{{DbName: _PRIMARY_NAME}},
			wantCalls:  1,
			wantReady:  []string{_PRIMARY_NAME},
			wantAbsent: []string{_MISSING_NAME},
		},
		{
			name:      "[BR-01/AC-01] 同批多个合法名称全部注册",
			configs:   []*redispool.Config{{DbName: _PRIMARY_NAME}, {DbName: "replica"}},
			wantCalls: 2,
			wantReady: []string{_PRIMARY_NAME, "replica"},
		},
		{
			name:       "[BR-01/AC-01] 首尾有空白的名称按原名注册",
			configs:    []*redispool.Config{{DbName: "  " + _PRIMARY_NAME + "  "}},
			wantCalls:  1,
			wantReady:  []string{"  " + _PRIMARY_NAME + "  "},
			wantAbsent: []string{_PRIMARY_NAME},
		},
		{
			name:    "[BR-01/AC-02] 空字符串连接名称被拒绝",
			configs: []*redispool.Config{{DbName: ""}},
			wantErr: _ERR_MISSING_NAME,
		},
		{
			name:    "[BR-01/AC-02] 合法配置之后的空名称仍整批拒绝",
			configs: []*redispool.Config{{DbName: _PRIMARY_NAME}, {DbName: ""}},
			wantErr: _ERR_MISSING_NAME,
		},
		{
			name:    "[BR-01/AC-03] 仅空格的连接名称被拒绝",
			configs: []*redispool.Config{{DbName: "   "}},
			wantErr: _ERR_MISSING_NAME,
		},
		{
			name:    "[BR-01/AC-03] 仅制表符与换行的连接名称被拒绝",
			configs: []*redispool.Config{{DbName: "\t \n"}},
			wantErr: _ERR_MISSING_NAME,
		},
		{
			name:    "[BR-01/AC-03] 仅 Unicode 空白的连接名称被拒绝",
			configs: []*redispool.Config{{DbName: "\u3000\u00a0"}},
			wantErr: _ERR_MISSING_NAME,
		},
		{
			name:    "[BR-01/AC-05] nil 配置被拒绝",
			configs: []*redispool.Config{nil},
			wantErr: _ERR_EMPTY_CONFIG,
		},
		{
			name:    "[BR-01/AC-05] 合法配置之后的 nil 配置仍整批拒绝",
			configs: []*redispool.Config{{DbName: _PRIMARY_NAME}, nil},
			wantErr: _ERR_EMPTY_CONFIG,
		},
		{
			name:    "[BR-01/AC-06] 同批重名配置被拒绝",
			configs: []*redispool.Config{{DbName: _PRIMARY_NAME}, {DbName: _PRIMARY_NAME}},
			wantErr: _ERR_DUPLICATE_NAME,
		},
		{
			name: "[BR-01/AC-06] 合法配置之后的同批重名被拒绝",
			configs: []*redispool.Config{
				{DbName: _PRIMARY_NAME},
				{DbName: "replica"},
				{DbName: _PRIMARY_NAME},
			},
			wantErr: _ERR_DUPLICATE_NAME,
		},
		{
			name:          "[BR-01] 空配置切片直接成功",
			configs:       nil,
			wantEmptyPool: true,
		},
		{
			name:          "[BR-01] 非 nil 空配置切片直接成功",
			configs:       []*redispool.Config{},
			wantEmptyPool: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPool(t)
			err := tp.pool.Init(t.Context(), tc.configs...)

			assertInitError(t, err, tc.wantErr)
			if tp.factoryCalls != tc.wantCalls {
				t.Errorf("factory calls = %d; want %d", tp.factoryCalls, tc.wantCalls)
			}
			switch {
			case tc.wantErr != "":
				names := make([]string, 0, len(tc.configs))
				for _, cfg := range tc.configs {
					if cfg != nil {
						names = append(names, cfg.DbName)
					}
				}
				assertPoolEmpty(t, tp.pool, names...)
			case tc.wantEmptyPool:
				assertPoolEmpty(t, tp.pool)
			default:
				assertPoolReady(t, tp.pool, tc.wantReady...)
				for _, name := range tc.wantAbsent {
					if got := tp.pool.Get(name); got != nil {
						t.Errorf("Get(%q) = %v; want nil for an unregistered name", name, got)
					}
				}
			}
		})
	}
}

// Test_Init_RejectedConfigPreservesExistingConnection 验证整批校验先于任何客户端创建：
// 失败时工厂不被调用，已有连接不被关闭或替换，且仍可 Get 与读写。
func Test_Init_RejectedConfigPreservesExistingConnection(t *testing.T) {
	cases := []struct {
		name       string
		configs    []*redispool.Config
		wantErr    string
		wantAbsent []string
	}{
		{
			name:    "[BR-01/AC-04] 同名合法配置后跟空名称时保留已有连接",
			configs: []*redispool.Config{{DbName: _PRIMARY_NAME}, {DbName: ""}},
			wantErr: _ERR_MISSING_NAME,
		},
		{
			name:       "[BR-01/AC-04] 同名合法配置后跟空白名称时保留已有连接",
			configs:    []*redispool.Config{{DbName: _PRIMARY_NAME}, {DbName: " \t\n"}},
			wantErr:    _ERR_MISSING_NAME,
			wantAbsent: []string{" \t\n"},
		},
		{
			name:       "[BR-01/AC-04] 新合法连接与空名称同批时不注册新连接",
			configs:    []*redispool.Config{{DbName: "replica"}, {DbName: ""}},
			wantErr:    _ERR_MISSING_NAME,
			wantAbsent: []string{"replica"},
		},
		{
			name:    "[BR-01/AC-05] nil 配置失败时保留已有连接",
			configs: []*redispool.Config{{DbName: _PRIMARY_NAME}, nil},
			wantErr: _ERR_EMPTY_CONFIG,
		},
		{
			name:    "[BR-01/AC-06] 同批重名失败时保留已有连接",
			configs: []*redispool.Config{{DbName: _PRIMARY_NAME}, {DbName: _PRIMARY_NAME}},
			wantErr: _ERR_DUPLICATE_NAME,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp := newTestPool(t)
			ctx := t.Context()
			if err := tp.pool.Init(ctx, &redispool.Config{DbName: _PRIMARY_NAME}); err != nil {
				t.Fatalf("准备已有连接: Init() error = %v; want nil", err)
			}
			existing := tp.pool.Get(_PRIMARY_NAME)
			if existing == nil {
				t.Fatal("准备已有连接: Get(primary) = nil; want an initialized client")
			}
			const (
				markerKey   = "keep"
				markerValue = "still-there"
			)
			if err := existing.Set(ctx, markerKey, markerValue, 0); err != nil {
				t.Fatalf("准备已有连接: Set(%q) error = %v; want nil", markerKey, err)
			}
			callsBefore := tp.factoryCalls

			err := tp.pool.Init(ctx, tc.configs...)

			assertInitError(t, err, tc.wantErr)
			if tp.factoryCalls != callsBefore {
				t.Errorf("factory calls after rejected Init = %d; want unchanged %d", tp.factoryCalls, callsBefore)
			}
			if got := tp.pool.Get(_PRIMARY_NAME); got != existing {
				t.Errorf("Get(%q) = %v; want the existing client %v", _PRIMARY_NAME, got, existing)
			}
			reply, pingErr := existing.Ping(ctx)
			if pingErr != nil || reply != "PONG" {
				t.Errorf("existing client Ping() after rejected Init = %q, %v; want %q, nil", reply, pingErr, "PONG")
			}
			gotValue, getErr := existing.Get(ctx, markerKey)
			if getErr != nil || gotValue != markerValue {
				t.Errorf(
					"existing client Get(%q) after rejected Init = %q, %v; want %q, nil",
					markerKey, gotValue, getErr, markerValue,
				)
			}
			if err := tp.pool.Check(ctx); err != nil {
				t.Errorf("Check() after rejected Init error = %v; want nil", err)
			}
			names := append([]string{""}, tc.wantAbsent...)
			for _, name := range names {
				if got := tp.pool.Get(name); got != nil {
					t.Errorf("Get(%q) = %v; want nil after rejected Init", name, got)
				}
			}
		})
	}
}

// Test_Init_EmptyConfigSlicePreservesExistingConnection 验证 BR-01 明确允许的空配置切片边界：
// Init 直接成功且不调用工厂、不关闭或替换池内已有连接。
func Test_Init_EmptyConfigSlicePreservesExistingConnection(t *testing.T) {
	t.Run("[BR-01] 空配置切片直接成功且保留已有连接", func(t *testing.T) {
		tp := newTestPool(t)
		ctx := t.Context()
		if err := tp.pool.Init(ctx, &redispool.Config{DbName: _PRIMARY_NAME}); err != nil {
			t.Fatalf("准备已有连接: Init() error = %v; want nil", err)
		}
		existing := tp.pool.Get(_PRIMARY_NAME)
		if existing == nil {
			t.Fatal("准备已有连接: Get(primary) = nil; want an initialized client")
		}
		callsBefore := tp.factoryCalls

		if err := tp.pool.Init(ctx); err != nil {
			t.Errorf("Init() error = %v; want nil", err)
		}
		if tp.factoryCalls != callsBefore {
			t.Errorf("factory calls after empty Init = %d; want unchanged %d", tp.factoryCalls, callsBefore)
		}
		if got := tp.pool.Get(_PRIMARY_NAME); got != existing {
			t.Errorf("Get(%q) = %v; want the existing client %v", _PRIMARY_NAME, got, existing)
		}
		if reply, err := existing.Ping(ctx); err != nil || reply != "PONG" {
			t.Errorf("existing client Ping() after empty Init = %q, %v; want %q, nil", reply, err, "PONG")
		}
		if err := tp.pool.Check(ctx); err != nil {
			t.Errorf("Check() after empty Init error = %v; want nil", err)
		}
	})
}
