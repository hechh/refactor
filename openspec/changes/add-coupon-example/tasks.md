# 任务清单

## 1. 模块与领域类型

### Task 1: 模块与领域类型

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。当前上下文已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、2 项：`Coupon` 聚合根与 `Money` 值对象是唯一类型入口，`domain` 包只依赖标准库；本任务不实现核销规则，不引入领域服务、应用层或基础设施层。
**执行约束：** 每条业务规则只保留一处权威实现，不得擅自改变事务边界或失败语义。默认用进程内单元测试或测试替身验证；真实组件集成测试仅在用户明确要求时执行。缺少证据的必测项记为「未验证」；纯文档任务仅检查内容、链接与格式。
**上下文与交接：** 先读本变更的 proposal.md、design.md 与 specs/coupon-discount/spec.md；从项目根目录的 `examples/coupon` 执行命令；在 tasks.md 的「契约验证清单」回填实际环境、命令、结果与状态。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 1.1 创建独立模块元数据与 `domain/money.go`、`domain/coupon.go` 的类型、构造与查询方法；在 `examples/coupon/test/` 增加构造校验用例；从 `examples/coupon` 运行 `go test ./...` 通过。
- [x] 1.2 用 `go doc -all ./domain` 核对公开 API 与 design.md 一致，并用 `go list -m all` 确认无第三方依赖。

## 2. 核销规则

### Task 2: 核销规则

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1–2.3、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。当前上下文已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、3 项：核销的全部拒绝条件只在 `Coupon.Redeem` 裁决一次，拒绝路径不修改 `used`；不新增金额或时间的第二处判断。
**执行约束：** 每条业务规则只保留一处权威实现，不得擅自改变事务边界或失败语义。默认用进程内单元测试或测试替身验证；真实组件集成测试仅在用户明确要求时执行。缺少证据的必测项记为「未验证」；纯文档任务仅检查内容、链接与格式。
**上下文与交接：** 输入为本变更的 proposal.md、design.md、specs/coupon-discount/spec.md 与 Task 1 产物；从项目根目录的 `examples/coupon` 执行命令；回填本任务文档的契约验证清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 2.1 实现 `Coupon.Redeem` 与 `Redeemed`，按规格顺序裁决已使用、过期、币种与门槛；在 `examples/coupon/test/` 增加允许、每个拒绝原因、边界与重复使用用例；从 `examples/coupon` 运行 `go test ./...` 通过。
- [x] 2.2 运行 `go vet ./...` 与 `go test -count=1 ./...`；核对每个拒绝用例同时断言券未使用，且未引入第二处裁决。

## 3. 验收核对

### Task 3: 核对验收证据

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–7 与 `.agents/rules/test-standards.md` §2.3、§3、§6；涉及边界评审时适用 `.agents/rules/domain-driven-design.md` §四。当前上下文已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只汇总与核对已有证据，不承接前序任务应完成的测试；不修改契约或实现。
**执行约束：** 每条业务规则只保留一处权威实现，不得擅自改变事务边界或失败语义。默认用进程内单元测试或测试替身验证；真实组件集成测试仅在用户明确要求时执行。缺少证据的必测项记为「未验证」；纯文档任务仅检查内容、链接与格式。
**上下文与交接：** 核对本变更的 proposal.md、design.md、specs/coupon-discount/spec.md、完整契约验证清单及其引用的实际证据；在 tasks.md 的「验收证据报告」填写结论。证据缺口退回对应任务补齐；整体结论不是「通过」时本任务保持未完成。

