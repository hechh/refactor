# OpenSpec 自定义 Schema：`openspec-ddd-enterprise`

本 Schema 将你已定稿的全套研发规范（《需求分析规范》、《领域驱动设计规范》、《代码规范》、《项目规范》、《测试规范》、《验收规范》与《工作流总控编排器》）固化为 OpenSpec 的标准工作流声明文件（`schema.yaml`）。

## 一、 制品拓扑与阶段映射

```text
[01-requirements-baseline.md]   <-- 《需求分析规范.md》（BR-xx / AC-xx / 全栈契约）
           │
           ├──► [02-ddd-architecture.md]  <-- 《领域驱动设计规范.md》（按需启用，物理隔离上下文）
           │              │
           ▼              ▼
      [proposal.md] ──► [design.md] ──► [tasks.md]   <-- OpenSpec 提案与拓扑任务（对齐《项目规范.md》）
                                             │
                                             ▼  (Superpowers 编码 + 批量收敛修复，严禁碎步验收)
                                      [acceptance.md] <-- 《测试规范.md》+《验收规范.md》（单一验收证据落点）
```

## 二、 推荐目录放置方式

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

## 三、 核心内置机制

1. **端到端需求可追溯**：从 `01-requirements-baseline.md` 的 `BR-xx` / `AC-xx` 贯穿至 `tasks.md` 任务项、表驱动子测试命名 `[BR-01/AC-01]` 以及 `acceptance.md` 必测项明细。
2. **上下文隔离与按需 DDD**：复杂业务域启用 `ddd-architecture` 制品时强制重置上下文、隔离需求探讨草稿，并限制 `domain/` 层零外部框架与 Protobuf DTO 污染；简单 CRUD 变更可直接跳过 `02-ddd-architecture.md` 进入 `proposal.md`。
3. **Go + Protobuf 仓库强约束**：深度嵌入《项目规范.md》约束（`deployments/proto/` 源契约、`common/pb/` 生成物、`deployments/migrations/` 递增迁移、`internal/<module>/` 单向依赖、禁止跨模块直连表或全局变量耦合）。
4. **Superpowers 批量收敛修复门禁**：在 `tasks` 与 `apply` 指令中硬性规定：发现多个问题时必须集中收集、按依赖顺序一次性修改收敛，严禁每改一个问题就触发一次正式验收或重复输出《验收证据报告》。
