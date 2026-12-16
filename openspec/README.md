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

- 所有检查命令从仓库根 `D:\project\src\platform-admin` 执行。
- `<change-name>` 使用 kebab-case，与 `openspec/changes/<change-name>/` 对应。
- 新变更优先显式使用企业 Schema：
  ```powershell
  openspec new change <change-name> --schema openspec-ddd-enterprise
  ```
- 当前仓库 Schema：`openspec-ddd-enterprise`，模板位于 `openspec/schemas/openspec-ddd-enterprise/templates/`。
- 创建后立即在 `.openspec.yaml` 写入 `x-change-type: code | governance | docs`；它是变更类型的唯一来源，检查器据此在 `tasks.md` 生成前执行代码设计门禁。旧的 `tasks.md` 类型标记不再生效，已有变更须先补齐该字段。
- 不要把与本次工作无关的既有暂存修改混入候选或提交，不要使用 `git add -A` 清扫工作区。

## 3. 各阶段怎么用

### 3.1 Explore：讨论问题，按需进入需求分析

可以先自由讨论问题、读代码、比较方案。Explore 是思考姿态，不是强制产出步骤；需要沉淀需求时进入 `REQ_ANALYSIS`。

对 Agent 可以直接说：

```text
使用 openspec-explore 和我讨论 <需求>。
现在进入 REQ_ANALYSIS，按仓库规范先核实现状，再一起澄清需求。
讨论结论整理到当前变更的 01-requirements-baseline.md。
```

如果变更还不存在，先在确认要保存制品后创建脚手架：

```powershell
openspec new change <change-name> --schema openspec-ddd-enterprise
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

归属裁决单位是**业务模块**（`internal/module/<业务模块>/`）或实际平台角色，不是“功能模块”、页面、接口或用例。若一个功能跨多个业务模块，必须逐模块裁决；只读依赖模块写「无代码变更」。纯底座变更写 `affected-modules: 无`，角色列填实际骨架角色；纯治理/文档变更按占位行处理。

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
python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/<change-name>
openspec schema validate openspec-ddd-enterprise
openspec validate <change-name> --strict
```

`status`、结构检查和 strict 校验通过只代表制品结构可用，不代表正式验收通过。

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

`dispatch` 从 `tasks.md` 提取完整 Task 块并填充提示模板，生成实现者和审查者的派发文件。定向验证前后，按派发说明用同一任务基线运行 `snapshot --id-only`。该命令检查受测工作树中的已跟踪文件与非忽略新增文件是否与候选一致，允许本变更记录和执行草稿发生变化。若出现候选范围外的代码或测试输入改动，先隔离再验证。两次 ID 一致时，将它和实际命令、退出码及证据位置填入生成的 `implementer-result.json` 骨架中的相应字段。

`record` 核对实现结果中的 `candidate` 与审查快照一致后，回填复核候选、实现者和行为证据。候选变化后，若仍留有复核者、逐条复核证据或复核/提交勾选，脚本会拒绝回填。由主执行者先撤回失效证据，再为新候选记录结果并送审。历史实现结果缺少 `candidate` 时，重新取得与当前候选匹配的验证结果。

任务内 Step 2 执行受影响测试或定向检查；Step 3 先核对 Step 2 的结果，仅后续改动影响时才重跑，并完成当前变更结构/落位检查及改动文件或包的适用规则，不逐任务运行 `run-gates.sh`、`run-workflow-gates.sh`、全量 `go vet ./...` 或全量测试。全部任务收敛后进入 `VERIFICATION`，才运行一次本地全量门禁总入口 `bash openspec/scripts/run-gates.sh`（它已包含工作流自检，不要再前置 `run-workflow-gates.sh`）；CI 按分项执行全量检查。

#### Step 0：写前读规

- 主执行者和每个子 Agent（实现者、审查者、续跑者、返修者）都要在实际工作树根读取 `AGENTS.md`，再按当前阶段读取规范原文。
- `IMPLEMENTATION` 代码任务读《项目规范》《代码规范》，涉及测试时读《测试规范》适用条款。
- 治理/文档任务按「其他」阶段只读被维护的治理文件及其关联条款，不加载代码/测试/DDD 正文。
- 派发文件由 `dispatch` 从任务块生成，自动带实际工作目录、目标阶段、完整任务块（含规范条款与 Step 0/3/4 门禁）、定向命令和预期结果；不复制规范正文。
- 实现者不得派生审查者，不得用自检代替独立复核。

