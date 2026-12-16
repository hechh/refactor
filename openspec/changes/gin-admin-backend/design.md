# 技术设计：Gin 管理后台

- **DDD 状态**：<!-- ddd-status: disabled --> 本期按《项目规范》§1.4 数据驱动实现，不创建领域层、仓储接口或 DDD 附件。
- **依据**：[需求基线](01-requirements-baseline.md)、[变更提案](proposal.md)。业务流程、状态规则、验收结果定义只在基线维护；本设计引用其编号。

## 1. 需求引用与实现决策

### 1.1 业务边界与一致性（`R-01`、`R-04`～`R-09`）

- **一个管理后台身份与授权边界 `admin`。** 员工后台账号、认证会话、管理授权和审计共同约束一次管理写入。账号禁用、离职清理、超管资格、角色变更与成功审计需要同一个提交边界；本期没有独立部署、独立消费或独立授权的第二个业务模块。不按列表、令牌、回调或审计页面拆模块，也不预建跨模块契约或共享存储包。
- **MySQL 是业务安全事实的唯一权威。** 在主写端以一条租户串行化记录作为本期控制面写入锁；资格同步、授权、审计、登录声明消费和会话变更走同一锁顺序：先租户，再账号／会话／目标资源，多个同类记录按稳定顺序。生产使用行级锁，并在取锁后以已提交的当前数据重读，不能使用取锁前的快照。不得在事务内等待飞书或 Redis 网络 I/O。管理写入在锁内重新读取会话、账号、权限、目标及对应版本；变更和成功审计在同一事务提交。不用中间件快照或 Redis 副本替代生效时检查。对需要外部事实的写入，在事务外查询，落地时核对采集依据是否已被新事实取代。按 `AC-45`～`AC-48` 证实顺序；生产锁语义、吞吐及排队时间另用 `EV-03` 核对，不能把 SQLite 替身视为已验证 MySQL 锁。
- **将撤销和派生权限分开。** 账号保留单调递增的全端撤销代次；会话携带签发时的账号代次。全端吊销与账号变更在同一事务生效，不依赖逐键删除成功。超管另有独立的资格代次与可核验标记；有效会话按自身登录时记录与当前资格联合计算特权，刷新不改资格代次。权限和委派不从 Token 的声明、资料字段或历史角色快照加载。关联 `BR-03`～`BR-09`、`BR-12`～`BR-18`。
- **认证原子边界。** 双凭证对调用方都是不透明值，业务表只索引摘要；签发结果只在事务提交被确认后交给 BFF。成功消费记录对 `(tenant, loginResultID)` 唯一，与建立会话同事务；HTTP Nonce 单独使用。轮换按会话串行，记录当前凭证及可证明属于该会话的历史 Refresh 摘要，避免把随机无效凭证误判为重用。重试材料使用独立的服务端保护密钥封装，仅在约定窗口内可取且逻辑过期立即不可读；事务重新核对会话和代次后才返回相同结果。具体密钥管理、历史摘要清理和窗口边界见 `Q-09`、`Q-11`。合格活动记账必须与实际成功结果相符：写操作可在业务事务落地；读操作在已确认成功且会话代次未变时提交记账。写入结果不明时不重放事务，也不伪造 `TOKEN_EXPIRED`。关联 `BR-01`、`BR-09`～`BR-11`、`AC-03`、`AC-23`～`AC-32`。
- **自动同步不等审计。** 自动止损先提交权威状态、相应关系变更和事件处理记录，随后尝试追加安全审计；审计不可用不得回滚止损。事件去重与实际业务效果一起提交，不能在处理前先永久标记完成。关联 `AC-11`、`AC-13`、`AC-14`、`AC-20`、`AC-48`、`AC-56`。可靠补记、告警分级和保留时间留给 `Q-13`，不宣称普通日志可以补出完整前后快照。

### 1.2 飞书事实与复核预算（`R-04`、`R-05`、`R-10`）

- 模块定义 `IDirectory` 使用方接口，输入为可信租户和员工主体，返回每个员工独立的任职、超管及资料证据。对外适配器只解释 `Q-08` 已验证的字段；部分缺失不得填充成明确否定。查询返回后以采集依据／本地事实版本合并，不能让较晚到达的陈旧结果覆盖已确认事实。独立回调在验明来源后投递最小触发信息；请求重试和业务已处理状态由模块协调，而不是用 BFF Nonce 代替事件身份。
- 模块在生命周期内托管可取消复核循环。查询 MySQL 中仍在会话期限内且未吊销的会话索引，按员工去重并按最近成功核验的时间安排复核。不因 `BR-07` 暂拒而移出复核集合；`BR-06` 的待归属事项另用持久化待核验索引继续跟进，不能因全端吊销而失去后续复核。以有界批次、超时和重试预算拉取，单个失败不拦其他员工；多实例用持久化工作批次租约，过期可接管，重复结果在权威提交处幂等。排队、锁等待、查询、重试与落库合计受 `BR-07`、`BR-08` 的结果上限约束。使用注入时钟和部分失败替身验证 `AC-15`～`AC-21`，生产参数、批次租约字段受 `Q-10`、`Q-11` 约束。
- 最近成功在职核验时间由模块存储，不受访问活动或飞书查询失败刷新。会话校验和刷新按注入时钟检查 `BR-07` 的新鲜度；普通读取在读取业务数据前复核，管理写入在提交锁内重读，防止在途请求越过边界。新鲜度暂拒不写吊销、不滚动时间；最新可信在职证据允许原有效会话恢复时，仍检查其期限及撤销代次（`AC-16`、`AC-17`）。超管证据不可核验时按独立资格分支裁决，不把普通权限一起拒掉。

### 1.3 Redis 安全门与恢复（`R-09`、`BR-19`）

- Redis 走单分片统一写入口，仅保存请求级防重放机制状态，不作为业务会话有效性或撤权权威。校验路径必须同时取得可信的 Redis 世代证据和 MySQL 安全门快照；Nonce 占用与当前可写代次须受同一栅栏约束，不能先相信旧端证明、再在切换后的空库上占用。通用 `Ping`、缺失键、新建空 Redis、只读副本或本地缓存都不能证明旧安全状态仍可信。
- MySQL 持久化服务安全代次与关闭边界；受影响的会话、已验证请求和登录声明均不得跨代使用。管线只转交防重放凭据；模块通过框架使用方的 `IIngressGate` 将凭据与 MySQL 当前安全门匹配，并返回不透明的请求栅栏，只在服务器请求内使用。所有 BFF 业务入口均先通过这个门，包括不使用 Bearer 的登录和刷新；随后已登录入口才调用 `IAuthenticator`。模块在普通读取的权威快照内核对栅栏及会话，在管理写入、登录和刷新提交锁内重验。框架只转交栅栏，不解释、不持久化业务安全代次。独立飞书回调不经过 BFF 门，仍可推进止损。
- `ISecurityEvidence` 为模块定义的部署证据输入：统一写端当前可信、所有仍可接流量的实例已拒绝旧凭证并能重新核验资格。切换时围栏旧写端和旧接流量实例，推进持久化关闭代次；正在处理的旧请求不得跨越关闭边界提交，重新入网实例须先获得当前代次。新登录需要能证明原始 OAuth 认证属于切换后的代次，不能只换 Nonce 或重新签名。只有全部证据与当前代次匹配才自动开放新登录；无可核验来源则保持关闭并告警。`Q-09`、`Q-11` 冻结切换证明、时钟和栅栏字段；进程内假证据验证 `AC-50`～`AC-52`，不替代 `EV-03`。

