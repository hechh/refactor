# OpenSpec 企业工作流使用说明

本文档说明本仓库当前研发工作流的实际操作方式，面向需求提出者、提案设计者、实现者与复核者。它是使用指南，不替代规范正文；出现冲突时，以仓库根 [AGENTS.md](../AGENTS.md) 和 [openspec-ddd-enterprise Schema 说明](schemas/openspec-ddd-enterprise/README.md) 为准。

## 1. 流程总览

```text
Explore 讨论
  -> REQ_ANALYSIS 需求分析 -> 01-requirements-baseline.md
  -> 可选 DDD_DESIGN 领域设计 -> 02-ddd-architecture.md
  -> Propose 提案设计 -> proposal.md / design.md / tasks.md
  -> IMPLEMENTATION 逐任务实施（SDD + 未提交候选 + 独立复核 + 提交并 verify）
  -> VERIFICATION 候选收敛后的正式验证与验收
  -> Archive 归档
```

阶段由**当前实际活动**决定，不是由目录名、旧计划或历史阶段决定。切换活动后，主执行者和每个子 Agent 都要按当前活动重新读取适用规则；摘要、旧记录或别人已读不能替代本人读规。

核心原则：

1. **需求、设计、任务分开做**：需求阶段不写代码架构，设计阶段不擅自改变业务规则。
2. **先有可执行计划，再有代码**：`tasks.md` 使用 tasks v3，静态绑定叶子规范条款。
3. **先未提交候选，再独立复核，最后提交**：禁止通用 SDD 的“先提交、再审查提交区间”。
4. **同一候选、同一验收**：复核后改动必须生成新候选并复审；验收以实际测试与独立复核证据为准。
5. **权威证据在 `tasks.md` / `acceptance.md`**：`.superpowers/sdd` 下的 ledger、简报、报告和审查包只是执行草稿。

## 2. 前置约定

- 从当前工作树的 Git 根目录运行命令，可用 `git rev-parse --show-toplevel` 定位。
- 先复用目标变更。需要保存制品且变更尚未创建时，运行 `openspec new change <change-name>`。名称使用 kebab-case，默认使用项目配置中的 `openspec-ddd-enterprise` Schema。
- 创建后立即在 `openspec/changes/<change-name>/.openspec.yaml` 填写 `x-change-type`，取值为 `code`、`governance` 或 `docs`。结构检查据此在生成 `tasks.md` 前核对代码变更的设计。
- 只将本任务声明的改动纳入候选和提交，使用明确的文件路径。

## 3. 各阶段怎么用

### 3.1 Explore：讨论问题，按需进入需求分析

可以先自由讨论问题、读代码、比较方案。Explore 是思考姿态，不是强制产出步骤；需要沉淀需求时进入 `REQ_ANALYSIS`。

对 Agent 可以直接说：

```text
使用 openspec-explore 和我讨论 <需求>。
现在进入 REQ_ANALYSIS，按仓库规范先核实现状，再一起澄清需求。
讨论结论整理到当前变更的 01-requirements-baseline.md。
```

`REQ_ANALYSIS` 的加载规则与产出：

- 主规范：`.agents/rules/需求分析规范.md`。
- 涉及对外接口、错误码、配置分组或存储字段时，按命中条件读取《项目规范》的「契约约定」；不在需求阶段加载代码、测试或 DDD 规范。
- 产出 `01-requirements-baseline.md`，应至少明确范围与非目标 `R-xx`、业务规则 `BR-xx`、业务流程与状态规则、验收标准 `AC-xx`、接口/配置/存储契约影响、歧义与未决项。
- `AC-xx` 要写成可由单元测试断言的返回值、错误、状态变化和副作用；不得要求启动服务子进程或断言进程退出码。
- 业务规则不明确时，记录实际缺项、影响范围和恢复条件，只暂缓依赖该决定的工作；不自行脑补。

### 3.2 DDD_DESIGN：可选，只设计业务模块内部

需要梳理领域模型、业务边界、职责归属、依赖方向或事务并发语义时，才进入 `DDD_DESIGN`。不是每个变更都需要 DDD。

```text
进入 DDD_DESIGN。只分析 internal/module/<业务模块>/ 内部，
基于 01 中已确认的规则，输出或更新 02-ddd-architecture.md。
```

