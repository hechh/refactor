# 技术设计

## 背景与约束

实测表明：`openspec validate` 只校验 spec 结构与 delta 存在性，不校验 proposal/design/tasks 的模板内容；规则正文在 AGENTS.md、schema 指令与模板里重复出现并已漂移；归档阶段没有任何规范输入。当前没有 CI，也没有提交钩子。

## 目标与非目标

**目标：**

- 让规则只有一个权威来源（`.agents/rules/`），schema 与模板只引用不复制。
- 用 `tools/rulescheck` 把可机械判定的规则子集变成确定性检查，违规以非零退出码表示。
- 让归档阶段也能读到规范约束（通过 `openspec/config.yaml` 的注入点）。
- 修正存量白盒测试文件缺少原因注释的问题，使检查器在仓库上为零违规。

**非目标：**

- 不建立 CI 或 git 钩子；检查器由流程在验收前调用。
- 不修复 `examples/logx` 的 Windows 文件锁运行期失败（与本变更无关，另立变更）。
- 不修改任何示例的业务规则，不合并 coupon/reservation 分支。
- 检查器不判断「唯一裁决」「简洁」「事务边界」等需要判断的规则。

## 设计决策

- **注入点优先：** `openspec/config.yaml` 的 `context` 会进入 `instructions`（apply/archive 作为必读输入），`operations.apply/archive.guidance` 作为附加建议进入对应指令。规则约束与归档前置条件写在这里，而不是继续堆在 `schema.yaml`。
- **schema 去重：** 删除 task instruction、apply instruction 与模板中重复的规则正文（「每条业务规则只保留一处权威实现」「默认进程内测试」等），改为指向 `.agents/rules/` 的具体条目；保留结构契约（`### Task`、四段正文、契约清单列、验收报告位置、复选框）。
- **会话边界：** 把「当前上下文已读」改为「本会话已读」；复用只在同一会话成立，跨会话或压缩后必须重读。
- **任务可执行化：** 复选框统一写成「动作；命令 `…`；预期 `…`」，让 `executing-plans` 的每一步都有可比对结果。
- **检查器结构：** `tools/rulescheck/` 为库包（导出 `Analyze`/`Violation`），`tools/rulescheck/cmd/rulescheck` 为入口；测试放在 `tools/rulescheck/test/`（外部测试包）。只依赖标准库，只读扫描。
- **检查项（可机械判定子集）：**
  - R1 测试落位：`_test.go` 位于 `{模块}/test/` 视为合规；同目录外部测试包（`package x_test`）视为沿用既有布局；白盒测试（`package x`）必须在 `package` 前有说明原因的中文注释（含「白盒」或「未导出」）。
  - R2 依赖方向：目录名为 `domain` 的包，其 import 不得是第三方模块，也不得包含 `application`/`infrastructure`/`presentation` 路径段。
  - R3 tasks 结构：`openspec/changes/*/tasks.md`（排除 `archive/`）必须含 `### Task` 块，每块含四段正文，且含 `## 契约验证清单`（至少一行数据）与 `## 验收证据报告`。
- **存量清理：** 7 个白盒测试文件补注释，不改包声明（它们确实访问未导出符号）。
- **报告格式：** `path:line: [R1] message`，按路径排序；违规时退出码 1，无违规退出码 0。

## 风险与权衡

- 检查器只覆盖约定，不读配置；目录约定变化时需要改代码 → 示例范围内接受，避免引入配置面。
- 同目录外部测试包被放行，可能掩盖「新测试未集中」的问题 → 规则本身允许沿用既有布局，接受。
- 检查器不替代评审：判断型规则仍由终审负责 → 在 apply/archive 指令中明确说明，避免把检查器当成全部合规证据。
- 模板去重是文本修改，若删多会丢失可执行信息 → 以 `openspec instructions` 输出和 `validate` 为验收手段，逐段核对。
