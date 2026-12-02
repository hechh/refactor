package mockredis

import (
	"fmt"
	"strconv"

	"github.com/alicebob/miniredis/v2"
	"github.com/hechh/framework/pkg/redispool"
	"github.com/hechh/framework/pkg/redispool/adapter/goredis"
)

var _ redispool.IClient = (*Client)(nil)

// Client owns a MiniRedis server and the connection that talks to it.
type Client struct {
	*goredis.Client
	miniredis *miniredis.Miniredis
}

func New() *Client {
	return new(Client)
}

// Init starts an isolated Redis server with the existing mock configuration.
// Init and Close must not run concurrently with other calls on this client.
func (m *Client) Init(_ *redispool.Config) error {
	next, err := startClient()
	if err != nil {
		return err
	}
	_ = m.Close()
	*m = next
	return nil
}

func startClient() (_ Client, err error) {
	server, err := miniredis.Run()
	if err != nil {
		return Client{}, err
	}
	defer func() {
		if err != nil {
			server.Close()
		}
	}()

	port, err := strconv.ParseUint(server.Port(), 10, 32)
	if err != nil {
		return Client{}, fmt.Errorf("mockredis: invalid server port: %w", err)
	}
	client := goredis.New()
	if err := client.Init(&redispool.Config{
		Ip:     server.Host(),
		Port:   uint32(port),
		Prefix: "mock",
	}); err != nil {
		return Client{}, err
	}
	return Client{Client: client, miniredis: server}, nil
}

func (m *Client) Close() error {
	if m.Client != nil {
		_ = m.Client.Close()
	}
	if m.miniredis != nil {
		m.miniredis.Close()
		m.miniredis = nil
	}
	return nil
}
