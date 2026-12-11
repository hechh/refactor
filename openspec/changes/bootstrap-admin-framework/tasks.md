# 可执行任务清单（Tasks）

> **Superpowers 批量收敛修复铁律**：编码与调试期间发现多个问题必须集中收集、按依赖拓扑顺序一次性修改收敛；严禁每改一个问题就触发一次正式验收或重复生成《验收证据报告》。

> 本任务清单用于 `IMPLEMENTATION`；完整命令、断言与复核结论见 `acceptance.md`。任务块中原有的竞态与独立复核记录按其候选和范围保留。当前代码和测试候选的竞态补测已通过；4.6 的全量候选收敛检查仍有路径契约失败，不勾选。

## Phase 1: 契约、构建基线与配置

- [ ] **1.1 构建基线与模块路径**（关联：`BR-01`、`BR-15` / `AC-01`、`AC-03`）。目标：`go.mod`、`go.sum`、`.gitignore`；模块路径默认 `platform-admin`（Q-05 待确认）。
  1. **写前读规（`IMPLEMENTATION`）**：在 `git rev-parse --show-toplevel` 得到的实际根读取 `AGENTS.md`，按实施白名单本人读齐项目规范、代码规范；记录实际路径、任务基线和已有改动。读不到即停，不写文件。
  2. **实施与定向验证**：创建 `go.mod`，加入 Gin、protobuf、JWT v5、UUID、bcrypt 依赖；`.gitignore` 忽略 `/output/`；确认 `go build ./...` 在当前空实现下能执行（无源码时允许无包，但不留半成品）。默认模块路径按 Q-05，若仓库已有 `go.mod` 则沿用并记录差异。
  3. **写后检查**：用 `git status --short --untracked-files=all` 和相对基线的 diff 核对；运行 `go mod tidy`/`go build ./...`；检查没有业务代码、没有手改生成物；记录规范证据。
  - **交接**：目标阶段 `IMPLEMENTATION`；实际仓库根由 `git rev-parse --show-toplevel` 确定；入口 `AGENTS.md`；传递本任务块与 Q-05 假设。
  - 行为证据：go build ./... exit 0；go mod tidy 幂等。规范证据：module=platform-admin 与 01 §5.1.3 的 go_package 一致；.gitignore 忽略 /output/ 与 assets/local/config.yaml；无业务代码与生成物；pkg/ 内 6 处自引用 import 机械改为 platform-admin/。
  - 本轮实施：基线 `aaff6eb`，阶段 `IMPLEMENTATION`；在实际仓库根按入口加载项目、代码规范，因定向测试加载测试规范实施条款。模块断言缺模块失败 → `platform-admin`；依赖下载、只读模块构建、两条忽略路径均通过。`go mod tidy` 待源码使用完整依赖后执行。

- [ ] **1.2 Protobuf 接口、错误码与存储消息**（关联：`BR-02`、`BR-04`、`BR-05`、`BR-06`、`BR-10`、`BR-13`、`BR-14` / `AC-02`、`AC-05`、`AC-06`、`AC-07`、`AC-11`、`AC-14`、`AC-15`、`AC-19`、`AC-20`）。目标：`assets/proto/auth.proto`、`assets/proto/auth_error.proto`、`assets/proto/auth_storage.proto`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；额外核对 `01` §5.1.3/§5.1.4/§5.3.1 和项目 Protobuf 注释/字段编号规则。
  2. **实施与定向验证**：按 `01` 定义所有 Req/Rsp、`ErrorCode`（含 1804）、`UserModel`/`SessionModel`/`RefreshTokenModel`；`code=1/msg=2` 固定，业务字段从 3 开始；每个字段写简体中文 `//` 注释；不手写 `pb/`。用 `protoc` 生成 `pb/*.pb.go` 并 `go build ./...`；若本机缺少 protoc，停止并记录环境缺口，不伪造生成物。
  3. **写后检查**：核对字段编号/枚举值/JSON 语义/`reserved` 规则；`pb/` 只含生成物；`git status` 区分手写与生成；记录规范证据。
  - **交接**：传递 `01` §5.1/§5.3 契约、生成命令与预期。
  - 行为证据：protoc 生成 pb/auth.pb.go、auth_error.pb.go、auth_storage.pb.go，go build ./... exit 0。规范证据：code=1/msg=2、业务字段自 3 起；ErrorCode 含 1001..1804；存储消息字段/optional/注释与 01 §5.3.1 一致；pb/ 仅生成物。
  - 本轮实施：契约源缺失检查失败 → `protoc` 描述符编译及只读构建通过。按项目规范采用新物理路径和文件命名，源定义仅替换 `go_package`，其余逐字匹配基线。独立复核发现原始 `*Record` 命名与规范不一致；D-16 已确认改用 `*Model`，变更后需重新生成及验证。

