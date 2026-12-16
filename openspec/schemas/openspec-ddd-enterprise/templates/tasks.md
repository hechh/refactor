# 可执行任务清单（Tasks）

<!-- plan-format: v3 -->
<!-- sdd-candidate-format: tree -->

> **执行入口**：使用 `/subagent-driven-development` 执行此计划，必须先加载仓库本地适配 `.agents/skills/openspec-sdd-enterprise/SKILL.md`，并按其中的本地实现者/审查者提示派发。需求见 `01-requirements-baseline.md`，设计见 `design.md`，代码变更的正式验收见 `acceptance.md`。不复制 proposal/design 的 Goal、Architecture 与 Global Constraints，执行者按需读取对应制品。
>
> **实施证据**：权威进度、行为证据和规范复核结论记在本变更的任务块；SDD 原生 ledger、任务简报、实现者报告与审查包可保存在 `.superpowers/sdd/` 作为执行草稿，不作为 OpenSpec 任务清单、验收证据或验收依据。正式验收仍按变更类型记录。
>
> **派发**：主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role implementer` 从本任务块生成实现者派发材料；实现后运行 `snapshot`，再用 `record --manifest <候选目录>/manifest.json` 自动回填复核候选、实现者和行为证据，并用 `dispatch --role reviewer --manifest <候选目录>/manifest.json` 生成审查者派发材料。脚本不回填复核者结论与逐条判断；不复制规范正文，不在派发中另设例外。
>
> **能力归属门禁**：`x-change-type: code` 的变更只能在 `design.md` 已填写能力归属判定块并通过独立设计复核后生成或执行。任务的写入路径属于 `framework/` 相关角色、共享角色或 `pkg/` 时，规范条款必须绑定《项目规范》中“业务模块优先”和角色边界叶子条款（如涉及 `framework/packet` 还须绑定通用契约准入条款），不能只绑定命名、生成脚本或错误码条款。实现者或复核者发现设计与归属规范冲突时，只暂停受影响部分并退回设计阶段；不得以“设计已批准”“任务已生成”或“候选与设计一致”为由放行。
>
> **执行门禁（主执行者必须执行）**：通用 SDD 提示会要求实现者先提交；本仓库以本计划为准，**独立复核通过前不得提交**。SDD 的 `task-brief` 只携带 Task 块，主执行者必须保证每个 Task 的 Step 0、Step 3、Step 4 随任务块进入派发和复核，不能只依赖本页顶部说明。
> 1. 规范条款在提案阶段按任务目标静态绑定到**叶子条款**；只写规则名与条款编号，不写摘要、不复制规范正文。不得引用包含编号子条款的分组标题（例如 `§3.1` 必须拆成 `§3.1.1`、`§3.1.6` 等）；用 `python openspec/scripts/check-workflow.py --list-clauses` 查看可引用的叶子条款。执行者 Step 0 必须读原文；实际动作命中声明外条款或补充规范时补入清单并纳入复核。
> 2. 实现者完成实现与定向验证后停在未提交候选，不得先执行 Step 4。主执行者运行 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir <changeDir> --task <TaskID>`，取得只含本任务 `Files` 的 `tree:<sha>`、审查包与候选文件快照；不得用上游 `review-package BASE HEAD` 的提交区间代替未提交候选。随后运行 `python -X utf8 openspec/scripts/sdd_candidate.py record --change-dir <changeDir> --task <TaskID> --manifest <候选目录>/manifest.json`，由脚本从 manifest 和实现者的 `implementer-result.json` 回填复核候选、实现者和行为证据。
> 3. 主执行者运行 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role reviewer --manifest <候选目录>/manifest.json` 生成审查者派发材料。审查者本人读取适用规范原文，对照本任务「规范条款」逐条审查该不可变 `tree:<sha>` 的实际候选（含未跟踪文件），按下表逐条填写结论（通过/不通过/未验证）及文件位置或证据；实现者和复核者分别署名且不能是同一标识。不得以实现者自检、测试通过或总体印象替代；复核判断不由脚本代填。
> 4. 审查不通过时，实现者修复并重做受影响的定向验证与确定性检查，审查者只复查受影响改动；按执行工具上限（SDD 为 5 轮）仍未通过则停止并报告，不提交、不勾选。无独立审查者时，规范证据记「未验证」并停止，不提交、不勾选。
> 5. 只有 Step 3 复核通过的同一候选，才由主执行者执行 Step 4 提交并勾选；复核后再次改动，先重做受影响检查并取得新候选重新复核。提交后运行 `python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest <候选目录>/manifest.json --commit HEAD`；非零或提交夹带任务外改动时不得判通过。
>
> **批量收敛**：编码与调试期间集中收集问题，按依赖顺序一次性修复；严禁每改一个问题就触发一次正式验收。
>
> **检查分层**：Step 2 执行受影响测试或定向检查；Step 3 先核对 Step 2 的结果，仅后续改动影响结果时才重跑，并完成改动路径的结构/落位与适用静态规则检查。不逐任务运行全量门禁或全量测试。批次收敛后进入 `VERIFICATION`，运行一次本地全量门禁总入口 `bash openspec/scripts/run-gates.sh`（它已包含工作流自检，不要再前置 `run-workflow-gates.sh`）；CI 按分项执行全量检查。任务内检查失败阻断该任务候选复核与提交；全量门禁失败阻断验收。Task 块必须自带 Step 2/3 的检查范围，不能只依赖本页说明。
>
> **变更类型**：变更创建时在 `.openspec.yaml` 记录 `x-change-type`，取 `code`、`governance`、`docs`；`tasks.md` 不重复声明。代码变更在验收时必须有 `acceptance.md`；仅需静态核对的治理/文档变更在 `## 验证` 记录结论，不建报告；修改工作流等可执行行为、需要运行用例的治理/文档变更同样按验收规范使用 `acceptance.md`，`## 验证` 只写「验证：见 acceptance.md」。Step 0 按类型读取：代码任务读 `IMPLEMENTATION` 白名单；治理/文档任务读「其他」阶段。
>
> **阶段拆分**：未启用 DDD 时按模式 B：契约/配置/迁移 → 核心逻辑与存储 → 入口与装配；启用 DDD 时按契约/配置/迁移 → 领域层 → 应用层 → 基础设施与装配。
>
> **任务粒度**：一个 Task 对应一个可独立提交、可独立复核的最小变更单元；同一文件的连续小改动合并为一个 Task，跨文件的独立变更拆开。粒度判断写入 Review Focus 的「覆盖任务」列。

