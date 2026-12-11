# 技术设计（Design）

- **变更**：`bootstrap-admin-framework`
- **输入**：[01-requirements-baseline.md](01-requirements-baseline.md)、[proposal.md](proposal.md)。
- **DDD 状态**：<!-- ddd-status: disabled --> 未启用 `DDD_DESIGN`，没有 `02-ddd-architecture.md`；本设计采用非 DDD 落位，业务规则放在 auth 模块的 service/安全辅助代码中，不引入聚合根、领域事件或端口分层术语。
- **路径说明**：Schema/模板不包含具体项目路径；实际路径以《项目规范》「路径契约」为准。本项目使用 `assets/proto/`、`pb/`、`assets/local|develop|release/`、`assets/migrations/`、`assets/scripts/`、`tools/`。

## 1. 业务时序与状态机

### 1.1 请求管线

```text
HTTP
  |
  v
transport.Server -> gin.Engine
  |
  +-- global chain: requestID -> trace -> accessLog -> recover -> rateLimit
  |
  +-- Public group:      module middlewares -> bind R -> Handler[R,T] -> write T
  +-- SessionOnly group: origin -> custom-header -> session -> gate(session)
  |                      -> module middlewares -> bind R -> Handler[R,T] -> write T
  +-- Protected group:   jwt -> session -> hmac -> replay(atomic) -> gate(admitted)
                         -> bind R -> module middlewares -> Handler[R,T] -> write T
```

- 安全链顺序是协议的一部分，模块中间件只能追加在档位链之后。
- `bind R` 在签名验证之后，复用已读取的原始 body；`Handler` 只调用一次。
- `write T` 前成功信封固定 `code=0/msg=OK`；错误用新鲜 `*T` 写回，不保留半成品字段。

### 1.2 注册与登录

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 账号/会话存储
    SPA->>API: POST /api/v1/auth/register
    API->>API: 限流、注册开关、格式校验
    API->>Store: 查重 + bcrypt + 创建 UserModel
    API-->>SPA: 200 RegisterRsp {code:0,msg:"OK",user_id}
    SPA->>API: POST /api/v1/auth/login
    API->>API: 限流、查账号、bcrypt（未知用户等价比较）
    API->>Store: 创建 SessionModel + RefreshTokenModel
    API-->>SPA: 200 LoginRsp {access_token,expires_in,signing_key}<br/>Set-Cookie: session, refresh
```

### 1.3 受保护业务请求

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 安全状态存储
    SPA->>API: GET /api/v1/auth/me<br/>Bearer + session Cookie + X-Timestamp/X-Nonce/X-Signature
    API->>API: JWT 验签/声明/时间
    API->>Store: 会话解析（密值摘要/期限/终止/用户存在）
    API->>API: HMAC 验签（方法/原始目标/Content-Type/body/Bearer/ts/nonce）
    API->>Store: 原子准入（会话有效 + JWT 未过期 + 窗口 + nonce）
    API->>API: 闸门 -> 绑定 MeReq -> Handler
    API->>Store: 业务成功后推进 idle（不超 absolute）
    API-->>SPA: 200 MeRsp
```

### 1.4 刷新与 F5 恢复

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 安全状态存储
    SPA->>API: POST /api/v1/auth/refresh<br/>session + refresh Cookie + Origin + X-Requested-With
    API->>API: Origin/自定义头/限流
    API->>Store: 原子校验会话 + refresh 归属/轮换状态
    alt 成功
        API->>Store: 轮换 refresh，签发 access
        API-->>SPA: 200 RefreshRsp + Set-Cookie 新 refresh
    else 已轮换 token 再现
        API->>Store: 撤销当前会话
        API-->>SPA: 401 REFRESH_TOKEN_REUSED + 清 Cookie
    else 过期/无效/存储不明
        API-->>SPA: 401/503，不签发
    end
```

### 1.5 登出

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 安全状态存储
    SPA->>API: POST /api/v1/auth/logout<br/>session Cookie + Origin + X-Requested-With
    API->>API: Origin/自定义头/会话
    API->>Store: 撤销当前会话
    API-->>SPA: 200 LogoutRsp + 清 session/refresh Cookie
```

### 1.6 状态机

