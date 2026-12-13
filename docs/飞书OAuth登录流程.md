# 飞书 OAuth 登录流程

## 1. 目标和接入配置

飞书通过 **OAuth 2.0 授权码流程 + PKCE S256** 证明用户身份；管理后台按本地绑定确定用户、租户和准入权限。成功后只建立本地 Cookie Session，前端随后领取本系统 JWT 和请求签名密钥。会话撤销、JWT、签名和防重放规则见[管理后台安全设计方案](./管理后台安全设计方案.md)。

| 配置 | 做法 |
| --- | --- |
| 飞书应用 | 企业自建应用；为每个环境配置独立的 App ID、App Secret、回调和允许租户。发布应用并确认目标用户在可用范围内 |
| 重定向 URL | 在飞书开发者后台「开发配置 → 安全设置」登记完整 HTTPS URL，例如 `https://gm.example.com/auth/oauth/feishu/callback`；授权与换码都显式发送同一个固定值，不接受浏览器传入或从转发头拼接 |
| 权限 | 本期只读取登录所需的基本用户身份，按飞书实际权限要求配置并完成测试应用核验；不请求 `offline_access`，不持久化飞书 Token |
| 本地账号 | 只允许已预置绑定的有效后台账号。绑定键为 `(provider=feishu, app_id, tenant_key, open_id)`，对该四元组做唯一约束；权限以本地账号和目标资源为准，不用邮箱、手机号或姓名匹配，不在首次 OAuth 登录自动建号 |
| 凭证与超时 | App Secret 只由服务端从密钥管理读取，与 JWT/会话密钥分开；OAuth 状态建议有效 5 分钟，换码和查询用户信息各建议设 5 秒超时 |

中国版飞书仅连接下列官方端点；Lark 或其他 OAuth 供应商应有单独的应用配置和适配器，不混用飞书应用与端点。

| 用途 | 飞书官方端点 |
| --- | --- |
| 用户授权（浏览器顶层导航） | `GET https://accounts.feishu.cn/open-apis/authen/v1/authorize` |
| 授权码换令牌（后端调用） | `POST https://open.feishu.cn/open-apis/authen/v2/oauth/token` |
| 获取当前用户身份（后端调用） | `GET https://open.feishu.cn/open-apis/authen/v1/user_info` |

## 2. 登录时序

```mermaid
sequenceDiagram
    participant B as 浏览器
    participant G as 管理后台
    participant F as 飞书
    B->>G: POST 发起登录（同源）
    G-->>B: 授权 URL、临时 Cookie
    B->>F: 顶层导航到授权页
    F-->>B: 授权后重定向，携带 code 和 state
    B->>G: GET 回调（附带临时 Cookie）
    G->>G: 验证浏览器绑定并原子消费 state
    G->>F: 用 code 和 verifier 换取飞书用户令牌
    G->>F: 以飞书用户令牌查询用户身份
    G->>G: 检查租户及本地绑定，创建 Session 和一次性交付状态
    G-->>B: 设置会话 Cookie，303 到同源登录完成页
    B->>G: POST 一次性领取本地凭证（同源）
    G-->>B: 本地 JWT 和签名密钥
```

### 2.1 发起：`POST /auth/oauth/feishu/start`

