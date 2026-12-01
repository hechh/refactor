package redispool_test

import (
	"errors"
	"testing"

	"github.com/hechh/framework/pkg/redispool"
)

type poolTestClient struct {
	redispool.IClient
	init   func(*redispool.Config) error
	closed int
}

func (c *poolTestClient) Init(cfg *redispool.Config) error { return c.init(cfg) }
func (c *poolTestClient) Close() error                     { c.closed++; return nil }

func TestPoolFailedInitKeepsPublishedClients(t *testing.T) {
	failure := errors.New("init failed")
	old := &poolTestClient{init: func(*redispool.Config) error { return nil }}
	created := []*poolTestClient{old}
	attempt := 0
	pool := redispool.NewRedisPool(func() *poolTestClient {
		if attempt == 0 {
			attempt++
			return old
		}
		attempt++
		client := &poolTestClient{init: func(*redispool.Config) error {
			if attempt == 3 {
				return failure
			}
			return nil
		}}
		created = append(created, client)
		return client
	})
	if err := pool.Init(map[string]*redispool.Config{"old": {}}); err != nil {
		t.Fatal(err)
	}
	if err := pool.Init(map[string]*redispool.Config{"one": {}, "two": {}}); !errors.Is(err, failure) {
		t.Fatalf("Init: got %v, want %v", err, failure)
	}
	if pool.Get("old") != old || old.closed != 0 || pool.Get("one") != nil || pool.Get("two") != nil {
		t.Fatalf("rollback changed published clients: old close count %d", old.closed)
	}
	if created[1].closed != 1 || created[2].closed != 0 {
		t.Fatalf("close counts: initialized %d, failed %d", created[1].closed, created[2].closed)
	}
	pool.Close()
}

func TestPoolPublishesOnlyInitializedClients(t *testing.T) {
	entered, proceed := make(chan struct{}), make(chan struct{})
	old := &poolTestClient{init: func(*redispool.Config) error { return nil }}
	first := &poolTestClient{init: func(*redispool.Config) error { return nil }}
	blocked := &poolTestClient{init: func(*redispool.Config) error {
		close(entered)
		<-proceed
		return nil
	}}
	clients := []*poolTestClient{old, first, blocked}
	pool := redispool.NewRedisPool(func() *poolTestClient {
		client := clients[0]
		clients = clients[1:]
		return client
	})
	if err := pool.Init(map[string]*redispool.Config{"old": {}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- pool.Init(map[string]*redispool.Config{"old": {}, "new": {}}) }()
	<-entered
	duringOld, duringNew := pool.Get("old"), pool.Get("new")
	close(proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if duringOld != old || duringNew != nil {
		t.Error("Get observed a partially initialized batch")
	}
	if pool.Get("old") == nil || pool.Get("old") == old || pool.Get("new") == nil || old.closed != 1 {
		t.Errorf("replacement not published or old client not closed (count %d)", old.closed)
	}
	pool.Close()
	pool.Close()
	if pool.Get("old") != nil || pool.Get("new") != nil || first.closed != 1 || blocked.closed != 1 {
		t.Errorf("close did not detach and close each client once: %d, %d", first.closed, blocked.closed)
	}
}

func TestComponentPublishesAndUnpublishesOwnPool(t *testing.T) {
	redispool.SetObject(nil)
	t.Cleanup(func() { redispool.SetObject(nil) })
	makeComponent := func() (*redispool.Component, *poolTestClient) {
		client := &poolTestClient{init: func(cfg *redispool.Config) error {
			if cfg.Db != 2 || cfg.Prefix != "test" || cfg.Slaves[1].Db != 3 {
				t.Errorf("unexpected decoded config: %+v", cfg)
			}
			return nil
		}}
		return &redispool.Component{Object: redispool.NewRedisPool(func() *poolTestClient { return client })}, client
	}
	first, firstClient := makeComponent()
	second, secondClient := makeComponent()
	if err := first.Init(map[string]any{}); err == nil || redispool.Get("main") != nil {
		t.Fatalf("missing configuration published a pool or returned no error: %v", err)
	}
	cfg := map[string]any{"redispool": map[string]any{"main": map[string]any{
		"db": 2, "prefix": "test", "slaves": map[int]any{1: map[string]any{"db": 3}},
	}}}
	if err := first.Init(cfg); err != nil || redispool.Get("main") != firstClient {
		t.Fatalf("first pool not published: %v", err)
	}
	if err := second.Init(cfg); err != nil || redispool.Get("main") != secondClient {
		t.Fatalf("second pool not published: %v", err)
	}
	first.Close()
	if redispool.Get("main") != secondClient || firstClient.closed != 1 {
		t.Error("closing former component disturbed the active pool")
	}
	second.Close()
	if redispool.Get("main") != nil || secondClient.closed != 1 {
		t.Error("closing active component did not unpublish its clients")
	}
}