```mermaid
stateDiagram-v2
    state "有效" as Active
    state "空闲过期" as IdleExpired
    state "绝对过期" as AbsoluteExpired
    state "已登出" as LoggedOut
    state "因重放终止" as ReusedEnded
    [*] --> Active: 登录成功
    Active --> Active: 业务成功推进 idle
    Active --> IdleExpired: now >= idle_expires_at
    Active --> AbsoluteExpired: now >= absolute_expires_at
    Active --> LoggedOut: 本人登出
    Active --> ReusedEnded: refresh 重放
    IdleExpired --> [*]
    AbsoluteExpired --> [*]
    LoggedOut --> [*]
    ReusedEnded --> [*]
```

```mermaid
stateDiagram-v2
    state "当前可用" as Current
    state "已轮换" as Rotated
    state "已过期" as Expired
    state "已撤销" as Revoked
    state "重放" as Reused
    [*] --> Current: 登录/刷新成功
    Current --> Rotated: 刷新成功
    Current --> Expired: now >= expires_at
    Current --> Revoked: 登出/会话终止
    Rotated --> Reused: 再次提交
    Rotated --> Expired: now >= expires_at
    Expired --> [*]
    Revoked --> [*]
    Reused --> [*]
```

- 会话/refresh 的终态不可复活；refresh 不推进 idle；absolute 不延长。
- 账号状态：第一版只写 `ACTIVE`；`DISABLED` 只读，登录统一 `INVALID_CREDENTIALS`。

### 1.7 异常与边界

- 完整表见 `01` §4.10；设计落地时按同一优先级：
  - Protected：信封 → Bearer → 会话 → HMAC → 防重放 → 闸门。
  - SessionOnly：Origin/头 → 会话 → refresh → 重放（仅会话有效时）。
  - 登录/注册：限流 → 格式/密码/用户名 → 凭证/冲突/注册关闭 → 存储。
- 存储不可用只报 503，不推断重放/撤权；会话已过期/无效优先于 refresh 错误。
- 新增边界规则：会话所属用户缺失 → 401 `SESSION_INVALID`；登录响应丢失 → refresh 恢复；刷新响应丢失/并发 → 不自动重试、按重放撤销。
- panic → 500 通用错误；request ID 失败 → 503 `SERVICE_UNAVAILABLE`；不泄露堆栈/密钥。

## 2. Protobuf、配置与存储契约

### 2.1 接口契约（`assets/proto/` → `pb/`）

- **Proto 文件**：
  - `assets/proto/auth.proto`：`RegisterReq/Rsp`、`LoginReq/Rsp`、`LogoutReq/Rsp`、`RefreshReq/Rsp`、`MeReq/Rsp`、`ErrorRsp`。
  - `assets/proto/auth_error.proto`：`ErrorCode` enum（`1001..1804`）。
  - `assets/proto/auth_storage.proto`：`UserModel`、`SessionModel`、`RefreshTokenModel`、`UserStatus`、`SessionEndReason`。
- **生成**：`assets/scripts/generate-proto.ps1` 先清理 `pb/*.pb.go`，运行 `protoc`，再运行 `tools/pbtool` 生成 `pb/*_rsp.pb.go`，最后 `go build ./...`。
- **消息/字段**：与 `01` §5.1.3 完全一致；`code=1/msg=2` 固定，业务字段从 3 开始；`refresh_token` 不出现在 JSON。
- **错误码**：与 `01` §5.1.4 完全一致，含 `ERROR_CODE_SERVICE_UNAVAILABLE=1804`；HTTP 状态映射和错误优先级见 `01` §5.1.4.1。
- **头/Cookie**：
  - `Authorization: Bearer <JWT>`；`X-Timestamp`、`X-Nonce`、`X-Signature`。
  - `__Host-admin_session`：HttpOnly、Secure、SameSite=Lax、Path=/。
  - `__Secure-admin_refresh`：HttpOnly、Secure、SameSite=Strict、Path=/api/v1/auth/refresh。
  - Cookie 端点：`Origin` 精确匹配 + `X-Requested-With: XMLHttpRequest`。
- **签名协议**：`GM-HMAC-V1` 8 行；时间窗 `-300s/+30s`；nonce TTL 360s；常量时间比较；body 只读一次。
- **JWT**：HS256；`iss/aud/sub/sid/iat/exp/typ=access`；15 分钟；≤30s 偏差；≤4096 字节。

