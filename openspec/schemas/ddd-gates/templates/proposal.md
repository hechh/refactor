# Proposal

## Why

<!-- Explain the motivation for this change. What problem does this solve? Why now? -->

## What Changes

<!-- Describe what will change. Be specific about new capabilities, modifications, or removals. -->

## Capabilities

### New Capabilities
<!-- Capabilities being introduced. Name each capability for a cohesive system
     behavior that can own related requirements as the system evolves. Do not name
     implementation tasks or proposal sections. Avoid broad catch-all names. Use
     kebab-case for path segments you introduce (e.g., user-auth or identity/user-auth)
     that follow the project's existing spec organization. Each creates
     specs/<capability-path>/spec.md. -->
- `<capability-path>`: <brief description of what this capability covers>

### Modified Capabilities
<!-- Existing capabilities whose REQUIREMENTS are changing (not just implementation).
     Only list here if spec-level behavior changes. Each needs a delta spec file.
     Use the exact existing path under openspec/specs/. Leave empty if no requirement
     changes. A change with no capabilities at all (pure refactor, tooling, docs)
     must set `skip_specs: true` in its .openspec.yaml - openspec validate rejects
     a zero-delta change without that marker. Do not invent a requirement just to
     satisfy validation. -->
- `<existing-capability-path>`: <what requirement is changing>

## Impact

<!-- Affected code, APIs, dependencies, systems -->

## 边界与契约影响声明

<!-- 触及规则归属、职责边界、依赖方向或一致性语义时逐条回答；不涉及时写「不涉及」并说明依据。
     公开 API 未变不构成豁免；影响边界、权限、一致性或对外契约的歧义未确认前，不得把改动定为可执行。 -->

1. **裁决点：** <规则由谁裁决；改动后权威位置是否仍唯一；入站层、调用方或其他入口有无重复判断>
2. **职责与依赖：** <公开 API、路由、签名或 DTO 未变时，内部职责归属或源码依赖方向是否变化；跨上下文是否只走公开契约>
3. **一致性与副作用：** <事务边界、并发控制（锁/唯一约束/CAS）、幂等或事件发布时机是否变化>
4. **歧义与假设：** <已知事实 / 假设 / 须先确认的歧义>

