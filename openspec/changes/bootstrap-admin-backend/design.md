# 技术设计：管理后台接入底座

本设计承接[变更提案](proposal.md)，落实[需求与契约基线](01-requirements-baseline.md)和[领域架构基线](02-ddd-architecture.md)。首版交付可复用的 Gin 接入底座和认证模块。本文展开代码与部署资产的落位，不改需求、外部契约或已确认的领域边界；不包含实现或实测结论。

## 1. 业务时序与状态机

### 1.1 路由注册与请求顺序

- 组合根独占 Gin 引擎、实际路由装配和四条固定认证入口的注册。普通模块只向受限注册器提交方法、路径、Req/Rsp 类型、业务处理、专属中间件及逐路由公开声明；不取得 Gin 引擎、可添加路由的路由组或认证器替换入口。没声明公开即受保护，不继承公开属性。启动时拒绝冲突或不合规的注册；仅发布装配成功的路由表。
- 框架为本请求分配请求标识，执行适用公共处理和通用格式校验；协议错误先于凭证裁决。受保护路由由框架调用认证适配器，适用的安全检查全部通过后才进入模块专属链和业务处理。认证适配器返回裁决及安全上下文，协议边界负责生成响应，业务不接触原始凭证或认证仓储。公开路由仍经过适用的公共步骤。模块专属链互不影响，不提供绕开公共安全链的运行入口。
- 业务处理返回结果，不能先自行提交响应。仅受保护业务成功后尝试记账；成功响应不以记账事务成败为条件。安全拒绝按实际裁决上报一次，响应写出失败不重新裁决或重做业务。退出不计作普通业务活动。

### 1.2 登录、访问、换发与退出

```mermaid
sequenceDiagram
    participant C as 管理端客户端
    participant H as 框架与认证协议适配
    participant A as 认证应用与领域
    participant M as 权威数据库
    participant F as 飞书或模拟飞书
    C->>H: 发起登录
    H->>A: 创建登录尝试
    A->>M: 提交尝试与短期凭据摘要
    M-->>A: 确认提交
    H-->>C: 返回授权地址与短期登录凭据
    C->>F: 打开授权地址
    F-->>C: 浏览器回跳携带授权结果和状态
    C->>H: 在同源客户端提交回跳结果
    H->>A: 转交状态、短期凭据与回跳字段事实
    A->>M: 校验并独占消费有效尝试
    alt 有效且含授权码
        A->>F: 在事务外兑换并核验身份
        F-->>A: 返回身份核验结果
        A->>M: 读取当前准入并原子提交会话、初始刷新证据与成功审计
        alt 签发提交可信
            H-->>C: 写会话凭据并返回双令牌
        else 身份、准入或提交失败
            H-->>C: 返回契约拒绝，不发凭证
        end
    else 回跳无效或用户拒绝
        H-->>C: 按契约拒绝，不兑换、不建会话
    end
```

