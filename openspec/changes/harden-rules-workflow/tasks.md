# 任务清单

## 1. 收敛权威与注入点

### Task 1: 收敛权威与注入点

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1（中文说明与术语一致）。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、2 项：规则正文只在 `.agents/rules/`；schema 与模板只保留结构契约与引用；`config.yaml` 只放项目约束与操作建议。
**执行约束：** 只改配置与模板文本，不运行代码测试；删除复述时保留四段正文、契约清单列与验收报告结构。
**上下文与交接：** 先读本变更的 proposal.md 与 design.md，以及 `.agents/rules/` 下四个规范文件；从项目根目录执行命令；在 tasks.md 的「契约验证清单」回填实际环境、命令、结果与状态。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 1.1 在 `openspec/config.yaml` 写入 `context`（规范唯一权威、检查器、本会话规则）与 `operations.apply/archive.guidance`。运行 `openspec instructions apply --change harden-rules-workflow --json` 与 `openspec instructions archive --change harden-rules-workflow --json`，预期返回的 `context` 含「`.agents/rules/`」，archive 的 `operationGuidance` 非空。
- [x] 1.2 删除 `schema.yaml` 与 `templates/tasks.md` 中重复的规则正文，改为引用 `.agents/rules/` 的具体条目；保留四段正文、契约清单列与验收报告结构；把「当前上下文已读」改为「本会话已读」；复选框格式改为「动作；命令；预期」。运行 `openspec validate harden-rules-workflow --strict --json`，预期通过；用 `Select-String` 确认三处漂移措辞已消失。

## 2. 规则检查器

### Task 2: 规则检查器

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2、`.agents/rules/test-standards.md` §1、§2.1、§3、§5、`.agents/rules/domain-driven-design.md` §三。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1–3 项：检查器只做只读扫描与退出码，不修改文件；只实现设计中的 R1–R3，不扩展判断型规则。
**执行约束：** 先写测试后实现；检查器只读，不修改仓库文件；只实现 R1–R3。
**上下文与交接：** 输入为本变更的 proposal.md、design.md 与既有测试布局；从项目根目录执行命令；回填契约清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 2.1 先写 `tools/rulescheck/test/rulescheck_test.go` 覆盖 R1–R3 的正反例（白盒无注释、`test/` 落位、domain 第三方导入、tasks 缺字段）。运行 `go test ./tools/rulescheck/...`，预期因库包不存在而失败。
- [x] 2.2 实现 `tools/rulescheck/rulescheck.go` 与 `tools/rulescheck/cmd/rulescheck/main.go`（标准库、只读、`path:line: [R1]` 输出、违规退出码 1）。运行 `go test ./tools/rulescheck/...` 与 `go vet ./tools/rulescheck/...`，预期通过。

## 3. 清理存量

### Task 3: 清理存量

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1–2。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 4 项：只给 7 个白盒测试文件补原因注释，不改包声明、不改测试逻辑、不迁移文件。
**执行约束：** 只补注释，不改包声明、不改测试逻辑、不迁移文件。
**上下文与交接：** 输入为 Task 2 的检查器输出；从项目根目录执行；回填契约清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 3.1 按检查器 R1 的输出为 `examples/logx` 的 6 个白盒测试文件与 `examples/redispool/adapter/mockredis/client_test.go` 补「为何必须白盒」的中文注释。运行 `go run ./tools/rulescheck/cmd/rulescheck -root .`，预期输出 `rulescheck: no violations` 且退出码 0。

## 4. 文档与接入核对

### Task 4: 文档与接入核对

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–2 与 `.agents/rules/code-standards.md` §1。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、3 项：只更新文档与核对注入结果，不新增功能。
**执行约束：** 只改文档与核对注入结果，不新增功能。
**上下文与交接：** 输入为 Task 1 的配置、Task 2 的检查器与既有 `docs/rules-in-workflow-audit.md`；从项目根目录执行；回填契约清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [x] 4.1 更新 `docs/rules-in-workflow-audit.md` 第 6 节为「已实施 / 仍未实施」，写明检查器命令与归档前置条件。核对文档内命令可在仓库根直接执行（`go run ./tools/rulescheck/cmd/rulescheck -root .`）。

## 5. 验收核对

### Task 5: 核对验收证据

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–7 与 `.agents/rules/test-standards.md` §2.3、§3、§6；涉及边界评审时适用 `.agents/rules/domain-driven-design.md` §四。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只汇总与核对已有证据，不承接前序任务应完成的测试；不修改契约或实现。
**执行约束：** 只核对已有证据，不承接前序测试，不修改契约或实现。
**上下文与交接：** 核对 proposal.md、design.md、完整契约清单与实际证据；在 tasks.md 的「验收证据报告」填写结论。证据缺口退回对应任务补齐；整体结论不是「通过」时本任务保持未完成。

