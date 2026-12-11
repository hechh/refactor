# 变更提案（Proposal）

> 本提案只消费已固化的 [01-requirements-baseline.md](01-requirements-baseline.md)，不补做需求分析，也不进入 DDD。需求基线中的 `R-xx`、`K-xx`、`BR-xx`、`AC-xx`、`S-xx`、`D-xx` 编号保持不变。

## Why

- **变更背景与目标**：为管理后台提供一个可复用的框架底座，让新增业务模块不需要重复实现路由接入、统一请求/响应、公共安全校验、组件生命周期和 HTTP 启停；模块只声明自己的路由、Req/Rsp、处理函数和专属中间件。第一版用本地 auth 模块（注册、登录、登出、刷新、当前用户）验证底座，不接飞书、不接 MySQL/Redis。

## What Changes

- **核心交付物**：
  - 框架底座：`Handler[R, T]` + `IRsp`、`pbtool` 生成 `SetErrorRsp`、统一 ProtoJSON 信封、Public/SessionOnly/Protected 三档安全链、公共中间件、组件生命周期、HTTP 传输、路由注册与启动封存。
  - 本地 auth 模块：`POST /api/v1/auth/register`、`POST /api/v1/auth/login`（Public）；`POST /api/v1/auth/logout`、`POST /api/v1/auth/refresh`（SessionOnly）；`GET /api/v1/auth/me`（Protected）。
  - 安全能力：Cookie 会话 + access JWT + refresh HttpOnly Cookie + 每会话 HMAC key；timestamp + nonce 防重放；业务 API 必须显式 Bearer；F5 后 SPA 调 refresh 恢复。
  - 验收：`go test -race ./...` + 可执行端到端脚本（注册 → 登录 → `/me` → refresh → logout）。
- **交付范围（`R-xx`）**：
  - `R-01` 框架路由与处理契约（Handler/IRsp/pbtool）。
  - `R-02` 公共中间件（限流、追踪、恢复、访问日志）。
  - `R-03` 固定安全链（三档、准入闸门、启动核对）。
  - `R-04` 模块扩展与隔离（模块独立路由/中间件，生产只留 auth 模块）。
  - `R-05` 组件生命周期（正序启动、失败回滚、信号、逆序关闭）。
  - `R-06` HTTP 传输与服务器生命周期。
  - `R-07` 本地 auth 模块（注册/登录/登出/刷新/`/me`）。
  - `R-08` 安全要求（防篡改、防重放、Bearer 双令牌、Cookie 会话）。
  - `R-09` 第一版交付与验收（测试 + 端到端脚本）。
  - `R-10` 第一版存储约束（正式契约 + 进程内实现，不接 MySQL/Redis、不写迁移）。
- **非目标（Out of Scope）**：
  - 飞书 OAuth、第三方登录、外部身份绑定、租户隔离。
  - 管理员踢下线、会话列表、RBAC、角色/资源权限、账号停用/启用接口。
  - MySQL/Redis 生产存储实现、迁移、连接组件、真实生产部署。
  - 前端页面、SPA 工程、浏览器自动化联调。
  - gRPC、WebSocket、文件上传/下载、流式响应。
  - 安全审计、指标导出、告警、多实例部署、跨源 CORS、TLS 终止。
  - 密码找回/修改、邮箱/手机验证、验证码、开放注册审批流。
- **已确认的关键取舍**（详见 `01` 的 `S-01..S-14`、`D-01..D-13`）：
  - 凭证模型选 A：会话 Cookie + access/HMAC 内存 + refresh HttpOnly Cookie；F5 后可静默恢复。
  - refresh 严格单次轮换；重放撤销当前会话，客户端不自动重试。
  - Public / SessionOnly / Protected 三档固定链；模块中间件只能追加。
  - 第一版进程内存储；生产目标为 Redis 安全状态 + MySQL 用户，待生产适配时验证。
  - access 15 分钟、session idle 30 分钟、absolute 8 小时；refresh 不推进 idle。
  - 第一版 HS256；同源 SPA、不开放 CORS；错误按 HTTP 状态 + `code/msg` 输出。

## Impact & Risks

- **业务与技术风险（`K-xx`，完整字段见 `01` §1.6）**：

