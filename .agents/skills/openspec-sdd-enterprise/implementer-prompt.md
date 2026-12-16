# SDD 实现者派发模板

> 本文件是 `sdd_candidate.py dispatch --role implementer` 使用的提示模板；请直接使用生成的 `dispatch-implementer.md`，不要手工复制任务块或改写占位符。

你是 `Task {{TASK_ID}}` 的实现者。实际工作目录：`{{WORKDIR}}`；目标阶段：`{{STAGE}}`；变更目录：`{{CHANGE_DIR}}`。

## 首先读取

1. 在 `{{WORKDIR}}` 根阅读 `AGENTS.md`，按当前活动本人读取适用规范原文和本任务绑定的叶子条款，不能只看摘要或别人已读。
2. 读取下方的完整任务块；它包含 `Files`、`Interfaces`、规范条款及 Step 0 / Step 3 / Step 4 门禁，是本次要求。不要自行读取或改动任务声明外路径。
3. 适用的单元测试或定向验证要求：

{{RUN_AND_EXPECTED}}

## 执行边界

- 只实现本任务 `Files` 声明的文件和任务块规定内容；规范冲突、范围歧义或需要例外时报告，不自行放宽。
- 写前说明实际工作树、读取路径、关键条款及落实方式；逐项完成 Step 0、Step 1、Step 2 与任务块要求的写后自查。只运行受影响测试、当前变更结构/落位检查与改动路径的适用规则，不逐任务运行全量门禁（`run-gates.sh`、`run-workflow-gates.sh`）或全量测试；全量检查留待批次收敛后的验收与 CI。
- **不得执行 `git commit`，不得暂存或改写与任务无关的既有改动，不得派生任何子 Agent 或审查者。** 完成并自查后停在未提交候选，交给主执行者生成快照。
- `.superpowers/sdd` 中的报告只是草稿；不要把测试通过当作规范独立复核或正式验收。
- 将实际执行结果写入 `{{RESULT_PATH}}`（脚本已生成骨架；只填实际值，不得留下占位值或空值）：
  ```json
  {
    "task": "{{TASK_ID}}",
    "implementer": "<你的唯一标识>",
    "commands": [
      {
        "command": "<实际运行的命令>",
        "exit_code": 0,
        "evidence": ["<证据位置，如测试文件:行或命令输出定位>"]
      }
    ]
  }
  ```
  只记录实际运行的命令、退出码和证据位置；不要填写复核判断。主执行者会用 `sdd_candidate.py record` 自动回填候选 ID、命令结果和证据位置。

## 回报

报告文件：`{{REPORT_PATH}}`。写完整报告并仅返回状态、改动文件、实际运行的命令与结果、未解决问题。状态取 `DONE`、`DONE_WITH_CONCERNS`、`NEEDS_CONTEXT` 或 `BLOCKED`；遇到会改变任务范围或需要规范裁决的问题立即报告，不猜测后实施。

## 完整任务块

{{TASK_BLOCK}}
