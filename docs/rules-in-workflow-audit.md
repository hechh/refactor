# 规范在工作流中的生效性验证

> 验证对象：`AGENTS.md` + `.agents/rules/` 的规范，在 **OpenSpec explore → OpenSpec proposal → Superpowers executing-plans → OpenSpec archive** 这条链路中是否真正生效；顺带回答 OpenSpec schema 模板与 AGENTS.md 的职责边界。
>
> 结论基于一次完整运行的实测证据，不是阅读推断。单样本、同一模型、同一会话，外推需谨慎。

## 0. 结论摘要

1. **规范在这种工作流中"在场"，但不被流程保证。** 本次运行的合规，来自执行者同一会话内已读过的规则，以及一次严格的独立终审；没有任何机器校验。
2. **schema 模板的结构约束有实际作用，规则正文没有。** `### Task` 块、`**规范：**` 字段、契约验证清单、验收报告是评审与交接的锚点；但 `openspec validate` 不检查 tasks.md（实测），写进模板的规则正文不会产生约束力，只会形成第二权威。
3. **AGENTS.md 不能替代 schema。** AGENTS.md 是会话级、通用约束；它不认识本次变更的具体规则（取消窗口 2 小时、相邻时段不算重叠、重复标识拒绝）。schema 承载的是"制品结构 + 交接载体"，同样不承载规则正文。
4. **加载次数不是"AGENTS.md 一次 + schema 一次"。** AGENTS.md 每会话一次；schema 按 artifact 各取一次；规则正文按需读取——本次为 0 次重读（复用同一会话早前读取）。

## 1. 验证方式

### 1.1 工作流

| 阶段 | 技能/命令 | 实际动作 |
| :--- | :--- | :--- |
| explore | `openspec-explore` | 只读核查项目根、规格清单、config；确定案例与边界 |
| proposal | `openspec-propose` | `openspec new change`，生成 proposal / specs / design / tasks |
| execute | `superpowers:executing-plans` | workspace + ledger + preflight → `task-start` → TDD 红绿 → 提交 → `task-done` |
| archive | `openspec archive` | 同步主规格并移入 `openspec/changes/archive/` |

### 1.2 案例

- 工作区：`D:\project\src\refactor-inline`，分支 `case/reservation-inline`，从 `main`（`a6674da`）干净拉出。
- 变更：`add-reservation-example`，schema `ddd-gates`。
- 模块：`examples/reservation`（`example.com/reservation`），一个 `TimeRange` 值对象 + 一个 `Schedule` 聚合。
- 规则：时段合法性（`start < end`）、过去时段拒绝、同房间时段不重叠、开始前 2 小时取消窗口（含边界）、重复取消拒绝、重复标识拒绝。
- 选择理由：有允许/拒绝语义与边界；测试必为新增文件，能压到 `code-standards` §2 的 `{模块}/test/` 落位；单聚合，能压到 DDD 的唯一裁决与"不为凑层建空目录"。

### 1.3 流程偏差（如实记录）

- proposal 阶段未按技能逐步调用 `openspec instructions`，使用了会话早前读取的 `schema.yaml` 文本；制品通过 `validate --strict`。
- 未按 propose 技能"制品完成后停下"的默认行为，经用户明确指示继续 executing-plans。
- 归档使用 CLI，而非 `openspec-archive-change` 技能。

## 2. 运行结果

| 项 | 结果 |
| :--- | :--- |
| 提交 | `1162707` 规划 → `0e4b470` Task 1 → `457942d` Task 2 → `ed96bd2` 验收 → `0adea28` 终审修复 → `f462778` 归档 |
| 测试 | `go -C examples/reservation test -count=1 ./...` 通过：12 个测试函数 / 11 个子用例 |
| 竞态 | `go test -race -count=1 ./...` 通过（1.665s） |
| 静态检查 | `go vet` 退出码 0；`gofmt -l` 无输出；`go mod tidy -diff` 退出码 0 |
| API | `go doc -all ./domain` 与 `design.md` 一致；`go list -m all` 仅 `example.com/reservation` |
| 规格校验 | `openspec validate add-reservation-example --strict` 通过 |
| 归档 | `openspec/changes/archive/2026-12-03-add-reservation-example/`；主规格 `openspec/specs/room-booking/spec.md`（5 条需求），`validate --specs --strict` 通过 |

## 3. 四个问题的回答

### 3.1 rules 中的规范是否生效？

**本次运行中：遵守了，但不可归因于工作流强制。**

- 简报的 `**规范：**` 字段是唯一规则入口；执行者**没有重读**规则文件（同一会话早前已读，简报允许"已读且未变的可复用"）。
- 产物合规项：测试全部位于 `examples/reservation/test/` 且为外部测试包；导出符号均有中文注释；`domain` 只依赖标准库；每个拒绝条件只出现一处；拒绝用例断言状态未变；规格 11 个场景全部有用例；验收报告按模板填写并附命令与结果。
- **唯一的门是终审。** 独立 reviewer 抓出三处问题：
  1. Task 1 两个复选框未勾选，而 Task 3 已宣称"通过"；
  2. 取消窗口矩阵列了"已开始"，但没有对应用例；
  3. 「重复标识拒绝」规则只在代码和 design 中，规格与契约矩阵没有它。