## Review Focus

<!-- 3–5 条测试覆盖不到、但用户最可能遇到的输入或失败模式；每条注明由哪个任务覆盖。
     禁止写「注意错误处理」「注意并发安全」这类泛泛内容；每条必须具体到输入/失败模式 + 覆盖任务。
     生成时必须替换为至少一条真实条目，不得把占位说明或示例当成真实内容保留。 -->

## Phase 1: <!-- 阶段名称 -->

### Task 1.1: <!-- 任务名称 -->

**Files:**
- Create: `<!-- 精确路径 -->`
- Modify: `<!-- 精确路径 -->`
- Test: `<!-- 精确路径；无测试时写「无」并说明检查命令 -->`
- 路径来源：`design.md` 放置决议表第 N 行（替换为实际行号）；实施阶段不得自创或改写路径，发现不适用时退回 `design.md` 修正。

**规范条款：**
<!-- 提案阶段按任务静态绑定叶子条款编号，不写摘要、不复制规范正文；不得引用含编号子条款的分组标题（如 §3.1 应拆为 §3.1.1、§3.1.6）。执行者 Step 0 必须读原文并补入实际命中的其他条款。 -->
- 代码规范 §<叶子条款编号>
- 项目规范 §<叶子条款编号>
- 测试规范 §<叶子条款编号>
<!-- 不涉及的规则行删除；治理/文档任务写：- 无（治理/文档任务，按 AGENTS.md「其他」阶段读取被维护的治理文件及关联条款）。 -->
<!-- 治理/文档任务删除上述代码条款，改写为：- 无（治理/文档任务，按 AGENTS.md「其他」阶段读取被维护的治理文件及关联条款）。 -->

**Interfaces:**
- Consumes: <!-- 上游签名或契约 -->
- Produces: <!-- 后续任务依赖的类型或函数 -->

（关联：`BR-xx` / `AC-xx`；纯基础设施写「BR：无，依据：…」。）

- [ ] **Step 0: 写前读规（IMPLEMENTATION / 治理）**
  - 代码任务：在实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读取《项目规范》《代码规范》及命中的补充条款；对照上方「规范条款」中的每个叶子条款读取原文，不得只看编号或摘要。实现中若动作命中声明外条款或补充规范，补入清单并按原文执行。可用 `python openspec/scripts/check-workflow.py --list-clauses` 查询可用叶子条款。
  - 纯治理/文档任务：读 `AGENTS.md` 的「其他」阶段，只读被维护的治理文件及其关联条款，不加载代码/测试/DDD 正文。
  - 主执行者和子 Agent（含审查者、续跑、返修）逐任务本人读规，旧记录、摘要或他人已读不能替代。写入或运行会写文件的生成命令前，说明实际工作树、读取路径、关键条款编号及落实方式；读不到规范即停止。
  - 适用范围不明、设计或派发与规范冲突、需要例外时，说明条款与影响，只暂停受影响部分并请用户裁决，不自行放宽。
  <!-- 按 x-change-type 删除不适用的读规要求，保留共同要求。 -->
- [ ] **Step 1: 实现**
  <!-- 文件、签名、关键选择；不贴完整函数体 -->
- [ ] **Step 2: 定向验证**
  <!-- 行为验证写进程内单元测试名、输入、必要的依赖替身和适用的断言。仅需静态核对时列出适用的检查。Run 只列本任务受影响范围的定向测试或检查，不写全量门禁或全仓测试；结构检查会拒绝 `go test ./...`、`go vet ./...`、`run-gates.sh`、`run-workflow-gates.sh` 等全量命令。使用 Superpowers 时按所选工具的测试步骤执行。 -->
  Run: `<!-- 适用的测试或检查命令 -->`
  Expected: <!-- 该命令应验证的具体结果 -->
  失败即修复并重跑；通过后进入 Step 3。本步骤不触发正式验收。
