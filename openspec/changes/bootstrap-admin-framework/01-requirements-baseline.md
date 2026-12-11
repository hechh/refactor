# 管理后台框架底座：需求与契约基线

<!-- req-status: confirmed -->
<!-- req-confirmation: 2026-12-11 开发人员选择确认本版基线并继续实施，含 D-14 和第一版默认值；同日启动局部复核后独立确认 D-15/D-16，并选择继续实施 -->
<!-- req-start: 2026-12-11 开发人员选择明确启动局部需求分析，仅复核 refresh Cookie 契约；同日再次明确启动局部需求复核，仅核对 JWT 偏差和存储消息名 -->
<!-- ddd-selection: disabled -->

- **变更**：`bootstrap-admin-framework`
- **分析深度**：完整六阶段分析。依据：本次从零定义框架公共契约、本地 auth 接口、安全协议、业务配置与存储数据结构，首次引入 Protobuf 错误码和持久化记录，不属于局部实现优化。
- **基线来源**：本次 Explore 问答确认的范围与默认值，以及仓库现行规范（`AGENTS.md`、`.agents/rules/项目规范.md`、`.agents/rules/需求分析规范.md`）和 `openspec/config.yaml`。工作树中已删除的旧实现、旧文档和旧变更不作为本基线。
- **状态**：六阶段需求分析已完成，本文为第一版需求基线；未决项见 §6；未决项不阻塞第一版，但会影响生产落位或默认值微调。

## 1. 背景目标、范围与风险

### 1.1 业务目标

为管理后台提供一个可复用的框架底座：新增业务模块时，不需要重复实现路由接入、统一请求/响应、公共安全校验、组件生命周期和 HTTP 启停；模块只声明自己的路由、Req/Rsp、处理函数和专属中间件。第一版用一个本地 auth 模块（注册、登录、登出、刷新、当前用户）验证底座，不接入飞书，不接 MySQL/Redis。

### 1.2 纳入范围（In Scope）

- **[R-01] 框架路由与处理契约**：模块通过统一入口声明 HTTP 方法、路径、安全档位、Req/Rsp、处理函数和专属中间件；框架提供 `Handler[R, T]`、`IRsp` 和统一响应封装；`pbtool` 为所有 `XxxRsp` 生成 `SetErrorRsp`。
- **[R-02] 公共中间件**：限流、链路追踪、异常恢复、访问日志、会话状态、请求签名、防重放、认证。
- **[R-03] 固定安全链**：业务 API 默认受保护；Public / SessionOnly / Protected 三档固定顺序；模块只能追加自己的中间件，不能重排、漏挂或关闭公共安全链。
- **[R-04] 模块扩展与隔离**：每个模块可独立注册路由和专属中间件；模块之间不共享路由表，不串中间件；生产第一版只保留 auth 模块。
- **[R-05] 组件生命周期**：组件注册、正序初始化、失败回滚、信号监听、逆序关闭和超时控制。
- **[R-06] HTTP 传输与服务器生命周期**：监听同步确认、超时配置、优雅关闭、致命退出上报。
- **[R-07] 本地 auth 模块**：`POST /api/v1/auth/register`、`POST /api/v1/auth/login`（Public）；`POST /api/v1/auth/logout`、`POST /api/v1/auth/refresh`（SessionOnly）；`GET /api/v1/auth/me`（Protected）。
- **[R-08] 安全要求**：请求参数防篡改；timestamp + nonce 防重放和有效时间控制；业务 API 只接受显式 `Authorization: Bearer <JWT>`，Cookie 不能独立调用业务 API；access token + refresh token 双令牌；Cookie 会话控制上下线。
- **[R-09] 第一版交付与验收**：`go test -race ./...` 全绿；一个可执行的端到端脚本按“注册 → 登录 → `/me` → refresh → logout”跑通，并输出可复现证据。
- **[R-10] 第一版存储约束**：接口与存储契约按正式模块设计；第一版用进程内存储实现，不接 MySQL/Redis，不写迁移。

### 1.3 明确排除（Out of Scope）

- 飞书 OAuth 或任何第三方登录；第一版只做本地 username/password。
- 管理员踢下线、会话列表、RBAC、角色/权限、账号停用/启用管理接口。
- MySQL/Redis 生产存储实现、数据库迁移、连接组件、真实生产部署。
- 前端页面、SPA 工程、浏览器自动化联调。
- gRPC、WebSocket、文件上传/下载、流式响应。
- 完整架构说明或运维手册；README 按项目规范做最小更新。
- 安全审计、指标导出、告警、多实例部署、跨源 CORS、TLS 终止（由反向代理负责）。
- 密码找回、修改密码、邮箱/手机验证、验证码、开放注册的审批流。
- 账号唯一性的大小写不敏感、外部身份绑定、租户隔离。

### 1.4 参与者与权限边界

| 参与者 | 职责与权限 |
| --- | --- |
| 框架维护者 | 维护 Handler、IRsp、安全链、限流/追踪/日志/恢复、生命周期和 HTTP 传输契约。 |
| 模块开发者 | 声明本模块路由、Req/Rsp、处理函数和专属中间件；不能直接操作 HTTP 服务器，不能修改或删除公共安全链。 |
| 后台用户 | 注册、登录、刷新、登出、读取自己的当前信息；第一版没有角色和资源级权限。 |
| 运维 | 提供公开源、监听地址、超时、JWT/会话材料和 Cookie 配置；第一版不提供后台运维接口。 |
| 攻击者（威胁模型） | 可伪造/篡改请求、重放、跨站发起请求、窃取浏览器内凭证；不能读取服务端密钥、Redis/MySQL 或日志中的敏感原值。 |

### 1.5 非功能约束

- **安全**：Bearer 不能由 Cookie 替代；HMAC 覆盖方法、原始 path+query、Content-Type、body、Bearer、timestamp、nonce；防重放原子占用；安全环境中会话 Cookie 使用 `__Host-`、refresh Cookie 使用 `__Secure-`；均为 HttpOnly、Secure 且使用明确的 SameSite；日志和错误不泄露凭证、密钥、密码或内部错误原文。
- **可用性**：第一版单实例、进程内存储；重启后会话和 refresh token 失效；不承诺多实例和无损重启。
- **性能**：第一版不设时延、吞吐或容量 SLA；限流阈值和 bcrypt cost 是可配置默认值，不是生产容量结论。
- **可观测性**：每个请求有 request ID；可选 W3C trace ID；访问日志为结构化输出；异常恢复记录堆栈但只对客户端返回通用错误。
- **兼容性**：HTTP + ProtoJSON，同源 SPA；不开放跨源凭证 CORS；不提供 gRPC；首版接口未发布，允许在发布前调整，但发布后字段编号和枚举值不得复用。
- **可维护性**：`pb/` 只放生成物，不手写；`pbtool` 生成结果可重现；`assets/proto/` 是契约唯一来源；配置示例不含真实密钥。

### 1.6 风险与冲突清单（K-xx）

| K | 风险/冲突 | 关联 | 证据/概率 | 影响/消费方 | 阻塞? | 处置/确认/关闭 |
| --- | --- | --- | --- | --- | --- | --- |
| K-01 | refresh 是 Cookie-only 认证端点，与“Cookie 不能独立调用业务 API”的语义边界；若 SameSite/Origin/头被绕过可续期 | R-08；BR-06/09 | 用户已选 A；未验证；概率低-中（三道防线） | 续期凭证；安全/用户 | 否（已确认 A）；生产安全评审前是 | 缓解 + 安全评审；确认人：安全；关闭：评审/渗透通过 |
| K-02 | “上下线控制”只到本人登出，无管理员踢下线；与原始措辞期望可能有差 | R-07；BR-05/10 | 用户已选 A；已确认 | 产品/运维 | 否 | 接受；Q-10 再确认；RBAC 后补 |
| K-03 | 注册默认开放；生产误开可任意建号 | R-07；BR-10 | 设计默认；概率中 | 生产安全；运维 | 否（配置可关） | 缓解：生产默认关闭 + 发布检查；Q-07 |
| K-04 | XSS 可窃取内存 access/HMAC；HMAC 不防 XSS | R-08；BR-07/09 | 威胁模型；概率未知（取决于前端） | 用户会话；安全 | 否（明确非目标） | 接受；CSP 等部署措施后续；确认人：安全 |
| K-05 | 第一版无审计、指标、告警；安全事件不可追溯 | R-08；BR-13 | 范围事实；概率高 | 运维/安全 | 否（明确排除） | 接受；后续变更补 |
| K-06 | 安全参数未定稿：JWT 单密钥无轮换、HMAC key 存储保护、refresh 重放撤销范围 | R-08；BR-04/06/07 | 默认值；未验证 | 全部会话；安全 | 生产是；第一版否 | 评审 Q-04/Q-06/Q-12；确认人：安全 |
| K-07 | `pbtool` 依赖 `Code`/`Msg`；CI 不跑生成会导致启动期 `IRsp` 断言失败 | R-01；BR-02/15 | 工具设计；概率中 | 构建/启动；开发 | 否 | 缓解：生成脚本 + CI；失败即构建失败；AC-03 |
| K-08 | ProtoJSON 契约漂移：`code=0` 显式、`int64` 字符串、Rsp 字段、`IRsp` 生成 | R-01/R-09；BR-02 | 设计；概率中 | 客户端/测试；开发 | 否 | 字节级断言；AC-02/03 |
| K-09 | 错误优先级/映射未定：会话 vs access vs refresh；`pkg/uerror` 的 `-1` vs 新 enum | R-03/R-07；BR-04/05/13 | 草稿未列优先级；概率中 | 客户端/测试；开发 | 否（阶段五定） | 阶段五补优先级表；AC-05/06/07 |
| K-10 | HMAC 原始 body 只能读一次；Content-Type 严格 `application/json` 会拒绝带 charset 的客户端 | R-08；BR-02/07 | 设计；概率中 | 请求签名；前端/开发 | 否 | 缓存 body + 明确 Content-Type 规则；AC-02/08 |
| K-11 | 时钟偏差：timestamp 窗口、JWT leeway、Redis TIME；客户端时钟错误会 401 | R-08；BR-04/07/08 | 设计；概率中 | 用户/运维 | 否 | NTP + 服务端时间 + 边界测试；部署检查 |
| K-12 | 登录/注册是 Public，未要求 Origin/自定义头；登录 CSRF、会话固定、旧会话残留 | R-07/R-08；BR-09/10 | 设计；概率低（application/json + 无 CORS 缓解） | 登录；安全 | 否 | 服务端生成 sid、不接收客户端 sid；可选 Origin；AC-10/11 |
| K-13 | 框架/业务边界未定：框架中间件需要会话/策略事实，但不能 import `pb/` 或做业务裁决 | R-01/R-03；BR-03/05 | 项目规范 + 设计未定；概率高 | 框架/模块；开发 | 设计阶段必须解决；需求基线否 | 在 DDD/设计阶段明确机制/策略边界；设计评审关闭 |
| K-14 | 工作树没有 `go.mod`/构建基线；旧代码已删，可能误恢复 | R-09；全范围 | 仓库事实；概率高 | 构建/实现；开发 | 实现前是；设计否 | 实现任务创建 `go.mod`；不恢复旧代码；构建/测试可运行关闭 |
| K-15 | 零增量会使框架的长期行为缺少主规格；模板示例不应被当作实际路径 | 流程/契约 | 下游变更缺少行为基准；概率中 | 下游/归档；开发 | 否 | 补框架能力增量；落位以实际工作树和路径契约核对 |
| K-16 | 进程内存储单实例、重启丢失；多实例/重启后会话与限流失效 | R-10；BR-05/06/14 | 设计；概率高（多实例/重启） | 会话/refresh；用户/运维 | 第一版否；生产是 | 接受第一版；生产前验证 Redis/MySQL |
| K-17 | 进程内限流只在单实例有效；refresh/logout/`/me` 未纳入限流 | R-02/R-08；BR-11 | 设计；概率中 | 登录/refresh；运维 | 第一版否；生产多实例是 | 接受第一版；生产 Redis 限流；考虑 refresh/me 限流 |
| K-18 | 生产 Redis/MySQL 原子性、故障切换、性能未验证；Q-01 生产落位未定 | R-10；BR-08/14 | 无生产存储；概率未知（验证：真实 Redis Lua/MySQL 行锁 + 故障注入） | 会话/refresh/nonce；运维 | 生产是；第一版否 | 验证 + Q-01；生产存储验收关闭 |
| K-19 | 同源假设：跨源部署、反代改写原始目标会破坏 Cookie/Origin/HMAC | R-08；BR-06/07/09 | 设计；概率中 | 前端/运维 | 生产是；第一版否 | 保持同源；反代保留原始目标；Q-02 联调关闭 |
| K-20 | `__Host-` + Secure 在本地 HTTP/测试 cookie jar 中可能不生效；第一版无前端，F5/SameSite 只有脚本证据 | R-09；BR-05/06 | 浏览器/Go cookie jar 行为；概率中 | 验收；测试 | 否 | TLS httptest 或测试专用 Cookie 配置；脚本证据；浏览器联调留到前端变更 |
| K-21 | 模块隔离只用测试假模块证明；生产只有 auth，无法证明第二个真实模块 | R-04；BR-16 | 用户已选 A；概率低 | 框架验收；开发 | 否 | 接受；测试覆盖；AC-01 |
| K-22 | refresh 并发/响应丢失：合法重试可能被当成重放并撤销会话 | R-08；BR-06 | 设计；概率中 | 用户；安全 | 否 | 客户端不自动重试；服务端按事实；AC-07 并发/丢失测试 |
| K-23 | 旧文档/旧实现与新设计冲突（refresh、Redis/MySQL、EdDSA/HS256、HTTP/gRPC）；旧文档仍在仓库，可能误导 | 全范围 | 仓库事实；概率高（误用） | 设计/实现；开发 | 否 | 旧文档标 superseded；不恢复旧代码；本基线唯一 |
| K-24 | 无 SLA/容量、无限流阈值结论；bcrypt cost 与 MySQL 大小写排序规则未验证 | R-02/R-07/R-09；BR-10/11 | 未设定；概率未知（验证：压测 + DDL 验证） | 生产；安全/运维 | 否 | 接受第一版默认；生产前评审/压测；Q-03/Q-09 |

### 1.7 待验证假设（A-xx）

| 假设 | 验证条件与预期 | 结果会改变什么 |
| --- | --- | --- |
| A-01 Redis Lua / MySQL 行锁能保证准入与 refresh 轮换的原子性 | 真实 Redis/MySQL 并发测试；同一 nonce/token 最多一次成功 | Q-01 生产存储选择、BR-08/14 |
| A-02 反代保留原始请求目标与 Origin | 实际反代回放；签名/Origin 通过 | HMAC 协议是否需要在反代层补偿、Q-02 |
| A-03 目标浏览器同源 POST 会带 Origin；SameSite/`__Host-` 行为符合预期 | 浏览器手工/自动化；F5、跨站、同源三组 | Cookie 属性与 CSRF 防线、BR-09 |
| A-04 MySQL `utf8mb4_bin` 唯一索引与进程内大小写规则一致 | DDL + 并发注册测试 | 用户名策略、BR-10/Q-09 |
| A-05 `protoc-gen-go` 生成的 `Code`/`Msg` 名称稳定 | 升级生成器后跑 `pbtool` + 编译 | `pbtool` 实现方式、BR-15 |
| A-06 进程内实现在并发下与目标存储语义一致 | `-race` + 并发测试 | 第一版验收可信度、BR-14 |
| A-07 e2e 脚本能正确处理 Secure/`__Host-` Cookie | 脚本在测试 TLS 或测试 Cookie 配置下跑通 | 验收方式、AC-17 |
| A-08 Go 服务端和脚本的 HMAC 实现字节一致 | 固定测试向量双向验证 | 签名协议、BR-07 |
| A-09 `application/json` + 无 CORS 足以阻断跨站登录请求 | 浏览器/安全测试 | 是否给 login/register 加 Origin、BR-09/10 |
| A-10 Redis TIME 与服务端/NTP 时钟一致 | 注入时钟偏差；窗口边界测试 | 准入时间源、BR-08 |

### 1.8 契约与存量影响预判

- **已发布接口**：无。第一版接口未发布，允许调整字段和错误码；发布后按 Protobuf 兼容规则保留编号。
- **已有规格**：`openspec list --specs` 为空，无既有能力规格需要兼容。
- **存量认证数据**：无；不存在迁移、清洗或历史字段兼容。
- **已有 `pkg`**：`pkg/uerror` 的 `-1` 内部码需要映射到新 enum，属于适配影响，不构成契约破坏；`pkg/database`、`pkg/redispool` 第一版不使用，不改变其公开行为。
- **旧 `pb/`**：HEAD 里的旧生成物会在第一版重新生成，无外部消费方；不保留旧字段。
- **迁移**：第一版不建表、不写迁移；§5.3 的 MySQL DDL 是生产目标契约。
- **文档**：旧 `docs/` 与新基线冲突，属于文档风险（K-23），不是代码兼容风险。
- **Spec 覆盖**：补充[框架能力增量](specs/admin-http-framework/spec.md)，固化已确认的路由注册、安全链和响应契约（K-15）；详细行为仍以本基线的 BR/AC 为准。

### 1.9 范围与交付决策（S-xx）

