# 新项目接入

前提：已有 git 仓库；Go 项目需能执行 `go test`。命令以 Windows PowerShell 为例，其他平台把路径分隔符换掉即可。

## 0. 初始化 OpenSpec

```powershell
openspec init --tools none
```

`init` 只创建骨架，**不会写 `AGENTS.md`**：

```text
openspec/config.yaml                  # 默认 schema: spec-driven
openspec/changes/archive/.gitkeep
openspec/specs/.gitkeep
```

需要 OpenSpec 自动接入编辑器或代理时，把 `--tools none` 换成对应列表（如 `--tools dsh,agents`）。执行完先 `git status` 确认没有多出意料之外的文件。

## 1. 放行为规范

把本仓库的 [`AGENTS.md`](../AGENTS.md) 复制到新项目根目录，按实际项目修改：

- 全局铁律：代码规范入口，以及「`rules/` 不会自动加载」这条事实；
- 原则 1–6：编码前思考、简洁优先、精准修改、目标驱动、按规则组织代码、用验证证据验收；
- 原则 5 的边界四问、原则 6 的契约证据；
- 末尾「规范如何落进工件」。

`AGENTS.md` 是唯一会被自动注入的文件，必须自足到能执行：每条硬约束一句话可判断，再加触发条件。不要把长表格搬进来。

## 2. 放细则规范

```powershell
New-Item -ItemType Directory -Path .agents\rules -Force
Copy-Item <本仓库>\.agents\rules\*.md .agents\rules\
```

三份文件各自负责一类问题，按项目实际改：

| 文件 | 必须按项目调整的地方 |
| :--- | :--- |
| `code-standards.md` | 注释语言、测试文件位置（默认 `{模块}/test/`） |
| `domain-driven-design.md` | 分层与依赖方向表、聚合与事务约束、边界四问 |
| `test-acceptance.md` | 风险与测试层级匹配表、验收报告模板 |

`.agents/rules/` 不会被任何工具自动加载，所以 `AGENTS.md` 里每条「按需加载」都必须写清触发条件。

## 3. 配 OpenSpec 配置

复制本仓库的 [`config.yaml`](../openspec/config.yaml)，按项目改四段：

```yaml
schema: ddd-gates          # 指向下一步安装的 schema

context: |                 # 注入给代理，不会写进工件
  规范位置、提案必须回答边界四问、契约清单的证据要求

rules:                     # 按工件强制固定章节
  proposal: [...]
  tasks: [...]

operations:                # apply / archive 的执行建议
  apply:
    guidance: [...]
```

要点：

- `context` 只放代理无法从代码推断的约束，不要把项目背景抄进去；
- `context` 不会写进工件，所以「必须出现在提案里」的内容要同时落到 `rules` 与模板。

## 4. 装 schema

两种方式，任选其一：

**复制现成的**：把本仓库 `openspec/schemas/ddd-gates/` 整个目录复制到新项目同名位置。若改了名字，记得同步 `schema.yaml` 的 `name` 与 `config.yaml` 的 `schema`。

**现场 fork**：

```powershell
openspec schema fork spec-driven ddd-gates
```

然后修改：

```text
openspec/schemas/ddd-gates/
  schema.yaml                         proposal / tasks / apply 的指令
  templates/proposal.md               追加「边界与契约影响声明」
  templates/tasks.md                  追加「契约验证清单」
```

`tasks.md` 的契约清单是参考信息，**不要用复选框**，否则 apply 会把它当成任务进度；需要 `Workflow follow-up` 时放在文件最末尾。

## 5. 放门禁工具

门禁用 Go 实现，放在 `tools/checkguard/`，复用仓库已有的 Go 工具链，不需要 Python 或 PowerShell。

```powershell
New-Item -ItemType Directory -Path tools -Force
Copy-Item <本仓库>\tools\checkguard tools\ -Recurse
```

前提是仓库根目录有 `go.mod`。Go 项目一般已有；没有的话建一个空模块专门放工具：

```powershell
go mod init github.com/<组织>/<仓库>
```

工具从当前目录逐级向上查找 `AGENTS.md` 定位仓库根，不用改路径，也不依赖工作目录。

## 6. 验证

```powershell
openspec schema validate ddd-gates
openspec new change demo
openspec instructions proposal --change demo --json    # 输出应含「边界与契约影响声明」
openspec instructions tasks --change demo --json       # 输出应含「契约验证清单」
go run ./tools/checkguard -SkipTests
```

确认无误后删掉 `openspec/changes/demo` 目录。

## 7. 反例演练

三条件必须都能拦住，否则门禁只是文档：

| 演练 | 预期结果 |
| :--- | :--- |
| 在 `AGENTS.md` 里写一个不存在的规范链接 | 报「失效链接」 |
| 建一个 `proposal.md` 但没有「边界与契约影响声明」 | 报缺少章节 |
| 把 `_test.go` 放进生产包且不注明白盒理由 | 报测试文件位置违规 |

再加一条正例：纯内部重构、公开契约确实没变时，门禁应当通过，避免过度拦截。

## 8. 接到提交前与 CI

提交前（`.git/hooks/pre-commit` 示例）：

```sh
#!/bin/sh
exec go run ./tools/checkguard
```

CI 中比较目标分支：

```powershell
go run ./tools/checkguard -Base origin/main
```

频繁运行时先编译成可执行文件，避免每次都走 `go run`：

```powershell
go build -o bin/checkguard ./tools/checkguard
./bin/checkguard -Base origin/main
```

## 附：只让 AI 直接写代码（不用 OpenSpec / Superpowers）

只保留三样东西：

1. `AGENTS.md` —— 行为规范，自动注入；
2. `.agents/rules/` —— 三份细则规范；
3. `tools/checkguard/` + 根 `go.mod` —— 门禁。

跳过第 0、3、4 步（OpenSpec 初始化、配置与 schema），其余照做。

日常只有三件事：把需求发给 DSH → 看回复里的边界四问与契约证据 → 提交前跑一次门禁。**不需要为每次改动建任何文档。**

可选：`changes/_template.md` 只在需要留痕时用（跨会话、他人 review、事后追溯），写法见 [日常开发流程](workflow.md)。

想要更严格的分支保护时，把脚本退出码作为合并条件；退出码为 `0` 表示全部通过，`1` 表示存在违规。
