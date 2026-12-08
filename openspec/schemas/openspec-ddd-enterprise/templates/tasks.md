# 可执行任务清单（Tasks）

> **Superpowers 批量收敛修复铁律**：编码与调试期间发现多个问题必须集中收集、按依赖拓扑顺序一次性修改收敛；严禁每改一个问题就触发一次正式验收或重复生成《验收证据报告》。

## Phase 1: Protobuf、配置与迁移契约
- [ ] 更新 `deployments/proto/*.proto` 并运行 `scripts/` 生成 `common/pb/*.pb.go`（关联：`BR-01`、`AC-01`）
- [ ] 新增数据库迁移脚本 `deployments/migrations/0000x_*.sql` 并更新 `deployments/<env>/config.example.yaml` 与 `internal/config`

## Phase 2: 核心领域 / 业务逻辑实现
- [ ] 实现核心业务规则与领域不变量校验（关联：`BR-01..BR-nn`）
- [ ] 编写表驱动单元测试（子测试命名 `[BR-xx/AC-xx] 场景中文描述`，覆盖正常/边界/拒绝及副作用清零）

## Phase 3: 存储适配、应用编排与接口装配
- [ ] 实现 MySQL / Redis 存储访问与 `Domain <-> Storage` 映射器（关联：`AC-01..AC-nn`）
- [ ] 实现 HTTP / RPC Handler 协议适配、错误码映射及 `internal/bootstrap` 依赖注入装配

## 验证
验证：见 acceptance.md
