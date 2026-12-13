# AGENTS.md

本文件是规范正文的唯一加载入口，承载阶段路由、跨阶段门禁与交接约束；各阶段规范正文在[规则目录](.agents/rules/)，工作流与制品顺序详见[Schema README](openspec/schemas/openspec-ddd-enterprise/README.md)。

> 所有源码文件统一使用 UTF-8 编码；允许并鼓励在原本仅含 ASCII 字符的文件中直接编写或修改为中文注释。


## 阶段白名单

| 当前阶段 | 进入条件 | 主规范（默认加载） | 补充规范（命中条件时加载相关条款） |
| --- | --- | --- | --- |
| `REQ_ANALYSIS` | 用户明确要求进入需求分析阶段 | [需求分析规范](.agents/rules/需求分析规范.md) | 涉及对外接口、错误码、配置分组或存储字段时，加载[项目规范](.agents/rules/项目规范.md)的「契约约定」章节；不加载其骨架、演进与依赖章节、代码规范、测试规范或 DDD 规范，也不因加载补充条款进入其他阶段。 |
| `DDD_DESIGN` | 需求基线已冻结，且用户明确要求进入领域驱动设计分析阶段 | [领域驱动设计规范](.agents/rules/领域驱动设计规范.md) | 决定组件角色与层归属、依赖方向或技术契约的落地方式时，加载[项目规范](.agents/rules/项目规范.md)的相关条款；决定并发、事务、故障等关键行为如何验证时，加载[测试规范](.agents/rules/测试规范.md)的设计适用条款。纯领域建模不加载这两份补充规范。 |
| `IMPLEMENTATION` | 根据既定任务实施、修复或做代码规范复核；包括直接执行、OpenSpec apply 和 Superpowers 代码生成 | [代码规范](.agents/rules/代码规范.md)、[项目规范](.agents/rules/项目规范.md) | 编写、修改、复核或定向执行测试时，加载[测试规范](.agents/rules/测试规范.md)中适用的用例设计、断言、测试组织与定向验证条款；不启用正式验收门禁。 |
| `VERIFICATION` | 候选收敛后明确进入正式验证与验收，运行适用的测试、核对证据或判定验收结果 | [测试规范](.agents/rules/测试规范.md)、[验收规范](.agents/rules/验收规范.md) | 无 |
| 其他 | 普通探索、提案、制品状态检查、规范路由维护，或尚未确定阶段 | 无 | 无 |

- **术语。** 本文件中的「业务模块」指《项目规范》§3.4 的 `internal/module/<业务模块>/`；DDD 作用域、归属裁决和放置决议都以业务模块为单位，不按技术层、功能点、需求单或团队划分。
- **先路由，再读规。** 主执行者和每个子 Agent 先在实际工作树根读取本文件，确认当前阶段与动作，再本人读取主规范及命中条件的补充条款；摘要、旧记录、他人已读不能替代。补充条款只约束触发动作，不批量加载下游规范、不改变阶段；制品依赖、历史阶段、目录名和旧计划不扩大白名单。阶段不明时先明确本次动作；切换阶段保留同一会话的讨论、草稿和待确认事项，按新阶段重新判定，不要求新会话。
- **阶段门禁。**
  - 仅启动 Explore、讨论需求/架构或读取制品，不进入分析阶段；明确启动一个分析阶段不自动启动另一个。
  - **冻结而非审批。** 用户全程参与；制品生成或修订后，以用户明确指示进入下一阶段（如「进入 DDD」「开始提案」「开始实施」，包括会话中已明确给出的后续安排）作为冻结信号。执行者据此登记 `*-confirmation`、写 `confirmed`，记录该指示的原话/时间，不得代填；不额外要求二次确认内容，也不得在用户未指示时自行推进。`confirmed` 只表示该版已冻结为后续输入，不是重新审批内容。
  - `REQ_ANALYSIS` 由用户明确启动；生成 `01-requirements-baseline.md` 后，用户明确指示进入下一阶段即冻结基线：`req-start` 在启动时记录，冻结时写 `req-status: confirmed` 与 `req-confirmation`（该指示的原话/时间）；范围无未关闭阻塞项才可提案；`propose` 不得补写基线；不得以文件存在、CLI 就绪或「需求明确」代替冻结，缺失或未冻结则停止。
  - DDD 可选：基线冻结后由用户明确启动，先登记 `ddd-selection: enabled`，再生成 `02-ddd-architecture.md`，用户指示进入提案即冻结附件（`ddd-annex-status: confirmed` + `ddd-confirmation`）；冻结前停止提案，不消费草稿；未启动保持 `ddd-selection: disabled`，不生成空附件，不阻塞提案。DDD 只设计 `internal/module/<业务模块>/` 内部；`protobuf/`、`internal/contract/`、`internal/shared/`、`framework/`、`pkg/`、`cmd/`、`internal/bootstrap/` 只读不改；模块外改动按《项目规范》放置程序在 `design.md` 中单列并标记「非 DDD 设计」，不写入 `02` 的领域模型、端口或事务决策。
  - `propose` 必须继续同一变更，不执行 `openspec new change`；生成 proposal/design/tasks 后停下，等待用户指示是否实施，不直接实施；用户指示实施即冻结归属裁决（`attribution-status: confirmed` + `attribution-confirmation`）。`design.md` 必须同时包含放置决议表和归属裁决块；业务模块内部改动即使未启用 DDD 也须在放置表落到文件级（按《项目规范》§3.4 的 `module.go`/`routes.go`/`handlers.go`/`service.go` 职责），不得只写模块目录；需求涉及多个业务模块时逐模块裁决，只读依赖也要列出，`tasks.md` 只能从这两张表复制目标路径。
  - 候选收敛后显式进入 `VERIFICATION`，按验收规范判定；单元测试不能单独判定整体验收。
