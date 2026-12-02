# 任务清单

## 1. 模块与时段值对象

### Task 1: 模块与时段值对象

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。当前上下文已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、2 项：`TimeRange` 是时段合法性的唯一裁决点，`domain` 包只依赖标准库；本任务不实现聚合与预订规则，不引入应用层或基础设施层。
**执行约束：** 每条业务规则只保留一处权威实现，不得擅自改变事务边界或失败语义。默认用进程内单元测试或测试替身验证；真实组件集成测试仅在用户明确要求时执行。缺少证据的必测项记为「未验证」；纯文档任务仅检查内容、链接与格式。
**上下文与交接：** 先读本变更的 proposal.md、design.md 与 specs/room-booking/spec.md；从项目根目录的 `examples/reservation` 执行命令；在 tasks.md 的「契约验证清单」回填实际环境、命令、结果与状态。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 1.1 创建独立模块元数据与 `domain/timerange.go` 的构造、查询与重叠判定；在 `examples/reservation/test/` 增加时段合法性与重叠边界用例。运行 `go test ./...`，预期 `ok example.com/reservation/test`。
- [x] 1.2 用 `go doc -all ./domain` 核对公开 API 与 design.md 一致，运行 `go list -m all` 确认仅本模块。

## 2. 预订聚合

### Task 2: 预订聚合

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1–2.3、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。当前上下文已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、3 项：过去时段、重叠、取消窗口与重复取消只在 `Schedule` 聚合根裁决一次；拒绝路径不修改状态。
**执行约束：** 每条业务规则只保留一处权威实现，不得擅自改变事务边界或失败语义。默认用进程内单元测试或测试替身验证；真实组件集成测试仅在用户明确要求时执行。缺少证据的必测项记为「未验证」；纯文档任务仅检查内容、链接与格式。
**上下文与交接：** 输入为本变更的 proposal.md、design.md、specs/room-booking/spec.md 与 Task 1 产物；从项目根目录的 `examples/reservation` 执行命令；回填本任务文档的契约验证清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 2.1 实现 `Schedule` 的 `Book` 与 `Cancel`，按设计顺序裁决过去时段、重复标识、重叠、存在性、已取消与取消窗口；在 `examples/reservation/test/` 增加允许、每个拒绝原因与边界用例。运行 `go test ./...`，预期通过。
- [x] 2.2 运行 `go vet ./...` 与 `go test -count=1 ./...`，预期退出码 0；核对每个拒绝用例同时断言状态未变。

## 3. 验收核对

### Task 3: 核对验收证据

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–7 与 `.agents/rules/test-standards.md` §2.3、§3、§6；涉及边界评审时适用 `.agents/rules/domain-driven-design.md` §四。当前上下文已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只汇总与核对已有证据，不承接前序任务应完成的测试；不修改契约或实现。
**执行约束：** 每条业务规则只保留一处权威实现，不得擅自改变事务边界或失败语义。默认用进程内单元测试或测试替身验证；真实组件集成测试仅在用户明确要求时执行。缺少证据的必测项记为「未验证」；纯文档任务仅检查内容、链接与格式。
**上下文与交接：** 核对本变更的 proposal.md、design.md、specs/room-booking/spec.md、完整契约验证清单及其引用的实际证据；在 tasks.md 的「验收证据报告」填写结论。证据缺口退回对应任务补齐；整体结论不是「通过」时本任务保持未完成。

