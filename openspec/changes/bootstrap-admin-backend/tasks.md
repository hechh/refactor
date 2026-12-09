# 可执行任务清单：管理后台接入底座

> 评审通过且收到独立的实施请求后，再按任务顺序执行。本文不记录已实施或已验收的结论。

**目标**：让两个互不耦合的模块共享默认安全链，按契约提供飞书登录、受保护访问、刷新和退出；不交付演示业务。

**架构与技术栈**：Go、Gin、HTTP + ProtoJSON、MySQL/InnoDB。框架执行路由与安全链，认证领域裁决状态，应用层确认事务，组合根注入依赖；Redis 不参与认证。

**规划依据**：[需求与契约基线](01-requirements-baseline.md)、[领域架构基线](02-ddd-architecture.md)、[详细设计](design.md)。业务结果或字段有疑义时回到基线，不用实现反推预期。

## 执行与证据约束

- **实施前读规（适用于下方每项任务）**：主执行者和每个实施、修复或补测子 Agent 在实际实施的仓库根目录（若使用 worktree 则为该 worktree 根），先独立读取 `AGENTS.md`、`.agents/rules/代码规范.md`、`.agents/rules/项目规范.md`、`.agents/rules/测试规范.md` 正文；本变更已启用 DDD，命中领域约束时加读 `.agents/rules/领域驱动设计规范.md`。第一次写入前（含先写测试或运行生成命令），先报告已读路径、本任务的文件落位、依赖边界、适用的代码约束和必测断言。直接交给 `executing-plans`、另写计划或派发子 Agent 时，必须把这一步、实际工作目录、完整任务和相关契约一并交接；审查者也先读取适用规范。不能以他人已读替代本人阅读。
- 按仓库的项目、代码、测试及已启用的 DDD 规范执行。框架不引用 `internal/` 或 `common/pb/`；领域不引用网络、协议生成物或存储驱动；认证表只由认证适配器访问。现有 `pkg/` 连接池、错误库和 SQLite 测试不改。所需 Gin、Protobuf 等依赖若尚未声明，实施前先明确根模块清单更新范围，不擅自更改现有依赖版本、不建第二个模块。
- 有行为的任务先写命名的表驱动测试，运行指定选择器确认因目标断言失败而非编译错误，再实现最小行为并用同一选择器验证通过；契约或构建配置任务用对应生成/解析检查。拒绝分支同时证明未执行禁止的业务读写、签发、终止、发布或飞书请求。下列路径均相对仓库根，命令为实施时的预定检查，不是实测记录。
- 每个任务块分别回填「行为」和「规范」证据定位。规范证据覆盖手写与生成物、未改存量、机械检查及非实现者语义复核；缺少适用证据不得勾选。并发用屏障控制交错，受影响包先单次定位，通过后再以 `-race`、`-count=10` 定向复测。
- 同一候选先收齐复核问题，再按依赖批量修复。调试只跑受影响检查；全量验收与独立规范复核只在批次收敛后执行，不逐问题触发或重复生成验收报告。
- 复核重点：回跳 `null` 与双字符串（4.3）；硬截止与缺失刷新值的优先级（2.2、4.3）；第 29 分钟业务已成功但记账不明（3.2）；轮换提交不明不重做（3.3）；确认重放但无法确认下线时仍实际送达告警（3.3、4.3）。

## Phase 1: Protobuf、配置与迁移契约