- [x] 3.1 逐项核对契约清单与实际证据，填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 门槛核销 | 金额达到门槛、恰好等于门槛、低于门槛 | 达标与相等时返回应付与优惠金额；低于门槛返回门槛不足错误 | 拒绝时不返回核销结果，券保持未使用 | 2.1；`test/redemption_test.go` 的 `TestRedeemReturnsDiscountAndPayable`、`TestRedeemRejectsOrderBelowThreshold` | 实测：2026-12-03 Windows/amd64、go1.27.0，在 `examples/coupon` 执行 `go test -count=1 ./...` 通过（`ok example.com/coupon/test`）；`go vet ./...` 退出码 0 |
| 有效期 | 到期前、等于到期时刻 | 到期前继续判定；等于到期时刻返回已过期错误 | 拒绝时券保持未使用 | 2.1；`test/redemption_test.go` 的 `TestRedeemAcceptsOneNanosecondBeforeExpiry`、`TestRedeemRejectsExpiredCoupon` | 实测：2026-12-03 Windows/amd64、go1.27.0，`go test -count=1 ./...` 通过；半开区间边界（到期前一纳秒、恰好到期、到期后 1 秒）均有断言 |
| 单次使用 | 首次核销、重复核销 | 首次成功并置为已使用；重复返回重复使用错误 | 重复核销不返回应付与优惠金额，状态不变 | 2.1；`test/redemption_test.go` 的 `TestRedeemRejectsSecondUse`、`TestRedeemChecksRejectionReasonsInSpecifiedOrder` | 实测：2026-12-03 Windows/amd64、go1.27.0，`go test -count=1 ./...` 通过；重复核销用例同时断言零值结果与券仍为已使用 |
| 面额与币种 | 面额不大于零、面额超过门槛、门槛与面额币种不一致、币种空白与大小写归一、订单币种不一致 | 构造返回配置无效错误；核销返回币种不一致错误 | 拒绝创建时不产生可用券；拒绝核销时券保持未使用 | 1.1、2.1；`test/coupon_test.go` 构造用例与 `test/redemption_test.go` 的 `TestRedeemRejectsCurrencyMismatch`、`TestRedeemReturnsDiscountAndPayable` 的小写币种子用例 | 实测：2026-12-03 Windows/amd64、go1.27.0，`go test -count=1 ./...` 通过；构造拒绝（面额为零、超过门槛一分、门槛/面额币种不一致）与核销币种拒绝均有断言；`NewMoney("cny")`、`NewMoney(" cny ")` 归一为 `CNY`，小写订单币种对 `CNY` 券核销成功 |
| 模块与公开 API | 独立模块解析、公开符号与设计一致、无第三方依赖 | 模块可测试；签名与设计一致；依赖仅标准库 | 不扩大公开面，不引用其他示例 | 1.2；`go doc -all ./domain`、`go list -m all` | 实测：2026-12-03 Windows/amd64、go1.27.0，`go doc -all ./domain` 公开符号与 design.md 一致（含 `Redeem`/`Redeemed` 与四个核销错误），`go list -m all` 仅输出 `example.com/coupon`，`go mod tidy -diff` 退出码 0 |

## 验收证据报告

### 验收证据报告

- **整体结论：** 通过
- **执行环境：** Windows 10.0.19045 / amd64，Go 1.27.0；未启动真实服务、数据库或中间件。
- **执行命令与结果：**
  - `go test -count=1 ./...`（在 `examples/coupon`）→ 通过（13 个测试函数、23 个子用例，0 失败）
  - `go test -race -count=1 ./...` → 通过（`ok example.com/coupon/test`，1.703s）
  - `go vet ./...` → 退出码 0；`gofmt -l .` → 无输出；`go mod tidy -diff` → 退出码 0
  - `go doc -all ./domain` → 公开符号与 design.md 一致；`go list -m all` → 仅 `example.com/coupon`
- **场景覆盖：** 规格 9 个场景全部有用例（允许 3 / 拒绝 6）；边界覆盖门槛 -1、恰好等于、+1、应付为零、到期前 1 纳秒、到期时刻、到期后 1 秒、重复核销、币种不一致、币种空白与大小写归一、构造拒绝的零值券。
- **边界走查：**
  - 数值：0、门槛 ±1、应付为零已覆盖；上界不适用（契约未定义金额上限，金额为 int64 分，且 `faceValue ≤ threshold ≤ orderAmount` 保证减法不溢出）。
  - 字符串：空、仅空白、前后空格、大小写已覆盖；超长/特殊字符/Unicode/RTL 不适用（契约未规定币种长度与字符集，构造只做空白归一与大写）。
  - 集合、权限、规模、外部依赖：不适用（示例无集合输入、权限模型、分页或外部调用）。
  - 时间：到期前 1 纳秒、到期时刻、到期后 1 秒已覆盖；跨天/跨月/跨年、时区与闰年不适用（有效期判定只比较传入时刻与到期时刻的大小关系，不解析日期边界）。
  - 状态：未使用、已使用、重复核销已覆盖；并发：不适用（示例无并发路径，`-race` 仅作为无隐藏竞争的补充证据）。
- **并发与基准：** `go test -race -count=1 ./...` 通过；无并发接口与性能指标，基准不适用（test-standards §4.3 无触发条件）。
- **必测项明细：**
  1. 门槛核销（单元）：**通过**
  2. 有效期（单元）：**通过**
  3. 单次使用（单元）：**通过**
  4. 面额与币种（单元）：**通过**
  5. 模块与公开 API（检查）：**通过**
- **补测计划：** 无。
- **备注：** 根模块 `go test ./...` 在 `examples/logx` 存在与本变更无关的 Windows 文件句柄失败（启动本次变更前即失败），本次验收只在 `examples/coupon` 模块内执行，不计入本变更结论。
