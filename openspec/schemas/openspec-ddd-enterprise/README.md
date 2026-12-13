# OpenSpec 自定义 Schema：`openspec-ddd-enterprise`

本 Schema 描述制品和任务流转。[仓库 AGENTS.md](../../../AGENTS.md) 是规范正文加载的唯一入口。制品依赖不触发加载；切换活动不清空会话。

## 一、 制品拓扑与阶段映射

```text
[01-requirements-baseline.md]   <-- 在 Explore 中开展需求分析（BR-xx / AC-xx / 全栈契约）
           │
           ├──► [02-ddd-architecture.md]  <-- 在同一 Explore 会话中按需开展领域驱动设计分析（仅业务模块内部）
           │              │
           ▼              ▼
      [proposal.md] ──► [design.md] ──► [tasks.md]   <-- OpenSpec 提案与拓扑任务
                                             │
                                             ▼  (实施收敛后进入 VERIFICATION；不计入规划完成度)
                    [acceptance.md] 或 [tasks.md → 验证]，按变更类型二选一
```

- `01-requirements-baseline.md` 是所有提案的强制前置。启动记录和基线冻结记录分开登记；基线未冻结或该范围仍有阻塞项时，不得生成 `proposal.md` / `design.md` / `tasks.md`。
- `02-ddd-architecture.md` 是可选设计附件，不列入 OpenSpec artifacts；未启用 DDD 时保持不存在，不创建空文件或「不适用」占位，不阻塞后续制品。同一变更的需求基线冻结后，由开发人员明确启动才生成草稿；附件先于 `design.md` 存在是正常状态。未冻结的附件不准进入提案，不能降级为未启用。附件只设计 `internal/module/<业务模块>/` 内部；`protobuf/`、`internal/contract/`、`internal/shared/`、`framework/`、`pkg/`、`cmd/`、`internal/bootstrap/` 只读不改；模块外改动在 `design.md` 放置决议表单列并标记「非 DDD 设计」。
- 正式验收核对 `requirements-baseline`、`proposal`、`design`（含放置决议与归属裁决）、`tasks` 四项；报告不在规划图内，不使用 `openspec instructions acceptance`。含代码或需要运行用例时按[验收规范](../../../.agents/rules/验收规范.md)使用[验收报告模板](templates/acceptance.md)；仅需静态核对时直接在任务清单记录正式结论，不建报告。归档前核对适用落点，不能只看 CLI 状态。

## 二、创建与目录结构

Explore 中开发人员明确进入需求分析、且允许写入后，先绑定已有变更；没有才创建脚手架（这不是生成提案）：

```bash
openspec new change <name> --schema openspec-ddd-enterprise
```

此仓库的项目配置已设默认企业 Schema，示例显式指定便于移植。创建后以变更目录的 `.openspec.yaml` 为准；`status --json` 的 `planningHome.defaultSchema` 不等同于本次变更实际选用的 Schema。涉及需同步到主规格的行为时，补齐增量并移除 `skip_specs: true`；新增能力的增量应包含正式的 `## Purpose`，供首次同步使用。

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

## 三、提案前置与结构检查

需求基线（以及启用时的 DDD 附件）冻结后，对同一变更运行：

```bash
# changeRoot 从 openspec status --change <name> --json 的 JSON 中读取
python openspec/check-workflow.py --change-dir <changeRoot> --before-propose
```

前置检查未通过则停止，不调用通用 propose 的新建或补齐流程。通过后，调用 `openspec-propose` 时显式指定该变更名并选择「继续」；直接进入它的读取状态和制品指令步骤，跳过 `new change`。如果客户端不能跳过新建，不运行那一步；用 `openspec instructions <artifact> --change <name> --json` 依次读取 `proposal`、`design`、`tasks` 的指令，在同一变更内生成或修订。