边界：

- 只设计 `internal/module/<业务模块>/` 内部的领域层、应用层、模块内适配和事务决策。
- 不将 `protobuf/`、`internal/contract/`、`internal/shared/`、`framework/`、`pkg/`、`cmd/`、`internal/bootstrap/` 重新做领域建模。
- 模块外改动不是“不受规范”，而是不属于 DDD 设计：在 `design.md` 的放置决议表中单列并标记「非 DDD 设计」。
- 不采用 DDD 时可以不创建 `02`；后续 `design.md` 写 `<!-- ddd-status: disabled -->`。
- 采用 DDD 时才写 `<!-- ddd-status: enabled -->` 并引用 `02`。

### 3.3 Propose：生成提案、设计和任务

对 Agent 说：

```text
使用 openspec-propose 处理当前变更 <change-name>。
复用已有 01，必要时整理为轻量基线；生成或更新 proposal.md、design.md、tasks.md。
design 同时保留放置决议表和归属裁决块，按编号引用需求基线并只补影响实现的决策；tasks 使用 tasks v3 和企业 Schema。
```

产物与要点：

| 产物 | 作用 | 关键要求 |
| --- | --- | --- |
| `proposal.md` | 动机、范围、风险 | 引用 `01`；不写具体代码路径 |
| `design.md` | 影响实现的决策、契约、放置、归属 | 按 `R-xx` / `BR-xx` / `AC-xx` 编号引用 `01`，不重抄业务时序、状态规则或验收标准；包含放置决议表和唯一归属裁决块；设置 `ddd-status` |
| `tasks.md` | 可执行计划 | v3 标记、叶子条款、Files、Interfaces、Run/Expected、Step 0～4 |

`01-requirements-baseline.md` 是业务时序、状态规则和验收标准的唯一来源；`design.md` 只按编号引用并补充影响实现的决策，不重抄或重绘基线已有的业务时序或状态机。

`design.md` 的两张表职责不同：

- **放置决议表**：回答“这个产物是什么角色、落到哪个具体路径、依据什么规则”。
- **归属裁决**：回答“每条需求/规则归哪个业务模块或平台角色、是否有代码变更、复核状态如何”。

