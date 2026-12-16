# OpenSpec 自定义 Schema：`openspec-ddd-enterprise`

本 Schema 描述制品和任务流转。[仓库 AGENTS.md](../../../AGENTS.md) 是规范正文加载的唯一入口。制品依赖不触发加载；切换活动不清空会话。

## 一、 制品拓扑与阶段映射

```text
[01-requirements-baseline.md]   <-- Explore / Update 可按需维护，或由 Propose 整理已有需求
           │
           ├──► [02-ddd-architecture.md]  <-- 可选，按需维护（仅业务模块内部）
           │              │
           ▼              ▼
      [proposal.md] ──► [design.md] ──► [tasks.md]   <-- OpenSpec 提案与拓扑任务
                                             │
                                             ▼  (实施收敛后进入 VERIFICATION；不计入规划完成度)
                    [acceptance.md] 或 [tasks.md → 验证]，按变更类型二选一
```

- `01-requirements-baseline.md` 是提案引用的需求制品。Explore 或 Update 按用户本次请求分析、读取、创建、修订或删除它。Propose 可根据已有明确的需求和讨论，在同次提案创建或更新轻量基线。记录未决事项及其影响，仅暂缓依赖该事项的工作。它维护业务时序、状态规则和验收标准；`design.md` 只按 `R-xx` / `BR-xx` / `AC-xx` 编号引用并补充影响实现的决策，不重抄或重绘基线已有的业务时序或状态机。
- `02-ddd-architecture.md` 是可选设计附件，不列入 OpenSpec artifacts。Explore 或 Update 可按请求维护它；`design.md` 用 `ddd-status` 记录提案是否采用 DDD，采用时才引用 `02`。附件只设计 `internal/module/<业务模块>/` 内部；`protobuf/`、`internal/contract/`、`internal/shared/`、`framework/`、`pkg/`、`cmd/`、`internal/bootstrap/` 只读不改；模块外改动在 `design.md` 放置决议表单列并标记「非 DDD 设计」。
- 正式验收核对 `requirements-baseline`、`proposal`、`design`（含放置决议与归属裁决）、`tasks` 四项；报告不在规划图内，不使用 `openspec instructions acceptance`。含代码或需要运行用例时按[验收规范](../../../.agents/rules/验收规范.md)使用[验收报告模板](templates/acceptance.md)；仅需静态核对时直接在任务清单记录正式结论，不建报告。归档前核对适用落点，不能只看 CLI 状态。
- 代码变更必须先通过能力归属门禁：`design.md` 在放置决议前填写唯一 `<!-- capability-ownership -->` 块（能力属性限定为业务能力、运行时机制、共享技术能力），并记录唯一 `<!-- design-review -->` 块的独立设计复核（作者与复核者不同、结论为通过）。拥有权威业务状态、规则或用例的能力归业务模块，不得以通用、跨模块复用、安全底座或使用 Protobuf/Redis 为由归入 `framework/` 或共享角色；框架通过使用方接口、跨模块契约或请求上下文使用其能力，不共享内部持久化模型。非业务行必须使用封闭标记 `机制运行态`、`机制规则`、`机制生命周期`（或 `无`），不得在字段后追加自由文本、会话/账本、业务规则或业务用例描述；归属裁决的对应行必须在「裁决依据」以「能力归属判定：<对应能力行的需求编号，如 R-03>；具体依据」正向引用该判定，不得待定、否定或留空。

## 二、创建与目录结构

按用户请求要把制品写入 OpenSpec 变更时，先复用已有变更。目标变更尚不存在时可以创建脚手架。

```bash
openspec new change <name> --schema openspec-ddd-enterprise
```

此仓库的项目配置已设默认企业 Schema，示例显式指定便于移植。创建后立即在变更目录的 `.openspec.yaml` 写入 `x-change-type: code | governance | docs`；`x-` 前缀是 OpenSpec 支持的扩展元数据命名空间，该字段也是检查器在 `tasks.md` 生成前执行代码设计门禁的唯一类型来源。`.openspec.yaml` 也决定本次变更实际选用的 Schema；`status --json` 的 `planningHome.defaultSchema` 不等同于该 Schema。涉及需同步到主规格的行为时，补齐增量并移除 `skip_specs: true`；新增能力的增量应包含正式的 `## Purpose`，供首次同步使用。