- [ ] **1.3 `pbtool` 与生成脚本**（关联：`BR-15`、`BR-02` / `AC-03`）。目标：`tools/pbtool/main.go`、`tools/pbtool/main_test.go`、`assets/scripts/generate-proto.ps1`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 `01` BR-15 的 AST 规则、`pb/` 纯生成规则、`assets/scripts/` 只放脚本。
  2. **实施与定向验证**：AST 扫描 `pb/*.pb.go`，识别 `XxxRsp` 的 `Code int32`/`Msg string`，生成 `SetErrorRsp` 到 `pb/*_rsp.pb.go`；缺字段/类型不符退出非零；`gofmt`；跳过 `*_test.go`、`*_grpc.pb.go`、`*_rsp.pb.go`；脚本先清理旧 `*.pb.go`，运行 protoc，再运行 pbtool，最后 `go build ./...`。测试覆盖正常生成、缺字段失败、重复运行字节一致。
  3. **写后检查**：运行 `go test ./tools/pbtool`、生成脚本、`go build ./...`；确认没有手改 `pb/`；记录规范证据。
  - **交接**：传递生成顺序、失败条件与 AC-03。
  - 行为证据：go test ./tools/pbtool 5 用例通过；generate-proto.ps1 实际运行 exit 0，重复运行 pb/auth_rsp.pb.go SHA-256 一致。规范证据：pbtool 仅用标准库+pkg/uerror；跳过 _test/_grpc/_rsp；缺 Code/Msg 失败不落盘；pb/ 无手写。
  - 本轮实施：`TestGenerate` 三个子用例先断言失败，后全部通过；连续两次运行生成脚本，全部生成文件 SHA-256 一致。生成器只依赖标准库且契约错误不提前写出。

- [ ] **1.4 配置结构与示例**（关联：`BR-10`、`BR-11`、`BR-13` / `AC-11`、`AC-12`、`AC-14`）。目标：`assets/local/config.example.yaml`、`assets/develop/config.yaml`、`assets/release/config.yaml`、`internal/config/config.go`、`internal/config/load.go`、`internal/config/load_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 `01` §5.2 的字段/默认值/环境差异、项目配置分组规则、真实密钥不入库。
  2. **实施与定向验证**：实现 `Config{Server,Security,Auth,RateLimit,Logging,Trace}`、严格 YAML 解码、未知键拒绝、跨字段校验（access<idle≤absolute、refresh≤absolute、nonce≥window+30s、refresh.cookie_path 与路由一致、安全环境会话使用 `__Host-`、refresh 使用 `__Secure-` 且 SameSite=Strict；secure=false 时不使用这两种前缀）；示例用环境变量占位。测试覆盖合法配置、未知键、越界、跨字段冲突。
  3. **写后检查**：`go test ./internal/config`；核对示例与各环境差异；没有真实密钥；记录规范证据。
  - **交接**：传递配置契约、Q-02/Q-03/Q-07/Q-09 假设。
  - 行为证据：go test ./internal/config 通过（合法/未知键/跨字段/越界/环境变量/三套环境配置实际加载）。规范证据：严格 KnownFields、跨字段约束按 01 §5.2.1；示例与 develop/release 差异符合 §5.2.2；真实密钥仅 ${ADMIN_JWT_KEY} 占位。
  - 裁决 D-15（开发人员已确认）：JWT 时钟偏差范围 0–30 秒，默认 30 秒。裁决 D-14（开发人员已确认）：安全环境 refresh Cookie 改为 `__Secure-admin_refresh`，保留端点 Path，不设置 Domain；详见基线 §6.1。
  - 本轮实施：`TestLoad` 的 10 个子用例先因未实现而断言失败，最终 `go test -mod=readonly -count=1 ./internal/config` 通过；显式验证三套配置、非法路径、安全前缀、超限密码、未知键与多文档。`Load` 首参采用 `context.Context` 以符合 I/O 规范；独立复核待办。

   - 修订行为：`TestLoad_Environment_RejectsInsecureDeployment` 先因 develop/release 接受 local 非 Secure 模板失败，显式用 `ADMIN_ENV` 判定后通过；`TestLoad` 验证三个模板、30 秒偏差和 YAML 密钥拒绝。未设置环境按 release，local/test 才允许非 Secure；实现与注释的最终独立规范证据待补。

## Phase 2: 框架内核

- [ ] **2.1 组件生命周期**（关联：`BR-12` / `AC-13`）。目标：`framework/lifecycle/component.go`、`framework/lifecycle/manager.go`、`framework/lifecycle/manager_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-12 的正序/回滚/信号/逆序/超时规则，以及 `framework/` 不依赖 `internal/`、`pb/`。
  2. **实施与定向验证**：`Component{Name,Start,Stop}`；`Manager` 注册、唯一名称、正序启动、失败用独立 cleanup ctx 逆序停止、SIGINT/SIGTERM、逆序关闭、超时、错误合并；测试覆盖顺序、回滚、关闭失败不阻断、超时、`Fatal`。
  3. **写后检查**：`go test ./framework/lifecycle`；检查无全局注册表/`init()`；记录规范证据。
  - **交接**：传递组件契约、顺序与 AC-13。
  - 行为证据：go test -race ./framework/lifecycle 通过（正序启动/信号退出/上下文取消/启动失败只回滚已启动/关闭失败不阻断并合并错误/单组件关闭超时后继续逆序/空名重名与启动后注册与二次 Run 拒绝/Fatal 逆序关闭）。规范证据：framework/lifecycle 只依赖标准库+pkg/uerror；无全局注册表与 init()；关闭使用 context.WithoutCancel + 每组件超时。
  - 本轮实施：`TestManagerRun`、`TestManagerRegistration`、`TestManagerCancellation` 四个子用例先因生命周期未实现而断言失败，后全部通过；覆盖 fatal/启动回滚和错误合并、重复/空名称、超时后继续、禁止晚注册及二次运行。组件契约名按设计 §7；同候选独立复核和真实信号证据待办。

