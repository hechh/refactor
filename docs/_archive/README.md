# 早期方案备份（2026-12-02）

这里保存的是一版更重的方案，已从仓库移除，**不参与当前流程**，仅作参考。

| 内容 | 是什么 |
| :--- | :--- |
| `tools/` | Go 写的门禁工具：检查规范链接、工件章节、测试文件位置、各模块 `go test` 记录 |
| `changes/` | 变更说明模板（`_template.md`） |
| `docs/` | 当时的流程文档，含 Mermaid 全景图 |
| `go.mod` | 承载门禁工具的仓库根模块 |
| `pre-commit-hook` | 提交前自动跑门禁的 git 钩子 |

当时 fork 的 OpenSpec schema 也在这份备份里，但已作为正式配置恢复到 `openspec/schemas/ddd-gates/`，这里不再重复。

## 为什么移除

这套机制要求额外维护脚本、模板和 git 钩子，与「`AGENTS.md` 只讲触发条件、AI 按规范执行并自检」的用法重复。当前只用三样东西：`AGENTS.md`、`.agents/rules/`、`openspec/schemas/ddd-gates/`。

## 怎么恢复

把 `tools/`、`changes/`、`go.mod` 搬回仓库根，把 `pre-commit-hook` 复制成 `.git/hooks/pre-commit` 即可（Linux/macOS 需要 `chmod +x`）。

注意：归档里的文档按**当时**的路径书写，搬到 `docs/_archive/` 后其中的相对链接不再保证可达。
