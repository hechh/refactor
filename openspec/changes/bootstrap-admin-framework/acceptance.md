### 验收证据报告

- **整体结论：** 未通过。当前代码和测试候选的竞态补测已通过，但项目路径检查失败，任务 4.6 保持未勾选。不沿用此前因竞态环境受限给出的「有条件通过」；本轮仅补验受影响项目，不将历史实测记为重新执行。
- **OpenSpec 状态：** `requirements-baseline`、`proposal`、`design`、`tasks` 均为 `done`；报告和可选 DDD 附件不计入规划状态。规划完成不等于验收通过。
- **K-15 规格策略：** 已补 [admin-http-framework 增量](specs/admin-http-framework/spec.md) 并取消 `skip_specs`。规格同步随后续归档执行，不把增量存在视为目录已迁移。
- **候选版本：** 竞态补测的代码和测试与 `b9b2f258f79a4096aeed26b7594ffbc1d1b19822` 一致，工作树另有规则和 OpenSpec 文书修订。历史实测见各条记录；测试/基准修正 commit 为 `cbcdd4c`，reviewer 复核快照已登记关键文件摘要。
- **执行环境：** Windows，Go 1.27.4 windows/amd64，PowerShell 5.1，Intel Core i7-14700F，GOMAXPROCS=28；工作目录：`E:\project\src\platform-gm`（`git rev-parse --show-toplevel`）；原报告中的 `D:\project\src\platform-admin` 为迁移前路径，已失效。进程内存储，无 MySQL/Redis、无真实外部服务。
- **执行命令与结果：**
  - `gofmt -l` 本次改动的 5 个测试/基准文件 → 空（全仓 `gofmt -l` 仍受既有 CRLF 检出影响，见 §「非契约/工程发现」）
  - `go vet ./framework/middleware ./framework/lifecycle ./internal/auth ./internal/auth/test` → 退出码 0
  - `go build ./...` → 退出码 0
  - `go test -count=1 ./...` → 退出码 0；有测试的包全部 `pass`
  - `go test -count=10 ./framework/middleware ./framework/lifecycle ./internal/auth ./internal/auth/test` → 退出码 0
  - 2026-12-11 在 WSL Ubuntu（Linux/amd64，Go 1.27.4，GCC 15.2.0）执行 `CGO_ENABLED=1 go test -mod=readonly -race -count=1 ./...` → **退出码 0**，所有含测试的包通过，包括认证流程、并发刷新、限流、生命周期、HTTP 传输和 SQLite 测试。此前 Windows 环境缺少 gcc 的失败为环境限制，不再是本候选的竞态证据缺口。
  - 基准：`go test -run '^$' -bench . -benchmem -benchtime=1s ./framework/middleware ./framework/lifecycle ./internal/auth` → 退出码 0，结果见「并发与基准」。
  - 本轮规则检查：`assets/scripts/check-ddd-annex.ps1` 通过；`assets/scripts/check-workflow-paths.ps1` 退出码 1，报 `Path contract marker not found in .agents/rules.`；同时确认项目规范声明的 Protobuf 源和生成目录尚未落地。
  - `openspec schema validate openspec-ddd-enterprise`、`openspec validate bootstrap-admin-framework --strict` → 通过。
  - 端到端、生成脚本、跨源预检、依赖核查均为此前候选 `abbeed0` 的实测证据，未在本轮重复执行。