- **读规边界。** 已冻结基线、架构基线、设计、任务是下游输入，读取它们不启用分析阶段；缺少分析结论时请求进入对应阶段，不在提案/实施/验收中补做。生成 design/tasks 时可读《项目规范》的契约、骨架、演进、放置章节作为仓库事实，不加载实施/测试/DDD 正文；维护规范本身时可查阅被维护文档及其关联条款，作为编辑对象。
- **规范冲突仲裁。** DDD 与项目规范同时适用时，目录/包落位、import 白名单以项目规范 §2–§4 为准，具体路径以 design 放置决议为准；DDD 负责层内职责、聚合边界、事件与事务/并发语义。无法同时满足时退回 DDD 设计，不在实现中取舍；项目未设独立 application/presentation 包时按文件职责评审，不新建空包凑层。

## 执行与交接

- **tasks v2。** `tasks.md` 即 `executing-plans` 的计划，使用 `<!-- plan-format: v2 -->`；任务标题、Files/Interfaces、写前读规/失败测试/实现/写后检查/提交、`Run:`/`Expected:` 以 Schema 模板与检查器为准，不在本文件重复；生成后用 `python openspec/check-workflow.py --change-dir <changeRoot>` 校验结构。
- **变更类型。** `tasks.md` 记录 `change-type: code | governance | docs`。代码变更在验收时必须有 `acceptance.md`，`## 验证` 只写「验证：见 acceptance.md」；纯治理/文档变更在 `## 验证` 记录结论，不建报告。代码任务的 Step 0 读 `IMPLEMENTATION` 白名单（《项目规范》《代码规范》，写测试时加《测试规范》适用条款）；治理/文档任务读「其他」阶段，只读被维护的治理文件及其关联条款，不加载代码/测试/DDD 正文。
- **归属裁决。** `design.md` 的归属裁决块按纳入范围内的 `R-xx` 与全部 `BR-xx`/`AC-xx` 逐条给出业务模块、角色、路径、依据和复核状态；`affected-modules` 必须覆盖本次涉及的全部业务模块，只读依赖写「无代码变更」。纯底座代码变更（放置决议至少包含一条真实路径，且只包含业务模块之外的路径，不包含 `protobuf/`、`internal/contract/` 契约路径）可写 `affected-modules: 无`，归属裁决写「平台底座、无业务模块」；涉及 `migrations/`、`internal/shared/` 等共享路径时仍须列出只读依赖模块。归属裁决未冻结（`attribution-status: draft`）不得进入 apply；用户指示实施即冻结，执行者不得代填。
- **逐任务读规与写后检查。** 每个任务由执行者本人完成写前读规与写后检查；同一会话前序任务已读、主执行者已读、任务摘要、他人已读不能替代。子 Agent、续跑、修复同样逐任务执行。
- **证据落点。** OpenSpec 变更的行为/规范证据只写任务块或 `acceptance.md`；非 OpenSpec 变更写交付说明。规范项语义条款由非实现者复核并署名；无独立复核不勾选、不判通过，只能记「未验证」。规范例外登记条款、原因、影响、批准人与复核条件。
- **执行台账。** `.superpowers/sdd` 可作为 `executing-plans` 的执行状态与草稿，但不作为 OpenSpec 任务清单、验收证据或验收依据；验收只读 `tasks.md` 与 `acceptance.md`。
- **运行模式与规则冻结。** 默认 `production`：基线、DDD 以用户指示冻结，验收逐门确认。`validation`：一条授权覆盖基线/DDD/验收三个门；`REQ_ANALYSIS` 的阶段启动仍需用户明确发起，并在 `run-authorization` 写明覆盖范围。基线记录 `run-mode`、`run-authorization`、`ruleset-version`，验收记录 `acceptance-mode`；不得据此声称生产可发布。`autonomous` 仅用于非交付实验，不判验收。运行期间冻结规则/Schema/模板；版本不一致时 `validation` 硬失败、`production` 警告。
- **勾选与验收。** 勾选前核对实际改动（含未跟踪文件）并运行检查；测试、格式或结构检查单独通过不能替代规范检查；批次收敛后对同一候选全量验收，期间只做定向验证；证据失效时撤回对应勾选。具体测试/验收规则见《测试规范》《验收规范》。`status`/`list`/结构检查不表示验收通过。
- **检查入口。** 修改规则、Schema/模板或路径后，用 `openspec status --change <name> --json` 解析 `changeRoot`，运行 `python openspec/check-workflow.py --change-dir <changeRoot>`；提案前加 `--before-propose`，apply 前加 `--before-apply`，验收时加 `--require-acceptance`，含代码候选加 `--require-implementation`。另运行 `openspec schema validate` 与 `openspec validate <change> --strict`。
- **派发。** 提示带实际工作目录、目标阶段、完整任务、已确认契约与预期检查结果；不复制规则正文。

**读过不等于执行。** 列出文件名或声明「已读」不能替代执行；输出结论前按适用条款核对，缺少必要事实或业务决定时说明缺项与影响，只暂缓依赖该缺项的部分。
