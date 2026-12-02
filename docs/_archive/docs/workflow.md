# 日常开发流程

配图版流程见 [工作流全景图](workflow-map.md)。

## 两条路径

| 场景 | 怎么走 | 规范靠什么生效 |
| :--- | :--- | :--- |
| 有需求、需要规划 | OpenSpec 提案 → Superpowers 执行计划 | `proposal.md` 与 `tasks.md` 的固定章节；计划的 `Global Constraints` |
| 不用这两个工具 | 直接改，回复里给四问与契约证据 | `AGENTS.md` 的触发条件 + 门禁（需要留痕时再加 `changes/*.md`） |

两条路径共用同一个门禁，它检查的是仓库状态，与用哪个工具无关。

## 不用 OpenSpec + Superpowers 时（默认路径）

把需求发给 DSH 就行：代理会自动带上 `AGENTS.md`，命中触发条件时读 `rules/`，直接实现。你只需要三步：

1. **说清需求与验收标准** —— 什么算改好了，什么不能被破坏；
2. **看回复里的两样东西** —— 边界四问的答案、契约证据（跑了什么、哪些没验证）；
3. **提交前跑一次门禁** —— `go run ./tools/checkguard`。

**默认不产生任何额外文档**：不建提案、不建任务清单、不建变更说明。

### 需要留痕时才落盘

只在三种情况写下来：改动要跨会话继续、需要别人 review、几周后自己还要追溯。载体二选一：

- **commit message**（最轻）：`git commit -m "feat: 取消订单" -m "边界四问：裁决点… 依赖… 一致性… 假设…"`
- **`changes/<日期>-<名称>.md`**（改动较大时）：从 [`changes/_template.md`](../changes/_template.md) 复制，门禁会检查两节是否存在。归档时移到 `changes/archive/`，门禁不检查子目录。

### 代价

默认不落盘，门禁就只能查机械项（链接、章节、测试位置、执行记录），**查不到这次是否真的答了四问**。那部分靠你看回复、审查 `git diff`。落盘的意义是可追溯，不是合规证明。

## 开工前：读哪份规范

| 触发条件 | 必读 |
| :--- | :--- |
| 涉及规则归属、职责边界、依赖方向、跨聚合一致性或公用库契约 | `.agents/rules/domain-driven-design.md` |
| 制定测试计划、编写测试、输出验收结论 | `.agents/rules/test-acceptance.md` |
| 编写或修改任何代码与注释 | `.agents/rules/code-standards.md` |

这些文件不会被自动加载。命中条件却没读，等于没写规范。

## 边界四问怎么写

触及规则归属、职责边界、依赖方向或一致性语义时，动手前逐条回答，并写进变更说明、OpenSpec 提案或计划的 `Global Constraints`，不要只留在对话里。

示例（可直接照抄结构）：

```text
1. 裁决点：取消资格仍只由 domain.CancellationPolicy.Approve 裁决；
   应用层只做加载、编排与持久化，入站层不重复判断客户等级或金额上限。
2. 职责与依赖：公开 API、请求与响应字段均未变；
   金额上限比较由应用层调用改为领域服务内部完成，依赖方向不变（application → domain）。
3. 一致性与副作用：不改变事务边界；事件仍在保存成功后发布；
   本示例用内存仓储，不证明真实事务与可靠投递。
4. 歧义与假设：假设「已发货」仍由 Order.Status 判定，不新增状态；
   假设上限以分为单位、同币种比较。
```

任一条的答案发生实质变化，就按边界或契约变更处理，不能当纯内部微调放行。

## 契约验证清单怎么写

在 `tasks.md` 末尾维护一张表，逐项登记本次改动影响的关键契约：

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 已发货金牌客户金额等于上限可取消 | 金额恰好等于上限 | 返回 `cancelled` 并落库 | 无 | `test/cancel_order_test.go` 的 `TestExecuteCancelsShippedGoldOrderAtLimit` | `go test -count=1 ./...` |
| 已发货金牌客户金额超上限不可取消 | 金额等于上限加一分 | 返回取消资格错误 | 不写库、不发事件、状态不变 | `test/cancel_order_test.go` 的 `TestExecuteRejectsWithoutSavingOrPublishing/已发货金牌客户金额超过上限` | 同上 |
| 拒绝路径无副作用 | 已取消订单、客户不存在等 | 返回对应错误 | 不写库、不发事件、状态不变 | `test/cancel_order_test.go` 的 `TestExecuteRejectsWithoutSavingOrPublishing` | 同上 |

规则：

- 用例缺失、未执行、被跳过或环境不符，一律记「未验证」，不能靠「其他测试全绿」代替；
- 拒绝场景必须同时断言「没有发生禁止的写入或事件」，只断言返回错误不算证明契约；
- 依赖事务、并发时序或外部组件时，必须在能验证真实机制的环境跑，不能只跑 Mock。

参考实现见 [`examples/order/test/`](../examples/order/test)。

## 提交前

做代码或规范改动时，代理收尾会自动跑一次（见 `AGENTS.md` 原则6 的「收尾门禁」），结果会写进回复；你手动核对时也是同一条命令：

```powershell
go run ./tools/checkguard
```

门禁依次检查：规范与文档链接、OpenSpec 工件章节、Go 测试文件位置、每个 Go 模块的测试执行记录，最后打印变更范围供人工核对。

| 参数 | 用途 |
| :--- | :--- |
| `-Base origin/main` | CI 中比较目标分支，而不是本地 `HEAD` |
| `-SkipTests` | 只做静态检查，不跑 `go test` |
| `-AllowSkip` | 允许跳过用例；仍会打印清单，按「未验证」对待 |
| `-Root <路径>` | 显式指定仓库根目录，默认从当前目录向上找 `AGENTS.md` |

退出码 `0` 表示通过，`1` 表示存在违规，`2` 表示工具无法定位仓库根目录。

## 验收结论怎么写

按 [`test-acceptance.md`](../.agents/rules/test-acceptance.md) 的三种状态：

- **通过**：必测项在匹配环境中执行完毕，全部断言满足；
- **失败**：任一必测断言未满足；
- **未验证**：用例缺失、被跳过、过滤未命中或环境不符。

存在失败或未验证项时，不得写「验收通过」，只能写「未通过」或「未完全验证」。

## 常见问题

| 现象 | 原因与处理 |
| :--- | :--- |
| 代理没有读规范 | 规范不会自动加载；检查是否命中触发条件，或把这条硬约束补进 `AGENTS.md` |
| 改了规范路径后链接失效 | 全库搜索旧路径；门禁会报失效链接 |
| `openspec instructions` 里没有新章节 | 确认 `config.yaml` 的 `schema` 指向 `ddd-gates`；`openspec schema which ddd-gates` 的 `Source` 应为 `project` |
| 改完模板但新变更没变化 | 变更在创建时记录 schema，需新建变更；`openspec schema validate ddd-gates` 先确认 schema 本身有效 |
| `go run ./tools/checkguard` 报找不到模块 | 仓库根目录缺 `go.mod`；`go mod init <模块路径>` 补一个空模块 |
| 门禁把自己的测试文件判为位置违规 | 工具包测试属于白盒测试，在文件前 20 行写一句「白盒测试：…」说明理由即可 |
| `go test -race` 报 requires cgo | 本机没有 gcc/cgo；在报告中记为「未验证」，改到有 cgo 的 CI 跑 |
| OpenSpec 升级后模板没同步 | fork 的 schema 是副本，需重新 fork 后对比，再合并自定义章节 |