### 2.2 存储数据结构与迁移

- **第一版**：进程内存储，字段语义与 `01` §5.3.1.1 一致；重启清空；不写迁移、不连接 MySQL/Redis。
- **存储消息**：`UserModel`、`SessionModel`、`RefreshTokenModel`；字段/约束见 `01` §5.3.1.1；D-16 只调整类型名。JWT 配置偏差遵循 D-15 的 0–30 秒。
- **MySQL 目标（不执行）**：`auth_users` DDL 见 `01` §5.3.2；`username` 使用 `utf8mb4_bin`，`user_id` 使用 `ascii_bin`，`status/version/time` 有 CHECK；第一版不建表。
- **Redis 目标（不连接）**：
  - `security:session:<sid>` Hash，TTL = absolute。
  - `security:refresh:<hex>` Hash，TTL = expires_at；已轮换记录保留到自然截止。
  - `security:nonce:<sid>:<nonce>` String，TTL 360s。
  - `security:rate:<scope>:<key>` 计数器，TTL 对应窗口。
  - 准入/轮换在 Redis 内一次原子操作；不做跨存储事务承诺。
- **迁移计划**：第一版无迁移；生产适配 Redis/MySQL 时新增 `assets/migrations/00001_auth.sql`（仅 `auth_users`）与 Redis 适配；先确认 Q-01/Q-02。

### 2.3 配置结构（`assets/<env>/config.yaml` → `internal/config`）

- **YAML 分组**：`server`、`security.jwt`、`security.session`、`security.refresh`、`security.hmac`、`security.cookies`、`security.csrf`、`auth`、`rate_limit`、`logging`、`trace`；完整字段/默认值/范围见 `01` §5.2.1。
- **环境差异**：
  - local：`public_origin=http://localhost:3000`、`cookies.secure=false`、测试 Cookie 名不以 `__Host-` 开头、注册开、bcrypt 10。
  - develop/release：https 公开源、`cookies.secure=true`、会话 `__Host-`、refresh `__Secure-` 且 `SameSite=Strict`、注册关、bcrypt 12。
  - JWT key/未来数据库凭据由环境变量注入；示例不含真实值。
- **`internal/config` 映射**：
  - `Config{Server, Security, Auth, RateLimit, Logging, Trace}`；`Load(path)` 严格 YAML 解码，未知键拒绝，交叉校验 `access_ttl < idle_ttl ≤ absolute_ttl`、`refresh.ttl ≤ absolute_ttl`、`nonce_ttl ≥ window_past+window_future+30s`、`refresh.cookie_path` 与路由一致、`secure=false` 时 Cookie 名不得用 `__Host-` 或 `__Secure-`；安全环境不设置 `Domain`。
  - auth 模块的 `Config` 由 `internal/auth/config.go` 定义，bootstrap 从根配置显式解析。

### 2.4 `pbtool` 设计

- 位置 `tools/pbtool/main.go`；输入 `pb/*.pb.go`（protoc 生成）；AST 识别 `type XxxRsp struct`。
- 校验 `Code int32`、`Msg string`；缺失/类型不符退出非零，不写半成品。
- 为每个 `XxxRsp` 生成：
  ```go
  func (x *XxxRsp) SetErrorRsp(code int32, msg string) { x.Code = code; x.Msg = msg }
  ```
- 输出 `pb/*_rsp.pb.go`，文件头 `// Code generated by pbtool. DO NOT EDIT.`，`gofmt`，确定性；跳过 `*_test.go`、`*_grpc.pb.go`、`*_rsp.pb.go`。
- 生成物不 import 项目框架包；靠方法集结构化满足 `handler.IRsp`。

## 3. 仓库目录落位与依赖方向

### 3.1 目录落位