- **场景与契约覆盖：** AC-01..AC-20 全部核对，均有对应的已执行自动化用例或实测探针；正常流、拒绝流、边界值与失败恢复均覆盖。`BR-01..BR-16` 通过 AC 追溯矩阵覆盖，无跳过或过滤未执行的用例。
- **边界走查（《测试规范》第 3 章）：**
  - 数值：请求体上限（32B 小配置与 1 MiB 硬上限）、限流容量/窗口、access/idle/absolute TTL、时间窗 `-5m`/`+30s` 边界 → 已覆盖。
  - 字符串：用户名 3–32 与非法字符、密码 8–72、显示名控制字符、畸形 Cookie/JWT/Origin → 已覆盖。
  - 集合：空 body、重复 `Authorization`/Cookie、空/多值签名头、Rsp 字段缺失 → 已覆盖。
  - 时间：空闲 30 分钟恰好过期、绝对 8 小时恰好过期、JWT 过期、窗口两端与两端外 1ms → 已覆盖。
  - 状态：会话 Active→登出/重放终止、refresh Current→Rotated→Reused、终态不可复活 → 已覆盖。
  - 并发：限流桶并发扣减、同一 refresh token 并发刷新、SQLite 并发写、生命周期启停信号 → 已覆盖；受影响包 `-count=10` 的既有记录通过，全量 `-race` 本轮补测通过。
  - 外部依赖：存储适配器不可用/未知错误、监听失败、关闭超时、在途请求排空 → 已覆盖（进程内替身，不连接真实外部环境）。
  - 权限：匿名、仅 Cookie、显式 Bearer、错误 Origin/自定义头、跨源预检 → 已覆盖。
  - 规模：1 MiB 请求体、4096 字节 token 上限；分页/批量接口不适用（第一版无分页/批量 API）。
- **并发与基准：** 并发相关测试 5 组（限流桶并发、refresh 并发、transport 在途/关闭、lifecycle 信号、SQLite 并发写）；保留受影响包 `-count=10` 的通过记录；补测的全量 `-race` 通过。
- **基准（2026-12-11，Go 1.27.4 windows/amd64，Intel i7-14700F，GOMAXPROCS=28，`Admit` batch=1000）：**
  - `BenchmarkLimiter_AllowParallel-28`：27,373,448 次，44.76 ns/op，0 B/op，0 allocs/op。
  - `BenchmarkManager_StartStop-28`：385,086 次，2,990 ns/op，1,848 B/op，31 allocs/op。
  - `BenchmarkMemoryStore_Admit-28`：313,525 次，3,815 ns/op，270 B/op，1 alloc/op；`1000x`/`2000x`/`100000x` 分别为 3,839/3,773/3,833 ns/op。
  - `BenchmarkMemoryStore_ResolveSession-28`：5,358,596 次，225.3 ns/op，192 B/op，5 allocs/op。
  - 说明：`Admit` 基线含每 1000 次重建与有界 sweep，是本机观测值，不外推为部署性能。

**必测项明细（关联 AC-xx / BR-xx）：**