| 编号 | 决策 | 状态 | 依据 |
| --- | --- | --- | --- |
| `S-01` | 第一版只做框架底座 + 本地 auth，不接飞书、不接 MySQL/Redis、不做前端。 | 已确认 | 本次问答 |
| `S-02` | Handler 采用 `Handler[R, T] func(*gin.Context, *R, *T) error`；`IRsp` 为 `SetErrorRsp(code int32, msg string)`；`pbtool` 用 Go AST 解析 `.pb.go` 并为 `XxxRsp` 生成方法。 | 已确认 | 本次问答 |
| `S-03` | 路由分 Public / SessionOnly / Protected 三档；安全链顺序固定；模块中间件只能追加；受保护处理函数前有准入闸门。 | 已确认 | 本次问答（B 方案） |
| `S-04` | 凭证模型：会话 Cookie + access JWT + refresh HttpOnly Cookie + 每会话 HMAC key；F5 后 SPA 调 refresh 恢复 access/HMAC。 | 已确认 | 本次问答（A 方案） |
| `S-05` | access 15 分钟；session idle 30 分钟；absolute 8 小时；refresh 不推进 idle。 | 已确认 | 本次问答（A 方案） |
| `S-06` | refresh 单次使用 + 轮换；已轮换 token 再次出现即撤销当前会话。 | 已确认 | 本次问答（A 方案） |
| `S-07` | 登录 per-IP + per-username，注册 per-IP；进程内令牌桶；429 + `Retry-After`。 | 已确认 | 本次问答（A 方案） |
| `S-08` | 第一版进程内存储；接口/记录按正式模块设计；生产目标为 MySQL 存用户、Redis 存会话/refresh/nonce/限流。 | 部分确认 | 用户确认“契约先行、内存实现”；生产落位见 Q-01 |
| `S-09` | 模块隔离由测试中的第二个假模块证明；生产第一版只保留 auth 模块。 | 已确认 | 本次问答（A 方案） |
| `S-10` | 上下线控制只到本人登出；管理员踢下线留到 RBAC 之后；会话记录支持按 sid 撤销。 | 已确认 | 本次问答（A 方案） |
| `S-11` | 错误模型：Protobuf `ErrorCode` enum + `ErrorRsp` + HTTP 状态映射；框架错误写共享 `ErrorRsp`，业务 handler 错误写回本路由 `T`。 | 已确认 | 本次问答 |
| `S-12` | JWT 第一版用 HS256；接口允许以后替换 EdDSA。 | 默认 | 单服务简化；Q-06 可改 |
| `S-13` | 不开放 CORS；SPA 与 API 同源；业务 API 必须显式 Bearer；Cookie 端点校验 Origin + 自定义头。 | 已确认 | 安全要求与 A 方案 |
| `S-14` | 验收 = `go test -race ./...` + 可执行端到端脚本；不写完整 README/架构说明。 | 已确认 | 本次问答（B 方案） |

### 1.10 业务与数据方案选择（D-xx）

| 编号 | 设计点 | 候选方案 | 选择 | 理由 | 代价/缓解 | 验证 |
| --- | --- | --- | --- | --- | --- | --- |
| `D-01` | 凭证交付与 F5 恢复 | A. 会话 Cookie + access/HMAC 内存 + refresh HttpOnly Cookie；B. refresh/HMAC 全内存，F5 重登；C. 无 refresh，长 access + 签名续期 | **A** | 满足 F5 保持登录和双 token；access 短、refresh 可轮换；业务 API 仍有 Bearer+HMAC | refresh 端点变成 cookie-only；用 SameSite=Strict + Origin + 自定义头 + 单次轮换缓解（K-01） | AC-06/07/10/16/17；A-03/A-07 |
| `D-02` | 生产安全状态存储 | A. Redis 存会话/refresh/nonce/限流，MySQL 存用户；B. MySQL 存用户+会话+refresh+nonce；C. Redis 存会话/nonce，MySQL 存 refresh（跨存储） | **A（生产适配时验证）** | TTL 和原子 Lua 适合准入/轮换；MySQL 只放持久用户事实；避免跨存储原子声明 | 需要 Redis 高可用/AOF/单主约束；两套存储的运维成本（K-16/18） | AC-09/15；A-01 |
| `D-03` | access token 形态/算法 | A. HS256 JWT；B. EdDSA JWT；C. 不透明 token + introspection | **A** | 单服务、单密钥，实现和运维最简；会话检查已提供撤销能力 | 共享密钥泄露影响全局；无 kid/轮换（K-06）；以后可换 EdDSA | AC-05；JWT 验签/声明测试 |
| `D-04` | refresh token 形态与轮换 | A. 不透明随机值 + 摘要存储 + 严格单次轮换；B. 同 A 但短 grace 窗口；C. JWT refresh token | **A** | 可撤销、可检测重放；不依赖 JWT 黑名单；与 BR-06 一致 | 响应丢失/并发会被当成重放并撤销会话；客户端单飞刷新、不自动重试（K-22） | AC-07/16/17；A-01/A-06 |
| `D-05` | 请求签名协议 | A. 自定义 GM-HMAC-V1（方法/原始目标/Content-Type/body/Bearer/时间戳/nonce）；B. RFC 9421 HTTP Message Signatures 或 AWS SigV4；C. 只签 body + 独立头 | **A** | 覆盖需求要求的全部字段；浏览器 Web Crypto 可实现；协议简单可测 | 自定义协议需前后端共享实现和固定测试向量；B 的标准实现复杂、浏览器支持有限；C 不绑定方法/路径/Bearer | AC-08；A-08 |
| `D-06` | 防重放 | A. timestamp + nonce 原子占用；B. 只用 timestamp 窗口；C. 只用 nonce | **A** | 窗口限制报文寿命，nonce 保证同一报文最多一次；B 窗内可重放，C 无时间界且存储膨胀 | 每个请求一次存储操作；依赖服务端时钟和 NTP（K-11） | AC-09；A-10 |
| `D-07` | Cookie 端点 CSRF | A. Origin 精确匹配 + 自定义头 + SameSite；B. double-submit CSRF token；C. 只靠 SameSite | **A** | 同源 SPA 下最简；自定义头迫使跨源预检，服务端不授权 CORS；不引入 token 下发/轮换 | 依赖浏览器发 Origin；老客户端/隐私插件可能缺头；B 更复杂，C 对旧浏览器/子域不足 | AC-10；A-03/A-09 |
| `D-08` | 错误与 HTTP 状态 | A. HTTP 状态映射 + `code/msg`；B. 一律 200 + body code；C. 安全错误用状态、业务错误用 200 | **A** | 监控/网关/客户端拦截器都能按状态分流；错误码仍可程序化判断 | 客户端要同时处理状态和 code；中间件错误用共享 `ErrorRsp`，业务错误写回本路由 `T`（两种形状） | AC-02/14；ProtoJSON 断言 |
| `D-09` | 第一版存储 | A. 进程内存储；B. SQLite；C. 真实 MySQL/Redis | **A** | 目标是把框架链路压通，不是压存储；不引入连接/迁移/运维；测试可控 | 单实例、重启失效（K-16）；与生产存储语义可能有差异（K-18） | AC-15/17；A-06 |
| `D-10` | 限流实现 | A. 进程内令牌桶；B. Redis 令牌桶；C. 固定窗口计数 | **A（第一版）；B（生产）** | 令牌桶能平滑突发；第一版不引入 Redis；生产多实例再换 B | 第一版多实例不共享（K-17）；固定窗口有边界突刺，不选 | AC-12；A-01 |
| `D-11` | 注册策略 | A. 可配置：本地/测试开，生产默认关；B. 邀请制；C. 管理员创建 | **A** | 第一版需要注册接口测试；生产安全通过配置关闭；不引入邀请/管理员体系 | 多一个配置和发布检查；B/C 需要额外账号/权限能力，超出第一版 | AC-11；A-03 |
| `D-12` | 会话模型 | A. 多会话 + idle 30m + absolute 8h；B. 单会话；C. 只滑动过期、无绝对上限 | **A** | 支持多设备；绝对上限防长期占用；与需求“上下线”一致 | 多会话管理和撤销范围更复杂；B 体验差；C 无硬上限 | AC-06/16；并发/边界测试 |
| `D-13` | HMAC key 生命周期 | A. 每会话稳定；B. 每次 refresh 轮换；C. 每请求派生 | **A** | F5 后 refresh 可恢复同一 key；避免在途签名请求失效；实现简单 | key 在会话期内固定，泄露需撤销会话（K-06）；B 会造成客户端/在途请求复杂度 | AC-07/16；签名测试 |

### 1.11 冲突处理策略与验证计划

- **冲突处理**：K-01 至 K-24 的“处置/确认/关闭”列就是处理策略。关键项：K-01 用 SameSite/Origin/自定义头/轮换缓解并接受残余；K-02/K-03 调整期望或默认值；K-04/K-05/K-21 明确接受为非目标；K-06/K-12/K-24 交安全评审；K-16/K-17/K-18 第一版接受、生产验证；K-19 作为部署前置约束；K-22 由 D-04 的严格轮换 + 客户端单飞处理。
- **验证计划**：D-01→AC-06/07/16/17；D-02→AC-09/15；D-03→AC-05；D-04→AC-07/16/17；D-05→AC-08；D-06→AC-09；D-07→AC-10；D-08→AC-02/14；D-09→AC-15/17；D-10→AC-12；D-11→AC-11；D-12→AC-06/16；D-13→AC-07/16。生产存储与代理假设另见 A-01/A-02/A-03/A-10。

## 2. 业务规则场景卡（BR-xx）

### 2.1 BR → R → AC 追溯矩阵

| BR | 规则 | 关联需求 | 验收 |
| --- | --- | --- | --- |
| BR-01 | 模块注册、路由归属、启动封存 | R-01、R-04 | AC-01/18 |
| BR-02 | 统一 Handler、Req/Rsp、响应信封 | R-01 | AC-02/03 |
| BR-03 | 三档安全链与准入闸门 | R-03 | AC-04/18 |
| BR-04 | Bearer JWT 认证 | R-08 | AC-05 |
| BR-05 | Cookie 会话与上下线 | R-07、R-08 | AC-06/16/17/19 |
| BR-06 | 双令牌刷新与 F5 恢复 | R-07、R-08 | AC-07/16/17/20 |
| BR-07 | HMAC 防篡改 | R-08 | AC-08 |
| BR-08 | timestamp+nonce 防重放 | R-08 | AC-09 |
| BR-09 | CSRF 与 Cookie 端点防护 | R-08 | AC-10 |
| BR-10 | 本地注册与登录 | R-07 | AC-11/17/20 |
| BR-11 | 登录/注册限流 | R-02、R-07 | AC-12/17 |
| BR-12 | 组件生命周期与 HTTP 传输 | R-05、R-06 | AC-13 |
| BR-13 | 错误模型与可观测性 | R-02、R-09 | AC-14 |
| BR-14 | 存储契约与进程内实现 | R-10 | AC-15 |
| BR-15 | `pbtool` 生成 `IRsp` | R-01 | AC-03 |
| BR-16 | 模块隔离与专属中间件 | R-04 | AC-01 |

### `[BR-01]` 模块注册、路由归属与启动封存

- **发起者与权限**：模块开发者；只能通过框架提供的统一注册入口声明路由，不能直接操作 HTTP 服务器，不能修改或删除公共安全链。
- **前置状态**：框架已创建注册入口；尚未执行启动封存（seal）；模块已取得自己的配置和依赖。
- **事实来源与读取时点**：本次注册声明（方法、路径、安全档位、Req/Rsp 类型、处理函数、模块中间件、是否协议端点）；注册阶段读取，请求阶段不再变化。
- **输入取值与约束**：方法为合法 HTTP 方法；路径以 `/` 开头、非空、无重复；安全档位只能是 Public / SessionOnly / Protected；Public 必须显式声明；协议端点（Raw，不走统一 JSON 信封）只允许 Public；处理函数符合 Handler 契约；模块中间件只能追加在档位链之后。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：声明完整、方法 + 路径唯一、类型可校验、档位与端点类型匹配、模块中间件非空时按声明顺序追加。
  - **拒绝原因 1**：`INVALID_ROUTE_DECLARATION` — 方法、路径、处理函数或档位缺失/非法；启动失败，不注册该路由。
  - **拒绝原因 2**：`DUPLICATE_ROUTE` — 同方法 + 路径已存在；启动失败，不依赖运行期路由框架的 panic。
  - **拒绝原因 3**：`RAW_ROUTE_NOT_PUBLIC` — 协议端点被声明为 SessionOnly/Protected；启动失败。
  - **拒绝原因 4**：`ROUTE_AUDIT_MISMATCH` — seal 时实际路由集合与注册表不一致；启动失败，不开始监听。
  - **拒绝原因 5**：`REGISTER_AFTER_SEAL` — seal 后继续注册；启动失败。
- **成功业务结果**：路由进入注册表；模块中间件只作用于本模块声明的路由；模块之间互不感知。
- **状态变化与副作用**：只改变进程内路由表；不写存储、不发消息、不建立连接。
- **临界阈值与并发语义**：注册阶段单线程；seal 后冻结；重复注册在启动期失败；并发请求只读路由表。

### `[BR-02]` 统一 Handler、Req/Rsp 与响应信封

- **发起者与权限**：模块处理函数（写响应）与框架（绑定、校验、映射错误）。
- **前置状态**：路由已注册且 status 为可用；请求已通过该路由的安全档位。
- **事实来源与读取时点**：原始请求 body 字节、`Content-Type`、路由声明的 R/T 类型、处理函数返回的 `error`、服务端时间。
- **输入取值与约束**：
  - Handler 类型为 `Handler[R, T] func(*gin.Context, *R, *T) error`；R/T 以值类型实例化；`*R` 和 `*T` 必须是生成的 Protobuf 消息指针。
  - `T` 必须实现 `IRsp`；`XxxRsp` 必须有 `int32 code = 1` 和 `string msg = 2`，业务字段从编号 3 开始。
  - 只有 `POST/PUT/PATCH` 读取 JSON body；body 上限 1 MiB；空 body 等价 `{}`；Content-Type 只接受精确 `application/json`；未知字段拒绝；GET/DELETE 不读 body，路径/查询参数由处理函数从 `*gin.Context` 取。
  - 成功固定 `code=0, msg="OK"`；业务字段由处理函数写入。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：类型校验通过、Content-Type/大小合规、ProtoJSON 绑定成功、处理函数最多调用一次并返回 nil。
  - **拒绝原因 1**：`INVALID_RSP_CONTRACT` — 启动期发现 R/T 不满足 `proto.Message`/`IRsp`，或 Rsp 缺 `code`/`msg`；启动失败。
  - **拒绝原因 2**：`UNSUPPORTED_MEDIA_TYPE`（1005，415）— Content-Type 缺失或不是精确 `application/json`。
  - **拒绝原因 3**：`PAYLOAD_TOO_LARGE`（1004，413）— body 超过 1 MiB。
  - **拒绝原因 4**：`INVALID_REQUEST`（1001，400）— JSON 语法错误、字段类型错误、未知字段、必填约束不满足；不调用处理函数。
  - **拒绝原因 5**：处理函数返回 error — 由注入的 `ErrorMapper` 映射 `code/msg/HTTP status`；用新的 `*T` 写错误信封，不保留处理函数已写入的部分业务字段；详细原因只进日志。
  - **拒绝原因 6**：响应序列化失败 — `INTERNAL_ERROR`（1803，500）；不写半截响应。
- **成功业务结果**：响应按 ProtoJSON 写出；`code=0, msg="OK"` 显式出现；成功标记置位，供会话空闲续期使用；响应带 request ID，并设置 `Cache-Control: no-store`。
- **状态变化与副作用**：写 HTTP 响应；设置成功标记；不重试、不重复调用处理函数。
- **临界阈值与并发语义**：单次请求单次调用；body 上限是硬限制；序列化失败按 500 处理；成功标记只在处理函数返回 nil 且响应写出成功后置位。

### `[BR-03]` 三档安全链与准入闸门

- **发起者与权限**：框架（装配和裁决）；模块开发者（选择档位，不能改链）。
- **前置状态**：路由已声明档位；所需安全依赖已在启动时提供；seal 已完成。
- **事实来源与读取时点**：路由档位、链上各阶段写入的上下文标记、会话/令牌/签名/防重放事实、启动时路由核对结果。
- **输入取值与约束**：档位只能是 Public / SessionOnly / Protected；Protected 必须有 JWT、会话、签名、防重放和准入闸门；SessionOnly 必须有 Origin/自定义头、会话和会话闸门；模块中间件只能追加在框架链之后。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：档位与依赖匹配；链按固定顺序执行；最后一个安全阶段写入准入标记；处理函数前的闸门检查通过。
  - **拒绝原因 1**：`SECURITY_DEPENDENCY_MISSING` — 受保护路由缺少 JWT/会话/签名/防重放依赖；启动失败，不以“无认证”模式放行。
  - **拒绝原因 2**：`PUBLIC_ROUTE_UNDECLARED` — 路由没有显式档位或未声明 Public；启动失败。
  - **拒绝原因 3**：`SECURITY_CHAIN_INVALID`（1801，500）— 运行期闸门标记缺失（漏挂、错序、被绕过）；终止请求，不调用处理函数，记录装配错误。
  - **拒绝原因 4**：`PUBLIC_ROUTE_ON_PROTECTED_PREFIX` — 模块试图在受保护分组内声明裸协议路由；启动失败。
- **成功业务结果**：处理函数在完整链之后执行一次；上下文只暴露用户标识、会话标识和准入结果，不暴露原始 JWT、Cookie 密值或 HMAC key。
- **状态变化与副作用**：只写请求级上下文；不写业务存储；拒绝时不产生业务副作用。
- **临界阈值与并发语义**：链顺序固定；闸门是最后一个安全阶段；并发请求各自独立，不得共享可变的链状态。

### `[BR-04]` Bearer JWT 认证

- **发起者与权限**：已登录后台用户（浏览器 SPA）。
- **前置状态**：请求命中 Protected 路由；浏览器持有会话 Cookie；客户端内存持有 access token。
- **事实来源与读取时点**：`Authorization` 请求头；JWT 签名密钥与声明；服务端时间；当前会话。
- **输入取值与约束**：只接受唯一的 `Authorization: Bearer <JWT>`；JWT 长度 ≤ 4096 字节；算法白名单 HS256；必须包含 `iss`、`aud`、`sub`、`sid`、`iat`、`exp` 和类型标记 `access`；access 有效期 15 分钟；允许 ≤30 秒时钟偏差。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：签名、算法、类型、签发者、受众、时间和声明均合法；`sub` 与 `sid` 非空；后续会话阶段可据此定位同一会话。
  - **拒绝原因 1**：`ACCESS_TOKEN_REQUIRED`（1301，401）— 缺失、多个 Authorization 头，或不是 Bearer 方案。
  - **拒绝原因 2**：`ACCESS_TOKEN_INVALID`（1302，401）— 格式错误、算法不在白名单、签名错误、类型/签发者/受众不符、必要声明缺失。
  - **拒绝原因 3**：`ACCESS_TOKEN_EXPIRED`（1303，401）— 已超过 `exp + 30s`。
  - **拒绝原因 4**：`SESSION_INVALID`（1202，401）— JWT 的 `sub`/`sid` 与 Cookie 会话不一致（与 BR-05 共同裁决，但不得把 JWT 当成会话有效性的替代）。
