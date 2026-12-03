

openspec的schema中定义了模板，其中tasks.md的Task N明确标注了规范、边界、执行约束和上下文与交接。项目的 AGENTS.md 文件也明确定义了各个规范的触发调整。我的工作流是使用openspec锁定行为契约，使用superpowers执行契约，即使用openspec:explore + openspec:propose锁定契约，使用 superpowers:executing-plans 执行契约。superpowers必须以openspec生成的契约作为唯一执行标准，绝对禁止superpowers单独生成自己的契约。

疑问1：AI Agent执行工工作流时，会默认加载AGENTS.md到上下文中，但是 @openspec/schemas/ddd-gates/ 中的模板也定义了规范、边界、执行约束和上下文交接，两者是否冲突？有必要同时存在吗？
答案：正常案例里没有冲突，且两者传递信息的方式不同。在同一个副本只移走 AGENTS.md，两次 openspec instructions tasks --change coupon-cli-negative --json 的输出 SHA-256 完全相同。再用真实的 task-start 提取简报：Task 块内四项正文都被带入，放在首个 Task 前的对照约束没有被带入，缺失的正文也不会被补齐。所以建议两者都留，但不复制同一份规则正文：项目规则写触发条件，Task 写本次适用条目和可验证的约束。

疑问2：使用openspec工具生成契约时，AGENTS.md中的规范是否会触发？例如DDD是否会遵守。
答案：会，本次实跑触发了；触发者是运行 OpenSpec 技能的 Agent，不是 CLI 替你强制执行。 有 AGENTS.md 的新会话，轨迹先记录项目指令注入，随后 Agent 在写提案前主动读取 DDD 规范，并在提案里回答四问，明确预览和核销共享一处裁决。移走 AGENTS.md 的对照组仍生成了四问，也主动读了规范；该组仍然有 Schema、OpenSpec 项目上下文和交接提示。因此，只看提案里有没有四问，不能判断是哪一层让它出现的。

疑问3：openspec契约作为唯一标准，在使用superpowers的brainstorming和writing-plans将openspec生成的tasks.md进行细化时，AGENTS.md中的规范是否生效？
答案：生效。本次两个技能都实际调用了，而且只细化了原 tasks.md。 会话重新核对项目触发条件和提案四问，复用已读的 DDD、测试与验收规范，把步骤细化成命名用例、RED、最小实现、GREEN 和证据回填。提案、设计、增量规格与变更元数据的哈希均未变，没有创建独立的 Superpowers 设计或计划。这个结果验证的是明确限定“只原位细化”时能做到，不是技能默认就不会另建文档。

疑问4：使用superpowers的executing-plans执行openspec契约时，AGENTS.md 中的规范是否生效？tasks.md中的规范、边界、执行约束和上下文交接 是否生效？到底是AGENTS.md中的规范产生的效果 还是 tasks.md中的规范起的效果？
答案：

你帮我设计详细案例验证上述全部问题，然后给我明确的结论。禁止参考任何文档说明得出结论，必须是你亲自跑案例得来的结果才行。