- [ ] **2.2 HTTP 传输**（关联：`BR-12` / `AC-13`）。目标：`framework/transport/config.go`、`framework/transport/server.go`、`framework/transport/server_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-12、超时/监听/优雅关闭规则。
  2. **实施与定向验证**：`Server` 实现 `lifecycle.Component`；`Start` 同步 `net.Listen`；`Serve` 启动 goroutine；`Done` 暴露致命错误；`Stop` 先 `Shutdown` 再 `Close`；超时配置生效；测试用 `:0`、在途请求、监听失败。
  3. **写后检查**：`go test ./framework/transport`；检查无路由/业务依赖；记录规范证据。
  - **交接**：传递传输配置、关闭顺序与 AC-13。
  - 行为证据：go test -race ./framework/transport 通过（:0 同步监听与超时写入/非法地址/在途排空/排空超时强制关闭/Done 异常与正常退出）。规范证据：不感知路由与业务；后台 goroutine 有 recover + ERROR 堆栈日志。
  - 本轮实施：`TestServer` 先确认监听未实现导致就绪与关停断言失败，随后三个子用例通过，验证同步绑定、非法地址不就绪、超时后强制关连接。正常排空和致命退出证据待补；独立复核待办。

- [ ] **2.3 Handler 注册、泛型路由与 Seal**（关联：`BR-01`、`BR-02`、`BR-03`、`BR-16` / `AC-01`、`AC-02`、`AC-04`、`AC-18`）。目标：`framework/handler/handler.go`、`framework/handler/route.go`、`framework/handler/registrar.go`、`framework/handler/registrar_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-01/02/03/16 与 `Handler[R,T]`/`IRsp` 契约、泛型方法限制、`framework/` 不 import `pb/`。
  2. **实施与定向验证**：实现 `Handler[R,T]`、`IRsp`、`Group`、`Registrar`、包级 `Post/Get/Put/Patch/Delete`、`Raw`、`Seal`；注册期断言 `*R`/`*T` 是 `proto.Message`、`*T` 是 `IRsp`、Rsp 有 `code=1/msg=2`；拒绝重复路由、Raw 非 Public、seal 后注册；`Seal` 比对 `engine.Routes()`。测试用测试 Protobuf 消息或桩类型，覆盖成功/失败。
  3. **写后检查**：`go test ./framework/handler`；检查 `handler` 不 import `secure`/`middleware`/`pb`；记录规范证据。
  - **交接**：传递注册 API、类型规则、Seal 行为与 AC-01/18。
  - 行为证据：go test -race ./framework/handler 通过（注册分发与链顺序/重复路由/非法声明 6 项/非法 Req/Rsp 契约 4 项/Raw 仅 Public/封存后注册拒绝/seal 发现绕过路由）。规范证据：不 import secure/middleware/pb；注册期断言 proto.Message、IRsp、code=1/msg=2、业务字段从 3 起；Seal 比对 engine.Routes()。
  - 本轮实施：`TestRegistrar` 五项先断言失败，后全通过；覆盖分发与链隔离、重复路由、绕开注册器、Raw 非 Public、Rsp 不满足 IRsp/封存。独立复核待办。

   - 修订行为：`TestRegistrar` 和 `TestRegistrar_Protected_MissingDependencyLocation` 分别先因晚注册未锁存、缺依赖错误不含定位失败，修复后通过。模块仅接收不可封存的 `Registration` 值；已绑定注册表的首个错误被保留；真实安全依赖仍由组合根构造。

