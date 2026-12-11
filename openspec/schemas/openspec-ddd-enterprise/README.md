# OpenSpec 自定义 Schema：`openspec-ddd-enterprise`

本 Schema 描述制品和任务流转。[仓库 AGENTS.md](../../../AGENTS.md) 是规范正文加载的唯一入口。制品依赖不触发加载；切换活动不清空会话。

## 一、 制品拓扑与阶段映射

```text
[01-requirements-baseline.md]   <-- 在 Explore 中开展需求分析（BR-xx / AC-xx / 全栈契约）
           │
           ├──► [02-ddd-architecture.md]  <-- 在同一 Explore 会话中按需开展领域驱动设计分析
           │              │
           ▼              ▼
      [proposal.md] ──► [design.md] ──► [tasks.md]   <-- OpenSpec 提案与拓扑任务
                                             │
                                             ▼  (实施收敛后进入 VERIFICATION；不计入规划完成度)
                    [acceptance.md] 或 [tasks.md → 验证]，按变更类型二选一
```

- `01-requirements-baseline.md` 是所有提案的强制前置。启动记录和基线确认记录分开登记；基线未确认或该范围仍有阻塞项时，不得生成 `proposal.md` / `design.md` / `tasks.md`。
- `02-ddd-architecture.md` 是可选设计附件，不列入 OpenSpec artifacts；未启用 DDD 时保持不存在，不创建空文件或「不适用」占位，不阻塞后续制品。同一变更的需求基线确认后，由开发人员明确启动才生成草稿；附件先于 `design.md` 存在是正常状态。未确认的附件不准进入提案，不能降级为未启用。
- 正式验收核对 `requirements-baseline`、`proposal`、`design`、`tasks` 四项；报告不在规划图内，不使用 `openspec instructions acceptance`。含代码或需要运行用例时按[验收规范](../../../.agents/rules/验收规范.md)使用[验收报告模板](templates/acceptance.md)；仅需静态核对时直接在任务清单记录正式结论，不建报告。归档前核对适用落点，不能只看 CLI 状态。

## 二、创建与目录结构

Explore 中开发人员明确进入需求分析、且允许写入后，先绑定已有变更；没有才创建脚手架（这不是生成提案）：

```powershell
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

需求基线（以及启用时的 DDD 附件）确认后，对同一变更运行：

```powershell
$state = openspec status --change <name> --json | ConvertFrom-Json
# 核对 schemaName 为 openspec-ddd-enterprise 后再继续。
& .\openspec\check-workflow.ps1 -ChangeDir $state.changeRoot -BeforePropose
```

前置检查未通过则停止，不调用通用 propose 的新建或补齐流程。通过后，调用 `openspec-propose` 时显式指定该变更名并选择「继续」；直接进入它的读取状态和制品指令步骤，跳过 `new change`。如果客户端不能跳过新建，不运行那一步；用 `openspec instructions <artifact> --change <name> --json` 依次读取 `proposal`、`design`、`tasks` 的指令，在同一变更内生成或修订。

检查器只核对记录和结构，真实授权、确认范围和未关闭阻塞项仍须人工核对。修改 DDD 决定时，`-BeforePropose` 只核对新输入，不因旧设计状态而阻断修订；更新输出后再不带该参数检查设计标记是否匹配。存量变更如需重提或修订提案，缺记录须由开发人员补确认，不能倒填历史授权。

规则维护可省略 `-BeforePropose` 做静态检查；代码候选或实际目录迁移必须加 `-RequireImplementation`，缺少必要的真实路径即失败。静态检查不验证 Go 或 Protobuf 实现。

## 四、核心内置机制

1. **端到端需求可追溯**：从 `01-requirements-baseline.md` 的 `BR-xx` / `AC-xx` 贯穿至 `tasks.md` 任务项、表驱动子测试命名 `[BR-01/AC-01]` 以及 `acceptance.md` 必测项明细。
2. **按需 DDD**：仅在 Explore 中开展 DDD 分析时按当前阶段读规，同一会话中的讨论、草稿和未决项不丢弃；正式设计依据已确认需求。未启用 DDD 分析的变更可直接进入提案，不生成 `02`，不创建空文件；`02` 不列入 artifacts，不参与 `status` 完成度计算。
3. **工程约束按阶段生效**：提案使用既有契约和仓库事实，编码由实施阶段的白名单加载工程规则。
4. **Superpowers 批量收敛修复门禁**：在 `tasks` 与 `apply` 指令中硬性规定：实施适用的新行为或缺陷修复时，先验证目标测试失败，再实现、定向复跑。用 unit-testing 补测仍是实施。收敛后可以在同一请求中显式切到正式验收；验收不改代码和测试，也不在逐条修复时重复出报告。
