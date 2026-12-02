# logx 重构 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use subagent-driven-development (recommended) or executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 重构 `examples/logx` 的接收、后台写入和归档边界，保留公开契约，修复关闭等待误计丢弃与 Windows gzip 归档失败。

**Architecture:** 保留一个 Go 包、现有 `slog` 入口和每实例单个后台写入者。接收端独占入队与停止接收；后台独占缓冲、退避、关闭结果和丢弃摘要；文件组件独占周期、活动句柄和归档生命周期。

**Tech Stack:** Go 1.25 或更新版本；Go 标准库 `log/slog`、`testing`、`compress/gzip`；Windows 和 Linux。

**Spec:** [process-logging 增量规格](specs/process-logging/spec.md) 为行为权威；同时读[提案](proposal.md)、[技术设计](design.md)和[契约验证清单](#契约验证清单)。本文件是 `refactor-logx` 唯一的实施任务清单，也是 Superpowers 的 `PLAN_FILE`（仓库根相对路径 `openspec/changes/refactor-logx/tasks.md`）。`Task N` 是任务边界，`N.M` 复选框是唯一的步骤进度；验收记录更新本文件，不维护第二份计划。

## Global Constraints

- **必读入口：** 开始执行先读 `AGENTS.md`；改任何生产代码或测试前读 `.agents/rules/code-standards.md`；讨论职责边界、编写和评审测试、报告验收前分别读 `.agents/rules/domain-driven-design.md`、`.agents/rules/test-standards.md`、`.agents/rules/acceptance-standards.md`。本次四份均触发。它们不会自动加载；任务交接和最终评审 brief 必须重列适用路径、边界结论和下述两条硬约束。
- **代码规范：** 按代码规范写中文注释并统一术语；保留工具标记、既有对外字面量和文本／JSON 样式。本计划新增的同包测试只验证必须使用未导出符号的内部边界，并在文件顶部用中文说明原因；新增模块级黑盒测试遵守默认目录及例外规则，不为迁移目录改动无关测试。
- **裁决点：** 级别由 `slog.LevelVar` 裁决；接收端独占入队、过载和停止接收；后台独占写入重试与实丢统计；文件组件独占轮转和保留规则。**规则与边界硬约束：** 每条规则只保留一处权威实现，不得擅自改变事务边界或失败语义。
- **职责与依赖：** 单包、仅标准库；入口与格式化不依赖后台文件状态；后台依赖文件组件而不反向依赖。不新增公开扩展点、不迁移调用方、不改 `slog.Default()`，只改动 `examples/logx/` 和约定的验收记录。
- **一致性与副作用：** 同一实例串行写文件；停止接收后仍排空，等待超时不取消后台、不计丢弃；归档输入／输出均关闭且 gzip 已发布才删除原件。不新增 `fsync`、崩溃恢复或同一路径跨实例／进程一致性保证。
- **歧义与假设：** 以现有公开测试和增量规格为兼容基线；只把关闭计数和正常 gzip 生命周期作为已批准的行为修正，不把现有错误文案、并发事件恰好同时就绪时的先后、外部进程竞争写文件当成新契约。影响兼容和失败语义的冲突，不用任务台账自行扩大范围；按仓库规则先提出。
- **固定值：** 默认 `logs/service.log`、`info`、`text`、按日；队列 `8192`、批量 `200`、刷写间隔 `1s`、大小 `100 MiB`、高等级等待 `100ms`、文件缓冲 `4 MiB`、归档查找 `10000` 次；队列阈值为 `WARN`，即时刷写阈值为 `ERROR`。保留 `date`／`hour`、`<base>_<period>_<index><ext>[.gz]`、本地时间与现有保留匹配口径；大小触发阈值不是单文件硬上限。
- **验收证据硬约束：** 默认做进程内单测，不启动真实服务、数据库或容器；真实组件集成测试需明确授权。用本地临时目录验证 Go 文件适配器的正常归档，不用替身结果替代 Windows 句柄证据。缺少证据的必测项记「未验证」，不可勾选最终验收任务。
- **执行准备：** 只在确认开始实施后使用隔离工作树。若 OpenSpec 变更仍未跟踪，先确认隔离工作树能读到同一版本的四份制品及 `.openspec.yaml`；需要时仅复制已确认的变更文件到空路径并比对哈希，不覆盖已有文件。不要为此更改源工作区或直接在 `main` 实施。以下 Go 命令都在 `examples/logx/` 下运行，PowerShell 先设 `$env:GO111MODULE='off'`，Bash 用 `export GO111MODULE=off`。Git 命令从仓库根运行。Task 6 前只把命中的定向测试作为该任务的通过证据，不把已知 Windows 失败或未命中误报为绿。

## Review Focus

- 队列满时等待中的 `WARN` 遇上关闭，不能在接收关闭后写入队列、挂死或 panic：Task 2 `TestLogxAdmission/stop_while_waiting`。
- stderr 降级写入阻塞时，不能阻止停止接收或等待已接收记录排空：Task 2 `TestLogxAdmission/blocked_fallback`。
- `Write` 返回 `(0, nil)` 不能发生忙循环、吞数据或报成功：Task 3 `TestLogxWriterRecovery/zero_progress`。
- 空活动文件跨日或跨小时后，不能因旧周期产生空归档或用错下一次归档名：Task 4 `TestLogxRotationBoundaries/empty_period`。
- gzip 已发布后删除原件失败，必须报告错误并保留两个仍可读的副本，不得删除成功产物：Task 5 `TestLogxArchiveFailure/remove_original`。

---

## 文件落位

| 文件 | 职责和改动归属 |
| --- | --- |
| `examples/logx/config.go`、`examples/logx/logger.go` | 配置归一校验；实例组装、对外方法和关闭结果；Task 1–4。 |
| `examples/logx/admission.go`、`examples/logx/handler.go`、`examples/logx/default.go` | 接收状态及有界队列；格式化只依赖等级与提交函数；默认实例维持既有生命周期；Task 2。 |
| `examples/logx/sink.go` | 保留 `logSink`，只放单消费者、缓冲、刷写、退避、错误与摘要；Task 2–4。 |
| `examples/logx/rolling_file.go` | 从 `sink.go` 移出活动文件和轮转、命名、保留；Task 4–5。 |
| `examples/logx/archive.go` | 私有 gzip 完成顺序和必要的文件操作替身；Task 5。 |
| `examples/logx/logger_test.go`、`examples/logx/default_test.go`、`examples/logx/failure_test.go`、`examples/logx/remaining_paths_test.go`、`examples/logx/regression_test.go` | 复用、补齐现有测试；随接口改变更新白盒构造，不放宽原断言。Task 1–5。 |
| `openspec/changes/refactor-logx/tasks.md` | Task 6 只登记可追溯的执行证据及准确的任务状态。 |

## 1. 固定配置、输出兼容和并发基线

### Task 1: 固定配置、输出兼容和并发基线

**Files:** 修改 `examples/logx/config.go`、`examples/logx/logger.go`、`examples/logx/logger_test.go`；复用 `examples/logx/default_test.go`、`examples/logx/instance_test.go`、`examples/logx/regression_test.go` 的公开行为断言。

**Interfaces:** 消费现有 `New(Config) (*Logger, error)`、`(*Logger).Slog() *slog.Logger`、`(*Logger).SetLevel(string) error`；产出私有 `resolveConfig(cfg Config) (Config, slog.Level, error)` 和 `BenchmarkLogxConcurrentAdmission`，后者由 Task 2 保持测量口径。

- [x] 1.1 **写特征测试和基准。** `TestLogxConfigDefaults` 先调用现有 `applyDefaults`，逐项比较全局约束中的默认值；在非并行子测试用 `t.Chdir(t.TempDir())`，以 `New(Config{})` 写一条 `Info`，关闭后用 `os.Stat("logs/service.log")` 和文本断言核对路径、级别和布局。扩展 `TestLoggerRejectsInvalidConfiguration`：三种非法配置均指向不存在的子目录，断言 `err != nil && logger == nil` 与 `errors.Is(statErr, os.ErrNotExist)`。扩展调级测试：调至 `warn`，旧条目的 `Info` 被过滤、`Warn` 保留，`Dropped() == 0`；非法级别返回错误且 `Level() == slog.LevelWarn`。基准固定队列 `8192`，单消费者只排队列、不格式化及访问磁盘；`b.RunParallel` 入队相同已编码的 `INFO` 字节，报告 `dropped/op` 和 `-benchmem`。
- [x] 1.2 **在旧实现上记录基线。** Run: `go test -count=1 -v -run 'Test(LogxConfigDefaults|LoggerRejectsInvalidConfiguration|LoggerWritesStructuredRecordsAndChangesLevel|HumanRuntimeLogFormat|DefaultLifecycle|InstancesDoNotReplaceGlobalLoggerOrEachOther|WithAttrsKeepsOriginalGroupScope)$' .`。Expected: 用例均命中且通过，这是兼容特征测试，不造一个虚假的 RED。
- [x] 1.3 **测量旧入队路径。** Run: `go test -run '^$' -bench '^BenchmarkLogxConcurrentAdmission$' -benchmem -count=5 .`。Expected: 5 个有效样本，记录 Go、OS、CPU、`GOMAXPROCS`、`ns/op`、`allocs/op` 与 `dropped/op`，供 Task 6 同口径比较；不设性能阈值。
- [x] 1.4 **移动纯配置处理。** `resolveConfig` 在 `config.go` 中复用 `applyDefaults`、`parseLevel` 和原验证条件；`New` 仅在其成功后创建目录和资源。不改变错误文本或新增长度、路径等验证。用既有特征断言核对重构前后的兼容行为。
- [x] 1.5 **重跑 步骤 1.2 命令。** Expected: 命中同一组用例，全部通过，无新资源副作用。
- [x] 1.6 **提交。** `git add -- examples/logx/config.go examples/logx/logger.go examples/logx/logger_test.go`，`git commit -m '拆出 logx 配置校验并固定兼容基线'`。

## 2. 收口入队、关闭和默认实例所有权

### Task 2: 收口入队、关闭和默认实例所有权

**Files:** 新增 `examples/logx/admission.go`；修改 `examples/logx/logger.go`、`examples/logx/handler.go`、`examples/logx/default.go`（仅在生命周期测试需要时）、`examples/logx/logger_test.go`、`examples/logx/default_test.go`、`examples/logx/failure_test.go`、`examples/logx/remaining_paths_test.go`、`examples/logx/regression_test.go`。新测试优先扩展对应文件。

**Interfaces:** 消费 Task 1 的 `resolveConfig(Config) (Config, slog.Level, error)`；产出 `newAdmission(size int, stderr io.Writer, deadline func() (<-chan time.Time, func())) *admission`、`(*admission).enqueue(context.Context, slog.Level, []byte) error`、`(*admission).records() <-chan record`、`(*admission).signalSpace()`、`(*admission).stop()`、`(*admission).dropped() uint64`、`(*admission).takePending() uint64`、`(*admission).restorePending(uint64)`。保留 `record` 的 `level slog.Level`、`data []byte`。`Logger.done` 继续表示后台完成，供包级生命周期观察。

- [x] 2.1 **写旧代码能编译的失败回归。** 在 `remaining_paths_test.go` 写 `TestLogxShutdown/timeout_then_retry`，按 `TestWaitingEnqueueAndShutdownCancellation` 的旧白盒构造创建 `l`，令 `done` 未关闭、无真实丢弃。用过去的截止时刻确定性地产生 `context.DeadlineExceeded`；验证后由测试首次关闭 `done`，另一次 `Shutdown` 应成功。步骤 2.4 再用真实后台与写入屏障验证已接收日志只写一次且无虚假摘要。

```go
before := l.Dropped()
ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
defer cancel()
if err := l.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
    t.Fatalf("关闭等待未返回截止错误：%v", err)
}
if got := l.Dropped(); got != before {
    t.Fatalf("等待超时改变了丢弃计数：原值 %d，现值 %d", before, got)
}
```

- [x] 2.2 **核对 RED。** Run: `go test -count=1 -v -run '^TestLogxShutdown$/^timeout_then_retry$' .`。Expected: 失败在 `Dropped()` 增加 `1`，不是编译错误或环境错误。
- [x] 2.3 **接收与等待各自拥有状态。** `Logger` 只装配 `*admission`、等级、完成信号、文件写入者，保留现有嵌入的 `*Entry`；停止调用 `a.stop()`，等待只观察 `l.done`／`ctx.Done()`。`admission` 在短互斥区内完成非阻塞尝试、关闭队列和更新接收状态；满队列的等待使用可广播的空位信号、同一个 100ms 截止、调用上下文。消费后通知空位；停止时也唤醒等待者，先发生的关闭要让后续尝试被拒绝。stderr 写不持有接收锁。只复制成功入队需要的记录字节；超时回退直接在调用者仍持有原数据时写出。`asyncHandler` 引用 `*slog.LevelVar` 和 `func(context.Context, slog.Level, []byte) error`，不再引用完整 `Logger`。不把包级关闭变成第二处队列裁决。
- [x] 2.4 **补齐并发和过载用例。** `TestLogxAdmission` 用容量 `1`、手动到期信号、`observedContext` 与带屏障的 `io.Writer`：`INFO` 满则 `drops == 1 && stderr.Len() == 0`；`WARN` 腾空位后 `got == "queued" && drops == 0`，调用返回后修改原字节不影响队列；取消断言 `errors.Is(err, context.Canceled)` 且不回退；到期断言 `stderr.String() == "fallback\n"` 且只计一条；`stop_while_waiting` 断言队列只排出预填记录并结束；`blocked_fallback` 在 stderr 仍阻塞时确认 `stop` 已返回，再释放替身。`TestLogxShutdown/concurrent` 用两个等待者和关闭计数断言 `closeCalls == 1`。`TestLogxDefaultLifecycle` 验证重复／超时未完成时 `Init` 返回错误、候选目录不存在；完成收尾后可重新初始化，旧条目不迁移、独立实例不受影响。白盒测试改用 `newAdmission`，基准只替换为新接收／消费接口，负载不变。
- [x] 2.5 **核对 GREEN 和兼容。** Run: `go test -count=1 -v -run 'Test(LogxAdmission|LogxShutdown|LogxDefaultLifecycle|DefaultLifecycle|DefaultConcurrentShutdown|LoggerConcurrentWriteAndIdempotentShutdown|QueueOverflowCancellationAndClosed|PersistentWriteFailureIsBoundedAndRecovers)$' .`。Expected: 上述子用例实际命中、关闭超时丢弃差为 `0`，所有选中用例通过。步骤 2.2 的上下文检查原样保留。
- [x] 2.6 **提交。** 仅暂存本任务 `Files` 中实际改动，`git commit -m '分离 logx 入队裁决与关闭等待'`。

## 3. 让单个写入者持有缓冲、重试和摘要

### Task 3: 让单个写入者持有缓冲、重试和摘要

**Files:** 修改 `examples/logx/sink.go`、`examples/logx/logger.go`、`examples/logx/regression_test.go`、`examples/logx/failure_test.go`、`examples/logx/remaining_paths_test.go`。

**Interfaces:** 消费 Task 2 的 `records()`、`signalSpace()`、`takePending()`、`restorePending(uint64)`；产出 `(*logSink).run(a *admission, done chan<- struct{})`、`(*logSink).tick(a *admission)`、`(*logSink).reportPendingDrops(a *admission)`。保留现有 `write(record)`、`flush()`、`close()`、`err() error` 为私有操作。注入 `logSink.now func() time.Time` 和 `logSink.writeFile func([]byte) (int, error)`；构造函数默认连接 `time.Now` 和活动文件的 `Write` 方法值。

- [x] 3.1 **先加窄观测点和回归。** 在不更改旧刷写规则的前提下引入可控时间、写函数及可单步调用的 `tick`。`TestLogxWriterRecovery/tick_during_backoff`：从固定时刻写 `"abc"`，第一写 `(1, injected)`；同一时刻运行一次定时处理，断言 `attempts == 1`、`s.buffer.String() == "bc"`；推进恰好 `FlushInterval` 后重试，断言 `got == "abc"`、缓冲空且 `s.err() == nil`。`zero_progress` 注入 `(0, nil)`，断言 `errors.Is(s.err(), io.ErrShortWrite)`、一次尝试、原数据保留。关闭持续失败断言 `errors.Is(s.err(), injected)` 且未报告成功。复用 4 MiB 满量、超量与摘要在恢复后出现且只计一次的断言。
- [x] 3.2 **核对 RED。** Run: `go test -count=1 -v -run '^TestLogxWriterRecovery$/^tick_during_backoff$' .`。Expected: 旧定时路径绕过退避导致 `attempts == 2`；若旧代码已证明满足某条边界，记录为通过的特征，不把通过伪装成 RED。
- [x] 3.3 **集中编排。** 后台消费者迁入 `logSink.run`：取队列后通知空位；事件、普通定时和关闭均由同一后台写入者处理。普通刷写和摘要检查遵循同一退避截止；这是落实规格已要求的退避承诺，修补旧定时路径的绕过，不新增重试策略或改变间隔。最终关闭仍按现有有限刷写路径，不等待未来重试。`flush` 只消费 `n` 个确认字节，`n == 0 && err == nil` 当作短写错误处理。诊断保留已存在的错误分类与 `WriteFailures()`；真实队列丢弃与写入端拒绝分开统计，摘要无法写入时保留待报告数，不把摘要计作业务丢弃。
- [x] 3.4 **核对 GREEN。** Run: `go test -count=1 -v -run 'Test(LogxWriterRecovery|LogxShutdown|SinkRecoversWithoutLosingPendingBytes|PersistentWriteFailureIsBoundedAndRecovers|OversizedRecordDoesNotExceedBufferLimit|HandlerAndConsoleErrors|DroppedFormatLevelsAndTextValues)$' .`。Expected: 全部选中用例通过；部分写入没有重复前缀，控制台失败不阻止文件写入，关闭持续失败可见。
- [x] 3.5 **提交。** 仅暂存本任务 `Files` 中实际改动，`git commit -m '归拢 logx 后台缓冲与重试状态'`。

## 4. 让文件组件持有轮转与保留规则

### Task 4: 让文件组件持有轮转与保留规则

**Files:** 新增 `examples/logx/rolling_file.go`，从 `examples/logx/sink.go` 移出轮转、`periodKey` 及旧 `compressFile`（Task 5 再迁入 `archive.go`）；改 `examples/logx/logger.go`、`examples/logx/failure_test.go`、`examples/logx/remaining_paths_test.go`、`examples/logx/regression_test.go`、`examples/logx/logger_test.go` 的构造或检查调用点。

**Interfaces:** 消费 Task 3 的 `logSink.now`、`flush()`；产出 `newRollingFile(cfg Config, now time.Time) (*rollingFile, error)`、`(*rollingFile).rotateStale(now time.Time) error`、`(*rollingFile).needsRotation(now time.Time, pendingBytes int64) bool`、`(*rollingFile).rotate(now time.Time) error`、`(*rollingFile).cleanup(now time.Time) error`；保留 `nextArchive(period string) (string, error)`、`Write([]byte) (int, error)` 和 `Close() error`。Task 5 使用这些签名。

- [x] 4.1 **写边界断言。** `TestLogxRotationBoundaries`：用固定本地时区、大小 `1 MiB`，比较 `(1<<20)-1`、`1<<20`、`(1<<20)+1` 的触发结果，期望为 `false`、`true`、`true`；固定跨小时、跨日及 12 月 31 日至 1 月 1 日，断言旧周期名、已占用的普通及 `.gz` 文件内容不变、现有字节和后续活动字节各归其位。`empty_period` 断言跨周期无空归档、下一次非空归档归属新周期。`TestLogxRetentionBoundaries` 用固定切点测试 `MaxAgeDays=1` 的早于／等于／晚于时间，和 `MaxBackups=2` 的 1／2／3 个归档；`0` 关闭相应阈值，`unrelated.log` 仍存在。不把恰好等于年龄切点算过期。
- [x] 4.2 **用现有入口跑可表达的基线。** Run: `go test -count=1 -v -run 'Test(SinkPeriodAndSizeRotation|StaleLogIsRotatedOnStartup|RollingFileUsesReadableDateAndIndexName|DefaultsAndCleanupIgnoreUnrelatedFiles)$' .`。Expected: 命中并通过；这些兼容断言不应强求 RED。给已有用例固定数据时保持它们仍能对旧入口编译；基于新签名的细分场景在 步骤 4.3 后用同一组实际文件断言比对。
- [x] 4.3 **迁移单一裁决。** `rollingFile` 仅记活动文件归属周期；已存在的非空文件从修改时间取旧周期，空文件以本次观测时间开始。`rotateStale` 只负责启动非空旧文件，不引入启动大小轮转。后台取一个 `now`，用 `needsRotation(now, pending)` 决定是否先刷写；成功清空后以同一 `now` 重查并执行，`cleanup(now)` 沿用年龄优先、数量其次的规则。发生错误进入原诊断路径，不引入主动截断或重写活动数据的失败恢复。`newLogSink` 调文件组件裁决旧文件，不再存 `period`／`rollInterval`；所有白盒调用改为传固定观测时间，而非手改后台周期。
- [x] 4.4 **验证轮转与保留。** Run: `go test -count=1 -v -run 'Test(LogxRotationBoundaries|LogxRetentionBoundaries|SinkPeriodAndSizeRotation|StaleLogIsRotatedOnStartup|RollingFileUsesReadableDateAndIndexName|DefaultsAndCleanupIgnoreUnrelatedFiles|SinkRecordsRotationAndCleanupErrors)$' .`。Expected: 命中并通过；与 gzip 句柄和系统特权有关的旧用例留给 Task 5 原场景修复，不当成跳过后通过。
- [x] 4.5 **提交。** 仅暂存本任务 `Files` 中实际改动，`git commit -m '收口 logx 文件轮转和保留裁决'`。

## 5. 修复 Windows gzip 生命周期并改造故障用例

### Task 5: 修复 Windows gzip 生命周期并改造故障用例

**Files:** 新增 `examples/logx/archive.go`，修改 `examples/logx/rolling_file.go`、`examples/logx/failure_test.go`、`examples/logx/remaining_paths_test.go`。

**Interfaces:** 消费 Task 4 的 `rotate(time.Time) error`、`rotateStale(time.Time) error`、`nextArchive(string) (string, error)`；产出 `compressFile(path string, ops gzipOps) error`。私有 `archiveTemp` 由 `io.WriteCloser` 与 `Name() string` 组成；`gzipOps` 只包含 `open func(string) (io.ReadCloser, error)`、`createTemp func(string, string) (archiveTemp, error)`、`rename func(string, string) error`、`remove func(string) error`。归档位探测与轮转重命名用 `rollingFile.statArchive func(string) (os.FileInfo, error)` 和 `rollingFile.renameArchive func(string, string) error`；压缩仍由 `rollingFile.compressArchive func(string) error` 调默认 `compressFile`。这些都是同包测试缝，不导出。

- [x] 5.1 **强化正常归档回归。** 保留 `TestRotationCompressionCleanupAndFailureRecovery` 的正常 gzip 路径：普通文件写 `"original\n"` 后轮转，检查可解压字节等于输入、`errors.Is(statErr, os.ErrNotExist)` 证明原件已删、随后活动文件可写且内容正确。保留原有清理及恢复断言，逻辑独立时可放入相应既有测试。
- [x] 5.2 **核对 Windows RED。** 在 Windows 普通用户、本地临时目录运行 `go test -count=1 -v -run '^TestRotationCompressionCleanupAndFailureRecovery$' .`。Expected: 旧压缩代码在输入仍打开时删除原件失败；保存原始命令和输出。Linux 若通过，不是 Windows RED 的替代。
- [x] 5.3 **实现完成顺序。** 创建同目录、不会被归档清理匹配的临时文件；复制 gzip，依次完成 gzip 流并关闭输出、输入。任一步失败返回错误并尽力清临时文件，不能删除原件。仅成功关闭后才发布至已选中的 `.gz` 路径；发布成功才删原件，删原件失败时保留可解压的 `.gz` 并报错。轮转失败恢复活动路径用非截断打开；失败前已有效的归档不变。不承诺跨进程原子竞争。
- [x] 5.4 **替换与系统特权绑定的故障构造。** `TestLogxArchiveFailure` 表驱动注入创建、复制、gzip／文件关闭、发布和删原件错误，操作记录断言 `closeInput < publish < removeOriginal`；发布前失败时 `removeOriginalCalls == 0`、原始字节仍可读、不显示不完整的正式 `.gz`。`remove_original` 注入删除失败，断言 `errors.Is(err, injected)` 且两个归档都可读。`TestRotationFailurePathsRecover` 的删除活动文件改为重命名注入 `os.ErrNotExist`，符号链接压缩故障改为压缩操作注入。`TestEmptyRotationArchiveCollisionsAndDirectoryErrors` 用探测错误替代符号链接环；`TestStaleLogRotationFailureRejectsNewLogger` 用压缩缝或探测缝注入启动错误验证 `newLogSink` 返回启动错误，并沿 `New` 的现有清理路径关闭资源。保留 `TestArchiveNamespaceExhaustion` 的 `10000` 次边界和错误分类。
- [x] 5.5 **核对两平台 GREEN。** Windows 与 Linux 都运行 `go test -count=1 -v -run 'Test(LogxArchiveFailure|RotationCompressionCleanupAndFailureRecovery|RotationFailurePathsRecover|EmptyRotationArchiveCollisionsAndDirectoryErrors|StaleLogRotationFailureRejectsNewLogger|ArchiveNamespaceExhaustion|CompressionFailureDoesNotLeavePartialArchive)$' .`。Expected: 所有选中用例命中并通过，正常路径没有系统特权依赖。平台缺失则依验收规则登记未验证，不把另一平台或替身结果当作通过。
- [x] 5.6 **提交。** 仅暂存本任务 `Files` 中实际改动，`git commit -m '修复 logx gzip 归档句柄顺序'`。

## 6. 跨平台验收与证据登记

### Task 6: 跨平台验收与证据登记

**Files:** 更新 `openspec/changes/refactor-logx/tasks.md` 的证据与状态；不另建第二份契约矩阵，不在验收任务里补实现。

**Interfaces:** 消费 Task 1–5 的定向测试及记录、Task 1 的基准口径和现有契约验证清单；产出可审计的实测证据及准确的最终验收状态。

- [x] 6.1 **运行两平台单测。** Run: Windows 和 Linux 各执行 `go test -count=1 -v .`。Expected: 所有必测场景实际命中，失败 `0`；单列 Task 5 的 Windows 正常 gzip 前后证据。
- [x] 6.2 **运行并发验证。** Run: 启用 CGO 的 Linux amd64 执行 `go test -race -count=1 .`，再执行 `go test -race -count=10 -v -run 'Test(LogxAdmission|LogxShutdown|LogxDefaultLifecycle|LoggerConcurrentWriteAndIdempotentShutdown|DefaultConcurrentShutdown)' .`。Expected: 对应用例均命中、无数据竞态、无间歇失败；核对无误计、挂起、重复关闭和非法发送。
- [x] 6.3 **测量与基线同口径的结果。** Run: `go test -run '^$' -bench '^BenchmarkLogxConcurrentAdmission$' -benchmem -count=5 .`。Expected: 5 个有效样本，能解释与 Task 1 的采用指标、环境和丢弃比例差异；不把性能无阈值解释为无需记录。
- [x] 6.4 **核对规划和分支差异。** Run: 从仓库根运行 `openspec validate refactor-logx --strict`、`git diff --check`，再按实际分支基点运行 `git diff --check <base>...HEAD` 和 `git diff --stat <base>...HEAD`。Expected: 校验通过，生产代码只在 `examples/logx/`，无意外文件；核对四份规则。规划校验不等于代码验收。
- [x] 6.5 **按验收规范登记证据。** 在本文件将 18 个规格场景与跨契约证据逐项对应，登记实际环境、命令、结果、失败见证和补测条件。Expected: 未命中或环境缺失如实标为「未验证」；不在本步骤替代前序测试，不因局部通过勾选最终验收。
- [x] 6.6 **核对最终验收并提交记录。** 按下方证据报告核对全部必测项，仅整体结论为「通过」时完成并提交本验收步骤。Expected: 现有校验、平台证据与报告结论一致；失败、未验证或「有条件通过」时保持未勾选。通过后运行 `git add -- openspec/changes/refactor-logx/tasks.md` 与 `git commit -m '记录 logx 重构验收证据'`；若其他 OpenSpec 制品尚未入库，只按已确认的 Git 范围处理，避免提交孤立任务清单，不擅自合并或推送。

## 契约验证清单

命令均从 `examples/logx/` 执行；该示例无独立 `go.mod`，统一设 `GO111MODULE=off`。下表「执行环境」列为实测登记，分支 `refactor-logx-resume`，提交 `66c8098..5ed7c9f`。

- **U（进程内单元）**：Windows 与 Linux 全包 `go test -count=1 -v .`；时间、阻塞、压缩与文件故障用窄替身控制，正常归档用真实本地临时文件。
- **W（本地文件适配器单测）**：Windows 非管理员普通用户与 Ubuntu 普通用户，在 `t.TempDir()` 使用真实本地文件，不启动外部组件。
- **R（并发检测）**：Ubuntu Go 1.26.8 linux/amd64，`CGO_ENABLED=1`；全包 `go test -race -count=1 .`，并发用例 `go test -race -count=10`。
- **B（基准）**：同机 Windows amd64，`GOMAXPROCS=8`，`-benchmem -count=5`；只作观测比较，不设性能门槛。

| 契约 | 场景 | 预期结果 | 禁止的副作用 | 用例 | 执行环境 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 日志配置与输出兼容 | 配置默认值与有效输出 | 默认配置保持；文本和 JSON 的字段、分组、调用方位置符合预期 | 不改变公开声明、默认值、字段结构或绑定条目 | `TestLogxConfigDefaults`、`TestHumanRuntimeLogFormat`、`TestWithAttrsKeepsOriginalGroupScope`、`TestDefaultLifecycle` | U：两平台全包通过 |
| 日志配置与输出兼容 | 拒绝非法配置 | 对非法级别、格式、周期分别返回错误 | 不创建目录、活动文件或后台任务 | `TestLoggerRejectsInvalidConfiguration`（三子用例，断言目标目录不存在） | U：两平台全包通过 |
| 日志配置与输出兼容 | 运行期间调整级别 | 原实例及原条目按新阈值过滤 | 阈值以下不写出、不计丢弃 | `TestLoggerWritesStructuredRecordsAndChangesLevel`（`warn` 阈值两侧、非法级别不替换阈值、`Dropped()==0`） | U：两平台全包通过 |
| 默认记录器与独立实例隔离 | 默认记录器切换和实例隔离 | 无默认实例时回退 stderr；独立实例仍可写入；可重新初始化 | 不更改 `slog.Default()`，不混写或迁移已绑定条目 | `TestDefaultLifecycle`、`TestInstancesDoNotReplaceGlobalLoggerOrEachOther`、`TestLogxDefaultLifecycle` | U、R：两平台通过；Linux `-race` 通过 |
| 默认记录器与独立实例隔离 | 拒绝重叠初始化 | 正在运行或关闭未完成时返回错误 | 不替换当前所有者或创建输出资源 | `TestInitRejectsDuringActiveShutdown`（排空受阻时立即拒绝、候选目录不存在）、`TestLogxDefaultLifecycle` | U、R：两平台通过，排空锁回归已先失败 |
| 队列过载按级别处理 | 队列满时立即丢弃低级别记录 | 立即丢弃且只计一次 | 不等待，不入队，不回退 stderr | `TestLogxAdmission/low` | U、R：两平台通过 |
| 队列过载按级别处理 | 高级别记录在等待中成功入队 | 有空位后入队，保留原记录字节 | 不计丢弃或写 stderr；不读取复用后的格式缓冲 | `TestLogxAdmission/space`（调用后改写原字节，队列内仍为原值） | U、R：两平台通过 |
| 队列过载按级别处理 | 高级别记录等待时调用取消 | 返回上下文错误，仅计一次丢弃 | 不入队或写 stderr | `TestLogxAdmission/cancel` | U、R：两平台通过 |
| 队列过载按级别处理 | 高级别记录等待到期时降级 | 尝试写 stderr，仅计一次丢弃 | 不入队或重复回退 | `TestLogxAdmission/expiry`、`TestLogxAdmissionExpiredWaitDoesNotTakeNewSpace` | U、R：两平台通过，后者修复前失败 |
| 关闭停止接收但不取消排空 | 正常关闭并重复等待 | 排空已接收记录，关闭资源一次，等待者得到结果 | 不接受边界之后的记录，不重复写或重复关闭 | `TestLogxShutdown/concurrent`、`TestLoggerConcurrentWriteAndIdempotentShutdown`、`TestLogxAdmission/stop_while_waiting` | U、R：两平台通过；Linux `-race` 及 10 次重复通过 |
| 关闭停止接收但不取消排空 | 等待超时但后台继续排空 | 首次返回上下文错误，解除阻塞后再次关闭能取得结果 | 不增加 `Dropped()`、不写虚假摘要、不取消后台 | `TestLogxShutdown/timeout_then_retry`、`TestLogxShutdown/concurrent`（修复前实测丢弃 0→1 失败） | U、R：两平台通过 |
| 文件写入失败时保留待写数据 | 部分写入失败后恢复 | 退避结束后从未写出的部分继续；恢复后清除活动写失败 | 不重复写已确认前缀，退避期间常规刷写不重复尝试 | `TestLogxWriterRecovery/tick_during_backoff`（修复前退避中 `attempts==2`）、`TestSinkRecoversWithoutLosingPendingBytes` | U：两平台通过 |
| 文件写入失败时保留待写数据 | 持续失败时拒绝超过缓冲上限的新记录 | 上限正好可用，超过时只计真实丢弃；恢复后汇总数量 | 不淘汰旧数据，不突破上限，不因摘要失败反复计数 | `TestPersistentWriteFailureIsBoundedAndRecovers`（4 MiB 满量、超量、摘要只出现一次）、`TestOversizedRecordDoesNotExceedBufferLimit` | U：两平台通过 |
| 文件写入失败时保留待写数据 | 关闭时仍无法恢复写入 | 返回最终写入错误，诊断可观察 | 不把未写数据报告为成功，不无限重试 | `TestLogxWriterRecovery/close_failure`、`TestLogxWriterRecovery/zero_progress` | U：两平台通过 |
| 文件轮转与归档保留兼容 | 跨周期或达到大小阈值时轮转 | 归档名取旧周期与可用序号，活动文件继续写入 | 不提前轮转，不覆盖普通／gzip 归档，不为空旧文件生成无用归档 | `TestLogxRotationBoundaries`（1 MiB 三点）、`TestLogxRotationAcrossPeriods`（小时、跨年、空文件跨小时与跨日）、`TestSinkPeriodAndSizeRotation`、`TestStaleLogIsRotatedOnStartup`、`TestEmptyRotationArchiveCollisionsAndDirectoryErrors` | U、W：两平台通过，使用真实临时文件 |
| 文件轮转与归档保留兼容 | 按年龄和数量清理归档 | 按现有比较口径清理超龄和最旧超量归档 | 不删无关文件或未到条件的归档；关闭阈值时不误删 | `TestLogxRetentionBoundaries`（年龄切点前／等于／后，数量 1／2／3，阈值 0，闰日文件名）、`TestDefaultsAndCleanupIgnoreUnrelatedFiles` | U、W：两平台通过 |
| gzip 归档不因打开句柄失败或丢失原始数据 | gzip 正常归档成功 | 归档可解压、字节一致、原件删除、活动文件仍可写 | 不在关闭输入或输出句柄前删除原件 | `TestRotationCompressionCleanupAndFailureRecovery`（Windows 旧实现与修复后均有实测）、`TestLogxGzipKeepsArchiveCreationMode` | W：Windows 非管理员修复前删除打开文件失败，修复后两平台通过；Linux `umask 022` 下归档权限与旧 `os.Create` 口径一致 |
| gzip 归档不因打开句柄失败或丢失原始数据 | gzip 写入或完成步骤失败 | 失败可见，原件可读；活动路径恢复或报告恢复失败 | 不发布未完成的归档、不删原件、不覆盖有效归档 | `TestLogxArchiveFailure`（创建／复制／gzip 关闭／输出关闭／输入关闭／发布／删原件七阶段）、`TestCompressionFailureDoesNotLeavePartialArchive`、`TestRotationFailurePathsRecover`、`TestStaleLogRotationFailureRejectsNewLogger`、`TestArchiveNamespaceExhaustion` | U：两平台通过，故障用进程内替身，`10000` 次归档边界保留 |
| 跨契约证据 | 正常路径与并发基线 | 两平台包测试、支持环境的竞态及重复运行均有实测；基准前后口径一致 | 不掩盖间歇失败，不将替身或基准用作真实文件语义的证据 | 全包测试、并发回归、`BenchmarkLogxConcurrentAdmission` | U、R、B：Windows 40 个顶级用例、Ubuntu 40 个；Linux 全包 `-race` 与 6 个并发用例 10 次重复通过；基准见报告 |

边界核对：数值覆盖队列容量（空／单／满）、4 MiB 缓冲上限与超量、1 MiB 大小阈值三点、`MaxBackups` 1／2／3、`MaxAgeDays` 切点前／等于／后、100 ms 等待上限、10000 次归档探测；字符串覆盖空默认值、非法级别／格式／周期、空消息与特殊字符值；集合覆盖空队列、单元素、满队列、重复关闭、普通与 `.gz` 同名冲突；时间覆盖小时、跨日、跨年、启动旧文件、退避与等待截止，闰日文件名沿用固定时区；状态覆盖初始→排空→完成、超时后重试与关闭后写入；并发覆盖 8×20、16×50 并发写与并发关闭；外部依赖覆盖部分写、零进度、压缩各阶段失败、目录错误；权限覆盖无特权 Windows 与 `umask 022` 的 Linux 归档可见性，符号链接特权构造已由注入替代。规模覆盖超量记录与 10000 归档。时区规则沿用本地时间；无租户、鉴权、分页或业务请求体契约，不适用。

## 验收证据报告

- **整体结论：** 通过
- **执行环境：** Windows 11 + Go 1.27.4 windows/amd64（非管理员）；WSL Ubuntu + Go 1.26.8 linux/amd64，`CGO_ENABLED=1`；CPU i7-14700F；基准 `GOMAXPROCS=8`。
- **执行命令与结果：**
  - `go test -count=1 -v ./examples/logx`（Windows）→ `ok`，40 个顶级用例全部通过，无失败、跳过或数据竞争警告
  - `GO111MODULE=off go test -count=1 -v .`（Ubuntu）→ `ok`，40 个顶级用例全部通过
  - `CGO_ENABLED=1 go test -race -count=1 .`（Ubuntu）→ `ok`
  - `CGO_ENABLED=1 go test -race -count=10 -run 'Test(LogxAdmission|LogxShutdown|LogxDefaultLifecycle|LoggerConcurrentWriteAndIdempotentShutdown|DefaultConcurrentShutdown|InitRejectsDuringActiveShutdown)' .` → `ok`，6 个并发用例各命中 10 次
  - `go test -run '^$' -bench '^BenchmarkLogxConcurrentAdmission$' -benchmem -count=5` → 5 个有效样本
  - `git diff --check`（工作树与 `31c31b8...HEAD`）、`openspec validate refactor-logx --strict` → 均通过
- **场景覆盖：** 正常与允许 6 / 拒绝与失败可观察 6 / 边界 2 / 失败恢复 4，共 18 个规格场景全部有用例。修复前失败并留证的回归：关闭等待超时误计丢弃（`Dropped()` 0→1）、退避期间定时路径重复写入（`attempts` 2≠1）、排空期间 `Init` 被阻塞、空位通知的无等待者加锁、等待到期后仍占用新空位、Unix 归档权限 `0600`≠`0644`、Windows gzip 删除打开的原件。
- **边界走查：** 测试规范第 3 章各类均已覆盖或写明不适用，见上节边界核对。
- **并发与基准：** 并发用例 6 个（队列过载、关闭等待、默认实例生命周期、并发写与幂等关闭、并发包级关闭、排空期重叠初始化），`-race` 全包通过且 10 次重复无间歇失败。同机同口径基准改前 72.77–82.91 ns/op、0.5846–0.7060 dropped/op，实际接纳 3.55–5.05 百万条/秒；改后 77.38–84.05 ns/op、0.5281–0.6360 dropped/op，实际接纳 4.61–6.05 百万条/秒。基准为内存饱和队列的观测值，无性能门槛，不代表磁盘吞吐或 `WARN` 尾延迟。
- **必测项明细：** 上述 18 项均为「通过」；无「未验证」与「不适用」项。
- **补测计划：** 无。
- **独立评审：** 全分支一次只读评审（独立上下文）提出 4 项 Important，全部修复并各配先失败后通过的用例；无 Critical。吞吐退化一项修复后按同口径复测已消除。
- **后续事项（非契约项，不影响结论）：**
  - 部分旧白盒用例在极端死锁回归时可能延迟到 Go 测试超时而非快速失败；属于夹具健壮性，另行收尾。
  - 共享 stderr 的故障诊断与回退同时阻塞时关闭仍需等候；现有同步诊断语义未变，未新增总时延承诺。
  - 跨进程写同一路径、崩溃恢复与 `fsync` 持久性明确不在本次承诺内。
