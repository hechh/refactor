# 任务清单

## 1. 建立独立模块与行为基线

### Task 1: 建立独立模块与行为基线

**规范：** 开始前先读 [代码规范 §1–2](../../../.agents/rules/code-standards.md)、[测试规范 §4.2–4.3](../../../.agents/rules/test-standards.md) 的并发与基准要求，以及 [验收规范 §1–5](../../../.agents/rules/acceptance-standards.md) 的证据与状态判定。链接相对本任务文档解析，对应项目根目录 `.agents/rules/` 下的文件。
**边界：** 按[提案四问第 2、4 项](proposal.md#边界与契约影响声明)，仅建立示例自身的标准库模块，不改 API、构建根之外的配置或任何日志规则。

**执行约束：** 每条业务规则保持唯一权威实现，不得擅自改变事务边界或失败语义。默认在进程内验证，文件场景使用测试临时目录或既有错误注入点；只有用户明确要求时才执行真实组件集成测试。缺少证据的必测项记为「未验证」，不得以构建成功或退出码为零代替契约断言。

**上下文与交接：** 先读本变更的 [提案](proposal.md)与[设计](design.md)，从项目根目录的 `examples/logx` 执行命令。在同一份任务文档的「契约验证清单」中登记模块、公开 API 与基准的实际环境、命令、结果和状态，保留导出声明及原始基准输出供 Task 2 比较；未取得基线时明确缺口，不得把迁移后的结果补记为迁移前基线。

- [ ] 1.1 新增独立模块元数据，按设计选择路径及 Go 版本；在源码搬迁前运行 `go list -m`、`go test ./...`，并记录 `go doc -all .` 的导出声明和并发入队基准 `go test -run '^$' -bench '^BenchmarkLogxConcurrentAdmission$' -benchmem ./...`，保存工具链、CPU、`GOMAXPROCS` 和共享环境信息以供对比。

## 2. 提取文件策略并保留写入编排

### Task 2: 提取文件策略并保留写入编排

**规范：** 开始前先读 [领域驱动设计规范 §一、§三](../../../.agents/rules/domain-driven-design.md) 的唯一裁决与依赖方向、[代码规范 §1–2](../../../.agents/rules/code-standards.md) 的白盒落位与文件头说明、[测试规范 §2–6](../../../.agents/rules/test-standards.md) 的场景与证据边界，以及 [验收规范 §1–5](../../../.agents/rules/acceptance-standards.md) 的证据与状态判定。链接相对本任务文档解析，对应项目根目录 `.agents/rules/` 下的文件。
**边界：** 按[提案四问第 1–4 项](proposal.md#边界与契约影响声明)，只有文件包裁决轮转与保留，根包只传已解析选项，保留刷盘、重试及关闭编排，不改变并发边界、失败语义或公开 API。

**执行约束：** 每条业务规则保持唯一权威实现，不得擅自改变事务边界或失败语义。默认在进程内验证，文件场景使用测试临时目录或既有错误注入点；只有用户明确要求时才执行真实组件集成测试。缺少用例、未运行、被跳过、过滤未命中或环境不符的必测项记为「未验证」，不得删除或放宽失败断言来完成任务。

**上下文与交接：** 先读本变更的 [提案](proposal.md)、[设计](design.md)及本任务文档的完整「契约验证清单」，核对 Task 1 的基线证据；缺失或不可比时先说明受影响的验证缺口。从项目根目录的 `examples/logx` 执行命令，迁移后核对根包与内部包的用例落位和实际执行情况。逐项更新同一契约清单中的实际环境、命令、结果和状态；仅在对应验证满足预期后勾选任务，不将局部通过当作全部契约已验证。

- [ ] 2.1 迁移文件轮转与归档实现和相应白盒用例；保持轮转、归档、保留及失败恢复断言，不扩大内部暴露面；从模块根执行 `go test ./internal/rollingfile`，核对文件包不反向导入根包。
- [ ] 2.2 接回根包构造及写入循环，保留端到端断言；针对待写缓冲区在轮转时刷盘失败、恢复后再轮转的场景复用或补齐回归测试。运行 `go test ./...`、`go test -race ./...`，以 `-count=10` 重复契约清单所列并发与取消用例，并按 1.1 同口径重跑基准。核对两包依赖、导出声明和变更范围；记录实测与缺口。本机无法运行竞态检测时，登记具备 cgo 及受支持编译器的验证环境、命令和触发条件，不判通过。

## 3. 验收核对

### Task 3: 验收核对

**规范：** 开始前先读 [验收规范 §1–7](../../../.agents/rules/acceptance-standards.md) 的证据、状态和报告要求、[测试规范 §2.3、§3、§6](../../../.agents/rules/test-standards.md) 的覆盖门槛、边界走查与证据边界，以及 [领域驱动设计规范 §四](../../../.agents/rules/domain-driven-design.md) 的提交前自查清单。链接相对本任务文档解析，对应项目根目录 `.agents/rules/` 下的文件。
**边界：** 按[提案四问](proposal.md#边界与契约影响声明)核对裁决、依赖与副作用，只汇总已有证据，不修改契约或承接前序测试。

**执行约束：** 核对每条业务规则仍只有一处权威实现，事务边界或失败语义未被擅自改变。默认进程内测试，真实组件集成测试须用户明确要求；缺少证据的必测项记为「未验证」，不得将测试替身结果当作真实组件语义的证据。整体为「有条件通过」或「未通过」时，最终验收任务保持未完成。

**上下文与交接：** 读取本变更的 [提案](proposal.md)、[设计](design.md)、全部任务状态、完整「契约验证清单」及其引用的原始证据。按验收规范核对实际执行环境、命令、结果、跳过情况、场景与边界覆盖、并发和基准，在本任务文档的「验收证据报告」填写结论；证据缺口退回对应前序任务补齐，失效的完成标记须撤销，不另建口径不同的清单或计划。

- [ ] 3.1 逐项核对契约清单与实际证据，填写验收证据报告；仅当整体结论为「通过」时勾选。

## 契约验证清单

以下均为计划；实施时在同一表中补记实际环境、命令、结果及单项状态。命令在 `examples/logx` 执行；用例默认在进程内运行，文件场景使用测试临时目录或既有错误注入点。鉴权、分页、数据库事务与事件发布不适用：本例不提供这些机制。涉及的数值、字符串、集合、时间、状态与并发边界据实际断言逐项核对。

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 模块与公开 API | 在模块根解析导入并运行所有包；对比拆分前后公开声明 | 模块路径正确，两包均可测试，公开签名及常量不变 | 不扩大公开 API，不引入外部依赖或反向导入 | 1.1、2.1、2.2；`go list -m`、`go list ./...`、`go doc -all .`、检查模块文件及依赖 | 计划：本地 Go；实测：未执行 |
| 入口、配置与输出 | 合法配置、默认配置、非法配置；实例与默认入口；文本、JSON、分组和来源 | 默认值、级别过滤、字段和来源不变，实例互不干扰，非法配置拒绝创建 | 不写非法配置的日志，不替换既有默认实例，不改变记录来源及属性分组 | 2.2；`TestLoggerRejectsInvalidConfiguration`、`TestLogxConfigDefaults`、`TestInstancesDoNotReplaceGlobalLoggerOrEachOther`、`TestDefaultLifecycle`、`TestLoggerWritesStructuredRecordsAndChangesLevel`、`TestHumanRuntimeLogFormat`、`TestWithAttrsKeepsOriginalGroupScope`；不足则补齐断言 | 计划：本地 Go，`go test ./...`；实测：未执行 |
| 队列接纳与关闭 | 可入队、队列满、超时、取消、关闭后提交、并发写入和关闭 | 保持原丢弃计数、超时降级和取消结果；关闭排空且可重复等待 | 已取消或关闭后的提交不再入队；取消不写降级输出；不重复写入已排空记录 | 2.2；`TestLogxAdmission`、`TestLogxAdmissionExpiredWaitDoesNotTakeNewSpace`、`TestWaitingEnqueueAndShutdownCancellation`、`TestLogxShutdown`、`TestLoggerConcurrentWriteAndIdempotentShutdown`、`TestDefaultConcurrentShutdown`；并发与取消用例重复运行 | 计划：本地 Go，`go test -race ./...`，`go test -count=10 .`；实测：未执行 |
| 缓冲、重试与运行期轮转 | 正常达到周期或大小条件；轮转前刷盘失败或短写；持续失败后恢复 | 先刷盘后检查轮转；剩余字节有界且可恢复；失败统计和恢复输出不变 | 缓冲未排空时不重命名或清理；已写前缀不重写，不丢弃仍保留的待写数据 | 2.2；`TestSinkPeriodAndSizeRotation`、`TestLogxWriterRecovery`、`TestPersistentWriteFailureIsBoundedAndRecovers`、`TestOversizedRecordDoesNotExceedBufferLimit`；若未同时断言失败时无归档与恢复后的内容和归档时序，新增定向回归 | 计划：本地 Go，`go test ./...`、`go test -race ./...`；实测：未执行 |
| 文件轮转、命名与保留 | 启动旧文件、空文件、阈值下/等于/上、跨周期、归档名冲突、保留时间与数量边界 | 后缀与索引、时间和大小阈值、保留边界与活动文件行为不变 | 不覆盖已有归档、不清理不匹配文件、不为空文件制造归档 | 2.1、2.2；`TestLogxRotationBoundaries`、`TestLogxRotationAcrossPeriods`、`TestLogxRetentionBoundaries`、`TestEmptyRotationArchiveCollisionsAndDirectoryErrors`、`TestDefaultsAndCleanupIgnoreUnrelatedFiles`、`TestStaleLogIsRotatedOnStartup` | 计划：本地 Go，`go test ./...`；实测：未执行 |
| 文件失败与恢复 | 归档名耗尽、重命名或压缩失败、启动期轮转失败、清理报错 | 保留原失败传播与合并规则，运行期按原路径恢复，新周期写入活动文件；启动失败不返回可用实例 | 不发布半成品、不在压缩成功前删除原归档，不吞掉应报告的错误 | 2.1、2.2；`TestArchiveNamespaceExhaustion`、`TestLogxArchiveFailure`、`TestRotationFailurePathsRecover`、`TestCompressionFailureDoesNotLeavePartialArchive`、`TestStaleLogRotationFailureRejectsNewLogger`、`TestSinkRecordsRotationAndCleanupErrors` | 计划：本地 Go，`go test ./...`；实测：未执行 |
| 并发入队基准 | 同环境对比迁移前后 | 记录每次操作耗时与分配，无硬性指标，仅作观测 | 不把基准替代行为断言或外推为生产指标 | 1.1、2.2；`BenchmarkLogxConcurrentAdmission` | 计划：同 Go、CPU、`GOMAXPROCS`，`go test -run '^$' -bench '^BenchmarkLogxConcurrentAdmission$' -benchmem ./...`；实测：未执行 |

## 验收证据报告

规划阶段未实施、未运行 Go 测试。执行后按验收规范填写实际证据与结论。
