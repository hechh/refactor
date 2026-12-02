# 规范使用说明

本目录说明 `refactor` 仓库的规范体系怎么用。全部机制只有三处：`AGENTS.md`、`.agents/rules/`、`openspec/schemas/ddd-gates/`。

## 结构

```text
AGENTS.md                       触发条件与硬约束（每个会话自动注入）
.agents/rules/
  code-standards.md             注释语言、Go 测试文件位置
  domain-driven-design.md       规则归属、依赖方向、一致性、边界四问
  test-standards.md             场景枚举、边界清单、集成与并发、单元与基准
  acceptance-standards.md       契约清单、状态判定、报告模板
openspec/
  config.yaml                   schema: ddd-gates
  schemas/ddd-gates/            proposal / tasks 的固定章节模板
examples/order/                 参考实现，含 21 个契约测试
docs/                           本目录
```

## 运行方式

```mermaid
flowchart LR
    A["需求"] --> B["AGENTS.md<br/>自动注入"]
    B --> C{"命中按需加载?"}
    C -- 是 --> D["读 .agents/rules/ 对应文件"]
    C -- 否 --> E["直接实现"]
    D --> E
    E --> F["按测试与验收规范自检"]
    F --> G["回复里给结论与证据"]
```

不跑脚本、不碰 git、不写额外文档。规范靠三样东西生效：自动注入的触发条件、按需读取的规范文件、收尾自检。

## 场景一：OpenSpec + Superpowers

```mermaid
sequenceDiagram
    actor Dev as 开发者
    participant OS as OpenSpec
    participant Agent as 代理
    participant SP as Superpowers
    Dev->>OS: new change
    OS-->>Agent: proposal 模板自带边界声明
    Agent->>Agent: 填四问 + 契约清单
    Dev->>SP: writing-plans / executing-plans
    SP->>Agent: 任务 brief（带 Global Constraints）
    Agent->>Agent: 实现 + 自检
```

规范落点：

| 环节 | 落在哪 |
| :--- | :--- |
| 提案 | `proposal.md` 的「边界与契约影响声明」，四问逐条 |
| 任务 | `tasks.md` 的「契约验证清单」，场景 / 预期 / 禁止副作用 / 用例 / 环境 |
| 计划 | `Spec` 指向本次变更；`Global Constraints` 写四问结论与两条硬约束 |
| 执行 | 每个任务 brief 带这段约束 |

## 场景二：直接执行

1. 把需求发给 DSH；
2. 代理按 AGENTS.md 的触发条件读规范、实现，收尾按测试与验收规范自检；
3. 回复里给出边界四问的结论与契约证据。

需要留痕时（跨会话、他人 review、事后追溯），把结论写进 commit message 或 `changes/<日期>-<名称>.md`，不是每次都要写。

## 子代理的已知缺口

子代理**不会继承** `AGENTS.md`（实测）。所以：

- 派任务的 brief 必须写明要读的 `.agents/rules/` 文件路径；
- brief 必须带 `Global Constraints` 那段约束；
- 收尾用 `requesting-code-review` 派新上下文 reviewer 看 diff——「职责搬家」只有看代码才能发现，测试看不出来。

## 怎么扩展规则

1. 在 `.agents/rules/` 新增 `xxx.md`；
2. 在 `AGENTS.md` 对应原则下加一行触发条件：

```markdown
- **按需加载：** 凡涉及【触发条件】，必读 [xxx](.agents/rules/xxx.md)。
```

维护量就这一行。规范内容不需要同步到别处——AGENTS.md 只放触发条件，细则只在 rules 里有一份。

## 维护

- **OpenSpec 升级**：升级后默认 schema 会变，`openspec/schemas/ddd-gates/` 是 fork 的副本不会自动同步。对比差异只有 7 行（名称 + 两段 instruction），重贴即可。
- **改规范后**：`AGENTS.md` 里的链接指向 `.agents/rules/`，改名或移动时同步修改。
- **`docs/_archive/`**：早期方案的备份（门禁工具、git hook、旧文档），不参与流程，可随时删除。
