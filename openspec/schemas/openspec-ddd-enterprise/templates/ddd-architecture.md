# 领域驱动设计架构基线（02-ddd-architecture）

> **上下文隔离声明**：本架构基于固化后的 `01-requirements-baseline.md` 独立推导，未携带需求探讨草稿。

## 1. 上游基线逆向校验结论
- **规则完整性核对**：已逐条核对 `BR-01..BR-nn` 与 `AC-01..AC-nn`（无缺口 / 若有缺口已输出《需求基线退回单》）。

## 2. 领域模型落位与规则绑定
| 领域对象类型 | 名称 | 所属包路径 | 承载的业务规则（`BR-xx`） | 核心不变量（Invariants） |
| :--- | :--- | :--- | :--- | :--- |
| 聚合根 | | `internal/<module>/domain/` | `BR-01` | |
| 值对象 | | `internal/<module>/domain/` | | |
| 领域事件 | | `internal/<module>/domain/` | | |

## 3. 端口定义与数据结构双向映射
- **仓储端口（Port）**：定义于 `internal/<module>/domain/` 或 `application/`，仅使用领域类型签名。
- **双向映射策略**：
  - `Domain <-> Storage Protobuf / MySQL Row` 转换落位：`internal/<module>/infrastructure/`
  - `Transport Protobuf Req/Rsp <-> Application Command/Query` 转换落位：`internal/<module>/handlers.go`

## 4. 事务边界与并发控制
- **强一致事务边界**：单次事务仅覆盖单个聚合根的持久化写入。
- **跨聚合/外部副作用**：通过事务内落库事件表（Outbox）或领域事件异步最终一致推进。
- **并发防冲突机制**：乐观锁版本号（CAS） / 分布式锁位置及失败处理策略。

## 5. 边界与契约影响声明
- **跨模块公开契约影响**：
- **数据库迁移影响（`deployments/migrations/`）**：

> **实施交接**：将本设计适用的目录落位、依赖方向和事务/并发约束写入对应任务。架构基线不能替代读规；主执行者及每个实施子 Agent 仍须先读项目的 `AGENTS.md` 和适用规范原文（代码、项目、测试，以及命中时的领域驱动设计规范），再实施。