- [x] 5.1 逐项核对契约清单与实际证据，填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 配置注入 | `instructions apply` / `instructions archive` | 返回 `context` 含规范约束；archive 的 guidance 非空 | 不修改工件、不改变 validate 行为 | 1.1；`openspec instructions … --json` | 实测：2026-12-03 Windows/amd64、go1.27.0；apply/archive 的 `context` 匹配 `.agents/rules`，`operationGuidance` 各 3 条 |
| 模板去重 | 查看 schema 与模板文本 | 规则正文复述消失，结构字段保留，`validate` 通过 | 不丢失四段正文与契约清单结构 | 1.2；`Select-String`、`openspec validate` | 实测：schema/模板中旧复述命中 0；`validate --strict` 通过 |
| 会话边界措辞 | schema、模板与 AGENTS.md 搜索旧措辞 | 旧措辞不再出现；统一为「本会话已读」 | 不改变含义之外的文本 | 1.2；`Select-String` | 实测：三处文件旧措辞命中 0，统一为「本会话已读」 |
| 检查器 R1 | 白盒无注释、`test/` 落位、同目录外部测试包、相对根扫描 | 仅白盒无注释被报 | 不修改文件 | 2.1、2.2；`go test ./tools/rulescheck/...` | 实测：14 个测试函数通过；`TestAnalyzeRejectsWhiteBoxTestWithoutReason` 报错，`…WithReason`、`…TestDirectory`、`…RelativeRootTestDirectory` 放行 |
| 检查器 R2 | domain 包导入标准库 / 第三方 / application 路径 | 后两者被报 | 不修改文件 | 2.1、2.2；同上 | 实测：`TestAnalyzeRejectsThirdPartyDomainImport`、`TestAnalyzeRejectsDomainLayerImport` 报错，`TestAnalyzeAcceptsStdlibDomainImport` 放行 |
| 检查器 R3 | tasks 缺任务块 / 缺四段之一 / 缺契约行 / 契约表在报告节 / 缺验收报告 / 完整 | 各缺失分别被报，完整通过 | 不修改文件 | 2.1、2.2；同上 | 实测：`…WithoutTaskBlocks`、`…MissingMarker`、`…ContractTableWithoutDataRow`、`…ContractTableInReportSection`、`…MissingAcceptanceReport` 分别报错，`TestAnalyzeAcceptsCompleteTasks` 通过 |
| 存量清理 | 7 个白盒测试文件 | 补注释后检查器零违规 | 不改包声明与测试逻辑 | 3.1；`go run ./tools/rulescheck/cmd/rulescheck -root .` | 实测：修复前报 7 条 R1；补注释后输出 `rulescheck: no violations`，退出码 0 |
| 文档 | `docs/rules-in-workflow-audit.md` 第 6 节 | 已实施与未实施分离，命令可执行 | 不修改历史结论 | 4.1；人工核对 | 实测：第 6 节已更新为「已实施 / 未实施」，文中命令在仓库根执行通过 |

## 验收证据报告

- **整体结论：** 通过
- **执行环境：** Windows 10.0.19045 / amd64，Go 1.27.0；仓库根 `D:\project\src\refactor`；未启动真实服务或容器。
- **执行命令与结果：**
  - `go run ./tools/rulescheck/cmd/rulescheck -root .` → `rulescheck: no violations`，退出码 0
  - `go test -count=1 ./tools/rulescheck/...` → 通过（14 个测试函数，0 失败）
  - `go vet ./tools/rulescheck/...` → 退出码 0；`gofmt -l tools` → 无输出
  - `openspec validate harden-rules-workflow --strict` → 通过
  - `openspec instructions apply/archive --json` → `context` 含 `.agents/rules`，`operationGuidance` 各 3 条
- **场景覆盖：** 配置注入、模板去重、会话边界措辞、检查器 R1/R2/R3 正反例、存量清理、文档，共 8 项契约全部有实测证据。
- **边界走查：**
  - 数值、字符串、集合、时间、状态、并发、权限、规模、外部依赖：本次为工具与流程配置变更，无运行期业务契约，均不适用；检查器的输入边界（路径、包名、导入路径、任务字段）由 14 个用例覆盖。
  - 检查器只覆盖可机械判定子集；判断型规则仍由评审与验收报告负责，已在 `config.yaml` 与 `AGENTS.md` 中写明。
- **并发与基准：** 不适用（无并发路径与性能指标）。
- **必测项明细：**
  1. 配置注入（检查）：**通过**
  2. 模板去重（检查）：**通过**
  3. 会话边界措辞（检查）：**通过**
  4. 检查器 R1（单元）：**通过**
  5. 检查器 R2（单元）：**通过**
  6. 检查器 R3（单元）：**通过**
  7. 存量清理（检查）：**通过**
  8. 文档（检查）：**通过**
- **补测计划：** 无。
- **备注：** 根模块 `go test ./...` 在 `examples/logx` 仍有 3 个与本变更无关的 Windows 文件锁失败（基线问题），本次验收只运行 `tools/rulescheck` 的测试与全仓检查器。
