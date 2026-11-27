# Go DDD 案例：购物车聚合与一致性边界

本例对应 [ddd.md](../../ddd.md) 的“二、聚合与一致性边界”，使用 Go 标准库实现一个购物车聚合。重点不是展示数据库或 Web 框架，而是回答以下问题：

- 为什么购物车是聚合根？
- 为什么购物车条目不能由外部直接修改？
- 哪些状态必须在一次操作中保持一致？
- 为什么购物车只保存商品 ID，不保存商品聚合对象？

## 1. 业务规则

本例作出以下明确假设：

- 购物车是聚合根，外部只能通过它添加或移除商品。
- 相同商品重复添加时合并数量。
- 每次添加数量必须大于零。
- 一辆购物车最多包含 10 件商品。
- 商品总件数必须始终等于所有购物车条目数量之和。
- 购物车只保存 `ProductID`，商品名称、价格和库存属于商品聚合，不在本聚合中维护。

其中，“总件数不超过 10”以及“总件数等于各条目数量之和”必须在一次业务操作结束时同时成立，所以购物车条目与总件数属于同一个一致性边界。

## 2. 运行案例

在当前目录执行：

```powershell
go run ./cmd/demo
go test ./...
go test -race ./...
go vet ./...
```

示例输出：

```text
购物车 cart-001，总件数: 6
- 商品 book-001，数量: 3
- 商品 pen-001，数量: 3
添加被拒绝: 购物车商品总数不能超过 10
购物车 cart-001，总件数: 6
- 商品 book-001，数量: 3
- 商品 pen-001，数量: 3
```

最后一次尝试添加 5 件商品时，原购物车已有 6 件。聚合根拒绝 `6 + 5`，拒绝前后总件数仍为 6。

## 3. 代码结构

```text
example02/
  go.mod
  cmd/demo/main.go      组合并运行演示流程
  domain/cart.go        购物车聚合、内部实体、商品 ID 和业务规则
  domain/cart_test.go   聚合行为与不变量测试
  architecture_test.go 聚合封装边界检查
  README.md             设计讲解
```

这个案例只讲聚合边界，没有存取、事务或外部接口需求，因此不创建空的 `application` 和 `infrastructure` 目录。引入没有当前用途的层不会让聚合设计更正确。

建议按以下顺序阅读：

1. [演示入口](cmd/demo/main.go)
2. [Cart.AddItem](domain/cart.go)
3. [Cart.Items](domain/cart.go)
4. [领域测试](domain/cart_test.go)
5. [边界守卫](architecture_test.go)

## 4. 聚合边界

```mermaid
flowchart TB
    Caller[外部调用者] --> Root[Cart 聚合根]
    Root --> ItemA[cartItem 内部实体]
    Root --> ItemB[cartItem 内部实体]
    ItemA --> ProductIDA[ProductID 值对象]
    ItemB --> ProductIDB[ProductID 值对象]
    Product[商品聚合] -. 只通过 ID 关联 .-> ProductIDA
```

外部调用者只能访问 `Cart` 的公开方法：

```go
cart.AddItem(productID, quantity)
cart.RemoveItem(productID)
cart.TotalQuantity()
cart.Items()
```

内部的 `cartItem` 类型和 `Cart` 的全部字段都没有导出。外部无法获得内部条目的引用，也不能直接改写 `totalQuantity`。这使所有状态变化都必须经过聚合根。

## 5. 聚合根如何守护不变量

`AddItem` 的处理顺序是：

```text
校验商品 ID 和数量
    ↓
计算添加后是否超过 10 件
    ↓
合并已有条目，或创建内部条目
    ↓
同步更新 totalQuantity
```

容量校验发生在修改条目之前。因此校验失败时，条目和总件数都不会改变，不会出现“条目已经增加，但总件数没有更新”的中间结果。

调用者不能自己执行以下过程：

```go
// 本例没有暴露这种写法。
cart.Items[0].Quantity += 5
cart.TotalQuantity += 5
```

如果允许外部分别修改两个字段，它可能只完成其中一步，不变量便会失效。将操作集中在 `Cart.AddItem` 中，是聚合根作为一致性边界的实际作用。

## 6. 为什么返回快照

`Cart.Items()` 创建新的切片，并把每个内部条目转换成 `ItemSnapshot`：

```go
items := cart.Items()
```

调用者可以替换或丢弃这个切片中的元素，但不能影响购物车内部的 `cartItem`。快照的字段也不导出，只能通过 `ProductID()` 和 `Quantity()` 查询。

[快照测试](domain/cart_test.go) 验证了两件事：

- 获取快照后继续修改购物车，旧快照保持原值。
- 替换返回切片中的元素，不会修改聚合内部状态。

只返回切片本身的浅拷贝并不一定安全。如果切片元素包含 map、切片、指针或其他可变引用，还需要为这些字段建立真正的深拷贝或专门的只读表示。

## 7. 为什么跨聚合只保存 ID

购物车需要知道“添加的是哪种商品”，所以保存 `ProductID`。它不需要维护商品名称、价格、库存等商品聚合状态。

如果购物车直接持有可变的 `Product` 对象，会产生几个问题：

- 购物车和商品的事务边界混在一起。
- 修改库存时可能被迫保存购物车。
- 多辆购物车可能持有同一商品的不同内存副本。
- 无法明确商品状态究竟由哪个聚合负责。

因此本例使用具有值相等语义的 `ProductID` 建立关联。需要商品信息时，应由应用用例分别查询相应聚合或读取查询模型，而不是让购物车聚合拥有商品聚合。

## 8. 可检验的原则

| 原则 | 代码证据 | 测试证据 |
| --- | --- | --- |
| 聚合根是唯一修改入口 | `Cart` 字段和 `cartItem` 均不导出 | [边界守卫](architecture_test.go) 检查 `Cart` 没有公开字段 |
| 聚合不暴露内部集合 | `Items()` 构造独立的 `ItemSnapshot` 切片 | `TestItemsReturnsIndependentSnapshot` |
| 不变量由聚合根维护 | `AddItem` 同时维护条目和总件数 | `TestCartMaintainsQuantityInvariant` |
| 拒绝操作不产生部分修改 | 容量判断先于状态写入 | `TestCartRejectsCapacityViolationWithoutChangingState` |
| 跨聚合只通过 ID 引用 | 内部条目只包含 `ProductID` 和数量 | 代码审查可直接检查 `cartItem` 字段 |

## 9. 范围与取舍

- 本例没有仓储，所以没有证明数据库事务、并发更新或持久化映射的正确性。
- `Cart` 不是并发安全对象；同一个实例应在一个用例中由单一执行流修改。
- 如果多请求并发修改同一购物车，需要在仓储层增加版本检查、事务或其他并发控制，并使用真实存储验证。
- “最多 10 件”是教学用业务规则，不应被误认为通用电商规则。
- `ProductID` 使用字符串，仅用于突出跨聚合引用；实际系统可根据统一语言选择 UUID、数字或其他标识形式。