- [ ] **1.1 定义并生成传输与独立存储契约**（`BR-01`、`BR-02`、`BR-08`、`BR-10`、`BR-11` / `AC-01`、`AC-02`、`AC-08`、`AC-10`、`AC-11`）。目标：`deployments/proto/auth.proto`、`deployments/proto/auth_storage.proto`、`scripts/generate_proto.ps1`、`common/pb/auth.pb.go`、`common/pb/auth_storage.pb.go`、`common/pb/auth_contract_test.go`。
  - 按[数据结构](design.md#2-protobuf配置与存储契约)生成 Req/Rsp、唯一 `ErrorCode`、存储消息及告警消息；两份 Proto 使用不同协议包、同一个 Go 生成包。实现启动前核对根依赖清单边界，脚本从根运行且固定工具版本。检查 `TestAuthContract` 的 descriptor 字段编号、枚举数值、可空字段、`snake_case`、数值错误码、十进制 `uint64`、空消息及生成结果可重现。执行 `pwsh -File scripts/generate_proto.ps1` 两次并比较内容，随后 `go test ./common/pb -run '^TestAuthContract$'`。
  - 行为证据：待执行。规范证据：待复核。
- [ ] **1.2 确立启动配置与五表迁移入口**（依赖 1.1；`BR-02`、`BR-05`、`BR-09`、`BR-10`、`BR-11`、`BR-12` / `AC-02`、`AC-05`、`AC-09`、`AC-10`、`AC-11`、`AC-12`）。目标：`internal/config/config.go`、`internal/config/config_test.go`、`deployments/local/config.example.yaml`、`deployments/develop/config.example.yaml`、`deployments/release/config.example.yaml`、`deployments/migrations/00001_create_auth_tables.sql`、`scripts/migrate.ps1`。
  - `TestLoadAuthConfig` 断言缺项、密钥/DSN 未注入、非 HTTPS、非同源或超长回跳拒启，合法分组可装配；无生产秘密、Redis 配置或时限开关。迁移编号实施前核对，按基线五表核对主键、唯一约束、列类型、空值及索引；不建额外表，不启动时自动迁移。执行 `go test ./internal/config -run '^TestLoadAuthConfig$'`；静态核对列映射。真实迁移只在用户授权的隔离 MySQL 上用 `scripts/migrate.ps1` 验证，不在计划阶段连接。
  - 行为证据：待执行。规范证据：待复核。

## Phase 2: 核心领域

- [ ] **2.1 封装登录尝试与授权代次**（依赖 1.1 的契约，不从领域导入生成物；`BR-02`、`BR-05` / `AC-02`、`AC-05`）。目标：`internal/auth/domain/login.go`、`internal/auth/domain/grant.go`、`internal/auth/domain/login_test.go`、`internal/auth/domain/grant_test.go`。
  - `TestLoginPolicy`、`TestGrantPolicy` 固定输入为受控时点、绑定摘要、回跳字段事实和授权事实。断言满 10 分钟、已消费、状态或 Cookie 错绑无兑换资格；一项未设置与双字符串不混淆，合法拒绝不兑换；当前拒授与恢复后代次不符分别拒绝。领域返回决定，不执行 I/O。执行 `go test ./internal/auth/domain -run '^(TestLoginPolicy|TestGrantPolicy)$'`。
  - 行为证据：待执行。规范证据：待复核。
- [ ] **2.2 封装会话、刷新证据、期限与审计事实**（依赖 2.1；`BR-03`、`BR-04`、`BR-06`、`BR-07`、`BR-08`、`BR-09`、`BR-10`、`BR-11` / 对应 `AC-03`、`AC-04`、`AC-06`、`AC-07`、`AC-08`、`AC-09`、`AC-10`、`AC-11`）。目标：`internal/auth/domain/access.go`、`internal/auth/domain/access_token.go`、`internal/auth/domain/session.go`、`internal/auth/domain/lifetime.go`、`internal/auth/domain/refresh.go`、`internal/auth/domain/rotation.go`、`internal/auth/domain/audit.go`、`internal/auth/domain/session_policy_test.go`。
  - `TestSessionPolicy` 覆盖访问凭证用途、绑定与 8 小时等号边界，退出后终态不可恢复，活动单调与 30 分钟等号边界，固定 8 天及额外 24 小时只保留证据。`TestRefreshPolicy` 断言同会话到期证据 `1403` 优先于 `1203`，无法验证归属时会话已过期优先于令牌缺失/无效，未到期且确认轮换才可判重放；不修改其他会话。`TestAuditFacts` 只收脱敏且可追溯事实，普通业务成功不逐条记审计。执行 `go test ./internal/auth/domain -run '^(TestSessionPolicy|TestRefreshPolicy|TestAuditFacts)$'`。
  - 行为证据：待执行。规范证据：待复核。

## Phase 3: 应用用例与事务编排

- [ ] **3.1 编排登录尝试与签发结果**（依赖 2.1、2.2；`BR-02`、`BR-05`、`BR-11`、`BR-12` / `AC-02`、`AC-05`、`AC-11`、`AC-12`）。目标：`internal/auth/application/ports.go`、`internal/auth/application/service.go`、`internal/auth/application/login.go`、`internal/auth/application/outcome.go`、`internal/auth/application/login_test.go`。
  - 以应用端口接收权威工作单元、身份核验、凭证、时钟与告警依赖；生产实现不被应用包导入。`TestLoginWorkflow` 断言并发仅一次消费，飞书调用发生在消费事务结束后；当前 grant 复读，可信签发与成功审计同提交。仅审计失败且确认未提交时为 `1501`；结果不明为 `1502` 且不发、不重复兑换。执行 `go test ./internal/auth/application -run '^TestLoginWorkflow$'`。
  - 行为证据：待执行。规范证据：待复核。
- [ ] **3.2 编排访问、活动和退出**（依赖 3.1；`BR-03`、`BR-04`、`BR-05`、`BR-06`、`BR-07`、`BR-11`、`BR-12` / `AC-03`、`AC-04`、`AC-05`、`AC-06`、`AC-07`、`AC-11`、`AC-12`）。目标：`internal/auth/application/access.go`、`internal/auth/application/access_test.go`。
  - `TestAccessWorkflow` 断言撤权后首个新请求及旧代次不放行、访问事务结束再运行业务。`TestActivityOutcome` 覆盖业务已成功且记账未写、结果未知后权威可读及后续不可读：原响应保留，业务不重做，不承诺延长；迟到不复活。`TestLogoutOutcome` 仅结束本会话，不将单纯审计失败回滚保护动作，结果未知不清 Cookie。执行 `go test ./internal/auth/application -run '^(TestAccessWorkflow|TestActivityOutcome|TestLogoutOutcome)$'`。
  - 行为证据：待执行。规范证据：待复核。
- [ ] **3.3 编排原子轮换、重放终止和独立告警**（依赖 3.1、3.2；`BR-08`、`BR-09`、`BR-10`、`BR-11`、`BR-12` / `AC-08`、`AC-09`、`AC-10`、`AC-11`、`AC-12`）。目标：`internal/auth/application/refresh.go`、`internal/auth/application/refresh_test.go`。
  - `TestRefreshWorkflow` 断言成功事务共同写入旧证据、新证据、当前摘要和成功审计，两个并发请求至多一次成功；审计回滚后旧凭证可再用；未知提交不重新写入、不发凭证，响应丢失重提按历史事实。`TestReplayOutcome` 覆盖可信终止（`1404`、清涉事 Cookie）、确定写入失败及提交未知（`1502`、无清 Cookie，无下线成功声称）、仅审计失败、读失败不可核验。前三类已确认重放用独立接收替身核对实际收到纯事实告警；不可核验不得报告重放。禁止等待告警送达来决定 HTTP 结果。执行 `go test ./internal/auth/application -run '^(TestRefreshWorkflow|TestReplayOutcome)$'`，通过后用 `-race -count=10` 重跑同一选择器。
  - 行为证据：待执行。规范证据：待复核。

## Phase 4: 基础设施、HTTP 与装配

- [ ] **4.1 实现权威 MySQL 适配与双向重建**（依赖 1.2、3.1 至 3.3；`BR-02`、`BR-04`、`BR-05`、`BR-06`、`BR-09`、`BR-10`、`BR-11`、`BR-12` / `AC-02`、`AC-04`、`AC-05`、`AC-06`、`AC-09`、`AC-10`、`AC-11`、`AC-12`）。目标：`internal/auth/infrastructure/mysql/store.go`、`internal/auth/infrastructure/mysql/mapping.go`、`internal/auth/infrastructure/mysql/store_test.go`、`internal/auth/infrastructure/mysql/mapping_test.go`。
  - `TestStorageMapping` 核对字节比较、`NULL` 与零、UUID、代次、聚合时间与证据重建；损坏记录不能伪装成合法缺失。`TestTransactionBoundaries` 核对所有事务操作注入同一执行器，grant → 会话 → 涉事证据 → 审计的次序、短事务和锁后取时，状态未找到、故障与提交未知分开。执行 `go test ./internal/auth/infrastructure/mysql -run '^(TestStorageMapping|TestTransactionBoundaries)$'`；替身结果不证明真实 InnoDB 锁、提交或切换。
  - 行为证据：待执行。规范证据：待复核。
- [ ] **4.2 实现通用注册、公共安全链及认证外部适配**（依赖 1.1、3.1 至 3.3；`BR-01`、`BR-02`、`BR-03`、`BR-07`、`BR-11`、`BR-12` / `AC-01`、`AC-02`、`AC-03`、`AC-07`、`AC-11`、`AC-12`）。目标：`framework/handler/routes.go`、`framework/handler/protojson.go`、`framework/handler/security.go`、`framework/handler/routes_test.go`、`internal/auth/infrastructure/feishu.go`、`internal/auth/infrastructure/credentials.go`、`internal/auth/infrastructure/alerts.go`、`internal/auth/infrastructure/adapters_test.go`。
  - 两个最小假模块使用实际 Gin 注册；`TestModuleRoutes` 验证逐路由显式公开、格式错误先裁决、公共链先于专属链、模块隔离以及拒绝不进业务；通用框架不接触项目错误枚举。`TestAuthAdapters` 用进程内依赖验证飞书身份与后台凭证分离，可信 JWT 使用秒且响应按毫秒映射，告警只交付脱敏负载且不依赖审计。执行 `go test ./framework/handler -run '^TestModuleRoutes$'`、`go test ./internal/auth/infrastructure -run '^TestAuthAdapters$'`。
  - 行为证据：待执行。规范证据：待复核。
- [ ] **4.3 装配四个认证接口并完成进程内端到端验证**（依赖 4.1、4.2；`BR-01` 至 `BR-12` / `AC-01` 至 `AC-12`）。目标：`internal/auth/routes.go`、`internal/auth/handlers.go`、`internal/auth/test/http_test.go`、`internal/bootstrap/server.go`、`cmd/platform-gm/main.go`、`README.md`。
  - `TestAuthHTTP` 按 `AC-01` 至 `AC-12` 分子测试，保留真实 Gin 与认证编排，仅替换外部依赖。断言状态码、数字枚举、涉事 Cookie 属性/处置、权威结果与禁止副作用。最低回归：双字符串 `1101` 且无飞书兑换；一字符串一 `null` 按单成员（两种方向），两 `null` 或 `state: null` 为 `1101`；刷新 `null` 在有效会话 `1401`、空闲/硬过期 `1203`，数字/对象 `1001`；可核验自然到期 `1403`；重放事实已确认但终止失败或未知 `1502` 且不清 Cookie，测试接收方仍收到重放告警。刷新专用校验只用于固定入口，退出复用访问规则但不记活动。执行 `go test ./internal/auth/test -run '^TestAuthHTTP$'`。
  - 批次通过局部检查后再执行 `go test -race ./...`；对命中并发子测试的包按实际选择器执行 `-race -count=10`，留适用的并发/序列化基准数据。核对用例确实命中、全部 BR/AC 有断言与独立规范复核；真实飞书、生产告警、目标数据库及故障切换在授权的部署验证范围内另验。不存在或未运行的证据不得勾选。
  - 行为证据：待执行。规范证据：待复核。

## 验证
验证：见 acceptance.md
