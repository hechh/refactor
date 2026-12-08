# 技术设计（Design）

## 1. 业务时序与状态机
- 完整对齐 `01-requirements-baseline.md` 中的状态迁移规则与 `BR-xx` 裁决流程。

## 2. Protobuf、配置与存储契约（对齐《项目规范.md》）
- **接口契约（`deployments/proto/` -> `common/pb/`）**：
- **存储数据结构与迁移（`deployments/migrations/` & `internal/<module>/infrastructure/`）**：
- **配置结构（`deployments/<env>/config.yaml` & `internal/config`）**：

## 3. 仓库目录落位与依赖方向
- 新增/修改文件清单及单向依赖核对（`cmd/` -> `internal/bootstrap/` -> `internal/<module>/` -> `common/` & `pkg/`）。

## 4. 领域架构与并发事务设计（若启用 DDD）
- 对齐 `02-ddd-architecture.md` 的领域模型、双向映射器与事务/并发锁策略。
