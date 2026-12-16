---
name: openspec-sdd-enterprise
description: "在本仓库使用 subagent-driven-development 执行 tasks v3 提案时使用；把上游先提交再审查改为未提交候选快照、独立复核、通过后再提交。"
---

# 本仓库 SDD 执行适配

本技能规定 `subagent-driven-development` 在本仓库的**执行机制**，不替代规范正文加载。主执行者和每个子 Agent 仍必须先在实际工作树根读取 `AGENTS.md`，按当前活动读取适用规范原文，并逐任务完成 `tasks.md` 的 Step 0 / Step 3 / Step 4 门禁。

## 1. 优先级与禁用项

使用 Superpowers SDD 时，`tasks.md` v3 的完整任务块和本适配技能覆盖上游冲突步骤：

- **禁止**要求实现者先提交，或把“实现者已提交”作为进入审查的前提。实现者完成实现与定向验证后停在未提交候选。
- **禁止**用上游 `review-package PLAN BASE HEAD` 的提交区间作为逐任务审查对象；改用本地 `sdd_candidate.py snapshot` 的 `tree:<sha>`。
- 上游“达到轮次上限后记录 ruling / parked finding 继续”的出口不适用。最多 5 轮仍不通过即停止，不提交、不勾选；规范冲突或例外按 `AGENTS.md` 处理，控制器不得自行放宽。
- 上游 ledger / 报告 / 审查包只保存在 `.superpowers/sdd` 作为草稿，不是任务清单、验收证据或验收依据。
- 无 fresh、非实现者审查者时，规范证据记「未验证」并停止，不提交、不勾选。

上游 SDD 的 fresh implementer / fresh reviewer、审查只读、失败修复等不冲突机制可以沿用。上游 `task-brief` 提取完整 Task 块后若确认包含 Step 0 / Step 3 / Step 4，可以继续使用；发现缺项即由主执行者补成完整任务块。不得把上游实现者或审查者提示原样派发。

## 2. 每个任务的执行循环

1. **确定基线与派发输入。** 主执行者记录任务开始前的基线 `BASE=$(git rev-parse HEAD)`，确认实际工作目录、变更目录、Task ID 和目标阶段。运行 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role implementer`：脚本从 `tasks.md` 提取完整任务块并填充 [implementer-prompt.md](implementer-prompt.md) 模板，生成 `dispatch-implementer.md` 与 `implementer-result.json` 骨架。把生成的派发文件交给实现者，不手工复制任务块，不改写模板原始占位符；每个子 Agent 仍本人读取规范原文。
2. **派发实现者。** 使用脚本生成的实现者派发文件。实现者只改任务声明路径，完成实现与 Step 2 的定向验证/检查；Step 3 先核对 Step 2 的结果，仅后续改动影响结果时才重跑，并完成改动路径、受影响包和适用规则的写后自查，**不逐任务运行全量门禁或全量测试，不得执行 `git commit`，不得派生审查者**；将实际命令结果、退出码和证据位置写入 `implementer-result.json`。主执行者核对 `git status --short --untracked-files=all` 与任务范围。
3. **生成不可变候选。** 主执行者执行：

   ```sh
   python -X utf8 openspec/scripts/sdd_candidate.py snapshot \
     --change-dir <changeDir> --task <TaskID> --base "$BASE"
   ```

   工具只按任务 `Files` 限域从真实工作树创建 `tree:<sha>`，同时写出审查包与文件快照。它不修改真实 index、HEAD、分支或既有无暂存改动。候选生成后任何实现文件变化都会产生新 `tree:<sha>`，旧审查结论失效。随后运行 `python -X utf8 openspec/scripts/sdd_candidate.py record --change-dir <changeDir> --task <TaskID> --manifest <候选目录>/manifest.json`：它从 manifest 和 `implementer-result.json` 自动回填 `复核候选`、`实现者` 与 `行为证据`（命令、退出码、证据位置），不修改 `复核者`、规范证据表的逐条结论/证据或勾选状态；结果文件缺失或字段不完整时非零退出。
4. **派发 fresh 非实现者审查者。** 运行 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role reviewer --manifest <候选目录>/manifest.json` 生成 `dispatch-reviewer.md`（含完整任务块、候选 ID、manifest、`review.md` 与 `files/` 路径），把它交给 fresh、非实现者审查者。审查者必须读实际候选快照并本人读取适用规范原文，逐条对照绑定叶子条款给出结论与证据；不能只看实现者摘要、测试退出码或总体印象。
5. **处理结论。** 全部绑定条款通过、行为与规范证据完整才进入提交。不通过时把具体条款、位置与偏差交给实现者修复，更新 `implementer-result.json`，重跑受影响的定向验证与检查，再执行 step 3 生成新候选并依次重新 `snapshot`、`record`、`dispatch --role reviewer`，只复审受影响改动。同一任务最多 5 轮；第 5 轮仍不通过即停止并报告，不提交、不勾选，不允许 ruling / parked 放行。
6. **回填复核结论并提交已复核候选。** 仅复核通过后，独立复核者填写 `复核者`（与实现者不同标识）及每条绑定条款的结论与证据；主执行者核对并回填这些人工判断并勾选。控制器只提交已复核的任务文件和本变更证据/规划记录，不能把工作树或 index 中无关改动一并带入；使用显式路径的 `git commit --only -- <paths>`，不得用 `git add -A` 后直接提交。
7. **验证提交仍是同一候选。** 提交后执行：

   ```sh
   python -X utf8 openspec/scripts/sdd_candidate.py verify \
     --manifest <候选输出目录>/manifest.json --commit HEAD
   ```

   `verify` 要求提交是快照基线的直接子提交，任务声明路径的 mode/blob 与已复核树一致，且相对基线只变化任务声明路径与本变更记录目录。退出非零即不得进入下一任务，也不得判该候选通过。

## 3. 证据与阶段交接

- 每个任务的行为证据、规范证据和进度只写 `tasks.md` 任务块；正式验收证据按变更类型和验收规范写入 `acceptance.md` 或 `tasks.md` 的 `## 验证`。
- `unit-testing` 在实施中用于补测、修测、定向复跑；任务内通过测试不等于独立复核通过。候选收敛后由主执行者显式切换到 `VERIFICATION`，不要再以 SDD 审查代替正式验收。
- 逐任务不运行全量门禁；全部任务和候选收敛后进入 `VERIFICATION`，才对同一候选运行一次本地全量门禁总入口 `bash openspec/scripts/run-gates.sh`（其已调用 `run-workflow-gates.sh`，不再单独前置），并按验收规范执行全量测试、竞态与构建；CI 按分项执行全量检查。
- 治理/文档任务按 `AGENTS.md` 的「其他」阶段只读被维护治理文件及其关联条款；代码任务按 `IMPLEMENTATION` 白名单加载。规范摘要、旧记录、主执行者已读不能替代每个执行者本人读原文。
- 遇到业务规则缺口、设计/派发与规范冲突或需要规范例外时，按 `AGENTS.md` 只暂停受影响部分并交用户裁决，不自行作出 ruling 后继续。