- 若没有终审，这三处会直接归档。

**结论：** 规范能否生效，取决于（a）执行者此前是否读过规则、上下文是否还在；（b）是否有严格终审。两者都不是流程的确定性产物。换会话或上下文压缩后，"已读可复用"不成立，必须重读。

### 3.2 schema 模板是否有必要加约束和规范？

**结构约束必要，规则正文不必要。**

- 必要：`### Task` 块是 `task-brief` 的切分单元；`**规范：**` 是规则进入执行上下文的唯一通道；契约验证清单与验收报告是证据落点。本次终审正是用契约矩阵发现缺"已开始"、用复选框发现漏勾、用验收报告发现结论与勾选不一致。
- 不必要：把规则条文写进模板不产生约束力。`openspec validate` 不检查 tasks.md（见附录 A 实测）；本次运行甚至一次 `openspec instructions` 都未调用，模板文本没有成为执行依据。
- 规则复述会造成第二权威与措辞漂移（例如「一处权威实现」与「唯一权威实现」并存；「进程内单元测试」在同一套文件出现 6 次）。
- 若想让模板"有牙齿"，只能增加**能被校验器消费**的字段，否则只是又一段提示。

### 3.3 AGENTS.md 能否代替 schema？

**不能。**

- AGENTS.md 每会话自动注入一次（3699 字符），但只有触发条件（"涉及测试设计必读 test-standards"），命不命中由执行者自评；它不认识本次的 2 小时窗口、相邻不算重叠、重复标识拒绝。
- schema 提供 AGENTS.md 给不了的东西：制品结构、`### Task` 切分、复选框进度、spec 结构校验、归档流程。
- 反向也不成立：schema 不承载规则正文，只承载"写在哪里、有哪些字段"。
- 分工：**rules = 唯一权威条文；AGENTS.md = 常驻索引与铁律；schema = 每变更的制品契约与交接载体。**

### 3.4 加载了几次？

| 内容 | 实测 |
| :--- | :--- |
| AGENTS.md | 每会话 1 次，3699 字符（根会话与子代理相同） |
| `.agents/rules/` 正文 | 本次 0 次重读（复用同会话早前读取；规则合计约 24 KB） |
| schema | 本次 0 次 `openspec instructions`（偏差）；按技能应为每个 artifact 1 次，tasks 为 instruction 3367 字符 + template 2718 字符 |
| executing-plans | `task-start` ×2（简报各 12 行）、`task-done` ×2 |
| apply 指令 | pending 时 1127 字符；all_done 时缩为 29 字符 |

因此"AGENTS.md 一次 + schema 一次"的说法不成立：AGENTS.md 按会话一次；schema 按 artifact 取；规则正文按需读。

## 4. 对照：子代理执行（SDD）的运行

作为对照，此前用 `subagent-driven-development` 跑过同类的 `examples/coupon` 案例（11 个提交，已归档）。该运行**不代表本工作流**，但提供了一个观察：

- 每个实现子代理实际读取了简报列出的 3–4 个规则文件（`code-standards`、`test-standards`、`domain-driven-design`，其中 Task 2 还额外读了 `acceptance-standards`）；评审子代理也读了 `test-standards`。
- 终审同样抓出两个 Important（币种前后空格未定义、币种大小写未归一）并进入修复轮。

差别在于规则触达方式：SDD 是**新上下文按需读取**；executing-plans 是**同一上下文复用已读**。后者在压缩或换会话后会失效。

## 5. 局限

- 单样本、单一模型（deepseek-flash）、同一控制者；只能证明"这条链路可以这样跑通"，不能证明其稳定性。
- 没有做破坏性反证（例如故意提供一份漏写规范的简报，观察是否被抓）。
- 终审本身是子代理判断，仍有漏检可能；本次它依赖的是 tasks.md 的证据声明，说明"证据写得具体"会提高被发现的概率，但这不是校验。
- 此前用临时目录验证 `validate` 行为时使用的是 schema 副本，结论对当前仓库适用，但未覆盖所有 schema（如 `spec-driven` 的 tasks 校验）。

## 6. 改进落地情况

### 6.1 已实施（变更 `harden-rules-workflow`）

