# 工作流全景图

本文件用 Mermaid 图说明这套规范与门禁的完整流程，文字细则见 [日常开发流程](workflow.md)，接入步骤见 [新项目接入](onboarding.md)。

## 1. 总览：四层结构怎么咬合

```mermaid
flowchart TB
    subgraph 输入
        R["需求 / 缺陷"]
        S["不用工具的改动"]
    end

    subgraph 工件层
        OP["OpenSpec propose<br/>proposal.md + tasks.md"]
        SP["Superpowers writing-plans<br/>Spec + Global Constraints"]
        N["changes/ 变更说明<br/>（可选留痕）"]
    end

    subgraph 约束层
        A["AGENTS.md<br/>每个会话自动注入"]
        RL[".agents/rules/*.md<br/>命中触发条件才读"]
    end

    subgraph 执行层
        EP["executing-plans"]
        D["直接执行"]
    end

    subgraph 证据层
        T["模块/test/ 契约测试"]
        G["checkguard 门禁"]
    end

    R --> OP --> SP --> EP
    S -.需要留痕.-> N
    S --> D
    A -.硬约束.-> OP
    A -.硬约束.-> EP
    A -.硬约束.-> D
    A -.硬约束.-> N
    RL -.按需加载.-> OP
    RL -.按需加载.-> EP
    EP --> T
    D --> T
    N --> G
    T --> G
    G --> M["提交 / 合并 / 归档"]
```

只有两样东西必然生效：`AGENTS.md`（自动注入）和代理必须读的工件（提案、计划）。`rules/` 与门禁都要靠流程主动触发。

## 2. 场景一：OpenSpec 提案 + Superpowers 执行

```mermaid
sequenceDiagram
    autonumber
    actor Dev as 开发者
    participant OS as OpenSpec
    participant Agent as 编码代理
    participant SP as Superpowers
    participant GT as checkguard

    Dev->>OS: propose 一条需求
    OS-->>Agent: instructions + context + rules
    Agent->>Agent: 回答边界四问，写入 proposal.md
    Agent->>Agent: 登记契约验证清单，写入 tasks.md
    Dev->>SP: writing-plans
    SP->>SP: Spec 指向本次 OpenSpec 变更
    SP->>SP: Global Constraints 写入两条硬约束
    Dev->>SP: executing-plans
    loop 每个任务
        SP->>Agent: brief（携带 Global Constraints）
        Agent->>Agent: 实现 + 按清单补契约测试
        Agent->>GT: 任务级自检
    end
    GT->>GT: 链接 / 章节 / 位置 / 测试记录
    GT-->>Dev: exit 0 放行，或 exit 1 阻断
```

关键点：`design.md` 在 spec-driven 里可跳过，所以固定章节必须落在 `proposal.md` 和 `tasks.md`，不能只放 design。

## 3. 场景二：直接把需求交给 DSH（默认）

```mermaid
flowchart TD
    A["把需求发给 DSH"] --> B["代理自动读 AGENTS.md<br/>命中触发条件时读 rules"]
    B --> C["实现 + 按 test-acceptance 补契约测试"]
    C --> D["回复里给边界四问 + 契约证据"]
    D --> E["go run ./tools/checkguard"]
    E --> F{"exit 0?"}
    F -- 是 --> G["提交"]
    F -- 否 --> H["修违规 / 补证据"]
    H --> E
    D -.需要留痕时.-> N["commit message 或 changes/*.md"]
```

默认零文档：不建提案、不建任务清单、不建变更说明。只有需要跨会话、他人 review 或事后追溯时才落盘。

| 情况 | 要不要留痕 |
| :--- | :--- |
| 当天改完当天提交，自己记得 | 不用 |
| 改动跨天、跨会话 | commit message，或 `changes/*.md` |
| 别人要 review、要能追溯 | `changes/<日期>-<名称>.md` |
| 有规划、多任务拆解 | 改用场景一 |