检查器只核对记录和结构，真实授权、冻结范围和未关闭阻塞项仍须人工核对。修改 DDD 决定时，`--before-propose` 只核对新输入，不因旧设计状态而阻断修订；更新输出后再不带该参数检查设计标记与放置决议。存量变更如需重提或修订提案，缺记录须由开发人员补确认，不能倒填历史授权。

结构检查包含：一是 `.agents/rules/` 中唯一的 `<!-- workflow-skeleton -->` 骨架块结构合法；二是 `design.md` 的 `<!-- workflow-placement -->` 块中每个路径唯一归属其声明的角色；三是 `<!-- module-attribution -->` 块存在，`affected-modules` 覆盖本次业务模块（纯底座代码变更在放置表至少有一条真实路径且不含 `internal/module/`、`protobuf/`、`internal/contract/` 路径时写 `无`），`change-type: code` 时纳入范围内的 `R-xx` 与全部 `BR-xx`/`AC-xx` 至少出现一次且路径与角色匹配；四是启用 DDD 时 `02-ddd-architecture.md` 的 `<!-- ddd-scope -->` 块存在，且设计路径只落在 `internal/module/`；五是 `tasks.md` 带 `<!-- plan-format: v2 -->` 时，`change-type`、任务标题、Files/Interfaces、Step 0 分支、Run/Expected 与提交步骤齐全（legacy 格式只给出警告）；六是基线 `run-mode`/`ruleset-version` 与 `.agents/rules/VERSION` 一致（`validation` 不一致硬失败，`production` 警告），且 `acceptance-mode` 与运行模式匹配。生成 `design.md` 后不带 `--before-propose` 复跑同一入口，即可验证放置决议、归属裁决和 DDD 作用域；进入 apply 前用 `--before-apply` 核对附件与归属裁决已冻结；验收时加 `--require-acceptance`，代码变更才要求同目录 `acceptance.md` 与整体结论，不依赖集中式路径清单。

规则维护可省略 `--before-propose` 做结构检查；代码候选必须加 `--require-implementation`，缺少骨架要求的真实锚点即失败。静态检查不验证具体实现。

## 四、核心内置机制

1. **端到端需求可追溯**：从 `01-requirements-baseline.md` 的 `BR-xx` / `AC-xx` 贯穿至 `tasks.md` 任务项、表驱动子测试命名 `[BR-01/AC-01]` 以及 `acceptance.md` 必测项明细。
2. **按需 DDD**：仅在 Explore 中开展 DDD 分析时按当前阶段读规，同一会话中的讨论、草稿和未决项不丢弃；正式设计依据已确认需求。未启用 DDD 分析的变更可直接进入提案，不生成 `02`，不创建空文件；`02` 不列入 artifacts，不参与 `status` 完成度计算。
3. **DDD 作用域**：`02` 只设计 `internal/module/<业务模块>/` 内部的领域模型、应用编排、模块内适配与事务/并发决策；`protobuf/`、`internal/contract/`、`internal/shared/`、`framework/`、`pkg/`、`cmd/`、`internal/bootstrap/` 只读不改。模块外改动在 `design.md` 放置决议表单列并标记「非 DDD 设计」。
4. **归属裁决**：`design.md` 在放置决议表之外维护唯一 `<!-- module-attribution -->` 块，按 `R-xx`/`BR-xx`/`AC-xx` 逐条给出业务模块、角色、路径、依据与复核状态；`affected-modules` 覆盖全部受影响业务模块，只读依赖写「无代码变更」；纯底座代码变更可写「无」并在归属裁决中标注「平台底座、无业务模块」；`tasks.md` 只从放置决议和归属裁决复制路径。归属裁决未冻结不得进入 apply。
5. **工程约束按阶段生效**：提案使用既有契约和仓库事实，编码由实施阶段的白名单加载工程规则；`change-type` 为治理/文档时只读治理文件，不加载代码/测试/DDD 正文。
6. **Superpowers 批量收敛修复门禁**：在 `tasks` 与 `apply` 指令中硬性规定：实施适用的新行为或缺陷修复时，先验证目标测试失败，再实现、定向复跑。用 unit-testing 补测仍是实施。收敛后可以在同一请求中显式切到正式验收；验收不改代码和测试，也不在逐条修复时重复出报告。
7. **可执行的 tasks 计划**：`tasks.md` 使用 `<!-- plan-format: v2 -->` 与 `<!-- change-type: ... -->`，直接作为 `executing-plans` 的计划；每个 `### Task <id>` 含 Files、Interfaces、`Run:`/`Expected:` 和一次本地提交。`.superpowers/sdd` 只作执行草稿（任务 brief、进度、命令日志），不作为证据或任务清单；证据仍写在任务块或 `acceptance.md`。
8. **运行模式与规则冻结**：基线记录 `run-mode`（`production`/`validation`/`autonomous`）、`run-authorization`（仅 validation）与 `ruleset-version`（读 `.agents/rules/VERSION`）；验收记录 `acceptance-mode`。运行期间不修改规则/Schema/模板；`validation` 指纹不一致硬失败，`production` 警告，`autonomous` 不判验收。

