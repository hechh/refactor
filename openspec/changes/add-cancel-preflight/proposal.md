# 取消预检

## Why

前端在用户点击「取消订单」前需要知道这单能不能取消。现在只有真正提交取消才会得到结果：拒绝要等到写库、发事件之后才能看到，用户白填一次表单，运营侧也缺少一个只读的资格查询入口。

## What Changes

- 新增应用用例 `PreviewCancellation`：按订单号加载订单与客户，复用 `CancellationPolicy` 裁决，返回当前是否可取消。
- 预检只读：不写库、不发事件、不改变订单状态，不引入事务。
- 输入与依赖错误沿用既有哨兵：`ErrInvalidOrderID`、`ErrOrderNotFound`、`ErrCustomerNotFound`，由应用层包装中文上下文；拒绝沿用 `ErrCancellationNotAllowed` 与 `ErrCurrencyMismatch`。

### 能力清单

- **新增能力**：`order-cancellation-preview`，对应 `specs/order-cancellation-preview/spec.md`。

## 影响范围

- 新增 `examples/order/application/preview_cancellation.go` 与对应测试。
- `domain`、`CancelOrder` 用例与既有契约不变；不影响既有取消流程。

## 边界与契约影响声明

- **裁决点：** 取消资格仍由 `CancellationPolicy.Approve` 唯一裁决；预检只调用，不复制等级、金额上限或状态判断。
- **职责与依赖：** 应用层依赖领域端口，不依赖基础设施；不新增依赖，不改依赖方向。
- **一致性与副作用：** 只读用例；拒绝与允许都不写库、不发事件、不改状态；无事务边界。
- **歧义与假设：** 预检结果只代表执行时刻；并发下正式取消仍以 `CancelOrder` 的结果为准，预检不提供占位或锁。
