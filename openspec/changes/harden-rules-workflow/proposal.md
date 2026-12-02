# 变更提案

## Why

对 `explore → proposal → executing-plans → archive` 链路的实测表明：规范能进入执行上下文，但没有任何机器校验，生效依赖执行者自觉与终审；同一要求在 AGENTS.md、schema 指令与模板里重复出现并已出现措辞漂移；归档阶段规范完全不在场。

## What Changes

- **收敛权威**：schema 指令与任务模板删除规则正文复述，改为引用 `.agents/rules/` 的具体条目；AGENTS.md 只保留铁律与触发索引。
- **接通注入点**：`openspec/config.yaml` 的 `context`、`operations.apply/archive.guidance` 写入规范约束与归档前置条件。
- **收紧措辞**：把「当前上下文已读」改为「本会话已读」，明确复用只在同一会话成立。
- **任务可执行化**：任务模板的复选框固定为「动作；命令；预期」，让 `executing-plans` 的步骤有可比对结果。
- **新增检查器**：`tools/rulescheck` 检查可机械判定的规则子集（测试落位与白盒例外注释、domain 依赖方向、tasks 结构），违规退出码非零。
- **清理存量**：为 7 个白盒测试文件补充 `code-standards` §2 要求的原因注释，使检查器在仓库上为零违规。
- 不改变任何对外接口，不修改业务规则，不引入第三方依赖。

## 能力清单

### 新增能力

（无。本变更为工具与流程配置，按 `.openspec.yaml` 的 `skip_specs: true` 接受零增量规格。）

### 修改的能力

（无）

## 影响范围

`AGENTS.md`、`openspec/config.yaml`、`openspec/schemas/ddd-gates/schema.yaml` 与 `templates/tasks.md`、新增 `tools/rulescheck`、7 个既有白盒测试文件、`docs/rules-in-workflow-audit.md`。不触碰根模块的业务包与其他示例模块。

## 边界与契约影响声明

1. **裁决点：** 规则的唯一权威仍是 `.agents/rules/`；schema 只引用不复制；检查器只判定可机械判定的子集，明确不替代评审与验收判断。
2. **职责与依赖：** `tools/rulescheck` 属于根模块，只读扫描仓库，仅依赖标准库；schema 与 config 是配置，不承载业务规则。
3. **一致性与副作用：** 检查器只读，不修改文件；违规以退出码 1 表示。除为 7 个白盒测试文件补充注释外，不修改生产代码。
4. **歧义与假设：** 6 个 logx 白盒测试文件中，4 个确实访问未导出生产符号，另 2 个因与同包测试共享未导出的测试助手而保留在包内；mockredis 测试访问未导出的 `miniredis` 字段。三者均补注释而不改包声明。假设当前没有 CI，检查器由流程在验收前调用，不作为提交钩子。
