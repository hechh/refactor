# AGENTS.md

本文件是规范正文的唯一加载入口，承载活动路由与交接约束。各阶段规范正文在[规则目录](.agents/rules/)，制品与工作流详见[Schema README](openspec/schemas/openspec-ddd-enterprise/README.md)。

> 所有源码文件统一使用 UTF-8 编码；允许并鼓励在原本仅含 ASCII 字符的文件中直接编写或修改为中文注释。


## 阶段白名单

| 当前阶段 | 进入条件 | 主规范（默认加载） | 补充规范（命中条件时加载相关条款） |
| --- | --- | --- | --- |
| `REQ_ANALYSIS` | 当前请求涉及分析、澄清或修订需求，包括 Explore 和 Update 中的相关操作 | [需求分析规范](.agents/rules/需求分析规范.md) | 涉及对外接口、错误码、配置分组或存储字段时，加载[项目规范](.agents/rules/项目规范.md)的「契约约定」章节；不加载其骨架、演进与依赖章节、代码规范、测试规范或 DDD 规范，也不因加载补充条款进入其他阶段。 |
| `DDD_DESIGN` | 当前请求涉及业务模块的领域建模或领域设计修订，包括 Explore 和 Update 中的相关操作 | [领域驱动设计规范](.agents/rules/领域驱动设计规范.md) | 决定组件角色与层归属、依赖方向或技术契约的落地方式时，加载[项目规范](.agents/rules/项目规范.md)的相关条款；决定并发、事务、故障等关键行为如何验证时，加载[测试规范](.agents/rules/测试规范.md)的设计适用条款。纯领域建模不加载这两份补充规范。 |
| `IMPLEMENTATION` | 实施或修复代码，或做代码规范复核，包括通过 `/subagent-driven-development` 或 OpenSpec apply 执行代码任务 | [代码规范](.agents/rules/代码规范.md)、[项目规范](.agents/rules/项目规范.md) | 编写、修改、复核或定向执行测试时，加载[测试规范](.agents/rules/测试规范.md)中适用的用例设计、断言、测试组织与定向验证条款；不启用正式验收门禁。 |
| `VERIFICATION` | 候选收敛后明确进入正式验证与验收，运行适用的测试、核对证据或判定验收结果 | [测试规范](.agents/rules/测试规范.md)、[验收规范](.agents/rules/验收规范.md) | 无 |
| 其他 | 普通探索、提案、制品状态检查、纯文档或治理任务，或尚未确定阶段 | 无 | 无 |

