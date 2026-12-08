# 变更提案（Proposal）

## Why & What
- **变更背景与目标**：引用 `01-requirements-baseline.md` 核心目标。
- **交付范围（`R-xx`）**：
  - `R-01`: 
- **非目标（Out of Scope）**：
  - `R-02`: 

## Impact & Risks
- **业务与技术风险（`K-xx`）**：
  - `K-01`: 
- **契约与存储兼容影响**：
  - Protobuf 兼容变更（字段编号不复用，删除字段使用 `reserved`）：
  - 数据库迁移（`deployments/migrations/0000x_*.sql`）：
  - 跨模块公开契约影响（遵循《项目规范.md》禁止跨模块直连表或全局变量耦合）：