## 五、标准执行顺序

0. **Explore**：讨论需求，确定变更名；创建或复用同一个 OpenSpec 变更。Explore 是讨论姿态，不等于 `REQ_ANALYSIS`。
1. **REQ_ANALYSIS**：用户明确启动且允许写入后生成 `01-requirements-baseline.md`，启动时记录 `req-start`；用户指示进入下一阶段（冻结基线）时记录 `req-status: confirmed` 与 `req-confirmation`（该指示的原话/时间）；用 `openspec status --change <name> --json` 解析 `changeRoot`，运行 `python openspec/check-workflow.py --change-dir <changeRoot> --before-propose`。
2. **DDD（可选）**：基线冻结后，用户明确启动 `DDD_DESIGN`，先登记 `ddd-selection: enabled`；生成 `02-ddd-architecture.md`（模板名是 `ddd-architecture.md`），用户指示进入提案后标记 `ddd-annex-status: confirmed` 并写入 `ddd-confirmation`；附件只设计业务模块内部，模块外只读不改。未启用时 `design.md` 标记 `ddd-status: disabled`。
3. **Propose**：用户发起后，继续第 0/1 步的同一变更，不执行 `openspec new change`；生成 `proposal.md`、`design.md`、`tasks.md`；`design.md` 必须有放置决议表和归属裁决块，`tasks.md` 必须是 `plan-format: v2` 并记录 `change-type`；生成后运行 `python openspec/check-workflow.py --change-dir <changeRoot>` 核对放置决议、归属裁决、DDD 作用域与 tasks v2，然后停止，等待用户指示是否实施。未启用 DDD 时，`design.md` 写 `ddd-status: disabled`，放置表仍按《项目规范》§3.4 列模块内文件，`tasks.md` 按模式 B 拆分。
4. **Apply**：用户指示实施后明确发起 apply/executing-plans；先运行 `python openspec/check-workflow.py --change-dir <changeRoot> --before-apply` 核对 DDD 附件与归属裁决已冻结；逐任务执行 Step 0 读规（代码任务读 `IMPLEMENTATION`，治理/文档任务读「其他」）、失败测试、实现、写后检查、提交；同步更新 `tasks.md` 勾选与证据；`.superpowers/sdd` 只作执行草稿。
5. **VERIFICATION**：候选收敛后显式切换到 `VERIFICATION`；用 unit-testing 执行适用用例，但按验收规范写 `acceptance.md`，由非实现者复核，并核对归属裁决已冻结；运行 `python openspec/check-workflow.py --change-dir <changeRoot> --require-acceptance` 核对代码变更的验收证据；单元测试证据不能单独判定整体验收。
6. **Archive**：验收通过后归档或合并。