- [ ] **2.4 绑定、响应、错误映射与准入闸门**（关联：`BR-02`、`BR-03`、`BR-13` / `AC-02`、`AC-04`、`AC-14`、`AC-18`）。目标：`framework/handler/bind.go`、`framework/handler/respond.go`、`framework/handler/errors.go`、`framework/handler/gate.go`、`framework/handler/bind_test.go`、`framework/handler/respond_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-02/03/13、ProtoJSON 规则、错误码映射/优先级。
  2. **实施与定向验证**：`bind` 读取/复用受限 body，ProtoJSON 严格解码，空 body=`{}`；成功信封 `code=0/msg=OK` 显式；错误用新 `*T` + `SetErrorRsp`；`ErrorMapper` 注入；`Responder` 写共享 `ErrorRsp`；`Gate` 检查 `secure.Admitted` 的等价标记（由 bootstrap 注入函数）。测试覆盖合法/未知字段/超限/Content-Type/错误映射/闸门缺失。
  3. **写后检查**：`go test ./framework/handler`；检查错误响应无半成品字段、无内部原文；记录规范证据。
  - **交接**：传递绑定/错误/闸门契约与 AC-02/04/14。
  - 行为证据：go test -race ./framework/handler 通过（合法 ProtoJSON/空 body/未知字段/类型错误/超限 413/Content-Type 415/GET 不读 body/复用缓存 body；已知错误写回 T 且清空半成品、未知错误 1803 不泄露原文、序列化失败回落共享错误、闸门缺失 1801）。规范证据：ProtoJSON 严格解码 + UseProtoNames 显式 code=0/msg=OK；ErrorMapper/Responder/Gate 由组合根注入，框架无对外错误码。
  - 本轮实施：`TestBind` / `TestResponse` / `TestProtectedGate` 确认先失败再通过。裁决：按基线 §5.1.4.1，非 Public 的入站信封预检先于认证（缓存原始字节），模块和业务获取有效请求仍在闸门之后；不合规则不占 nonce。响应仅给成功包补 `code:0`，不把默认业务字段写进错误包。待补 GET 不读 body、缓存复用和序列化失败场景。

   - 修订行为：`TestWriteResponse_ShortWrite_NotSuccessful` 先因短写未记失败码失败；现记录失败码、保留 `Content-Length`、不再写入且不标记成功。`TestResponse` 先因缺内部诊断分类失败，统一记录后通过，不透传私密原因。共享 responder 的短写：`TestRespondError_ShortWrite_RecordsFailure` 先因故障类别为空失败，复用框架写出路径后通过，原状态保留且只写一次。真实连接行为待补测。

- [ ] **2.5 公共中间件**（关联：`BR-02`、`BR-11`、`BR-13` / `AC-12`、`AC-14`）。目标：`framework/middleware/request_id.go`、`trace.go`、`access_log.go`、`recover.go`、`rate_limit.go`、同名 `_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-02/11/13、日志脱敏、request ID/trace 规则。
  2. **实施与定向验证**：request ID（UUID、响应头、no-store）、trace（W3C traceparent、生成/透传）、access log（结构化、无 body/凭证/query）、recover（panic→500、堆栈只进日志、已写响应只终止）、rate limit（per-IP+route 令牌桶、429+Retry-After、内存实现）。测试覆盖各拒绝/panic/限额/恢复。
  3. **写后检查**：`go test ./framework/middleware`；检查无业务字段分支、无敏感日志；记录规范证据。
  - **交接**：传递中间件顺序、脱敏字段、AC-12/14。
  - 行为证据：go test -race ./framework/middleware 通过（请求标识与 503、traceparent 透传/生成/关闭、访问日志字段与脱敏、panic 500 与已写响应只 Abort、令牌桶容量/恢复/并发原子/429+Retry-After/路由键独立）。规范证据：无业务字段分支；日志无 body/query/凭证；限流器互斥保护。
  - 本轮实施：`TestRequestMetadata`、`TestRecoveryAndAccessLog`、`TestLimiter` 六项先断言失败，后 `go test -mod=readonly -count=1 ./framework/middleware ./framework/handler` 通过。覆盖 UUID 来源、失败关闭、信任的 trace 形状、脱敏日志/恢复、并发原子扣减及连续补充；HTTP 路由限流和 Retry-After 留在组合回归验证。

