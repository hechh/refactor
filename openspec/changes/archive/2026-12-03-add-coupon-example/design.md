# 技术设计

## 背景与约束

仓库示例以「可直接运行、可单测」为标准，既有 `examples/order` 采用 domain / application / infrastructure / test 分层。本变更只涉及一个聚合与一个值对象，按领域规范不应为凑层数建立空目录。金额以最小货币单位整数表示，时间由调用方传入，领域层不读取系统时钟。

## 目标与非目标

**目标：**

- 用一个聚合演示职责边界：规则只涉及 `Coupon` 与订单金额值对象时，由聚合根裁决，不引入领域服务。
- 用可验证场景固定允许、拒绝与边界语义。

**非目标：**

- 不接入数据库、消息、时钟端口或 HTTP 入口。
- 不实现多券叠加、券模板、发放与退款流程。

## 设计决策

- **聚合裁决：** `(*Coupon).Redeem(orderAmount, now)` 是唯一裁决点，按「已使用 → 过期 → 币种 → 门槛」顺序检查；拒绝时先返回错误、不修改状态。核销会改变 `used`，因此接收者必须是指针。考虑过拆出 `DiscountPolicy` 领域服务，但规则不跨聚合，拆出会产生只转发判断的空壳层，故不采用。
- **值对象：** `Money` 封装「分 + 币种」，比较与相减仅允许同币种，不使用浮点。币种在存储前去除首尾空白并统一转为大写，空或仅空白拒绝，因此 `" CNY "`、`"cny"` 与 `"CNY"` 视为同一币种，避免核销时的字符串比较把同一币种判成不同；`Currency()` 返回归一后的币种。
- **聚合身份：** 示例不依赖券身份做任何判定，故 `Coupon` 不保存 `id`，避免不可观测的死状态；需要身份时由调用方另行持有。
- **券币种：** 券的币种取门槛币种；`NewCoupon` 拒绝门槛与面额币种不一致（配置错误，返回 `ErrInvalidCoupon`），核销时要求订单金额与门槛币种一致，避免不可比的两个币种被静默比较。
- **有效期：** 取半开区间 `[创建, expiresAt)`；`now` 等于到期时刻即拒绝，避免边界歧义。
- **结果对象：** 核销成功返回 `Redeemed{Discount, Payable}`，应付金额在聚合内计算，调用方不得自行推导。
- **公开 API：** `NewMoney(cents int64, currency string) (Money, error)`、`NewCoupon(threshold, faceValue Money, expiresAt time.Time) (Coupon, error)`、`(*Coupon) Redeem(orderAmount Money, now time.Time) (Redeemed, error)`、`(Coupon) Used() bool`、`(Money) Cents() int64`、`(Money) Currency() string`；错误变量 `ErrInvalidMoney`、`ErrInvalidCoupon`、`ErrCouponExpired`、`ErrCouponAlreadyUsed`、`ErrCurrencyMismatch`、`ErrOrderBelowThreshold`。
- **测试落位：** 本示例的黑盒用例属于模块级测试，按项目代码规范的默认规则集中放置。

## 风险与权衡

- 示例不涉及并发与持久化，不能证明真实存储语义 → 演示范围内接受，验收报告将其记为「不适用」并写明依据。
- 「面额不超过门槛」简化了券面额大于订单金额的退款场景 → 由构造校验排除，避免负应付金额。
