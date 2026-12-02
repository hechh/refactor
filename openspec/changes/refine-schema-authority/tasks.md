# 任务清单

## 1. schema 收敛

### Task 1: schema 收敛

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1（中文说明）与 `.agents/rules/acceptance-standards.md` §1–2（证据核对）。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 按提案四问第 1、2 项：schema 只留结构与通用流程；项目命令由 `config.yaml` 承载；模板仍是任务结构唯一定义。
**执行约束：** 只改文本，不修改 validate 规则与检查器行为；删除后必须确认 structure 字段与验收任务语义仍在。
**上下文与交接：** 先读本变更的 proposal.md、design.md 与 `openspec/schemas/ddd-gates/schema.yaml`；从仓库根执行命令；回填契约清单。已掌握且未变的输入可复用，执行前仅补读缺失或更新的相关内容。

- [ ] 1.1 删除 `schema.yaml` apply 指令中的检查器命令；删除 tasks 指令末尾的示例代码块并改为指向 `templates/tasks.md`；把验收任务里的命令改为引用 `config.yaml` 的约定。命令 `openspec validate refine-schema-authority --strict`，预期通过；用 `Select-String` 确认 apply 指令不再含 `rulescheck`。
- [ ] 1.2 用 `openspec instructions tasks --change refine-schema-authority --json` 核对返回的 `template` 仍包含四段正文与契约清单，`instruction` 不再包含示例代码块。命令 `go run ./tools/rulescheck/cmd/rulescheck -root .`，预期 `rulescheck: no violations`。

## 2. 文档同步

### Task 2: 文档同步

**规范：** 项目根目录下 `.agents/rules/code-standards.md` §1。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只更新 `docs/rules-in-workflow-audit.md` 第 6 节，不修改历史结论。
**执行约束：** 只改文档；不新增功能、不改 schema。
**上下文与交接：** 输入为本变更的 proposal.md、design.md 与既有审计文档；从仓库根执行命令。已掌握且未变的输入可复用。

- [ ] 2.1 在第 6.1 节补充「schema 管结构、config 管项目命令」的职责划分与检查器命令的唯一位置。核对文档中命令可在仓库根执行。

## 3. 验收核对

### Task 3: 核对验收证据

**规范：** 项目根目录下 `.agents/rules/acceptance-standards.md` §1–7 与 `.agents/rules/test-standards.md` §2.3、§3、§6。本会话已读且内容未变的可复用；未读、内容更新或上下文缺失时，执行前补读适用部分。交接时不得假定新执行者已读。
**边界：** 只汇总与核对已有证据，不承接前序任务应完成的测试；不修改契约或实现。
**执行约束：** 按 `.agents/rules/acceptance-standards.md` 执行；证据缺失记为「未验证」。
**上下文与交接：** 核对 proposal.md、design.md、完整契约清单与证据；在 tasks.md 的「验收证据报告」填写结论。证据缺口退回对应任务；整体不是「通过」时保持未完成。

- [ ] 3.1 逐项核对契约清单并运行规则检查器（命令 `go run ./tools/rulescheck/cmd/rulescheck -root .`，预期退出码 0），填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| apply 指令去重 | 检查 `schema.yaml` 的 apply 指令 | 不再包含 `rulescheck` 命令 | 不改变 apply 的其余流程要求 | 1.1；`Select-String` | 计划：仓库根；实测：待填 |
| 示例块移除 | `instructions tasks` 的 instruction / template | instruction 无示例代码块；template 仍含四段与契约清单 | 不丢失结构说明 | 1.2；`openspec instructions` | 计划：仓库根；实测：待填 |
| 校验与检查器 | 变更文档与全仓 | `validate --strict` 通过；检查器零违规 | 不修改业务代码 | 1.1、1.2；`openspec validate`、`rulescheck` | 计划：仓库根；实测：待填 |
| 文档 | 审计文档第 6.1 节 | 职责划分与命令位置已记录 | 不修改历史结论 | 2.1；人工核对 | 计划：仓库根；实测：待填 |

## 验收证据报告

（执行收尾时按 `.agents/rules/acceptance-standards.md` 的报告模板填写。）