- [x] 3.1 逐项核对契约清单与实际证据，填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 时段合法性 | 结束晚于开始、结束等于开始、结束早于开始 | 合法时段可创建；非法时段返回时段无效错误 | 非法时段不产生对象 | 1.1；`TestNewTimeRangeRejectsNonPositiveSpan`、`TestTimeRangeKeepsBounds` | 实测：2026-12-03 Windows/amd64、go1.27.0，`go -C examples/reservation test ./...` 通过 |
| 过去时段 | 开始晚于当前时间、等于当前时间、早于当前时间 | 仅未来时段可预订 | 拒绝时不产生预订 | 2.1；`TestBookAcceptsFutureSlot`、`TestBookRejectsPastSlot` | 实测：同上，两个拒绝子用例断言 `ErrPastBooking` 且 `Status` 报告不存在 |
| 预订标识唯一 | 首次使用、重复使用 | 首次成功；重复返回标识重复错误 | 重复时不覆盖已有预订 | 2.1；`TestBookRejectsDuplicateID` | 实测：同上，重复标识返回 `ErrDuplicateBookingID` 且 `booking-1` 仍为有效 |
| 时段重叠 | 完全分离、首尾相接、重叠 1 纳秒、完全包含 | 分离与相接允许；重叠拒绝 | 拒绝时不产生预订，已有预订不变 | 1.1、2.1；`TestTimeRangeOverlaps`、`TestBookRejectsOverlap`、`TestBookAllowsAdjacentSlot` | 实测：同上，重叠 1 纳秒与包含判为重叠、相接允许；拒绝后 `booking-1` 仍为有效 |
| 取消窗口 | 恰好提前 2 小时、晚于 2 小时 1 纳秒、已开始 | 恰好 2 小时允许；不足 2 小时或已开始拒绝 | 拒绝时状态保持有效 | 2.1；`TestCancelWindowBoundary` | 实测：同上，三个子用例（恰好 2 小时、晚 1 纳秒、已开始）通过；拒绝后状态仍为有效 |
| 取消状态 | 首次取消、重复取消、取消不存在的预订 | 首次成功并置为已取消；重复与不存在拒绝 | 重复取消不改变状态 | 2.1；`TestCancelRejectsUnknownAndRepeated`、`TestCancelledBookingDoesNotBlockSlot` | 实测：同上，重复取消返回 `ErrBookingAlreadyCancelled` 且状态保持已取消；取消后时段可重新预订 |
| 模块与公开 API | 独立模块解析、公开符号与设计一致、无第三方依赖 | 模块可测试；签名与设计一致；依赖仅标准库 | 不扩大公开面，不引用其他示例 | 1.2；`go doc -all ./domain`、`go list -m all` | 实测：同上，`go doc` 与 design.md 一致，`go list -m all` 仅输出 `example.com/reservation` |

## 验收证据报告

- **整体结论：** 通过
- **执行环境：** Windows 10.0.19045 / amd64，Go 1.27.0；未启动真实服务、数据库或中间件。
- **执行命令与结果：**
  - `go -C examples/reservation test -count=1 ./...` → 通过（12 个测试函数、11 个子用例，0 失败）
  - `go -C examples/reservation test -race -count=1 ./...` → 通过（`ok example.com/reservation/test`，1.665s）
  - `go vet ./...` → 退出码 0；`gofmt -l .` → 无输出；`go mod tidy -diff` → 退出码 0
  - `go doc -all ./domain` → 公开符号与 design.md 一致；`go list -m all` → 仅 `example.com/reservation`
- **场景覆盖：** 规格 11 个场景全部有用例（允许 4 / 拒绝 7）；覆盖时段非法、过去时段、相邻与重叠（含重叠 1 纳秒、完全包含）、重复标识、取消窗口（恰好 2 小时、晚 1 纳秒、已开始）、重复取消、取消后重新预订。
- **边界走查：**
  - 数值：时段长度为 0 与负值已覆盖；金额无关，数值上界不适用（无金额或容量计算）。
  - 字符串：空会议室标识已覆盖；超长/特殊字符/Unicode/RTL 不适用（契约只要求标识非空，未规定长度与字符集）。
  - 集合：不适用（示例不接收集合输入）；权限与规模：不适用（无权限模型、分页或批量上限）。
  - 时间：恰好提前 2 小时、晚 1 纳秒、开始时刻等于当前时间已覆盖；跨天/跨月/跨年、时区与闰年不适用（判定只比较时刻大小，不做日期边界解析）。
  - 状态：有效、已取消、重复取消已覆盖；取消后重新预订已覆盖。
  - 并发：不适用（示例无并发路径，`-race` 仅作无隐藏竞争的补充证据）。
  - 外部依赖：不适用（无数据库、消息或外部调用）。
- **并发与基准：** `go test -race -count=1 ./...` 通过；无并发接口与性能指标，基准不适用（test-standards §4.3 无触发条件）。
- **必测项明细：**
  1. 时段合法性（单元）：**通过**
  2. 过去时段（单元）：**通过**
  3. 预订标识唯一（单元）：**通过**
  4. 时段重叠（单元）：**通过**
  5. 取消窗口（单元）：**通过**
  6. 取消状态（单元）：**通过**
  7. 模块与公开 API（检查）：**通过**
- **补测计划：** 无。
- **备注：** 仓库根模块 `go test ./...` 在 `examples/logx` 存在与本变更无关的 Windows 文件句柄失败（启动本次变更前即失败）；本次验收只在 `examples/reservation` 模块内执行。