在你的项目仓库或全局 OpenSpec 配置目录中按如下结构放置：

```text
openspec/
└── schemas/
    └── openspec-ddd-enterprise/
        ├── schema.yaml
        └── templates/                  # 可选：放入各产物的标准 Markdown 骨架模板
            ├── requirements-baseline.md
            ├── ddd-architecture.md
            ├── proposal.md
            ├── design.md
            ├── tasks.md
            └── acceptance.md
```

## 三、制品生成与结构检查

使用 `openspec-propose` 时，指定目标变更名。若入口无法继续已有变更，使用 `openspec instructions <artifact> --change <name> --json` 读取所需的 `requirements-baseline`、`proposal`、`design`、`tasks` 制品指令，在同一变更内生成或修订。制品完成后或在需要核对结构的任务中，可对当前变更运行下列命令。

```bash
# changeRoot 从 openspec status --change <name> --json 的 JSON 中读取
python openspec/scripts/check-workflow.py --change-dir <changeRoot>
```

工作流 Python、门禁脚本与 Go 规则检查工具统一放在 `openspec/scripts/`：`check-workflow.py`、`check_changed_changes.py`、`test_check_changed_changes.py`、`lint-rules.sh`、`run-workflow-gates.sh`、`run-go-gates.sh`、`run-gates.sh`、`sdd_candidate.py`、`test_sdd_candidate.py` 与 `rulecheck/`。**本地全量门禁总入口是 `bash openspec/scripts/run-gates.sh`**：它先执行 `run-workflow-gates.sh` 的工作流自检（规则与检查器自检、Schema 校验、候选工具单测，不依赖 Go），含 `go.mod` 时再调用 `run-go-gates.sh` 追加 Go 规则门禁，无 `go.mod` 时跳过 Go。使用总入口时不得再单独前置 `run-workflow-gates.sh` 或 `run-go-gates.sh`；它们是 CI 分项或单独排查的子入口。CI 先运行 `run-workflow-gates.sh`，再按本次 diff 用 `check_changed_changes.py` 校验改动的活动变更目录，最后在存在 `go.mod` 时运行 `run-go-gates.sh`、`go test -race ./...` 与 `go build ./...`。逐任务 Step 2 执行受影响测试或定向检查；Step 3 先核对 Step 2 的结果，仅后续改动影响时重跑，并完成当前变更的结构/落位检查及改动文件或包的适用规则，不运行全量门禁或全量测试；全量门禁在批次收敛后的 `VERIFICATION` 与 CI 执行。

结构检查核对以下内容。