#### 生成候选

主执行者在实现者停下后运行：

```powershell
python -X utf8 openspec/scripts/sdd_candidate.py snapshot `
  --change-dir openspec/changes/<change-name> `
  --task <TaskID> `
  --base <BASE>
```

可选 `--json` 获取机器可读结果。输出包含：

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

实现者完成后，主执行者先运行 `snapshot` 与 `record`：`record` 自动回填候选 ID（`复核候选`）、实现者标识以及行为证据（命令、退出码、证据位置），并保持未复核结论不变。复核通过后，主执行者回填由独立复核者逐条给出的 `复核者`（与实现者不同标识）、每条绑定叶子条款的结论与证据，并勾选任务；不得用脚本代写复核判断。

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
- 批次收敛后的正式验收运行一次 `bash openspec/scripts/run-gates.sh`，并通过 CI 分项取得全量检查结果；逐任务的任务内检查不能记为全量门禁通过，也不能替代正式验收。

### 5.2 验收检查命令

```powershell
# 正式验收的结构检查（含代码候选时追加 --require-implementation）
python -X utf8 openspec/scripts/check-workflow.py `
  --change-dir openspec/changes/<change-name> `
  --require-acceptance

# 代码候选再追加实现锚点检查
python -X utf8 openspec/scripts/check-workflow.py `
  --change-dir openspec/changes/<change-name> `
  --require-acceptance --require-implementation

# 批次收敛后的本地全量门禁总入口（已含工作流自检，不要再单独运行 run-workflow-gates.sh）
bash openspec/scripts/run-gates.sh

# 含 Go 业务模块时，按验收范围执行全量测试、竞态与构建（CI 同样分项执行）
go test -race ./...
go build ./...