| 用例 | 裁决与对外结果 |
| --- | --- |
| 登录发起和完成（`BR-02`、`BR-05`） | 尝试有固定 10 分钟截止，短期 Cookie 与 `state` 匹配且一次性消费；满 10 分钟无效。合法用户拒绝不兑换；不使用客户端声称的主体。通用 JSON 语法/字段类型错误为 `1001`。认证适配在解码可能丢失信息前提取回跳字段存在性及类型，按 ProtoJSON 将显式 `null` 归为未设置；合法 JSON 中两个 `oneof` 成员同为字符串由登录规则裁定 `1101`，不得被通用解码误判为 `1001`，不调用飞书、不发凭证、不清无关会话 Cookie。合格回跳先确认消费，飞书核验失败后重新发起。只有核验身份、当前名单允许且成功审计与会话提交可信，才发会话 Cookie 和双令牌。 |
| 受保护访问（`BR-03`、`BR-05` 至 `BR-07`、`BR-10`） | 用 Cookie 定位权威会话，核对授权最新状态、代次、主动终止及空闲/硬截止，再按显式 Bearer JWT 的可信证据校验用途、绑定和期限；读与写都走同一链。撤权提交获确认后新发起的请求不得使用旧授权；重新授权不能复活旧会话。有效会话的访问令牌截止为 `1303`，保留 Cookie；提前刷新不废止未到期的旧访问令牌。业务成功才尝试推进活动，未确认写入时仍返回原成功响应。 |
| 刷新（`BR-08` 至 `BR-10`、`BR-12`） | 专用入口要求 Cookie 和显式不透明刷新令牌，不要求 Access Token。先处理 Cookie/会话无法确认及当前准入、代次、主动终止；所需权威证据无法可信读取时不放行。已核验同一会话且到令牌自然截止，返回 `1403`；否则会话已达空闲或硬截止，返回 `1203`，缺失（含显式 `null`）、未知或错绑刷新令牌也不改变该结果。`1403` 和 `1203` 均清涉事 Cookie，不轮换、不判重放。仍有效的会话才适用 `1401`/`1402` 或确认的未到期同会话轮换历史 `1404`；凭证错误不清有效 Cookie。正常轮换只在同一会话发新双令牌，不推进活动或硬截止；确认重放即独立触发仅报告重放事实的告警，并只尝试终止涉事会话；无法确认终止则返回 `1502`、不清 Cookie，不取消告警。无法确认重放则不发重放告警。 |
| 退出（`BR-04`、`BR-12`） | 复用访问裁决，在短事务内重新核对安全事实并结束本会话；可信确认终止后返回成功并清对应 Cookie。无效凭证不能终止其他会话；同会话的各标签页失效，其他独立会话不受影响。单纯审计失败不阻止可执行的退出。 |
| 安全记录（`BR-11`、`BR-12`） | 记录登录、刷新、退出、确认重放及适用的安全链拒绝；普通成功业务不逐条审计。只保存请求标识、时间、类型、结果、适用错误码、已核验主体及适用会话 ID；不输出原始令牌、Cookie、回跳参数、秘密或敏感 URL。自然过期是普通拒绝，审计失败只触发审计故障告警。 |

```mermaid
stateDiagram-v2
    state "有效" as Active
    state "已过期" as Expired
    state "已退出" as LoggedOut
    state "已撤权" as Revoked
    state "因重放下线" as ReplayEnded
    [*] --> Active: 准入获准且签发与审计确认提交
    Active --> Active: 成功记账或正常轮换
    Active --> Expired: 达到空闲截止或硬上限
    Active --> LoggedOut: 退出提交成功
    Active --> Revoked: 撤权提交成功
    Active --> ReplayEnded: 确认重放且下线提交成功
    Expired --> [*]
    LoggedOut --> [*]
    Revoked --> [*]
    ReplayEnded --> [*]
```

过期和撤权由可信事实推导，不额外写结束原因。会话与其刷新令牌共用固定硬截止；活动只能单调推进空闲计时，刷新和迟到记账不能复活终态。已轮换令牌的保留证据不是可用凭证，缺证不能推定重放。

## 2. Protobuf、配置与存储契约

### 2.1 HTTP 与数值错误码

拟用 `deployments/proto/auth.proto` 定义 `platformgm.auth.v1`，生成到 `common/pb/auth.pb.go`。使用 HTTP + ProtoJSON，不提供 gRPC。JSON 输出为 `snake_case`；错误枚举输出数值，`uint64` 时间输出十进制字符串；空消息的成功响应为 `{}`。HTTP 状态、Cookie 和头不入业务消息。

