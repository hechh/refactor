我想要基于gin框架创建一个管理后台服务，基本要求如下：
1、使用protobuf定义Req/Rsp。
2、框架层实现公共的安全中间件，以及接口范式（用于路由注册）。
3、每一模块可以设置独特的中间件，可以独立注册路由，公共安全中间件是统一拥有的。
4、bearer的token使用JWT生成，用于防止CSRF攻击。
5、使用cookie session控制用户的上、下线。
6、登录认证的中间件链需要支持飞书OAuth认证登录。


我想要基于gin框架创建一个管理后台服务，当前首要目标是实现框架这个底座，基本要求如下：
1、使用protobuf定义Req/Rsp，框架层Handler库定义type IRsp interface { SetErrorRsp(code int32, msg string) }，统一处理业务层返回的error，同时统一所有业务层注册的路由接口范式：type Handler[R any, T any] func(*gin.Context, *R, *T) error。
2、框架层实现通用的中间件，具体包括限流中间件、链路追踪中间件、异常恢复中间件、访问日志中间件、会话状态中间件、防篡改签名中间件、防重放中间价、认证中间价。
3、支持每个模块可以实现自己独特的中间件，可以独立注册路由；框架层只提供通用的中间件。
4、框架层提供组件管理模块，实现组件统一注册、初始化和关闭。业务层或第三方库可以通过实现组件接口，将模块的初始化和关闭交给框架层处理。即组件契约与全生命周期托管（正序初始化、失败回滚、信号监听与逆序关闭）。
5、框架层需要实现底层传输协议与服务器生命周期封装（HTTP/gRPC Server 启停）。

安全中间件的要求如下：
1、要实现请求参数防篡改功能。
2、使用timestamp + nonce机制实现防重放功能和请求有效时间控制。
3、为了防止CSRF攻击，业务 API 只接受显式的 `Authorization: Bearer <JWT>`，Cookie 不能独立调用业务 API。并且需要采用双token机制，即access token和refresh token。
4、为了控制用户的上下线，需要实现cookie session机制。

登录功能要求如下：
1、针对飞书OAuth认证登录，实现自己独特的中间件。
2、飞书登录的具体需求请查看 https://pcnl1fgxilla.feishu.cn/wiki/Toklw9sjZiI6jVknVIlcnNG1nCf。


我想让你负责这个需求探讨，但我现在不知道怎么精准描述它。你作为一名资深开发者，帮我找出还没说清楚的关键信息。每次只问一个问题，直到我们共同梳理出一个我满意的清晰目标。



* 使用 `errors.New` 或 `fmt.Errorf` 创建错误（`pkg/uerror/` 自身 API 实现、生成代码与第三方依赖除外），或用 `errors.Is`、`errors.As`、`errors.Join` 代替错误创建入口。


* [ ] 手写 Go 代码（含测试代码）无 `errors.New` 与 `fmt.Errorf`，创建错误统一使用 `uerror.New`、`uerror.Errorf`、`Wrap`、`Wrapf`，豁免仅限 `pkg/uerror/` 自身 API 实现、生成代码与第三方依赖；已核对新增错误码定义在 `protobuf/proto/error_code.proto`。