# OpenSpec 变更严格校验（Schema 校验已包含在工作流自检内）
openspec validate <change-name> --strict
```

`bash openspec/scripts/run-gates.sh` 是本地全量门禁总入口：先调用不依赖 Go 的 `run-workflow-gates.sh`（规则检测器自检、`check-workflow.py --self-test`、`openspec schema validate openspec-ddd-enterprise` 和候选工具单测），存在 `go.mod` 时再通过 `run-go-gates.sh` 追加 `lint-rules.sh`、`go run ./openspec/scripts/rulecheck` 与 `go vet ./...`；无 `go.mod` 时只完成工作流自检并明确跳过 Go。调用总入口后不得再单独前置 `run-workflow-gates.sh` 或 `run-go-gates.sh`；它们仅是 CI 分项或单独排查的子入口。CI 分项运行工作流自检、Go 门禁、`go test -race ./...` 与 `go build ./...`，并按本次 diff 用 `python openspec/scripts/check_changed_changes.py --base <base> --head <head>` 校验改动涉及的活动 OpenSpec 变更目录。逐任务 Step 2 执行受影响测试或定向检查；Step 3 先核对 Step 2 结果，仅后续改动影响结果时才重跑，并完成当前变更的结构/落位与改动路径或受影响包的适用规则，不运行全量门禁或全量测试；全量门禁只在批次收敛后的验收和 CI 执行。脚本可自动探测 Python；Windows 上请用 Git Bash 执行，必要时可显式设置 `PYTHON` 指向实际 Python 3.9+ 解释器。任务内检查失败阻断该任务的候选复核与提交；全量门禁失败阻断验收与归档。

验收通过并按需归档：

```powershell
openspec archive <change-name>
```

归档前确认正式证据落点已有当前候选的通过结论，必需任务勾选与证据一致；不要只凭 `openspec status`、结构检查或测试通过就归档。

## 6. 可直接复制的工作流提示

```text
使用 openspec-explore，进入 REQ_ANALYSIS，和我分析 <需求>，
完成后生成或更新 01-requirements-baseline.md。
```

```text
进入 DDD_DESIGN，只分析 internal/module/<业务模块>/ 的内部领域设计；
不需要时明确跳过并保持 ddd-status: disabled。
```

```text
使用 openspec-propose 更新当前变更，生成 proposal.md、design.md、tasks.md；
design 含放置决议和归属裁决，tasks 使用 v3 与 tree 候选标记；
生成后运行结构和严格校验。
```

```text
使用 subagent-driven-development 执行 <change-name> 的 tasks.md；
先加载本地 openspec-sdd-enterprise 技能，实现者停在未提交候选，
由 fresh 非实现者审查 tree:<sha> 快照，复核通过后再提交并 verify。
```

```text
候选收敛后显式进入 VERIFICATION，对同一候选运行全量适用检查，
写 acceptance.md（若适用），完成独立复核并给出正式结论。
```

## 7. 常见产物与位置

| 位置 | 用途 | 是否正式证据 |
| --- | --- | --- |
| `openspec/changes/<name>/01-requirements-baseline.md` | 需求基线与 BR/AC | 是（规划） |
| `openspec/changes/<name>/02-ddd-architecture.md` | 可选 DDD 附件 | 是（规划，按需） |
| `openspec/changes/<name>/proposal.md` | 提案动机、范围、风险 | 是（规划） |
| `openspec/changes/<name>/design.md` | 需求引用与实现决策、放置决议、归属裁决 | 是（规划） |
| `openspec/changes/<name>/tasks.md` | 可执行任务、逐任务证据 | 是 |
| `openspec/changes/<name>/acceptance.md` | 正式验收证据 | 是（适用时） |
| `.superpowers/sdd/.../manifest.json`、`review.md`、`files/` | 候选快照与审查材料 | 否（执行草稿） |
| `.superpowers/sdd/.../progress.md` 等 | SDD ledger、报告 | 否（执行草稿） |

完整示例可查看 [harden-sdd-uncommitted-candidates 变更](changes/harden-sdd-uncommitted-candidates/) 及其 [验收报告](changes/harden-sdd-uncommitted-candidates/acceptance.md)。

## 8. 常见问题

**Q：为什么实现者不能先 commit，审查完不行吗？**  
A：本仓库明确以未提交候选为审查对象，先提交再审查违反 tasks v3 Step 3/4。用 `sdd_candidate.py snapshot` 生成 `tree:<sha>` 即可在不提交的情况下审查精确内容。

**Q：测试都通过了，为什么还不能勾选任务？**  
A：测试只是行为证据。还必须有实现者与不同的独立复核者逐条规范证据、实际候选一致性，以及任务内受影响测试、路径与规则的检查结果；全量门禁在批次收敛后的验收与 CI 核对。规范复核不能由测试或自检替代。

**Q：任务中要先跑 `run-workflow-gates.sh`，再跑 `run-gates.sh` 吗？**
A：不需要。`run-gates.sh` 已调用 `run-workflow-gates.sh`；本地全量门禁只运行总入口一次。CI 有意拆开调用两个子入口。逐任务不运行这两个全量入口：Step 2 执行受影响测试或定向检查，Step 3 先核对结果、仅后续改动影响结果时才重跑，并完成结构/落位及改动路径或受影响包的适用规则检查；全量门禁只在批次收敛后的 `VERIFICATION` 与 CI 执行。

**Q：生成候选后我修了一个小问题，旧复核还能用吗？**  
A：不能。候选标识是内容相关的 `tree:<sha>`，任何实现文件改动都会产生新标识，必须重新 snapshot、重新复审受影响内容。

**Q：为什么 `--require-acceptance` 提示缺少 `acceptance.md`？**  
A：当前变更是代码变更，或虽为治理/文档但修改可执行行为并已声明验证依赖验收报告；应先完成测试并写报告，再重跑检查。

**Q：旧的已完成变更显示缺少 marker 的 warning，是失败吗？**  
A：不是。已完成旧 v3 计划缺 `sdd-candidate-format: tree` 只给兼容 warning；新计划或未完成任务缺该标记会失败，并强制 `tree:<sha>` 候选格式。

**Q：Windows 上 `bash openspec/scripts/run-gates.sh` 找不到 python3？**  
A：脚本会依次探测可用 `python3`、`python`；若仍失败，用 Git Bash 并设置 `PYTHON` 为本机实际 Python 3.9+ 可执行文件路径。

**Q：文档、模板、脚本路径在哪里？**  
A：工作流 Python 脚本、门禁 Shell 与 Go 规则检查工具统一在 `openspec/scripts/`：`check-workflow.py`、`sdd_candidate.py`、`test_sdd_candidate.py`、`check_changed_changes.py`、`test_check_changed_changes.py`、`run-workflow-gates.sh`、`run-go-gates.sh`、`run-gates.sh`、`lint-rules.sh` 与 `rulecheck/`；Schema 与模板在 `openspec/schemas/openspec-ddd-enterprise/`；治理规则正文在 `.agents/rules/`。
