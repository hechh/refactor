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
- `Init` and `Close` on the pool are serialized. Lookups can proceed during client startup and cleanup; publication and removal are the only steps that take the registry's write lock. The pool does not hold a lease on behalf of callers using clients returned by `Get`.
- Direct calls to an adapter's `Init` or `Close` must not overlap with other calls on that client.

## Adapter boundaries

- The pool depends on `IClient`, not on either adapter. `goredis` owns the Redis connection and verifies it with `PING` before replacing an existing connection. `mockredis` owns an isolated MiniRedis server and reuses `goredis` for commands with the fixed `mock` prefix.
- Wrapped commands apply the key prefix and treat `redis.Nil` as a missing value rather than an error. Scripts receive a prefixed key but return raw Redis results and errors. Pipelines do not automatically prefix keys.

## Migration

- Removed `Component`, `SetObject`, and the package-level `Get`. Decode configuration in the application, pass the named configs to `pool.Init`, and pass the pool to code that needs `pool.Get(name)`.
- Removed `Value`, `Message`, `NewValue`, `HASH`, `STRING`, `Load`, `Save`, and `SaveDirectly`. For bulk operations, encode or decode values in the caller and use the selected client's `MGet`/`MSet` or `HMGet`/`HMSet` methods directly. The pool no longer groups commands or manages change markers.
