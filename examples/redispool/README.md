# Redis pool example

This directory is a standalone Go module. It keeps the original package import path and the go-redis v8 API. Run these commands from this directory:

```sh
go test ./...
go test -race ./...
```

The `test` directory contains public-API regression tests. To also run the real-Redis scenario, set `REDISPOOL_REDIS_ADDR` to the address of an isolated Redis server, then run the same commands. The scenario uses independent clients and deletes the keys it creates.

## Lifecycle

- Construct a pool with `NewRedisPool(goredis.New)` or `NewRedisPool(mockredis.New)`. A factory must return a fresh client on every call. A client whose `Init` fails is responsible for releasing its own resources.
- `Init` stages all requested clients before publishing any. On success it adds or replaces the named clients without removing names omitted from the input. On failure it releases the staged clients and leaves the previous pool available.
- `Close` removes all names before closing the clients. A returned client remains usable only while its connection is open; replacement or close can invalidate it. `Init` can be called again after `Close`.
- `Component` decodes the `redispool` configuration section and publishes its pool to package-level `Get` only when initialization succeeds. Closing it unpublishes its own pool, without removing a different one.

## Batches

- Values are grouped by client, Redis command type, and group name. For hashes the group name is the Redis key; for strings it is the optional field supplied to `NewValue` (empty by default). Within a group the input order is preserved.
- `Save` only writes changed values; `SaveDirectly` writes all supplied values. Neither resets change markers. Serialization must succeed for all selected values before the first write.
- Groups execute in first-seen order and stop on the first error. They are not a transaction: a command error cannot undo earlier successful groups. `Load` checks the reply count before decoding a group and passes missing values to the decoder as `nil`.
- `mockredis` always starts an isolated server with its existing `mock` prefix. The go-redis adapter remains responsible for key prefixes and Redis error translation; raw scripts and pipelines retain their existing behavior.