- **成功业务结果**：已验签的 `sub`、`sid`、`exp` 进入请求上下文；不把 JWT 原文写入日志或业务 DTO。
- **状态变化与副作用**：不写存储；不建立/恢复会话；拒绝时不清除无关会话。
- **临界阈值与并发语义**：验签无状态；15 分钟按 `exp` 裁决；过期 access 不允许通过刷新接口以外的路径延长；不因 JWT 未过期而放行已撤销会话。

### `[BR-05]` Cookie 会话与上下线

- **发起者与权限**：auth 模块（创建/撤销会话）、框架（校验会话）、用户（登出）。
- **前置状态**：登录成功已创建会话；浏览器持有 `__Host-admin_session` Cookie；会话存储可读。
- **事实来源与读取时点**：Cookie 值 `<sid>.<secret>`；服务端会话记录（`sid`、用户、Cookie 密值摘要、HMAC key、空闲/绝对截止、终止状态）；服务端当前时间。
- **输入取值与约束**：Cookie 名固定；只接受唯一 Cookie；`sid` 为小写 UUID；`secret` 为 32 字节随机值的无填充 Base64URL；摘要用 SHA-256 并常量时间比较；空闲 30 分钟、绝对 8 小时；会话只能从有效态进入终态。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：会话存在、所属用户记录存在、未终止、Cookie 密值摘要匹配、`now < idle_expires_at` 且 `now < absolute_expires_at`。
  - **拒绝原因 1**：`SESSION_REQUIRED`（1201，401）— 未携带 Cookie 或同名 Cookie 多次出现。
  - **拒绝原因 2**：`SESSION_INVALID`（1202，401）— Cookie 格式错误、会话不存在、已登出、已因重放终止、密值不匹配、会话所属用户记录不存在。
  - **拒绝原因 3**：`SESSION_EXPIRED`（1203，401）— 达到空闲或绝对截止；清理涉事 Cookie。
  - **拒绝原因 4**：`SECURITY_STORE_UNAVAILABLE`（1802，503）— 存储不可用或结果不明；不放行。
- **成功业务结果**：会话和用户标识进入请求上下文；受保护业务成功后推进 `last_activity_at`/`idle_expires_at`，但不超过绝对截止；登出撤销当前会话并清 Cookie。
- **状态变化与副作用**：登录创建会话；登出/重放终止当前会话；业务成功才续空闲；单独 refresh、失败请求、安全拒绝不续空闲；绝对截止不延长；终止状态不可复活；会话解析同时校验所属用户存在，用户记录缺失按 `SESSION_INVALID` 终止并清 Cookie。
- **临界阈值与并发语义**：空闲 30 分钟、绝对 8 小时；边界相等即过期；迟到/失败的活动记录不能复活会话；并发撤销与准入由 BR-08 的原子操作再次裁决。

### `[BR-06]` 双令牌刷新与 F5 恢复

- **发起者与权限**：已登录后台用户（浏览器 SPA）。
- **前置状态**：会话仍有效；浏览器同时持有会话 Cookie 与 refresh Cookie；请求命中 SessionOnly 的 refresh 端点；Origin 与自定义头合法。
- **事实来源与读取时点**：refresh Cookie 的不透明令牌及其摘要；服务端 refresh 记录（归属会话、签发/截止、轮换状态）；服务端当前时间。
- **输入取值与约束**：refresh 请求无 body；只接受唯一 refresh Cookie；令牌为 32 字节随机值的无填充 Base64URL；令牌归属当前会话、单次使用、截止不超过会话绝对截止；refresh 不推进空闲时间。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：会话有效且属于当前用户；refresh 令牌存在、未轮换、未过期；完成轮换并签发新的 access token 和同一会话的 HMAC key；设置新的 refresh Cookie。
  - **拒绝原因 1**：`SESSION_REQUIRED`/`SESSION_INVALID`/`SESSION_EXPIRED`（1201/1202/1203，401）— 会话缺失、无效或过期。
  - **拒绝原因 2**：`REFRESH_TOKEN_REQUIRED`（1401，401）— 缺失或同名多次。
  - **拒绝原因 3**：`REFRESH_TOKEN_INVALID`（1402，401）— 格式错误、未知、不属于当前会话。
  - **拒绝原因 4**：`REFRESH_TOKEN_EXPIRED`（1403，401）— 已达到自然截止；清 refresh Cookie，不报重放。
  - **拒绝原因 5**：`REFRESH_TOKEN_REUSED`（1404，401）— 已轮换 token 再次出现；撤销当前会话，清两个 Cookie，不签发新凭证。
  - **拒绝原因 6**：`ORIGIN_REJECTED`（1701，403）/`CSRF_HEADER_REQUIRED`（1702，403）— 缺失、`null` 或与公开源不匹配的 Origin，或缺少/错误的客户端自定义头。
  - **拒绝原因 7**：`SECURITY_STORE_UNAVAILABLE`（1802，503）— 轮换无法原子确认；不发新凭证，不宣称成功。
  - **拒绝原因 8**：响应丢失/并发 — 不自动重试；若服务端已轮换，旧 token 再现按 `REFRESH_TOKEN_REUSED` 处理；若会话已过期/无效，先报会话错误，不把重放当作首选错误。
- **成功业务结果**：只返回新的 `access_token`、`expires_in` 和同一会话的 `signing_key`；通过 `Set-Cookie` 下发新的 refresh token；refresh token 不出现在 JSON body；不延长绝对截止。
- **状态变化与副作用**：refresh token 轮换；access 重新签发；当前会话不变；不影响同一用户其他会话；不续空闲；响应丢失但轮换已提交时，旧 refresh 不可复用，客户端重新登录，不自动重试。
- **临界阈值与并发语义**：同一 refresh token 最多成功轮换一次；并发只有一次成功；已轮换 token 再现即视为重放并终止当前会话；会话已过期/无效时优先返回会话错误；结果不明按 503 处理，不重试。

### `[BR-07]` 请求签名防篡改（GM-HMAC-V1）

- **发起者与权限**：已登录用户（浏览器 SPA）对 Protected 业务请求签名。
- **前置状态**：请求命中 Protected 路由；会话已解析并取得该会话的 HMAC key；请求尚未绑定业务参数。
- **事实来源与读取时点**：HTTP 方法、原始请求目标（path + query）、Content-Type、原始 body 字节、Bearer 原文、timestamp、nonce、会话 HMAC key。
- **输入取值与约束**：
  - 请求头：`X-Timestamp`（UTC Unix 毫秒，十进制，无符号/前导零/空白）、`X-Nonce`（16 字节随机数的 32 位小写十六进制）、`X-Signature`（64 位小写十六进制）。
  - 签名原文固定 8 行，LF 连接，末尾无换行：`GM-HMAC-V1`、方法、原始目标、Content-Type、`HEX(SHA256(body))`、`HEX(SHA256(bearer))`、timestamp、nonce。
  - 原始目标取实际请求行，保留编码、参数顺序、重复参数和空值；拒绝绝对形式、fragment、`.`/`..`、重复斜杠、编码路径分隔符等歧义路径；拒绝重复的签名/认证头和会改变解释的未签名头。
  - Content-Type 只接受精确 `application/json`；无 body 时该行为空；body 上限 1 MiB；空 body 取 SHA-256 空输入摘要。
  - HMAC-SHA256；常量时间比较；key 不落日志。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：头格式合法、原始目标/Content-Type/body/Bearer 哈希一致、签名匹配。
  - **拒绝原因 1**：`SIGNATURE_INVALID`（1501，401）— 头缺失、格式错误、重复、签名不匹配、body/目标/方法被篡改。
  - **拒绝原因 2**：`TIMESTAMP_INVALID`（1502，401）/`NONCE_INVALID`（1503，401）— 头格式或编码非法。
  - **拒绝原因 3**：`INVALID_REQUEST`（1001，400）— Content-Type、body 大小或请求目标存在歧义。
  - **拒绝原因 4**：`SESSION_INVALID`（1202，401）— 无可用 HMAC key 或会话已失效。
- **成功业务结果**：原始 body 被保留给后续绑定；已签名的 timestamp/nonce 进入请求上下文；验签失败不占用 nonce。
- **状态变化与副作用**：不写存储；验签在绑定前完成；拒绝时不调用处理函数。
- **临界阈值与并发语义**：无状态验签；同一字节序列只读一次并复用；并发请求各自独立。

### `[BR-08]` timestamp + nonce 防重放

- **发起者与权限**：框架，在签名通过后执行。
- **前置状态**：JWT 已验、会话已解析、HMAC 已验；请求尚未进入业务处理。
- **事实来源与读取时点**：`X-Timestamp`、`X-Nonce`、会话记录、JWT `exp`、安全存储的 UTC 毫秒时钟。
- **输入取值与约束**：时间窗 `now - 300s ≤ timestamp ≤ now + 30s`（两端包含）；nonce 首次出现；nonce TTL 360 秒；`(sid, nonce)` 作为占用键；检查与占用必须在同一次原子操作中完成。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：时间窗内、会话仍有效、JWT 未过期、nonce 首次占用成功；随后写入准入标记。
  - **拒绝原因 1**：`REQUEST_EXPIRED`（1504，401）— timestamp 越出窗口；不占用 nonce。
  - **拒绝原因 2**：`REPLAY_DETECTED`（1505，409）— 同一 `(sid, nonce)` 已存在；不续期，不进入业务。
  - **拒绝原因 3**：`SESSION_INVALID`/`SESSION_EXPIRED`（1202/1203，401）— 原子检查时发现会话已撤销/过期。
  - **拒绝原因 4**：`SECURITY_STORE_UNAVAILABLE`（1802，503）— 存储超时或结果不明；不进入业务，不删除 nonce。
- **成功业务结果**：nonce 占用成功；准入标记置位；业务处理开始。
- **状态变化与副作用**：nonce 保留至 TTL；业务后续失败也不回收；nonce 不是业务幂等键。
- **临界阈值与并发语义**：窗口两端包含；同一 `(sid, nonce)` 并发最多一个通过；存储异常不放行；时钟大幅回拨时停止准入而不是放行。

### `[BR-09]` CSRF 与 Cookie 端点防护

- **发起者与权限**：浏览器/跨站攻击者；框架执行校验。
- **前置状态**：请求命中业务 API 或 Cookie 端点；浏览器可能自动携带 Cookie。
- **事实来源与读取时点**：`Origin` 请求头、客户端自定义头、Cookie 的 SameSite/Path 属性、服务端公开源配置、CORS 配置。
- **输入取值与约束**：业务 API 必须显式 Bearer；Cookie 不能独立调用业务 API；refresh/logout 必须同源、带自定义头、使用 POST；服务端不开放跨源凭证 CORS；安全环境中会话使用 `__Host-`、`SameSite=Lax`、`Path=/`；refresh 使用 `__Secure-`、`SameSite=Strict`，Path 限定到 refresh 端点；两者均为 HttpOnly、Secure，不设 Domain。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：业务 API 具备 Bearer + 会话 + HMAC；Cookie 端点的 Origin 与配置的公开源完全一致（scheme/host/port）、自定义头存在且匹配、Cookie 属性正确。
  - **拒绝原因 1**：`ACCESS_TOKEN_REQUIRED`（1301，401）— 业务 API 只有 Cookie、没有显式 Bearer。
  - **拒绝原因 2**：`ORIGIN_REJECTED`（1701，403）— Origin 缺失、为 `null` 或与公开源不匹配；不签发凭证。
  - **拒绝原因 3**：`CSRF_HEADER_REQUIRED`（1702，403）— 缺少或错误的客户端自定义头。
  - **拒绝原因 4**：`ORIGIN_REJECTED`（1701，403）— 跨源预检/凭证请求；服务端不返回 CORS 许可。
- **成功业务结果**：请求进入对应档位的正常链；Cookie 端点只在同源且显式请求下签发/轮换凭证。
- **状态变化与副作用**：不改变业务状态；拒绝时不设置新 Cookie、不签发 token。
- **临界阈值与并发语义**：Origin 精确匹配，不做通配；`null` 不接受；SameSite 不是唯一防线，必须叠加 Origin + 自定义头。

### `[BR-10]` 本地注册与登录

- **发起者与权限**：未登录用户（注册、登录）；Public 路由。
- **前置状态**：注册开关、限流配置、账号存储可用；请求未携带业务凭证。
- **事实来源与读取时点**：username/password/display_name；账号记录（username 唯一、password_hash、status）；bcrypt；配置中的注册开关和密码策略；服务端时间。
- **输入取值与约束**：
  - `username`：去首尾空白后 3–32 字符，匹配 `^[A-Za-z0-9_]{3,32}$`；区分大小写、唯一。
  - `password`：注册 8–72 字节；登录必填、1–72 字节；bcrypt 哈希/比对；不回显、不落日志。
  - `display_name`：可选，去首尾空白后 ≤64 字符；缺省用 username；拒绝控制字符。
  - 注册不自动登录；登录成功才创建会话和 refresh token。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：注册开关开启且输入合法且 username 未被占用；或登录输入合法、账号存在、状态有效、bcrypt 比对成功。
  - **拒绝原因 1**：`REGISTRATION_DISABLED`（1103，403）— 注册开关关闭。
  - **拒绝原因 2**：`INVALID_REQUEST`（1001，400）/`INVALID_USERNAME`（1003，400）/`WEAK_PASSWORD`（1002，400）— 字段缺失、类型错误、格式/长度不满足。
  - **拒绝原因 3**：`USERNAME_CONFLICT`（1102，409）— username 已存在（区分大小写）。
  - **拒绝原因 4**：`INVALID_CREDENTIALS`（1101，401）— 账号不存在或密码错误，统一提示；对未知用户执行一次等价 bcrypt 比较，避免时间侧信道。
  - **拒绝原因 5**：`RATE_LIMITED`（1601，429）— 按 BR-11 拒绝。
  - **拒绝原因 6**：`SERVICE_UNAVAILABLE`（1802，503）— 账号/会话存储不可用；不创建账号、不建会话。
  - **拒绝原因 7**：账号状态非 ACTIVE — 按 `INVALID_CREDENTIALS`（1101，401）统一拒绝，不泄露停用状态；第一版没有停用管理接口，但存储字段与拒绝规则保留。
- **成功业务结果**：
  - 注册：创建 active 账号，返回 `user_id`；不创建会话、不下发 token。
  - 登录：创建独立会话、初始 refresh token、access JWT；设置会话与 refresh Cookie；返回 `access_token`、`expires_in`、`signing_key`；不下发 refresh token 到 JSON body。
  - 登录响应丢失但 Cookie 已设置：SPA 调 refresh 恢复 access/HMAC；Cookie 也未设置则重新登录。
- **状态变化与副作用**：注册写账号；登录写会话和 refresh；同一用户允许多个会话；失败登录不建会话、不写账号；密码只以 bcrypt 哈希存在；登录不自动重试，超时/响应丢失按上述恢复路径处理。
- **临界阈值与并发语义**：username 唯一冲突以存储唯一约束/原子判断为准，不能用“先查再写”单独保证；并发注册同名最多一个成功；并发登录各自创建独立会话；登录失败计数进入限流。

### `[BR-11]` 登录与注册限流

- **发起者与权限**：框架，在 public 路由的业务处理前执行。
- **前置状态**：限流配置已加载；客户端 IP 可用（默认可信 `RemoteAddr`，不信任转发头）。
- **事实来源与读取时点**：客户端 IP、username、路由、当前时间、令牌桶计数。
- **输入取值与约束**：登录按 per-IP 和 per-username 分别计数；注册按 per-IP；默认登录 10 次/分/IP、5 次/分/username，注册 5 次/小时/IP；第一版进程内令牌桶；键之间独立。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：对应桶有可用令牌；扣减后进入业务。
  - **拒绝原因 1**：`RATE_LIMITED`（1601，429）— 任一桶耗尽；返回 `Retry-After`；不进入业务，不建会话/账号。
- **成功业务结果**：请求继续到业务处理；计数按窗口恢复。
- **状态变化与副作用**：只改限流计数；不写业务存储；拒绝不泄露“用户名是否存在”。
- **临界阈值与并发语义**：同一键的扣减必须原子；并发请求最多允许桶容量；多实例不共享（K-05）。

### `[BR-12]` 组件生命周期与 HTTP 传输

- **发起者与权限**：程序入口；组件由启动入口按依赖顺序注册。
- **前置状态**：组件已注册但均未启动；HTTP 服务器最后注册。
- **事实来源与读取时点**：注册顺序、组件 `Name/Start/Stop`、进程信号、启动/关闭超时、监听结果。
- **输入取值与约束**：组件名非空且唯一；`Start` 正序；`Stop` 逆序；HTTP 服务器最后启动、最先关闭；关闭使用超时上下文；第三方库在启动时包装为组件，不让框架认识第三方类型。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：全部组件启动成功；进程收到 SIGINT/SIGTERM 或 HTTP 服务致命退出；关闭按逆序在超时内完成。
  - **拒绝原因 1**：`INVALID_COMPONENT` — 空/重复名称、启动后注册；启动失败。
  - **拒绝原因 2**：`COMPONENT_START_FAILED` — 某个组件启动失败；用独立清理上下文逆序停止已启动组件，返回合并错误；失败组件自行清理本次已取得资源。
  - **拒绝原因 3**：`COMPONENT_STOP_FAILED` — 某个组件关闭失败；继续关闭其余组件，合并所有错误。
  - **拒绝原因 4**：`LISTENER_BIND_FAILED` — HTTP 监听失败；启动失败，不宣称服务已启动。
  - **拒绝原因 5**：`SHUTDOWN_TIMEOUT` — 关闭超时；强制释放 HTTP 资源，仍继续逆序清理其他组件。
