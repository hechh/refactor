# 规范与门禁使用说明

本目录说明这套「行为规范 + 边界/契约门禁」怎么用、怎么搬到新项目。配套仓库根目录的 `AGENTS.md`、`.agents/rules/`、`openspec/` 与 `tools/checkguard/`。

## 三十秒速览

| 你要做什么 | 看哪里 |
| :--- | :--- |
| 在新项目里从零接入 | [新项目接入](onboarding.md) |
| 日常写代码、提变更、跑门禁 | [日常开发流程](workflow.md) |
| 想看带图的完整流程 | [工作流全景图](workflow-map.md) |
| 立刻自检一次 | `go run ./tools/checkguard` |

## 四层结构

| 层 | 载体 | 什么时候生效 |
| :--- | :--- | :--- |
| 行为规范 | `AGENTS.md` | 每个会话自动注入（DSH）；其他代理工具按各自约定读取 |
| 细则规范 | `.agents/rules/*.md` | **不会自动加载**，命中触发条件后才读 |
| 工件结构 | `openspec/config.yaml` + `openspec/schemas/ddd-gates/` | OpenSpec 生成提案与任务时 |
| 机械门禁 | `tools/checkguard/` | 主动运行，或挂到 pre-commit / CI |

## 三条硬约束

1. **公开 API 不变 ≠ 职责边界不变** —— 触及规则归属、依赖方向或一致性时，先答边界四问。
2. **已有测试通过 ≠ 关键契约已验证** —— 收尾时逐项列出契约与真实执行记录，缺证据记「未验证」。
3. **规范不读 = 不存在** —— `rules/` 不自动加载，靠 `AGENTS.md` 的触发条件与工件固定章节兜住。

## 仓库结构

```text
AGENTS.md                      行为规范，始终生效
go.mod                         仓库根 Go 模块，承载 tools/
.agents/rules/
  code-standards.md            注释语言、Go 测试文件位置
  domain-driven-design.md      规则归属、依赖方向、一致性决策
  test-acceptance.md           验收证据等级与报告模板
openspec/
  config.yaml                  schema=ddd-gates，含 context / rules / operations
  schemas/ddd-gates/           工件模板与生成指令
tools/checkguard/              门禁（Go 实现，含单元测试）
changes/                       可选留痕（_template.md 为模板）
examples/order/                参考实现，含契约测试
docs/                          本目录
```

## 维护要点

- 规范改名或移动后，全库搜索旧路径（门禁会拦住失效链接）。
- 改 `AGENTS.md`、`.agents/rules/` 或 `docs/` 后，跑一次门禁确认没有断链。
- `openspec/schemas/ddd-gates/` 是 fork 出来的副本，OpenSpec 升级后不会自动同步，需要重新 fork 再对比。
- 门禁本身的改动要跑 `go test ./...`，它的单元测试覆盖链接解析、章节判定与测试位置规则。
