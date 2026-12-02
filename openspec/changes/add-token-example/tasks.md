# 任务清单

## 1. 模块与签发

### Task 1: 模块与签发

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、2 项：签发规则只在 `Store.Issue` 裁决；`domain` 包只依赖标准库；本任务不实现校验，不引入应用层或基础设施层。
**执行约束：** 按 `.agents/rules/code-standards.md` §1–2 与 `.agents/rules/test-standards.md` §5 执行；测试只经公开构造函数准备状态，拒绝路径断言未产生令牌。
**上下文与交接：** 先读本变更的 proposal.md、design.md 与 specs/token-verification/spec.md；从项目根目录的 `examples/token` 执行命令；在 tasks.md 的「契约验证清单」回填实际环境、命令、结果与状态。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 1.1 创建独立模块元数据与 `domain/store.go` 的 `Store`、`Issue` 与错误变量；在 `examples/token/test/` 增加签发允许与拒绝用例。命令 `go test ./...`（工作目录 `examples/token`），预期 `ok example.com/token/test`。
- [x] 1.2 用 `go doc -all ./domain` 核对公开 API 与 design.md 一致；命令 `go list -m all`，预期仅输出 `example.com/token`。

## 2. 校验与单次使用

### Task 2: 校验与单次使用

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1–2.3、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、3 项：存在、过期、已使用三个拒绝条件只在 `Store.Verify` 裁决；拒绝路径不修改使用标记。
**执行约束：** 按 `.agents/rules/test-standards.md` §1 的拒绝断言执行：每个拒绝用例同时断言错误与状态未变；边界按 §3 的时间类走查。
**上下文与交接：** 输入为本变更的 proposal.md、design.md、specs/token-verification/spec.md 与 Task 1 产物；从项目根目录的 `examples/token` 执行命令；回填契约验证清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 2.1 实现 `Store.Verify`，按顺序裁决存在、过期、已使用；在 `examples/token/test/` 增加成功、到期边界、不存在与重复校验用例。命令 `go test ./...`（工作目录 `examples/token`），预期通过。
- [x] 2.2 运行 `go vet ./...` 与 `go test -count=1 ./...`（工作目录 `examples/token`），预期退出码 0；核对每个拒绝用例同时断言令牌未被使用。

## 3. 验收核对

### Task 3: 核对验收证据

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–7 与 `.agents/rules/test-standards.md` §2.3、§3、§6；涉及边界评审时适用 `.agents/rules/domain-driven-design.md` §四。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只汇总与核对已有证据，不承接前序任务应完成的测试；不修改契约或实现。
**执行约束：** 按 `.agents/rules/acceptance-standards.md` §1–7 执行；证据缺失记为「未验证」，不得用构建成功替代。
**上下文与交接：** 核对本变更的 proposal.md、design.md、specs/token-verification/spec.md、完整契约验证清单及其引用的实际证据；在 tasks.md 的「验收证据报告」填写结论。证据缺口退回对应任务补齐；整体结论不是「通过」时本任务保持未完成。

