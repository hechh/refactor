package redispool_test

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/hechh/framework/pkg/redispool"
	"github.com/hechh/framework/pkg/redispool/adapter/goredis"
)

func TestRealRedisBatch(t *testing.T) {
	addr := os.Getenv("REDISPOOL_REDIS_ADDR")
	if addr == "" {
		t.Skip("set REDISPOOL_REDIS_ADDR to an isolated Redis server")
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("redispool-test-%d", time.Now().UnixNano())
	newClient := func(suffix string) *goredis.Client {
		client := goredis.New()
		if err := client.Init(&redispool.Config{Ip: host, Port: uint32(port), Prefix: prefix + suffix}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = client.Del("key", "bucket", "before", "wrongtype", "after")
			_ = client.Close()
		})
		return client
	}
	first, second := newClient("-first"), newClient("-second")
	t.Run("connection replacement", func(t *testing.T) {
		old := first.Client
		if err := first.Init(&redispool.Config{Ip: host, Port: uint32(port), Prefix: prefix + "-first"}); err != nil {
			t.Fatal(err)
		}
		if err := old.Ping(first.Ctx()).Err(); err == nil {
			_ = old.Close()
			t.Error("old Redis connection is still usable")
		}
		if pong, err := first.Ping(); err != nil || pong != "PONG" {
			t.Errorf("new connection: %q, %v", pong, err)
		}
	})
	t.Run("isolation", func(t *testing.T) { checkBatchIsolation(t, first, second) })
	t.Run("write error stops later groups without rollback", func(t *testing.T) {
		if err := first.Set("wrongtype", "existing", 0); err != nil {
			t.Fatal(err)
		}
		before := redispool.NewValue(first, &batchTestMessage{value: "committed"}, redispool.STRING, "before")
		wrong := redispool.NewValue(first, &batchTestMessage{value: "denied"}, redispool.HASH, "wrongtype", "field")
		after := redispool.NewValue(second, &batchTestMessage{value: "must not write"}, redispool.STRING, "after")
		if err := redispool.SaveDirectly(before, wrong, after); err == nil {
			t.Fatal("expected a Redis type error")
		}
		// Inspect from a separate connection rather than from the writing client.
		for key, want := range map[string]string{
			first.GetRealKey("before"): "committed", first.GetRealKey("wrongtype"): "existing",
		} {
			value, err := second.Client.Get(second.Ctx(), key).Result()
			if err != nil || value != want {
				t.Errorf("key %s = %q, %v; want %q", key, value, err, want)
			}
		}
		if count, err := second.Exists("after"); err != nil || count != 0 {
			t.Errorf("later key existence = %d, %v; want 0", count, err)
		}
	})
}
