# 变更提案

## Why

严格跑通一次案例后发现：检查器命令在 `schema.yaml`、`config.yaml`、`AGENTS.md` 与模板中出现 6 次，其中 `schema.yaml` 的 apply 指令与 `config.yaml` 的 apply guidance 重复；同时 tasks 指令内嵌的整段任务示例与 `templates/tasks.md` 重复，存在漂移风险。

## What Changes

- 删除 `schema.yaml` apply 指令中的检查器命令，由 `config.yaml` 的 `operations.apply.guidance` 单一承载。
- 删除 tasks 指令中的任务示例代码块，改为指向同 schema 的 `templates/tasks.md`。
- 同步更新 `docs/rules-in-workflow-audit.md` 第 6 节，记录 schema（结构）与 config（项目命令）的职责划分。

## 能力清单

### 新增能力

（无。本变更为 schema 与文档收敛，按 `.openspec.yaml` 的 `skip_specs: true` 接受零增量规格。）

### 修改的能力

（无）

## 影响范围

`openspec/schemas/ddd-gates/schema.yaml` 与 `docs/rules-in-workflow-audit.md`；不改变任何业务代码、检查器行为或其他 schema 字段。

## 边界与契约影响声明

1. **裁决点：** schema 只定义制品结构与通用流程；项目专属命令以 `openspec/config.yaml` 为唯一权威；检查器命令不再出现在 schema 的 apply 指令中。
2. **职责与依赖：** 纯文本与配置修改，无代码依赖变化；模板仍是任务结构的唯一定义处。
3. **一致性与副作用：** 只改文档与 schema 文本，不改变 `openspec validate` 规则与任何运行期行为。
4. **歧义与假设：** 假设 `openspec instructions tasks` 会同时返回 `template`（已实测），因此删除 instruction 内示例不会丢失结构说明。
