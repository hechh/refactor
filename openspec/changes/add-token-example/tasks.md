# 任务清单

## 1. 模块与签发

### Task 1: 模块与签发

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、2 项：签发规则只在 `Store.Issue` 裁决；`domain` 包只依赖标准库；本任务不实现校验，不引入应用层或基础设施层。
**执行约束：** 按 `.agents/rules/code-standards.md` §1–2 与 `.agents/rules/test-standards.md` §5 执行；测试只经公开构造函数准备状态，拒绝路径断言未产生令牌。
**上下文与交接：** 先读本变更的 proposal.md、design.md 与 specs/token-verification/spec.md；从项目根目录的 `examples/token` 执行命令；在 tasks.md 的「契约验证清单」回填实际环境、命令、结果与状态。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [ ] 1.1 创建独立模块元数据与 `domain/store.go` 的 `Store`、`Issue` 与错误变量；在 `examples/token/test/` 增加签发允许与拒绝用例。命令 `go test ./...`（工作目录 `examples/token`），预期 `ok example.com/token/test`。
- [ ] 1.2 用 `go doc -all ./domain` 核对公开 API 与 design.md 一致；命令 `go list -m all`，预期仅输出 `example.com/token`。

## 2. 校验与单次使用

### Task 2: 校验与单次使用

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1–2.3、§3、§5、`.agents/rules/domain-driven-design.md` §一、§三。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、3 项：存在、过期、已使用三个拒绝条件只在 `Store.Verify` 裁决；拒绝路径不修改使用标记。
**执行约束：** 按 `.agents/rules/test-standards.md` §1 的拒绝断言执行：每个拒绝用例同时断言错误与状态未变；边界按 §3 的时间类走查。
**上下文与交接：** 输入为本变更的 proposal.md、design.md、specs/token-verification/spec.md 与 Task 1 产物；从项目根目录的 `examples/token` 执行命令；回填契约验证清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [ ] 2.1 实现 `Store.Verify`，按顺序裁决存在、过期、已使用；在 `examples/token/test/` 增加成功、到期边界、不存在与重复校验用例。命令 `go test ./...`（工作目录 `examples/token`），预期通过。
- [ ] 2.2 运行 `go vet ./...` 与 `go test -count=1 ./...`（工作目录 `examples/token`），预期退出码 0；核对每个拒绝用例同时断言令牌未被使用。

## 3. 验收核对

### Task 3: 核对验收证据

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–7 与 `.agents/rules/test-standards.md` §2.3、§3、§6；涉及边界评审时适用 `.agents/rules/domain-driven-design.md` §四。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只汇总与核对已有证据，不承接前序任务应完成的测试；不修改契约或实现。
**执行约束：** 按 `.agents/rules/acceptance-standards.md` §1–7 执行；证据缺失记为「未验证」，不得用构建成功替代。
**上下文与交接：** 核对本变更的 proposal.md、design.md、specs/token-verification/spec.md、完整契约验证清单及其引用的实际证据；在 tasks.md 的「验收证据报告」填写结论。证据缺口退回对应任务补齐；整体结论不是「通过」时本任务保持未完成。

- [ ] 3.1 逐项核对契约清单并运行规则检查器（命令 `go run ./tools/rulescheck/cmd/rulescheck -root .`，预期退出码 0），填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 签发成功 | 非空标识、正有效期 | 签发成功且令牌未使用 | 不产生第二条令牌 | 1.1；`test/` 下对应用例 | 计划：`go test ./...`；实测：待填 |
| 签发拒绝 | 空标识、有效期不大于零、重复标识 | 返回对应错误 | 拒绝时不产生或覆盖令牌 | 1.1；`test/` 下对应用例 | 计划：`go test ./...`；实测：待填 |
| 校验成功 | 有效期内且未使用 | 校验成功并标记已使用 | 不返回错误 | 2.1；`test/` 下对应用例 | 计划：`go test ./...`；实测：待填 |
| 过期边界 | 到期前一纳秒、等于到期时刻 | 前者成功；后者返回过期错误 | 拒绝时令牌保持未使用 | 2.1；`test/` 下对应用例 | 计划：`go test ./...`；实测：待填 |
| 不存在 | 未签发的标识 | 返回不存在错误 | 不新建令牌 | 2.1；`test/` 下对应用例 | 计划：`go test ./...`；实测：待填 |
| 单次使用 | 首次校验、重复校验 | 首次成功；重复返回已使用错误 | 重复校验不返回成功结果 | 2.1；`test/` 下对应用例 | 计划：`go test ./...`；实测：待填 |
| 模块与公开 API | 独立模块、公开符号、无第三方依赖 | 与 design.md 一致、仅标准库 | 不扩大公开面 | 1.2；`go doc`、`go list -m all` | 计划：`go doc`/`go list`；实测：待填 |

## 验收证据报告

（执行收尾时按 `.agents/rules/acceptance-standards.md` 的报告模板填写。）