- `.agents/rules/` 中唯一的 `<!-- workflow-skeleton -->` 骨架，以及 `design.md` 的 `<!-- workflow-placement -->` 块中各路径所属的角色。
- `<!-- module-attribution -->` 块与 `affected-modules`。代码变更的归属裁决应覆盖纳入范围的 `R-xx` 与全部 `BR-xx`/`AC-xx`，且路径与角色相符。
- 代码变更的能力归属判定与独立设计复核：检查唯一 `capability-ownership`、`design-review` 块、固定十列表头与必填字段、判定路径不得为 `-`、能力属性与判定角色一致、业务能力的权威状态/规则/用例字段、非业务行的状态/规则/生命周期字段只能填封闭标记 `机制运行态`/`机制规则`/`机制生命周期` 或 `无`（不得追加冒号或自由文本）、实际消费方与依据不得是“所有模块都用”等通用表述、framework/共享角色放置路径必须被判定路径向后覆盖（窄判定不得覆盖宽放置），以及归属裁决中 framework/共享路径行的裁决依据必须以「能力归属判定：<对应能力行的需求编号，如 R-03>；具体依据」正向引用能力归属判定（不得待定、否定或留空）；`affected-modules: 无` 不得绕过业务能力归属。
- 单独维护 `02-ddd-architecture.md` 或 `design.md` 采用 DDD 时，核对附件的 `<!-- ddd-scope -->` 块、章节标记与业务模块内部作用域。
- 检查器先从 `.openspec.yaml` 读取 `x-change-type`：类型缺失或非法、`x-change-type: code` 却没有 `design.md` 都直接失败；代码设计检查在 `tasks.md` 生成前执行，不依赖任务清单存在。`tasks.md` v3 的任务标题、Files/规范条款/Interfaces、Step 0、Step 3 独立复核、Run/Expected 与提交步骤（`Run:` 中的 `go test ./...`、`go vet ./...`、`run-gates.sh`、`run-workflow-gates.sh` 等全量命令会被拒绝）；叶子条款绑定、逐条规范证据表、实现者/复核者署名及已勾选任务的 `复核候选：tree:<完整sha>` 格式均被检查。写入路径属于 `framework/` 相关角色、共享角色或 `pkg/` 的任务必须绑定“业务模块优先”和角色边界叶子条款（涉及 `framework/packet` 时另含通用契约准入条款），不能只绑定命名、生成脚本或错误码条款。候选字段校验只核对记录格式；提交是否仍是已复核内容由 `sdd_candidate.py verify` 核对。可运行 `python openspec/scripts/check-workflow.py --list-clauses` 查看叶子条款，运行 `--self-test` 自检规则目录、v3 校验与能力归属正反例。旧 v2 已完成计划兼容并警告；未完成任务的 v2 计划会失败并要求改用 v3。
- 基线 `ruleset-version` 与 `.agents/rules/VERSION`（`validation` 不一致硬失败，`production` 警告），以及 `acceptance-mode` 与运行模式匹配。

正式验收用 `--require-acceptance` 检查适用的证据落点与结论。代码候选同时用 `--require-implementation` 核对骨架要求的真实锚点。静态检查不验证具体实现。

## 四、核心内置机制

