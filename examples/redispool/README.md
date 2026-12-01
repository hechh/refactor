# Redis pool example

This standalone Go module provides a named `RedisPool` and two adapters: `goredis` for Redis and `mockredis` for an isolated MiniRedis server. The module import path and go-redis v8 client API are unchanged.

Run these commands from this directory:

```sh
go test ./...
go test -race ./...
```

## Lifecycle

- Construct a pool with `NewRedisPool(goredis.New)` or `NewRedisPool(mockredis.New)`. A factory must return a fresh client each time. A client whose `Init` fails must release its own resources.
- Pass a `map[string]*Config` to `pool.Init`. It initializes all requested clients before publishing any of them. On success it adds or replaces those names and leaves omitted names alone. On failure it closes the staged clients and keeps the previous pool available.
- Use `pool.Get(name)` to look up a client; an unknown name returns `nil`. Replacement or `pool.Close()` can invalidate a client returned earlier. `Close` removes all names from lookup before closing the clients, and the pool can be initialized again.
- The pool depends on `IClient`, not on either adapter. `goredis` applies key prefixes and translates `redis.Nil` for wrapped commands. Scripts receive a prefixed key but return raw Redis results and errors. Pipelines do not automatically prefix keys. `mockredis` always uses an isolated server and the `mock` prefix.

## Migration

- Removed `Component`, `SetObject`, and the package-level `Get`. Decode configuration in the application, pass the named configs to `pool.Init`, and pass the pool to code that needs `pool.Get(name)`.
- Removed `Value`, `Message`, `NewValue`, `HASH`, `STRING`, `Load`, `Save`, and `SaveDirectly`. For bulk operations, encode or decode values in the caller and use the selected client's `MGet`/`MSet` or `HMGet`/`HMSet` methods directly. The pool no longer groups commands or manages change markers.
