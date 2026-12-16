# BFF v1 对接说明（`/bff/v1`）

本文档对应 `design.md` §2.4 的 Q-09 冻结契约与 `framework/middleware/bff_v1.go` 的生产适配器，面向需要调用 Gin 管理后台的 BFF 实现者。

- 版本作用域：`gin-admin/bff/v1`（`middleware.BFFV1Scope`）
- 路由基础路径：`/bff/v1`
- 生产适配器：`middleware.NewBFFV1Canonicalizer()`（`ISignatureCanonicalizer`）、`middleware.NewBFFV1Codec()`（`ITransportCodec`）
- 请求信封头名：`X-BFF-Envelope`（`middleware.BFFV1EnvelopeHeader`）
- 所有字段名均为 `snake_case`；时间为 UTC Unix **秒**（`int64`）
- 本文与样例只使用合成密钥和合成身份，不代表真实 BFF、飞书租户或生产部署已经验证

## 1. 请求线格式

### 1.1 信封头

每一个 BFF 请求必须恰有一个 `X-BFF-Envelope` HTTP 请求头，其值是一个 UTF-8 JSON 对象。重复该头、空值或非法 JSON 都会被拒绝。请求的 HTTP 原始 body 必须为空；有体请求的密文只放在信封的 `encryption.ciphertext` 中。`GET` 不得携带加密体。

请求信封字段：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `scope` | string | 必须等于注入作用域 `gin-admin/bff/v1` |
| `purpose` | string | 仅 `login`、`refresh`、`background`、`interactive`；必须与注册路由匹配 |
| `issued_at` | int64 | UTC Unix 秒，必须为正；用于请求有效时间窗 |
| `nonce` | string | 非空、不含换行；与作用域组成防重放键 |
| `signing_key_id` | string | 必须是已注入签名密钥环中的 `key_id`，未知标识不回落至活跃密钥 |
| `signature` | string | HMAC-SHA256 的 base64url 无填充编码（恰好 32 字节解码结果） |
| `encryption` | object，可省 | 有体请求必填；无体请求不得携带。包含下表的三个字段 |

`encryption` 对象：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| `key_id` | string | 已注入 AES-256-GCM 加密密钥环中的标识 |
| `nonce` | string | AES-GCM nonce 的 base64url 无填充编码，解码后非空 |
| `ciphertext` | string | AES-256-GCM 密文（含认证标签）的 base64url 无填充编码，解码后非空 |

适配器严格解析 JSON：字段名只接受上文冻结的 snake_case 精确拼写（包括 `encryption` 内的 `key_id`、`nonce`、`ciphertext`）；`Scope`、`Nonce`、`Key_ID` 等大小写别名，以及与规范字段并存的逻辑重复键（例如 `scope` 与 `Scope` 同时出现）一律在解码前拒绝，不使用 `encoding/json` 的大小写不敏感匹配。还拒绝未知字段、重复键、尾随 JSON 值、非对象 `encryption` 以及含换行的行字段。base64url 字段逐字符只允许 `A-Z`、`a-z`、`0-9`、`-`、`_`，禁止填充 `=`、空格、制表符、CR/LF 与任何标准 base64 字符（`+`、`/`）；随后使用严格无填充解码器，故不会像标准库默认解码那样忽略 CR/LF，也拒绝非规范尾随位。`GET` 带 `encryption` 会由请求验证阶段拒绝。

### 1.2 请求规范字节

签名覆盖的 UTF-8 字节由以下 11 行以 `\n` 连接，并在最后一行后保留 `\n`：

1. 固定前缀 `BFF1`
2. HTTP 方法（大写）
3. 完整请求路径（例如 `/bff/v1/login`；不使用路由模板）
4. 查询串：按 RFC 3986 对名与值进行百分号编码，再按编码后的名、再按编码后的值排序，以 `name=value` 用 `&` 连接；无查询为空串
5. 原始 `Authorization` 请求头的值；无该头为空串（Cookie 不参与认证，也不纳入本行）
6. `purpose`
7. 十进制 `issued_at`
8. `nonce`
9. `scope`
10. `signing_key_id`
11. 无体时固定为 `-`；有体时为**密文字节**（`encryption.ciphertext` 解码后的字节）的小写十六进制 SHA-256

RFC 3986 编码仅保留 unreserved 字符（`A-Z`、`a-z`、`0-9`、`-`、`.`、`_`、`~`）；空格编码为 `%20`，其余字节以大写 `%XX` 编码。注意：当查询为空且无 `Authorization` 时，第 4、5 行均为空行，因此路径行与 `purpose` 行之间有两个空行。

