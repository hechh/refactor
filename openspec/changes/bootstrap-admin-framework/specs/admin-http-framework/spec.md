## Purpose

定义管理端 HTTP 模块共享的路由注册、安全准入和响应契约，使各模块接入后遵循一致的启动条件、访问边界和错误行为。

## ADDED Requirements

### Requirement: 模块路由注册与封存

管理端 HTTP 框架必须（MUST）在监听前完成模块路由注册并封存路由表；模块专属中间件只对该模块的请求生效。依据：BR-01、BR-16 / AC-01、AC-18。

#### Scenario: 合法注册在启动前封存

- **WHEN** 各模块声明并注册合法路由，且框架完成封存
- **THEN** 服务可以启动；请求只执行命中模块的专属中间件

#### Scenario: 非法注册被拒绝

- **WHEN** 出现重复注册、声明未落实或封存后尝试新增路由
- **THEN** 非法操作失败；启动期发现注册不完整或非法时不得开始监听

### Requirement: 路由安全档位与准入

管理端 HTTP 框架必须（MUST）按路由的 Public、SessionOnly 或 Protected 档位执行公共安全链，模块不得删除或重排该链。依据：BR-03 / AC-04。

#### Scenario: 按档位运行公共安全链

- **WHEN** 请求命中 Public、SessionOnly 或 Protected 路由
- **THEN** Public 允许匿名进入；SessionOnly 校验会话、Origin 和自定义头；Protected 依次执行 JWT、会话、HMAC、防重放和准入闸门

#### Scenario: 未通过准入时阻止业务处理

- **WHEN** Protected 请求到达闸门且缺少准入标记
- **THEN** 返回 HTTP 500 和 `SECURITY_CHAIN_INVALID`，不执行业务处理函数

### Requirement: 统一响应信封与错误映射

管理端 HTTP 框架必须（MUST）提供稳定的 `code`、`msg` 响应信封；已知错误按契约映射 HTTP 状态与业务错误码，未知错误不得泄露内部原因。依据：BR-02、BR-13 / AC-02、AC-14。

#### Scenario: 请求成功返回显式成功信封

- **WHEN** 合法请求处理成功
- **THEN** 返回 HTTP 200，响应显式包含 `code: 0`、`msg: "OK"` 和适用的业务字段

#### Scenario: 处理错误不泄露内部数据

- **WHEN** 处理函数返回已知业务错误或未知错误
- **THEN** 已知错误返回约定的 HTTP 状态和业务错误码；未知错误返回 HTTP 500 和 `INTERNAL_ERROR`；错误响应不得包含内部原因或已写入的部分业务字段