```text
cmd/admin/main.go                          # 配置加载 -> bootstrap -> Run
internal/bootstrap/bootstrap.go            # 装配、路由、生命周期、Responder/ErrorMapper
internal/bootstrap/router.go               # gin engine、全局链、三档 group、seal
internal/bootstrap/components.go           # 组件注册顺序（auth module -> HTTP server）
internal/config/config.go                  # 根配置结构
internal/config/load.go                    # 严格 YAML 加载/校验/环境变量
internal/module/module.go                  # IModule 契约（Name/Register）
internal/auth/module.go                    # auth 模块（Name/Register + 生命周期）
internal/auth/routes.go                    # 5 个路由注册
internal/auth/handlers.go                  # 协议适配、Cookie/头提取、响应映射
internal/auth/service.go                   # 注册/登录/登出/刷新/me 用例
internal/auth/security.go                  # 会话/refresh/HMAC key 生成与摘要
internal/auth/store.go                     # 用户/会话/refresh/nonce 存储契约
internal/auth/memory_store.go              # 第一版进程内实现
internal/auth/config.go                    # auth 模块配置
internal/auth/test/                        # 模块级集成测试与假模块
framework/lifecycle/component.go           # Component 契约
framework/lifecycle/manager.go             # 正序启动/回滚/信号/逆序关闭
framework/transport/config.go              # HTTP 传输配置
framework/transport/server.go              # 监听/超时/优雅关闭/Done
framework/handler/handler.go               # Handler/IRsp/Option/Config
framework/handler/registrar.go             # 注册入口/Group/Seal/Raw
framework/handler/route.go                 # Route/泛型注册辅助/类型校验
framework/handler/bind.go                  # ProtoJSON 绑定/原始 body 复用
framework/handler/respond.go               # 成功/错误响应/ProtoJSON
framework/handler/errors.go                # ErrorMapper/Responder
framework/handler/gate.go                  # 准入闸门
framework/middleware/request_id.go
framework/middleware/trace.go
framework/middleware/access_log.go
framework/middleware/recover.go
framework/middleware/rate_limit.go
framework/secure/ports.go                  # Claims/Session/Admission/ITokenVerifier/ISessionResolver/IAdmissionStore
framework/secure/jwt.go                    # HS256 签发/验签
framework/secure/hmac.go                   # GM-HMAC-V1 原文/校验
framework/secure/cookie.go                 # Cookie 读取/摘要比较/属性
framework/secure/credentials.go            # Bearer/Cookie 原值提取
framework/secure/context.go                # 请求上下文身份/会话/准入
framework/secure/chain.go                  # Public/SessionOnly/Protected 链
tools/pbtool/main.go                       # AST 生成 SetErrorRsp
assets/proto/*.proto                       # 契约源
assets/scripts/generate-proto.ps1          # protoc + pbtool
assets/scripts/e2e-auth.ps1                # 端到端验收脚本
assets/local/config.example.yaml
assets/develop/config.yaml
assets/release/config.yaml
pb/*.pb.go                                 # 生成物，不手写
go.mod
```

### 3.2 依赖方向

```mermaid
flowchart LR
    CMD[cmd/admin] --> BOOT[internal/bootstrap]
    CMD --> CFG[internal/config]
    CMD --> LIFE[framework/lifecycle]
    BOOT --> AUTH[internal/auth]
    BOOT --> MOD[internal/module]
    BOOT --> HAND[framework/handler]
    BOOT --> SEC[framework/secure]
    BOOT --> MW[framework/middleware]
    BOOT --> TRANS[framework/transport]
    BOOT --> LIFE
    BOOT --> CFG
    BOOT --> PB[pb]
    AUTH --> HAND
    AUTH --> SEC
    AUTH --> MOD
    AUTH --> PB
    AUTH --> ERR[pkg/uerror]
    HAND --> ERR
    SEC --> HAND
    SEC --> ERR
    MW --> HAND
    MW --> ERR
    LIFE --> ERR
    TRANS --> LIFE
    PB --> PROTO[protobuf runtime]
```

- `framework/` 只依赖标准库、Gin、Protobuf runtime、`pkg/uerror`；禁止 `pb/`、`internal/`、`common/mysql`、`common/redis`。
- `internal/auth` 可使用 `framework/handler`、`framework/secure`、`pb/`、`pkg/uerror`；不直接操作 Gin 引擎，不跨模块访问其他模块表。
- `internal/bootstrap` 负责装配：构造 store/service/chain/registrar/transport，注册模块，seal 路由，按顺序注册组件。
- `pb/` 只依赖 protobuf runtime；`tools/pbtool` 只依赖标准库/Go AST，不依赖运行时框架。
- `framework/handler` 不 import `framework/secure`；`secure` 可使用 `handler.Responder`/`ErrorMapper`；bootstrap 把 chain/gate 传给 handler，避免循环依赖。