`signature = base64url_no_padding(HMAC-SHA256(signing_key, canonical_request_bytes))`。

样例（`testdata/bff_v1.json` 的 `login_request` 向量）：

```text
BFF1
POST
/bff/v1/login


login
1767225600
bff-vector-login-nonce-0001
gin-admin/bff/v1
sign-a
426b1b619dd8c5c6a1cf88d9ccbd1df11c922d9433b6b68daa4e942c4095e7ad
```

（上方路径行后有两个空行，依次是空查询行和空 `Authorization` 行。）

## 2. 响应线格式

受保护响应的 HTTP 响应体是一个 JSON 对象，`Content-Type: application/json; charset=utf-8`。字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `scope` | string | 原请求作用域 |
| `issued_at` | int64 | 响应签发的 UTC Unix 秒 |
| `signing_key_id` | string | 响应签名使用的已注入签名密钥标识 |
| `signature` | string | 响应 HMAC-SHA256 的 base64url 无填充编码 |
| `method` | string | 原请求 HTTP 方法 |
| `path` | string | 原请求完整路径 |
| `nonce` | string | 原请求 Nonce |
| `request_digest` | string | 原请求规范字节的小写十六进制 SHA-256（64 个十六进制字符） |
| `status` | int | 原响应 HTTP 状态码（100–599） |
| `encryption` | object | 必填，包含 `key_id`、`nonce`、`ciphertext`，均为 base64url 无填充字节字段（`key_id` 为明文标识） |

响应规范字节由以下 9 行以 `\n` 连接，并在最后一行后保留 `\n`：

1. 固定前缀 `BFF1-RESPONSE`
2. 原请求 HTTP 方法（大写）
3. 原请求完整路径
4. `scope`
5. 原请求 `nonce`
6. `request_digest`（请求规范字节的十六进制 SHA-256）
7. 十进制响应 `issued_at`
8. 十进制 HTTP 状态码
9. 无密文为 `-`；否则为**响应加密体密文字节**（`encryption.ciphertext` 解码后的字节）的小写十六进制 SHA-256

样例（`response` 向量）：

```text
BFF1-RESPONSE
POST
/bff/v1/login
gin-admin/bff/v1
bff-vector-login-nonce-0001
7dd883dad28e19c93931f11af0071325b37fb72d1545f4714527f791ea100b9e
1767225600
200
72d5c9a1e8aef0b44221cb7934c137aa20f69aac611ebfcc05e43353b1fb71ea
```

### 2.1 BFF 响应验证顺序

BFF 收到响应后必须按以下顺序处理；任一步失败都不得使用响应内容：

1. 解析响应信封，要求字段、base64url 与绑定摘要格式合法；
2. 用 `request_digest`、`method`、`path`、`scope`、`nonce` 与**原请求**核对，确认响应绑定的是当前原请求（不是另一条请求的响应）；
3. 校验响应 `issued_at` 在注入时间窗内（默认 60 秒；恰好 60 秒允许）；
4. 按上节计算响应规范字节，使用 `signing_key_id` 对应的已注入密钥验证 HMAC 签名；**先验签**；
5. 验签通过后才解密 `encryption` 的 AES-256-GCM 密文，再解析明文 JSON；
6. 明文中的业务 `code` 是唯一业务判断依据；`msg` 只是兼容字段。

原请求的 `request_digest` 是请求规范字节（含 query、Authorization、purpose、nonce、body 密文摘要等）的 SHA-256，因此响应不能张冠李戴到另一条请求。

## 3. 时间窗、Nonce 与密钥

- BFF 请求与响应的有效时间窗由组合根注入；冻结部署建议为 60 秒。`now - issued_at > RequestWindow` 或 `issued_at - now > RequestWindow` 拒绝；**恰好等于边界值仍允许**（本实现的时间窗判断为严格大于）。测试覆盖 ±60 秒接受、±61 秒拒绝。
- 请求 Nonce 由注入的原子屏障占用；同一 `(scope, nonce)` 在保留期内重复提交被拒。`NonceRetention >= max(120s, 2 × RequestWindow)`，并覆盖所有已注入签名密钥；Barrier 必须返回当前可写端代次证据。
- 登录声明中的 `authenticated_at` 不早于当前时间 60 秒且不晚于当前时间 5 秒；该窗口由 admin 会话用例校验，独立于传输签名时间窗。
- 签名与加密各使用带 `key_id` 的密钥环：验签/解密可使用任一已注入密钥，签发只使用活跃密钥；未知标识直接拒绝，不回落活跃密钥。旧密钥的已签名请求仍可验签（样例 `me_request` 使用 `sign-old`），响应使用当前活跃密钥签发。

## 4. 统一错误与公开业务码

