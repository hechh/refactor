# 技术设计

## 背景与约束

本变更只涉及一个聚合与一个内部记录类型；时间由调用方传入，领域层不读系统时钟；不引入第三方依赖与额外分层。变更动机见提案。

## 设计决策

- **聚合根：** `Store` 持有令牌映射，`Issue` 与 `Verify` 是唯一裁决点。`Issue` 依次校验标识非空、有效期大于零、标识未重复；`Verify` 依次校验存在、未过期、未使用。每个条件只出现一次。
- **有效期：** 只强制上界 `now < expiresAt`，`now` 等于到期时刻即拒绝；不实现 not-before 规则，调用方需提供单调递增的时间。
- **结果与错误：** `Verify` 成功返回 `nil` 并把令牌标记为已使用；拒绝返回对应错误，不修改状态。错误变量：`ErrInvalidTokenID`、`ErrInvalidTTL`、`ErrDuplicateToken`、`ErrTokenNotFound`、`ErrTokenExpired`、`ErrTokenAlreadyUsed`。
- **公开 API：** `NewStore() *Store`、`(*Store) Issue(id string, ttl time.Duration, now time.Time) error`、`(*Store) Verify(id string, now time.Time) error`。
- **测试落位：** 模块级黑盒用例集中放在 `examples/token/test/`。

## 风险与权衡

- 示例不涉及并发与持久化，不能证明真实存储语义 → 演示范围内接受，验收报告记为「不适用」。
- 错误只有哨兵值，不携带标识 → 示例范围内接受；调用方可持有标识。