| POST 路由 | Req → Rsp（成功均为 `200`） | 凭据 |
| --- | --- | --- |
| `/api/v1/auth/feishu/start` | `StartFeishuLoginReq` → `StartFeishuLoginRsp` | 无登录要求；设置短期登录 Cookie。 |
| `/api/v1/auth/feishu/complete` | `CompleteFeishuLoginReq` → `CompleteFeishuLoginRsp` | 短期登录 Cookie + `state`；成功发放会话 Cookie。 |
| `/api/v1/auth/refresh` | `RefreshTokenReq` → `RefreshTokenRsp` | 会话 Cookie + 请求体刷新令牌。 |
| `/api/v1/auth/logout` | `LogoutReq` → `LogoutRsp` | 会话 Cookie + 显式 Bearer JWT。 |

| Proto3 消息 | 字段（名称：类型 = 编号） |
| --- | --- |
| `StartFeishuLoginReq`、`LogoutReq`、`LogoutRsp` | 无字段。 |
| `StartFeishuLoginRsp` | `authorization_url: string = 1`。 |
| `CompleteFeishuLoginReq` | `state: string = 1`；`oneof provider_result` 中 `code: string = 2` 或 `provider_error: string = 3`，按 ProtoJSON 将 `null` 视为未设置，恰好设置一项且非空；后者只接受 `access_denied`。 |
| `CompleteFeishuLoginRsp`、`RefreshTokenRsp` | `tokens: TokenPair = 1`。 |
| `RefreshTokenReq` | `refresh_token: string = 1`；缺失（含显式 `null`）或空字符串按刷新裁决顺序处理，非 `null` 的类型错误按通用格式处理。 |
| `TokenPair` | `access_token: string = 1`、`refresh_token: string = 2`、`access_expires_at: uint64 = 3`、`refresh_expires_at: uint64 = 4`。 |
| `ErrorRsp` | `error_code: ErrorCode = 1`、`request_id: string = 2`、`message: optional string = 3`。 |