业务失败仍是统一 JSON 明文信封（在受保护响应内）：

```json
{"code":10001,"msg":"访问凭证已过期，请刷新后重试"}
```

成功时 `code=0` 可省略；失败显式包含非零 `code` 与非空公开 `msg`。业务码与 HTTP 状态、公开兼容消息固定如下（`msg` 仅作兼容显示，BFF 必须按 `code` 判断）：

| code | 枚举 | HTTP | 公开 msg |
| --- | --- | --- | --- |
| 10001 | `TOKEN_EXPIRED` | 401 | 访问凭证已过期，请刷新后重试 |
| 10002 | `INVALID_CREDENTIAL` | 401 | 登录凭证无效 |
| 10003 | `FORBIDDEN` | 403 | 无权执行该操作 |
| 10004 | `QUALIFICATION_UNAVAILABLE` | 503 | 账号资格暂时无法核验，请稍后重试 |
| 10005 | `VERSION_CONFLICT` | 409 | 配置版本已变化，请重新读取后重试 |
| 10006 | `REFRESH_RETRY_REJECTED` | 409 | 刷新尝试被拒绝，请重新读取会话状态 |
| 10007 | `SECURITY_UNAVAILABLE` | 503 | 安全状态暂时不可用，请稍后重试 |
| 10008 | `INVALID_REQUEST` | 400 | 请求参数无效 |
| 10009 | `ACCOUNT_DISABLED` | 401 | 账号已被禁用 |
| 10010 | `LOGIN_DECLARATION_REJECTED` | 401 | 登录声明无效或已过期 |
| 10011 | `RESOURCE_NOT_FOUND` | 404 | 请求的资源不存在 |
| 10012 | `INTERNAL` | 500 | 服务内部错误 |
| 10013 | `REFRESH_REUSED` | 401 | 刷新凭证已被重复使用，请重新登录 |

请求在建立可信上下文之前失败（缺少/畸形信封、验签失败、时间窗越界、Nonce 重放、安全门/屏障不可用等）时，Gin 只返回**未加密的框架错误信封**（HTTP 400/503 等，`code=-1` 为 `UNKNOWN`）。它不携带可被当作业务结果的受保护响应；BFF 不得把它当作成功/业务 `TOKEN_EXPIRED`，也不得据此自动补发写入。

## 5. BFF 写入重试：可恢复过期与未知结果不同处置

BFF 侧不能把所有 401 或失败都当作“未执行、刷新后重发”。本仓库不实现 BFF 生产服务；`internal/module/admin/test/bff_test.go` 中的样例客户端只演示下列保守策略。

### 5.1 可恢复的 `TOKEN_EXPIRED`：只刷新并补发一次

只有在**同时满足**以下条件时，才可把管理写入视为可恢复过期：

1. 响应已通过原请求绑定、签名、时间窗验证，且解密成功；
2. 明文业务 `code` 恰好为 `TOKEN_EXPIRED=10001`（HTTP 401）；
3. Gin 明确保证**整个请求未执行**且会话尚可按规则恢复。

此时样例策略为：

1. 用当前托管 Refresh Token 和新的 `refresh_attempt_id` 调用 `POST /bff/v1/refresh`（`purpose=refresh`，仍走完整签名信封）；
2. 刷新成功后，用新的 Access Token、新的 Nonce 和新的 `issued_at` **重新签名**原管理请求并补发**一次**；
3. 补发仍正常接受实时权限、版本、安全门与防重放裁决；例如版本已变化时必须返回 `VERSION_CONFLICT=10005/409`，不得自动合并或回退版本；
4. 若补发再次返回 `TOKEN_EXPIRED`，停止并重新确认会话状态，**不得第二次刷新或第二次补发**；
5. 通过 `TOKEN_EXPIRED` 首次响应断言：没有业务写入、没有成功审计（`AC-23`）。

### 5.2 未知结果：不自动补发，先查状态或人工确认

以下情况属于**结果不明**，而不是可证明的失败：

- 网络超时、连接中断、未收到响应；
- 响应信封缺失、畸形、解密失败；
- 响应签名无效、时间窗过期、原请求绑定不匹配（例如拿另一条请求的响应）；
- 无法确认 Gin 明确返回了未执行的 `TOKEN_EXPIRED`。

未知结果可能已经执行了写入。BFF **不得**自动刷新后补发，也**不得**把未知当作“未执行”来覆盖或重试。正确处置是先读取实际状态（例如查询目标资源/操作记录）或人工确认，确认未执行后才按业务规则重新发起新请求。样例测试中篡改响应签名后：客户端写入尝试次数保持 1、刷新次数为 0，且目标绑定事实上已经生效（证明该结果确实不能当作未执行）。

