# Platform Admin

第一版 Go 后台服务：注册、登录、会话刷新、登出和当前用户查询。用户、会话、限流和防重放状态保存在进程内，重启即清空；当前服务不接入 MySQL 或 Redis，也不提供 RBAC。

## 构建与测试

从仓库根目录执行。需要 Go 1.27；重新生成 Protobuf 需要 `protoc`、`protoc-gen-go` 及 PowerShell。

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File assets/scripts/generate-proto.ps1
go build -mod=readonly -o output/admin.exe ./cmd/admin
go test -mod=readonly -count=1 ./framework/... ./internal/... ./tools/pbtool
```

在具备 Go、CGO 和 C 编译器的环境中可对相同包运行竞态检查：

```sh
CGO_ENABLED=1 go test -mod=readonly -race -count=1 ./framework/... ./internal/... ./tools/pbtool
```

## 本地运行

仅在本地开发时复制 `assets/local/config.example.yaml` 到被忽略的 `assets/local/config.yaml`；配置中的 `public_origin` 必须与浏览器实际源一致。真实签名密钥应由进程环境或部署系统注入，至少 32 字节，不写入版本库。

```powershell
# 仅供本次本地运行；真实部署从密钥管理系统注入。
$env:ADMIN_JWT_KEY = [guid]::NewGuid().ToString('N') + [guid]::NewGuid().ToString('N')
$env:ADMIN_ENV = 'local'
$env:GIN_MODE = 'release'
.\output\admin.exe -config assets/local/config.yaml
```

在另一个终端，从仓库根运行回环端到端检查。`-Origin` 必须等于服务配置中的 `public_origin`：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File assets/scripts/e2e-auth.ps1 -BaseUri http://127.0.0.1:8080 -Origin http://localhost:3000
```

本地示例允许 HTTP，并默认开启注册。`assets/develop/config.yaml` 与 `assets/release/config.yaml` 是部署模板，分别设置 `ADMIN_ENV=develop` / `ADMIN_ENV=release`（未设置按 `release` 检查），默认关闭注册，浏览器入口须提供 HTTPS；不要在公网直接暴露示例 HTTP 监听端口。安全环境下会话 Cookie 为 `__Host-admin_session`，刷新 Cookie 为 `__Secure-admin_refresh`，刷新 Cookie 只发送到 `/api/v1/auth/refresh`。

## 目录

| 目录 | 职责 |
| --- | --- |
| `cmd/admin/` | 加载配置并运行服务 |
| `framework/` | 生命周期、HTTP 传输、路由、公共中间件和安全协议 |
| `internal/config/`、`internal/bootstrap/` | 配置校验与应用装配 |
| `internal/auth/` | 认证用例、内存存储和路由 |
| `protobuf/proto/`、`protobuf/pb/` | Protobuf 源契约与机器生成产物 |
| `assets/`、`tools/pbtool/` | 配置模板、验证脚本以及响应适配生成器 |
