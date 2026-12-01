package redispool_test

import (
	"net"
	"testing"
	"time"

	"github.com/hechh/framework/pkg/redispool"
	"github.com/hechh/framework/pkg/redispool/adapter/mockredis"
)

func newMockClient(t *testing.T) *mockredis.Client {
	t.Helper()
	client := mockredis.New()
	if err := client.Init(&redispool.Config{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestBatchIsolatesClientsAndCommandTypes(t *testing.T) {
	first, second := newMockClient(t), newMockClient(t)
	if first.UniqueId() != second.UniqueId() {
		t.Fatal("test requires independent clients with the same legacy ID")
	}
	checkBatchIsolation(t, first, second)
}

func checkBatchIsolation(t *testing.T, first, second redispool.IClient) {
	t.Helper()
	messages := []*batchTestMessage{{value: "first"}, {value: "field value"}, {value: "second"}}
	values := []*redispool.Value{
		redispool.NewValue(first, messages[0], redispool.STRING, "key", "bucket"),
		redispool.NewValue(first, messages[1], redispool.HASH, "bucket", "field"),
		redispool.NewValue(second, messages[2], redispool.STRING, "key", "bucket"),
	}
	if err := redispool.SaveDirectly(values...); err != nil {
		t.Fatal(err)
	}
	for i, get := range []func() (string, error){
		func() (string, error) { return first.Get("key") },
		func() (string, error) { return first.HGet("bucket", "field") },
		func() (string, error) { return second.Get("key") },
	} {
		if got, err := get(); err != nil || got != messages[i].value {
			t.Fatalf("Redis value %d = %q, %v; want %q", i, got, err, messages[i].value)
		}
		messages[i].value = ""
	}
	if err := redispool.Load(values...); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"first", "field value", "second"} {
		if messages[i].value != want {
			t.Errorf("Load value %d = %q, want %q", i, messages[i].value, want)
		}
	}
}

func TestReinitReleasesPreviousConnectionAndServer(t *testing.T) {
	client := newMockClient(t)
	old := client.Client
	address := old.Options().Addr
	if err := client.Init(&redispool.Config{}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Ping(); err == nil {
		t.Error("old connection still works after successful reinitialization")
	}
	if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		_ = conn.Close()
		t.Error("previous MiniRedis server is still accepting connections")
	}
	if pong, err := client.Ping(); err != nil || pong != "PONG" {
		t.Errorf("new connection: %q, %v", pong, err)
	}
}