- [ ] **2.6 安全原语与三档链**（关联：`BR-04`、`BR-05`、`BR-07`、`BR-08`、`BR-09` / `AC-05`、`AC-06`、`AC-08`、`AC-09`、`AC-10`、`AC-16`、`AC-19`）。目标：`framework/secure/ports.go`、`jwt.go`、`hmac.go`、`cookie.go`、`credentials.go`、`context.go`、`chain.go`、同名 `_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-04/05/07/08/09、`GM-HMAC-V1`、JWT claims、Cookie 属性、错误优先级。
  2. **实施与定向验证**：实现 `Claims/ITokenVerifier`、`Session/ISessionResolver`、`Admission/IAdmissionStore`、`Gate`；`Protected/SessionOnly/Public` 链；JWT HS256、HMAC 原文/常量时间、Cookie 解析、Bearer 唯一提取；错误用注入 `Responder`；测试覆盖合法/缺头/篡改/过期/重放/Origin/会话错误与优先级。
  3. **写后检查**：`go test ./framework/secure`；检查不查业务账号/权限、不 import `pb`；记录规范证据。
  - **交接**：传递端口契约、链顺序、AC-05/06/08/09/10/16。
  - 行为证据：go test -race ./framework/secure 通过（JWT 签发/验签/过期/篡改/算法白名单/超长；HMAC 固定 8 行原文与 7 类篡改、头格式、歧义目标；Cookie 解析与属性；三档链合法通过 + 9 类拒绝且失败不占 nonce/不续期 + SessionOnly CSRF/会话 6 类拒绝）。规范证据：不 import pb/、不查业务账号；拒绝原因经注入 Mapper 映射；常量时间比较；请求体只读一次并缓存复用。
  - 本轮实施：`TestAccessTokens`、`TestRequestSignature`、`TestCookies`、`TestSessionChain` 共 15 个子用例先断言失败，现通过；覆盖 JWT 到期边界、原始签名字节、D-14 属性及同名 Cookie、Origin/自定义头/会话优先级。Protected 原子占用、撤销及续期的组合证据待 3.1/3.4，独立复核待办。

   - 修订行为：`TestChainConfig_Reject_SessionCookies` 先因确认终止时未清 Cookie 失败；修订后定向通过，确认终止和到期清两枚，密值不匹配和存储异常不清。安全链和新错误分类的独立规范结论待最终复核。

   - 修订行为：`TestAccessTokens` 新增拒绝错误带非零码断言，先因标准库错误类型失败；使用统一 `uerror` 技术错误后通过。续期故障记录请求及链路标识，不透传底层文案；最终独立规范证据待补。

## Phase 3: auth 模块核心与路由

- [ ] **3.1 auth 存储契约与内存实现**（关联：`BR-05`、`BR-06`、`BR-10`、`BR-14` / `AC-06`、`AC-07`、`AC-11`、`AC-15`、`AC-19`、`AC-20`）。目标：`internal/auth/store.go`、`internal/auth/memory_store.go`、`internal/auth/config.go`、`internal/auth/store_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 `01` §5.3.1.1、BR-05/06/10/14、并发语义。
  2. **实施与定向验证**：定义用户/会话/refresh/nonce 存储契约；内存实现用互斥保证 username 唯一、session/refresh 写、`Admit` 原子、`RotateRefresh` 单次、`Touch` 单调、`RevokeSession` 终态；实现 `secure.ISessionResolver`/`IAdmissionStore`；配置从 `internal/config` 显式解析；测试覆盖并发/重启语义/用户缺失。
  3. **写后检查**：`go test ./internal/auth`；检查无 MySQL/Redis/迁移、无 `framework/` 反向依赖；记录规范证据。
  - **交接**：传递存储契约、并发假设、AC-06/07/11/15/19/20。
  - 行为证据：go test -race ./internal/auth 通过（用户名唯一且区分大小写、会话解析与用户缺失、原子准入时间窗/nonce/access 到期/撤销、refresh 单次轮换与重放终止、Touch 单调且封顶绝对截止）。规范证据：复用 pb 存储消息；互斥锁内无 I/O；proto.Clone 隔离调用方；时间统一 Unix 毫秒；secure 端口有编译期断言。
  - 本轮实施：`TestMemoryStore` 在占位实现中因用户名重复未拒绝而失败，内存实现落地后定向通过；断言 8 个并发相同 nonce 仅一个成功、refresh 单次轮换与重放使会话失效。其余边界与 races 待补。

   - 修订行为：`TestMemoryStore_LiveSession_Terminal` 在空闲到期回拨和恢复用户两种分支先失败，后通过；断言目标会话终态且其他会话不被改动。按 D-16 改用生成的 `*Model` 并通过定向测试；生成脚本与实际候选仍需重验。