| 改进 | 落地方式 |
| :--- | :--- |
| 模板收敛为引用 | `schema.yaml` 与 `templates/tasks.md` 删除规则正文复述，改为引用 `.agents/rules/` 的具体条目；四段正文、契约清单列与验收报告结构保留 |
| 启用注入点 | `openspec/config.yaml` 写入 `context` 与 `operations.apply/archive.guidance`，`instructions apply`/`archive` 可读到规范约束与检查器命令 |
| 会话边界 | 「当前上下文已读」统一改为「本会话已读」；跨会话或压缩后必须重读 |
| 任务可执行化 | 复选框格式固定为「动作；命令与预期结果」，`executing-plans` 的每一步都有可比对结果 |
| 机械检查器 | 新增 `tools/rulescheck`，覆盖测试落位与白盒例外注释、domain 依赖方向、tasks 结构；违规时退出码 1 |
| schema 与 config 分工 | `schema.yaml` 只保留制品结构与通用流程；检查器命令与项目环境约定只在 `config.yaml` 与 `AGENTS.md`；任务结构示例只在 `templates/tasks.md` |
| 存量清理 | 7 个白盒测试文件补充原因注释，检查器在全仓为零违规 |
| 文档 | 本节更新；`AGENTS.md` 增加验收前置与检查器命令 |

检查器命令（仓库根执行）：

```powershell
go run ./tools/rulescheck/cmd/rulescheck -root .
# 期望输出：rulescheck: no violations
```

检查器命令的项目权威是 `openspec/config.yaml`；`schema.yaml` 只在验收任务里引用它，不重复写死命令。

### 6.2 后续修复（本轮）

| 问题 | 处理 |
| :--- | :--- |
| logx 的 Windows 文件锁失败 | **已修**：`compressFile` 先关闭源文件再删除；`missing source` 用例在删除前关闭句柄。全仓 `go test ./...` 通过 |
| 无强制门禁 | **已加**：`.githooks/pre-commit` 运行规则检查器与 `openspec validate --changes --strict`，并设置 `core.hooksPath=.githooks` |
| 历史变更未归档 | `split-logx-rollingfile` 已归档 |
| 实验分支未合并 | `case/coupon-discount`、`case/reservation-inline` 已合并入 main，模块测试与主规格校验通过 |
| 文档链接失效 | 改为 `git show <branch>:<path>` 形式；工作区记录已 prune |

### 6.3 仍未解决

1. **断言质量**：检查器只判结构；拒绝用例是否断言状态仍由评审负责（token 案例已证明评审能抓到）。不引入「拒绝测试必须有两个断言」之类的启发式规则，避免虚假合规。
2. **`openspec validate` 的盲区**：不校验 proposal/design/tasks 内容，属平台限制；检查器只补 tasks 结构。
3. **无远程 CI**：pre-commit 可用 `--no-verify` 绕过，且只在本机生效。
4. **示例的延期 minor**：coupon 的数值上界与不适用依据、reservation 的零值 `Schedule`、空白标识、优先级用例等尚未逐项修复。
5. **README/Example**：示例仍缺可直接运行的入口。

## 7. 产物与处置

- 分支 `case/reservation-inline`（头提交 `f462778`）已合并入 `main`；工作区已移除。
- 归档的 tasks.md 与主规格现在也在 `main` 的 `openspec/changes/archive/` 与 `openspec/specs/` 下，可直接查看。
- 过程记录未提交（git-ignored），已随工作区移除；其中的 Rulings 与延期项已汇总在本文第 4–5 节。
- 如需保留分支历史可直接保留；不需要时 `git branch -d case/reservation-inline`。

## 附录 A：此前对 OpenSpec 校验行为的实测

在临时目录复制本仓库的 `openspec/` 后验证：

| 实验 | 结果 |
| :--- | :--- |
| `skip_specs: true` + 垃圾 proposal/design/tasks（无 Task 标题、无规范字段、无契约表、无验收报告） | `validate --strict` 通过 |
| 正常变更 + 合法 delta 规格 + 垃圾 tasks + **缺少 design.md** | 通过 |
| 正常变更 + 需求缺少 `#### Scenario:` | 失败（`ADDED "…" 必须至少包含一个场景`） |
| 正常变更 + 完全没有 delta 规格且未设 `skip_specs` | 失败 |
| `config.yaml` 设置 `context` / `operations.archive.guidance` | `instructions apply/archive` 返回对应字段；未设置时 archive 仅返回 `changeName` 与 `root` |

结论：OpenSpec 校验的是 spec 结构与 delta 存在性，不校验 proposal/design/tasks 的模板内容。

## 附录 B：本次验证命令

```powershell
# 规划与校验（工作区 D:\project\src\refactor-inline）
openspec new change add-reservation-example
openspec validate add-reservation-example --strict --json

# 执行（executing-plans）
bash <skills>/subagent-driven-development/scripts/sdd-workspace <plan>
bash <skills>/executing-plans/scripts/task-start <plan> 1
bash <skills>/executing-plans/scripts/task-done <plan> 1 <base> -- go -C examples/reservation test ./...

# 验收
go -C examples/reservation test -count=1 ./...
go -C examples/reservation test -race -count=1 ./...
go -C examples/reservation vet ./...
gofmt -l examples/reservation
go -C examples/reservation mod tidy -diff
go -C examples/reservation doc -all ./domain
go -C examples/reservation list -m all

# 归档
openspec archive add-reservation-example -y
openspec validate --specs --strict --json
```