门禁第 2 段只在 `openspec/changes/` 或 `changes/*.md` 存在时才检查章节，平时不打扰你。

## 4. 边界四问的判定路径

```mermaid
flowchart LR
    Q1["① 裁决点是否仍唯一"] --> Q2["② 职责归属或源码依赖是否变化"]
    Q2 --> Q3["③ 事务 / 并发 / 幂等 / 事件时机是否变化"]
    Q3 --> Q4["④ 是否有未确认的歧义"]
    Q4 --> R{"任一答案发生实质变化?"}
    R -- 是 --> X["按边界或契约变更处理<br/>补设计说明 + 单独验证"]
    R -- 否 --> Y["纯内部微调<br/>仍要登记契约证据"]
```

公开 API 未变不构成豁免：签名、路由、DTO 不变，不代表内部职责或依赖方向没变。

## 5. 契约结论的三种状态

```mermaid
stateDiagram-v2
    state "未验证（用例缺失 / 被跳过 / 环境不符）" as unverified
    state "失败（任一必测断言未满足）" as failed
    state "通过（真实执行且断言满足）" as passed
    state "不能写验收通过" as blocked
    state "验收通过" as ok

    [*] --> unverified
    [*] --> failed
    [*] --> passed
    failed --> blocked
    unverified --> blocked
    passed --> ok
    blocked --> [*]
    ok --> [*]
```

只要还有失败或未验证项，结论只能写「未通过」或「未完全验证」。

## 6. 门禁执行顺序

```mermaid
flowchart LR
    A["改动文件"] --> C1["① 规范与文档链接"]
    C1 --> C2["② OpenSpec 工件章节"]
    C2 --> C3["③ Go 测试文件位置"]
    C3 --> C4["④ 各模块 go test 记录"]
    C4 --> R{"存在违规?"}
    R -- 否 --> P["exit 0"]
    R -- 是 --> V["exit 1<br/>列出违规 + 变更范围"]
```

四段检查互不替代：链接断了规范读不到，章节缺了门禁形同虚设，测试放错位置或跳过则证据不成立。

## 7. 新项目接入顺序

```mermaid
sequenceDiagram
    autonumber
    participant Dev as 维护者
    participant OS as OpenSpec
    participant Repo as 新仓库

    Dev->>OS: openspec init --tools none
    OS-->>Repo: openspec/ 骨架（config.yaml + changes + specs）
    Dev->>Repo: 复制 AGENTS.md
    Dev->>Repo: 复制 .agents/rules/ 三份规范
    Dev->>Repo: 配置 config.yaml（context / rules / operations）
    Dev->>OS: openspec schema fork spec-driven ddd-gates
    OS-->>Repo: openspec/schemas/ddd-gates/
    Dev->>Repo: 复制 tools/checkguard 与根 go.mod
    Dev->>OS: schema validate + new change demo
    OS-->>Dev: 模板已含两个固定章节
    Dev->>Repo: go run ./tools/checkguard -SkipTests
    Dev->>Dev: 三条反例 + 一条正例演练
```

顺序不能反：先有章节模板，门禁的「工件章节」检查才有意义；先有 `go.mod`，门禁工具才能运行。

## 8. 一次改动的完整时间线

```mermaid
timeline
    title 一次带边界变更的时间线
    section 规划
        读规范 : 命中触发条件才读
        边界四问 : 答案写进 proposal 或变更说明
        契约清单 : 场景 / 预期 / 禁止副作用 / 用例 / 环境
    section 实现
        写代码 : 单点裁决，不重复判断
        写测试 : 放模块/test/，拒绝场景断言无副作用
        顺序约束 : 先写库后发事件
    section 验收
        跑门禁 : go run ./tools/checkguard
        核对记录 : 失败或未验证不得写通过
        提交 : 归档变更
```

时间线里的每一步都对应一个可执行动作，不是口号：读规范对应「打开文件」，边界四问对应「写进工件」，门禁对应「一条命令」。