### 3.3 Handler/IRsp/注册 API

```go
type Handler[R any, T any] func(*gin.Context, *R, *T) error
type IRsp interface { SetErrorRsp(code int32, msg string) }

type Registrar struct { /* engine, config, routes, sealed */ }
func NewRegistrar(engine *gin.Engine, cfg Config) *Registrar
func (r *Registrar) Public(prefix string, mws ...gin.HandlerFunc) *Group
func (r *Registrar) SessionOnly(prefix string, mws ...gin.HandlerFunc) *Group
func (r *Registrar) Protected(prefix string, mws ...gin.HandlerFunc) *Group
func (r *Registrar) Raw(g *Group, method, path string, h gin.HandlerFunc) error
func (r *Registrar) Seal() error

func Post[R any, T any](g *Group, path string, h Handler[R, T]) error
func Get[R any, T any](g *Group, path string, h Handler[R, T]) error
func Put[R any, T any](g *Group, path string, h Handler[R, T]) error
func Patch[R any, T any](g *Group, path string, h Handler[R, T]) error
func Delete[R any, T any](g *Group, path string, h Handler[R, T]) error
```

- 注册期断言 `any(new(R)).(proto.Message)`、`any(new(T)).(proto.Message)`、`any(new(T)).(IRsp)`；R/T 必须是值类型；`*R/*T` 是生成消息指针。
- 注册期检查 `T` 的 descriptor 含 `int32 code=1`、`string msg=2`；重复方法+路径、Raw 非 Public、seal 后注册均启动失败。
- 请求链：profile chain → `bind` → 模块中间件 → `Handler` → 写 `*T`；错误用新的 `*T` + `SetErrorRsp`。
- `Config` 携带 Public/SessionOnly/Protected 链、`Gate`、`Responder`、`ErrorMapper`；`handler` 不 import `secure`/`middleware`。
- `Seal` 比较注册表与 `engine.Routes()`；不一致启动失败。

### 3.4 安全链与框架/业务边界（K-13）

- `framework/secure` 只做协议原语与通用校验，不查询业务账号、不裁决权限：
  - `ITokenVerifier`：验 JWT，返回 `Claims{Subject, SessionID, ExpiresAt}`。
  - `ISessionResolver`：用会话 Cookie 值解析 `Session{Subject, ID, HMACKey, Idle/Absolute}`。
  - `IAdmissionStore`：一次原子操作完成会话/JWT/时间窗/nonce 检查与占用，另提供 `Touch(sid, at)`。
  - `Responder`/`ErrorMapper` 由 `handler` 定义，bootstrap 实现为 `pb.ErrorRsp`/`ErrorCode`。
- `internal/auth` 实现 `ISessionResolver`/`IAdmissionStore`/用户与 refresh 存储；`memory_store.go` 用互斥保护调用；生产 Redis/MySQL 适配后续替换，不改链。
- `SessionOnly` 链只校验 Origin/自定义头/会话；refresh 的 token 校验在 auth handler/service 内完成。
- `Protected` 链的 `gate` 检查 `secure.Admitted(c)`；缺失时 500 `SECURITY_CHAIN_INVALID`。
- 框架不 import `pb/`；bootstrap 负责把 `pb.ErrorCode` 映射为 HTTP 状态/消息，框架只调用注入函数。

## 4. 业务结构与并发一致性（未启用 DDD）

