---
name: openspec-sdd-enterprise
description: "在本仓库使用 subagent-driven-development 执行 tasks v3 提案时使用；把上游先提交再审查改为未提交候选快照、独立复核、通过后再提交。"
---

# 本仓库 SDD 执行适配

本技能规定 `subagent-driven-development` 在本仓库的**执行机制**，不替代规范正文加载。主执行者和每个子 Agent 仍必须先在实际工作树根读取 `AGENTS.md`，按当前活动读取适用规范原文，并逐任务完成 `tasks.md` 的 Step 0 / Step 3 / Step 4 门禁。

## 1. 优先级与禁用项

使用 Superpowers SDD 时，`tasks.md` v3 的完整任务块和本适配技能覆盖上游冲突步骤：

- **禁止**要求实现者先提交，或把“实现者已提交”作为进入审查的前提。实现者完成实现与定向验证后停在未提交候选。
- **禁止**用上游 `review-package PLAN BASE HEAD` 的提交区间作为逐任务审查对象。审查以 `prepare-review` 生成的 `tree:<sha>` 为准。
- 上游“达到轮次上限后记录 ruling / parked finding 继续”的出口不适用。最多 5 轮仍不通过即停止，不提交、不勾选；规范冲突或例外按 `AGENTS.md` 处理，控制器不得自行放宽。
- 上游 ledger / 报告 / 审查包只保存在 `.superpowers/sdd` 作为草稿，不是任务清单、验收证据或验收依据。
- 无 fresh、非实现者审查者时，规范证据记「未验证」并停止，不提交、不勾选。

上游 SDD 的 fresh implementer / fresh reviewer、审查只读、失败修复等不冲突机制可以沿用。上游 `task-brief` 提取完整 Task 块后若确认包含 Step 0 / Step 3 / Step 4，可以继续使用；发现缺项即由主执行者补成完整任务块。不得把上游实现者或审查者提示原样派发。

## 2. 每个任务的执行循环

命令示例见[工作流使用说明](../../../openspec/README.md#42-每个任务的执行循环)。

1. **派发实现。** 主执行者用 `sdd_candidate.py dispatch --role implementer` 固定任务基线，把生成的完整派发资料交给实现者。实现者本人读规，按 `Files` 限定写入范围，完成任务块内的定向验证与自查，将实际结果记入 `implementer-result.json` 后停在未提交候选。
2. **准备独立复核。** 主执行者核对实际改动范围后运行 `prepare-review`，以结果中固定的基线生成候选、回填行为证据并生成审查者派发资料。把生成件交给 fresh、非实现者审查者。审查者读取适用规范原文，按所绑定条款逐条复核该候选并回报 ID、署名、结论和证据。
3. **处理复核结果。** 有问题时集中返修并重跑受影响的定向验证，再运行 `prepare-review` 准备新候选复核。受旧候选影响的复核记录须先撤回。无独立审查或达到轮次上限时按第 1 节停止。
4. **提交并校验。** 复核通过后，主执行者核对候选 ID，回填独立审查者的署名和逐条结论，按任务块仅提交已复核的文件和本变更记录。提交后运行 `sdd_candidate.py verify`。校验失败时停止，不进入下一任务。

## 3. 证据与阶段交接

- 每个任务的行为证据、规范证据和进度只写 `tasks.md` 任务块；正式验收证据按变更类型和验收规范写入 `acceptance.md` 或 `tasks.md` 的 `## 验证`。
- `unit-testing` 在实施中用于补测、修测、定向复跑；任务内通过测试不等于独立复核通过。候选收敛后由主执行者显式切换到 `VERIFICATION`，不要再以 SDD 审查代替正式验收。
- 逐任务不运行全量门禁；全部任务和候选收敛后进入 `VERIFICATION`，才对同一候选运行一次本地全量门禁总入口 `bash openspec/scripts/run-gates.sh`（其已调用 `run-workflow-gates.sh`，不再单独前置），并按验收规范执行全量测试、竞态与构建；CI 按分项执行全量检查。
- 治理/文档任务按 `AGENTS.md` 的「其他」阶段只读被维护治理文件及其关联条款；代码任务按 `IMPLEMENTATION` 白名单加载。规范摘要、旧记录、主执行者已读不能替代每个执行者本人读原文。
- 遇到业务规则缺口、设计/派发与规范冲突或需要规范例外时，按 `AGENTS.md` 只暂停受影响部分并交用户裁决，不自行作出 ruling 后继续。