- [ ] **3.2 auth 用例与安全辅助**（关联：`BR-04`、`BR-05`、`BR-06`、`BR-10`、`BR-11` / `AC-05`、`AC-06`、`AC-07`、`AC-11`、`AC-16`、`AC-17`、`AC-20`）。目标：`internal/auth/service.go`、`internal/auth/security.go`、`internal/auth/service_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-04/05/06/10/11、TTL、bcrypt、refresh 轮换/重放、限流键。
  2. **实施与定向验证**：注册（开关/唯一/bcrypt/不自动登录）、登录（等价 bcrypt/建会话+refresh/签发 access/HMAC key/设置 Cookie）、登出（撤销当前会话）、刷新（原子轮换/新 access/同 HMAC key/不续 idle）、`/me`；per-username 登录限流；测试覆盖成功/失败/边界/并发/重放/响应丢失。
  3. **写后检查**：`go test ./internal/auth`；检查密码/密钥不落日志、不返回 refresh token、不延长 absolute；记录规范证据。
  - **交接**：传递用例语义、TTL/错误优先级、AC-05/06/07/11/16/17/20。
  - 行为证据：go test -race ./internal/auth 通过（注册成功与 5 类拒绝、登录成功与 access 可验签、未知用户/错密码/停用统一 1101 且不建会话、刷新轮换/重放 1404/登出/me 用户缺失、按用户名限流 1601 + RetryAfter）。规范证据：bcrypt 只存哈希；refresh/secret 只存 SHA-256 摘要；绝对截止不延长；错误码取 pb 枚举。
  - 本轮实施：`TestService` 两项在占位实现阶段按预期失败，现通过；验证弱密码、注册仅建账号、错密码拒绝、刷新轮换且保持 HMAC key/不推进空闲、重放拒绝。

   - 修订行为：固定同一秒签发的 `TestService` 先因 access 相同失败，加入签发标识后通过；服务直接返回合规码的断言先因弱密码错误无类型、无码失败，改用 `uerror` 后通过。其他业务失败的赋码、包装与规范条款仍需复核。

- [ ] **3.3 auth 路由、Handler 与模块**（关联：`BR-01`、`BR-02`、`BR-03`、`BR-07`、`BR-09`、`BR-10` / `AC-01`、`AC-02`、`AC-04`、`AC-08`、`AC-10`、`AC-11`）。目标：`internal/auth/routes.go`、`internal/auth/handlers.go`、`internal/auth/module.go`、`internal/auth/handlers_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-01/02/03/07/09/10、Handler/IRsp、三档、Cookie/头提取。
  2. **实施与定向验证**：`routes.go` 在 Public/SessionOnly/Protected 注册 5 个接口；`handlers.go` 提取 Cookie/Origin/自定义头、调用 service、映射 Rsp；`module.go` 实现 `module.IModule`（可选 `lifecycle.Component`）；测试覆盖路由档位、错误映射、Cookie/头、模块注册。
  3. **写后检查**：`go test ./internal/auth`；检查 handlers 不写 SQL/不判业务规则、路由不绕过 registrar；记录规范证据。
  - **交接**：传递路由/档位/Handler 契约、AC-01/02/04/08/10/11。
  - 行为证据：go test -race ./internal/auth/... 通过（5 条路由注册与 seal、注册/登录响应字段与 Cookie/refresh 不外泄、凭证错误 1101、弱密码 1002、per-IP 429+Retry-After、模块重复注册被拒）。规范证据：handlers 只做协议适配；refresh token 只走 HttpOnly Cookie；Cookie 属性经 secure.SetCookie。
  - 本轮实施：`TestModuleRoutes` 先因未注册失败，现 `go test -mod=readonly -count=1 ./internal/auth ./framework/secure` 通过；验证五条路由封存、注册无 Cookie、登录下发双 Cookie、refresh 不在 JSON 中。真实三档与错误联动待集成验证。

- [ ] **3.4 auth 模块集成测试**（关联：`BR-01`、`BR-03`、`BR-04`、`BR-05`、`BR-06`、`BR-07`、`BR-08`、`BR-09`、`BR-10`、`BR-11`、`BR-14`、`BR-16` / `AC-01` 至 `AC-20`）。目标：`internal/auth/test/` 下的黑盒测试（注册/登录/受保护/刷新/登出/重放/CSRF/限流/用户缺失/响应丢失）。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 AC-01..AC-20、错误优先级、Cookie/头/签名。
  2. **实施与定向验证**：用真实 Gin 路由 + 内存 store + 测试时钟；覆盖合法流、拒绝流、边界、并发、异常恢复；断言状态码/错误码/Cookie 处置/禁止副作用；模块隔离用第二个假模块（可在 `internal/auth/test` 或 `internal/bootstrap`）。
  3. **写后检查**：`go test ./internal/auth/test`；检查测试不依赖真实网络/MySQL/Redis；记录行为证据。
  - **交接**：传递集成测试矩阵、AC 覆盖、失败复现命令。
  - 行为证据：go test -race ./internal/auth/... 通过（黑盒注册→登录→me→refresh→me→logout→me 401、Cookie-only 1301、refresh 缺 Origin/自定义头 1701/1702、重放 1404 撤销会话、篡改目标 1501、空闲到期 1203、8 并发刷新仅 1 成功）。规范证据：不依赖真实网络/MySQL/Redis；拒绝用例断言不进入业务与 Cookie 清理；AC-19 证据在 3.1/3.2 单测。