- **账号创建**：内存 store 用互斥 + username 索引保证唯一；生产 MySQL 用 `UNIQUE KEY uk_auth_users_username`。失败不写半条用户。
- **登录**：先在锁外完成 bcrypt（避免长临界区），再在锁内创建 session/refresh 并写入；同一用户可多会话。
- **准入**：`IAdmissionStore.Admit` 在内存锁内完成会话有效性、JWT exp、时间窗、`(sid,nonce)` 占用；生产 Redis 用一次 Lua；生产 MySQL 用行锁 + nonce 唯一键。失败不进入业务。
- **refresh 轮换**：内存锁内校验会话 + token hash/归属/轮换状态，标记旧 token 并写新 token；生产 Redis Lua；同一 token 最多一次成功；重放终止当前会话。
- **idle 续期**：业务成功后 `Touch`，只增不减、不超过 absolute；失败/拒绝/refresh 不续；不复活终态。
- **登出/踢会话**：锁内写 `ended_at/end_reason`，删/标记 refresh；其他会话不受影响。
- **跨存储**：第一版只有内存；生产用户与安全状态分属 MySQL/Redis，不做跨库事务承诺；准入/轮换只在 Redis 内完成；不可用 fail closed。
- **无 DDD 说明**：没有 `02-ddd-architecture.md`；不引入聚合根/领域事件；业务规则集中在 `internal/auth/service.go`/`security.go`，协议适配在 `handlers.go`，存储实现在 `memory_store.go`。

## 5. 测试与验证设计

- **框架单测**：`framework/handler`（泛型注册/绑定/信封/类型错误/重复路由/seal）、`framework/secure`（JWT/HMAC/Cookie/链/闸门）、`framework/middleware`（request ID/trace/log/recover/限流）、`framework/lifecycle`（启动/回滚/信号/逆序关闭/超时）、`framework/transport`（`:0` 监听/优雅关闭/在途排空）。
- **auth 模块集成测试**：注册/登录/`/me`/refresh/logout；Cookie/头/签名；会话/refresh 状态；重放/过期/并发；用户缺失；响应丢失恢复；限流。
- **模块隔离**：测试中注册两个假模块（Public + Protected），验证专属中间件不串、公共链不重复挂、未声明裸路由启动失败；生产只注册 auth 模块。
- **端到端脚本**：`assets/scripts/e2e-auth.ps1` 使用 cookie jar，按注册→登录→`/me`→refresh→logout 执行；能用测试 TLS 或 local 测试 Cookie 配置；失败非零退出并输出每步证据。
- **门禁命令**：包级 `go test ./...`；最终 `go test -race ./...`；`go build ./...`；生成脚本可重复运行。
- **AC 映射**：AC-01/02/03 → handler/pbtool；AC-04/05/06 → 安全链/会话；AC-07/08/09/10 → 签名/重放/CSRF；AC-11/12 → 登录/限流；AC-13 → 生命周期/传输；AC-14 → 错误/可观测；AC-15 → 存储；AC-16/19/20 → 边界/用户缺失/响应丢失；AC-17 → e2e；AC-18 → 启动封存。具体证据在 `acceptance.md` 登记。

## 6. 风险、假设与开放项

- **Q-01 生产存储**：第一版内存；生产目标 Redis 安全状态 + MySQL 用户；真实原子性/HA 未验证，生产适配时补 A-01。
- **Q-02 公开源/反代**：local 使用 `http://localhost:3000`；develop/release 需确认；反代必须保留原始请求目标和 Origin。
- **Q-03/Q-09 默认值**：限流、bcrypt、用户名大小写为默认；生产前评审。
- **Q-05 module path/go_package**：设计用 `platform-admin`/`platformadmin.auth.v1`；`go.mod` 创建时确认。
- **Q-06 JWT 算法**：HS256；若安全评审要求 EdDSA，只换 `secure` 适配与配置，不改链。
- **Q-10 管理员踢下线/RBAC**：不在本期；会话记录保留按 sid 撤销能力。
- **K-15 spec 覆盖**：采用 [admin-http-framework 增量](specs/admin-http-framework/spec.md)，归档时同步路由注册、安全链和响应契约；包路径与实现细节不纳入能力规格。
- **不做的事**：本设计不实现代码、不运行测试、不生成迁移；实施从 `/opsx:apply` 开始。

## 7. 实施期规范对齐

- 导出接口按《代码规范》§2.7 使用 I 前缀：`ITokenVerifier`、`ISessionResolver`、`IAdmissionStore`、`IUserStore`、`ISessionStore`、`IModule`；`Component` 因 01 §5.1.1 已冻结公共契约名称，保留原名并登记例外。
- `ISessionResolver.Resolve`、`IAdmissionStore.Admit/Touch` 首参补 `context.Context`，由安全链传入请求上下文（01 §8.3）。
- 手写常量统一为全大写下划线；不导出包级常量以 `_` 开头（《代码规范》§2.3）。