### 5.3 普通 401 与安全拒绝

- `INVALID_CREDENTIAL=10002`、`ACCOUNT_DISABLED=10009`、`LOGIN_DECLARATION_REJECTED=10010`、`REFRESH_REUSED=10013` 等普通 401 **不是**刷新补发许可；样例策略只记录拒绝，不刷新、不补发。
- `SECURITY_UNAVAILABLE=10007`、`FORBIDDEN=10003`、`QUALIFICATION_UNAVAILABLE=10004` 等拒绝也不能被当作可恢复 `TOKEN_EXPIRED`。
- 浏览器 Cookie 永不参与认证；BFF 必须只通过 Authorization Bearer 提交 Access Token。

### 5.4 刷新轮换与尝试 ID（BFF 托管状态）

- 同一会话首次成功刷新会轮换双 Token；原刷新凭证进入 3 秒重试窗口；
- 窗口内用**同一旧 Refresh Token + 同一 `refresh_attempt_id`** 重试：返回该次同一对 Token，不再次轮换，不改变活动时间/绝对期限；
- 窗口内用旧 Refresh Token + **不同**尝试 ID：`REFRESH_RETRY_REJECTED=10006/409`，记录安全告警，不轮换、不吊销会话；BFF 应重读托管状态；
- 超过 3 秒窗口再使用已轮换的旧 Refresh Token：`REFRESH_REUSED=10013/401`，吊销该会话（不波及其他会话）；BFF 必须重新 OAuth；
- 刷新不改变会话的闲置/绝对上限，只有成功的 `interactive` 主动操作才推进活动。

### 5.5 安全代次切换与恢复语义

- 安全状态未知或恢复证据不完整时，受保护访问、刷新与切换前旧登录声明都失败关闭：访问/刷新被暂拒且无业务写入/新 Token；旧凭证和旧声明不能恢复；
- 恢复条件必须完整满足（唯一可信写端、仍接流量的实例都拒绝旧凭证且可重新核验资格，证据匹配当前代次），否则新登录也不开放；
- 条件满足后也只开放**新的可信 OAuth 声明**建立新代次会话；切换前的旧会话和旧声明不会因刷新、重试或新登录而恢复；
- 旧 Access Token/旧 Refresh Token 在新代次继续被拒；恢复后的新会话必须重新登录获得。

## 6. 可复跑向量与测试入口

样例文件：[`internal/module/admin/test/testdata/bff_v1.json`](../internal/module/admin/test/testdata/bff_v1.json)

包含：

- 作用域、受控时钟（`2026-01-01T00:00:00Z`）、请求时间窗 60 秒、Nonce 保留期 120 秒；
- 两枚合成签名密钥（活跃 `sign-a`、旧 `sign-old`）和两枚合成加密密钥（`enc-a`、`enc-old`）；
- `vectors.login_request`、`vectors.refresh_request`、`vectors.me_request`：请求明文、固定加密 Nonce、固定密文、`canonical_request`、`signature_base64url`；
- `vectors.response`：原请求摘要、状态码、响应明文、固定加密 Nonce/密文、`canonical_response`、`signature_base64url`。

在仓库根运行：

```powershell
go test -mod=readonly -v -count=1 -run '^Test_(BFFVectors|WriteRetryContract|RecoveryContract)_' ./internal/module/admin/test
go test -mod=readonly -v -count=1 ./framework/middleware
```

- 第一条通过实际注册的 Gin BFF 路由回放固定登录向量、刷新轮换/重试/重用、篡改/重放/时间窗拒绝、响应原请求绑定、`TOKEN_EXPIRED` 未执行与仅一次补发、未知结果不补发、安全代次切换与恢复；
- 第二条验证生产规范化器、`X-BFF-Envelope` 编解码与既有 middleware 回归；
- 测试只用合成密钥、受控时钟、内存事务替身和飞书通讯录替身；不连接 MySQL、Redis、真实飞书或网络，也不启动服务进程。

### 限制与未验证项

- 本样例不替代真实 BFF 实现、真实飞书租户字段权限、真实回调或网络入口验收；`EV-01`～`EV-03` 留待部署工程验证；
- 多实例 Redis 切换、安全恢复证据的现场采集、真实 HTTPS/mTLS 与容量/时延未由这些进程内测试证明；
- 时间窗、Nonce 保留期与密钥注入参数由组合根按 Q-10 配置；样例中的 60 秒/120 秒只是合成测试参数；
- 测试替身证明的是 Gin 对依赖结果的处理与业务状态/副作用；真实数据库约束、持久化与连接池行为属于另行工程验证。