`ErrorCode` 以 Protobuf 定义为唯一数值来源。以下省略 `ERROR_CODE_` 前缀；`UNSPECIFIED = 0` 不用于拒绝。会话状态的优先级依[需求基线 §5.3](01-requirements-baseline.md#53-错误与-cookie-处置)，HTTP 适配层只映射用例裁决，不重做判断。

| HTTP | 枚举项 | Cookie 处置 |
| --- | --- | --- |
| 400 | `1001 INVALID_REQUEST`、`1101 OAUTH_CALLBACK_INVALID` | 不改已有会话 Cookie。 |
| 401 | `1102 OAUTH_AUTHENTICATION_FAILED`、`1201 SESSION_REQUIRED` | 不改或无需清理。 |
| 403 | `1103 ACCESS_DENIED` | 拒绝访问或刷新时清涉事已撤权会话 Cookie；登录拒绝不清无关会话。 |
| 401 | `1202 SESSION_INVALID`、`1203 SESSION_EXPIRED` | 清涉事 Cookie。 |
| 401 | `1301 ACCESS_TOKEN_REQUIRED`、`1302 ACCESS_TOKEN_INVALID`、`1303 ACCESS_TOKEN_EXPIRED`、`1401 REFRESH_TOKEN_REQUIRED`、`1402 REFRESH_TOKEN_INVALID` | 保留有效 Cookie。 |
| 401 | `1403 REFRESH_TOKEN_EXPIRED`、`1404 REFRESH_TOKEN_REUSED` | 清涉事 Cookie；仅 `1404` 涉及重放下线，其终止须可信确认。 |
| 503 | `1501 AUDIT_UNAVAILABLE`、`1502 AUTH_DEPENDENCY_UNAVAILABLE` | 不发新凭证；不因留存或临时核验故障清除已有有效 Cookie。 |

两类 Cookie 使用不同凭据，均 `Secure`、`HttpOnly`、`SameSite=Lax`；清理按原作用域。Cookie 属性不代替服务端有效性裁决。访问凭证取自 Bearer 头，签名、用途和绑定核验后的事实交给领域；刷新值不用于此入口。时间用单一服务端判定时点，`now >= expires_at` 即到期，无宽限：登录尝试 `600000` ms，空闲 `1800000` ms，访问 `28800000` ms，硬截止 `691200000` ms，刷新证据在硬截止后额外保留 `86400000` ms。JWT 的 `iat`、`exp` 是 Unix 秒，访问截止响应取可信 `exp × 1000`。刷新响应取本次登录固定截止。

### 2.2 MySQL 与独立存储消息

`deployments/proto/auth_storage.proto` 定义 `platformgm.auth.storage.v1`，生成到 `common/pb/auth_storage.pb.go`。两份源文件以源路径相对方式生成到同一个 Go 包 `platform-gm/common/pb`；存储消息仅引用接口文件定义的共享错误枚举，不引用 HTTP Req/Rsp。字段类型、编号、枚举编号及可空语义依[基线存储契约](01-requirements-baseline.md#62-独立-protobuf-存储与-mysql-字段)，迁移按下表逐列映射。无记录、非法持久化值、读写故障与并发未命中分别识别，不以 ORM 零值代替。已发布字段或枚举值不得重编号或复用，删除时保留原编号和名称。

| 消息 → 表 | 字段与数据库约束 |
| --- | --- |
| `AuthorizationGrantRecord` → `auth_grants` | `subject(1)` 展开 `feishu_app_id`、`feishu_open_id`，联合主键；`allowed(2)`、`grant_generation(3)`，代次非零、不复用；撤权保留记录。 |
| `OAuthLoginAttemptRecord` → `auth_oauth_login_attempts` | `state_digest(1)` 主键、`login_cookie_digest(2)`、`redirect_uri(3)`（`VARCHAR(2048)`）、`expires_at(4)` 清理索引、`used_at(5)` 可空。 |
| `SessionRecord` → `auth_sessions` | `session_id(1)` 主键、`cookie_digest(2)` 唯一、`subject(3)`、`grant_generation(4)`、`login_at(5)`、`last_activity_at(6)`、`absolute_expires_at(7)` 清理索引、`current_refresh_digest(8)`、`ended_at(9)` 可空、`end_reason(10)`。只有退出或重放下线记录结束时间与原因。 |
| `RefreshTokenRecord` → `auth_refresh_tokens` | `token_digest(1)` 主键、`session_id(2)` 会话索引、`issued_at(3)`、`expires_at(4)` 截止索引、`rotated_at(5)` 可空。当前刷新指针须能还原同会话、同截止、未轮换的证据。 |
| `SecurityAuditRecord` → `auth_audit_events` | `event_id(1)` 主键、`request_id(2)` 追溯索引、`occurred_at(3)` 清理索引、`event_type(4)`、`result(5)`、`error_code(6)` 可空、`subject(7)` 未核验时双列同为空、`session_id(8)` 可空；不随会话删除。 |

`FeishuSubjectKey` 的字段分别是 `feishu_app_id: string = 1` 和 `feishu_open_id: string = 2`；SQL `VARBINARY(255)` 精确比对原字节。摘要为 `bytes` / `BINARY(32)`，服务生成的会话、请求和事件 ID 为小写 UUID / `CHAR(36)`。时间和代次为 `uint64` / `BIGINT UNSIGNED`，可选时间对应 SQL `NULL` 而不是 `0`；布尔值为 `BOOLEAN`，状态/类型枚举为 `TINYINT UNSIGNED`，可选错误码为 `INT UNSIGNED`。结束原因、事件类型/结果和 `SecurityAlert` 合同使用基线枚举和编号。告警是脱敏输出消息，不存为表。

首建使用 `deployments/migrations/00001_create_auth_tables.sql`（实施前确认该编号仍未使用，有新增迁移时顺延），从仓库根由 `scripts/migrate.ps1` 显式执行；不在启动时自动迁移。仅建立基线五表及相应索引和约束，使用 InnoDB，不设跨聚合级联。已执行的 SQL 不修改。无存量认证数据回填。尝试可在到期后由运维清理，会话及刷新证据须满足额外保留窗口，授权代次不清理，审计由运维独立保留。本期无 Redis 键、字段、TTL 或 Redis 故障回退，无新增 Outbox 或告警存储。

### 2.3 运行配置

`internal/config/config.go` 负责加载、类型校验和环境注入，`deployments/local/`、`deployments/develop/`、`deployments/release/` 各按同一分组使用 `config.yaml`，示例使用 `config.example.yaml`。本机真实配置、真实秘密不提交。

| 配置键 | 校验与交给谁 |
| --- | --- |
| `server.public_origin` | 必填，无默认值，仅 HTTPS 源；用于校验回跳同源。 |
| `auth.feishu.app_id`、`auth.feishu.redirect_uri` | 必填，无默认值；固定 HTTPS 回跳与公开源同源，最长 2048 字符，客户端不可覆盖；交飞书适配器。 |
| `auth.feishu.app_secret` | 必须经环境注入，无默认值；仅飞书适配器使用，不输出值。 |
| `auth.jwt.signing_key` | 必须经环境注入，无默认值；仅凭证适配器使用，启动验证能用于签发/核验。 |
| `database.dsn` | 必须经环境注入，无默认值；组合根用于建立权威 MySQL 连接，不写入日志。 |

缺失或不合法拒绝启动。固定时限、审计强制性和默认安全链不是部署可关闭的选项。生产告警接收方式仍按 `Q-01` 核实，不在本设计新增配置契约。

## 3. 仓库目录落位与依赖方向

下表是后续实现的目标落位，本轮只创建本文。

| 路径 | 职责 |
| --- | --- |
| `cmd/platform-gm/main.go`、`internal/bootstrap/server.go` | 薄入口与组合根；组装配置、连接、认证钩子、路由、时钟和告警接收边界；关闭时先停止接入并排空按服务生命周期跟踪的 I/O，再释放连接。 |
| `framework/handler/routes.go`、`framework/handler/protojson.go`、`framework/handler/security.go` | 受限注册、通用编解码与公共链执行。普通模块不可获得认证专用装配能力。框架只依赖 Gin/Protobuf 运行库等通用依赖，不导入 `internal/` 或 `common/pb/`；不硬编码 Cookie、凭证或业务错误。 |
| `internal/auth/routes.go`、`internal/auth/handlers.go` | 四条固定认证路由、凭据提取、用例输入输出映射与项目错误响应；刷新例外只在组合根针对固定入口装配，不按路径前缀自动豁免。 |
| `internal/auth/domain/login.go`、`access.go`、`grant.go`、`session.go`、`access_token.go`、`refresh.go`、`rotation.go`、`lifetime.go`、`audit.go` | 分别存放登录、访问、授权、会话、访问期限、刷新准入、轮换、硬期限、脱敏安全事实；后一列裸文件名均在同一领域目录。 |
| `internal/auth/application/ports.go`、`internal/auth/application/service.go`、`internal/auth/application/outcome.go` | 定义所需端口、编排用例与事务、裁决结果可否交付。 |
| `internal/auth/infrastructure/mysql/store.go`、`internal/auth/infrastructure/mysql/mapping.go` | 权威读写、事务及存储消息与 SQL 行转换。组合根复用现有 MySQL 连接能力，不改连接池；具体认证 SQL 不进入共享库。 |
| `internal/auth/infrastructure/feishu.go`、`internal/auth/infrastructure/credentials.go`、`internal/auth/infrastructure/alerts.go` | 上游身份核验、后台凭证生成与核验、独立告警。 |
| `scripts/generate_proto.ps1`、`scripts/migrate.ps1` | 可重现生成两份消息及显式执行增量迁移；从根运行，执行失败返回非零，不输出秘密。 |
| `framework/handler/routes_test.go`、`internal/auth/test/http_test.go` | 进程内实际路由和认证入口验证；两个最小模块只在测试中存在。领域、应用和映射的表驱动单测与被测包相邻。 |
| `go.mod`、`go.sum`、`README.md` | 实施时在根模块维护必要依赖和运行说明，不新开子模块。现有通用连接和错误库不改造。 |

```mermaid
flowchart LR
    E[薄启动入口] --> B[组合根]
    B --> F[框架接入与安全链执行 BR-01]
    B --> H[认证协议适配]
    B --> I[认证基础设施适配]
    B --> A[认证应用 BR-12]
    H --> F
    H --> A
    H --> P[项目接口生成物]
    I --> A
    I --> D[认证领域 BR-02 至 BR-11]
    I --> S[项目存储生成物]
    A --> D
    F -.->|运行时调用注入的认证钩子| H
```

实线指向源码依赖，虚线不代表反向导入。`framework/` 和 `internal/` 位于根目录且平级；业务模块只使用公开注册接口，不访问其他模块的表、私有包、全局注册变量或 `init()` 装配。领域依赖标准库及自身稳定类型，应用不依赖 Gin、Protobuf 生成物或具体存储。配置和驱动只在外层，装配由组合根统一完成。不为凑层数建空目录。

## 4. 领域架构与并发事务设计

### 4.1 模型、端口和双向映射

| 规则 | 唯一裁决载体 |
| --- | --- |
| `BR-01` | 通用路由声明与默认安全链策略。 |
| `BR-02` | 登录准入策略和一次性登录尝试聚合。 |
| `BR-03` | 纯访问策略，供普通保护路由和退出复用。 |
| `BR-04` | 会话根的退出迁移。 |
| `BR-05` | 当前授权事实策略，运维是授权写入方。 |
| `BR-06` | 会话根的空闲判断与活动迁移。 |
| `BR-07` | 访问凭证期限值对象。 |
| `BR-08` | 刷新准入策略，负责拒绝优先级。 |
| `BR-09` | 会话根内刷新证据实体与轮换迁移。 |
| `BR-10` | 会话与刷新凭证共用的固定期限值对象。 |
| `BR-11` | 脱敏安全事实工厂。 |
| `BR-12` | 应用层签发与保护结果确认策略。 |

尝试聚合由状态摘要标识；会话聚合由会话 ID 标识，经根修改其活动、终止或刷新指针和证据。授权是读取的不可变事实，成功审计是独立记录，不为每张表建立聚合。应用定义工作单元、尝试/会话访问、当前授权读取、审计追加、飞书身份、凭证生成/核验、时钟和独立告警端口；仅交接领域对象、标识、证据及标准库类型。事务绑定同一权威执行器，不跨事务复用执行器或回到通用连接池。时钟和随机源由组合根注入，领域不读全局状态、配置或系统时钟。

- 协议双向：HTTP Req/Rsp、头、Cookie ↔ 认证适配器 ↔ 用例命令/结果；适配器只提取输入并映射输出，项目错误码取生成枚举。认证失败原因不透传外部或存储错误。凭证的原始值仅进入必要适配和响应；领域处理摘要及可信证据。
- 存储双向：领域根经方法产出快照 ↔ Storage Protobuf ↔ 同名 SQL 列。按需重建会话、当前刷新证据和本次涉事证据，不加载全量历史；检查主体、代次、摘要长度、标识、时间因果、固定截止、结束原因配对、当前指针归属和轮换时点。合法历史终态可加载；契约窗口内异常数据不能伪装成合法缺证据，不能用于放行。运维合法清理后的缺失按基线处理。

### 4.2 锁序、提交与副作用

采用权威 MySQL 的 InnoDB 短行锁事务，而不是先读取快照再靠应用内锁串行。条件更新可在维持同一权威读取和提交语义时作为实现替代，但首版不以零更新行推定重放，不加版本字段或分布式锁。统一顺序为授权主体 → 当前会话 → 涉事刷新证据 → 成功审计；登录尝试单独加锁提交。授权需协调写入时按组合主键作共享当前读，与运维同源写入协调；Cookie 摘要先定位后在锁内复核，不以定位结果授权。不会因另一个会话的错绑凭证而锁或改它。获取本次所需的锁和权威事实后采样判定时刻；不跨飞书 HTTP、业务处理或告警调用持锁。

| 用例 | 同事务/并发保护 | 提交、失败与外部动作 |
| --- | --- | --- |
| 发起尝试 | 生成短期随机材料，以 `state_digest` 唯一键新建尝试。 | 可信确认后返回授权地址和短期 Cookie；无法确认不发。 |
| 消费尝试 | 按状态摘要锁定行，核对未使用、未到期、Cookie 绑定后消费。 | 确认消费后方可兑换，飞书在事务外调用。兑换/签发失败不回退消费，不重试一次性兑换。 |
| 登录发放 | 另起事务当前读授权，建立独立会话与首枚刷新证据，追加成功审计。 | 仅同一提交可信才发会话 Cookie 和双令牌；凭证可在内存准备，不提前输出。 |
| 受保护访问与活动 | 用短读裁决先确认安全状态，释放事务再跑业务。成功结果出来后单独短事务按统一锁序复核最新授权、会话、截止和单调性。 | 不在业务事务里记活动。已确认未写则维持原截止；不明则以后按权威记录裁决；不重做成功业务、不改其响应、不事后补记复活。 |
| 正常刷新 | 会话行锁串行化，旧证据轮换标记、新证据、新指针及成功审计原子提交。 | 后到请求重新读可信结果；多次并发提交同一令牌至多一次成功。成功后丢响应不改变轮换事实，不能自动拿旧令牌当幂等重试。 |
| 退出与重放下线 | 复核并仅写当前会话终止事实；下线不以审计可写为前提。 | 终止可信后清 Cookie；写入失败或提交不明时返回 `1502` 且不清 Cookie。已确认重放则独立触发告警，不以下线提交成功为前提，不表述下线结果；正常留存和审计故障告警独立。 |
| 已成立的拒绝与告警 | 拒绝不依赖留存；独立安全记录尽力追加。 | 已成立拒绝不改码；事务离开后调度脱敏告警；重放告警不等成功提交，只以可信的重放事实为前提。保护结果不等外部送达。测试接收方须实际收到，不用发送调用替代送达证据。 |

登录及刷新是以明确需求为依据的原子审计例外，不采用 Saga 或补记代替成功审计。确认仅审计失败且确认没有成功提交时是 `1501`：不激活新会话凭证或消耗原有效刷新令牌。权威依赖不可用或提交结果不明是 `1502`，除非从权威状态获得本次原子结果的正面证据；不能把回读暂时无记录当回滚，也不重新发起未确认的状态写入。已确认本地回滚的可重试冲突才允许限次重新读取和裁决，不重复飞书兑换或业务。退出/重放结果未知不能用删除 Cookie 冒充可信服务端失效。独立告警允许重复，不引入 Outbox 或生产可靠投递承诺。

### 4.3 验证边界

后续按 `AC-01` 至 `AC-12` 追溯：纯领域表驱动验证状态与边界，进程内 Gin 验证两个测试模块、接口和无副作用拒绝，应用端口替身与受控时钟验证并发交错、事务结果分类、回写失败与真实测试接收方告警。以同步屏障而非固定休眠制造竞争；对拒绝同时断言未发生禁止的写入、发布或外部调用。按已有基线明确区分模拟证据与真实 MySQL 锁、提交可见性/故障切换、真实飞书和生产告警送达；后者保持 `Q-01`、`Q-02` 的部署核实范围，不在本文登记验收。
