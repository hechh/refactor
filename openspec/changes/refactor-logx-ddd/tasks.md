# 任务清单

## 1. 建立兼容性基线

### Task 1: 建立兼容性基线

**规范：** `.agents/rules/需求分析规范.md` 接口契约、配置字段与细化完成条件；`.agents/rules/领域驱动设计规范.md` §一；`.agents/rules/测试规范.md` §1–4、§7；编写测试适用 `.agents/rules/代码规范.md` §1–2；本组不判定整体验收。

**边界：** 既有导出面和已确认的输出、投递与关闭行为是基线；不会把私有函数、类型或锁布局定成公开契约。本组不改变裁决点、依赖、生产副作用或并发语义。遇到会改变兼容范围的矛盾，暂停相应修改并确认。

**执行约束：** 只允许补充 `examples/logx/` 的回归测试和基准，记录现有证据与缺口。不修改生产代码，不以当前实现反推未确认的要求，不通过放宽断言使基线通过。

**上下文与交接：** 在项目根运行命令；原变更目录 `openspec/changes/refactor-logx-ddd`。查阅 [提案](proposal.md)、[设计](design.md) 及 [原任务单](tasks.md#契约验证清单)。无增量规格；以原任务单的公开 API、配置、输出及生命周期场景为目标，无前置任务。实测填回原清单。

- [ ] 1.1 记录导出名称、方法集、签名及 `Config` 字段和默认值，补齐受影响的公开契约回归用例；在未重写的版本运行 `go doc -all ./examples/logx` 和 `go test -count=1 ./examples/logx`，保存导出面快照并登记通过项或真实缺口。
- [ ] 1.2 以 `BenchmarkLogxConcurrent` 固定级别、字段、队列配置和进程内输出，并记录实际丢弃统计或负载条件，确保前后口径一致；运行 `go test ./examples/logx/... -run '^$' -bench '^BenchmarkLogxConcurrent$' -benchmem`，登记 Go、CPU、`GOMAXPROCS`、机器共享情况与吞吐、分配基线，不设新性能门槛。

## 2. 收口入口与配置

### Task 2: 收口入口与配置

**规范：** `.agents/rules/领域驱动设计规范.md` §一、§三；`.agents/rules/代码规范.md` §1–2；`.agents/rules/测试规范.md` §1–3、§4.1、§5、§7；需求已细化，本组不改契约、不作验收结论。

**边界：** 活动级别由所选入口的单一策略裁决，配置初始级别和更新共用解析；默认入口只选目标，门面负责装配。保留同步编码、`With` 的绑定范围和调用点，不改变默认 logger、动态级别变更或文件副作用。

**执行约束：** 仅修改 `examples/logx/` 的入口、构造装配、配置与对应测试。保留 `Config` 的校验与缺省、`*Logger` 的原方法集和嵌入 `Entry`、包级函数和 `Slog()`；不引入新的日志级别方法、字段格式、导出类型或依赖。

**上下文与交接：** 在项目根执行；原变更目录 `openspec/changes/refactor-logx-ddd`。查阅 [提案](proposal.md)、[设计](design.md) 及 [原任务单](tasks.md#契约验证清单)。无增量规格；保持公开面、配置、过滤、text/JSON 与绑定契约。前置任务 1，证据写回原清单对应行。

- [ ] 2.1 集中配置默认值、校验及级别解析；扩充无效配置无副作用、默认值和无效级别更新断言，运行 `go test -count=1 ./examples/logx -run 'Test.*(Configuration|Defaults|Level)'`，预期命中相关用例且通过；对照 1.1 快照确认导出面不变。
- [ ] 2.2 收口包级函数、实例入口和 `slog` 适配，保留格式、调用点与绑定范围；运行 `go test -count=1 ./examples/logx -run 'Test.*(Structured|Format|Group|Source|DefaultLifecycle|Instances)'`，预期相关场景通过，过滤无输出、字段不跨组。

## 3. 隔离异步投递与关闭

### Task 3: 隔离异步投递与关闭

**规范：** `.agents/rules/领域驱动设计规范.md` §一、§三；`.agents/rules/代码规范.md` §1–2；`.agents/rules/测试规范.md` §1–3、§4.1–4.2、§6–7；本组不重新定义契约或判定整体验收。

**边界：** 投递边界独占接收、满队列分支和关闭状态，输出只消费已接收记录；默认装配不管理队列。保持当前并发可见结果、保存记录顺序和关闭记账，不因背压策略引入文件写入或重复降级。

**执行约束：** 在 `examples/logx/` 抽取投递本体与门面接线，不改格式与轮转策略。用进程内屏障覆盖等待和取消，检验真实的入队与关闭同步。默认实例在未结束时仍保留所有权，不引入自动重初始化。

**上下文与交接：** 在项目根执行；原变更目录 `openspec/changes/refactor-logx-ddd`。查阅 [提案](proposal.md)、[设计](design.md) 及 [原任务单](tasks.md#契约验证清单)。无增量规格；保持队列、降级、计数、取消和关闭契约。前置任务 1–2；证据写回原清单。

- [ ] 3.1 集中队列、记录所有权、满队列等待与丢弃统计；实际断言及时释放槽位、调用取消和计时器到期时的去向及计数，运行 `go test -count=1 ./examples/logx -run 'Test.*(Queue|Enqueue|Delivery)'`，预期命中全部投递分支且通过。
- [ ] 3.2 收口单消费者排空、等待与重复关闭；覆盖取消后再等待、已接收记录顺序、包级回退及独立实例不受影响。运行 `go test -race -count=10 ./examples/logx -run 'Test.*(Shutdown|Concurrent|DefaultLifecycle)'`，预期相关场景反复通过且无竞态。

## 4. 收口输出与文件生命周期

### Task 4: 收口输出与文件生命周期

**规范：** `.agents/rules/领域驱动设计规范.md` §一、§三；`.agents/rules/代码规范.md` §1–2；`.agents/rules/测试规范.md` §1–3、§4.1、§5–7；本组不重新定义契约或判定整体验收。

**边界：** 输出侧负责控制台、缓冲、周期、轮转、归档与故障报送，不反向依赖投递或全局生命周期。保持文件副作用、定时/批量写入、部分写入恢复、错误归集及输出顺序；不增加持久性与并行维护保证。

**执行约束：** 限 `examples/logx/` 的输出实现、必要的装配调整和测试；保留文件权限、归档格式、保留策略及默认值，在本地临时目录验证实际文件操作，用窄替身验证错误分支，不启动外部服务。

**上下文与交接：** 在项目根执行；原变更目录 `openspec/changes/refactor-logx-ddd`。查阅 [提案](proposal.md)、[设计](design.md) 及 [原任务单](tasks.md#契约验证清单)。无增量规格；保持刷写、恢复、轮转、压缩与保留契约。前置任务 1–3；证据写回原清单。

- [ ] 4.1 分离输出缓冲、控制台、失败处理和重试记账；运行 `go test -count=1 ./examples/logx -run 'Test.*(Write|Sink|Buffer|Console|Dropped|Flush)'`，预期在既有用例之外命中部分写入、定时/批量刷写与错误恢复场景，且断言无重复写入。
- [ ] 4.2 集中滚动文件策略，覆盖启动轮转、日期/小时切换、大小阈值、冲突归档、压缩失败及保留。运行 `go test -count=1 ./examples/logx -run 'Test.*(Rotat|Archive|Compress|Cleanup)'`，预期现有及补齐用例通过、实际归档内容正确且无禁止的删除或覆盖。

## 5. 整体兼容性复测

### Task 5: 整体兼容性复测

**规范：** `.agents/rules/领域驱动设计规范.md` §三、§四；`.agents/rules/测试规范.md` §2.3、§3、§4.2–4.3、§6；只运行已就绪的用例和核对差异，不改代码、不判定整体结论。

**边界：** 跨入口到文件核对三个裁决点仍唯一及依赖方向正确；观察公开结果而非私有布局，保留原并发和文件副作用；不把基准当正确性或新的性能门槛。

**执行约束：** 仅执行整包测试、竞态测试、并发重跑和同口径基准。若存在失配，退回负责该部分的任务；不得降低断言或靠重复执行掩盖间歇失败。

**上下文与交接：** 在项目根执行；原变更目录 `openspec/changes/refactor-logx-ddd`。查阅 [提案](proposal.md)、[设计](design.md) 及 [原任务单](tasks.md#契约验证清单)。无增量规格；复查契约清单全部适用行和 1.1、1.2 基线。前置任务 1–4；实测环境和命令回填原清单。

- [ ] 5.1 复测受影响包及新增测试子包（如有），核对导出面与差异；运行 `go doc -all ./examples/logx`、`go test -count=1 ./examples/logx/...`、`go test -race ./examples/logx/...` 和 `go test -race -count=10 ./examples/logx/... -run 'Test.*(Shutdown|Concurrent|Queue|Enqueue)'`，预期接口一致、相关用例确实执行且无竞态。按设计检查唯一裁决与禁止依赖。
- [ ] 5.2 复跑 `go test ./examples/logx/... -run '^$' -bench '^BenchmarkLogxConcurrent$' -benchmem`，登记与 1.2 同口径的实测以及差异，结果只作观测；若不可比，记录原因，不报性能改善。

## 6. 验收核对

### Task 6: 核对验收证据

**规范：** `.agents/rules/验收规范.md` §1–7；`.agents/rules/测试规范.md` §2.3、§3、§6；仅核对证据，不写代码或测试、不重新开展设计或需求分析。

**边界：** 以原清单的入口、投递和输出契约为准，核对依赖及副作用证据，不替代边界裁决或扩大既有承诺。无规格增量，内部形状不是验收目标。

**执行约束：** 不补做前序任务应完成的测试，不降低门槛；存在失败或未验证项，退回责任任务，整体不是「通过」不勾选本项。

**上下文与交接：** 在项目根核对；原变更目录 `openspec/changes/refactor-logx-ddd`。查阅 [提案](proposal.md)、[设计](design.md) 及 [原任务单](tasks.md#契约验证清单)。无增量规格，前置任务 1–5 的证据在原清单；回填 [原验收证据报告](tasks.md#验收证据报告)。

- [ ] 6.1 逐项核对场景、断言、副作用与实际运行证据；以原任务单验收证据报告为验核，预期整体结论为「通过」。

## 契约验证清单

测试命令从项目根执行。表中的计划均未运行；执行后在原单元格追加实际环境、具体命令或检查、结果、证据位置与状态。预计补充的用例归所属任务，不算既有覆盖。

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| 公开 API | 包级入口、`Logger`、`Entry`、`Config`、常量与 `Slog()` | 导出名、签名、方法集、字段和常量保持兼容 | 不增加公开配置或依赖 | 1.1、2.1、5.1；公开编译断言与导出面快照对比 | 计划：本地 Go；`go doc -all ./examples/logx`、包测试 |
| 缺省和校验 | 缺省配置、非正默认项、有效枚举及非法级别/格式/周期 | 保持起始级别、目录、文件名、格式、批量、队列、间隔与轮转默认值；非法配置返回相应错误 | 非法配置不创建文件或替换当前实例 | 1.1、2.1；`TestLoggerRejectsInvalidConfiguration`、`TestDefaultsAndCleanupIgnoreUnrelatedFiles`，补齐副作用与各默认项 | 计划：本地 Go、临时目录；2.1 |
| 活动级别 | 阈值以下、相等、以上；合法调级、别名及非法调级 | 包级、实例和 `Slog()` 保留过滤、别名和当前级别行为 | 被过滤记录不写出；非法更新不改变当前值 | 2.1、2.2；`TestLoggerWritesStructuredRecordsAndChangesLevel`、`TestDefaultLifecycle`，补齐边界 | 计划：本地 Go、临时目录；2.1、2.2 |
| 格式、字段与来源 | text/JSON、分组/兄弟组、字段绑定、`AddSource` 开关、`FATAL` | 保持可读前缀、JSON 字段、字段作用域和原始调用点，保留既有值编码 | 不串组、不误指向内部辅助函数、不改变编码规范 | 2.2；`TestHumanRuntimeLogFormat`、`TestWithAttrsKeepsOriginalGroupScope`、`TestDefaultLifecycle`、`TestTextHandlerFormatsFatalAndGroups`，补齐格式与入口组合 | 计划：本地 Go、临时目录；2.2 |
| 默认实例 | 初始化前、无效和重复 `Init`、关闭、完成后再次 `Init` | 无默认实例时写 `stderr`；拒绝重复初始化；结束后可重新初始化；`With` 仍绑定原目标 | 失败不切换输出；不改标准 `slog.Default()` 或独立实例 | 2.2、3.2；`TestDefaultLifecycle`、`TestInstancesDoNotReplaceGlobalLoggerOrEachOther`，补齐回退和旧绑定 | 计划：本地 Go、临时目录与隔离捕获；2.2、3.2 |
| 队列接收 | 有槽位、满时低于 `WARN` | 有槽位则接收；低级别满时立即丢弃、计数加一 | 不阻塞等待；丢弃记录不输出、不写降级目标 | 3.1；`TestQueueOverflowCancellationAndClosed`，补齐写入去向 | 计划：本地 Go、进程内队列；3.1 |
| 高级别背压 | 满队列下释放槽位、等待取消、既有 `100ms` 计时器到期 | 释放则接收；取消返回上下文错误并计丢；超时计丢且尝试写 `stderr` | 不重复接收、计数或降级；取消不写降级目标 | 3.1；`TestWaitingEnqueueAndShutdownCancellation`，补齐降级实际内容、次数和取消副作用 | 计划：本地 Go、同步屏障与隔离捕获；3.1 |
| 关闭与并发 | 接收与关闭并发；重复关闭；等待取消后再等待 | 关闭后拒绝旧目标新记录；已接收记录按队列顺序排空；已有取消错误和记账保持；重复关闭可等待同一完成结果 | 不发生向已关闭队列发送、重复写、提前替换未完成的默认实例 | 3.2、5.1；`TestLoggerConcurrentWriteAndIdempotentShutdown`、`TestDefaultConcurrentShutdown`、`TestWaitingEnqueueAndShutdownCancellation`，补齐顺序及计数断言 | 计划：支持竞态检测的 Go 环境；3.2、5.1 |
| 缓冲与刷写 | 定时、批次阈值两侧与 `ERROR` 提前刷写；文件缓冲上限以及超大记录 | 按既有时点刷写；未满保留数据，超限计丢；丢弃摘要保持原格式 | 不超过文件缓冲上限；不混合格式，不把摘要重复计入丢弃数 | 4.1；`TestOversizedRecordDoesNotExceedBufferLimit`、`TestDroppedFormatLevelsAndTextValues`，补齐定时/批次场景 | 计划：本地 Go、可控定时与临时目录；4.1 |
| 输出故障与恢复 | 控制台失败、磁盘写失败、部分写入、恢复与关闭失败 | 保留未写字节、按既有路径重试；输出故障可计数，关闭返回现有最终错误；控制台失败不阻断文件 | 不重写成功字节、不清空待重试数据、不隐去未恢复错误 | 4.1；`TestHandlerAndConsoleErrors`、`TestSinkRecoversWithoutLosingPendingBytes`、`TestPersistentWriteFailureIsBoundedAndRecovers`，补齐部分写入及关闭错误 | 计划：本地 Go、临时目录与可控输出替身；4.1 |
| 时间轮转 | 启动旧文件、日期/小时跨期、同周期与空文件 | 根据本机时钟及启动文件修改时间按既有方式分卷；空文件不产生无意义归档 | 不混淆归档日期或覆盖已有归档 | 4.2；`TestStaleLogIsRotatedOnStartup`、`TestEmptyRotationArchiveCollisionsAndDirectoryErrors`，补齐日期和小时边界的可控时间用例 | 计划：本地 Go、可控时钟与临时目录；4.2 |
| 大小轮转 | 低于、等于、超过阈值，含批次下的检查时点 | 保持既有阈值与分卷时机，归档包含应归档记录，新文件可继续写 | 不引入硬字节上限语义或拆散记录 | 4.2；`TestSinkPeriodAndSizeRotation`、`TestRollingFileUsesReadableDateAndIndexName`，补齐数值边界 | 计划：本地 Go、临时目录；4.2 |
| 归档保留与恢复 | 编号冲突、压缩成功/失败、数量/年龄清理及维护错误 | 保留命名与压缩产物、按既有条件清理候选归档；故障可观察，恢复后可继续输出 | 不覆盖已有归档、不遗留损坏的压缩产物、不删除原匹配条件之外的文件 | 4.2；`TestRotationCompressionCleanupAndFailureRecovery`、`TestCompressionFailureDoesNotLeavePartialArchive`、`TestSinkRecordsRotationAndCleanupErrors` | 计划：本地 Go、临时目录及现有故障场景；4.2 |
| 规则归属 | 对照提案四问复审源码及差异 | 过滤、投递和文件策略各有单一权威；实际依赖方向符合设计 | 不产生反向依赖、额外抽象或越界重构 | 5.1；源码与 diff 检查 | 计划：项目根；差异检查并记录结构核对结果 |
| 并发基准观测 | 前后同配置、字段和替身 | 记录环境、吞吐、分配与负载/丢弃口径；无性能门槛 | 不用基准替代行为断言或据此推出部署表现 | 1.2、5.2；`BenchmarkLogxConcurrent` | 计划：本地 Go、同机器与配置；`-benchmem` |
| 不涉及机制 | 身份权限、租户、分页、数据库事务、领域事件与跨进程投递 | 不适用，本次只改变进程内日志库的职责结构 | 不增加上述功能 | 5.1；按影响范围核对 | 状态=不适用；依据=当前库及本次变更不定义这些机制 |

## 验收证据报告

规划阶段：尚未执行实现或验收，不登记通过状态。实施后按验收规范填写实测环境、命令、结果、场景覆盖、边界走查、并发与基准、逐项证据及必要的补测计划。