### 1.4 运行时与安全管线（`R-02`、`R-03`）

- 启动使用两个明确路由集和 HTTPS 接入：受限入口只服务 BFF，飞书入口只登记回调。由组合根绑定监听和组件依赖；飞书入口不通过 BFF 消息加密协议，也不能到达管理路由。运行时只读取注入的传输选项，证书注入和 mTLS 启用条件沿用 `BR-20`。与真实入口的隔离证据归 `EV-02`。
- `handler.Register` 统一常规 JSON 分发、绑定、参数校验、响应提交和错误映射。签名与绑定使用同一个已验证请求视图，覆盖方法、路径、查询、授权、交互用途和约定请求体，拒绝可能被两层不同解释的输入；精确规范化与覆盖清单受 `Q-09` 约束。`GET` 即使有请求体也不读取，签名按无体语义；有体方法在有界读取后验签／防重放／解密，无歧义后交给绑定器。模块按 Method + 注册路径绑定所需权限。中间件定义并由组合根注入 `IIngressGate` 和 `IAuthenticator`，上下文中只携最小身份及不透明栅栏，不能以入站检验替代模块内授权。飞书回调是独立协议适配，回执使用确认后的供应商格式，不复用 BFF 业务信封或作为 BFF 的备用入口。
- `middleware` 编排追踪、恢复、脱敏日志、容量／限流、消息保护和 Bearer 提取。底层密码操作用 Go 标准库；密钥选择、规范化、时间窗和防重放按 BFF 版本参数注入。机制只占用经校验的 Nonce，不接触登录结果 ID 和业务 Redis 名称空间；一次 Redis 条件写同时做占用和过期，空标记使用标准 Protobuf 空消息。未通过安全检查不调用业务。所有能建立可信响应上下文的结果，包括错误和未提交的 panic，使用同一有界保护出口；上下文无法建立时不给出可被 BFF 当成可信写入结果的正文，亦不泄漏明文。写响应前限制序列化和加密缓冲；提交后不二次写信封。关联 `AC-53`～`AC-59`。
- 生命周期基础层持有组件契约和顺序；HTTP 传输的排空完成或超时后退出，不反向引用路由或业务模块。组合根只装配和注册，启动期错误使用公开枚举的 `UNKNOWN` 诊断，不产生线上错误码。运行时测试用进程内组件与 HTTP 替身核对 `AC-60`、`AC-61`、`AC-64`，不以进程退出码作为验收。

## 2. 契约、配置与存储设计

### 2.1 接口与生成

| 面向 | 类型和约束 | 冻结条件 |
| --- | --- | --- |
| BFF 登录、刷新、退出、本人资料与有效权限 | 同一版本命名空间的 `AdminLoginReq/Rsp`、`AdminRefreshReq/Rsp`、`AdminLogoutReq/Rsp`、`AdminProfileReq/Rsp`、`AdminEffectivePermissionsReq/Rsp`。登录身份材料和 Refresh 尝试 ID 含义见基线 §5.1。 | 已按 §2.4 冻结方法、路径、字段、期限、用途、签名规范化与样例。 |
| BFF 管理接口 | 账号列表／详情／绑定、启停、角色组列表／详情／创建／编辑／启停／复制／删除、名单、审计列表分别用成对 Req/Rsp。三类整份替换各用自己的版本，不复用会话代次；版本根为账号绑定、组权限项、组委派名单。按排序键附唯一 ID 保证稳定分页。 | 已按 §2.4 冻结字段、分页、排序与错误映射；`Q-12` 只冻结可管理目标与名单资格，`Q-13` 只冻结审计形状和脱敏。 |
| 框架失败、业务失败和重试 | 每种 Rsp 保留 `code=1`、`msg=2`，失败值显式输出；运行时公共错误枚举／信封供线上 BFF 解码，也供通用处理器与入口诊断，业务错误自 `10001` 按域登记。错误到 HTTP/信封的映射只经统一响应器；`TOKEN_EXPIRED` 是业务枚举，只在确认未执行且会话尚可按基线恢复时可映射为该可重试结果。业务 `msg` 仅为兼容字段，内部错误链不对外。 | 已按 §2.4 冻结登记值、错误映射和向量；数值或 ProtoJSON 字段发布后按 §1.2 保持兼容。 |
| 飞书回调和查询 | 飞书协议由提供方维护；模块内使用归一化输入并保留裁决所需的证据来源。没有新的跨系统业务事件发布契约，不镜像供应商 DTO 到 `packet`。 | `Q-08` 确认真实应用权限、事件身份、可信任职和超管否定证据；不以离线替身确认生产事实。 |

生成流程采用 Protobuf module 模式：统一 `go_package`；业务生成码不导入框架 Protobuf。AST 工具在临时生成的 `admin_protocol.pb.go` 内为符合 `Rsp` 与字段约定的类型追加 `SetErrorRsp(code int32, msg string)`；源文件与最终生成码一一对应，不另写适配源文件。编译时以 `IRsp` 结构化接口接入 `handler`，不为业务 Req/Rsp 写镜像。先在临时目录生成并校验全部输出，再替换本次明确列出的产物；失败保留旧文件。正反向 BFF 样例以合成数据、假时钟和飞书替身复跑，不使用生产凭证。

### 2.2 存储与迁移

| 所有者与载体 | 结构与索引决策 | 待补证据 |
| --- | --- | --- |
| `admin`：账号、资料、在职事实 | 区分人工状态与外部事实，使用 `(tenant_key, union_id)` 唯一约束；保存最近确认时间、所用证据版本和全端撤销／超管代次。读索引包括租户与稳定排序键。 | 字段与约束按 §2.4 冻结；`Q-08` 只限制供应商任职证据映射。 |
| `admin`：角色组、权限项、成员和委派 | 内置组标识独立于显示名；成员关系和委派各有自己的唯一键与反向索引；按组撤权或按员工清理时不全表扫。权限项、账号绑定、名单分别按各自资源根保存版本，自动清理也推进实际受影响版本；删除不级联到历史审计。 | 字段、版本初值、初始化边界按 §2.4 冻结；`Q-12` 只限制未确认操作对象。 |
| `admin`：声明消费、会话、刷新证明与安全代次 | 按租户、主体和会话定位；凭证摘要唯一；用主体加有效期索引扫描在途会话与过期数据。会话键与账号 ID、账号代次和安全代次绑定；重试材料失效后清理，旧 Refresh 证明不得丢失到无法判定仍有效会话的重用。声明消费标志不早于可接受期清理。 | 过期边界和保留/恢复证据按 §2.4 冻结。 |
| `admin`：事件与审计 | 事件来源、租户、事件 ID 去重；保留事件时间与裁决证据索引。审计持久化独立的目标与操作人标识、不依赖活表关联；按租户及时间／唯一 ID 索引查询。快照只取允许字段，不落凭证、密钥或原始回调体。 | `Q-08` 只限制去重来源字段；`Q-13` 未确认的快照/保留/补记分支继续保守。 |
| 运行时：Redis Nonce 占用 | 只向当前可信写端写入有界占位；作用域包含对端及协议版本，跨密钥轮换不能绕开同一有效请求的去重。不是账号、会话或业务重放账本。 | 作用域与保留下界按 §2.4 冻结；`Q-10` 只调整运行参数；`Q-11` 的写端代次证据按 §2.4。 |

