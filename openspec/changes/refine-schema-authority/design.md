# 技术设计

## 背景与约束

schema 是制品契约，config 是项目约束；两者都会进入 `openspec instructions` 的输出。本次实测发现同一检查器命令在 apply 路径出现两次，且 tasks 指令的示例块与模板重复。

## 设计决策

- **职责划分：** schema 只保留结构、字段与通用流程；项目专属命令（检查器、Git Bash 路径等）只放 `config.yaml` 与 `AGENTS.md`。
- **示例归属：** 任务结构示例只保留在 `templates/tasks.md`；instruction 中以一行指向模板，避免两处维护。
- **保留项：** tasks 指令中「验收任务必须运行项目检查器」的语义保留，但命令改为指向 `config.yaml` 的约定，不写死可执行命令。

## 风险与权衡

- 删除 instruction 示例后，若某个客户端不返回 template，规划者会少一份示例 → 已实测 CLI 同时返回 template，接受该风险。
- config 与 AGENTS.md 仍各有一处检查器命令：前者服务 `instructions`，后者服务会话入口，两者消费方不同，不再合并。