## Phase 4: 组合根、入口与端到端

- [ ] **4.1 模块契约与 bootstrap 路由装配**（关联：`BR-01`、`BR-03`、`BR-12`、`BR-16` / `AC-01`、`AC-04`、`AC-13`、`AC-18`）。目标：`internal/module/module.go`、`internal/bootstrap/bootstrap.go`、`internal/bootstrap/router.go`、`internal/bootstrap/components.go`、`internal/bootstrap/router_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-01/03/12/16、依赖方向、组合根只装配不写业务。
  2. **实施与定向验证**：定义 `IModule{Name,Register}`；创建 Gin 引擎（关闭尾斜杠/固定路径重定向、`SetTrustedProxies`）、全局链、三档 group、`Responder`/`ErrorMapper`；注册 auth 模块、seal、构建 lifecycle manager（auth 模块可选 -> HTTP server 最后）；测试启动/路由核对/依赖缺失。
  3. **写后检查**：`go test ./internal/bootstrap`；检查 `cmd/` 薄、无业务规则、无循环依赖；记录规范证据。
  - **交接**：传递装配顺序、组件顺序、AC-01/04/13/18。
  - 行为证据：go test -race ./internal/bootstrap 通过（auth 5 条路由装配与 seal；额外模块装配与路由数量）。规范证据：组合根只装配不写业务；依赖方向 bootstrap→auth/handler/secure/middleware/transport/lifecycle/config/pb；Seal 失败不创建监听。

   - 修订行为：`TestMapError_CodedFailure` 先因合法业务码降为内部错误失败，改为读取已赋码后通过，未知码兜底且不透传原始文案。公开枚举和失败信封迁至 `internal/contract/httperror`，组合根只注入技术原因。`go list -mod=readonly -json ./internal/bootstrap` 由直接依赖生成包到不再直接依赖；`go list -mod=readonly -deps ./framework/...` 无项目生成包或 internal 包。独立语义证据待补。

- [ ] **4.2 程序入口**（关联：`BR-12` / `AC-13`）。目标：`cmd/admin/main.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对项目入口规则（只加载配置、调用 bootstrap、触发 lifecycle）。
  2. **实施与定向验证**：`main` 加载配置、创建 logger、`bootstrap.New`、`Run`；不手写信号监听/业务初始化/关闭；`go build ./cmd/admin`。
  3. **写后检查**：检查入口无路由/SQL/业务；`go build ./...`；记录规范证据。
  - **交接**：传递入口约束、AC-13。
  - 行为证据：go build ./cmd/admin exit 0。规范证据：入口仅加载配置、创建 logger、调用 bootstrap.New 与 Run，无路由/SQL/信号处理。

- [ ] **4.3 模块隔离与启动封存集成测试**（关联：`BR-01`、`BR-03`、`BR-16` / `AC-01`、`AC-04`、`AC-18`）。目标：`internal/bootstrap/router_test.go` 或 `internal/auth/test/modules_test.go`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 BR-01/03/16、AC-01/04/18。
  2. **实施与定向验证**：注册两个假模块（Public + Protected，各带专属中间件）；验证不串中间件、B 不需要重复公共链、匿名/凭证请求行为、重复路由/Raw 非 Public/缺依赖启动失败、seal 后不监听。
  3. **写后检查**：`go test ./internal/bootstrap ./internal/auth/test`；检查测试不共享可变注册表；记录行为证据。
  - **交接**：传递隔离测试矩阵、AC-01/04/18。
  - 行为证据：go test -race ./internal/bootstrap 通过（Public 匿名可用且专属中间件不串；Protected 匿名 1301 且模块中间件不执行；重复路由与非法模块声明导致装配失败）。规范证据：模块只通过 registrar 注册；安全链早于模块中间件；seal 在监听前完成。

   - 修订行为：`TestRouter` 的晚注册场景先观察到 `app.Run` 绑定回环端口，修订后断言方法、路径及监听地址为空；HTTP 组件启动前重新检查封存。Windows 定向测试和 Ubuntu `-race -count=1 ./framework/handler ./internal/bootstrap ./internal/auth/...` 通过；具有效凭证的 Protected 模块隔离及最终独立复核仍待补。