持久化用独立 `Admin…Model`，不复用接口消息。Goose 首批迁移按管理数据和安全账本两个目的追加；空库验证 Up/Down 的依赖顺序和约束，已发布后不改写或重编号。初始化不得通过迁移写入租户密钥、人工超管账号或可跨环境复用的凭证。上线前完成迁移；组合根探测必要兼容性，不让各实例自行竞跑迁移。若遇实际存量库，先确定迁移／回退，不假定可执行破坏性 Down。

### 2.3 配置与未决项边界

Viper 只在公共加载层归一化 YAML、环境注入与可省项；模块解析自己的飞书、会话、复核和审计片段。装配校验正常加载与直接构造两种入口。配置分为 HTTP/TLS 与容量、BFF 保护及密钥引用、MySQL／Redis 连接及安全门、飞书租户／应用及复核、审计策略；样例只提供合成值或引用，不含真实密钥。会话和撤权期限直接以已确认规则为依据，不开允许改写业务上限的配置口。

| 未决项 | 可先验证 | 开工或发布限制 |
| --- | --- | --- |
| `Q-08` | 使用归一化飞书替身验证核心资格分支与官方字段/事件/验签保守映射。 | 已按 §2.5 冻结并关闭；真实租户字段权限与回调联调仍为 EV-01。 |
| `Q-09` | 已按用户授权在 §2.4 冻结 Req/Rsp 传统、请求视图、重试语义及 BFF v1 路由／字段／签名／错误映射。 | 已关闭；任务 1.4 落成 proto，3.7 落成样例与传输适配器。 |
| `Q-10` | 用测试参数验证有界处理及复核预算校验。 | 运维和协议负责人确认数值前不承诺生产默认值、容量或超时。 |
| `Q-11` | 已按用户授权在 §2.4 冻结模型约定、版本作用域与拒绝恢复边界。 | 已关闭；任务 1.3 落成字段、索引、迁移和初值，生产恢复证据仍由部署工程验证。 |
| `Q-12` | 实施规则明确的管理分支。 | 已按 §2.5 保守冻结：未确认分支拒绝且无副作用。 |
| `Q-13` | 人工原子审计与自动止损不等审计。 | 已按 §2.5 保守冻结：不提前删除、不承诺自动补记、未确认策略不发布。 |

### 2.4 用户授权后的 Q-09、Q-11 保守冻结（2026-12-16）

用户明确授权按本节保守方案冻结 `Q-09` 和 `Q-11`。这不改变已确认的业务规则；`Q-10` 仍由注入配置决定生产运行参数，`Q-12`、`Q-13` 未确认的分支继续保守拒绝。任务 1.4 的 `admin_protocol.proto`／`error_code.proto` 与任务 1.3 的 `admin_model.proto`／两份迁移是本节的字段级落点。

**Q-09 BFF v1 契约**

- 基础路径为 `/bff/v1`，字段名使用 ProtoJSON 的 `snake_case`；Req/Rsp 成对，成功 `code=0` 可省略，失败显式含非零 `code` 和非空公开 `msg`。时间字段为 UTC Unix 秒（`int64`），布尔值使用 Proto 原生布尔；分页请求 `page`（从 1 开始）与 `page_size`（默认 20，最大 100），响应 `items`、`total`、`page`、`page_size`。
- 路由按 Method 固定：`POST /login`、`POST /refresh`、`POST /logout`；`GET /me`、`GET /me/permissions`；`GET /accounts`、`GET /accounts/{account_id}`、`GET|PUT /accounts/{account_id}/bindings`、`POST /accounts/{account_id}/enabled`；`GET|POST /role-groups`、`GET|PUT|DELETE /role-groups/{group_id}`、`POST /role-groups/{group_id}/enabled`、`POST /role-groups/{group_id}/copy`、`PUT /role-groups/{group_id}/permissions`、`PUT /role-groups/{group_id}/delegates`；`GET /audits`。账号绑定是成员关系的唯一整份写入口；角色组详情只读携带权限、成员和名单，不再提供组侧成员写入入口。三类版本根固定为：账号绑定版本（按账号）、组权限项版本（按组）、组委派名单版本（按组）。`GET /accounts/{account_id}/bindings` 返回账号绑定版本，`GET /role-groups/{group_id}` 分别返回组权限项版本与组委派版本；任何改变该配置集合的成功写入（含自动授予/撤销、清理及删除仍绑定组时的连带解绑）均使对应受影响版本加 1，初值为 1。
- 凭据为不透明随机值（至少 32 字节，base64url 无填充）；登录结果含 `access_token`、`refresh_token`、`session_id`、绝对及活动时间信息，刷新另带 `refresh_attempt_id`；声明含 `tenant_key`、`union_id`、`login_result_id`、`authenticated_at`。访问凭证仅由 `Authorization: Bearer` 提交，Cookie 不参与认证。`purpose` 仅允许 `login`、`refresh`、`background`、`interactive`，路由与用途必须匹配；活动记账只接受成功的 `interactive` 操作。中间件校验允许取值后必须把已验 `purpose` 写入 `middleware.RequestContext.Purpose`，由 admin handler 按注册路由核对用途并传给活动记账，不得以常量代替已验证用途。
- BFF 签名信封 JSON 字段为 `scope`、`purpose`、`issued_at`、`nonce`、`signing_key_id`、`signature`，有体请求另含 `encryption` 对象（`key_id`、`nonce`、`ciphertext`）。请求规范字节为以下 UTF-8 行以 `\n` 连接（末尾保留 `\n`）：`BFF1`、HTTP 方法大写、完整路径、按 RFC 3986 按名再按值排序编码的查询串（无查询为空串）、原 Authorization 头（无为空串）、`purpose`、十进制 `issued_at`、`nonce`、`scope`、`signing_key_id`、无体为 `-` 或有体为密文字节小写十六进制 SHA-256。HMAC-SHA256 结果以 base64url 无填充编码为 `signature`。响应规范以 `BFF1-RESPONSE` 起行，依次为方法、路径、scope、nonce、请求规范字节的十六进制 SHA-256、十进制响应 `issued_at`、HTTP 状态码、加密体密文字节 SHA-256（无密文为 `-`）；该密文摘要与已提交 `CanonicalResponse(ResponseBinding, time.Time, int, *EncryptedBody)` 一致，保证先验签后解密。响应含同数字段和原请求绑定摘要。
- BFF 请求与响应的保守有效时间窗均为 60 秒，登录声明 `authenticated_at` 不早于当前时间 60 秒且不晚于当前时间 5 秒；Nonce 保留期必须满足 `NonceRetention >= max(120s, 2×RequestWindow)` 并覆盖全部已注入签名密钥；密钥采用带 `key_id` 的轮换环，验签/解密可使用任一已注入密钥，签发只使用活跃密钥，未知标识不回落。作用域固定为 `gin-admin/bff/v1`。这些值由注入配置承载，部署时可按 `Q-10` 调整时间窗与保留期，但不得违反上述下界。
- 业务错误枚举从 `10001` 起：`TOKEN_EXPIRED=10001`（仅在整个请求未执行且会话可按规则恢复时映射 401）、`INVALID_CREDENTIAL=10002`（401）、`FORBIDDEN=10003`（403）、`QUALIFICATION_UNAVAILABLE=10004`（503）、`VERSION_CONFLICT=10005`（409）、`REFRESH_RETRY_REJECTED=10006`（409）、`SECURITY_UNAVAILABLE=10007`（503）、`INVALID_REQUEST=10008`（400）、`ACCOUNT_DISABLED=10009`（401）、`LOGIN_DECLARATION_REJECTED=10010`（401）、`RESOURCE_NOT_FOUND=10011`（404）、`INTERNAL=10012`（500）、`REFRESH_REUSED=10013`（401）。各码的中文公开消息在错误枚举同行注释和任务 1.4 契约测试中固定；`msg` 只作兼容字段。