- **成功业务结果**：服务监听并可处理请求；收到信号后停止接收新请求、排空在途请求、按逆序释放资源。
- **状态变化与副作用**：启动计数、监听套接字、连接、后台任务；关闭后进程退出。
- **临界阈值与并发语义**：同一管理器只允许一次 `Run`；启动/关闭不并发执行；关闭错误不阻断后续组件。

### `[BR-13]` 错误模型与可观测性

- **发起者与权限**：框架和处理函数；所有请求。
- **前置状态**：请求进入全局链；错误码枚举和映射已加载。
- **事实来源与读取时点**：处理函数返回的 error、框架拒绝原因、项目统一错误码、请求上下文、配置的日志级别。
- **输入取值与约束**：项目错误码必须来自 Protobuf `ErrorCode` enum；`code=0` 只表示成功；错误响应为共享 `ErrorRsp` 或本路由 `T` 的错误信封；request ID 为服务端生成的 UUID；traceparent 可选；日志不得包含密码、JWT、Cookie、HMAC key、refresh token、签名原文或完整敏感 URL。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：错误可映射到已知 `ErrorCode`；响应按映射的 HTTP 状态和消息写出；日志记录 request ID、路由、状态、耗时和安全错误码。
  - **拒绝原因 1**：未知 error — 统一 `INTERNAL_ERROR`（1803，500）+ 通用文案；原因只进日志。
  - **拒绝原因 2**：panic — 恢复为 500，记录堆栈和 request ID；不把堆栈返回客户端；若响应已写出则只终止链。
  - **拒绝原因 3**：request ID 生成失败 — `SERVICE_UNAVAILABLE`（1804，503），且不进入业务；不得以缺少追溯标识的请求继续。
  - **拒绝原因 4**：响应序列化/写出失败 — 500 或终止连接；不写半截 JSON。
- **成功业务结果**：每个响应有 `X-Request-ID` 和 `Cache-Control: no-store`；日志可按 request ID 关联；安全拒绝有明确错误码。
- **状态变化与副作用**：写响应、写日志；不改变业务状态；错误响应不携带内部堆栈、SQL、上游原文。
- **临界阈值与并发语义**：每请求独立；日志写入失败不改变业务响应；panic 恢复只处理当前请求；错误优先级见 §5.1.4.1，会话/存储错误不得伪装成重放或成功。

### `[BR-14]` 存储契约与第一版进程内实现

- **发起者与权限**：auth 模块和框架；启动时提供存储实现。
- **前置状态**：账号、会话、refresh、nonce 和限流记录按 §5.3 的字段定义；第一版使用进程内存储。
- **事实来源与读取时点**：账号记录、会话记录、refresh 记录、nonce 键、限流计数；请求期间读取，写入按各 BR 的时机。
- **输入取值与约束**：username 唯一；密码只存 bcrypt 哈希；会话存 Cookie 密值摘要和 HMAC key；refresh 只存摘要和轮换状态；nonce 只存键和 TTL；时间统一 Unix 毫秒（JWT 用秒，边界换算）。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：必需记录存在且字段合法；业务规则通过；写入成功。
  - **拒绝原因 1**：`STORE_DEPENDENCY_MISSING` — 受保护路由或 auth 路由启动时缺少所需存储；启动失败，不静默降级为无状态放行。
  - **拒绝原因 2**：记录不存在/已终止/已过期 — 按 BR-04/05/06 的对应错误拒绝，不把坏记录当可用事实。
  - **拒绝原因 3**：`SECURITY_STORE_UNAVAILABLE`（1802，503）— 存储不可用或结果不明；不放行、不宣称成功。
- **成功业务结果**：第一版所有记录在进程内生效；重启即清空；不写 MySQL/Redis/迁移。
- **状态变化与副作用**：进程内存储/计数；无持久化；单实例。
- **临界阈值与并发语义**：内存实现必须保证唯一 username、nonce 单次占用、refresh 单次轮换；并发语义与目标 Redis/MySQL 契约一致。

### `[BR-15]` IRsp 代码生成（pbtool）

- **发起者与权限**：构建/代码生成脚本；开发者不手改 `pb/`。
- **前置状态**：`protoc` 已把 `assets/proto/*.proto` 生成到 `pb/*.pb.go`；`pbtool` 可执行。
- **事实来源与读取时点**：`pb/*.pb.go` 的 Go AST；`type XxxRsp struct` 的 `Code int32` 和 `Msg string` 字段。
- **输入取值与约束**：扫描 `pb/` 下生成的 `.pb.go`；跳过 `*_test.go`、`*_grpc.pb.go`、已生成的 `*_rsp.pb.go`；输出 `pb/*_rsp.pb.go`；文件头 `// Code generated by pbtool. DO NOT EDIT.`；`gofmt`；输出确定、可重复；生成物不依赖项目框架代码。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：每个 `XxxRsp` 都有 `Code int32` 和 `Msg string`；生成 `SetErrorRsp(code int32, msg string)`；生成物可编译。
  - **拒绝原因 1**：`RSP_FIELD_MISSING` — 某个 `XxxRsp` 缺 `Code`/`Msg` 或类型不符；生成失败，不产出半成品。
  - **拒绝原因 2**：`AST_PARSE_FAILED` — `.pb.go` 无法解析；生成失败。
  - **拒绝原因 3**：`GENERATED_CODE_INVALID` — 输出无法格式化/编译；生成失败。
- **成功业务结果**：所有 `*XxxRsp` 在方法集上满足 `IRsp`；Handler 注册期断言通过；`pb/` 保持机器生成。
- **状态变化与副作用**：重写生成文件；不手改；生成脚本先清理旧 `*.pb.go` 再全量生成。
- **临界阈值与并发语义**：生成单线程；确定性输出；同一输入重复生成字节一致。

### `[BR-16]` 模块隔离与专属中间件

- **发起者与权限**：模块开发者；测试使用两个模块验证隔离。
- **前置状态**：模块 A 声明 Public 路由和专属中间件；模块 B 声明 Protected 路由和专属中间件；生产第一版只注册 auth 模块。
- **事实来源与读取时点**：各模块的注册声明、路由表、链上中间件、请求上下文。
- **输入取值与约束**：模块中间件只追加到本模块路由；公共安全链在每个模块的受保护路由上都完整存在；模块之间不共享可变路由表；Public 路由不要求业务凭证；Protected 路由不能因模块差异而缺链。
- **裁决条件（允许 / 拒绝）**：
  - **允许条件**：模块 A 的请求只经过 A 的中间件；模块 B 的请求经过 B 的中间件和完整公共链；两个模块都不需要重复配置公共安全链。
  - **拒绝原因 1**：`MODULE_MIDDLEWARE_LEAK` — A 的中间件在 B 的请求上执行；测试失败。
  - **拒绝原因 2**：`MODULE_CHAIN_MISSING` — B 的 Protected 路由缺少公共链或闸门；启动/闸门失败。
  - **拒绝原因 3**：`RAW_ON_PROTECTED` — 模块把协议端点塞进 Protected 分组；启动失败。
- **成功业务结果**：模块独立注册、独立扩展、互不串扰；生产只保留 auth 模块，测试用两个假模块证明隔离。
- **状态变化与副作用**：只改进程内路由表；不共享存储和全局变量。
- **临界阈值与并发语义**：注册阶段单线程；请求阶段只读；测试可并行但不得共享可变注册表。

## 3. 验收标准卡片（AC-xx）

- **[AC-01] 模块注册、seal 与隔离**（关联规则：`BR-01`、`BR-16` | 类型：`正常主流程 + 异常拒绝`）
  - **Given（前置条件）**：测试中定义模块 A（Public + 专属中间件）和模块 B（Protected + 专属中间件）；框架已创建注册入口。
  - **When（触发动作）**：分别注册两个模块的路由，执行 seal，再发送匿名和带凭证请求；另尝试重复注册、seal 后注册、把 Raw 端点声明为 Protected。
  - **Then（预期结果与禁止副作用）**：合法注册成功；A 的中间件只在 A 的请求上执行，B 不需要重复挂公共链；匿名请求命中 A 的 Public 路由可进入，命中 B 的 Protected 路由被拒；重复注册/seal 后注册/Raw 非 Public 均启动失败；seal 后不开始监听。

- **[AC-02] 统一绑定与响应信封**（关联规则：`BR-02` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：注册一个 POST 路由和一个 GET 路由；Rsp 实现 `IRsp`；注入可记录的 ErrorMapper。
  - **When（触发动作）**：发送合法 JSON、空 body、未知字段、错误类型、超 1 MiB body、非 `application/json`；让处理函数返回已知业务 error 和未知 error；GET 不发送 body。
  - **Then（预期结果与禁止副作用）**：合法请求返回 200，响应显式含 `"code":0,"msg":"OK"` 和业务字段；空 body 等价 `{}`；未知字段/错误类型返回 400 `INVALID_REQUEST`，处理函数未调用；超限 413 `PAYLOAD_TOO_LARGE`；错误 Content-Type 415 `UNSUPPORTED_MEDIA_TYPE`；已知 error 映射到对应 code/HTTP 状态，未知 error 返回 500 `INTERNAL_ERROR` 且不泄露原因；错误响应不保留处理函数已写入的部分业务字段；GET 正常处理且不读 body。

- **[AC-03] pbtool 生成 IRsp**（关联规则：`BR-15`、`BR-02` | 类型：`正常主流程 + 异常拒绝`）
  - **Given（前置条件）**：`assets/proto/` 中存在多个 `XxxRsp`；其中一个测试变体缺少 `code` 或 `msg`；`pb/` 已由 protoc 生成。
  - **When（触发动作）**：运行生成脚本；对正常输入重复运行；对缺字段的变体运行。
  - **Then（预期结果与禁止副作用）**：正常输入为每个 `XxxRsp` 生成 `SetErrorRsp`，生成物带 `DO NOT EDIT` 头、可编译、重复运行字节一致；缺 `Code`/`Msg` 时生成失败并给出具体消息类型，不产出半成品；`pb/` 中没有手写实现。

- **[AC-04] 三档 profile 与准入闸门**（关联规则：`BR-03` | 类型：`正常主流程 + 异常拒绝 + 异常恢复`）
  - **Given（前置条件）**：分别注册 Public、SessionOnly、Protected 路由；准备合法凭证；可模拟缺少某阶段依赖和闸门标记缺失。
  - **When（触发动作）**：按档位发送请求；模拟 Protected 缺签名依赖、闸门标记缺失、模块试图重排链。
  - **Then（预期结果与禁止副作用）**：Public 匿名可用；SessionOnly 只校验会话/Origin/自定义头；Protected 依次执行 JWT→会话→HMAC→防重放→闸门；闸门缺失返回 500 `SECURITY_CHAIN_INVALID`，处理函数不执行；缺依赖启动失败；模块无法删除/重排公共链。

- **[AC-05] Bearer JWT 校验**（关联规则：`BR-04` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：有效会话和 HMAC key；生成合法、过期、错误签名、错误算法、错误类型、`sub`/`sid` 不匹配的 JWT。
  - **When（触发动作）**：分别作为 Protected 请求的 Authorization 发送；另测缺失、多个 Authorization、非 Bearer。
  - **Then（预期结果与禁止副作用）**：合法 JWT 通过；缺失/多值/非 Bearer 返回 401 `ACCESS_TOKEN_REQUIRED`；格式/签名/算法/类型/声明错误返回 401 `ACCESS_TOKEN_INVALID`；过期（含边界 +30 秒）返回 401 `ACCESS_TOKEN_EXPIRED`；`sub`/`sid` 不匹配返回 401 `SESSION_INVALID`；任何拒绝都不建立/恢复会话，不调用处理函数。

- **[AC-06] Cookie 会话与上下线**（关联规则：`BR-05` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：有效会话、空闲刚过期会话、绝对刚过期会话、已登出会话、被重放终止的会话；可控制时间和存储故障。
  - **When（触发动作）**：用各自 Cookie 请求 SessionOnly/Protected 路由；在业务成功、业务失败、单独 refresh 后检查空闲截止；模拟存储不可用。
  - **Then（预期结果与禁止副作用）**：有效会话通过；缺失 401 `SESSION_REQUIRED`；无效/已终止/密值不匹配/会话所属用户缺失 401 `SESSION_INVALID` 并清 Cookie；空闲/绝对到期 401 `SESSION_EXPIRED` 并清 Cookie；只有业务成功推进空闲，失败/拒绝/refresh 不推进；绝对截止不延长；存储不可用 503 `SECURITY_STORE_UNAVAILABLE` 且不放行。

- **[AC-07] 双令牌刷新与 F5 恢复**（关联规则：`BR-06` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：有效会话 + refresh Cookie + 正确 Origin/自定义头；已轮换 refresh token；过期 refresh token；缺失/错误 Origin；可模拟并发和存储故障。
  - **When（触发动作）**：调用 refresh；重复提交同一 refresh token；并发提交；模拟页面刷新后只带 Cookie 调用；检查响应和 Cookie。
  - **Then（预期结果与禁止副作用）**：合法刷新返回新的 access/`expires_in`/`signing_key`，设置新 refresh Cookie，响应体不含 refresh token；同一 refresh token 最多成功一次；已轮换 token 再现返回 401 `REFRESH_TOKEN_REUSED` 并撤销当前会话；会话已过期/无效时先返回会话错误，不把重放当首选；过期返回 401 `REFRESH_TOKEN_EXPIRED` 并清 refresh Cookie；Origin/头不合法 403；存储不明 503；刷新不延长 idle/absolute；响应丢失不自动重试。

- **[AC-08] 请求签名防篡改**（关联规则：`BR-07` | 类型：`正常主流程 + 异常拒绝`）
  - **Given（前置条件）**：有效会话与 HMAC key；同一请求的合法签名；可分别篡改方法、原始 path、query 顺序/值、Content-Type、body、Bearer、timestamp、nonce。
  - **When（触发动作）**：发送合法签名和各篡改变体；另测缺失/重复签名头、歧义路径、超限 body。
  - **Then（预期结果与禁止副作用）**：合法签名通过；任一被签名字节变化返回 401 `SIGNATURE_INVALID`；头格式错误返回 `TIMESTAMP_INVALID`/`NONCE_INVALID`；Content-Type/大小/目标歧义返回 400 `INVALID_REQUEST`；验签失败不占用 nonce、不调用处理函数；原始 body 只被读取一次并被后续绑定复用。

- **[AC-09] 时间戳 + nonce 防重放**（关联规则：`BR-08` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：合法签名；可控服务端时钟；同一 `(sid, nonce)` 的并发请求；会话在签名后、准入前被撤销；可模拟存储超时。
  - **When（触发动作）**：在窗口内、窗口两端、两端外 1 ms 发送；并发提交同一 nonce；模拟撤销竞态和存储故障。
  - **Then（预期结果与禁止副作用）**：窗口内首次通过；窗口外返回 401 `REQUEST_EXPIRED` 且不占 nonce；同一 `(sid, nonce)` 最多一个通过，其余 409 `REPLAY_DETECTED`；原子检查发现会话失效返回 401；存储不明 503 且不进入业务；业务失败后 nonce 仍保留至 TTL。

- **[AC-10] CSRF 与 Cookie 端点防护**（关联规则：`BR-09` | 类型：`正常主流程 + 异常拒绝`）
  - **Given（前置条件）**：有效 Cookie；同源/跨源请求；可构造缺失、`null`、错误 Origin；可构造缺少自定义头；跨源预检。
  - **When（触发动作）**：只用 Cookie 调用业务 API；调用 refresh/logout 时分别缺失/错误 Origin 和自定义头；同源正确请求；跨源带凭证请求。
  - **Then（预期结果与禁止副作用）**：业务 API 的 Cookie-only 请求返回 401 `ACCESS_TOKEN_REQUIRED`；refresh/logout 缺失/错误 Origin 返回 403 `ORIGIN_REJECTED`，缺少自定义头返回 403 `CSRF_HEADER_REQUIRED`；同源正确请求通过；跨源预检不返回 CORS 许可，拒绝时不设置新 Cookie、不签发 token。

- **[AC-11] 注册与登录**（关联规则：`BR-10` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：注册开关开启/关闭；合法、弱密码、非法用户名、重复用户名、未知用户、错误密码；可模拟存储故障。
  - **When（触发动作）**：分别调用 register/login；检查 Cookie、响应字段和存储；重复注册；用未知用户登录并观察耗时/错误码。
  - **Then（预期结果与禁止副作用）**：合法注册创建 active 账号并返回 `user_id`，不建会话、不下发 token；重复用户名 409 `USERNAME_CONFLICT`；弱密码 400 `WEAK_PASSWORD`；非法用户名 400 `INVALID_USERNAME`；注册关闭 403 `REGISTRATION_DISABLED`；合法登录设置会话/refresh Cookie，返回 access/`expires_in`/`signing_key`，响应体不含 refresh token；未知用户和错误密码都返回 401 `INVALID_CREDENTIALS`，不区分原因；失败登录不建会话；密码不出现在日志/响应。

- **[AC-12] 登录/注册限流**（关联规则：`BR-11` | 类型：`正常主流程 + 异常拒绝 + 边界值`）
  - **Given（前置条件）**：登录 per-IP/per-username 和注册 per-IP 的桶容量；多个不同 IP/username；可控制时间。
  - **When（触发动作）**：连续登录直到 per-IP 或 per-username 耗尽；连续注册直到 per-IP 耗尽；并发请求；等待窗口恢复。
  - **Then（预期结果与禁止副作用）**：耗尽返回 429 `RATE_LIMITED` 并带 `Retry-After`；不建会话/账号；不同 IP/username 的桶互不影响；并发扣减原子；窗口后恢复；多实例不共享不作为第一版验收项。

- **[AC-13] 组件生命周期与 HTTP 传输**（关联规则：`BR-12` | 类型：`正常主流程 + 异常拒绝 + 异常恢复`）
  - **Given（前置条件）**：多个可记录顺序的测试组件；一个启动失败组件；一个关闭失败组件；真实 `:0` HTTP 监听；可发送 SIGINT/取消上下文。
  - **When（触发动作）**：启动；模拟第 N 个组件启动失败；发送信号；模拟关闭超时；发起在途请求后关闭。
  - **Then（预期结果与禁止副作用）**：启动严格按注册顺序；第 N 个失败时前 N-1 个按逆序关闭并返回合并错误；HTTP 最后启动、最先关闭；关闭在超时内排空在途请求；关闭错误不阻断后续组件且被合并；监听失败启动失败；重复名称/启动后注册启动失败。