1. 登录页发无请求体的同源请求，携带 `X-GM-Session: 1`；服务端严格检查 `Origin` 并限流。不需要本地 JWT 或业务签名；已有本地会话在发起阶段不变更。
2. 为浏览器设置或复用随机的 `__Host-gm_oauth` 临时绑定 Cookie，值为至少 256 位随机数（无填充 Base64URL），属性为 `Secure; HttpOnly; SameSite=Lax; Path=/`，不设 `Domain`，有效期覆盖当前登录尝试。它不是登录凭证；`Lax` 允许飞书回跳时顶层 GET 携带此 Cookie。
3. 每次发起分别生成至少 256 位随机 `state` 和高熵 PKCE `code_verifier`（32 随机字节的无填充 Base64URL 为 43 个字符）。以 `SHA-256(state)` 为 Redis 查找键，保存浏览器绑定 Cookie 的摘要、供应商、App ID、固定回调、verifier 和过期时间。verifier 保存在服务端；临时状态建立失败不返回授权 URL。多个标签页共享浏览器绑定值，但每次尝试各有独立 state；首次并发起登录且尚未拿到绑定 Cookie 的冷启动，以浏览器实际保留的 Cookie 为准，另一次需重新开始。
4. 用标准 URL 构造器拼接授权 URL，带上 `client_id`、`response_type=code`、`redirect_uri`、`state`、`code_challenge=BASE64URL(SHA256(code_verifier))`（无填充）和 `code_challenge_method=S256`；只在需要时加入最小 `scope`。响应是 `200 {"authorization_url":"…"}`，前端顶层导航到这个 URL，不用跨域 fetch 请求飞书授权页。

### 2.2 回调与服务端换码：`GET /auth/oauth/feishu/callback`

1. 回调只接收固定路由上的 GET。要求恰好一个有效的 `state`，以及一个非空的 `code` 或 `error`（二选一且不能重复）。收到格式正确的回调后，在**同一次原子操作**中校验 state 未过期、供应商和应用一致、临时 Cookie 摘要匹配，并仅在匹配时消费事务、取出 verifier。绑定不匹配不能消耗合法浏览器的事务。相同 state 的并发回调最多一个进入换码；没有 state 的错误回调也不能进入换码。
2. 如果供应商返回拒绝，已匹配的事务仍视为已消费，转入失败页。否则由服务端以 JSON 向 v2 端点发送 `grant_type=authorization_code`、`client_id`、`client_secret`、`code`、`redirect_uri` 和 `code_verifier`；检查 HTTP 状态、飞书业务码和返回字段（成功且有 `access_token`）。只调用固定 HTTPS 端点，不跟随重定向。授权码可能已被使用，超时或换码失败不重试原回调，前端重新发起登录。
3. 使用飞书 `access_token` 作 Bearer 调用 `user_info`，校验 HTTP 状态和飞书业务码后读取 `data.tenant_key`、`data.open_id`。以本应用 App ID、飞书返回的租户和 Open ID 查本地绑定；两字段缺失、租户不在允许名单、无绑定、账号已停用或无后台准入权限，均拒绝创建 Session。飞书的显示资料不参与权限裁决；飞书令牌只在当前后端流程中使用。
4. 本地准入通过后调用统一的会话创建用例，同时写入绑定该 Session 的短时一次性交付状态。成功才下发 `__Host-gm_session`，`303` 到固定同源登录完成页 `/login/complete`。回调不在 URL、页面或响应体交付本地 JWT、HMAC 密钥及飞书 Token；不会从回调参数获取目标页面。整个回调链路设置 `Cache-Control: no-store`、`Referrer-Policy: no-referrer`，网关访问日志不记录回调查询串。临时 Cookie 可保留到自身 TTL 结束以免影响其他标签页；已消费的 state 不会恢复。

### 2.3 首次领取、刷新与登出

- 在登录完成页，同源调用 `POST /auth/token`，附带 `X-GM-Session: 1`，由浏览器自动携带本地 Session Cookie。服务端原子消费一次性交付状态，成功后前端仅在页面内存保存本地 JWT 和 HMAC 密钥，并通过 SPA 路由进入后台，不触发整页刷新。所有非登录 API 全量执行主方案的安全插件链。
- 用户活跃时，在本地 JWT 到期前用完整的 JWT Bearer、Cookie Session、签名和 timestamp + nonce 调用 `POST /api/auth/refresh`，只换发本地 JWT，不访问飞书、不重发 HMAC 密钥。整页刷新丢失内存凭证、JWT 已过期、交付失败或会话失效时，重新走登录流程；不能仅凭 Cookie 续领。
- 本地注销只终止本地 Session，不退出飞书网页账号。飞书浏览器若仍有账号态，下一次 OAuth 可能不需重新输入账号；是否允许建立新会话仍由本地准入决定。