- [ ] **Step 3: 写后检查与独立规范复核**
  - 实现者用 `git status --short --untracked-files=all` 对照任务基线核对实际改动（含未跟踪文件），区分手写与生成物；**先核对 Step 2 的定向测试或检查结果仍适用且与实际改动一致，只有后续改动影响结果时才重跑该项，不无条件重复执行**。随后只做改动路径的结构/落位核对（用 `python openspec/scripts/check-workflow.py --change-dir` 指向当前变更目录，`changeRoot` 由 `openspec status --change 变更名 --json` 取得），以及改动文件或受影响包的适用静态规则（如适用的 `gofmt -l <改动文件>`、`go vet ./<受影响包>/...` 或规则命令）；失败即修复并只重跑受影响的检查。**不逐任务运行全量门禁**（`bash openspec/scripts/run-workflow-gates.sh`、`bash openspec/scripts/run-gates.sh`、`go vet ./...`）或全量测试；本地全量门禁只在批次收敛后的 `VERIFICATION` 运行一次 `bash openspec/scripts/run-gates.sh`，CI 按分项执行全量检查。未配置、未运行或无法在任务内定向的检查不得写成通过，并应说明留待全量验收。
  - 批次收敛后的全量验收或 CI 运行 `go run ./openspec/scripts/rulecheck`；它已跨平台处理换行并对修改文件做 gofmt 比较，不得只看某个格式化命令的退出码；若输出任何发现，先修复再复核。
  - 主执行者运行 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir <changeDir> --task <TaskID>`，记录返回的 `tree:<sha>`、manifest、审查包与候选文件快照目录。候选只包含本任务 `Files` 的修改、新增（含未跟踪）和删除，不修改真实 index/HEAD。随后运行 `python -X utf8 openspec/scripts/sdd_candidate.py record --change-dir <changeDir> --task <TaskID> --manifest <候选目录>/manifest.json`，从 manifest 和 `implementer-result.json` 自动回填 `复核候选`、`实现者` 与 `行为证据`（命令、退出码、证据位置）；不写 `复核者`、规范证据表结论/证据或勾选状态。
  - 主执行者运行 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role reviewer --manifest <候选目录>/manifest.json` 生成 `dispatch-reviewer.md`，再派发 fresh、非实现者审查者；生成件已含完整任务块、候选 ID、manifest、审查包和候选文件快照路径。审查者本人读取 `.agents/rules/` 中适用的规范原文，逐条对照「规范条款」并按下表填写每个叶子条款的结论、文件位置或证据。实现者自检不能替代；审查对象不是提交区间，不要求先提交；复核判断不由脚本代填。
  - 审查不通过时，实现者修复并重做受影响的定向验证与检查；审查者只复查受影响改动。按 SDD 修复循环最多 5 轮；仍不通过则停止并报告未通过条款、差异与阻塞原因，不提交、不勾选。
  - 无独立审查者时，规范证据记「未验证」并停止；机械检查或测试通过不能替代独立复核。
  - 行为与规范结论分别写入下方证据；本步骤只做任务内定向验证和规范复核，不触发正式验收。
- [ ] **Step 4: 提交（仅在 Step 3 独立复核通过后）**
  实现者不得提前提交。主执行者核对待提交内容与复核通过的同一候选一致且只含本任务范围与证据回填；未复核、未通过或证据失效时，不提交、不勾选。复核后若再改动，先重做受影响复核并取得新候选。
  ```sh
  git add --intent-to-add -- <本任务新增文件及本变更记录>
  git commit --only -m "<!-- 类型: 描述 -->" -- <已复核任务文件> <本变更证据与记录路径>
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest <候选目录>/manifest.json --commit HEAD
  ```
- **行为证据**：命令 `<cmd>`；退出码 `<0/nonzero>`；证据位置 `<文件:行 或命令输出定位>`（多个命令或位置可重复本行；由 `record` 自动回填）。
- **规范证据**：
  - 实现者：`<实现者标识>`
  - 复核者：`<非实现者标识>`
  - 复核候选：`tree:<40或64位小写十六进制SHA>`（由 `sdd_candidate.py snapshot` 返回，必须与审查包一致）
  <!-- 每条绑定的叶子条款复制一行；不得省略；勾选前每行结论必须为通过且证据非空。 -->
  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 代码规范 §<叶子条款编号> | `<通过/不通过/未验证>` | `<文件:行；复核说明>` |

## 验证

<!-- 代码变更以及修改可执行行为、需要运行用例的治理/文档变更，在提案阶段只在本节写「验证：见 acceptance.md」；正式验收时在同目录创建或更新 acceptance.md，记录实际验收证据。仅需静态核对的治理/文档变更：直接记录候选、结论、内容、链接、格式及适用结构检查结果，不建报告。填好本节后删除此提示。 -->
