# add-cancel-preflight 验收清单

来源：`openspec/changes/add-cancel-preflight/` 的 proposal、design、specs 与 tasks；入口为 `examples/order` 模块的 `./test` 包。

## 验收清单

| 验收项 | 场景 | 预期结果 | 禁止的副作用 | 包 | 测试选择器 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| A-01 待发货订单预检 | 订单存在且待发货 | 返回可取消，订单号回显 | 不写库、状态不变 | ./test | TestPreviewCancellationPendingOrderIsAllowed |
| A-02 已发货普通客户预检 | 已发货 + 普通等级 | 返回 ErrCancellationNotAllowed 与零值结果 | 不写库、状态不变 | ./test | TestPreviewCancellationRejectsShippedStandardCustomer |
| A-03 空白订单号 | 订单号为三个空格 | 返回 ErrInvalidOrderID | 不访问仓储 | ./test | TestPreviewCancellationRejectsBlankOrderID |
| A-04 订单不存在 | 订单号合法但仓储无此单 | 返回 ErrOrderNotFound 与零值结果 | 不写库 | ./test | TestPreviewCancellationRejectsMissingOrder |
| A-05 客户不存在 | 订单存在但客户缺失 | 返回 ErrCustomerNotFound 与零值结果 | 状态不变、不写库 | ./test | TestPreviewCancellationRejectsMissingCustomer |
| A-06 已取消订单预检 | 订单已取消 | 返回 ErrCancellationNotAllowed 与零值结果 | 状态保持已取消、不写库 | ./test | TestPreviewCancellationRejectsCancelledOrder |
| A-07 已发货金牌客户等于上限 | 金额恰好等于政策上限 | 返回可取消 | 不写库、状态保持已发货 | ./test | TestPreviewCancellationAllowsShippedGoldAtLimit |
| A-08 币种不一致 | 订单 USD、政策 CNY | 返回 ErrCurrencyMismatch 与零值结果 | 不写库 | ./test | TestPreviewCancellationRejectsCurrencyMismatch |

## 不适用

- **并发**：预检只读且不持有共享状态，无并发窗口；依据：设计「只读保证」。
- **集合、时间、权限、规模**：本用例不涉及分页、时钟、角色与批量；依据：规格只定义单订单查询。
- **性能基准**：无时延或吞吐指标，未触及锁、批量、序列化；不满足基准的任一触发条件。
- **事件副作用**：预检的构造函数不接受发布器，事件路径不可达；以依赖注入面证明，无需运行时断言。

## 执行记录

```
ID                         结果      选择器
A-01 待发货订单预检          通过      TestPreviewCancellationPendingOrderIsAllowed
A-02 已发货普通客户预检       通过      TestPreviewCancellationRejectsShippedStandardCustomer
A-03 空白订单号              通过      TestPreviewCancellationRejectsBlankOrderID
A-04 订单不存在              通过      TestPreviewCancellationRejectsMissingOrder
A-05 客户不存在              通过      TestPreviewCancellationRejectsMissingCustomer
A-06 已取消订单预检          通过      TestPreviewCancellationRejectsCancelledOrder
A-07 已发货金牌客户等于上限    通过      TestPreviewCancellationAllowsShippedGoldAtLimit
A-08 币种不一致              通过      TestPreviewCancellationRejectsCurrencyMismatch
合计：8 行，通过 8，失败 0，未验证 0
```

## 验收证据报告

- **整体结论：** 通过
- **执行环境：** Go 1.27.0 windows/amd64；工作目录 `examples/order`（模块 `example.com/ddd/layering`）
- **执行命令与结果：**
  - `go test -race -count=1 ./...` → 通过（1.7s）
  - `go test -coverprofile cover.out -coverpkg ./... ./...` → 覆盖率 65.6%
  - `go run .agents/skills/unit-testing/scripts/runaccept/main.go -index examples/order/test/add-cancel-preflight.acceptance.md -dir examples/order` → 8 行全部通过，退出码 0
- **场景覆盖：** 允许 2（含边界 1）/ 拒绝 6（含输入非法 1、依赖缺失 2、状态不允许 1、政策拒绝 2）；未覆盖：无。
- **边界走查：** 数值阈值恰好相等已覆盖（A-07）；字符串空与仅空白已覆盖（A-03）；集合、时间、并发、权限、规模不适用，依据见「不适用」。
- **并发与基准：** 并发不适用（只读、无共享状态）；基准不适用（无性能指标）。
- **必测项明细：** A-01 至 A-08 全部通过，明细见执行记录。
- **补测计划：** 无
- **证据强度：** 全部为进程内单元测试，无数据库、缓存或外部服务依赖；「预检不发布事件」由构造参数不含发布器保证，属结构性证据，不做运行时断言。
