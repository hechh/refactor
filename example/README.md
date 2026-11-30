# Go DDD 案例：分层与依赖方向

本案例通过“取消订单”用例展示以下设计要求：

- 领域层是业务规则的权威来源。
- 聚合根守护自身不变量。
- 值对象封装值语义和合法性。
- 领域服务处理跨聚合的纯业务规则。
- 应用层只编排“接收请求 → 加载聚合 → 调用领域 → 保存 → 发布事件 → 返回结果”。
- 基础设施实现内层定义的契约，具体实现只在组合根中装配。

案例只使用 Go 标准库，没有单元测试文件。`go test ./...` 仅用于编译检查所有包。

## 1. 运行案例

在当前目录执行：

```powershell
go run ./cmd/demo
```

实际输出：

```text
发布事件 order.cancelled：订单=order-pending，客户=customer-standard-1，金额=8000 CNY
取消 order-pending 成功：状态=cancelled
发布事件 order.cancelled：订单=order-gold，客户=customer-gold，金额=8000 CNY
取消 order-gold 成功：状态=cancelled
取消 order-standard 失败：判断取消资格: 当前客户等级或订单状态不允许取消
```

三个场景分别证明：

1. 普通客户可以取消待发货订单。
2. 金牌客户可以取消金额不超过上限的已发货订单。
3. 普通客户不能取消已发货订单，失败后不会保存，也不会发布事件。

## 2. 代码结构

```text
分层与依赖方向/
  go.mod
  cmd/demo/main.go
  application/cancel_order.go
  domain/
    value_objects.go
    customer.go
    order.go
    cancellation_policy.go
    events.go
    repositories.go
  infrastructure/
    memory/repositories.go
    events/console_publisher.go
```

| 层 | 职责 | 本案例中的实现 |
| --- | --- | --- |
| `domain` | 业务状态、业务规则、不变量、值对象、领域服务、领域事件和仓储契约 | 订单、客户、金额、取消政策、取消批准、订单取消事件 |
| `application` | 用例流程编排 | 接收命令、加载两个聚合、调用领域、保存、发布事件、返回结果 |
| `infrastructure` | 实现存储和事件发布等技术能力 | 内存仓储和控制台事件发布器 |
| `cmd/demo` | 组合根和程序入口 | 创建具体实现、构造领域政策、注入应用服务、运行示例 |

## 3. 依赖方向

```mermaid
flowchart LR
    Main[cmd/demo<br/>组合根] --> App[application<br/>取消订单用例]
    Main --> Domain[domain<br/>业务模型]
    Main --> Memory[infrastructure/memory<br/>内存仓储]
    Main --> Events[infrastructure/events<br/>事件发布器]
    App --> Domain
    Memory --> Domain
    Events --> App
    Events --> Domain
```

箭头表示源码的 `import` 方向：

- `domain` 只导入 Go 标准库，不知道应用层和基础设施层。
- `application` 只依赖 `domain`，不知道内存仓储和控制台发布器。
- `infrastructure/memory` 实现领域层定义的仓储接口。
- `infrastructure/events` 实现应用层定义的事件发布端口。
- `cmd/demo` 是组合根，只有它知道并选择所有具体实现。

运行时，应用层会通过接口调用内存仓储和控制台发布器。运行时调用外层对象，并不意味着应用层源码依赖外层包。

## 4. 领域层是业务规则的权威来源

本案例的业务规则只有一份，全部位于 `domain`：

| 业务规则 | 权威实现位置 |
| --- | --- |
| 订单必须具有订单 ID、客户 ID 和大于零的金额 | `NewOrder` |
| 只有待发货订单可以发货 | `Order.Ship` |
| 取消必须具有与订单当前状态匹配的批准 | `Order.Cancel` |
| 待发货订单允许取消 | `CancellationPolicy.Approve` |
| 已发货订单只有金牌客户且金额不超过上限才能取消 | `CancellationPolicy.Approve` |
| 金额只能与同币种金额比较 | `Money.LessThanOrEqual` |

应用层没有读取订单状态、客户等级或金额来重写这些规则。假如“白金客户可以取消更高金额的订单”，应修改领域政策，而不是在 HTTP Handler、应用服务或仓储中增加判断。

这就是“领域层是业务规则的权威来源”：无论将来从命令行、HTTP、定时任务还是消息消费者发起取消，都必须经过同一套领域行为。

## 5. 聚合根守护不变量

`Order` 是订单聚合根。它的字段全部不导出，外部不能执行以下操作：

```go
order.status = domain.Cancelled
```

订单只能通过具有业务含义的方法变更：

```go
order.Ship()
event, err := order.Cancel(approval)
```

`Order` 守护两个核心不变量：

1. 只有待发货订单可以进入已发货状态。
2. 订单取消必须持有 `CancellationPolicy` 签发、且与订单当前 ID、客户、状态和金额完全匹配的 `CancellationApproval`。

`CancellationApproval` 的字段不导出，应用层不能自行构造有效批准。批准中保存决策时的订单快照；如果批准后订单状态或金额发生变化，`Order.Cancel` 会拒绝旧批准。

因此，领域服务负责“是否允许”，聚合根仍负责“是否能把自己安全地变更到目标状态”。领域服务不会绕过聚合根直接改写订单。

## 6. 值对象封装值语义

本案例包含三个值对象：

### `OrderID`

封装订单身份，拒绝空字符串。仓储使用 `OrderID` 作为键，不会把订单 ID 与其他字符串参数混用。

### `CustomerID`