1. `[AC-01 / BR-01、BR-16]` 模块注册、Seal 与模块隔离（集成/单元）：**通过**。`Test_New_ModuleIsolationAndAnonymousRejection`、`Test_New_RejectsDuplicateModuleRoute`、`Test_New_RejectsFailingModule`、`Test_Registrar_RegistersAndDispatches`、`Test_Registrar_RawRouteOnlyPublic`、`Test_Module_RegistersFiveRoutes`；A 的中间件只在 A 执行，B 匿名被 1301 拒绝且模块中间件不执行。
2. `[AC-02 / BR-02]` 统一绑定与响应信封（单元/集成）：**通过**。`Test_Bind_ParsesProtoJSON`、`Test_Bind_EmptyBodyEqualsEmptyMessage`、`Test_Bind_RejectsInvalidPayloads`、`Test_Bind_GetDoesNotReadBody`、`Test_Bind_RunsBeforeModuleMiddleware`、`Test_Endpoint_MapsKnownBusinessError`、`Test_Endpoint_MapsUnknownError`、`Test_Endpoint_SerializationFailureFallsBackToSharedError`；成功体显式含 `code=0/msg=OK`，未知字段/类型/超限/Content-Type 拒绝且不调用处理函数。
3. `[AC-03 / BR-15、BR-02]` `pbtool` 生成 IRsp（单元/生成）：**通过**。`Test_Generate_WritesSetErrorRsp`、`Test_Generate_RejectsInvalidRsp`、`Test_Generate_IsDeterministic`、`Test_Generate_SkipsFilesWithoutRsp`、`Test_Generate_SkipsGeneratedAndAuxiliaryFiles`；生成脚本重复运行字节一致，`pb/` 无手写代码。
4. `[AC-04 / BR-03]` 三档 profile 与准入闸门（单元）：**通过**。`Test_ProtectedChain_AllowsFullyValidRequest`、`Test_ProtectedChain_RejectsAtEachStage`、`Test_SessionOnlyChain_*`、`Test_PublicChain_HasNoSecurityStage`、`Test_Gate_RejectsMissingAdmission`、`Test_Gate_AllowsAdmittedRequest`；闸门缺失 1801 且处理函数不执行；模块 API 无删除/重排公共链入口。
5. `[AC-05 / BR-04]` Bearer JWT 校验（单元）：**通过**。`Test_JWT_IssueAndVerify`、`Test_JWT_RejectsExpiredToken`、`Test_JWT_RejectsTamperedToken`、`Test_JWT_RejectsWrongKeyAndClaims`、`Test_JWT_RejectsNonHS256Algorithm`、`Test_JWT_RejectsOversizedToken`、`Test_BearerToken_RejectsMissingOrInvalid`，以及链上缺 Bearer/过期用例。
6. `[AC-06 / BR-05]` Cookie 会话与上下线（单元/集成）：**通过**。`Test_MemoryStore_ResolveSession`、`Test_MemoryStore_ResolveSessionRejectsMissingUser`、`Test_MemoryStore_TouchSession`、`Test_MemoryStore_RestartInvalidatesCredentials`、`Test_Session_IdleExpiry`、`Test_Service_RefreshAndLogout`；会话无效/过期清 Cookie、仅业务成功推进空闲、存储不可用 503。
7. `[AC-07 / BR-06]` 双令牌刷新与 F5 恢复（单元/集成）：**通过**。`Test_MemoryStore_RotateRefreshToken`、`Test_Service_RefreshAndLogout`、`Test_Refresh_ReplayRevokesSession`、`Test_Refresh_ConcurrentSingleSuccess`、`Test_Flow_RegisterLoginMeRefreshLogout`；同一 refresh 最多成功一次，重放 1404 并撤销会话，刷新不延长 idle/absolute。
8. `[AC-08 / BR-07]` 请求签名防篡改（单元/集成）：**通过**。`Test_CanonicalString_FixedEightLines`、`Test_VerifySignature_DetectsTampering`、`Test_SignatureHeaders_ValidatesFormats`、`Test_ValidateTarget_RejectsAmbiguousTargets`、`Test_ProtectedChain_RejectsTamperedBodyWithoutAdmission`、`Test_Protected_TamperedTargetRejected`；验签失败不占 nonce，body 只读一次并复用。
9. `[AC-09 / BR-08]` 时间戳 + nonce 防重放（单元）：**通过**。`Test_MemoryStore_Admit`（窗口两端/两端外 1ms、同 nonce 重放、access 到期、撤销竞态、存储不可用）；窗口两端包含、越窗不占 nonce、重放 409。
10. `[AC-10 / BR-09]` CSRF 与 Cookie 端点防护（集成/实测）：**通过**。`Test_Protected_RequiresExplicitBearer`、`Test_Refresh_RequiresOriginAndCSRF`、`Test_SessionOnlyChain_RejectsCSRFAndSession`；跨源预检测试响应无 CORS 许可，拒绝时不签发凭证。
11. `[AC-11 / BR-10]` 注册与登录（单元/集成）：**通过**。`Test_Service_Register`、`Test_Service_RegisterRejectsInvalidInput`、`Test_Service_Login`、`Test_Service_LoginRejectsInvalidCredentials`、`Test_Module_RegisterAndLogin`、`Test_Module_RegisterRejectsWeakPassword`、`Test_Module_LoginRejectsInvalidCredentials`；未知用户与错密码统一 1101、失败不建会话、响应不含 refresh token。
12. `[AC-12 / BR-11]` 登录/注册限流（单元/集成）：**通过**。`Test_Limiter_AllowsCapacityThenRejectsAndRefills`、`Test_Limiter_ConcurrentDeductionIsAtomic`、`Test_RateLimit_Returns429WithRetryAfter`、`Test_RateLimit_KeysAreIndependent`、`Test_Service_LoginRateLimitPerUsername`、`Test_Module_LoginRateLimitPerIP`、`Test_New_PerUsernameRateLimitReturns429`、`Test_Login_RateLimitedPerIP`；不同桶键隔离由限流器单测覆盖，未用双源地址做外部实测。
13. `[AC-13 / BR-12]` 组件生命周期与 HTTP 传输（单元）：**通过**。`Test_Manager_StartsInOrderAndStopsInReverse`、`Test_Manager_RollsBackOnStartFailure`、`Test_Manager_ContinuesWhenStopFails`、`Test_Manager_StopsRemainingComponentsAfterTimeout`、`Test_Manager_FatalTriggersReverseShutdown`、`Test_Server_StartFailsOnInvalidAddress`、`Test_Server_StopDrainsInFlightRequest`、`Test_Server_StopTimeoutForcesClose`；HTTP 服务器作为最后注册组件由组合根保证，第一版无其他托管资源。
14. `[AC-14 / BR-13]` 错误模型与可观测性（单元/集成）：**通过**。`Test_RequestID_InjectsHeaderAndContext`、`Test_RequestID_GenerationFailureReturns503`、`Test_Trace_*`、`Test_AccessLog_RecordsStructuredFieldsWithoutSensitiveData`、`Test_Recover_PanicReturnsGeneric500AndLogsStack`、`Test_Recover_AfterResponseWrittenOnlyAborts`、`Test_Endpoint_MapsUnknownError`、`Test_MapError_MapsMechanismAndInternalCodes`；响应头 `X-Request-ID`/`no-store`、未知错误 1803、日志无 body/query/凭证。
15. `[AC-15 / BR-14]` 存储契约与进程内实现（单元/静态）：**通过**。`Test_MemoryStore_UserUniqueness`、`Test_MemoryStore_ResolveSession`、`Test_MemoryStore_Admit`、`Test_MemoryStore_RotateRefreshToken`、`Test_MemoryStore_RestartInvalidatesCredentials`、`Test_NewService_RequiresStores`；重启清空、缺依赖启动失败、运行时不导入 MySQL/Redis、无迁移。
16. `[AC-16 / BR-05、BR-06]` 令牌与会话时限边界（单元/集成）：**通过**。`Test_MemoryStore_ResolveSession`（idle/absolute 恰好相等过期）、`Test_MemoryStore_Admit`（access 恰好到期）、`Test_MemoryStore_RotateRefreshToken`（refresh 自然到期）、`Test_JWT_RejectsExpiredToken`、`Test_Session_IdleExpiry`。
17. `[AC-17 / BR-05、BR-06、BR-10、BR-11]` 端到端脚本（实测）：**通过**。`assets/scripts/e2e-auth.ps1` 按注册→登录→`/me`→refresh→`/me`→logout 执行并输出逐步证据，登出后 `/me` 401/1201；失败非零退出。
18. `[AC-18 / BR-01、BR-03]` 启动封存与依赖缺失（单元/集成）：**通过**。`Test_Registrar_SealDetectsUnregisteredRoute`（错误含可定位路由）、`Test_Registrar_RejectsDuplicateRoute`、`Test_Registrar_RejectsInvalidDeclaration`、`Test_Registrar_RejectsInvalidRspContract`、`Test_Registrar_RejectsRegisterAfterSeal`、`Test_New_RejectsDuplicateModuleRoute`、`Test_New_RejectsFailingModule`；失败不置 `sealed`，修复后按进程重启等价路径由 `Test_New_AssemblesAuthRoutes` 覆盖；同实例移除 gin 已注册路由不可行。
19. `[AC-19 / BR-05]` 会话对应用户缺失（单元/组合证据）：**通过**。`Test_MemoryStore_ResolveSessionRejectsMissingUser` 证明用户缺失→`SESSION_INVALID`；`Test_ProtectedChain_RejectsAtEachStage/会话无效` 证明该错误→401 且清 Cookie；`Test_Service_Me` 覆盖服务层映射。未单独构造“删除用户后 HTTP 请求”的单条黑盒用例，证据为真实 store 与真实链的组合。
20. `[AC-20 / BR-06、BR-10]` 登录/刷新响应丢失与并发（集成）：**通过**。`Test_Flow_RegisterLoginMeRefreshLogout`（登录后 refresh 恢复 access/HMAC）、`Test_Refresh_ReplayRevokesSession`、`Test_Refresh_ConcurrentSingleSuccess`、`Test_Service_RefreshAndLogout`；登录 body 丢失未直接模拟，服务端状态与 refresh 恢复路径已覆盖，并发刷新仅 1 次成功且不延长 absolute。