## 3. 异常和重试约定

| 场景 | 后台行为 | 浏览器结果 |
| --- | --- | --- |
| 发起登录的 Origin 或显式头不合规 | `403 origin_rejected`，不创建临时事务 | 留在登录页 |
| state 缺失、过期、已用、串供应商，或临时 Cookie 不匹配 | 不换码、不发会话；不匹配时不消费别人的事务 | `303 /login?reason=oauth_restart`，提示重新发起 |
| 用户取消授权 | 若 state 匹配，消费事务；不换码 | `303 /login?reason=oauth_cancelled` |
| 飞书换码/用户信息失败，或 Redis 不可用 | 不交付新会话；已消费的 state 不恢复，审计记录阶段和请求 ID | 导航回调返回 `303 /login?reason=oauth_unavailable`；发起接口的 Redis 故障返回 `503 security_store_unavailable` |
| 飞书租户错误、本地无绑定、账号无效或无权限 | 不创建会话、不改绑定 | `303 /login?reason=login_not_allowed`，不泄露绑定或权限细节 |
| 登录成功后刷新旧回调 | 仍按已消费 state 拒绝；不撤销此前已成功建立的本地会话 | 引导返回登录页或从后台入口继续已建立的有效会话 |

所有失败跳转只带本地固定枚举，不转发飞书的错误文本、code、state 或用户资料。网络故障时如果会话写入结果不明确，不下发 Cookie；未交付的随机会话凭证不能被客户端使用，孤立记录随会话 TTL 清理。登录审计不记录 OAuth 临时 Cookie、code、state、verifier、App Secret 或第三方令牌。

## 4. 联调验收条件

| 场景 | 通过条件 |
| --- | --- |
| 已绑定、已获准的飞书用户 | 回调仅下发本地 Session Cookie 并跳到登录完成页；本地 JWT 和 HMAC 密钥同源领取一次后，完整四项校验可通过 |
| 重复领取或续期 | 同一个登录交付状态最多成功一次；续期须在 JWT 到期前带齐四项凭证，只返回新 JWT |
| 回调被转给另一浏览器、state 过期或供应商不匹配 | 失败且没有飞书换码或本地会话写入；错浏览器的回调不消耗原浏览器的事务 |
| 同一个合法回调并发到达不同实例 | 最多一次换码和一次会话创建；重复回调无法覆盖或撤销已成功会话 |
| 替换授权码、损坏 verifier 或配置错误回调 | 飞书拒绝换码或本地拒绝处理，均不建立会话；应用登记值与两次 `redirect_uri` 一致 |
| 非白名单租户、未绑定、已停用账号 | 飞书授权成功也不能领取本地凭证 |
| 用户取消、网络超时、Redis 故障 | 页面给出可重试或取消的提示；不交付可用的新凭证，不自动重用原 code |
| 本地登出或被踢下线 | 原 Cookie 不能领取 JWT；原 JWT 和签名即使尚有效也不能通过业务 API |
| 代理日志与浏览器网络记录 | 授权码和 state 只出现在协议要求的授权/回调链路，不出现在随后本地跳转的 URL、Referer 或访问日志中；飞书 Token 不进入浏览器；实际浏览器的 SameSite 行为允许已授权顶层 GET 回调 |

已核对公开接口；实际 App ID、允许租户、授权范围、账号绑定数据和联调域名由应用管理员/部署维护者在接入时提供。真实租户的授权流程尚未执行。

## 5. 飞书官方参考

- [获取授权码](https://open.feishu.cn/document/authentication-management/access-token/obtain-oauth-code)：授权端点、GET 回调、state 和 PKCE S256。
- [获取 user_access_token（v2）](https://open.feishu.cn/document/authentication-management/access-token/get-user-access-token)：服务端换码参数、PKCE verifier 及令牌返回。
- [获取用户信息](https://open.feishu.cn/document/server-docs/authentication-management/login-state-management/get)：飞书用户令牌及 `open_id`、`tenant_key` 字段。