**Q-11 MySQL 与恢复证据**

- MySQL 8／InnoDB／`utf8mb4`，租户隔离列统一名 `tenant_key`；服务端生成的内部主键和关联 ID 为 32 位小写十六进制的非空不透明值；BFF 或飞书传入的外部 `login_result_id`、`refresh_attempt_id` 与事件 ID 保留为有界字符串，不套用 32 位规则。时间统一 UTC `DATETIME(6)`，开关使用非空 `TINYINT(1)` 默认 0，生成代次/配置版本为非负 `BIGINT UNSIGNED`，可修改资源初值 1，每次成功整份变更加 1。唯一约束和反向索引必须覆盖：账号 `(tenant_key, union_id)`；账号绑定版本按账号保存，组权限项与组委派版本按组保存；角色组成员与委派各自的 `(tenant_key, group_id, account_id)`；权限项 `(tenant_key, group_id, permission_id)`；会话凭证摘要、登录结果 `(tenant_key, login_result_id)` 与事件 `(tenant_key, source, event_id)` 的唯一性；按租户、账号、组、状态、有效期和稳定排序键建立的查询索引。历史审计不设随活表删除的级联。
- 账号保存人工启停、飞书资格状态、资料、最近成功核验时间及证据版本、账号全端撤权代次和超管资格代次；会话保存主体、首次登录/最后合格活动/绝对到期、吊销、账号/超管代次和当前 Refresh 摘要，历史 Refresh 摘要在仍有效会话期间不可丢失；重试结果以服务端保护密钥封装并保存到逻辑过期时间。安全账本保存全局关闭代次、写端/实例入网证据与关闭时间；仅有统一写端当前代次匹配、所有仍可接流量的实例拒绝旧凭证且可重新核验，且新登录声明证明 OAuth 属于该代次时，自动开放新登录。未知或证据不完整始终拒绝；证据表只在 MySQL，不持久化令牌明文、密钥或原始回调体。
- 审计持久化保存来源、操作人、动作、目标类型/ID、前后快照、发生时间与 trace；自动止损与事件去重可单独提交，人工写入与成功审计同事务。保留时间与补记策略在 `Q-13` 确认前沿用不提前删除且不承诺自动补记；`Q-12` 未确认管理分支继续返回待确认拒绝且不默认授权。

### 2.5 用户授权后的 Q-08、Q-12、Q-13 保守冻结（2026-12-17）

用户授权依据飞书开放平台官方文档冻结保守映射，并以保守拒绝/不承诺策略记录管理及审计边界。此节只形成可测试契约与替身边界，不宣称真实租户、应用权限或线上验签已经验证。

- **Q-08 飞书事实映射。** 使用应用身份 `tenant_access_token` 访问通讯录 v3 单用户接口（`GET https://open.feishu.cn/open-apis/contact/v3/users/{user_id}?user_id_type=union_id&department_id_type=open_department_id`，按应用配置选择所需字段）。读取 `data.user` 的 `union_id`、姓名/头像/部门/职位，`data.user.status.is_activated`、`status.is_frozen`、`status.is_resigned`、`status.is_exited`、`status.is_unjoin` 以及与 `status` 并列的 `data.user.is_tenant_manager`。归一化时明确离职（`is_resigned` 或 `is_exited`）优先于暂停；`is_frozen` 映射临时停用；`is_unjoin=true` 不得映射为在职，按不可核验/不具备登录资格处理且不推断离职。仅 `is_activated=true` 且未离职/未冻结/未 unjoin 才可映射在职；字段缺失、冲突或供应商错误映射不可核验，不推断离职或普通权限。`is_tenant_manager=true` 映射超管 ELIGIBLE，明确 false 映射 REVOKED，缺失或不可查询映射 UNAVAILABLE。任职归属 `TenureAttribution` 没有已获确认的飞书证据字段，因此适配器一律返回 `TenureAttributionUnknown`，不得把单次在职结果或到达时间推成 Current/Previous；待归属事项保留复核。应用凭据只用环境或文件引用；令牌只存内存至到期前 60 秒，401/403、429、5xx 与超时不得转成离职。查询失败/限流只在注入预算内重试，超时预算和批次契约保持任务 2.5 的保守拒绝。
- **Q-08 独立事件回调。** 仅接受配置中 Gin 自己应用的 callback 路径；校验请求头 `X-Lark-Request-Timestamp`、`X-Lark-Request-Nonce`、`X-Lark-Signature = hex(SHA256(timestamp + nonce + EncryptKey + raw_body))`。加密体先 base64 解码，取前 16 字节为随机 IV、其余为密文，key=SHA256(EncryptKey)，AES-256-CBC + PKCS#7 解密；只有验签通过才解密，之后校验明文 `token`、`app_id`、`tenant_key` 与配置一致。事件必须以 `header.event_id` 去重；只处理 `contact.user.created_v3`、`contact.user.updated_v3`、`contact.user.deleted_v3`，缺少明确 `union_id` 或未知类型只确认收到且不改变账号；有效通知触发目标员工资格复核，重放/并发以事件唯一键和 2.1 事务边界幂等。任何验签、解密、来源、应用、租户不匹配都不进入业务或改变账号/绑定/名单/会话。`url_verification` 挑战只在验签/解密/来源校验通过后原样回显 challenge，仅用于配置回调地址且在替身测试中验证；真实租户字段权限与回调联调仍为 EV-01。
- **Q-12 保守边界。** 仅保留已由 `BR-13`～`BR-16` 明确允许的 ACTIVE 与人工禁用目标的只撤不授等分支；其余不可用目标的人工绑定、暂停超管计入防锁死计数、向「谁可分配」名单新增对象三类分支一律拒绝、无副作用，分别保留现有 `DenialPending` 原因供审计，不默认授权。既有可撤销配置与既有有效超管计数规则不变。
- **Q-13 保守边界。** 人工写入与成功审计同事务；审计失败整笔回滚。自动止损先提交权威业务状态与事件处理，再独立尝试审计，审计失败只返回可观察 `AuditFailure` 和告警信号，不回滚止损、不承诺自动补记。历史审计不提前删除、不按保留策略过滤；查询仅返回已确认的通用字段和 before/after 快照文本，不落凭证、密钥、原始回调体；失败与拒绝查询不返回敏感条目。补记任务、保留期限与脱敏白名单保持未发布，后续如需扩展必须走变更更新。