- **剩余复验：** 路径检查失败，不属于竞态环境限制。路径检查器适配现行路径表、仓库完成实际迁移后，重跑仓库路径检查并核对迁移影响的生成、构建、用例和规范证据，再评定任务 4.6 和整体验收。

**非契约/工程发现（不影响 AC 判定）：**

- `go mod tidy -diff` 退出码 1：`golang.org/x/crypto v0.48.0` 被 import 为直接依赖但 go.mod 仍标 `// indirect`；建议执行 `go mod tidy` 并复核 go.sum（当前 `go build/vet/test` 不受影响）。
- 仓库 `core.autocrlf=true` 会在新检出时把 Go 文件转为 CRLF，可能导致 `gofmt -l` 再次报错；建议增加 `.gitattributes`（如 `*.go text eol=lf`）或在 CI 设置 `core.autocrlf=false`。

**独立复核与规范例外：**

- **独立复核：** reviewer（非实现者，2026-12-11）复核了当前 5 个测试/基准文件与 `代码规范` 澄清；执行 `gofmt -l`（改动文件）、`go vet`、`go test -count=1`、基准测试，均通过；结论：**通过**（M1/M2 解除，规则澄清可接受，`Component` 处理正确）。复核期间未修改文件。
- **表驱动测试 >50 行：** reviewer AST 口径实测 8 个；按《代码规范》§8.1 新增澄清，表驱动测试可超过 50 行且不得拆散同一场景，不登记例外。原验收写的“17 个”来自已删除的历史台账/不同口径，已更正。
- **非表驱动测试 >50 行（软偏差）：** `Test_MemoryStore_Admit`（82）、`Test_MemoryStore_RotateRefreshToken`（71）、`Test_MemoryStore_SweepExpiredRecords`（57）、`Test_Flow_RegisterLoginMeRefreshLogout`（53）、`Test_Server_StopDrainsInFlightRequest`（52）。按 §8.1“尽量”目标保留；影响限于测试可读性/维护性；复核人 reviewer；若新增逻辑分支则拆分。
- **`Component` 接口名：** 适用《代码规范》§2“既有契约固定名称”例外；原因：01 §5.1.1 已冻结 `Name/Start/Stop` 公共契约；影响：仅该接口与 `I` 前缀约定不一致；批准人：项目负责人（本次修复授权）；复核条件：01 契约解冻或重命名时重评。
- **`signedRequest`：** 已从 6 参改为 4 参（`signedRequestOptions`）；9 处超长内联字面量已拆行；不再属于例外。
- **代码规范变更：** §8.1/§11 澄清表驱动测试的 50 行目标；理由：reviewer 确认原文“尽量”为软目标，新增“不得为凑行数拆散同一场景”；影响仅限表驱动测试；复核人 reviewer；相关 `gofmt`/`go vet`/`go test` 已通过并登记于本文件。
