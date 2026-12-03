# 任务清单

## 1. 修正执行入口与任务交接

### Task 1: 修正执行入口与任务交接

**规范：** `.agents/rules/domain-driven-design.md` §一（工作流裁决与四问）；`.agents/rules/test-standards.md` §2.3、§2.4（场景追溯）；`.agents/rules/acceptance-standards.md` §1–3（文档证据）。同会话已读且不变可复用；新会话或上下文缺失须补读。不改代码，不触发 Go 代码落位约束。
**边界：** [提案四问](proposal.md#边界与契约影响声明)：OpenSpec 锁定业务契约，规则文件管工程要求，原 Task 只承载执行；不改工具安装包、示例规格、原有归档或用户文件。
**执行约束：** 先核对本变更规格、设计、当前任务和适用工程规则；实质冲突暂停受影响工作。只在原 OpenSpec 任务单上记录步骤与证据；不为文档验证编写业务单测。
**上下文与交接：** 在项目根执行命令；下列 Markdown 链接以原变更目录 `openspec/changes/harden-openspec-task-execution/` 为基准，不以简报目录为基准。读取[提案](proposal.md)、[设计](design.md)、[增量规格](specs/openspec-task-execution/spec.md)与原任务清单的契约验证表，无前置任务；将命令、环境与结论回填原任务单，交 Task 3。

- [ ] 1.1 修改 `AGENTS.md` 的工作流桥接、`openspec/config.yaml`、`openspec/schemas/ddd-gates/schema.yaml` 与 `openspec/schemas/ddd-gates/templates/tasks.md` 的相关段落；按设计核对权威、原位细化、开工冲突、无增量规格、按需读取、路径与结构化证据。核对已安装的 `executing-plans/scripts/task-start` 从本变更提取的简报，预期块内可以定位全部输入并读到开工核对，不依赖块外文字或 Apply 指令。
- [ ] 1.2 小范围调整 `.agents/rules/domain-driven-design.md` 的并发写保护和 `.agents/rules/test-standards.md` 的拒绝副作用；对照 `.agents/rules/acceptance-standards.md` §2、§6 确认结构化回填不改变验收状态定义。运行 `git diff --check` 和 `openspec validate harden-openspec-task-execution --strict`，预期通过；逐项检查新引用能解析、四份文件未重组、既有业务契约不变。

## 2. 阻断机械可判定的误放行

### Task 2: 阻断机械可判定的误放行

**规范：** `.agents/rules/code-standards.md` §1–2；`.agents/rules/domain-driven-design.md` §一、§三（保持规则归属和依赖）；`.agents/rules/test-standards.md` §1–3、§5；`.agents/rules/acceptance-standards.md` §1–3。已读且不变可复用；新会话、内容更新或上下文缺失须补读。
**边界：** 按[提案四问](proposal.md#边界与契约影响声明)，R3 是结构验证的唯一裁决点，保留 CLI 及 R1、R2、归档跳过行为；真实运行与业务语义仍由人员或 Agent 核对，不做自动勾选、写文件或依赖升级。
**执行约束：** 黑盒使用 `t.TempDir()` 中的最小任务文件和真实 `rulescheck.Analyze`，核对 R3 诊断及行号。先观察目标断言失败，再改生产检查；运行正反例并核对检查不写文档。既有有效样本不降要求，不新增服务和容器。
**上下文与交接：** 在项目根执行命令；链接按原变更目录 `openspec/changes/harden-openspec-task-execution/` 解析。读取[提案](proposal.md)、[设计](design.md)、[增量规格](specs/openspec-task-execution/spec.md)和契约验证清单。Task 1 提供同口径结构，使用其任务模板对照；回填 RED、GREEN、行号和结束时环境、命令、结果、状态，交 Task 3。

- [ ] 2.1 仅在 `tools/rulescheck/test/scenarios_test.go` 新增以 `TestAnalyzeTaskGate` 开头的表驱动回归：对注释、代码围栏、引用、空值、复选框之后字段逐项取反；对无编号、不存在编号、多个编号中一个无效逐项取反；对空报告、整体有条件通过、仅计划、缺实际信息、失败或未验证、无据不适用逐项取反。另验证未勾选规划、有依据不适用、实际证据完整且已勾选的正例。运行 `go test -count=1 -v ./tools/rulescheck/test -run '^TestAnalyzeTaskGate'`，预期现有实现在目标拒绝断言上失败，不接受编译失败替代。
- [ ] 2.2 只修改 `tools/rulescheck/rulescheck.go` 的 R3 及必要的局部解析辅助，按设计实现字段、引用、勾选证据规则。重跑 2.1 定向命令，预期所有子例实际执行并通过；运行 `go test -count=1 ./...`，预期根 Go 模块回归通过。用合格规划稿与独立临时的误放行样本调用 `go run ./tools/rulescheck/cmd/rulescheck -root <根目录>`，分别预期退出 0 和 1；在 Windows PowerShell 记录原始诊断和退出码。

## 3. 验收核对

### Task 3: 核对验收证据

**规范：** `.agents/rules/acceptance-standards.md` §1–7、`.agents/rules/test-standards.md` §2.3、§3、§6、`.agents/rules/domain-driven-design.md` §一、§四；同会话已读且内容不变可复用，其他情况补读。
**边界：** 仅核对、回填已有证据；按[提案四问](proposal.md#边界与契约影响声明)确认没有更改业务契约、写入副作用或测试失败语义。语义评审与机械检查分别记录。
**执行约束：** 证据缺失退回对应任务。不接受计划或退出码 0 代替语义验收。先运行检查器；存在失败或未验证不勾选；整体通过后勾选并立即重跑，失败则撤销。
**上下文与交接：** 在项目根执行；相对链接以原变更目录 `openspec/changes/harden-openspec-task-execution/` 为基准。读取[提案](proposal.md)、[设计](design.md)、[规格](specs/openspec-task-execution/spec.md)、原任务契约验证清单、Task 1 文档核对及 Task 2 RED/GREEN 证据；在同一任务单回填；历史归档不改动。

- [ ] 3.1 逐项回填真实环境、命令或检查、结果及状态，按验收规范填写报告。执行 `go run ./tools/rulescheck/cmd/rulescheck -root .`，预期退出 0；业务/流程证据亦全部通过后勾选，并重跑同一命令验证已勾选分支；非零则撤销勾选。最后运行 `openspec validate harden-openspec-task-execution --strict` 与 `git diff --check`，预期通过。

## 契约验证清单

发起者是本地规划、执行或审查会话；事实来自当前 OpenSpec 产物、项目规则和在途 Markdown，不读取网络或生产状态。采用本地进程内及 CLI 验证，无认证、事务、事件、共享写入、性能或外部依赖要求。路径、空文本、注释、围栏及格式为适用边界；并发、负数、浮点、日历等无对应输入语义，不适用。

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| 单一任务计划 | 细化锁定的任务 | 只改原任务单的实施、验证与交接内容 | 新建设计或计划、私改契约 | 1.1；指令、模板及产物路径核对 | 计划：本地 OpenSpec 与内容检查 |
| 开工核对 | 开工时发现实质冲突 | 可见的前置核对明确停止并回退 OpenSpec | 覆盖锁定行为、直接改代码 | 1.1；核对根指令、实际简报和 Schema 的冲突分支 | 计划：本地打开真实 Task 简报与制品 |
| 可寻址交接 | 交接给尚未加载项目上下文的执行者 | 块内足以定位原输入和适用规范；无增量仍核对既有契约 | 错用简报目录、强读无关规范 | 1.1；`task-start` 摘取与路径核对 | 计划：本地 Git Bash/Superpowers |
| 适用规范措辞 | 无并发写承诺或拒绝允许审计 | 规则仅约束适用的并发风险和契约禁止的副作用 | 强加同步机制、误禁止约定副作用 | 1.2；规则文本与引用检查 | 计划：本地 Git 与文档检查 |
| 可见任务结构 | 字段只在注释中或正文为空 | 定向 R3 诊断，CLI 退出 1 | 改任务文件 | 2.1、2.2；`TestAnalyzeTaskGate` 字段子例及负向 CLI | 计划：本地 Go，见 Task 2 定向命令 |
| 真实引用 | 用例没有对应的追踪项 | 清单行 R3 诊断，所有前缀引用均须存在 | 改任务文件 | 2.1、2.2；`TestAnalyzeTaskGate` 引用子例 | 计划：本地 Go，见 Task 2 定向命令 |
| 可保留规划稿 | 规划稿只有计划 | 无证据不会触发 R3，CLI 退出 0 | 擅填实测、提前验收 | 2.1、2.2；`TestAnalyzeTaskGate` 规划子例及正向 CLI | 计划：本地 Go，见 Task 2 定向命令 |
| 勾选证据门槛 | 验收勾选但未达到证据门槛 | R3 正确定位报告或对应清单行，CLI 退出 1 | 自动勾选或回填 | 2.1、2.2；`TestAnalyzeTaskGate` 勾选负例 | 计划：本地 Go，见 Task 2 定向命令 |
| 可核对的通过记录 | 验收勾选且记录完整 | 不误拒实测行或有据的不适用行 | 将结果宣称为业务验收或真实性认证 | 2.1、2.2；`TestAnalyzeTaskGate` 勾选正例 | 计划：本地 Go，见 Task 2 定向命令 |

## 验收证据报告

实施尚未开始；计划不是实测，业务与工具验收均未判定。