## 3. 能力归属、放置决议与依赖方向

### 3.1 能力归属判定

<!-- capability-ownership -->
| 能力/需求 | 能力属性 | 权威状态与存储载体 | 不变量与规则 | 业务用例/生命周期 | 主要消费方 | 判定角色 | 判定路径 | 依据 | 复核 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 后台账号与在职资格 `R-04`、`R-05` | 业务能力 | MySQL 账号、资料和当前事实证据 | `BR-01`～`BR-08` | 建号、同步、启停和复核 | BFF 登录适配、飞书回调、当前账号查询 | 业务模块（admin） | `internal/module/admin/` | §3.4.3、§3.4.9；账号资格与会话、授权共享变更约束 | 通过 |
| 认证、会话及凭证恢复 `R-06`、`R-09` | 业务能力 | MySQL 声明消费、会话、代次及刷新材料 | `BR-09`～`BR-11`、`BR-19` | 签发、校验、续期、退出、吊销 | BFF；`framework/middleware` 经使用方接口获取最小身份与不透明栅栏 | 业务模块（admin） | `internal/module/admin/` | §3.4.9、§3.4.10；会话账本、期限与吊销影响管理授权，不是传输机制 | 通过 |
| 管理授权与审计 `R-01`、`R-07`、`R-08` | 业务能力 | MySQL 组、绑定、委派、版本及管理审计 | `BR-12`～`BR-18` | 管理查询、实时授权、变更与留痕 | BFF 管理端点；本模块资格同步 | 业务模块（admin） | `internal/module/admin/` | §3.4.4、§3.4.9；共享账号规则和原子写入边界 | 通过 |
| 启停托管 `R-02`、`BR-23` | 运行时机制 | 机制运行态 | 机制规则 | 机制生命周期 | 组合根、`admin` 模块、HTTP 传输 | 生命周期契约 | `framework/lifecycle/` | §3.7 固定跨层契约；统一组织依赖启停，不拥有组件内部事实 | 通过 |
| 请求／响应跨角色协议 `R-02`、`BR-22` | 运行时机制 | 无 | 机制规则 | 无 | BFF 响应解码、通用处理器、入口诊断 | 框架通用契约 | `framework/packet/` | §3.7.16；通用错误枚举和错误信封跨进程供 BFF 解码，没有内部持久化消息 | 通过 |
| 常规 JSON 注册、校验与响应 `R-02`、`BR-22` | 运行时机制 | 机制运行态 | 机制规则 | 无 | `admin` 路由注册、请求管线 | 运行时能力域 | `framework/handler/` | §3.7.2、§3.7.17；全链路一致的 Gin 泛型适配与 packet 契约耦合 | 通过 |
| HTTP 接入与排空 `R-02`、`BR-23` | 运行时机制 | 机制运行态 | 机制规则 | 机制生命周期 | 组合根的两个 HTTP 路由集 | 运行时能力域 | `framework/transport/` | §3.7.8、§4.2；基于生命周期契约托管可替换传输 | 通过 |
| 通用 HTTP 消息管线 `R-02`、`R-03`、`BR-20`、`BR-22` | 运行时机制 | 机制运行态 | 机制规则 | 无 | Gin 路由、BFF 请求／回复、模块验证回调 | 运行时能力域 | `framework/middleware/` | §3.7.14～§3.7.17；编排统一处理器、通用信封和请求上下文，不决定许可 | 通过 |
| 连接和错误载体 `R-01`、`R-02`、`R-09` | 共享技术能力 | 机制运行态 | 机制规则 | 机制生命周期 | 组合根连接装配、`admin` 存储适配、通用响应器 | 独立基础库 | `pkg/database/`、`pkg/redispool/`、`pkg/uerror/` | §3.6.8；复用现有驱动和载体，不增加业务状态或接口 | 通过 |
<!-- /capability-ownership -->

### 3.2 独立设计复核

<!-- design-review -->
- 设计作者：lead
- 独立复核者：design-reviewer；追加复核 review-freeze
- 复核结论：通过
- 复核依据：按《项目规范》§3.4.9–10、§3.7.14–17，设计 §1.1、§3.1 将共享不变量的账号、会话账本、期限、授权及审计归 `admin`，`packet` 仅承载 BFF 跨进程消费的框架错误协议。§1.2–1.4 注入 `IIngressGate` / `IAuthenticator`，在读快照和写入／登录／刷新提交边界重验栅栏；生产证据不全保持关闭，在职核验到龄仅暂拒且仍纳入复核，人工写入和成功审计同事务，自动止损不等审计。§2.1、§3.3–3.4 按 §3.2.1 在临时生成的单一协议产物内执行 AST 后处理，模块级样例置于 `test`；依赖单向、现有基础库无代码变更，10 项需求、24 条规则和 64 个场景均有归属。`Q-08`～`Q-13` 原保留分支门槛；追加复核 review-freeze 确认用户授权后的 §2.4 保守冻结解除 Q-09/Q-11 阻塞，版本根、时间窗、外部 ID 边界与 BFF v1 适配落点修正后通过；又确认用户授权的 §2.5 修正 is_tenant_manager 层级、is_unjoin、随机 IV、TenureAttribution Unknown 与 challenge 后解除 Q-08/Q-12/Q-13 阻塞；签署不证明实现、现场联调或未决项已验证。
<!-- /design-review -->

### 3.3 放置决议

已核对实际工作树：Go 单模块为 `platform-admin`；已有连接池、MySQL/SQLite 和 Redis/内存替身适配器及错误载体，无现存 Gin 装配、协议、迁移或 Go 依赖锁文件。下表为未来实施写入范围，不表示文件已经落地。非业务模块的放置均为「非 DDD 设计」；生成物仅由列出的生成流程写入。