- [ ] **4.4 端到端验收脚本**（关联：`BR-05`、`BR-06`、`BR-10`、`BR-11` / `AC-17`、`AC-20`）。目标：`assets/scripts/e2e-auth.ps1`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对 AC-17/20、Cookie/签名/HMAC 计算、Windows 执行。
  2. **实施与定向验证**：脚本用 cookie jar 跑注册→登录→`/me`→refresh→`/me`→logout；计算 HMAC（与服务端同一规范）；断言每步状态/code/Cookie/refresh 轮换/登出后 401；输出每步证据，失败非零退出；测试环境用 local/TLS 配置。
  3. **写后检查**：实际运行脚本（或记录环境缺口）；检查不打印密码/JWT/HMAC key/refresh token；记录行为证据。
  - **交接**：传递脚本入口、测试配置、AC-17/20。
  - 行为证据：assets/scripts/e2e-auth.ps1 实际运行 E2E PASS（注册/登录/me/refresh 轮换/me/logout/登出后 me 401 code 1201），失败非零退出。规范证据：cookie jar 维持 Cookie；脚本不打印密码/Token/密钥；Windows PowerShell 5.1 可运行。

- [ ] **4.5 README 最小更新**（关联：`R-09` / `AC-17`）。目标：`README.md`。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；核对项目 README/命令/目录同步规则。
  2. **实施与定向验证**：写清构建、生成 proto、运行测试、启动服务、e2e 脚本命令；目录说明与真实结构一致；不写完整架构手册。
  3. **写后检查**：核对命令可执行/路径存在；记录规范证据。
  - **交接**：传递命令/目录、AC-17。
  - 行为证据：README 中的 go build/go test -race/生成脚本/运行/e2e 命令均已实际执行。规范证据：目录说明与真实结构一致；说明 ADMIN_JWT_KEY 与不入库配置；不写完整架构手册。

- [ ] **4.6 全量候选收敛检查**（关联：全部 `BR-xx` / `AC-01..AC-20`）。目标：仓库根。
  1. **写前读规（`IMPLEMENTATION`）**：同 1.1；确认本批任务已收敛，不启动正式验收。
  2. **实施与定向验证**：运行 `go build ./...`、`go test -count=1 ./...`、受影响包 `-count=10`；`go test -race ./...` 为必需证据，在支持 CGO 和 C 编译器的环境执行。生成脚本与 e2e 按 4.4 执行；记录命令、退出码和失败项。
  3. **写后检查**：`git status --short --untracked-files=all` 核对全部改动；区分手写/生成物；记录行为证据与规范证据；未通过不勾选。
  - **交接**：交给 `VERIFICATION` 前保持同一候选；不在此任务写 `acceptance.md`。
  - 行为证据：保留已有 build、vet、全量单测与四包重复测试记录；当前代码和测试候选 `b9b2f25` 的全量竞态检测已补跑通过，见 `acceptance.md`；生成与 e2e 仍为此前候选的实测证据。规范证据：保留 5 个测试/基准文件的格式和独立复核记录；本轮 DDD 附件与 OpenSpec 严格校验通过，路径检查因旧标记缺失失败。项目规范声明的两个 Protobuf 新目录仍未落地；路径检查未通过，不勾选。
   - 工作流维护补记：上述构建、测试与复核是历史候选证据。开发人员已从当前工作树删除 Go 实现、Protobuf 文件及旧脚本；新检查器的静态检查通过，但 `-RequireImplementation` 因缺少实现路径失败。已撤回依赖所删实现、测试或文档的 19 项勾选，保留各项历史证据；未执行 Protobuf 迁移或 Go 验收，4.6 保持未勾选。空框表示当前候选无完成证据，不授权重新实现已删除的应用。
   - 本轮隔离：开发人员确认保留其并行加入的 `pkg/databsae/`、`pkg/redispool/`，不纳入本轮修改。`go test -mod=readonly -count=1 ./...` 被并行数据库包的目录/import 不匹配和未声明依赖阻塞；先运行框架与应用的定向测试，保留全量缺口。

   - 上一候选实测（非验收）：Windows 定向 build/vet/`-count=10`、Ubuntu 定向 `-race`、本地 HTTP 脚本与四个生成物的字节匹配均通过；仓库级 build/test/race 被前述数据库和 Redis 包的路径及缺依赖阻塞。后来更改了认证、配置和存储契约，相关旧结果不能作为最终证据。
   - 独立规范复核（`candidate-review`，非实现者，基于 `aaff6eb` 加当时的工作树）：核查手写源码、生成物、模板、脚本和定向测试；九包通过，但业务赋码、原因链、终止语义、同秒签发、部署配置、注册封存、响应写故障、依赖方向、脚本断言与注释仍不合规或未验证。以下修订使受影响的语义证据失效，最终候选需重新复核。开发人员批准仅只读核对并调用 `pkg/uerror/`，不修改该并行包。

## 验证

历史验收另见 `acceptance.md`，不能作为当前候选证据。