- **[AC-14] 错误模型与可观测性**（关联规则：`BR-13` | 类型：`正常主流程 + 异常拒绝 + 异常恢复`）
  - **Given（前置条件）**：已知业务 error、未知 error、panic、request ID 生成失败、可捕获的访问日志。
  - **When（触发动作）**：分别触发；检查响应头/体、日志和 trace 字段。
  - **Then（预期结果与禁止副作用）**：每个响应带 `X-Request-ID` 和 `Cache-Control: no-store`；已知 error 映射到对应 code/HTTP 状态；未知 error 500 `INTERNAL_ERROR` 且无内部原文；panic 500、日志有堆栈、客户端无堆栈；request ID 生成失败 503 `SERVICE_UNAVAILABLE` 且不进入业务；日志不含密码/JWT/Cookie/HMAC key/refresh token/签名原文/完整敏感 URL。

- **[AC-15] 存储契约与第一版进程内实现**（关联规则：`BR-14` | 类型：`正常主流程 + 异常拒绝`）
  - **Given（前置条件）**：第一版进程内存储；可重启进程；可模拟缺少存储依赖；记录按 §5.3 字段生成。
  - **When（触发动作）**：注册/登录/刷新/登出/`/me`；重启后复用旧 Cookie/token；启动时移除存储依赖。
  - **Then（预期结果与禁止副作用）**：第一版流程可用；重启后旧会话/refresh 失效，必须重新登录；缺少存储依赖时启动失败，不降级为无认证；不产生 MySQL/Redis 连接或迁移；并发 username/nonce/refresh 语义与目标契约一致。

- **[AC-16] 令牌与会话时限边界**（关联规则：`BR-05`、`BR-06` | 类型：`边界值`）
  - **Given（前置条件）**：可控时钟；access 15 分钟、idle 30 分钟、absolute 8 小时；可精确到秒/毫秒。
  - **When（触发动作）**：在 access 到期前、等于、之后 1 秒请求；在 idle/absolute 到期前、等于、之后 1 秒请求/刷新；连续业务成功后检查空闲；连续 refresh 后检查绝对截止。
  - **Then（预期结果与禁止副作用）**：到期前通过；等于即过期；access 过期返回 401 `ACCESS_TOKEN_EXPIRED`；idle/absolute 过期返回 401 `SESSION_EXPIRED`；只有业务成功推进 idle；refresh 不推进 idle；absolute 不因活动/刷新延长。

- **[AC-17] 端到端脚本**（关联规则：`BR-05`、`BR-06`、`BR-10`、`BR-11` | 类型：`正常主流程`）
  - **Given（前置条件）**：服务以测试配置启动；脚本使用 cookie jar；测试账号可用；脚本能读取响应头/体和 Cookie。
  - **When（触发动作）**：按“注册 → 登录 → `/me` → refresh → logout”执行；每一步带正确的 Cookie/Authorization/HMAC/timestamp/nonce；刷新后再次调用 `/me`；登出后再次调用 `/me`。
  - **Then（预期结果与禁止副作用）**：每一步返回预期状态和 code；登录设置会话/refresh Cookie；`/me` 成功且不泄露密钥；refresh 轮换 Cookie 并返回新 access/HMAC；登出清 Cookie 并撤销会话；登出后 `/me` 返回 401；脚本非零退出即失败，并输出每步证据。

- **[AC-18] 启动封存与依赖缺失**（关联规则：`BR-01`、`BR-03` | 类型：`异常拒绝 + 异常恢复`）
  - **Given（前置条件）**：注册表与 HTTP 服务器路由集合可被比较；可构造未登记路由、重复路由、受保护路由缺依赖、公开路由未显式声明。
  - **When（触发动作）**：执行 seal 并尝试启动；绕过注册入口直接添加路由；移除受保护路由所需依赖。
  - **Then（预期结果与禁止副作用）**：未登记/重复/缺依赖/公开未声明均启动失败，不开始监听；错误信息包含可定位的路由方法和路径；修复后重新 seal 可成功启动；运行期不会因为漏挂链而放行。

- **[AC-19] 会话对应用户缺失**（关联规则：`BR-05` | 类型：`异常拒绝`）
  - **Given（前置条件）**：存在一个有效会话记录，但其 `user_id` 对应的用户记录被删除或不可读；Cookie 与 HMAC 凭证格式合法。
  - **When（触发动作）**：用该会话请求 `/me` 或调用 refresh。
  - **Then（预期结果与禁止副作用）**：返回 401 `SESSION_INVALID` 并清涉事 Cookie；不返回用户数据、不签发新 access/refresh；不把“用户不存在”误报成会话过期或重放；其他会话不受影响。

- **[AC-20] 登录/刷新响应丢失与并发**（关联规则：`BR-06`、`BR-10` | 类型：`异常恢复 + 边界值`）
  - **Given（前置条件）**：登录或刷新已提交但客户端未收到完整响应；同一 refresh token 并发提交；可检查服务端实际提交状态。
  - **When（触发动作）**：登录响应丢失后检查 Cookie 并调用 refresh；刷新响应丢失后重试旧 refresh；并发提交同一 refresh。
  - **Then（预期结果与禁止副作用）**：登录 Cookie 已设置时，refresh 可恢复 access/HMAC；Cookie 未设置时只能重新登录；刷新响应丢失不自动重试，旧 token 已轮换则按 `REFRESH_TOKEN_REUSED` 处理并撤销当前会话；并发最多一个成功，其余不签发多份；任何恢复路径都不延长 absolute。

## 4. 业务流程、状态与异常

### 4.1 注册与登录

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 账号/会话存储
    SPA->>API: POST /api/v1/auth/register {username,password,display_name}
    API->>API: 校验注册开关、输入、限流
    API->>Store: 创建 active 账号（username 唯一）
    API-->>SPA: 200 RegisterRsp {code:0,msg:"OK",user_id}
    SPA->>API: POST /api/v1/auth/login {username,password}
    API->>API: 限流、bcrypt 比对（未知用户也做等价比较）
    API->>Store: 创建会话 + 初始 refresh token
    API-->>SPA: 200 LoginRsp {access_token,expires_in,signing_key}<br/>Set-Cookie: session, refresh
    Note over SPA: access/HMAC key 只放内存
```

### 4.2 受保护业务请求

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 安全状态存储
    SPA->>API: GET /api/v1/auth/me<br/>Bearer + session Cookie<br/>X-Timestamp/X-Nonce/X-Signature
    API->>API: 1. 验 JWT（算法/签发者/受众/类型/时间）
    API->>Store: 2. 解析会话（Cookie 密值摘要/期限/终止状态）
    API->>API: 3. 验 HMAC（方法/原始目标/Content-Type/body/Bearer/时间戳/nonce）
    API->>Store: 4. 原子准入（会话有效 + JWT 未过期 + 时间窗 + nonce 首次占用）
    API->>API: 5. 准入闸门 -> 绑定 Req -> 处理函数
    API->>Store: 6. 业务成功后推进空闲截止（不超绝对截止）
    API-->>SPA: 200 MeRsp {code:0,msg:"OK",user_id,username,display_name,session_id}
```

### 4.3 刷新与 F5 恢复

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 安全状态存储
    SPA->>API: POST /api/v1/auth/refresh<br/>session Cookie + refresh Cookie<br/>Origin + X-Requested-With
    API->>API: 校验 Origin/自定义头/限流
    API->>Store: 原子校验会话 + refresh 归属/轮换状态
    alt 校验通过
        API->>Store: 轮换 refresh，签发 access
        API-->>SPA: 200 RefreshRsp {access_token,expires_in,signing_key}<br/>Set-Cookie: 新 refresh
    else 已轮换 token 再次出现
        API->>Store: 撤销当前会话
        API-->>SPA: 401 REFRESH_TOKEN_REUSED + 清 Cookie
    else 会话/令牌过期或存储不明
        API-->>SPA: 401/503，不签发新凭证
    end
```

### 4.4 登出与上下线

```mermaid
sequenceDiagram
    participant SPA as 浏览器 SPA
    participant API as 管理后台 API
    participant Store as 安全状态存储
    SPA->>API: POST /api/v1/auth/logout<br/>session Cookie + Origin + X-Requested-With
    API->>API: 校验 Origin/自定义头/会话
    API->>Store: 撤销当前会话
    API-->>SPA: 200 LogoutRsp {code:0,msg:"OK"}<br/>Set-Cookie: 清 session/refresh
```

### 4.5 会话状态

```mermaid
stateDiagram-v2
    state "有效" as Active
    state "空闲过期" as IdleExpired
    state "绝对过期" as AbsoluteExpired
    state "已登出" as LoggedOut
    state "因重放终止" as ReusedEnded
    [*] --> Active: 登录成功
    Active --> Active: 业务成功推进 idle
    Active --> IdleExpired: 空闲满 30 分钟
    Active --> AbsoluteExpired: 登录满 8 小时
    Active --> LoggedOut: 本人登出
    Active --> ReusedEnded: refresh token 重放
    IdleExpired --> [*]
    AbsoluteExpired --> [*]
    LoggedOut --> [*]
    ReusedEnded --> [*]
```

### 4.6 refresh token 状态

```mermaid
stateDiagram-v2
    state "当前可用" as Current
    state "已轮换" as Rotated
    state "已过期" as Expired
    state "已撤销" as Revoked
    state "重放" as Reused
    [*] --> Current: 登录成功 / 刷新成功
    Current --> Rotated: 刷新成功
    Current --> Expired: now >= expires_at
    Current --> Revoked: 登出 / 会话终止
    Rotated --> Reused: 再次提交
    Rotated --> Expired: now >= expires_at
    Expired --> [*]
    Revoked --> [*]
    Reused --> [*]
```

- 同一时刻每个会话只有一个 `Current`。
- `Rotated` 记录保留到自然截止，用于重放识别；提交 `Rotated` 触发当前会话终止。
- `Expired` 不报重放；`Revoked` 不再参与刷新。

### 4.7 账号状态

```mermaid
stateDiagram-v2
    state "有效" as Active
    state "停用" as Disabled
    [*] --> Active: 注册/创建
    Active --> Disabled: 管理操作（本期不提供接口）
    Disabled --> Active: 管理操作（本期不提供接口）
```

- 第一版只创建 `Active`；`Disabled` 字段和状态保留，但没有管理接口。
- 若存储出现 `Disabled`，登录按 `INVALID_CREDENTIALS` 统一拒绝，不泄露账号状态。
- 与存量业务无衔接：没有既有账号数据或状态机需要兼容。

### 4.8 启动与关闭流程

```mermaid
flowchart TD
    A[加载并校验配置] --> B[注册组件: 业务模块, HTTP server 最后]
    B --> C[seal 路由与依赖校验]
    C -->|失败| C1[启动失败; 不监听]
    C -->|通过| D[正序 Start]
    D -->|失败| D1[逆序 Stop 已启动组件; 返回合并错误]
    D -->|成功| E[监听并运行]
    E --> F{收到信号 / HTTP 致命退出}
    F --> G[停止接收新请求 -> 排空在途 -> 逆序 Stop]
    G --> H[释放连接/进程退出]
```

### 4.9 逻辑数据流

```mermaid
flowchart LR
    R[RegisterReq] --> V[格式/限流/唯一]
    V --> U[(UserModel)]
    U --> RR[RegisterRsp]

    L[LoginReq] --> B[bcrypt/账号状态]
    B --> S[(SessionModel)]
    B --> RF[(RefreshTokenModel)]
    S --> AT[access JWT]
    S --> HK[HMAC key]
    AT --> LR[LoginRsp]
    HK --> LR
    S --> CK[Set-Cookie session/refresh]

    P[Protected Request] --> J[JWT/会话/HMAC]
    J --> N[(Nonce)]
    N --> H[Handler]
    H --> MR[MeRsp]
    H --> T[成功后推进 idle]

    F[Refresh Cookie] --> RO[原子校验+轮换]
    RO --> RF
    RO --> NR[RefreshRsp + 新 refresh Cookie]

    O[Logout] --> RV[撤销会话]
    RV --> S
    RV --> RF
    RV --> CL[清 Cookie]
```

| 数据 | 入口 | 规则/转换 | 存储 | 输出 |
| --- | --- | --- | --- | --- |
| username / display_name | 注册请求 | 去空白、格式/长度校验、唯一 | `UserModel` | RegisterRsp/MeRsp |
| password | 注册/登录请求 | 长度校验；bcrypt 哈希/比对；明文不落盘 | `UserModel.password_hash` | 不输出 |
| user_id | 服务端生成 | UUID | `UserModel` | RegisterRsp/MeRsp |
| sid / Cookie 密值 | 登录生成 | Secret 随机；只存 SHA-256 摘要 | `SessionModel` | session Cookie；MeRsp 的 session_id |
| HMAC key | 登录生成 | 32 字节随机；每会话稳定 | `SessionModel` | 登录/刷新响应 `signing_key` |
| refresh token | 登录/刷新生成 | 随机值；只存 SHA-256 摘要 | `RefreshTokenModel` | refresh Cookie |
| access JWT | 登录/刷新签发 | sub/sid/iat/exp/iss/aud/typ | 不落库 | 登录/刷新响应；客户端 Authorization |
| timestamp / nonce | 业务请求头 | 格式校验；时间窗；`(sid, nonce)` 原子占用 | nonce 键（TTL） | 不输出；只影响准入 |
| 限流计数 | IP/username/路由 | 令牌桶扣减 | 计数键 | 429 + Retry-After |
| request ID | 框架生成 | UUID | 不落库 | 响应头/错误体/日志 |

### 4.10 异常与边界处理

> 下表只写对外可观察结果和禁止副作用；具体 `ErrorCode` 数值见 §5.1.4。

| 场景 | 触发 | 对外结果 | 副作用/禁止 | 关联 AC |
| --- | --- | --- | --- | --- |
| 凭证错误 | 账号不存在/密码错误/账号停用 | 401 统一提示 | 不建会话、不泄露账号是否存在、未知用户也做等价 bcrypt | AC-11 |
| 用户名重复 | 注册并发/已存在 | 409 | 不覆盖已有账号、不自动登录 | AC-11 |
| 弱密码/非法用户名 | 长度/格式不满足 | 400 | 不创建账号 | AC-11 |
| 注册关闭 | 配置关闭 | 403 | 不创建账号 | AC-11 |
| 限流耗尽 | per-IP/per-username 桶空 | 429 + Retry-After | 不建会话/账号 | AC-12 |
| 缺 Bearer | 业务 API 只有 Cookie | 401 | 不进入业务 | AC-05/10 |
| access 无效/过期 | 签名/算法/声明/时间不符 | 401 | 不建/恢复会话 | AC-05 |
| 缺会话 Cookie | Protected 无 Cookie | 401 | 不进入业务 | AC-06 |
| 会话无效/已撤销 | 密值不匹配/已登出/已重放终止 | 401；清涉事 Cookie | 不进入业务、不复活 | AC-06 |
| 会话过期 | idle 或 absolute 到期 | 401；清 Cookie | 不进入业务 | AC-06/16 |
| 会话对应用户不存在 | 会话记录存在但用户记录缺失 | 401 `SESSION_INVALID`；清 Cookie | 不返回用户数据、不进入业务 | AC-19 |
| HMAC 失败 | 任一被签字节变化/头缺失/重复 | 401 | 不占 nonce、不绑定 body、不进入业务 | AC-08 |
| timestamp 越窗 | 客户端时钟错误/旧报文 | 401 | 不占 nonce、不进入业务 | AC-09 |
| nonce 重放 | 同一 `(sid, nonce)` | 409 | 不进入业务、不回收 nonce | AC-09 |
| Origin/头不合法 | 缺失/`null`/不匹配/无自定义头 | 403 | 不签发/不轮换凭证 | AC-10 |
| refresh 缺失/无效/过期 | 无 Cookie/未知/到期 | 401 | 不签发新 access、不清无关会话 | AC-07 |
| refresh 重放 | 已轮换 token 再现 | 401；撤销当前会话、清两个 Cookie | 不签发、不影响其他会话 | AC-07/20 |
| 存储不可用 | 会话/账号/refresh/nonce 读写失败 | 503 | 不进入业务、不宣称成功、不重试 | AC-06/07/09 |
| 并发注册 | 同名同时提交 | 一个 200，其余 409 | 不产生重复账号 | AC-11 |
| 并发刷新 | 同一 refresh 同时提交 | 最多一个成功；其余 401/按重放撤销 | 不签发多份 | AC-07/20 |
| 撤销与准入门竞态 | 签名后、准入前会话被撤销 | 401 | 不进入业务 | AC-09 |
| 登录响应丢失 | Cookie 可能已设置、body 丢失 | SPA 调 refresh 恢复；无 Cookie 则重登 | 不自动重复登录 | AC-17/20 |
| 刷新响应丢失 | 轮换可能已提交 | 不自动重试；重新登录 | 不把旧 refresh 当可用 | AC-07/20 |
| 登出时会话已失效 | 旧 Cookie/已过期 | 401 | 不宣称登出成功；客户端自行清本地凭证 | AC-06 |
| body 过大/Content-Type 错 | 超 1 MiB/非 application/json | 413/415 | 不调用处理函数 | AC-02 |
| panic | 处理函数/中间件 panic | 500 通用错误 | 不泄露堆栈、不继续业务 | AC-14 |
| 请求 ID 生成失败 | 服务端随机源失败 | 503 | 不进入业务 | AC-14 |
| 启动失败 | 路由/依赖/监听失败 | 启动错误，不监听 | 不提供半可用服务 | AC-13/18 |
| 关闭超时 | 在途请求未排空 | 强制关闭并记录 | 不跳过后续组件清理 | AC-13 |
| 权限不足 | 第一版无 RBAC | 未认证 401；已认证 `/me` 放行 | 不返回他人数据、不提供管理员接口 | AC-05/06 |

### 4.11 阶段四新增边界规则

1. **会话对应用户缺失**：会话记录存在但用户记录不存在 → 401 `SESSION_INVALID` 并清 Cookie；不返回用户数据。
2. **登录响应丢失**：Cookie 已设置时 SPA 调 refresh 恢复 access/HMAC；Cookie 未设置时只能重新登录。
3. **刷新响应丢失/并发**：不自动重试；旧 refresh 已轮换按 `REFRESH_TOKEN_REUSED` 处理并撤销当前会话；会话已过期/无效时优先返回会话错误。
4. 以上规则已写入 BR-05/06/10 和 AC-19/20；不引入新的错误码。

## 5. 全栈数据结构与契约定义

> 路径说明：按项目规范，Protobuf 源放 `assets/proto/`，生成物放 `pb/`，配置放 `assets/local/`、`assets/develop/`、`assets/release/`，迁移放 `assets/migrations/`。Schema 模板中的 `proto/`、`common/pb/`、`deployments/` 为通用占位，本项目按上述实际路径执行；第一版不写迁移。

### 5.1 接口契约

#### 5.1.0 接口协作点清单

| ID | 接口 | 提供方 | 消费方 | 对应流程 | 认证/档位 | 同步/异步 | 幂等 | 超时/重试 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| I-01 | `POST /api/v1/auth/register` | API | 访客/浏览器 | F-01 | Public + 限流 | 同步 | 否（唯一冲突 409） | 超时后可重试；409 表示已创建 |
| I-02 | `POST /api/v1/auth/login` | API | 访客/浏览器 | F-02 | Public + 限流 | 同步 | 否（每次建新会话） | 不建议自动重试；丢失则重登 |
| I-03 | `POST /api/v1/auth/logout` | API | 已登录用户 | F-05 | SessionOnly | 同步 | 否（已失效 401） | 不自动重试；401 视为已登出 |
| I-04 | `POST /api/v1/auth/refresh` | API | SPA | F-04 | SessionOnly | 同步 | 否（refresh 单次轮换） | 不自动重试；丢失则重登 |
| I-05 | `GET /api/v1/auth/me` | API | 已登录用户 | F-03 | Protected | 同步 | 是（安全 GET） | 用新 nonce/timestamp 可重试 |
| I-06 | 路由注册契约 | 框架 | 模块开发者 | F-06/注册 | 启动期 | 同步 | 不适用 | 启动失败即失败，不重试 |
| I-07 | `Handler` / `IRsp` 契约 | 框架 | 模块开发者 | F-03 | 请求期 | 同步 | 每请求一次 | 不自动重试 |
| I-08 | 组件生命周期契约 | 框架 | 模块/第三方包装 | F-06 | 启停期 | 同步 | 不适用 | 启动失败回滚；关闭不重试 |

第一版没有异步事件、消息队列、定时任务或批量接口。

#### 5.1.1 框架公共契约

```go
// Handler 是模块注册的唯一业务处理函数范式。
// R、T 以值类型实例化；*R、*T 是生成的 Protobuf 消息指针。
type Handler[R any, T any] func(*gin.Context, *R, *T) error