<!-- workflow-placement -->
| 产物 | 角色 | 路径 | 规则依据 | 变更 |
| --- | --- | --- | --- | --- |
| Go 依赖声明 | Go 模块 | `go.mod` | §3.9 按实际导入维护 | 修改 |
| Go 依赖校验和 | 依赖锁定 | `go.sum` | §3.9 工具生成 | 新增 |
| 框架错误码源 | 框架通用契约 | `framework/packet/error_code.proto` | §3.7.16 对外错误枚举 | 新增 |
| 框架错误信封源 | 框架通用契约 | `framework/packet/envelope.proto` | §3.7.16 BFF 可解码的错误信封 | 新增 |
| 框架错误码生成物 | 框架通用契约 | `framework/packet/error_code.pb.go` | §1.2 对应协议生成 | 新增 |
| 框架信封生成物 | 框架通用契约 | `framework/packet/envelope.pb.go` | §1.2 对应协议生成 | 新增 |
| 框架协议取值测试 | 框架通用契约 | `framework/packet/protocol_test.go` | §3.7 只核对协议取值与字段 | 新增 |
| AST 响应适配生成器 | 工程工具 | `tools/rspgen/main.go` | §3.9 开发期独立工具 | 新增 |
| AST 生成器测试 | 工程工具 | `tools/rspgen/main_test.go` | §3.9 同工具进程内测试 | 新增 |
| 协议生成入口 | 工程脚本 | `scripts/gen-proto.sh` | §3.9 POSIX 生成入口 | 新增 |
| BFF 业务协议源 | 业务契约源 | `protobuf/proto/admin_protocol.proto` | §3.1.1、§3.1.7 平铺接口契约 | 新增 |
| 业务错误枚举源 | 业务契约源 | `protobuf/proto/error_code.proto` | §1.2、§3.1.7 业务登记点 | 新增 |
| BFF 业务协议与响应适配生成物 | 业务契约生成码 | `protobuf/pb/admin_protocol.pb.go` | §3.2.1、§3.2.2、§3.2.8 临时生成后处理、单一输出 | 新增 |
| 业务错误枚举生成物 | 业务契约生成码 | `protobuf/pb/error_code.pb.go` | §3.2.2、§3.2.8 机器生成 | 新增 |
| BFF 契约字段和错误码测试 | 业务契约生成码 | `protobuf/pb/admin_protocol_test.go` | §3.2.8 只校验契约字段和取值 | 新增 |
| 持久化模型源 | 业务契约源 | `protobuf/proto/admin_model.proto` | §1.2、§3.1.7 与 Req/Rsp 分离 | 新增 |
| 持久化模型生成物 | 业务契约生成码 | `protobuf/pb/admin_model.pb.go` | §3.2.2 由模型源生成 | 新增 |
| 管理数据与审计初始化 | 数据迁移 | `migrations/00001_admin_state.sql` | §3.9 初始管理状态 DDL | 新增 |
| 认证会话与安全代次初始化 | 数据迁移 | `migrations/00002_admin_security.sql` | §3.9 初始安全账本 DDL | 新增 |
| 公共配置加载 | 公共配置 | `internal/config/config.go` | §3.8.8 归一化与基础设施通用配置 | 新增 |
| 公共配置测试 | 公共配置 | `internal/config/config_test.go` | §3.8.8 装配前输入校验 | 新增 |
| 运行配置样例 | 运行配置 | `configs/local/config.example.yaml` | §3.9 本地示例，不含真实密钥 | 新增 |
| 模块配置解析与校验 | 业务模块 | `internal/module/admin/options.go` | §3.8.8 模块私有配置 | 新增 |
| 模块配置测试 | 业务模块 | `internal/module/admin/options_test.go` | §3.4.8 与消费方同包 | 新增 |
| SQL 事务与模型读写 | 业务模块 | `internal/module/admin/store.go` | §1.4、§3.4.8 业务私有持久化操作 | 新增 |
| 事务与审计原子性测试 | 业务模块 | `internal/module/admin/store_test.go` | §3.4.8 同模块存储测试 | 新增 |
| 会话及凭证用例 | 业务模块 | `internal/module/admin/session.go` | §3.4.9 认证权威与轮换 | 新增 |
| 会话边界测试 | 业务模块 | `internal/module/admin/session_test.go` | §3.4.8 同模块时间及并发测试 | 新增 |
| 安全门与代次恢复 | 业务模块 | `internal/module/admin/security.go` | §3.4.9 恢复决定会话是否可用 | 新增 |
| 代次恢复测试 | 业务模块 | `internal/module/admin/security_test.go` | §3.4.8 不确定状态与多实例替身 | 新增 |
| 账号资格、建号和自动状态用例 | 业务模块 | `internal/module/admin/service.go` | §3.4.8 业务判断与编排 | 新增 |
| 账号资格测试 | 业务模块 | `internal/module/admin/service_test.go` | §3.4.8 同模块用例测试 | 新增 |
| 持续复核调度 | 业务模块 | `internal/module/admin/review.go` | §3.4.9 以业务事实确定任务与预算 | 新增 |
| 复核时限测试 | 业务模块 | `internal/module/admin/review_test.go` | §3.4.8 假时钟与批量替身 | 新增 |
| 权限和生效时授权 | 业务模块 | `internal/module/admin/permissions.go` | §3.4.9 角色、范围与会话联合裁决 | 新增 |
| 权限裁决测试 | 业务模块 | `internal/module/admin/permissions_test.go` | §3.4.8 权限和范围断言 | 新增 |
| 账号、组、绑定与委派写入 | 业务模块 | `internal/module/admin/mutations.go` | §3.4.8 实际生效的管理写入 | 新增 |
| 原子管理写入测试 | 业务模块 | `internal/module/admin/mutations_test.go` | §3.4.8 覆盖竞争与禁止副作用 | 新增 |
| 后台账号、组和历史审计读模型 | 业务模块 | `internal/module/admin/queries.go` | §3.4.8 模块内授权分页 | 新增 |
| 授权分页测试 | 业务模块 | `internal/module/admin/queries_test.go` | §3.4.8 同模块可见性测试 | 新增 |
| 飞书通讯录适配 | 业务模块 | `internal/module/admin/directory.go` | §3.4.6 只服务模块的证据翻译 | 新增 |
| 飞书通讯录适配测试 | 业务模块 | `internal/module/admin/directory_test.go` | §3.4.8 适配边界替身 | 新增 |
| 飞书回调适配与去重入口 | 业务模块 | `internal/module/admin/events.go` | §3.4.8 回调专属验证和触发 | 新增 |
| 飞书回调测试 | 业务模块 | `internal/module/admin/events_test.go` | §3.4.8 事件验证与幂等测试 | 新增 |
| 进程组件生命周期 | 生命周期契约 | `framework/lifecycle/lifecycle.go` | §3.7 固定契约与托管 | 新增 |
| 生命周期测试 | 生命周期契约 | `framework/lifecycle/lifecycle_test.go` | §3.7 进程内顺序与失败测试 | 新增 |
| HTTPS 传输包装 | 运行时能力域 | `framework/transport/http.go` | §3.7.8 生命周期托管 | 新增 |
| HTTP 停机测试 | 运行时能力域 | `framework/transport/http_test.go` | §3.7.2 传输级排空 | 新增 |
| Gin 泛型注册与绑定 | 运行时能力域 | `framework/handler/handler.go` | §3.7.17 统一入口机制 | 新增 |
| 统一响应和错误映射 | 运行时能力域 | `framework/handler/response.go` | §1.2、§3.7.17 单一输出边界 | 新增 |
| Gin 注册与响应测试 | 运行时能力域 | `framework/handler/handler_test.go` | §3.7.8 与通用注册器同包 | 新增 |
| 追踪、恢复、限流与身份接力 | 运行时能力域 | `framework/middleware/pipeline.go` | §3.7.15、§3.7.17 使用方接口注入 | 新增 |
| BFF 输入／输出保护 | 运行时能力域 | `framework/middleware/security.go` | §3.7.8 基于统一响应与处理链 | 新增 |
| 管线回归测试 | 运行时能力域 | `framework/middleware/pipeline_test.go` | §3.7.8 进程内保护与恢复 | 新增 |
| BFF 保护测试 | 运行时能力域 | `framework/middleware/security_test.go` | §3.7.8 请求绑定、加解密和重放测试 | 新增 |
| BFF v1 线协议规范化与编解码 | 运行时能力域 | `framework/middleware/bff_v1.go` | §3.7.8 基于中间件接口实现 BFF v1 签名规范化和传输编解码 | 新增 |
| BFF v1 线协议测试 | 运行时能力域 | `framework/middleware/bff_v1_test.go` | §3.7.8 同包验证冻结的签名、信封与向量 | 新增 |
| 后台模块装配与可取消组件 | 业务模块 | `internal/module/admin/module.go` | §3.4.8 组件装配 | 新增 |
| 后台路由注册与 Method 映射 | 业务模块 | `internal/module/admin/routes.go` | §3.4.8 入口与权限映射 | 新增 |
| 后台协议转换与错误赋码 | 业务模块 | `internal/module/admin/handlers.go` | §3.4.8 处理器只做协议转换 | 新增 |
| 管理路由与副作用验证 | 业务模块 | `internal/module/admin/routes_test.go` | §3.4.8 测试已注册接口 | 新增 |
| BFF 对接样例测试 | 业务模块 | `internal/module/admin/test/bff_test.go` | §3.4.8 模块级进程内黑盒验证 | 新增 |
| BFF 可复用测试数据 | 业务模块 | `internal/module/admin/test/testdata/bff_v1.json` | §3.4.8 模块级测试专用合成数据 | 新增 |
| BFF 版本化对接说明 | 项目文档 | `docs/bff-admin-v1.md` | §3.9 可交付的对接与样例用法 | 新增 |
| 依赖装配与显式注册 | 组合根 | `internal/bootstrap/bootstrap.go` | §3.8.8 唯一组合根 | 新增 |
| 装配与入口隔离测试 | 组合根 | `internal/bootstrap/bootstrap_test.go` | §3.8.8 装配时校验及失败回滚 | 新增 |
| 管理程序入口 | 程序入口 | `cmd/admin/main.go` | §3.8.1、§3.8.8 与二进制同名 | 新增 |
| 构建与测试入口 | 构建入口 | `Makefile` | §1.1、§3.9 输出到 output | 新增 |
| 忽略构建／本地运行产物 | 仓库元数据 | `.gitignore` | §1.5、§3.9 不入库 | 新增 |
<!-- /workflow-placement -->