- [x] 3.1 逐项核对契约清单并运行规则检查器（命令 `go run ./tools/rulescheck/cmd/rulescheck -root .`，预期退出码 0），填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 签发成功 | 非空标识、正有效期 | 签发成功且令牌未使用 | 不产生第二条令牌 | 1.1；`TestIssueAcceptsValidToken` | 实测：2026-12-03 Windows/amd64、go1.27.0，`go -C examples/token test ./...` 通过 |
| 签发拒绝 | 空标识、有效期不大于零、重复标识 | 返回对应错误 | 拒绝时不产生或覆盖令牌 | 1.1；`TestIssueRejectsEmptyID`、`TestIssueRejectsNonPositiveTTL`、`TestIssueRejectsDuplicateToken` | 实测：同上；三个拒绝原因各有断言，且分别用 `Verify` 证明未产生令牌、未覆盖已使用令牌 |
| 校验成功 | 有效期内且未使用 | 校验成功并标记已使用 | 不返回错误 | 2.1；`TestVerifyAcceptsValidToken` | 实测：同上 |
| 过期边界 | 到期前一纳秒、等于到期时刻、到期之后 | 前者成功；后两者返回过期错误 | 拒绝时令牌保持未使用 | 2.1；`TestVerifyAcceptsOneNanosecondBeforeExpiry`、`TestVerifyRejectsExpiredTokenAndKeepsUnused` | 实测：同上；过期拒绝后同日更早时刻仍可校验，证明未消耗 |
| 不存在 | 未签发的标识 | 返回不存在错误 | 不新建令牌 | 2.1；`TestVerifyRejectsUnknownToken` | 实测：同上；拒绝后同一标识仍可正常签发，证明未创建记录 |
| 单次使用 | 首次校验、重复校验 | 首次成功；重复返回已使用错误 | 重复校验不返回成功结果 | 2.1；`TestVerifyRejectsSecondUse` | 实测：同上；重复校验返回 `ErrTokenAlreadyUsed` |
| 模块与公开 API | 独立模块、公开符号、无第三方依赖 | 与 design.md 一致、仅标准库 | 不扩大公开面 | 1.2；`go doc`、`go list -m all` | 实测：`go doc` 与 design 一致；`go list -m all` 仅 `example.com/token` |

## 验收证据报告

- **整体结论：** 通过
- **执行环境：** Windows 10.0.19045 / amd64，Go 1.27.0；仓库根 `D:\project\src\refactor`；未启动真实服务或容器。
- **执行命令与结果：**
  - `go -C examples/token test -count=1 ./...` → 通过（9 个测试函数，0 失败）
  - `go -C examples/token test -race -count=1 ./...` → 通过（1.688s）
  - `go -C examples/token vet ./...` → 退出码 0；`gofmt -l examples/token` → 无输出；`go mod tidy -diff` → 退出码 0
  - `go doc -all ./domain` → 公开符号与 design.md 一致；`go list -m all` → 仅 `example.com/token`
  - `go run ./tools/rulescheck/cmd/rulescheck -root .` → `rulescheck: no violations`，退出码 0
  - `openspec validate add-token-example --strict` → 通过
- **场景覆盖：** 规格 8 个场景全部有用例（允许 2 / 拒绝 6）；覆盖空标识、零与负有效期、重复签发、到期前 1 纳秒、到期时刻、到期之后、不存在与重复校验。
- **边界走查：**
  - 数值：有效期为 0 与负值已覆盖；金额无关，数值上界不适用。
  - 字符串：空标识已覆盖；超长/特殊字符/Unicode/RTL 不适用（契约只要求标识非空，未规定长度与字符集）；仅空白与前后空格按「非空即接受」处理，契约未要求 trim，不适用拒绝场景。
  - 集合、权限、规模、外部依赖：不适用（无集合输入、权限模型、分页或外部调用）。
  - 时间：到期前 1 纳秒、等于到期时刻、到期之后已覆盖；跨天/时区/闰年不适用（只比较时刻大小）。
  - 状态：未使用、已使用、重复校验已覆盖；过期拒绝后令牌仍可校验，证明拒绝未消耗令牌。
  - 并发：不适用（示例无并发路径，`-race` 仅作无隐藏竞争的补充证据）。
- **并发与基准：** `go test -race` 通过；无并发接口与性能指标，基准不适用。
- **必测项明细：**
  1. 签发成功（单元）：**通过**
  2. 签发拒绝（单元）：**通过**
  3. 校验成功（单元）：**通过**
  4. 过期边界（单元）：**通过**
  5. 不存在（单元）：**通过**
  6. 单次使用（单元）：**通过**
  7. 模块与公开 API（检查）：**通过**
- **补测计划：** 无。
- **备注：** 根模块 `go test ./...` 在 `examples/logx` 仍有 3 个与本变更无关的 Windows 文件锁失败（基线问题）；本次验收只运行 `examples/token` 与规则检查器。