归属裁决单位是**业务模块**（`internal/module/<业务模块>/`）或实际平台角色，不是“功能模块”、页面、接口或用例。若一个功能跨多个业务模块，必须逐模块裁决；只读依赖模块写「无代码变更」。纯底座代码变更是否可写 `affected-modules: 无`，以及共享路径涉及的只读业务模块如何登记，见[设计模板 §3.4](schemas/openspec-ddd-enterprise/templates/design.md#34-归属裁决module-attribution)。纯治理和文档变更按占位行处理。

`tasks.md` 顶部必须有（变更类型由 `.openspec.yaml` 的 `x-change-type` 声明，不写入 `tasks.md`）：

```markdown
<!-- plan-format: v3 -->
<!-- sdd-candidate-format: tree -->
```

任务写法要求：

- 每个任务有 `### Task <id>: <名称>`、Files、规范条款、Interfaces 和 Step 0～4。
- 规范条款只能引用叶子条款，只写规则名与编号，不复制正文；可用：
  ```powershell
  python -X utf8 openspec/scripts/check-workflow.py --list-clauses
  ```
- Files 的路径来自 `design.md` 放置决议与归属裁决，不自行新造路径。
- 每个任务有可执行 `Run:` 与对应 `Expected:`。
- 修改工作流等可执行行为、需要运行用例的治理/文档变更也按验收规范写 `acceptance.md`；只做静态核对的治理/文档变更才直接在 `tasks.md` 的 `## 验证` 记录结论。

代码变更在生成 `tasks.md` 前也必须运行同一检查器；此时不要求 `tasks.md` 存在，但会校验 `x-change-type`、`design.md` 的能力归属与独立设计复核：

```powershell
python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/<change-name>
```

全部制品生成后校验：

```powershell
openspec status --change <change-name> --json
python -X utf8 openspec/scripts/check-workflow.py --change-dir <changeRoot>
openspec validate <change-name> --strict
```

从 `status` 的输出取 `changeRoot`。Schema 校验由工作流自检执行。改变 Schema 或模板时也可单独运行 `openspec schema validate openspec-ddd-enterprise`。正式验收另见第 5 节。

## 4. 用 SDD 执行提案

### 4.1 使用入口

对 Agent 说：

```text
使用 subagent-driven-development 执行 <change-name> 的 tasks.md。
必须先加载仓库本地适配技能 openspec-sdd-enterprise，
遵守 tasks v3 的 Step 0 / Step 3 / Step 4 门禁，实现者不得提前提交。
```

必须加载的本地适配入口：

- 技能：[.agents/skills/openspec-sdd-enterprise/SKILL.md](../.agents/skills/openspec-sdd-enterprise/SKILL.md)
- 实现者派发模板（由 `sdd_candidate.py dispatch` 填充）：[implementer-prompt.md](../.agents/skills/openspec-sdd-enterprise/implementer-prompt.md)
- 审查者派发模板（由 `sdd_candidate.py dispatch` 填充）：[task-reviewer-prompt.md](../.agents/skills/openspec-sdd-enterprise/task-reviewer-prompt.md)

上游通用 SDD 的规定只有不与本仓库冲突时才可沿用；发生冲突时以 `tasks.md` v3 和本地适配技能为准。

### 4.2 每个任务的执行循环

主执行者、实现者、复核者各司其职：

```text
记录任务基线 BASE
  -> dispatch --role implementer 从任务块生成实现者派发材料
  -> 实现者实现、受影响测试与路径/规则检查，写 implementer-result.json，停在未提交候选（不得 commit）
  -> 主执行者生成候选 snapshot（tree:<sha> + manifest + review + files）
  -> record 回填复核候选、实现者和行为证据
  -> dispatch --role reviewer 生成审查者派发材料
  -> fresh、非实现者复核者逐条审查不可变候选并填写判断
       -> 不通过：修复 -> 更新结果 -> 重新 snapshot -> record -> dispatch -> 复审，最多 5 轮
       -> 通过：主执行者回填复核者结论与证据并勾选
  -> 主执行者只提交已复核文件与本变更记录
  -> 主执行者运行 verify，确认提交内容与已复核候选一致
```

任务开始时主执行者从任务块生成实现者派发材料，不再手工复制；实现完成后 `snapshot`，再用 `record` 回填，再生成审查者派发材料：

```powershell
# 1. 从完整 Task 块生成实现者派发材料，并创建 implementer-result.json 骨架
python -X utf8 openspec/scripts/sdd_candidate.py dispatch `
  --change-dir openspec/changes/<change-name> `
  --task <TaskID> --role implementer

# 2. 实现完成后生成不可变候选，再回填候选 ID、实现者和行为证据
python -X utf8 openspec/scripts/sdd_candidate.py snapshot `
  --change-dir openspec/changes/<change-name> `
  --task <TaskID> --base <BASE>
python -X utf8 openspec/scripts/sdd_candidate.py record `
  --change-dir openspec/changes/<change-name> `
  --task <TaskID> `
  --manifest .superpowers/sdd/<change-name>/task-<TaskID>/candidate-<short>/manifest.json

# 3. 生成审查者派发材料（含完整任务块、候选、manifest、审查包和快照路径）
python -X utf8 openspec/scripts/sdd_candidate.py dispatch `
  --change-dir openspec/changes/<change-name> `
  --task <TaskID> --role reviewer `
  --manifest .superpowers/sdd/<change-name>/task-<TaskID>/candidate-<short>/manifest.json
```

定向验证前后，按派发说明用同一任务基线运行 `snapshot --id-only`。该命令检查受测工作树中的已跟踪文件与非忽略新增文件是否与候选一致，允许本变更记录和执行草稿发生变化。若出现候选范围外的代码或测试输入改动，先隔离再验证。两次 ID 一致时，将它和实际命令、退出码及证据位置填入生成的 `implementer-result.json` 骨架。交接时简报状态和仍待处理的问题，命令结果以 JSON 为准。

`record` 核对实现结果中的 `candidate` 与审查快照一致后，回填复核候选、实现者和行为证据。候选变化后，若仍留有复核者、逐条复核证据或复核/提交勾选，脚本会拒绝回填。由主执行者先撤回失效证据，再为新候选记录结果并送审。历史实现结果缺少 `candidate` 时，重新取得与当前候选匹配的验证结果。

任务内 Step 2 执行受影响测试或定向检查。Step 3 核对 Step 2 的结果，仅在后续改动影响结果时重跑，并检查当前变更的结构、落位和改动路径的适用规则。全量检查在候选收敛后执行，见第 5 节。

#### Step 0：写前读规

- 主执行者和每个子 Agent（实现者、审查者、续跑者、返修者）都要在实际工作树根读取 `AGENTS.md`，再按当前阶段读取规范原文。
- `IMPLEMENTATION` 代码任务读《项目规范》《代码规范》，涉及测试时读《测试规范》适用条款。
- 治理/文档任务按「其他」阶段只读被维护的治理文件及其关联条款，不加载代码/测试/DDD 正文。
- 派发文件由 `dispatch` 从任务块生成，自动带实际工作目录、目标阶段、完整任务块（含规范条款与 Step 0/3/4 门禁）、定向命令和预期结果；不复制规范正文。
- 实现者不得派生审查者，不得用自检代替独立复核。

#### 生成候选

`snapshot` 输出如下，可加 `--json` 获取机器可读结果。

- 候选标识：`tree:<sha>`
- 基线提交
- `manifest.json`
- 审查包 `review.md`
- 候选文件快照目录 `files/`

默认输出在 `.superpowers/sdd/<change-name>/task-<TaskID>/candidate-<short>/`。

工具行为：

- 只按该任务 `Files` 声明的路径从真实工作树构图，包含修改、删除、未跟踪新增、有效改名。
- 不纳入任务外改动、无关暂存、未声明未跟踪文件或变更记录目录。
- 不修改真实 index、HEAD 或分支。
- 按声明动作校验实际状态：Create 必须工作树存在且基线没有；Modify 必须基线和工作树都存在；Delete 必须基线存在且工作树已移除；Rename/Move 校验源已移除、目标存在且源在基线。
- 内容不变时 `tree` 标识稳定；任务内文件改动后生成新标识，旧复核失效。

#### 独立复核

- 主执行者运行 `dispatch --role reviewer --manifest <候选目录>/manifest.json` 生成审查者派发材料，再派发 **fresh、非实现者** 审查者；生成件已含完整任务块、候选 ID、manifest、审查包和候选文件快照目录。
- 审查者读实际候选快照和规范原文，逐条核对绑定叶子条款，给出 `通过/不通过/未验证`、文件位置或证据。
- 行为证据和规范证据分别记录；测试通过不能代替规范复核。
- 修复在实现者侧进行，审查者不改文件、不提交、不再派生审查者。
- 同一任务最多 5 轮；仍不通过就停止并报告，不提交、不勾选，不能用 ruling/parked 放行。
- 无独立审查者时，规范证据记「未验证」并停止，不提交、不勾选。

#### 回填证据与提交

复核通过后，主执行者核对回报中的候选 ID 与任务记录一致，再回填独立复核者的署名和逐条规范证据，并勾选任务。

然后**只提交已复核的任务文件与本变更记录**。不要 `git add -A` 后直接 `git commit`。可先对新增文件做 intent-to-add，再用显式路径 `--only` 提交：

```powershell
git add --intent-to-add -- <本任务新增文件或本变更目录>
git commit --only -m "<提交说明>" -- <已复核任务文件> <本变更记录目录>
```

提交后必须运行：

```powershell
python -X utf8 openspec/scripts/sdd_candidate.py verify `
  --manifest .superpowers/sdd/<change-name>/task-<TaskID>/candidate-<short>/manifest.json `
  --commit HEAD
```

`verify` 检查：

- 提交是快照基线的直接子提交。
- 每个声明路径的 mode/type/oid 与已复核候选树一致。
- 提交没有漏交、重新带回已复核删除、篡改或夹带任务与变更记录之外的路径。

退出码非零时，不得进入下一任务，也不得判该任务通过。

### 4.3 SDD 禁止事项

以下做法在本仓库不合规：

- 要求实现者先 `git commit`，再按 `BASE..HEAD` 做任务审查。
- 用上游 `review-package` 提交区间代替未提交候选快照。
- 审查者只看实现者摘要、测试退出码或总体印象。
- 复核后又修改候选，却沿用旧候选的复核证据提交。
- 达到 5 轮上限后用 ruling、parked finding 或“不影响 AC”自行放行。
- 把 `.superpowers/sdd` 的 ledger、报告或审查包当作 `tasks.md` / `acceptance.md` 的正式证据。
- 手抄任务块或候选路径代替 `dispatch`；用脚本代填 `复核者` 的逐条判断或绕过独立复核。

## 5. 正式验证与验收

所有任务和候选收敛后，显式切换阶段，对 Agent 说：

```text
候选已收敛，显式进入 VERIFICATION。
按测试规范和验收规范对同一候选运行全量适用检查，核对证据并完成独立复核。
```

进入 `VERIFICATION` 后只做验证与取证，不修改生产代码和测试。发现问题或缺少用例，退回 `IMPLEMENTATION` 修复并重新收敛。

### 5.1 验收证据落点

| 变更类型 | 验收方式 |
| --- | --- |
| `code` | 必须创建 `acceptance.md`；`tasks.md` 的 `## 验证` 只写「验证：见 acceptance.md」 |
| `governance` / `docs`，仅静态核对 | 直接在 `tasks.md` 的 `## 验证` 记录结论，不建报告 |
| `governance` / `docs`，修改可执行行为或需要运行用例 | 同样创建 `acceptance.md`；`tasks.md` 的 `## 验证` 只写「验证：见 acceptance.md」 |

验收证据要求：

- 覆盖全部适用的 `BR-xx` / `AC-xx`，记录实际测试命令、退出码、命中的用例和断言结果。
- 业务行为证据使用进程内单元测试，断言返回值、错误、状态变化、允许或禁止的副作用；真实外部组件、完整服务和端到端检查属于另行要求的工程验证。
- 规范项由非实现者独立复核并署名；无独立复核记「未验证」，不能判通过。
- 验收报告模板见 `openspec/schemas/openspec-ddd-enterprise/templates/acceptance.md`。
- 单元测试证据只是业务行为证据，不能单独给出正式验收结论。

### 5.2 验收检查命令

运行 `openspec status --change <change-name> --json`，核对 `requirements-baseline`、`proposal`、`design`、`tasks` 均已完成，并取得 `changeRoot`。

对本次变更运行一次验收结构检查。代码变更在该命令后加 `--require-implementation`，同时核对实现锚点。

```powershell
python -X utf8 openspec/scripts/check-workflow.py --change-dir <changeRoot> --require-acceptance
openspec validate <change-name> --strict
```

对同一候选运行一次 `bash openspec/scripts/run-gates.sh`。总入口包含工作流自检和适用的 Go 门禁。含 `go.mod` 时，按验收规范执行适用的 Go 全量测试、竞态、并发用例和构建。CI 分项校验工作流、本次差异涉及的活动变更、Go 门禁、`go test -race ./...` 和 `go build ./...`。

Windows 上用 Git Bash 运行，可用 `PYTHON` 指定 Python 3.9+ 解释器。

验收通过并按需归档：

```powershell
openspec archive <change-name>
```

归档前确认正式证据落点已有当前候选的通过结论，必需任务勾选与证据一致；不要只凭 `openspec status`、结构检查或测试通过就归档。

## 6. 常见产物与位置

| 位置 | 用途 | 是否正式证据 |
| --- | --- | --- |
| `openspec/changes/<name>/01-requirements-baseline.md` | 需求基线与 BR/AC | 是（规划） |
| `openspec/changes/<name>/02-ddd-architecture.md` | 可选 DDD 附件 | 是（规划，按需） |
| `openspec/changes/<name>/proposal.md` | 提案动机、范围、风险 | 是（规划） |
| `openspec/changes/<name>/design.md` | 需求引用与实现决策、放置决议、归属裁决 | 是（规划） |
| `openspec/changes/<name>/tasks.md` | 可执行任务、逐任务证据 | 是 |
| `openspec/changes/<name>/acceptance.md` | 正式验收证据 | 是（适用时） |
| `.superpowers/sdd/.../manifest.json`、`review.md`、`files/` | 候选快照与审查材料 | 否（执行草稿） |
| `.superpowers/sdd/.../implementer-result.json` | 实现结果，供 `record` 回填 | 否（执行草稿） |
