# 任务清单

## 1. 预检用例

### Task 1: 实现只读取消预检

**规范：** 项目根相对路径：`.agents/rules/测试规范.md` §1–§7（契约基准、先写失败用例、拒绝断言、表驱动、命名与落位）；`.agents/rules/代码规范.md` §2–§8（命名、注释、错误包装、函数设计）；`.agents/rules/Go项目规范.md` §3.5（应用层职责与依赖方向）。同会话已读且未变的可复用；跨会话、上下文压缩或规则更新后重读适用规范。
**边界：** 裁决点仍在 `CancellationPolicy`，预检只编排不复制判断；应用层依赖领域端口，不依赖基础设施；无写库、无事件、无状态变化。假设订单的客户号可用于加载客户。
**执行约束：** 只在 `examples/order/application/` 新增用例文件、在 `examples/order/test/` 新增或调整测试；不改 `domain` 与 `CancelOrder`；不新增依赖与错误码。
**上下文与交接：** 在 `examples/order` 模块根执行；变更目录 `openspec/changes/add-cancel-preflight/`。参考提案、设计与规格；在原任务单回填实测。

- [x] 1.1 写失败测试 `TestPreviewCancellationPendingOrderIsAllowed`：待发货订单预检可取消，且不写库、不改状态；首次运行因类型未定义失败（RED）。
- [x] 1.2 实现 `PreviewCancellation`：非法订单号、订单不存在、客户不存在、政策拒绝分别包装既有哨兵；补齐拒绝用例 `TestPreviewCancellationRejectsShippedStandardCustomer` 后先失败（返回 nil），加入政策调用后通过（GREEN）。
- [x] 1.3 执行 `go test -race ./...`，全部通过。

## 2. 验收核对

### Task 2: 核对验收证据

**规范：** 项目根相对路径：`.agents/rules/验收规范.md` §1–§7；判断测试证据时列出 `.agents/rules/测试规范.md` §2.3、§3、§6；核对断言时补列 §5.3。
**边界：** 只核对已有证据，不代做前序测试或重新裁决契约；适用的提案四问结论见提案「边界与契约影响声明」。
**执行约束：** 按验收规范核对 `## 验证` 指向的证据；缺证据退回对应任务，整体不是「通过」不勾选。
**上下文与交接：** 在项目根执行；变更内链接按 `openspec/changes/add-cancel-preflight/` 解析。参考提案、设计、规格、验证证据与前序结果。

- [x] 2.1 核对 `## 验证` 指向的证据与整体结论；整体结论为「通过」。

## 验证

- 验证：见 `examples/order/test/add-cancel-preflight.acceptance.md`（8 项全部通过，整体结论「通过」；执行环境、命令与证据强度见该文件）。

## 工作流之外：补测与验收

- 实现完成后手动执行 `unit-testing` 技能：读取本变更的 proposal、design、specs、tasks 与代码，按测试规范补齐 6 个场景用例（空白订单号、订单/客户不存在、已取消订单、金额上限边界、币种不一致），并产出 `examples/order/test/add-cancel-preflight.acceptance.md`（与测试文件同目录）。
- `runaccept` 执行 8 行验收项：全部通过，退出码 0；整体结论「通过」。
- 该环节可重复执行，不修改本变更的任何产物。