- **术语。** 本文件中的「业务模块」指《项目规范》§3.4 的 `internal/module/<业务模块>/`；DDD 作用域、归属裁决和放置决议都以业务模块为单位，不按技术层、功能点、需求单或团队划分。「功能模块」、功能特性或用例属于需求分析与能力分解视角，可以跨业务模块或仅是技术能力，不是归属裁决单位；页面、接口、用例或技术能力名称不能直接充当业务模块名。是否构成业务模块取决于是否拥有独立的业务状态和规则，不取决于名称。
- **先路由，再读规。** 主执行者和每个子 Agent 先在实际工作树根读取本文件，确认当前阶段与动作，再本人读取主规范及命中条件的补充条款；摘要、旧记录、他人已读不能替代。补充条款只约束触发动作，不批量加载下游规范、不改变阶段；制品依赖、历史阶段、目录名和旧计划不扩大白名单。阶段不明时先明确本次动作；切换阶段保留同一会话的讨论、草稿和待确认事项，按新阶段重新判定，不要求新会话。
- **按请求推进。**
  - Explore 或 Update 中按手头任务开展或修订需求分析及可选 DDD 分析。可在请求范围内创建、查阅、修改或删除 `01-requirements-baseline.md` 和 `02-ddd-architecture.md`，无需另行登记启动或冻结。具体缺项或冲突影响业务决定时，指出受影响的制品或任务，只暂缓依赖该结论的部分。
  - DDD 只设计 `internal/module/<业务模块>/` 内部。模块外改动按《项目规范》放置程序在 `design.md` 中单列并标记「非 DDD 设计」。实际采用 DDD 时引用 `02` 中适用的结论。
  - `propose` 沿用已有目标变更。目标变更尚不存在时按 OpenSpec 流程创建。可以把已明确的讨论整理成轻量 `01`，再生成 `proposal.md`、`design.md` 和 `tasks.md`。`design.md` 保留放置决议与归属裁决两张表；它按 `R-xx` / `BR-xx` / `AC-xx` 编号引用需求基线中的业务时序、状态规则和验收标准，只补充影响实现的决策，不重抄或重绘。代码变更还必须在放置决议前填写唯一的能力归属判定块 `<!-- capability-ownership -->`：先按《项目规范》§3.4、§3.7 判断能力属于业务模块、运行时机制还是共享技术能力，记录权威状态、规则、用例、消费方和判定角色；有权威业务状态、规则或用例的能力不得判为 `framework/` 或共享角色。设计必须由未参与设计的复核者完成归属复核并填写 `<!-- design-review -->`（记录作者、独立复核者、通过结论与依据），未通过不得生成或批准 `tasks.md`、不得进入实现。框架中间件需要业务能力时只通过使用方接口、模块契约或请求上下文获取结果，不共享业务内部持久化模型。业务模块内部改动按《项目规范》§3.4 的职责落到文件级，逐个列出涉及的业务模块及只读依赖，`tasks.md` 只从两张表复制计划路径。每个任务静态绑定叶子条款编号，只写规则名与编号，不写摘要，不复制正文。
  - 直接调用 Superpowers 的 `/subagent-driven-development` 执行所选计划，必须先加载仓库本地适配 [openspec-sdd-enterprise](.agents/skills/openspec-sdd-enterprise/SKILL.md)；执行以 `tasks.md` 的 Step 0 / Step 3 / Step 4 门禁为准：实现者完成实现与定向验证后停在未提交候选，主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role implementer` 从任务块生成实现者派发材料，实现后用同工具 `snapshot` 生成 `tree:<sha>`、审查包与文件快照，再用 `record` 自动回填候选 ID、命令结果和证据位置，并用 `dispatch --role reviewer --manifest <候选目录>/manifest.json` 生成审查者派发材料，由 fresh、非实现者审查者按任务规范条款复核该实际候选；独立复核通过前不提交、不勾选。无独立审查者时规范证据记「未验证」并停止。通用 SDD 的“先提交后审查”、以 `review-package BASE HEAD` 提交区间代替未提交候选，以及达到轮次上限后以 ruling / parked finding 放行均不适用于本仓库。
  - 候选收敛后显式进入 `VERIFICATION`。行为验收使用进程内单元测试，断言单元的返回值、状态和副作用。整体验收按《验收规范》结合适用静态检查与独立复核判定。
- **读规边界。** 需求、DDD、设计和任务制品可按当前请求读取。生成 design/tasks 时可读《项目规范》的契约、骨架、演进、放置章节作为仓库事实。生成 `tasks.md` 的规范条款绑定时，可读取 `.agents/rules/` 中与任务目标相关的条款条文，仅用于绑定叶子条款编号，不视为进入实施阶段；执行者仍须在 Step 0 读取原文并补入实际命中的补充条款。实际开展分析时按其动作加载对应规范。维护规范本身时可查阅被维护文档及其关联条款，作为编辑对象。
- **规范冲突仲裁。** DDD 与项目规范同时适用时，目录/包落位、import 白名单以项目规范 §2–§4 为准，具体路径以 design 放置决议为准；DDD 负责层内职责、聚合边界、事件与事务/并发语义。无法同时满足时退回 DDD 设计，不在实现中取舍；项目未设独立 application/presentation 包时按文件职责评审，不新建空包凑层。**规范高于已批准的设计、任务和代码。** 主执行者、实现者或复核者发现设计与规范冲突时，只暂停受影响部分并退回设计阶段，让设计重新判定、复核并生成新候选；不得以“设计已批准”“候选与设计一致”或“任务要求如此”为由放行。

## 执行与交接

- **tasks v3。** `tasks.md` 即本仓库 SDD 执行计划，新变更使用 `<!-- plan-format: v3 -->` 与 `<!-- sdd-candidate-format: tree -->`；规范条款只能引用叶子条款（可用 `python openspec/scripts/check-workflow.py --list-clauses` 查询），规范证据必须按绑定条款逐条列出，实现者与复核者分别署名且不得相同；新计划的已勾选任务「复核候选」必须写 `tree:<完整sha>`，旧 v3 已完成计划缺标记时只给兼容警告。任务标题、Files/规范条款/Interfaces、写前读规、实现、定向验证、写后检查与独立复核、提交、`Run:`/`Expected:` 以 Schema 模板与检查器为准，不在本文件重复；生成后用 `python openspec/scripts/check-workflow.py --change-dir <changeRoot>` 校验结构。v2 计划只作已完成计划的兼容读取，未完成任务不得再用 v2。
- **变更类型。** 变更创建时立即在 `.openspec.yaml` 记录 `x-change-type: code | governance | docs`，它是唯一类型来源；检查器据此在 `tasks.md` 生成前执行代码设计门禁，不再从 `tasks.md` 读取。代码变更在验收时必须有 `acceptance.md`，`## 验证` 只写「验证：见 acceptance.md」；仅需静态核对的治理/文档变更在 `## 验证` 记录结论，不建报告；修改工作流等可执行行为、需要运行用例的治理/文档变更按验收规范使用 `acceptance.md`，`## 验证` 只写「验证：见 acceptance.md」。代码任务的 Step 0 按本文件的 `IMPLEMENTATION` 白名单读取主规范及命中的补充条款。治理/文档任务读「其他」阶段，只读被维护的治理文件及其关联条款，不加载代码/测试/DDD 正文。
- **归属裁决。** `design.md` 的归属裁决块按纳入范围内的 `R-xx` 与全部 `BR-xx`/`AC-xx` 逐条给出业务模块或平台角色、路径、依据和复核状态；功能模块仅用于核对需求影响面，不作为归属单位。**先判业务模块，再判框架与共享角色**：拥有独立持久化状态、业务规则、生命周期或用例的能力归业务模块；被所有模块使用、技术通用、属于统一安全链路或使用 Protobuf/Redis，不构成进入 `framework/`、共享角色或独立基础库的理由。`framework/` 只承载不拥有业务权威状态和规则的运行时机制；认证或会话账本、TTL、续期轮换、撤销等业务能力由业务模块拥有，框架通过接口、跨模块契约或请求上下文使用结果，不读取其内部持久化模型。所有归入 `framework/` 或共享角色的路径必须对应能力归属判定块，`框架通用契约` 的路径或消息还须证明是跨层/跨进程协议，而不是能力域内部存储模型或内部 DTO。`affected-modules` 必须覆盖本次涉及的全部业务模块，只读依赖写「无代码变更」。纯底座代码变更（放置决议至少包含一条真实路径，且只包含业务模块之外的路径，不包含 `protobuf/`、`internal/contract/` 契约路径）可写 `affected-modules: 无`，在裁决依据列写「平台底座、无业务模块」，并在「业务模块/角色」列填实际骨架角色；涉及 `migrations/`、`internal/shared/` 等共享路径时仍须列出只读依赖模块。归属为 `framework/` 或共享角色但能力归属判定含权威业务状态、规则或用例的，设计复核必须拒绝并退回设计。
- **逐任务读规与写后检查。** 每个任务由执行者本人完成写前读规与写后检查；同一会话前序任务已读、主执行者已读、任务摘要、他人已读不能替代。子 Agent、续跑、修复同样逐任务执行。规范复核按绑定叶子条款逐条写入证据表，给出结论和文件位置或证据；实现者自检或测试通过不能替代独立规范复核；无独立复核时记「未验证」并停止，不提交、不勾选。
- **证据落点。** OpenSpec 变更的行为/规范证据只写任务块或 `acceptance.md`；非 OpenSpec 变更写交付说明。规范项语义条款由非实现者复核并署名；无独立复核不勾选、不判通过，只能记「未验证」。规范例外登记条款、原因、影响、批准人与复核条件。
- **执行台账。** `.superpowers/sdd` 可保存 SDD 执行状态、原生 ledger、任务简报、实现者报告与审查包；这些仅是执行和复核草稿，不作为 OpenSpec 任务清单、验收证据或验收依据。验收仍只读 `tasks.md` 与 `acceptance.md`。
- **运行模式与规则版本。** 默认为 `production`，按验收规范处理。`validation` 在 `run-authorization` 记录适用的验证范围，其结论不作为生产发布依据。基线记录 `run-mode`、`ruleset-version`，验收记录 `acceptance-mode`。`autonomous` 仅用于非交付实验，不判验收。运行期间保持规则、Schema 和模板版本一致。结构检查发现版本不一致时，`validation` 报错，`production` 警告。
- **勾选与验收。** 勾选前核对实际改动（含未跟踪文件）并运行检查；测试、格式或结构检查单独通过不能替代规范检查；批次收敛后对同一候选全量验收，期间只做定向验证；证据失效时撤回对应勾选。具体测试/验收规则见《测试规范》《验收规范》。`status`/`list`/结构检查不表示验收通过。
- **检查入口。** 修改规则、Schema、模板或路径后核对结构。用 `openspec status --change <name> --json` 解析 `changeRoot`，运行 `python openspec/scripts/check-workflow.py --change-dir <changeRoot>`；验收证据结构检查加 `--require-acceptance`，含代码候选加 `--require-implementation`；另运行 `openspec validate <change> --strict`。工作流自检由 `bash openspec/scripts/run-workflow-gates.sh` 执行（规则自检、`openspec schema validate`、`check-workflow.py --self-test` 与候选工具单测），不依赖 Go 或 `go.mod`。**本地全量门禁统一只运行一次 `bash openspec/scripts/run-gates.sh`**：它先执行上述工作流自检，含 `go.mod` 时再调用 `run-go-gates.sh` 追加 `lint-rules.sh`、`go run ./openspec/scripts/rulecheck`、`go vet ./...`，无 `go.mod` 时跳过 Go；不要再在其前单独运行 `run-workflow-gates.sh` 或 `run-go-gates.sh`。CI 按分项调用 `run-workflow-gates.sh`、`python openspec/scripts/check_changed_changes.py --base <base> --head <head>`、`run-go-gates.sh`、`go test -race ./...` 与 `go build ./...`，不调用总入口，因此不重复。逐任务 Step 2/3 只运行受影响测试、当前变更的结构/落位检查及改动文件或包的适用规则，不运行全量门禁或全量测试；全量门禁仅放在批次收敛后的 `VERIFICATION` 验收与 CI。任务内检查失败阻断该任务的候选复核与提交；全量门禁失败阻断验收、归档与 CI 合并。工作流 Python、门禁脚本与 Go 规则检查工具统一放在 `openspec/scripts/`（Go 工具位于 `openspec/scripts/rulecheck/`）；不要迁到易被清理的通用仓库根 `scripts/`、`tools/` 目录。
- **派发。** 派发材料不手工剪贴：实现者派发用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir <changeDir> --task <TaskID> --role implementer` 从 `tasks.md` 的完整任务块生成，审查者派发用 `dispatch ... --role reviewer --manifest <候选目录>/manifest.json` 生成；生成件已带实际工作目录、目标阶段、完整任务块（含规范条款与 Step 0 / Step 3 / Step 4 门禁）、预期检查结果以及候选/审查包/快照路径。实现者把实际命令结果与证据位置写入脚本生成的 `implementer-result.json`；主执行者在 snapshot 后用 `sdd_candidate.py record --change-dir <changeDir> --task <TaskID> --manifest <候选目录>/manifest.json` 自动回填复核候选、实现者和行为证据。`复核者`、每条绑定条款的结论与证据仍由独立复核者逐条判断，不由脚本代填。明确实现者不得提前提交、不得派生审查者；不复制规则正文。复核通过后，主执行者只向已复核候选的声明路径及本变更记录提交，随后运行 `python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest <候选目录>/manifest.json --commit HEAD`；非零即不得判该任务通过。

**读过不等于执行。** 列出文件名或声明「已读」不能替代执行；输出结论前按适用条款核对，缺少必要事实或业务决定时说明缺项与影响，只暂缓依赖该缺项的部分。
