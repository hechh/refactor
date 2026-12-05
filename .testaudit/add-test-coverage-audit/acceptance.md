# add-test-coverage-audit 补测验收

## 验收标准

| 验收项 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 结果 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| R-01 订单创建 | 订单编号为空、客户编号为空、金额为零 | 返回 ErrInvalidOrder，订单为零值 | 不返回部分构造的订单 | `test/domain_guards_test.go::Test_NewOrder_RejectsInvalidInput` | 通过 |
| R-02 订单编号 | 空字符串、仅空白 | 返回 ErrInvalidOrderID，编号为零值 | 不产生非空编号 | `test/cancel_order_test.go::TestExecuteRejectsWithoutSavingOrPublishing/订单编号为空` | 通过 |
| R-03 客户编号 | 空字符串、仅空白 | 返回 ErrInvalidCustomerID，编号为零值 | 不产生非空编号 | `test/domain_guards_test.go::Test_NewCustomerID_RejectsBlank` | 通过 |
| R-04 金额 | 负数、币种为空、币种仅空白 | 返回 ErrInvalidMoney，金额为零值 | 不产生非法金额 | `test/domain_guards_test.go::Test_NewMoney_RejectsInvalidInput` | 通过 |
| R-05 客户创建 | 空客户编号、未知等级、空等级 | 分别返回 ErrInvalidCustomerID、ErrInvalidCustomerTier | 不返回部分构造的客户 | `test/domain_guards_test.go::Test_NewCustomer_RejectsInvalidInput` | 通过 |
| R-06 发货 | 已发货再发货、已取消后发货 | 返回 ErrOrderNotPending，状态保持不变 | 状态不得改变 | `test/domain_guards_test.go::Test_Ship_RejectsNonPendingOrder` | 通过 |
| R-07 取消 | 已取消订单、批准与状态不匹配 | 分别返回 ErrOrderAlreadyCancelled、ErrInvalidCancellationApproval | 状态保持不变 | `test/cancellation_policy_test.go::TestCancelRejectsSecondCancellation` 等 | 通过 |
| R-08 取消政策 | 跨客户、普通客户、超上限、币种不一致 | 返回对应哨兵错误 | 不返回批准 | `test/cancellation_policy_test.go::TestApproveOrderOfAnotherCustomerIsRejected` 等 | 通过 |
| R-09 只读访问器 | 订单金额、客户等级 | 返回构造时的契约字段 | 无 | `test/domain_guards_test.go::Test_OrderAndCustomer_ExposeContractFields` | 通过 |
| R-10 发布器 | 已取消事件、未知事件、已取消上下文 | 输出事件字段；取消上下文返回 context.Canceled 且无输出 | 取消上下文时不得输出 | `test/domain_guards_test.go::Test_ConsolePublisher_Publish` | 通过 |
| R-11 基准 | 取消资格裁决 | 记录本地基线，不设阈值 | 不把基准当正确性证据 | `test/domain_bench_test.go::BenchmarkCancellationPolicyApprove` | 通过（28.36 ns/op） |
| R-12 审计工具 | 未断言哨兵、零覆盖函数、验收标准不合格 | 输出 0 缺口并以退出码 0 结束 | 不修改源码与验收文件 | `testaudit -criteria acceptance.md` | 通过 |
| R-13 边界类别 | 集合、时间、并发、权限、规模 | 本变更不涉及，登记不适用 | 不杜撰场景 | - | 不适用；依据=示例订单模型无集合、时间窗口、并发、权限与规模边界 |
| R-14 边界类别 | 数值、字符串 | 零值金额、负数金额、空与仅空白文本有对应用例 | 不以空断言凑数 | `test/domain_guards_test.go::Test_NewOrder_RejectsInvalidInput` 等 | 通过 |

## 不适用与依据

- 集合、时间、并发、权限、规模：不适用的依据见 R-13；本技能与工具为单线程只读，示例模块不涉及这些边界。

## 执行证据

- **环境：** Go 1.27.0 windows/amd64；模块 `example.com/ddd/layering`，工作目录 `examples/order`。
- **命令与结果：**
  - `go test -race ./...` → 通过
  - `go test -coverprofile cover.out -coverpkg ./... ./...` → 通过，覆盖率 62.9%
  - `go run .agents/skills/test-coverage-audit/scripts/testaudit/main.go -dir examples/order -cover examples/order/cover.out -criteria .testaudit/add-test-coverage-audit/acceptance.md` → 缺口 0，退出码 0
  - `go test -run ^$ -bench . -benchmem ./test` → 28.36 ns/op，0 allocs/op
- **覆盖与边界：** 允许 5 / 拒绝 12 / 边界 4 / 依赖异常 3；并发、集合、时间、权限、规模不适用。

## 有效抽检

| 规则 | 改动点 | 对应用例是否失败 | 是否还原 |
| :--- | :--- | :--- | :--- |
| R-06 发货 | 状态判断取反 | 是 | 是 |
| R-01 订单创建 | 去掉客户编号校验 | 是 | 是 |

## 缺口与接受理由

- 无。

## 结论

- **整体结论：** 通过
- **证据强度：** 订单、客户、金额与取消政策的行为由进程内纯函数证明；SQLite、miniredis 相关结论不在本次范围。未验证项：无。
- 补测审计：规则 10/10，拒绝原因 14/14，零覆盖裁决点 0，基准 1；缺口 0
