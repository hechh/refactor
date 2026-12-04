# 接口注册与权限标识

每个 Gin 引擎创建一个根注册器，所有业务模块通过它及其子分组注册接口。注册在启动阶段完成后，才开始处理请求；不支持运行时修改接口目录。

接口标识由注册方指定为非空、无首尾空白的稳定字符串，例如 `admin.user.list`。标识在根注册器及所有子分组内唯一，不随 URL、路由前缀或注册顺序变化，也不允许 GET 和 POST 共用同一个标识。注册失败不占用标识。

```go
registrar := handler.NewRegistrar(engine)
// listUsers 为项目定义的强类型处理函数。
err := handler.GET(registrar, "/users", "admin.user.list", listUsers)
```

注册器维护唯一的接口目录，条目包含标识、HTTP 方法和完整路由模板。`Endpoints()` 返回目录副本，可供权限配置使用。`Endpoint(c)` 根据当前请求的方法和 Gin 匹配的路由模板查找接口，权限中间件可以在调用 `c.Next()` 前查询；未知路径或绕过注册器注册的路由返回未找到，应由权限模块拒绝。权限标识不从请求头、查询参数或路径实参读取。

```go
var registrar *handler.Registrar
engine.Use(func(c *gin.Context) {
    endpoint, ok := registrar.Endpoint(c)
    // allowed 由项目权限模块提供，按当前管理员和接口标识检查授权。
    if !ok || !allowed(c, endpoint.ID) {
        c.AbortWithStatus(http.StatusForbidden)
        return
    }
    c.Next()
})
registrar = handler.NewRegistrar(engine)
```

框架负责注册唯一性和接口识别，不依赖管理员、角色或授权存储。权限模块负责身份认证、授权判定以及拒绝响应；业务处理函数继续负责自身业务行为。

验收覆盖：跨分组、跨方法的标识冲突；空标识；失败后重用标识；动态路径识别；中间件允许与拒绝；未知路由识别；目录副本隔离；现有绑定和响应契约。