**依赖方向**：`cmd/admin` → 公共配置、组合根、生命周期和 `packet` 错误枚举；组合根 → 公共配置、`admin`、框架及现有适配器；`admin` → 自身用例、业务生成码、公开框架契约及基础库。类型化适配器和测试替身在消费方接口背后，生产装配不包含替身。框架层内：`packet` 是契约层（只依赖 Go 标准库与官方 Protobuf 运行时）；`lifecycle` 是基础层；`transport`、`handler` 是机制层（前者只依赖生命周期，后者只依赖 packet 和通用载体）；`middleware` 是组合层，只依赖处理器契约与 packet。通用响应器的业务码映射作为数据在装配时注入，框架不导入业务枚举；业务代码不自写通用错误信封。`admin` 私有模型由模块独占，`protobuf/pb` 不回引任何项目包。框架不访问业务表、键、DTO 或读取业务配置；不新增 `internal/contract` 或 `internal/shared`。AST 工具不进入服务依赖图。

### 3.4 归属裁决

<!-- affected-modules: admin -->

同一裁决适用于多个编号时合并列举，不用编号范围代替逐条关联。无其他业务模块作为只读依赖；现存连接池、适配器与错误载体，以及外部 BFF、飞书和网关均为只读依赖，本变更不改其代码。