1. **端到端需求可追溯**：从 `01-requirements-baseline.md` 的 `BR-xx` / `AC-xx` 贯穿至 `tasks.md` 任务项、表驱动子测试命名 `[BR-01/AC-01]` 以及 `acceptance.md` 必测项明细。行为验收标准写进程内单元测试可观察的返回值、错误、状态变化和副作用，必要时用替身隔离依赖。验收标准不得要求启动服务子进程或断言服务进程退出码。测试命令的退出码写入执行记录，实际断言结果用于判断是否满足验收标准。
2. **按需 DDD**：在 Explore 或 Update 中实际开展 DDD 分析时按活动读规。正式设计依据已明确的需求；只有本次提案采用 DDD 才引用 `02`。未采用时无需创建空附件；`02` 不参与 `status` 完成度计算。
3. **DDD 作用域**：`02` 只设计 `internal/module/<业务模块>/` 内部的领域模型、应用编排、模块内适配与事务/并发决策；`protobuf/`、`internal/contract/`、`internal/shared/`、`framework/`、`pkg/`、`cmd/`、`internal/bootstrap/` 只读不改。模块外改动在 `design.md` 放置决议表单列并标记「非 DDD 设计」。
4. **归属裁决**：`design.md` 在放置决议表之外维护唯一 `<!-- module-attribution -->` 块，按 `R-xx`/`BR-xx`/`AC-xx` 逐条给出业务模块或实际平台角色、路径、依据与复核状态；`affected-modules` 覆盖全部受影响业务模块，只读依赖写「无代码变更」；纯底座代码变更可写「无」并在裁决依据列标注「平台底座、无业务模块」，角色列填实际非业务模块角色；`tasks.md` 只从放置决议和归属裁决复制路径。
5. **工程约束按阶段生效**：提案使用既有契约和仓库事实，可为任务静态绑定叶子条款编号，绑定读取不视为进入实施阶段；编码仍由实施阶段的白名单加载工程规则，执行者 Step 0 必须读条款原文并补入实际命中的条款。`x-change-type` 为治理/文档时只读治理文件，不加载代码/测试/DDD 正文。
6. **定向验证与验收交接**。逐任务 Step 2 执行受影响测试或定向检查；Step 3 先核对 Step 2 结果，仅后续改动影响结果时才重跑，并完成当前变更的结构/落位检查及改动文件或包的适用规则，不运行全量门禁或全量测试。使用 Superpowers 时，测试步骤按所选工具的实施流程执行。任务中记录适用的验证结果，用 unit-testing 补测仍是实施。批次收敛后可以在同一请求中显式切到正式验收，对同一候选运行一次本地全量门禁总入口 `bash openspec/scripts/run-gates.sh`（已含工作流自检，不单独前置 `run-workflow-gates.sh`）及适用的全量测试；验收不改代码和测试，也不在逐条修复时重复出报告。
7. **可执行的 tasks 计划与本地 SDD 适配**：`.openspec.yaml` 使用 `x-change-type` 声明变更类型（唯一来源）；`tasks.md` 使用 `<!-- plan-format: v3 -->`、`<!-- sdd-candidate-format: tree -->` 与执行门禁，直接作为本仓库 SDD 的执行计划；每个 `### Task <id>` 含 Files、静态绑定的叶子条款、Interfaces、`Run:`/`Expected:`、Step 3 独立规范复核和 Step 4 提交。使用 SDD 前加载本地适配 [openspec-sdd-enterprise](../../../.agents/skills/openspec-sdd-enterprise/SKILL.md) 及本地实现者/审查者提示；通用 SDD 的“先提交后审查”、用 `review-package BASE HEAD` 提交区间审查以及 ruling/parked 放行不适用。主执行者运行 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role implementer` 从任务块生成实现者派发材料；实现者完成实现与验证后停在未提交候选并写入 `implementer-result.json`。主执行者运行 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir <changeDir> --task <TaskID>`，再运行 `record --manifest <候选目录>/manifest.json` 自动回填复核候选、实现者和行为证据，并用 `dispatch --role reviewer --manifest <候选目录>/manifest.json` 生成审查者派发材料；审查者仍逐条独立填写判断。随后以只含任务 Files 的不可变 `tree:<sha>`、审查包和文件快照派发 fresh、非实现者审查者。审查者在规范证据表中为每个绑定叶子条款保留一行、分别署名实现者与复核者；通过前不提交、不勾选；无独立审查者记「未验证」并停止。通过后主执行者仅提交已复核任务文件与本变更记录，再运行 `sdd_candidate.py verify --manifest <候选目录>/manifest.json --commit HEAD`；非零不得判通过。权威进度、行为证据和规范复核结论写在本变更的任务块；SDD 的 ledger、任务简报、实现者报告与审查包可保存在 `.superpowers/sdd/` 作为执行草稿，不作为验收证据。
8. **运行模式与规则冻结**：基线记录 `run-mode`（`production`/`validation`/`autonomous`）、`run-authorization`（仅 validation）与 `ruleset-version`（读 `.agents/rules/VERSION`）；验收记录 `acceptance-mode`。运行期间不修改规则/Schema/模板；`validation` 指纹不一致硬失败，`production` 警告，`autonomous` 不判验收。
9. **能力归属门禁（先判业务模块）**：设计先按《项目规范》§3.4、§3.7 判定能力属性。拥有权威业务状态、业务规则或独立用例的认证、会话、权限判定等能力属于业务模块，框架只做请求管线、接口调用、上下文传递等机制；关键职责不得放进 Markdown 表格后无法被任务引用，必须能由 `--list-clauses` 绑定为叶子条款。`framework/packet` 只放跨进程/跨角色协议；持久化记录、Redis 账本值、状态机快照、内部 DTO 留在所属能力域。设计由未参与编写的复核者记录独立复核结论后，才可生成或执行 tasks；规范高于已批准设计/任务，发现冲突必须退回设计。检查器只做通用结构校验（能力属性、角色一致性、覆盖与条款绑定），不按 `auth` 等名称硬编码；语义判断由独立设计复核承担。

### 功能模块、业务模块与平台底座