封装客户身份。订单只保存 `CustomerID`，不持有另一个可变的 `Customer` 聚合对象。

### `Money`

金额由最小货币单位和币种共同组成：

```go
money, err := domain.NewMoney(8_000, "CNY")
```

`Money` 的字段不导出，创建后不能被外部原地修改。它负责：

- 拒绝负金额和空币种。
- 保证金额比较时币种一致。
- 以“金额 + 币种”的全部属性表达值相等语义。

如果直接使用 `int64`，调用者无法判断 `8000` 表示分、元、美元还是人民币；值对象把这些语义和约束放回领域模型。

## 7. 领域服务处理跨聚合的纯规则

取消资格同时取决于两个聚合：

- 订单聚合提供订单状态、所属客户和金额。
- 客户聚合提供客户等级。

把这条规则放进 `Order`，订单就必须了解整个客户对象；放进 `Customer`，客户又必须了解订单状态和金额。因此使用 `CancellationPolicy` 领域服务：

```go
approval, err := policy.Approve(order, customer)
```

它是“纯规则”，因为它只完成以下工作：

- 接收已经加载的领域对象。
- 读取订单和客户状态。
- 根据业务规则返回批准或领域错误。

它不做以下工作：

- 不访问订单仓储或客户仓储。
- 不修改订单或客户。
- 不开启事务。
- 不发布消息。
- 不依赖应用层或基础设施层。

同样的订单、客户和政策输入会得到同样的决策结果，因此这项跨聚合规则可以脱离数据库和消息系统独立运行。

## 8. 应用层负责编排

`CancelOrder.Execute` 完整体现了应用用例的六个步骤。

### 第一步：接收请求

```go
orderID, err := domain.NewOrderID(command.OrderID)
```

应用层接收 `CancelOrderReq`，并在边界处把基础字符串转换成领域值对象。

### 第二步：加载聚合

```go
order, err := useCase.orders.Get(ctx, orderID)
customer, err := useCase.customers.Get(ctx, order.CustomerID())
```

应用层决定用例需要加载哪些聚合。领域服务不自行查询仓储，因此其业务判断不包含 IO。

### 第三步：调用领域对象完成业务操作

```go
approval, err := useCase.policy.Approve(order, customer)
event, err := order.Cancel(approval)
```

应用层只安排调用顺序。能否取消由领域服务决定，状态能否安全改变由聚合根决定。

### 第四步：保存

```go
if err := useCase.orders.Save(ctx, order); err != nil {
    // 返回保存错误
}
```

领域操作成功后，应用层保存已经满足不变量的订单聚合。

### 第五步：发布事件

```go
if err := useCase.events.Publish(ctx, event); err != nil {
    // 返回发布错误
}
```

`Order.Cancel` 在完成状态变更后产生 `OrderCancelled`。应用层负责安排发布，领域层不知道消息队列或控制台。

### 第六步：返回结果

```go
return CancelOrderRsp{
    OrderID: order.ID().String(),
    Status:  string(order.Status()),
}, nil
```

入口层获得用例结果，不需要直接读取仓储内部数据。

完整调用链如下：

```text
CancelOrderReq
    ↓
构造 OrderID
    ↓
OrderRepository.Get
    ↓
CustomerRepository.Get
    ↓
CancellationPolicy.Approve
    ↓
Order.Cancel
    ↓
OrderRepository.Save
    ↓
EventPublisher.Publish
    ↓
CancelOrderRsp
```

应用层中的 `if err != nil` 是流程控制，不是业务规则。它只决定某一步失败后停止执行；它没有判断 `OrderStatus`、`CustomerTier` 或金额上限。

## 9. 基础设施只实现技术细节

### 内存仓储

`infrastructure/memory` 使用 map 实现：

- `domain.OrderRepository`
- `domain.CustomerRepository`

它只处理数据读取和保存，不判断订单能否取消。

### 事件发布器

`infrastructure/events` 实现 `application.EventPublisher`，把领域事件输出到控制台。将来替换成消息队列时，只需增加新的端口实现并在组合根切换装配。

具体实现通过编译期断言证明自己满足内层契约：

```go
var _ domain.OrderRepository = (*OrderRepository)(nil)
var _ application.EventPublisher = ConsolePublisher{}
```

## 10. 为什么接口放在不同层

仓储接口表达聚合的存取契约，所以本案例将它们放在 `domain`。事件发布是取消用例完成后需要的外部能力，所以 `EventPublisher` 由实际使用它的 `application` 定义。

两者遵循同一个原则：

> 接口属于需要该能力的内层，具体实现属于基础设施层。

这比规定“所有接口必须放在领域层”更准确。

## 11. 教学边界

为了让分层调用清晰，本案例使用“先保存订单，再调用发布器”的直接流程。它没有解决数据库提交成功但消息发布失败时的一致性问题。

生产系统需要可靠事件投递时，通常应当：

1. 在同一数据库事务中保存订单和 Outbox 记录。
2. 事务提交后，由独立发布器读取 Outbox。
3. 发布失败时重试。
4. 消费者根据事件 ID 做幂等处理。

此外，本案例的内存仓储只适合串行演示，不证明数据库事务、并发控制或消息可靠性。案例的目标是清楚展示职责和依赖方向，而不是模拟完整生产基础设施。

## 12. 编译检查

案例按要求不包含单元测试。可以运行以下命令检查全部包能够编译并通过静态分析：

```powershell
go test ./...
go vet ./...
```

`go test ./...` 会为每个包显示 `[no test files]`，这表示包编译成功且目录中没有测试文件。