// IRsp 由 pbtool 为每个 XxxRsp 生成实现。
type IRsp interface {
    SetErrorRsp(code int32, msg string)
}
```

- 路由声明必须包含：HTTP 方法、路径、安全档位（Public/SessionOnly/Protected）、Req 类型、Rsp 类型、处理函数、模块中间件、是否协议端点。
- 统一响应信封：成功 `code=0, msg="OK"`；错误 `code!=0`；业务字段从编号 3 开始；`code` 与 `msg` 固定编号 1、2，不得复用。
- 协议端点（Raw）只允许 Public，不经过统一 JSON 信封；第一版仅用于登录/注册等公开协议入口，若后续需要 OAuth 回调再使用。
- 框架错误（限流、认证、会话、签名、防重放、闸门、恢复）写共享 `ErrorRsp`；处理函数返回的错误写回本路由的 `T` 错误信封。
- 请求/响应编码：ProtoJSON；字段名 `snake_case`；`code` 输出 JSON 整数；`int64` 输出十进制字符串；未知请求字段拒绝；响应显式输出 `code=0`。
- 公共安全链顺序：
  - Public：全局链（request ID/trace/access log/recover/rate limit）→ 模块中间件 → 处理函数。
  - SessionOnly：全局链 → Origin → 自定义头 → 会话 → 会话闸门 → 模块中间件 → 处理函数。
  - Protected：全局链 → JWT → 会话 → HMAC → 防重放（原子）→ 准入闸门 → 绑定 Req → 模块中间件 → 处理函数。
- 模块中间件只能追加在档位链之后；不允许重排、删除或按路由关闭公共安全阶段。

| 契约 | 形状与语义 | 消费方 | 兼容性 |
| --- | --- | --- | --- |
| `Handler[R, T]` | `func(*gin.Context, *R, *T) error`；R/T 值类型；`*R/*T` 为 Protobuf 消息指针 | 模块开发者 | 第一版冻结；修改需同步所有模块 |
| `IRsp` | `SetErrorRsp(code int32, msg string)`；所有 `XxxRsp` 由 `pbtool` 生成 | 框架/模块 | 字段 `code=1/msg=2` 固定 |
| 路由声明 | 方法、路径、档位、Req/Rsp、处理函数、模块中间件、是否 Raw | 模块开发者 | 档位固定；Raw 只允许 Public |
| 三档链 | Public / SessionOnly / Protected；顺序固定；模块中间件只能追加 | 框架/模块 | 不允许按路由关闭公共阶段 |
| `Component` | `Name() string`、`Start(ctx) error`、`Stop(ctx) error`；HTTP 最后注册、最先关闭 | 模块/第三方包装 | 第一版冻结 |
| HTTP 传输 | 同步监听、超时、优雅关闭、致命退出上报 | 程序入口 | 第一版冻结 |
| `pbtool` | AST 扫描 `.pb.go`；校验 `Code int32`/`Msg string`；生成 `*_rsp.pb.go` | 构建脚本 | 生成失败即构建失败 |

#### 5.1.2 HTTP 路由

| 方法 | 路径 | 档位 | Req / Rsp | 成功 | 关键副作用 |
| --- | --- | --- | --- | --- | --- |
| `POST` | `/api/v1/auth/register` | Public | `RegisterReq` / `RegisterRsp` | 200 | 创建账号；不建会话、不下发 token |
| `POST` | `/api/v1/auth/login` | Public | `LoginReq` / `LoginRsp` | 200 | 建会话 + refresh；设置两个 Cookie；返回 access/HMAC |
| `POST` | `/api/v1/auth/logout` | SessionOnly | `LogoutReq` / `LogoutRsp` | 200 | 撤销当前会话；清两个 Cookie |
| `POST` | `/api/v1/auth/refresh` | SessionOnly | `RefreshReq` / `RefreshRsp` | 200 | 轮换 refresh；返回新 access/HMAC；设置新 refresh Cookie |
| `GET` | `/api/v1/auth/me` | Protected | `MeReq` / `MeRsp` | 200 | 返回当前用户/会话；不返回密钥 |

#### 5.1.3 Protobuf 接口消息

```proto
syntax = "proto3";
package platformadmin.auth.v1;
option go_package = "platform-admin/pb;pb";

// 注册请求；公开接口，不携带业务凭证。
message RegisterReq {
  string username = 1;      // 登录名，3-32 位字母数字下划线
  string password = 2;      // 明文密码，仅用于本次请求的 bcrypt 哈希
  string display_name = 3;  // 可选显示名；空值时使用 username
}

// 注册结果；不建立会话、不下发 token。
message RegisterRsp {
  int32  code    = 1;  // 统一结果码；成功为 0
  string msg     = 2;  // 面向调用方的安全提示；成功为 OK
  string user_id = 3;  // 服务端生成的用户标识，成功必填
}

// 登录请求。
message LoginReq {
  string username = 1;  // 登录名
  string password = 2;  // 明文密码，仅用于本次请求的 bcrypt 比对
}

// 登录结果；refresh token 只通过 HttpOnly Cookie 下发。
message LoginRsp {
  int32  code        = 1;  // 统一结果码；成功为 0
  string msg         = 2;  // 面向调用方的安全提示；成功为 OK
  string access_token = 3; // HS256 access JWT，成功必填
  int64  expires_in  = 4;  // access 剩余有效秒数，成功必填；ProtoJSON 为字符串
  string signing_key = 5;  // 当前会话 HMAC key 的 Base64URL，无填充；成功必填
}

// 登出请求；凭证来自 Cookie，不携带请求体。
message LogoutReq {}

// 登出结果。
message LogoutRsp {
  int32  code = 1;  // 统一结果码；成功为 0
  string msg  = 2;  // 面向调用方的安全提示；成功为 OK
}

// 刷新请求；refresh 凭证来自 HttpOnly Cookie，不携带请求体。
message RefreshReq {}

// 刷新结果；refresh token 只通过 HttpOnly Cookie 轮换。
message RefreshRsp {
  int32  code         = 1;  // 统一结果码；成功为 0
  string msg          = 2;  // 面向调用方的安全提示；成功为 OK
  string access_token = 3;  // 新的 HS256 access JWT，成功必填
  int64  expires_in   = 4;  // access 剩余有效秒数，成功必填；ProtoJSON 为字符串
  string signing_key  = 5;  // 当前会话 HMAC key 的 Base64URL，无填充；成功必填
}

// 当前用户请求。
message MeReq {}

// 当前用户结果；不包含 JWT、Cookie、HMAC key 或密码。
message MeRsp {
  int32  code         = 1;  // 统一结果码；成功为 0
  string msg          = 2;  // 面向调用方的安全提示；成功为 OK
  string user_id      = 3;  // 当前用户标识
  string username     = 4;  // 当前登录名
  string display_name = 5;  // 当前显示名
  string session_id   = 6;  // 当前会话标识，非 Cookie 秘密
}

// 框架/中间件拒绝响应；处理函数错误写回本路由 Rsp。
message ErrorRsp {
  int32  code       = 1;  // 非零统一错误码
  string msg        = 2;  // 面向调用方的安全提示，不透传内部/上游原文
  string request_id = 3;  // 服务端生成的请求标识，与 X-Request-ID 一致
}
```

- `RegisterRsp`/`LoginRsp`/`RefreshRsp`/`MeRsp` 等所有 `XxxRsp` 必须被 `pbtool` 生成 `SetErrorRsp`。
- `ErrorRsp` 也遵守 `code=1/msg=2`，`request_id=3`；它不替代业务 Rsp 的成功字段。
- 第一版不定义 `TokenPair`、refresh token 响应字段；refresh token 只存在于 HttpOnly Cookie。
- `expires_in` 用 `int64` 秒；JWT `iat/exp` 用 Unix 秒；存储时间用 Unix 毫秒。

#### 5.1.3.1 字段存在性与类型语义

- Proto3 无 `required`；契约层必填字段缺失/空串按业务校验拒绝，具体错误码见 §5.1.4。
- 显式 `null` 视为未设置；非 `null` 类型错误一律 400 `INVALID_REQUEST`。
- 未知请求字段拒绝（ProtoJSON 严格模式）；响应不得输出未声明字段。
- `POST` 空 body 等价 `{}`；`GET` 不读 body。
- `expires_in` 为十进制字符串；`signing_key` 为 32 字节 Base64URL 无填充；`user_id`、`session_id` 为小写 UUID。
- `refresh_token` 不出现在任何 JSON；只通过 HttpOnly Cookie。

#### 5.1.4 错误码 enum

```proto
syntax = "proto3";
package platformadmin.auth.v1;
option go_package = "platform-admin/pb;pb";

// 项目统一错误码；0 仅表示成功，不作拒绝码。
enum ErrorCode {
  ERROR_CODE_UNSPECIFIED = 0;  // 默认值，不表示成功也不作为拒绝码发送

  ERROR_CODE_INVALID_REQUEST         = 1001;  // 400 请求格式、字段类型或未知字段错误
  ERROR_CODE_WEAK_PASSWORD           = 1002;  // 400 密码长度/强度不满足
  ERROR_CODE_INVALID_USERNAME        = 1003;  // 400 用户名格式/长度不满足
  ERROR_CODE_PAYLOAD_TOO_LARGE       = 1004;  // 413 请求体超过 1 MiB
  ERROR_CODE_UNSUPPORTED_MEDIA_TYPE  = 1005;  // 415 Content-Type 不是 application/json

  ERROR_CODE_INVALID_CREDENTIALS     = 1101;  // 401 用户名或密码错误，统一不提原因
  ERROR_CODE_USERNAME_CONFLICT       = 1102;  // 409 用户名已存在
  ERROR_CODE_REGISTRATION_DISABLED   = 1103;  // 403 注册开关关闭

  ERROR_CODE_SESSION_REQUIRED        = 1201;  // 401 未携带会话 Cookie
  ERROR_CODE_SESSION_INVALID         = 1202;  // 401 会话不存在、已终止或密值不匹配
  ERROR_CODE_SESSION_EXPIRED         = 1203;  // 401 会话达到空闲或绝对截止

  ERROR_CODE_ACCESS_TOKEN_REQUIRED   = 1301;  // 401 未提供显式 Bearer access token
  ERROR_CODE_ACCESS_TOKEN_INVALID    = 1302;  // 401 access token 格式/签名/类型/绑定不符
  ERROR_CODE_ACCESS_TOKEN_EXPIRED    = 1303;  // 401 access token 自身到期

  ERROR_CODE_REFRESH_TOKEN_REQUIRED  = 1401;  // 401 未提供 refresh Cookie
  ERROR_CODE_REFRESH_TOKEN_INVALID   = 1402;  // 401 refresh token 未知/错绑/格式错误
  ERROR_CODE_REFRESH_TOKEN_EXPIRED   = 1403;  // 401 refresh token 自然到期
  ERROR_CODE_REFRESH_TOKEN_REUSED    = 1404;  // 401 已轮换 token 再次出现，当前会话终止

  ERROR_CODE_SIGNATURE_INVALID       = 1501;  // 401 HMAC 头/签名/被签字节不匹配
  ERROR_CODE_TIMESTAMP_INVALID       = 1502;  // 401 X-Timestamp 格式错误
  ERROR_CODE_NONCE_INVALID           = 1503;  // 401 X-Nonce 格式错误
  ERROR_CODE_REQUEST_EXPIRED         = 1504;  // 401 timestamp 越出允许窗口
  ERROR_CODE_REPLAY_DETECTED         = 1505;  // 409 同一 (sid, nonce) 已占用

  ERROR_CODE_RATE_LIMITED            = 1601;  // 429 限流耗尽

  ERROR_CODE_ORIGIN_REJECTED         = 1701;  // 403 Origin 缺失/null/不匹配或跨源
  ERROR_CODE_CSRF_HEADER_REQUIRED    = 1702;  // 403 缺少/错误的自定义请求头

  ERROR_CODE_SECURITY_CHAIN_INVALID  = 1801;  // 500 安全链漏挂/错序/闸门缺失
  ERROR_CODE_SECURITY_STORE_UNAVAILABLE = 1802;  // 503 安全/账号存储不可用或结果不明
  ERROR_CODE_INTERNAL_ERROR          = 1803;  // 500 未归类内部错误，统一通用文案
  ERROR_CODE_SERVICE_UNAVAILABLE     = 1804;  // 503 服务暂时不可用（request ID 生成失败/依赖未就绪）
}
```

- HTTP 状态映射：400←1001-1003；401←1101、1201-1203、1301-1303、1401-1404、1501-1504；403←1103、1701、1702；409←1102、1505；413←1004；415←1005；429←1601；500←1801、1803；503←1802、1804。
- 启动错误（`INVALID_ROUTE_DECLARATION`、`DUPLICATE_ROUTE`、`ROUTE_AUDIT_MISMATCH`、`SECURITY_DEPENDENCY_MISSING`、`INVALID_RSP_CONTRACT`、`INVALID_COMPONENT`、`RSP_FIELD_MISSING` 等）不是对外错误码，不写入上述 enum；它们让启动/生成失败。

#### 5.1.4.1 错误优先级

**通用信封**：请求格式/大小/Content-Type 先于认证。
1. `1001` JSON/字段类型/未知字段错误。
2. `1004` body 超限；`1005` Content-Type 错误。
3. `1804` request ID 生成失败/依赖未就绪；不进入业务。

**Protected**（按链顺序）：
1. `1301` 缺 Bearer / 多值 / 非 Bearer。
2. `1302` 格式/签名/算法/类型/声明错误；`1303` access 过期。
3. `1201` 缺会话 Cookie；`1202` 会话无效/已终止/密值不匹配/用户不存在；`1203` 会话过期。
4. `1202` JWT `sub`/`sid` 与会话不一致。
5. `1501` 签名失败；`1502`/`1503` 头格式错误；`1504` 时间戳越窗。
6. `1505` nonce 重放。
7. `1802` 存储不可用；`1801` 闸门/链异常；`1803` 内部错误。

**SessionOnly（refresh/logout）**：
1. `1701` Origin 缺失/`null`/不匹配；`1702` 自定义头缺失/错误。
2. `1201` 缺会话；`1202` 会话无效/已终止/用户不存在；`1203` 会话过期。
3. refresh 端点：`1401` 缺 refresh；`1402` 无效/错绑；`1403` 过期；只有会话仍有效且 token 已轮换时才报 `1404`。
4. `1802` 存储不可用。

**登录/注册**：
1. `1601` 限流耗尽。
2. `1001`/`1002`/`1003` 格式/密码/用户名错误。
3. `1101` 凭证错误；`1102` 用户名冲突；`1103` 注册关闭。
4. `1802` 存储不可用。

**优先级原则**：
- 会话已过期/无效时，不把 refresh 错误报成重放；先报会话错误。
- 只有会话仍有效、refresh token 已轮换时，才报 `1404` 并撤销当前会话。
- 存储不可用时不推断“重放/撤权”，只报 503。
- access 过期先于会话错误（链顺序），客户端按 `1303` 调 refresh；refresh 再返回会话错误。

#### 5.1.4.2 兼容与版本策略

- **没有已发布接口/消费方**：第一版首发，无向后兼容包袱，无需迁移或废弃计划。
- **Protobuf**：字段编号固定、不复用；删除字段用 `reserved`；枚举保留 0；只做增量字段；JSON `snake_case`；`int64` 输出字符串；未知字段拒绝。
- **URL/包版本**：`/api/v1` + `platformadmin.auth.v1`；破坏性变更开 `/api/v2` 或新 proto 包，不静默改语义。
- **错误码**：只增不改；客户端按 HTTP 状态 + 已知 `code` 分支；未知非零 code 一律视为失败，显示 `msg`。
- **HMAC**：协议版本写在首行 `GM-HMAC-V1`；变更需新版本前缀/新头或显式协商，客户端不降级。
- **Cookie/头**：名字、Path、SameSite、属性都是契约；修改会使已有会话失效，必须与前端一起发布。
- **框架 API**：仓库内使用，第一版冻结 `Handler/IRsp/Component` 签名；变更需同步所有模块并重新生成。

#### 5.1.5 安全协议与请求头

- **认证头**：`Authorization: Bearer <access JWT>`；只接受一个头；不接受 Cookie 替代。
- **会话 Cookie**：`__Host-admin_session=<sid>.<secret>`；`HttpOnly; Secure; SameSite=Lax; Path=/`；不设 `Domain`；`Max-Age` = 绝对截止剩余时间。
- **refresh Cookie**：`__Secure-admin_refresh=<opaque>`；`HttpOnly; Secure; SameSite=Strict; Path=/api/v1/auth/refresh`；不设 `Domain`；`Max-Age` = 会话绝对截止剩余时间。
- **签名头**：`X-Timestamp`（Unix 毫秒十进制）、`X-Nonce`（32 位小写十六进制）、`X-Signature`（64 位小写十六进制）。
- **签名原文**：

```text
GM-HMAC-V1
HTTP_METHOD
RAW_PATH_AND_QUERY
CONTENT_TYPE
HEX(SHA256(RAW_BODY))
HEX(SHA256(BEARER_TOKEN))
TIMESTAMP
NONCE
```

- **时间窗**：`now - 300s ≤ timestamp ≤ now + 30s`；nonce TTL 360 秒；服务端存储 UTC 毫秒时钟为最终裁决。
- **JWT**：HS256；`iss`、`aud`、`sub`（user_id）、`sid`、`iat`、`exp`、`typ="access"`；access 15 分钟；允许 ≤30 秒时钟偏差；算法白名单；token ≤4096 字节。
- **Origin/自定义头**：Cookie 端点要求 `Origin` 与 `server.public_origin` 完全一致（scheme/host/port）；要求 `X-Requested-With: XMLHttpRequest`；拒绝缺失、`null`、不匹配和跨源凭证请求。
- **响应头**：`X-Request-ID`；`Cache-Control: no-store`；`Content-Type: application/json`。
- **CORS**：不开放跨源凭证；不返回 `Access-Control-Allow-Origin` 通配；预检不授权。

#### 5.1.6 字段校验与脱敏

| 字段/凭证 | 来源与约束 | 脱敏/日志 |
| --- | --- | --- |
| `username` | 用户输入；去首尾空白；3–32 位 `[A-Za-z0-9_]`；区分大小写唯一 | 可记录；不记录密码 |
| `password` | 用户输入；注册 8–72 字节，登录 1–72 字节；bcrypt 哈希/比对；不回显 | 严禁日志/响应/错误 |
| `display_name` | 用户输入；≤64 字符；去首尾空白；拒绝控制字符；缺省 username | 可记录 |
| `user_id` | 服务端 UUIDv4 小写 | 可记录 |
| `sid` | 服务端 UUIDv4 小写；非 Cookie 秘密 | 可记录（非秘密标识） |
| Cookie 密值 | 32 字节随机 Base64URL；只存 SHA-256 摘要 | 严禁日志/响应 |
| HMAC key | 32 字节随机 Base64URL；存服务端 | 严禁日志；只在登录/刷新响应返回 |
| access JWT | 服务端签发；sub/sid/exp 等 | 严禁日志；只在 Authorization |
| refresh token | 32 字节随机 Base64URL；只存 SHA-256 摘要 | 严禁日志/响应 body；只在 HttpOnly Cookie |
| nonce/timestamp/signature | 客户端生成/计算 | 可记录格式，不记录签名原文 |
| request_id | 服务端 UUID | 可记录；响应头和错误体 |
| `msg` | 映射后的安全文案 | 不透传 SQL/上游/内部错误 |

### 5.2 业务配置结构

```yaml
# assets/local/config.example.yaml（develop/release 同结构，真实密钥用环境变量）
server:
  addr: ":8080"
  public_origin: "http://localhost:3000"   # 必须与浏览器实际源完全一致
  read_header_timeout: 5s
  read_timeout: 15s
  write_timeout: 30s
  idle_timeout: 60s
  shutdown_timeout: 15s
  max_body_bytes: 1048576                  # 1 MiB
  trusted_proxies: []                      # 默认不信任 X-Forwarded-For

security:
  jwt:
    issuer: "platform-admin"
    audience: "platform-admin-web"
    algorithm: "HS256"                     # 第一版固定；以后可切 EdDSA
    key: "${ADMIN_JWT_KEY}"                # 环境注入，≥32 字节
    key_id: "v1"
    access_ttl: 15m
    leeway: 30s
  session:
    cookie_name: "__Host-admin_session"
    idle_ttl: 30m
    absolute_ttl: 8h
  refresh:
    cookie_name: "__Secure-admin_refresh"
    cookie_path: "/api/v1/auth/refresh"
    ttl: 8h
  hmac:
    window_past: 5m
    window_future: 30s
    nonce_ttl: 6m
  cookies:
    secure: true
    session_same_site: "Lax"
    refresh_same_site: "Strict"
  csrf:
    request_header: "X-Requested-With"
    request_header_value: "XMLHttpRequest"

auth:
  registration_enabled: true               # 生产按 Q-07 确认，默认生产应关闭
  password_min_length: 8
  password_max_bytes: 72
  username_pattern: "^[A-Za-z0-9_]{3,32}$"
  display_name_max_length: 64
  bcrypt_cost: 10                          # 生产可按安全评审提高

rate_limit:
  login:
    per_ip: "10/m"
    per_username: "5/m"
  register:
    per_ip: "5/h"

logging:
  level: "info"
  format: "json"

trace:
  enabled: true
  header: "traceparent"
```

- 配置按基础设施/业务分组；`server`、`security`、`logging`、`trace` 是全局基础设施分组，`auth`、`rate_limit` 属于 auth 模块配置。
- 真实密钥、JWT key、Cookie 材料、数据库/Redis 凭据不得入库；示例只保留环境变量占位。
- `public_origin` 不带路径和尾斜杠；Cookie 端点的 Origin 精确比较使用它。
- 第一版不使用 MySQL/Redis 配置；生产适配时再增加 `database`、`redis` 分组，不改变现有字段语义。
- 时长单位使用 Go duration 字符串；`rate_limit` 使用 `<次数>/<窗口>`，窗口支持 `s/m/h`。

#### 5.2.1 配置字段规则

| 字段 | 类型 | 默认 | 范围/约束 | 校验失败 |
| --- | --- | --- | --- | --- |
| `server.addr` | string | `:8080` | 合法 host:port | 启动失败 |
| `server.public_origin` | string | `http://localhost:3000` | 只含 scheme/host/可选 port；无 path/query/fragment/尾斜杠；develop/release 必须 https | 启动失败 |
| `server.read_header_timeout` | duration | `5s` | >0；≤ read_timeout | 启动失败 |
| `server.read_timeout` | duration | `15s` | >0 | 启动失败 |
| `server.write_timeout` | duration | `30s` | >0 | 启动失败 |
| `server.idle_timeout` | duration | `60s` | >0 | 启动失败 |
| `server.shutdown_timeout` | duration | `15s` | >0 | 启动失败 |
| `server.max_body_bytes` | int | `1048576` | 1..10 MiB；与 HMAC body 上限一致 | 启动失败 |
| `server.trusted_proxies` | []string | `[]` | 合法 CIDR；为空时忽略 X-Forwarded-For | 启动失败 |
| `security.jwt.issuer` | string | `platform-admin` | 非空 | 启动失败 |
| `security.jwt.audience` | string | `platform-admin-web` | 非空 | 启动失败 |
| `security.jwt.algorithm` | enum | `HS256` | 第一版只允许 HS256 | 启动失败 |
| `security.jwt.key` | string(env) | 无 | ≥32 字节；不得入库/日志 | 启动失败 |
| `security.jwt.key_id` | string | `v1` | 非空；当前只有一个 key | 启动失败 |
| `security.jwt.access_ttl` | duration | `15m` | >0；< session.idle_ttl | 启动失败 |
| `security.jwt.leeway` | duration | `30s` | 0..30s | 启动失败 |
| `security.session.cookie_name` | string | `__Host-admin_session` | secure=true 时必须 `__Host-` 前缀；无 Domain | 启动失败 |
| `security.session.idle_ttl` | duration | `30m` | > access_ttl；≤ absolute_ttl | 启动失败 |
| `security.session.absolute_ttl` | duration | `8h` | ≥ idle_ttl；>0 | 启动失败 |
| `security.refresh.cookie_name` | string | `__Secure-admin_refresh` | secure=true 时必须 `__Secure-` 前缀；无 Domain | 启动失败 |
| `security.refresh.cookie_path` | string | `/api/v1/auth/refresh` | 必须等于 refresh 路由路径 | 启动失败 |
| `security.refresh.ttl` | duration | `8h` | >0；≤ absolute_ttl | 启动失败 |
| `security.hmac.window_past` | duration | `5m` | >0 | 启动失败 |
| `security.hmac.window_future` | duration | `30s` | ≥0 | 启动失败 |
| `security.hmac.nonce_ttl` | duration | `6m` | ≥ window_past + window_future + 30s | 启动失败 |
| `security.cookies.secure` | bool | `true` | develop/release 必须 true；local 可 false 但 Cookie 名不得使用 `__Host-` 或 `__Secure-` | 启动失败 |
| `security.cookies.session_same_site` | enum | `Lax` | `Lax`/`Strict` | 启动失败 |
| `security.cookies.refresh_same_site` | enum | `Strict` | 安全环境必须 `Strict`；local 测试可用 `Strict`/`Lax` | 启动失败 |
| `security.csrf.request_header` | string | `X-Requested-With` | 非空；不得是标准危险头 | 启动失败 |
| `security.csrf.request_header_value` | string | `XMLHttpRequest` | 非空 | 启动失败 |
| `auth.registration_enabled` | bool | local true；develop/release false | 生产必须 false 或经审批 | 启动失败/发布检查 |
| `auth.password_min_length` | int | `8` | 8..72 | 启动失败 |
| `auth.password_max_bytes` | int | `72` | ≥min；≤72（bcrypt 上限） | 启动失败 |
| `auth.username_pattern` | regex | `^[A-Za-z0-9_]{3,32}$` | 必须编译通过；匹配长度 3..32 | 启动失败 |
| `auth.display_name_max_length` | int | `64` | 1..128 | 启动失败 |
| `auth.bcrypt_cost` | int | local 10；develop/release 12 | 10..14 | 启动失败 |
| `rate_limit.login.per_ip` | string | `10/m` | `<n>/<s|m|h>`；n>0 | 启动失败 |
| `rate_limit.login.per_username` | string | `5/m` | 同上 | 启动失败 |
| `rate_limit.register.per_ip` | string | `5/h` | 同上 | 启动失败 |
| `logging.level` | enum | `info` | debug/info/warn/error | 启动失败 |
| `logging.format` | enum | `json` | json/text | 启动失败 |
| `trace.enabled` | bool | `true` | — | 启动失败（类型） |
| `trace.header` | string | `traceparent` | 非空 | 启动失败 |

- 配置加载必须严格解码；未知键拒绝启动；真实密钥、JWT key、Cookie 材料、数据库/Redis 凭据不得入库。
- 跨字段校验：`access_ttl < idle_ttl ≤ absolute_ttl`；`refresh.ttl ≤ absolute_ttl`；`nonce_ttl ≥ window_past + window_future + 30s`；`refresh.cookie_path` 必须等于 refresh 路由路径；`secure=false` 时 Cookie 名不得使用 `__Host-` 或 `__Secure-`。

#### 5.2.2 环境差异

| 字段 | local | develop | release |
| --- | --- | --- | --- |
| `server.public_origin` | `http://localhost:3000` | `https://admin-dev.example.com` | `https://admin.example.com` |
| `security.cookies.secure` | false（测试例外） | true | true |
| Cookie 名 | `admin_session` / `admin_refresh`（测试例外） | `__Host-admin_session` / `__Secure-admin_refresh` | `__Host-admin_session` / `__Secure-admin_refresh` |
| `auth.registration_enabled` | true | false | false |
| `auth.bcrypt_cost` | 10 | 12 | 12 |
| `security.jwt.key` | 环境变量 | 环境变量 | 环境变量 |
| `logging.level` | debug | info | info |
| `server.trusted_proxies` | 空 | 反代 CIDR | 反代 CIDR |

- 本地 `secure=false` 只在 local/测试使用；develop/release 必须 `secure=true` 且会话 Cookie 名使用 `__Host-`、refresh Cookie 名使用 `__Secure-`。
- 真实 JWT key、Cookie 材料、未来 MySQL/Redis 凭据只由环境变量/部署系统注入，示例不含真实值。

### 5.3 存储数据结构

#### 5.3.1 独立存储 Protobuf 消息

```proto
syntax = "proto3";
package platformadmin.auth.storage.v1;
option go_package = "platform-admin/pb;pb";

// 用户状态；第一版只创建 ACTIVE，停用/启用接口不在本期。
enum UserStatus {
  USER_STATUS_UNSPECIFIED = 0;  // 默认值，不写入业务记录
  USER_STATUS_ACTIVE      = 1;  // 可登录
  USER_STATUS_DISABLED    = 2;  // 不可登录（本期只保留字段，不提供管理接口）
}

// 用户记录；MySQL 为权威存储，第一版进程内实现同字段。
message UserModel {
  string     user_id       = 1;  // UUIDv4 小写，主键
  string     username      = 2;  // 登录名，唯一、区分大小写
  string     password_hash = 3;  // bcrypt 哈希，不保存明文
  string     display_name  = 4;  // 显示名；缺省时等于 username
  UserStatus status        = 5;  // 账号状态
  uint64     created_at    = 6;  // 创建时间，Unix 毫秒
  uint64     updated_at    = 7;  // 最后更新时间，Unix 毫秒
  uint64     version       = 8;  // 更新版本号，供未来 CAS；首版只读/递增
}

// 会话终止原因。
enum SessionEndReason {
  SESSION_END_REASON_UNSPECIFIED = 0;          // 默认值，不写入
  SESSION_END_REASON_LOGOUT      = 1;          // 本人登出
  SESSION_END_REASON_REFRESH_REUSED = 2;       // refresh token 重放终止
}

// 会话记录；生产目标为 Redis，第一版进程内实现同字段。
message SessionModel {
  string           session_id          = 1;  // sid，UUIDv4 小写
  string           user_id             = 2;  // 所属用户
  bytes            cookie_secret_hash  = 3;  // Cookie 密值的 SHA-256，32 字节
  bytes            hmac_key            = 4;  // 会话 HMAC key；不得进日志，生产按部署要求保护
  uint64           created_at          = 5;  // 登录时间，Unix 毫秒
  uint64           last_activity_at    = 6;  // 最近成功业务活动，Unix 毫秒
  uint64           idle_expires_at     = 7;  // 空闲截止，Unix 毫秒
  uint64           absolute_expires_at = 8;  // 绝对截止，Unix 毫秒
  optional uint64  ended_at            = 9;  // 终止时间；未终止时为空
  SessionEndReason end_reason          = 10; // 终止原因；未终止时为 UNSPECIFIED
}

// refresh token 记录；生产目标为 Redis，第一版进程内实现同字段。
message RefreshTokenModel {
  bytes           token_hash  = 1;           // 不透明 token 的 SHA-256，32 字节
  string          session_id  = 2;           // 所属会话
  string          user_id     = 3;           // 所属用户
  uint64          issued_at   = 4;           // 签发时间，Unix 毫秒
  uint64          expires_at  = 5;           // 自然截止，Unix 毫秒；不超过会话绝对截止
  optional uint64 rotated_at  = 6;           // 成功轮换时间；未轮换时为空
  uint64          generation  = 7;           // 轮换代次，从 1 开始递增
}
```

- 存储消息不复用 Req/Rsp；`code/msg` 不是存储字段。
- 时间统一 Unix 毫秒；JWT 秒在边界转换；`optional` 未发生时为 SQL NULL，不用 0 代替。
- 摘要统一 SHA-256，`bytes` 对应 `BINARY(32)`；`sid`/`user_id` 为小写 UUID，`CHAR(36)`。
- `SessionModel.cookie_secret_hash` 只存摘要；`hmac_key` 是会话签名材料，日志/响应不得输出，生产存储需按部署密钥保护。
- `RefreshTokenModel` 只存摘要和轮换状态；不存 token 原文。

#### 5.3.1.1 字段级存储规则

| 记录 | 字段 | 规则 |
| --- | --- | --- |
| `UserModel` | `user_id` | 服务端 UUIDv4 小写；主键；不可改 |
| | `username` | 去首尾空白；3-32 位 `[A-Za-z0-9_]`；区分大小写；唯一；不可与现有账号重复 |
| | `password_hash` | bcrypt；只存哈希；长度覆盖 60 字符和未来算法；不得明文 |
| | `display_name` | 去首尾空白；≤64；控制字符拒绝；空值用 username |
| | `status` | 首版只写 ACTIVE；DISABLED 只读用于拒绝登录 |
| | `created_at/updated_at` | Unix 毫秒；服务端时间；created_at ≤ updated_at |
| | `version` | 初始 1；未来更新递增；首版无更新接口 |
| `SessionModel` | `session_id` | 服务端 UUID；主键 |
| | `user_id` | 必须对应一个存在的 UserModel；解析会话时校验 |
| | `cookie_secret_hash` | SHA-256(secret)，32 字节；常量时间比较 |
| | `hmac_key` | 32 字节随机；每会话稳定；不得日志；生产存储按部署要求保护 |
| | `created_at` | 登录时间 |
| | `last_activity_at` | 初始 = created_at；只增不减；只有业务成功才推进 |
| | `idle_expires_at` | `min(last_activity_at + idle_ttl, absolute_expires_at)` |
| | `absolute_expires_at` | `created_at + absolute_ttl`；不得延长 |
| | `ended_at` | 可选；终止后写；终态不可复活 |
| | `end_reason` | 未终止为 UNSPECIFIED；登出/重放对应枚举 |
| `RefreshTokenModel` | `token_hash` | SHA-256(token)，32 字节；主键 |
| | `session_id/user_id` | 必须属于同一会话/用户；刷新时校验 |
| | `issued_at` | 登录/刷新时间 |
| | `expires_at` | `min(issued_at + refresh.ttl, session.absolute_expires_at)` |
| | `rotated_at` | 成功轮换后写；保留到自然截止用于重放识别 |
| | `generation` | 从 1 开始；每次轮换递增 |

#### 5.3.2 MySQL 表结构（生产目标，第一版不建表）

```sql
-- 生产目标；第一版不执行迁移，仅作为契约。
CREATE TABLE auth_users (
    user_id       CHAR(36) CHARACTER SET ascii COLLATE ascii_bin       NOT NULL,
    username      VARCHAR(32) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    password_hash VARCHAR(255) CHARACTER SET ascii COLLATE ascii_bin   NOT NULL,
    display_name  VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    status        TINYINT UNSIGNED NOT NULL DEFAULT 1,
    created_at    BIGINT UNSIGNED  NOT NULL,
    updated_at    BIGINT UNSIGNED  NOT NULL,
    version       BIGINT UNSIGNED  NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id),
    UNIQUE KEY uk_auth_users_username (username),
    KEY idx_auth_users_status (status),
    CONSTRAINT chk_auth_users_status CHECK (status IN (1, 2)),
    CONSTRAINT chk_auth_users_version CHECK (version >= 1),
    CONSTRAINT chk_auth_users_time CHECK (created_at <= updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin COMMENT='后台本地账号';
```

- `username` 的排序规则必须是二进制/区分大小写；`utf8mb4_bin` 保证 `Alice` 与 `alice` 不互相覆盖。
- `password_hash` 长度覆盖 bcrypt 60 字符和未来算法；不得存储明文。
- `status` 默认 1（ACTIVE）；`version` 默认 1；`display_name` 由应用写入，空值用 username。
- `version` 为未来更新（改密、停用、显示名）提供 CAS 基础；第一版只读/初始化。
- 第一版不创建 `auth_sessions` / `auth_refresh_tokens` 表；生产会话/refresh 目标为 Redis。若生产改选 MySQL，§5.3.1 记录字段不变，另补迁移与行锁设计（Q-01）。
- 第一版不写 `assets/migrations/`；若 MySQL 版本不支持 `CHECK`，在应用层做同等校验。

#### 5.3.3 Redis Key / Hash / TTL（生产目标，第一版不连接）

| Key | 类型 | 字段 | TTL |
| --- | --- | --- | --- |
| `security:session:<sid>` | Hash | `session_id,user_id,cookie_secret_hash,hmac_key,created_at,last_activity_at,idle_expires_at,absolute_expires_at,ended_at,end_reason` | `absolute_expires_at - now`；终止后保留到绝对截止以便裁决 |
| `security:refresh:<hex_sha256>` | Hash | `session_id,user_id,issued_at,expires_at,rotated_at,generation` | `expires_at - now`；已轮换记录保留到自然截止用于重放识别 |
| `security:nonce:<sid>:<nonce>` | String | `1` | 360 秒 |
| `security:rate:<scope>:<key>` | String/计数器 | 令牌桶状态 | 对应窗口（如 60s/1h） |

- `security:session` 与 `security:refresh` 的准入/轮换必须在同一个 Redis 原子操作中完成；不得先读后写造成竞态。
- `security:nonce` 只在验签和会话检查通过后占用；失败不写。
- 第一版进程内实现同字段和同语义；重启清空；不产生 Redis 连接。
- 生产 Redis 要求：单一可写主节点、AOF/持久化、禁止淘汰安全键；不可用/结果不明时 fail closed（503），不降级放行。

#### 5.3.4 存量数据兼容与迁移

- **无存量认证数据**：仓库没有已发布账号、会话、refresh 或审计数据；第一版新建，不存在迁移/清洗/回填。
- **旧 `pb/`**：HEAD 里的旧生成物与本次契约不同，第一版重新生成；无外部消费方，不做兼容。
- **旧文档**：旧安全方案/旧基线与本次结论冲突，标记为 superseded；不参与实现。
- **第一版进程内存储**：重启即清空；没有从进程内迁移到 MySQL/Redis 的路径；生产首次部署从空数据开始。
- **`pkg/uerror`**：`-1` 内部码映射到新 `ErrorCode`；不改变 `pkg/uerror` 的公开行为。
- **无悬空字段**：用户、会话、refresh、nonce、限流均有明确字段/键；`status`、`ended_at/end_reason`、`rotated_at/generation`、`version` 都有读取/写入/未来用途，不是无来源字段。

### 5.4 接口字段深度规则

#### 5.4.1 注册

| 字段 | 来源 | 转换 | 精细校验 | 失败映射 | 脱敏 |
| --- | --- | --- | --- | --- | --- |
| `username` | 用户输入 | 去首尾空白 | 必填；3-32；`^[A-Za-z0-9_]{3,32}$`；唯一（区分大小写） | 缺失 1001；格式 1003；重复 1102 | 可日志 |
| `password` | 用户输入 | 不裁剪；只哈希 | 必填；8-72 字节 | 缺失 1001；弱 1002 | 不日志/不回显 |
| `display_name` | 用户输入 | 去首尾空白 | 可选；≤64；拒绝控制字符；空值用 username | 超长/控制字符 1001 | 可日志 |
| `code` | 服务端 | — | 成功 0 | — | 可日志 |
| `msg` | 服务端 | — | 成功 `OK` | — | 可日志 |
| `user_id` | 服务端 | UUID | 成功必填 | — | 可日志 |

#### 5.4.2 登录

| 字段 | 来源 | 转换 | 精细校验 | 失败映射 | 脱敏 |
| --- | --- | --- | --- | --- | --- |
| `username` | 用户输入 | 去首尾空白 | 必填；3-32；格式；查找账号 | 缺失/格式 1001/1003 | 可日志 |
| `password` | 用户输入 | 不裁剪；bcrypt 比对 | 必填；1-72 字节 | 缺失 1001；凭证错误 1101 | 不日志/不回显 |
| `access_token` | 服务端 | JWT 签发 | 成功必填；claims 合法 | — | 不日志 |
| `expires_in` | 服务端 | `floor(exp-now)` 秒 | >0 | 计算失败 1803 | 可日志 |
| `signing_key` | 服务端 | Base64URL 32 字节 | 成功必填 | — | 不日志 |
| `code/msg` | 服务端 | — | 0/OK | — | 可日志 |

#### 5.4.3 登出 / 刷新 / `/me`

| 接口 | 字段 | 来源 | 转换/校验 | 失败映射 | 脱敏 |
| --- | --- | --- | --- | --- | --- |
| logout | 无 Req | — | 空消息 `{}` | 会话错误 1201/1202/1203 | — |
| logout | `code/msg` | 服务端 | 0/OK | — | 可日志 |
| refresh | 无 Req | — | 空消息 `{}` | 会话 1201-1203；refresh 1401-1404 | — |
| refresh | `access_token` | 服务端 | 新 JWT | — | 不日志 |
| refresh | `expires_in` | 服务端 | `floor(exp-now)` >0 | 1803 | 可日志 |
| refresh | `signing_key` | 服务端 | 同会话 HMAC key | — | 不日志 |
| `/me` | `user_id` | 会话/用户记录 | 必填；当前用户 | 用户缺失 1202 | 可日志 |
| `/me` | `username` | 用户记录 | 当前账号 | 用户缺失 1202 | 可日志 |
| `/me` | `display_name` | 用户记录 | 缺省 username | — | 可日志 |
| `/me` | `session_id` | 会话 | 当前 sid；非秘密 | 会话错误 1201-1203 | 可日志 |

#### 5.4.4 头 / Cookie 字段

| 字段 | 来源 | 转换/校验 | 失败映射 | 脱敏 |
| --- | --- | --- | --- | --- |
| `Authorization` | 客户端 | 唯一 `Bearer <JWT>`；HS256；claims；≤4096B | 1301/1302/1303 | 不日志 |
| `Cookie: session` | 客户端 | 唯一；`<sid>.<secret>`；摘要比较 | 1201/1202/1203 | 不日志 |
| `Cookie: refresh` | 客户端 | 唯一；32 字节 Base64URL；摘要/归属/轮换 | 1401-1404 | 不日志 |
| `X-Timestamp` | 客户端 | Unix 毫秒；十进制；无符号/前导零/空白；窗口 | 1502/1504 | 可日志格式 |
| `X-Nonce` | 客户端 | 32 位小写十六进制 | 1503 | 可日志格式 |
| `X-Signature` | 客户端 | 64 位小写十六进制；常量时间 | 1501 | 不记录原文 |
| `Origin` | 浏览器 | 与 public_origin 完全一致；拒绝 null/缺失 | 1701 | 可日志 |
| `X-Requested-With` | 客户端 | 精确匹配配置值 | 1702 | 可日志 |
| `X-Request-ID` | 服务端 | UUID；响应/错误体/日志 | — | 可日志 |

#### 5.4.5 计算与转换公式

- `expires_in = floor(JWT.exp - server_now)` 秒；≤0 视为内部错误 `1803`。
- `idle_expires_at = min(last_activity_at + idle_ttl, absolute_expires_at)`。
- `absolute_expires_at = created_at + absolute_ttl`，永不延长。
- `refresh.expires_at = min(issued_at + refresh.ttl, session.absolute_expires_at)`。
- `session_cookie_value = sid + "." + base64url_nopad(secret)`。
- `cookie_secret_hash = SHA-256(secret)`；`refresh_token_hash = SHA-256(token)`。
- `HMAC = HMAC-SHA256(hmac_key, canonical_string)`，比较用常量时间。
- `username` 区分大小写，不做 lower/upper 转换；`display_name` 空值用 username。
- `X-Request-ID`、`user_id`、`sid` 用 UUIDv4 小写。

## 6. 歧义与未决项声明

以下未决项不阻塞第一版（第一版有明确默认值或进程内实现），但会影响生产落位、默认值或部署验收；在对应下游阶段前需确认。

| 编号 | 未决项 | 当前默认/建议 | 影响 | 确认人/关闭条件 | 阻塞第一版? |
| --- | --- | --- | --- | --- | --- |
| Q-01 | 生产存储落位 | 用户/审计类放 MySQL，会话/refresh/nonce/限流放 Redis；第一版进程内 | 生产原子性/HA/性能 | 架构/运维；真实存储验收 | 否；生产是 |
| Q-02 | 部署公开源、反代、客户端 IP | local 默认；develop/release 待定 | Origin/Cookie/HMAC/限流 | 运维；联调确认 | 否；生产是 |
| Q-03 | 限流阈值与密码/用户名策略 | 10/min/IP、5/min/username、5/h/IP；密码 8-72；bcrypt 10/12 | 安全/容量 | 安全/产品；评审 | 否 |
| Q-04 | refresh 重放撤销范围 | 只撤销当前会话 | 多会话安全 | 安全/产品；确认 | 否 |
| Q-05 | Go module 与 proto `go_package` | `platform-admin/pb;pb` | 代码生成/导入 | 开发；仓库确认 | 否（可调整） |
| Q-06 | JWT 算法 | HS256 | 密钥管理/多服务验签 | 安全；评审 | 否 |
| Q-07 | 生产是否开放注册 | develop/release false | 生产安全 | 产品/运维；发布确认 | 否 |
| Q-08 | 端到端脚本形式 | PowerShell 或 Go 测试入口；Windows 可运行 | 验收 | 测试；环境确认 | 否 |
| Q-09 | 用户名大小写/cost | 区分大小写；cost 10/12 | 唯一性/性能 | 安全/产品；确认 | 否 |
| Q-10 | 管理员踢下线/RBAC | 本期不做 | 产品范围 | 产品；确认 | 否 |
| Q-11 | CSRF 自定义头 | `X-Requested-With: XMLHttpRequest` | 前端/网关 | 前端；约定 | 否 |
| Q-12 | HMAC key 生产保护 | 会话记录保存；生产加密/KMS 待定 | 安全 | 安全；评审 | 否；生产是 |

> **阻塞判断**：Q-01/Q-02/Q-05/Q-06/Q-07 影响生产落位或配置，Q-03/Q-04/Q-09/Q-11/Q-12 有明确默认值，Q-08/Q-10 影响验收/范围确认。第一版需求基线不因这些未决项暂停；进入下游设计/实施前，至少确认 Q-01、Q-02、Q-05、Q-10，其余可在设计/实施阶段以默认值推进并记录。六阶段需求分析已完成，剩余动作是把本文件作为需求基线交给下一个阶段。

### 6.1 Refresh Cookie 局部复核（D-14，已确认）

- **深度与范围**：对原完整基线仅复核受影响阶段。Cookie 名是对外行为，影响 R-07/R-08、BR-05/06/09/10、AC-06/07/10/11/17；路由、状态、错误码、TTL、存储、部署范围和其余第一版选项不变。
- **事实与 K-20**：浏览器不接收 Path 非 `/` 的 `__Host-` Cookie，旧名称与刷新端点 Path 同时成立时登录虽可成功，却无法令浏览器在随后刷新时提交令牌。首版未发布，没有已发布 Cookie 需要迁移。
- **D-14**：开发人员选择保留 `/api/v1/auth/refresh`，因此改用 `__Secure-admin_refresh`。另一选项保留 `__Host-` 且使用 `Path=/`，会使令牌发送到更多同主机路径，未选。`__Secure-` 不像 `__Host-` 由浏览器强制禁止 Domain，服务端仍不发 Domain，且保留重复 Cookie 拒绝、Origin 和自定义头校验。
- **外部可观察结果**：安全环境中，登录和刷新写入新 refresh Cookie；登出、过期与重放按既有分支清理，清理匹配原名、Path 与属性。会话仍用 `__Host-admin_session`，local 仍用无前缀测试名。业务 API 的 Bearer 与 HMAC 要求不变。
- **新增验证（AC-07 / AC-10 / AC-11 / AC-17）**：Given HTTPS 和对应 Cookie 配置；When 登录、刷新、访问非 refresh 端点以及登出；Then 检查 refresh Cookie 有正确名字、Secure、HttpOnly、SameSite=Strict、端点 Path 且无 Domain；Cookie jar 不向其他端点提交它，清理后不再发送。另测配置拒绝受限 Path 上的 `__Host-`。实际浏览器联调仍不在本期；不能用 Go cookie jar 证明浏览器前缀校验。
- **数据与兼容**：接口仅改变 Cookie 的安全环境名称；配置仅更新其默认值与前缀校验；无 Protobuf 字段、存储结构、存量数据或流程状态迁移变更。

### 6.2 JWT 偏差与存储消息局部复核（已确认）

- 仅复核风险、契约处理与配置/存储字段；未扩大范围，无新用户流程或 DDD 产物。
- **K-25 / D-15**：配置表原允许 60 秒，超过 BR-04 与 §5.1.5 的 30 秒协议上限。开发人员确认统一至 0–30 秒，默认仍为 30 秒，不扩大安全窗口。AC-05/11：30 秒配置可加载，超过即拒绝启动；JWT 临界点按原规则裁决。
- **K-26 / D-16**：旧 `*Record` 名不符合项目契约约定。开发人员选择 `*Model`，不保留旧别名；字段、编号、语义、HTTP Req/Rsp 和错误码不变。内部 Go 类型与 Protobuf 描述符全名变化；首版未发布、无持久化存量，不需迁移。AC-15：检查实际生成描述符与存储测试，无旧消息名。

## 7. 六阶段完成核对

| 阶段 | 完成情况 | 本文件落点 |
| --- | --- | --- |
| 一、需求细化分析 | 完成 | §1.1-1.5 背景/范围/角色/非功能；§2 BR-01..BR-16；§3 AC-01..AC-20；§6 Q-01..Q-12 |
| 二、需求风险分析 | 完成 | §1.6 K-01..K-24（证据/概率/影响/阻塞/处置/关闭）；§1.7 A-01..A-10；§1.8 契约与存量影响 |
| 三、业务与数据方案设计 | 完成 | §1.9 S-01..S-14 范围决策；§1.10 D-01..D-13 候选/选择/代价/验证；§1.11 冲突处理与验证计划 |
| 四、数据/逻辑流程设计 | 完成 | §4.1-4.4 注册/登录/受保护请求/刷新/登出；§4.5-4.7 会话/refresh/账号状态；§4.8 启停；§4.9 逻辑数据流；§4.10 异常边界；§4.11 新增边界规则 |
| 五、接口与对外契约 | 完成 | §5.1.0 I-01..I-08 协作点；§5.1.1 框架契约；§5.1.2-5.1.3 路由/消息；§5.1.4 错误码/映射/优先级/兼容；§5.1.5 安全协议 |
| 六、配置与存储数据结构 | 完成 | §5.2 配置 YAML/字段规则/环境差异；§5.3 存储消息/字段规则/MySQL/Redis/存量兼容；§5.4 接口字段深度规则 |

- **结论**：六阶段的需求分析已按阶段顺序执行并落入本文件；BR-01..BR-16 均有 R/AC 追溯，AC-01..AC-20 覆盖正常、拒绝、边界和异常恢复。
- **仍未关闭但不阻塞基线**：Q-01/Q-02/Q-05/Q-06/Q-07/Q-10 等生产/部署/范围确认项；它们不影响第一版需求基线成立，但会影响生产落位、默认值或后续设计。
- **下一步**：由开发人员选择进入 DDD 架构设计或直接生成提案/设计/任务；本文件不再自行扩展分析阶段。