- **功能模块、功能特性、页面、接口或用例**是需求分析与能力分解视角，可用于核对影响面，可以跨业务模块或仅是技术能力，不是归属裁决单位。
- **业务模块**是《项目规范》§3.4 的业务能力边界和代码所有权单位；是否构成业务模块取决于是否拥有独立的业务状态和规则，不取决于名称。
- 归属裁决按 `R-xx` / `BR-xx` / `AC-xx` 落到业务模块或实际平台角色和路径。例如：通用时间轮定时器属于平台底座，以实际角色「独立基础库」放到 `pkg/timewheel/`，`affected-modules` 写「无」，裁决依据列写「平台底座、无业务模块」。订单超时关闭的规则与状态仍归订单业务模块，时间轮只是其使用的机制。
- 功能模块跨多个业务模块时，按各业务模块拥有的规则、契约和路径分别列行；不得把页面、接口、用例或技术能力名称直接填作业务模块名。纯底座的非业务模块行只在「业务模块/角色」列填实际骨架角色，不得填「平台底座、无业务模块」等复合描述。

## 五、工作入口

- **Explore / Update** 按用户本次请求讨论或分析需求、领域设计，并在请求范围内读取、创建、修订或删除 `01-requirements-baseline.md` 与可选的 `02-ddd-architecture.md`。按实际活动读规。
- **Propose** 复用已有变更，目标尚不存在时可创建。需要时根据已有明确需求整理轻量基线，再交付 `proposal.md`、`design.md`、`tasks.md`。设计按编号引用需求基线并只补影响实现的决策，包含放置决议表和归属裁决块，按是否采用 `02` 设置 `ddd-status`。变更创建时在 `.openspec.yaml` 写入 `x-change-type`。代码变更在放置前填写能力归属判定块，并由未参与设计的复核者填写 `design-review` 通过结论；生成 `tasks.md` 前运行 `python openspec/scripts/check-workflow.py --change-dir <changeRoot>`，检查器不依赖 `tasks.md` 且不使用其类型标记。`tasks.md` 记录 `plan-format: v3`，规范条款必须引用叶子条款，可用 `python openspec/scripts/check-workflow.py --list-clauses` 查询。
- **执行** 使用 `/subagent-driven-development` 或 OpenSpec apply 执行选定的 `tasks.md`；SDD 必须先加载本地适配 `openspec-sdd-enterprise`。主执行者和子 Agent 逐任务在实际工作树本人读规（含审查者、续跑、返修），写前说明关键条款及落实方式；有冲突或需例外，暂停受影响部分并请用户裁决。规范高于已批准的设计、任务和代码：发现能力归属或角色边界与规范冲突时退回设计阶段，不得以设计已批准、任务已生成或候选与设计一致为由放行。实现者只完成受影响测试、当前变更结构/落位与改动路径适用规则的任务内检查，随后停在未提交候选，不得先提交；全量门禁不在逐任务执行，留到批次收敛后的 `VERIFICATION` 与 CI。主执行者用 `sdd_candidate.py dispatch` 从任务块生成派发材料，`snapshot` 后用 `record` 自动回填候选 ID、命令结果和证据位置（复核判断仍由复核者逐条填写），再派发 fresh、非实现者审查者对照规范原文逐条复核该候选快照，按循环修复并复审，最多 5 轮；规范证据按绑定叶子条款逐条填写，分别署名实现者与复核者；仍不通过或无独立审查者时停止并记「未验证」，不提交、不勾选，不以 ruling/parked 放行。只有复核通过的同一候选才提交，提交后运行 `verify` 核对任务实现文件未偏离；测试通过不能代替规范复核与正式验收。
- **VERIFICATION** 候选收敛后显式切换到 `VERIFICATION`，先对同一候选运行一次本地全量门禁总入口 `bash openspec/scripts/run-gates.sh`（它已包含工作流自检，不再前置 `run-workflow-gates.sh`；CI 按分项运行全量检查），用 unit-testing 执行适用用例，按验收规范记录正式结论并由非实现者复核。用 `python openspec/scripts/check-workflow.py --change-dir <changeRoot> --require-acceptance` 核对适用的验收证据。单元测试证据不能单独判定整体验收。
- **Archive** 在验收通过后归档或合并。