<!-- module-attribution -->
| 需求/规则 | 业务模块/角色 | 归属路径 | 裁决依据 | 变更 | 复核 |
| --- | --- | --- | --- | --- | --- |
| `R-01`、`R-04`、`R-05`、`BR-01`、`BR-02`、`AC-01`、`AC-02`、`AC-04`、`AC-05`、`AC-06` | admin | `internal/module/admin/service.go` | 建号和可登录资格是后台身份权威，不在 BFF 附带声明中裁决 | 新增 | 通过 |
| `R-04`、`R-05`、`BR-04`、`BR-05`、`BR-06`、`AC-09`、`AC-10`、`AC-11`、`AC-12`、`AC-13`、`AC-14`、`AC-48` | admin | `internal/module/admin/service.go`、`internal/module/admin/store.go` | 资格状态及离职清理由同一模块提交，事件与审计分离 | 新增 | 通过 |
| `R-05`、`R-10`、`BR-07`、`BR-08`、`AC-15`、`AC-16`、`AC-17`、`AC-20` | admin | `internal/module/admin/review.go`、`internal/module/admin/service.go` | 业务确认时限、资料证据和撤权由模块持有并调度 | 新增 | 通过 |
| `R-06`、`BR-01`、`BR-08`、`BR-09`、`BR-10`、`AC-03`、`AC-18`、`AC-19`、`AC-21`、`AC-23`、`AC-24`、`AC-25`、`AC-26`、`AC-27`、`AC-28`、`AC-29`、`AC-30` | admin | `internal/module/admin/session.go`、`internal/module/admin/permissions.go` | 会话唯一性、超管代次和凭证时限共享身份规则 | 新增 | 通过 |
| `R-06`、`R-08`、`BR-11`、`AC-31`、`AC-32` | admin | `internal/module/admin/session.go`、`internal/module/admin/handlers.go`、`internal/module/admin/test/bff_test.go` | 业务只为确定未执行的结果赋码；对接样例区分未知结果 | 新增 | 通过 |
| `R-07`、`BR-12`、`AC-33` | admin | `internal/module/admin/permissions.go`、`internal/module/admin/routes.go` | 七项权限、并集和注册路由映射是业务裁决 | 新增 | 通过 |
| `R-04`、`R-07`、`R-08`、`BR-03`、`BR-13`、`AC-07`、`AC-08`、`AC-22`、`AC-34`、`AC-35`、`AC-36`、`AC-37`、`AC-38` | admin | `internal/module/admin/mutations.go`、`internal/module/admin/permissions.go` | 账号启停、控制目标范围和变动组权限必须在写入时判定 | 新增 | 通过 |
| `R-07`、`BR-14`、`BR-15`、`BR-16`、`AC-39`、`AC-40`、`AC-41`、`AC-42`、`AC-43`、`AC-44` | admin | `internal/module/admin/mutations.go` | 组生命周期、内置组保护、普通管理员权限上限及委派属该模块 | 新增 | 通过 |
| `R-08`、`BR-17`、`BR-18`、`AC-45`、`AC-46`、`AC-47` | admin | `internal/module/admin/mutations.go`、`internal/module/admin/store.go` | 授权、版本、写入与成功审计共享事务 | 新增 | 通过 |
| `R-01`、`BR-12`、`BR-18`、`AC-49` | admin | `internal/module/admin/queries.go` | 查询权限、历史保留及分页归管理上下文 | 新增 | 通过 |
| `R-09`、`BR-19`、`AC-50`、`AC-51`、`AC-52` | admin | `internal/module/admin/security.go`、`internal/module/admin/session.go` | 旧凭证拒绝及新登录的最终裁决属于业务安全门 | 新增 | 通过 |
| `R-03`、`R-05`、`BR-21`、`AC-56` | admin | `internal/module/admin/events.go`、`internal/module/admin/directory.go` | 可信外部事实的识别与资格刷新由唯一消费方负责 | 新增 | 通过 |
| `R-03`、`R-10`、`BR-24`、`AC-63` | admin | `internal/module/admin/test/bff_test.go`、`internal/module/admin/test/testdata/bff_v1.json` | 组合真实用例、框架和业务替身回放，新样例不夸大部署证据 | 新增 | 通过 |
| `R-01`、`R-02`、`BR-23`、`AC-60`、`AC-61`、`AC-64` | 生命周期契约 | `framework/lifecycle/lifecycle.go`、`framework/lifecycle/lifecycle_test.go` | 能力归属判定：BR-23；管理组件顺序、回滚与停止，不持有账号状态 | 新增 | 通过 |
| `R-02`、`BR-23`、`AC-61`、`AC-64` | 运行时能力域 | `framework/transport/http.go`、`framework/transport/http_test.go` | 能力归属判定：BR-23；传输排空消费生命周期契约 | 新增 | 通过 |
| `R-02`、`BR-22`、`AC-57`、`AC-59` | 运行时能力域 | `framework/handler/handler.go`、`framework/handler/response.go`、`framework/handler/handler_test.go` | 能力归属判定：BR-22；绑定和错误响应跨注册模块统一 | 新增 | 通过 |
| `R-02`、`BR-22`、`AC-59` | 框架通用契约 | `framework/packet/error_code.proto`、`framework/packet/envelope.proto`、`framework/packet/error_code.pb.go`、`framework/packet/envelope.pb.go`、`framework/packet/protocol_test.go` | 能力归属判定：BR-22；BFF 经网络解码信封，处理器使用跨层协议错误段 | 新增 | 通过 |
| `R-02`、`R-03`、`BR-20`、`BR-22`、`AC-53`、`AC-54`、`AC-55`、`AC-58`、`AC-59` | 运行时能力域 | `framework/middleware/pipeline.go`、`framework/middleware/security.go`、`framework/middleware/pipeline_test.go`、`framework/middleware/security_test.go`、`framework/middleware/bff_v1.go`、`framework/middleware/bff_v1_test.go` | 能力归属判定：BR-20；BFF 消息保护和通用请求管线只调用验证能力，BFF v1 编解码与规范化仅是传输机制 | 新增 | 通过 |
| `R-01`、`R-09` | 独立基础库 | `pkg/database/database.go`、`pkg/database/adapter/mysql/client.go`、`pkg/database/adapter/sqlite/client.go`、`pkg/redispool/redispool.go`、`pkg/redispool/adapter/goredis/client.go`、`pkg/redispool/adapter/miniredis/client.go` | 能力归属判定：R-09；运行与进程内替身复用已有技术驱动接口 | 无代码变更 | 通过 |
| `R-02`、`BR-22` | 独立基础库 | `pkg/uerror/uerror.go` | 能力归属判定：R-02；只传递所提供错误码及内部原因，外部映射另有所有者 | 无代码变更 | 通过 |
| `R-02`、`BR-22`、`AC-62` | 工程工具 | `tools/rspgen/main.go`、`tools/rspgen/main_test.go` | AST 分析仅在生成环节使用 | 新增 | 通过 |
| `R-02`、`AC-62` | 工程脚本 | `scripts/gen-proto.sh` | 可重现的生成归脚本流程 | 新增 | 通过 |
| `R-01`、`R-03`、`R-06`、`R-07`、`BR-11`、`BR-17` | 业务契约源 | `protobuf/proto/admin_protocol.proto`、`protobuf/proto/error_code.proto` | BFF 与 Gin 公共业务契约，字段及错误码单点登记 | 新增 | 通过 |
| `R-01`、`R-03`、`R-06`、`R-07`、`AC-62` | 业务契约生成码 | `protobuf/pb/admin_protocol.pb.go`、`protobuf/pb/error_code.pb.go`、`protobuf/pb/admin_protocol_test.go` | 契约与生成物一一对应，不引入框架依赖 | 新增 | 通过 |
| `R-04`、`R-06`、`R-07`、`R-08`、`R-09` | 业务契约源 | `protobuf/proto/admin_model.proto` | 业务模块独占的数据载荷，和公开协议隔离 | 新增 | 通过 |
| `R-04`、`R-06`、`R-07`、`R-08`、`R-09` | 业务契约生成码 | `protobuf/pb/admin_model.pb.go` | 模型源的独立机器生成物，仅 admin 消费 | 新增 | 通过 |
| `R-01`、`R-04`、`R-06`、`R-07`、`R-08`、`R-09` | 数据迁移 | `migrations/00001_admin_state.sql`、`migrations/00002_admin_security.sql` | MySQL 的结构和约束由迁移登记 | 新增 | 通过 |
| `R-02`、`R-03`、`BR-23` | 公共配置 | `internal/config/config.go`、`internal/config/config_test.go` | 公共选项加载和归一化，业务片段仅传递给模块 | 新增 | 通过 |
| `R-04`、`R-05`、`R-06`、`R-09` | admin | `internal/module/admin/options.go`、`internal/module/admin/options_test.go` | 模块解析自己负责的资格、时限与恢复设置 | 新增 | 通过 |
| `R-01`、`R-02`、`R-03` | 运行配置 | `configs/local/config.example.yaml` | 说明部署分组及合成示例 | 新增 | 通过 |
| `R-01`、`R-02`、`R-03`、`AC-60` | 组合根 | `internal/bootstrap/bootstrap.go`、`internal/bootstrap/bootstrap_test.go` | 唯一注入实际实现、物理隔离两个路由集 | 新增 | 通过 |
| `R-01`、`R-05`、`BR-23` | admin | `internal/module/admin/module.go` | 模块托管其复核工作并由组合根注册 | 新增 | 通过 |
| `R-01`、`R-02`、`BR-23` | 程序入口 | `cmd/admin/main.go` | 只负责加载、装配和运行 | 新增 | 通过 |
| `R-01`、`R-02` | Go 模块 | `go.mod` | 依赖随实际实现更新，不引入第二个模块 | 修改 | 通过 |
| `R-01`、`R-02` | 依赖锁定 | `go.sum` | 工具生成可复现校验和 | 新增 | 通过 |
| `R-01`、`R-02` | 构建入口 | `Makefile` | 单服务可构建，提供统一测试入口 | 新增 | 通过 |
| `R-01` | 仓库元数据 | `.gitignore` | 不提交交付产物及本地配置 | 新增 | 通过 |
| `R-10`、`BR-24`、`AC-63` | 项目文档 | `docs/bff-admin-v1.md` | 将稳定契约、错误处置与可复跑样例交给 BFF | 新增 | 通过 |
| `R-07`、`R-08`、`AC-33`、`AC-35`、`AC-49` | admin | `internal/module/admin/routes_test.go`、`internal/module/admin/permissions_test.go`、`internal/module/admin/mutations_test.go`、`internal/module/admin/queries_test.go` | 用入口、权限与状态证据核对实际裁决，不只测路由存在 | 新增 | 通过 |
| `R-04`、`R-05`、`R-06`、`R-09`、`AC-03`、`AC-15`、`AC-47`、`AC-50`、`AC-56` | admin | `internal/module/admin/service_test.go`、`internal/module/admin/review_test.go`、`internal/module/admin/session_test.go`、`internal/module/admin/store_test.go`、`internal/module/admin/security_test.go`、`internal/module/admin/events_test.go`、`internal/module/admin/directory_test.go` | 用受控时钟、事务及外部适配替身验证既定风险，不替代现场证据 | 新增 | 通过 |
<!-- /module-attribution -->