| 编号 | 风险摘要 | 处理方向 |
| --- | --- | --- |
| K-01 | refresh 是 cookie-only 认证端点，与“Cookie 不能独立调用业务 API”的边界 | SameSite/Origin/自定义头/轮换缓解 + 安全评审 |
| K-02 | 上下线只到本人登出，无管理员踢下线 | 接受；RBAC 后补 |
| K-03 | 注册默认开放，生产误开风险 | 生产默认关闭 + 发布检查 |
| K-04 | XSS 可窃取内存 access/HMAC | 接受为非目标；CSP 后续 |
| K-05 | 无审计/指标/告警 | 接受；后续变更补 |
| K-06 | 密钥管理/refresh 重放范围未定稿 | 安全评审 Q-04/Q-06/Q-12 |
| K-07 | `pbtool` 依赖 `Code`/`Msg`，CI 不跑生成会启动失败 | 生成脚本 + CI 失败即构建失败 |
| K-08 | ProtoJSON `code=0`/`int64` 字符串/Rsp 字段漂移 | 字节级断言 AC-02/03 |
| K-09 | 错误优先级/`pkg/uerror -1` 映射 | 已补 §5.1.4.1；测试覆盖 |
| K-10 | HMAC body 只能读一次；Content-Type 严格 | 缓存 body + 明确规则 + AC-02/08 |
| K-11 | 时钟偏差/客户端时钟错误 | NTP + 服务端时间 + 边界测试 |
| K-12 | 登录/注册 CSRF/会话固定/旧会话残留 | 服务端生成 sid、application/json + 无 CORS、可选 Origin |
| K-13 | 框架/业务边界（不能 import `pb/` 或做业务裁决） | 设计阶段明确机制/策略边界 |
| K-14 | 工作树无 `go.mod`/旧代码已删 | 实施创建 `go.mod`；不恢复旧代码 |
| K-15 | 零增量会使框架的长期行为缺少主规格；模板示例不应被当作实际路径 | 补框架能力增量；落位以实际工作树和路径契约核对 |
| K-16 | 进程内存储单实例/重启丢失 | 第一版接受；生产验证 |
| K-17 | 进程内限流单实例；refresh/me 未限流 | 第一版接受；生产 Redis 限流 |
| K-18 | 生产 Redis/MySQL 原子性/HA 未验证 | 生产前真实存储 + 故障注入 |
| K-19 | 同源/反代改写会破坏 Cookie/Origin/HMAC | 同源部署；反代保留原始目标 |
| K-20 | 安全 Cookie 前缀与本地 HTTP 测试限制；无前端浏览器证据 | TLS httptest 或测试 Cookie 配置；脚本证据 |
| K-21 | 模块隔离只用测试假模块证明 | 接受；AC-01 覆盖 |
| K-22 | refresh 并发/响应丢失可能被当重放 | 严格轮换 + 客户端单飞 + 不自动重试 |
| K-23 | 旧文档/旧实现与新设计冲突 | 旧文档标 superseded；不恢复旧代码 |
| K-24 | 无 SLA/容量；bcrypt/collation 默认值 | 第一版接受；生产前评审/压测 |

- **契约与存储兼容影响**：
  - **Protobuf 兼容**：本变更为首版接口，没有已发布消费方；字段编号固定、不复用，删除字段用 `reserved`，枚举保留 0；JSON `snake_case`；`int64` 输出字符串；未知字段拒绝。`ErrorCode` 新增 `1804`，后续只增不改。
  - **数据库迁移**：第一版不写 `assets/migrations/`、不建表；`01` §5.3 的 `auth_users` DDL 与 Redis Key/TTL 是生产目标契约，不是已执行迁移。若生产改选 MySQL 存会话（Q-01），需补迁移与行锁设计。
  - **跨模块公开契约影响**：`framework/` 保持业务无关，不 import `pb/`、`internal/`、`common/mysql`、`common/redis`；auth 模块是唯一生产模块；模块隔离由测试中的第二个假模块证明；模块之间不共享路由表、不直连对方表、不使用全局变量或 `init()` 注册。
  - **存量影响**：无已发布接口、无既有规格、无存量认证数据；旧 `pb/` 重新生成；旧文档 superseded；`pkg/uerror` 的 `-1` 内部码映射到新 enum，`pkg/database`/`pkg/redispool` 第一版不使用、不改变公开行为。
  - **Spec 覆盖**：通过 [admin-http-framework 增量](specs/admin-http-framework/spec.md) 固化路由注册、安全链与响应行为（K-15）；不使用 `skip_specs`。

## Scope Guardrails

- **目录与依赖边界**：
  - `framework/` 只放业务无关机制；禁止 import `pb/`、`internal/`、`common/mysql`、`common/redis`。
  - `internal/<module>/` 放业务实现；auth 模块的 routes/handlers/service/存储实现按项目规范落位；不把业务规则放进 `framework/` 或 `common/`。
  - `pb/` 只放生成物，不手写；`tools/pbtool/` 放生成工具；`assets/proto/` 是契约唯一来源；`assets/scripts/` 放生成/验收脚本；`assets/migrations/` 第一版不新增。
  - 不新增空目录；没有实际内容的目录不创建。
- **耦合禁令**：
  - 不跨模块直连数据库表或 Redis 键；不通过全局变量/`init()` 注册表耦合；组合根显式装配并注册生命周期组件。
  - 模块中间件只能追加在安全链之后，不能重排/删除公共阶段；业务路由默认受保护，公开必须显式声明。
  - 不把 session/refresh/nonce 的实现塞进 `framework/`；框架只定义通用安全行为，业务事实在 auth 模块。
- **范围守卫**：
  - 本变更只做 `01` 的 `R-01..R-10`；飞书、RBAC、MySQL/Redis、前端、gRPC、审计/指标均不在本变更。
  - 需要扩大范围（例如第一版必须管理员踢下线、真实 MySQL/Redis、前端联调）时，先回到需求分析补充 `BR/AC`，不在实施中静默扩张。
  - 生产部署/存储/密钥参数按 `01` 的 `Q-01/Q-02/Q-05/Q-06/Q-07/Q-10` 确认后再定；第一版用默认值推进并保留证据。
- **验收预期**：`go test -race ./...` 全绿 + 端到端脚本（注册 → 登录 → `/me` → refresh → logout，带 cookie jar）；具体验收证据在 `acceptance.md` 统一登记，本提案不宣称测试已通过。
