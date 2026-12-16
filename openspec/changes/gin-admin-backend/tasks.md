# Gin 管理后台任务清单

<!-- plan-format: v3 -->
<!-- sdd-candidate-format: tree -->

> 需求与验收场景见 [需求基线](01-requirements-baseline.md)，实现边界和文件落位见 [技术设计](design.md)。本清单只规划实施；须由用户明确启动 `/opsx:apply` 后才执行。
> 阶段顺序用于排依赖，不是整阶段冻结门。下游只等待实际消费的接口或已确认分支；命中 `Q-08`～`Q-13` 时按任务的前置条件处理，不默认补写外部行为。若一个未决分支导致同一任务无法完整提交，先独立复核调整任务边界；不得以不完整候选或未验证分支勾选完成。
> 用 `/subagent-driven-development` 执行时先加载本仓库 OpenSpec SDD 适配；主执行者固定每个候选的实际基线，按依赖顺序提交。共享 `go.mod` / `go.sum` 的任务禁止并发写；任何重基或内容变化使旧候选结果失效。实施证据回填本清单，`.superpowers/sdd/` 仅放 Git 忽略的过程草稿。

## Review Focus

- `K-01`、`EV-01`：两套飞书应用是否同租户同开发主体且允许读取可裁决字段；不以 `open_id`、BFF 自报、单次成功查询或合成样例证明任职归属（1.4、2.2、3.4、3.7）。
- `K-02`、`EV-02`：真实代理若改变请求视图，或写已提交但回复丢失，BFF 不得将不可信结果误当成 `TOKEN_EXPIRED`；真实入口的隔离、证书轮换与停机须另证（2.4、3.1、3.3、3.6、3.7）。
- `K-03`、`EV-03`：通讯录局部限流、旧通知及部署排队会消耗撤权预算；逾期只按基线拒绝，不伪造离职或跳过未完成复核（1.2、2.2、2.5、3.4）。
- `K-04`、`Q-13`：替身不能证明真实 MySQL 锁序、回滚和审计留存；核对主写端当前读、绑定版本推进、快照脱敏及结果未知不重放（1.3、2.1、2.7、2.8）。
- `K-05`、`EV-03`：Redis 已重连但写端或部分实例代次不明确、旧实例重新入网时必须继续拒绝；不能用健康探针替代完整恢复证明（2.3、3.3、3.6）。

以上真实系统观测沿用基线 `EV-01`～`EV-03`，仅在另行授权且现场具备条件时执行；本清单的定向验证不承担该结论。

## Phase 1: Contracts, Config & Migration

### Task 1.1: 登记框架协议并建立可重现的生成入口

**Files:**
- Create: `framework/packet/error_code.proto`、`framework/packet/envelope.proto`、`tools/rspgen/main.go`、`scripts/gen-proto.sh`、`.gitignore`
- Modify: `go.mod`
- Generate: `go.sum`、`framework/packet/error_code.pb.go`、`framework/packet/envelope.pb.go`
- Test: `framework/packet/protocol_test.go`、`tools/rspgen/main_test.go`
- 路径来源：`design.md` §3.3 放置决议第 107、108、109、110、111、112、113、114、115、116、173 行。

**规范条款：**
- 项目规范 §1.1
- 项目规范 §1.2
- 项目规范 §1.5
- 项目规范 §3.7.14
- 项目规范 §3.7.16
- 项目规范 §3.9
- 代码规范 §3.1.5
- 代码规范 §3.1.3
- 代码规范 §3.3
- 代码规范 §8.1.5
- 测试规范 §5.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 框架错误段、跨进程失败信封和 Go 模块名；固定可复现的生成工具版本。
- Produces: `packet.ErrorCode`、框架失败信封和 `gen-proto.sh [--check] packet|protocol|model`；`rewriteResponses` 对传入的暂存 Go 文件做 AST 后处理。

**关联：** `R-02`；`BR-22`；`AC-59`、`AC-62`。

**依赖与前置条件：** 无前置业务确认。使用真实 Git Bash，不能用 Windows 的 WSL 存根；先核对 Go、protoc 和 protoc-gen-go，执行草稿须在已忽略位置。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 1.1 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 只登记框架通用码和信封（含关联标识、公开消息、UNKNOWN/INTERNAL）；不在本任务登记业务错误。维护现有模块的真实依赖与校验和，不更改工具链基线。 只在本任务为现有导入与新生成协议整理依赖；Viper 与 Gin 由首次实际引入的任务维护。
  - 落工具与文件清单：生成到临时目录，以 module 模式按目标选择；只发布通过校验的列表，任何子步骤失败保留旧产物；`--check` 只比较、不写仓库。对合格 Rsp 追加 setter 到单一生成文件，非响应及不符字段类型的结构不加方法；生成工具测试要覆盖失败不发布。 `--check` 逐目标用新的空临时目录按文件清单比较；不把 §3.2.8 的清理解释为提前删除仓库产物。
  - 忽略交付产物、实际本地配置和 SDD 草稿；不得把本地凭证或生成临时目录纳入候选。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -count=1 -run '^Test_(RewriteResponses|Protocol)_' ./tools/rspgen ./framework/packet`
  Expected: 匹配的两个测试组都运行；验证仅合格响应有适配、失败不替换、字段与错误段正确。
  Run: `bash -n scripts/gen-proto.sh && bash scripts/gen-proto.sh --check packet`
  Expected: 脚本可解析，从干净暂存目录复现框架生成物，不写其他目标。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l framework/packet/error_code.pb.go framework/packet/envelope.pb.go framework/packet/protocol_test.go tools/rspgen/main.go tools/rspgen/main_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 1.1` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- framework/packet/error_code.proto framework/packet/envelope.proto tools/rspgen/main.go scripts/gen-proto.sh .gitignore go.sum framework/packet/error_code.pb.go framework/packet/envelope.pb.go framework/packet/protocol_test.go tools/rspgen/main_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 登记框架协议并建立可重现的生成入口" -- go.mod go.sum framework/packet/error_code.proto framework/packet/envelope.proto framework/packet/error_code.pb.go framework/packet/envelope.pb.go framework/packet/protocol_test.go tools/rspgen/main.go tools/rspgen/main_test.go scripts/gen-proto.sh .gitignore openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -count=1 -run '^Test_(RewriteResponses|Protocol)_' ./tools/rspgen ./framework/packet`；退出码 0；证据位置 `修复轮 1，最终候选 tree:2d457ad3c1ae197dfbc82ed32581357845d91814；重跑通过：rspgen 8/8 子测试、packet 6/6 子测试`、`tools/rspgen/main_test.go:16 (Test_RewriteResponses_Eligibility; six subtests passed)`、`tools/rspgen/main_test.go:74 (Test_RewriteResponses_PreservesFileOnFailure; two subtests passed)`、`framework/packet/protocol_test.go:12 (Test_Protocol_ErrorCode; three subtests passed)`、`framework/packet/protocol_test.go:48 (Test_Protocol_ErrorEnvelope; three subtests passed; AC-59 protocol shape only)`。
- **行为证据**：命令 `bash -n scripts/gen-proto.sh && bash scripts/gen-proto.sh --check packet`；退出码 0；证据位置 `Git Bash 5.3.15 (/usr/bin/bash) on tree:2d457ad3c1ae197dfbc82ed32581357845d91814; scripts/gen-proto.sh unchanged since tree:1ef5670276e75274d064188a44e105cfc8a7cfb5`、`scripts/gen-proto.sh:104 (Generated files match: packet)`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `修复轮 1 on tree:2d457ad3c1ae197dfbc82ed32581357845d91814; 输出 rulecheck: 通过`、`framework/packet/protocol_test.go:11,47 与 tools/rspgen/main_test.go:15,74：四个新增导出测试函数均已有以函数名开头的简体中文标准文档注释`。
- **行为证据**：命令 `gofmt -l framework/packet/error_code.pb.go framework/packet/envelope.pb.go framework/packet/protocol_test.go tools/rspgen/main.go tools/rspgen/main_test.go`；退出码 0；证据位置 `修复轮 1 on tree:2d457ad3c1ae197dfbc82ed32581357845d91814; 输出为空（0 个文件被列出）`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `修复轮 1 on tree:2d457ad3c1ae197dfbc82ed32581357845d91814; Workflow structure check: OK（未检查 implementation anchors，不构成验收）`、`检查前后候选 ID 均为 tree:2d457ad3c1ae197dfbc82ed32581357845d91814`。
- **规范证据**：
  - 实现者：`implement-1-1-fix`
  - 复核者：`review-1-1`
  - 复核候选：`tree:2d457ad3c1ae197dfbc82ed32581357845d91814`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.1 | 通过 | `go.mod:1-3` 唯一 Go module 且 go 1.26.8 未改；`scripts/gen-proto.sh:1-2,34-45` 为 POSIX 入口并锁定 protoc 37.0-rc3/protoc-gen-go v1.36.12，真实 Git Bash `--check packet` 退出 0 |
  | 项目规范 §1.2 | 通过 | `framework/packet/error_code.proto:8-11` 仅 OK=0、UNKNOWN=-1、INTERNAL=1；`envelope.proto:8-11` 为 int32 code=1、string msg=2、string trace_id=3；`protocol_test.go:12-90` 断言字段与枚举；运行期强制及 HTTP 恢复留后续任务 |
  | 项目规范 §1.5 | 通过 | 生成物由 `scripts/gen-proto.sh` 从 proto 源生成且 `--check packet` 实测一致；`.gitignore:1-6` 忽略输出、本地配置、SDD 草稿和生成临时目录；本任务无 README/docs 需同步 |
  | 项目规范 §3.7.14 | 通过 | `error_code.proto:8-11`、`envelope.proto:8-11` 只登记框架错误段与失败信封，无业务状态、规则或持久化事实 |
  | 项目规范 §3.7.16 | 通过 | 协议只有 code/msg/trace_id，作为 BFF 跨进程解码与处理器/入口诊断契约；见 `design.md:84,97,176,203`，非内部 DTO 或持久化模型 |
  | 项目规范 §3.9 | 通过 | `tools/rspgen/` 单工具一目录；`scripts/gen-proto.sh:9,15,30` 根相对与失败退出；`go.mod`/`go.sum` 由 Go 工具维护，无运行时反向依赖 tools |
  | 代码规范 §3.1.3 | 通过 | `tools/rspgen/main.go:64,76,99,106` 说明忽略写错误理由、合格响应的判据、清理顺序；`scripts/gen-proto.sh:33,97,108` 说明版本锁、CRLF 兼容与先备份再发布 |
  | 代码规范 §3.1.5 | 通过 | `tools/rspgen/main.go:1`、`tools/rspgen/main_test.go:1`、`framework/packet/protocol_test.go:1` 文件职责注释；脚本文件名、根目录与用法约束明确 |
  | 代码规范 §3.3 | 通过 | 手写注释均为简体中文与 `// ` 格式；`framework/packet/protocol_test.go:11,47`、`tools/rspgen/main_test.go:15,74` 四个测试函数有以函数名开头的标准文档注释；proto 字段/枚举注释在同行行尾 |
  | 代码规范 §8.1.5 | 通过 | `tools/rspgen/main.go:100-127` CreateTemp 后立即 defer 关闭/清理，错误路径保留原因；`tools/rspgen/main_test.go:75-118` 断言解析失败/取消不替换原文件 |
  | 测试规范 §5.1 | 通过 | 表驱动 `t.Run(tc.name)`，子测试含 `[BR-22/AC-62]`/`[BR-22/AC-59]`，覆盖合格/非响应/错类型/缺字段、解析失败、取消、枚举与信封字段（`main_test.go:16-118`、`protocol_test.go:12-90`），无真实外部 I/O |
  | 测试规范 §5.3 | 通过 | 精确断言字段、枚举与文件不变（`main_test.go:60-65,107-114,121-158`、`protocol_test.go:35-42,79-86`）；辅助函数标 `t.Helper`，失败信息含 got/want |

- **复核结论**：`review-1-1` 独立复审通过；修复轮 1 已消除 `rulecheck` 的四个测试文档注释失败，候选标识一致。

### Task 1.2: 加载并校验分组配置

**Files:**
- Create: `internal/config/config.go`、`configs/local/config.example.yaml`、`internal/module/admin/options.go`
- Modify: `go.mod`、`go.sum`
- Test: `internal/config/config_test.go`、`internal/module/admin/options_test.go`
- 路径来源：`design.md` §3.3 放置决议第 107、108、126、127、128、129、130 行。

**规范条款：**
- 项目规范 §1.1
- 项目规范 §1.4
- 项目规范 §3.8.8
- 项目规范 §3.9
- 项目规范 §4.1
- 代码规范 §3.1.1
- 代码规范 §6.5.2
- 代码规范 §9.3
- 测试规范 §5.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 设计 §2.3 的分组和既定业务时限，以测试注入容量、超时和复核预算。
- Produces: `config.Load` / `Config.Validate` 与 `admin.ParseOptions`：装配只读归一化结果，应用参数片段由模块自行解析。

**关联：** `R-02`、`R-03`、`R-05`、`R-09`；`BR-07`、`BR-19`、`BR-20`、`BR-22`、`BR-23`；`AC-58`、`AC-60`。

**依赖与前置条件：** 1.1 完成。归一化和约束可用合成参数先实现；Q-09/Q-11 已按 design §2.4 关闭，Q-08、Q-10、Q-13 只限制对应生产字段、有效默认值及样例说明，未确认不填真实配置、不把示例当发布参数。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 1.2 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 按设计为 YAML、环境注入、区分 HTTP/TLS 与 BFF 保护、数据源和 admin 片段定义入口；每个配置项归一化后再校验；直接构造场景也验证。模块不反向引用公共加载器。
  - 添加可验证的本地配置样例；敏感配置只保留占位引用，校验错误不泄漏值；测试小于/等于/超过有界参数、缺依赖和双入口语义。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -count=1 -run '^Test_(Load|Validate|ParseOptions)_' ./internal/config ./internal/module/admin`
  Expected: 验证有效加载、可省项归一化、直接构造校验和含秘密错误脱敏；非法预算无装配调用。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/config/config.go internal/config/config_test.go internal/module/admin/options.go internal/module/admin/options_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 1.2` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/config/config.go configs/local/config.example.yaml internal/module/admin/options.go internal/config/config_test.go internal/module/admin/options_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 加载并校验分组配置" -- go.mod go.sum internal/config/config.go internal/config/config_test.go configs/local/config.example.yaml internal/module/admin/options.go internal/module/admin/options_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -count=1 -run '^Test_(Load|Validate|ParseOptions)_' ./internal/config ./internal/module/admin`；退出码 0；证据位置 `修复轮 1 在 tree:0da4e5ef24b05e43e2dcb74ff3796e0453dad377 上重跑；退出码 0；internal/config 与 internal/module/admin 的 9 个顶层测试函数及全部子测试 PASS，无 SKIP`、`internal/config/config_test.go:119 requireUnknownError：断言 errors.As 为 *uerror.UError、GetCode() 等于 int32(packet.ErrorCode_UNKNOWN)，并断言消息包含指定片段`、`internal/config/config_test.go:138 Test_Load_ExampleConfig：本地样例加载与 admin 原始片段类型`、`internal/config/config_test.go:171 Test_Load_NormalizesOptionalFields：可省项归一化、Validate 不回填、直接构造未归一化拒绝`、`internal/config/config_test.go:228 Test_Load_AppliesEnvironment：ADMIN_BACKEND_ 覆盖公共字段与 admin 片段`、`internal/config/config_test.go:266 Test_Validate_DirectConstruction：HTTPS/mTLS/密钥引用/容量/Redis/MySQL/admin 缺依赖与错误脱敏`、`internal/config/config_test.go:452 Test_Load_Errors：缺文件与 YAML 语法错误子测试均调用 requireUnknownError 并断言消息含读取配置文件失败；非法容量、缺 CA、未知项与非法时长脱敏通过`、`internal/module/admin/options_test.go:77 Test_ParseOptions_Valid：预算小于与等于 15 分钟上限、重试最坏耗时不超过批次超时`、`internal/module/admin/options_test.go:171 Test_ParseOptions_RejectsInvalid：预算超过 15 分钟、缺依赖、未知项、错误脱敏`、`internal/module/admin/options_test.go:340 Test_Validate_DirectOptions：直接构造 Options 校验`、`internal/module/admin/options_test.go:412 Test_ParseOptions_InvalidBudgetDoesNotReachAssembly：非法预算分支调用 requireOptionsError 断言 *uerror.UError、UNKNOWN 码与 admin.review.budget 字段；装配回调非法预算 0 次、合法预算 1 次`。
- **行为证据**：命令 `gofmt -l internal/config/config.go internal/config/config_test.go internal/module/admin/options.go internal/module/admin/options_test.go`；退出码 0；证据位置 `修复轮 1 重跑；输出为空（0 个文件被列出）；4 个手写 Go 文件全部符合 gofmt`。
- **行为证据**：命令 `go vet ./internal/config ./internal/module/admin`；退出码 0；证据位置 `修复轮 1 重跑；exit 0，无输出；覆盖两个受影响包`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `修复轮 1 重跑；rulecheck: 通过；导出声明文档注释、结构体字段注释与 gofmt 检查均通过`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `修复轮 1 重跑；Workflow structure check: OK；changeRoot E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend；仅结构检查，未检查 implementation anchors，不构成验收或独立复核`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir "E:\project\src\refactor-gin-admin-backend\openspec\changes\gin-admin-backend" --task 1.2 --base bcedf33b503fa091af66dfe4ff81d53b5c289516 --id-only`；退出码 0；证据位置 `修复轮 1 定向验证前后两次均输出 tree:0da4e5ef24b05e43e2dcb74ff3796e0453dad377；固定 base bcedf33b503fa091af66dfe4ff81d53b5c289516；两次 ID 一致`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `本轮实现者只改 internal/config/config_test.go、internal/module/admin/options_test.go 与 implementer-result.json；状态另含 M go.mod、M go.sum、M openspec/changes/gin-admin-backend/tasks.md（主执行者回填）及 5 个新增任务文件；无本实现者范围外改动`。
- **规范证据**：
  - 实现者：`implement-1-2`
  - 复核者：`review-1-2`
  - 复核候选：`tree:0da4e5ef24b05e43e2dcb74ff3796e0453dad377`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.1 | 通过 | `internal/config/config.go:104-130,412-427` 使用 Viper YAML/ADMIN_BACKEND_ 覆盖，先归一化后 Validate；`internal/module/admin/options.go:45-73` 自行解析；无包级可变状态/init，示例标明合成参数 |
  | 项目规范 §1.4 | 通过 | `config.go:7-17`、`options.go:3-12` 只依赖标准库、viper、framework/packet、pkg/uerror，不读取业务持久化模型；无新增基础设施适配依赖 |
  | 项目规范 §3.8.8 | 通过 | config 不引用业务模块、admin 不 import config；公共 Load/Validate 与模块私有片段分离（`config.go:104-154,399-410`、`options.go:45-73`） |
  | 项目规范 §3.9 | 通过 | `configs/local/config.example.yaml:1-4` 明确合成非发布参数，凭据仅为 env: 引用（24-25,32,42,49-51）；`go mod tidy -diff` 退出 0、`go mod verify` 通过 |
  | 项目规范 §4.1 | 通过 | `go list -deps ./internal/config` 模块内仅依赖 framework/packet、pkg/uerror；无业务模块或 internal/shared 存储子包导入 |
  | 代码规范 §3.1.1 | 通过 | rulecheck 退出 0；导出声明及新 helper 有名称开头的文档注释（`config.go:25,28,102-103,132-133`、`options.go:16-18,24,33,43-44,75-76`、`config_test.go:118-135`） |
  | 代码规范 §6.5.2 | 通过 | 错误只含字段路径/通用原因（`config.go:677-679`、`options.go:374-376`），脱敏断言见 `config_test.go:107-116,319-341,482-486`、`options_test.go:270-298,307-320,379-385` |
  | 代码规范 §9.3 | 通过 | 外部输入先验类型/格式/边界（`config.go:203-317,433-654`、`options.go:109-356`）；密钥仅 env:/file: 引用，无硬编码凭据 |
  | 测试规范 §5.1 | 通过 | 正常/边界/异常覆盖见 `config_test.go:138-486`、`options_test.go:77-469`；预算小于/等于/大于 15 分钟、零重试、容量 0/负、缺依赖、双入口，表驱动并标 t.Helper；测试无真实外部 I/O |
  | 测试规范 §5.3 | 通过 | 修复轮 1 已断言 UError 类型、UNKNOWN 错误码及消息片段；`config_test.go:453-461`、`options_test.go:454-462` 不再只判是否出错，拒绝时装配回调 0 次断言保留 |

- **复核结论**：`review-1-2` 独立复审通过；修复轮 1 已消除三组测试断言不足，候选标识一致。

### Task 1.3: 定义后台持久化模型和初始迁移

**Files:**
- Create: `protobuf/proto/admin_model.proto`、`migrations/00001_admin_state.sql`、`migrations/00002_admin_security.sql`
- Generate: `protobuf/pb/admin_model.pb.go`
- Test: 无（仅检查模型生成与迁移）
- 路径来源：`design.md` §3.3 放置决议第 122、123、124、125 行。

**规范条款：**
- 项目规范 §1.1
- 项目规范 §1.2
- 项目规范 §1.4
- 项目规范 §3.1.7
- 项目规范 §3.1.8
- 项目规范 §3.2.2
- 项目规范 §3.2.8
- 项目规范 §3.9
- 代码规范 §9.3

**Interfaces:**
- Consumes: 设计 §1.1–1.3、§2.2 与已确认的字段、约束和保留边界。
- Produces: 独立 `Admin…Model` 及两份 Goose 迁移；为后续事务建立租户串行化记录、映射与数据索引。

**关联：** `R-04`、`R-06`、`R-07`、`R-08`、`R-09`；`BR-01`、`BR-05`、`BR-08`、`BR-10`、`BR-17`、`BR-18`、`BR-19`；`AC-03`、`AC-46`、`AC-47`、`AC-51`。

**依赖与前置条件：** 1.1 完成。Q-11 已按 design §2.4 冻结，本任务落成实际字段、索引、约束与初值；Q-08 的任职证据、Q-13 的审计保留只限制其对应细节。不能安全定型时暂停对应迁移，不向未知库执行 Up/Down。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 1.3 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 按设计分开业务 Req/Rsp 与存储数据模型。先建立管理状态、绑定/委派及审计，再建立会话、声明消费、复核与安全代次。核对反向索引、三类版本、事件唯一约束、权限项唯一来源、审计不级联。
  - 迁移反向清理依赖；仅生成模型目标。数据库方言、行锁、真实迁移和回退在另外批准的工程验证中检验，静态检查不证明数据库已执行。
  - 本任务是迁移与生成检查，不建虚构单测；记录适用的约束检查和留待工程验证的边界。
- [x] **Step 2: 定向验证**
  Run: `goose -dir migrations validate`
  Expected: 两份迁移编号唯一、切段有效；只校验迁移文本，不连接数据库，不执行 Up/Down。
  Run: `bash scripts/gen-proto.sh --check model && go build -mod=readonly ./protobuf/pb`
  Expected: 模型生成可重现、业务生成包可编译；持久化消息不借用 Req/Rsp。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l protobuf/pb/admin_model.pb.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 1.3` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- protobuf/proto/admin_model.proto migrations/00001_admin_state.sql migrations/00002_admin_security.sql protobuf/pb/admin_model.pb.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 定义后台持久化模型和初始迁移" -- protobuf/proto/admin_model.proto protobuf/pb/admin_model.pb.go migrations/00001_admin_state.sql migrations/00002_admin_security.sql openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `goose -dir migrations validate`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-1.3/verification-output.txt：goose version v3.30.1，命令无输出，exit_code=0`、`migrations/00001_admin_state.sql:1-130：Up 建立 8 张管理状态相关表并含唯一键/反向索引，Down 逆序 DROP；Goose 切段有效`、`migrations/00002_admin_security.sql:1-116：Up 建立 7 张安全账本相关表并含凭证摘要/登录结果/事件唯一约束，Down 逆序 DROP；Goose 切段有效`。
- **行为证据**：命令 `bash scripts/gen-proto.sh --check model && go build -mod=readonly ./protobuf/pb`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-1.3/verification-output.txt：Generated files match: model，exit_code=0；gofmt -l protobuf/pb/admin_model.pb.go 无列出路径`、`protobuf/proto/admin_model.proto:1-224：独立 AdminTenantSerializationModel、AdminAccountModel、AdminRoleGroupModel、AdminGroupPermissionModel、AdminGroupMemberModel、AdminGroupDelegateModel、AdminAuditModel、AdminEventModel、AdminReviewWorkItemModel、AdminSessionModel、AdminLoginConsumptionModel、AdminRefreshHistoryModel、AdminRefreshRetryModel、AdminSecurityStateModel、AdminSecurityEvidenceModel`、`protobuf/pb/admin_model.pb.go:1-2076 由 protoc-gen-go v1.36.12 从 admin_model.proto 生成，package pb，仅依赖 protobuf 运行时；未手改`。
- **规范证据**：
  - 实现者：`implement-1-3`
  - 复核者：`review-1-3`
  - 复核候选：`tree:18cffe46cba58aee4089bc1fc1274695f3858608`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.1 | 通过 | `admin_model.proto:1-5` proto3 与 go_package 一致，`migrations/*.sql` Goose Up/Down；独立复跑 `goose -dir migrations validate` 退出 0、Git Bash `scripts/gen-proto.sh --check model` 输出一致 |
  | 项目规范 §1.2 | 通过 | `protobuf/proto/admin_model.proto:12-224` 为独立 Admin…Model/枚举（15 模型、4 枚举），无 Req/Rsp；DDL 唯一权威、pb.go 仅 protobuf 运行时依赖且未手改 |
  | 项目规范 §1.4 | 通过 | 四文件落在 design §3.3 的 admin 独占持久化模型/迁移路径；无 framework/shared/domain 代码；生成包不回引业务包 |
  | 项目规范 §3.1.7 | 通过 | 文件名与平铺目录符合 `domain_model.proto` 命名约定，15 Model+4 enum 类型名唯一，独立脚本核对无重复 |
  | 项目规范 §3.1.8 | 通过 | `admin_model.proto:3-5` 使用规定 go_package、无 import、无子目录或 .go 源文件 |
  | 项目规范 §3.2.2 | 通过 | `protobuf/pb/admin_model.pb.go:1-6` 为 protoc-gen-go v1.36.12 生成；`--check model` 与 `go build -mod=readonly ./protobuf/pb` 退出 0，未手改 |
  | 项目规范 §3.2.8 | 通过 | `admin_model.pb.go:9-16` 仅标准库/protobuf 运行时；无手写生成包文件；`gofmt -l` 无输出；生成内容一致 |
  | 项目规范 §3.9 | 通过 | 迁移 `00001_admin_state.sql:5-130`、`00002_admin_security.sql:5-116` Up/Down 完整逆序，无 INSERT 种子、无外键级联；`goose validate` 退出 0 |
  | 代码规范 §9.3 | 通过 | 无 SQL 拼接或硬编码密钥；外部 ID 有界 VARCHAR，摘要 BINARY(32)，重试结果字段加密保存；无令牌明文、密钥或原始回调体字段 |

- **复核结论**：`review-1-3` 独立复核通过；15 个模型对应 15 张表，唯一键/反向索引/版本根/初值、Down 逆序与 Q-08/Q-12/Q-13 保守边界均满足；静态验证不证明真实 MySQL 执行。

### Task 1.4: 冻结版本化 BFF 接口源与业务错误枚举

**Files:**
- Create: `protobuf/proto/admin_protocol.proto`、`protobuf/proto/error_code.proto`
- Generate: `protobuf/pb/admin_protocol.pb.go`、`protobuf/pb/error_code.pb.go`
- Test: `protobuf/pb/admin_protocol_test.go`
- 路径来源：`design.md` §3.3 放置决议第 117、118、119、120、121 行。

**规范条款：**
- 项目规范 §1.2
- 项目规范 §3.1.1
- 项目规范 §3.1.7
- 项目规范 §3.1.8
- 项目规范 §3.2.1
- 项目规范 §3.2.2
- 项目规范 §3.2.8
- 代码规范 §3.1.6
- 代码规范 §6.3.3
- 测试规范 §4.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 基线 §5.1、设计 §2.1、1.1 生成能力和已确认的 BFF 对接字段。
- Produces: `pb.Admin*Req/Rsp`、业务错误单一枚举及同文件 AST 响应适配；下游按枚举与字段使用，不重定义镜像。

**关联：** `R-01`、`R-03`、`R-06`、`R-07`、`R-08`；`BR-01`、`BR-09`、`BR-10`、`BR-11`、`BR-12`、`BR-17`、`BR-20`；`AC-23`、`AC-31`、`AC-32`、`AC-46`。

**依赖与前置条件：** 1.1 完成。Q-09 已按 design §2.4 冻结方法、路径、字段、分页、签名规范化和错误映射，本任务落成协议源；Q-12、Q-13 只限制对应目标与审计字段的发布。若引用 1.3 的共享枚举，先等该枚举可用；不为抢进度定义同义枚举。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 1.4 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 按 §2.1 登记登录、刷新、本人、退出、管理分页与变更的 Req/Rsp 及使用到的字段。固定信封号段，逐项登记 `TOKEN_EXPIRED` 和各拒绝类别；用描述符校验编号、枚举分段、缺省/零值含义。
  - 冻结信息只回写同一变更的适用基线/设计契约，不建第二份规划；改动需求语义、放置路径或设计边界时先走变更更新及独立复审。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `bash scripts/gen-proto.sh --check protocol && go test -v -mod=readonly -count=1 -run '^Test_AdminProtocol_' ./protobuf/pb`
  Expected: 源与输出一一对应，字段号和段校验通过；验收测试不得导入被测生成包之外的项目实现。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l protobuf/pb/admin_protocol.pb.go protobuf/pb/error_code.pb.go protobuf/pb/admin_protocol_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 1.4` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- protobuf/proto/admin_protocol.proto protobuf/proto/error_code.proto protobuf/pb/admin_protocol.pb.go protobuf/pb/error_code.pb.go protobuf/pb/admin_protocol_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 冻结版本化 BFF 接口源与业务错误枚举" -- protobuf/proto/admin_protocol.proto protobuf/proto/error_code.proto protobuf/pb/admin_protocol.pb.go protobuf/pb/error_code.pb.go protobuf/pb/admin_protocol_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `bash scripts/gen-proto.sh --check protocol && go test -v -mod=readonly -count=1 -run '^Test_AdminProtocol_' ./protobuf/pb`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-1.4/verification-output.txt:1-271：Git Bash 执行，输出 Generated files match: protocol；7 个顶层测试与 110 个子测试全部 PASS，0 SKIP，exit_code=0`、`protobuf/proto/admin_protocol.proto:11-44：BFF v1 20 条 Method+路径路由表、账号绑定唯一写入口、分页 page/page_size 与 items/total/page/page_size、三类版本根；:48-393 登录/刷新/声明/本人/管理分页与变更 Req/Rsp 字段`、`protobuf/proto/error_code.proto:12-54：ErrorCode 单一业务枚举含 UNSPECIFIED=0 占位及 10001–10013，逐码前一行固定 HTTP、同行固定中文公开消息`、`protobuf/pb/admin_protocol_test.go:596 Test_AdminProtocol_ErrorCodes（错误编号/分段/HTTP/消息）、:679 Test_AdminProtocol_Routes（20 条路由与无组侧成员写入口）、:750 Test_AdminProtocol_MessageSchemas（44 条消息字段类型与连续编号）、:828 Test_AdminProtocol_ResponseAdapter（全部 20 个 Rsp 的 SetErrorRsp 与失败显式 code/msg、成功零值省略）、:952 Test_AdminProtocol_VersionRoots、:1016 Test_AdminProtocol_Pagination、:1066 Test_AdminProtocol_ProtoJSON`、`protobuf/pb/admin_protocol.pb.go:1-7 由 protoc-gen-go v1.36.12 生成，:3292-3409 为 rspgen 为 20 个合格 Rsp 追加的 SetErrorRsp；protobuf/pb/error_code.pb.go:1-6 生成头，:33-59 为 UNSPECIFIED 与 10001–10013 生成常量；两者均非手写且 scripts/gen-proto.sh --check protocol 比对一致`。
- **规范证据**：
  - 实现者：`implement-1-4`
  - 复核者：`review-1-4`
  - 复核候选：`tree:e0cba7fe6313c773d9501eb00c7dcd00e9c1150d`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.2 | 通过 | `admin_protocol.proto:34-44,48-393` 20 对 Req/Rsp 固定 code=1/msg=2、业务字段从 3 起、分页与三类版本根；`admin_protocol_test.go:828-934,952-1013` 断言失败显式非零/非空、成功零值省略与版本字段；`error_code.proto:12-54` 唯一业务枚举 10001–10013 |
  | 项目规范 §3.1.1 | 通过 | 源仅 `admin_protocol.proto`（接口契约）与 `error_code.proto`（业务错误枚举），平铺分文件、未建子目录；候选仅 5 个声明路径 |
  | 项目规范 §3.1.7 | 通过 | 两源文件名符合协议源命名与平铺规则；44 条消息/错误枚举无重名，生成及测试通过 |
  | 项目规范 §3.1.8 | 通过 | 两源 `:5` 均用 `go_package platform-admin/protobuf/pb;pb`；无 import/子目录/.go；生成码仅依赖标准库与 protobuf 运行时 |
  | 项目规范 §3.2.1 | 通过 | 一源一生成物平铺同包（`admin_protocol.pb.go:1-7`、`error_code.pb.go:1-6`）；独立 `--check protocol` 输出 Generated files match: protocol |
  | 项目规范 §3.2.2 | 通过 | 两个生成物均由 `scripts/gen-proto.sh protocol` 暂存生成并后处理；`--check protocol` 退出 0，内容与生成器一致 |
  | 项目规范 §3.2.8 | 通过 | `admin_protocol.pb.go` 仅标准库/Protobuf 运行时，无业务实现依赖；`admin_protocol_test.go:5-18` 仅导入标准库、Protobuf 运行时与同包 pb 类型，只检查字段/取值 |
  | 代码规范 §3.1.6 | 通过 | `admin_protocol.proto:7-44,46-393`、`error_code.proto:7-54` 的枚举/消息/字段有中文语义与约束注释；生成 Go 文档注释随源保留 |
  | 代码规范 §6.3.3 | 通过 | 单一 `admin.ErrorCode` 枚举登记 10001–10013（`error_code.proto:12-54`），生成常量 `error_code.pb.go:31-60`；无同义业务常量，框架段仍归 packet |
  | 测试规范 §4.1 | 通过 | `admin_protocol_test.go:596-676` 错误编号/HTTP/消息，`:679-747` 20 路由与无组侧成员写，`:750-825` 44 消息字段，`:828-934` 20 Rsp setter/失败和成功 ProtoJSON，`:952-1013` 版本根，`:1016-1063` 分页，`:1066-1096` snake_case；运行期授权/幂等/并发不属本任务 |
  | 测试规范 §5.3 | 通过 | 断言含具体 got/want（`:654-673,759-787,892-930`），辅助函数标 `t.Helper`（`:529,566,936`），独立子测试内断言；未发现父测试 t.Fatal 截断 |

- **复核结论**：`review-1-4` 独立复核通过；20 条路由、44 条消息、20 个 Rsp 适配与错误枚举完整满足 design §2.4，Q-12/Q-13 未确认策略未发布。

## Phase 2: Core Logic & Storage Access

### Task 2.1: 建立权威事务、版本与审计写入边界

**Files:**
- Create: `internal/module/admin/store.go`
- Test: `internal/module/admin/store_test.go`
- 路径来源：`design.md` §3.3 放置决议第 131、132 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §4.3
- 代码规范 §6.2.1
- 代码规范 §6.6.5
- 代码规范 §8.1.3
- 代码规范 §8.1.5
- 代码规范 §9.3
- 代码规范 §10.1.2
- 测试规范 §4.2.3
- 测试规范 §4.3
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 1.3 已确认的模型和迁移、现有数据库客户端及事务入口。
- Produces: 模块内 `withTenantTx(ctx, tenant, fn)`、权威读快照和事务内 `appendAudit`；状态与审计共同提交，自动止损可单独提交。

**关联：** `R-08`；`BR-05`、`BR-17`、`BR-18`；`AC-45`、`AC-46`、`AC-47`、`AC-48`。

**依赖与前置条件：** 依赖 1.3 的相应持久化事实。Q-13 不阻塞事务强制审计及自动止损先提交；未确认的快照保留和补记不作默认承诺。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.1 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 生产绑定主写端行锁与当前读；业务读写使用同事务，不持有进程锁调用外部服务。准备替身注入版本冲突、提交未知和审计失败，禁止未知提交自动重试。
  - 测试核对锁→重读→业务变更→审计→提交或回滚；对自动止损验证提交/审计顺序与失败副作用。安排租户事务调用基线，只报告进程内观测。 首次登录建号的留痕按 BR-18 随对应状态写入，不把凭证或原始身份声明写入快照。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(WithTenantTx|AppendAudit)_' ./internal/module/admin`
  Expected: 成功关联同一事务；人工审计失败整次回滚，自动止损结果保留，提交不确定不再写；不冒充已验证 MySQL 锁。
  Run: `go test -mod=readonly -run '^$' -bench '^Benchmark_WithTenantTx$' -benchmem ./internal/module/admin`
  Expected: 记录事务替身和运行环境的开销，不外推生产容量。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/store.go internal/module/admin/store_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.1` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/store.go internal/module/admin/store_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 建立权威事务、版本与审计写入边界" -- internal/module/admin/store.go internal/module/admin/store_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(WithTenantTx|AppendAudit)_' ./internal/module/admin`；退出码 0；证据位置 `internal/module/admin/store_test.go:280 Test_WithTenantTx_AuthoritativeSnapshotReReadsAfterLock：锁后当前读，调用序列 begin-write、lock、snapshot、commit`、`internal/module/admin/store_test.go:317 Test_WithTenantTx_ManualMutationCommitsWithAudit：业务变更与含操作人、动作、目标、前后快照和时间的审计同事务提交`、`internal/module/admin/store_test.go:358 Test_WithTenantTx_AuditFailureRollsBackState：人工审计失败整笔回滚、状态不变且无成功审计`、`internal/module/admin/store_test.go:393、422：Test_WithTenantTx_ManualWriteRequiresAudit 与 Test_WithTenantTx_AutoStopLossCommitIndependentOfAudit 验证人工写入强制审计、自动止损先提交且后续审计失败不回滚已提交状态`、`internal/module/admin/store_test.go:475、541：Test_WithTenantTx_CommitUnknownIsNotRetried 与 Test_WithTenantTx_VersionConflictRejectedWithoutRetry 验证提交未知与版本冲突均不重试且不再写`、`internal/module/admin/store_test.go:582、645、680、716、797：前置失败、错误合并、panic 回滚、只读快照一致性、取消上下文`、`internal/module/admin/store_test.go:820、970：审计字段与敏感快照校验、事务外拒绝、受控时间`、`internal/module/admin/store_test.go:1021 Test_WithTenantTx_GormAdapterUsesSQLiteInProcess 与 :1109 Test_WithTenantTx_SQLDateTimeBoundary：DATETIME(6) 严格 schema 的 SQLite 冒烟、全表微秒与 NULL 读写、整数错绑拒绝、dbTime 解析 time.Time、MySQL 文本与 SQLite 文本`、`internal/module/admin/store.go:49、57、68 dbTime Value/Scan；:117 起本地持久化行 DTO；:859 LockTenant、:882 ReadAuthoritative、:968 AppendAudit 均经 dbTime 边界转换`、`.superpowers/sdd/gin-admin-backend/task-2.1/test-output.txt：16 个顶层测试、42 个子测试 PASS，0 FAIL、0 SKIP，退出码 0`。
- **行为证据**：命令 `go test -mod=readonly -run '^$' -bench '^Benchmark_WithTenantTx$' -benchmem ./internal/module/admin`；退出码 0；证据位置 `internal/module/admin/store_test.go:1576 Benchmark_WithTenantTx：预热后 ResetTimer、b.ReportAllocs，回调断言快照租户，事务替身关闭调用记录避免记录本身增长，并报告 gomaxprocs 与 cpus`、`.superpowers/sdd/gin-admin-backend/task-2.1/benchmark-output.txt：Benchmark_WithTenantTx-28 1000000 次 1065 ns/op、28.00 cpus、28.00 gomaxprocs、1984 B/op、17 allocs/op；Go go1.27.4 windows/amd64；Intel(R) Core(TM) i7-14700F；仅记录进程内替身与环境开销，不外推 MySQL 行锁或生产容量`、`.superpowers/sdd/gin-admin-backend/task-2.1/environment.txt：Windows 11 家庭版 10.0.22631 64 位；i7-14700F 20 核 28 逻辑处理器；HypervisorPresent=True；未检测到容器环境标记或容器文件（环境变量 0 个，C:/.dockerenv 与 C:/run/.containerenv 不存在，WSL 变量为空）；共享机器未验证`。
- **行为证据**：命令 `gofmt -l internal/module/admin/store.go internal/module/admin/store_test.go`；退出码 0；证据位置 `两个手写 Go 文件均无列出路径，gofmt 检查通过`。
- **行为证据**：命令 `go vet ./internal/module/admin`；退出码 0；证据位置 `受影响包静态检查通过，无诊断输出`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.1/package-test-output.txt：受影响包全部测试通过，输出 ok platform-admin/internal/module/admin`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `rulecheck: 通过；导出声明文档注释、结构体字段注释与 gofmt 检查通过`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.1/openspec-status.json：changeRoot 为 E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend，与派发资料一致`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.1/workflow-check.txt：使用 DSH bundled Python 3.12.14 运行，输出 Workflow structure check: OK；注明 Implementation anchors not checked，不构成验收或独立复核`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend --task 2.1 --base f8bcbde527180b5be4c580f47996847f67cf32ab --id-only`；退出码 0；证据位置 `使用 DSH bundled Python 3.12.14 运行；定向验证前后各运行一次 --id-only，均输出 tree:e17c35b5f4a6c32d0c1f2d32e90465a6244ccfb8；固定 base 为 f8bcbde527180b5be4c580f47996847f67cf32ab`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `显示 M openspec/changes/gin-admin-backend/tasks.md（主执行者上一轮已写入的复核记录，本实现者未触碰）以及 ?? internal/module/admin/store.go、?? internal/module/admin/store_test.go；本实现者未暂存、未提交、未勾选`。
- **规范证据**：
  - 实现者：`implement-2-1`
  - 复核者：`review-2-1`
  - 复核候选：`tree:e17c35b5f4a6c32d0c1f2d32e90465a6244ccfb8`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | `store.go:47-114` dbTime、`116-392` 本地 DTO、`859-974` 全部权威读写经转换；`store_test.go:1109-1370` 覆盖微秒精度/NULL/整数错绑，`:1460-1573` SQLite 严格 DATETIME(6) 校验 |
  | 项目规范 §3.4.8 | 通过 | 只在 `internal/module/admin` 的 `store.go`/`store_test.go`；同包测试、无跨模块私有实现、无 init；导入范围合规 |
  | 项目规范 §3.4.9 | 通过 | 权威事务、快照、审计与本地行 DTO 都留在 admin 业务模块，未放入 framework/shared |
  | 项目规范 §4.3 | 通过 | 无绝对禁线命中；未改生成物/迁移、未造同义 Req/Rsp、无密钥/跨模块表访问 |
  | 代码规范 §6.2.1 | 通过 | 仅 `store.go:498,566,628` 的 `_ = backend.Rollback(...)` 有中文原因注释，无其他吞错 |
  | 代码规范 §6.6.5 | 通过 | 无自动重试；提交错误 `errors.Join(errCommitOutcomeUnknown, commitErr)` 保留原因（`store.go:525-530`）；测试断言回调/begin/commit 次数 |
  | 代码规范 §8.1.3 | 通过 | 所有 I/O 入口以 ctx 首参（`store.go` 事务/读取/锁入口），context 不存结构体 |
  | 代码规范 §8.1.5 | 通过 | 回滚 defer 覆盖早返/panic（`store.go:492-499,560-567,622-629`），finished 前置；成功/失败路径未退化 |
  | 代码规范 §9.3 | 通过 | 查询参数化、表名/排序来自常量；dbTime 不引入拼接或密钥 |
  | 代码规范 §10.1.2 | 通过 | 接口由消费方 admin 定义且只声明实际使用方法；新增 DTO/转换函数为包内私有，不引入多余接口 |
  | 测试规范 §4.2.3 | 通过（边界） | 版本冲突/提交未知/审计失败由替身注入，真实 withTenantTx 执行；SQLite 冒烟明确不证明 MySQL 行锁/隔离 |
  | 测试规范 §4.3 | 通过 | b.N/预热/ResetTimer/ReportAllocs/GOMAXPROCS/CPU 已有；`environment.txt` 补全容器检查（无容器标记）及共享机器未验证说明 |
  | 测试规范 §5.2 | 通过 | 仅进程内 fake 与内存 sqliteadapter（`store_test.go:1372-1397`），不连真实外部；夹具为合成数据 |
  | 测试规范 §5.3 | 通过 | got/want 断言、拒绝场景无写入/无提交断言，helper 标 t.Helper；新子测试名含 `[BR-xx/AC-xx]` |

- **复核结论**：`review-2-1` 第 1 轮复审通过；DATETIME(6)/Unix 微秒 SQL 边界转换和 benchmark 环境缺项已解决，真实 MySQL 锁/隔离与生产容量仍属 EV-03 未验证边界。

### Task 2.2: 实现账号资格、资料与任职变更用例

**Files:**
- Create: `internal/module/admin/service.go`
- Test: `internal/module/admin/service_test.go`
- 路径来源：`design.md` §3.3 放置决议第 137、138 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §3.4.10
- 代码规范 §6.4.3
- 代码规范 §8.1.3
- 代码规范 §9.3
- 代码规范 §10.1.2
- 测试规范 §2.3
- 测试规范 §5.1
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 权威事务和模块定义的 `IDirectory`：按租户和员工返回独立的任职、超管及资料证据。
- Produces: `ResolveLoginEligibility` 与 `ApplyQualification`：为会话、复核和回调提供资格判定与幂等状态更新。

**关联：** `R-01`、`R-04`、`R-05`、`R-07`；`BR-01`、`BR-02`、`BR-04`、`BR-05`、`BR-06`、`BR-08`、`BR-18`；`AC-01`、`AC-02`、`AC-04`、`AC-05`、`AC-06`、`AC-09`、`AC-10`、`AC-11`、`AC-12`、`AC-13`、`AC-14`、`AC-18`、`AC-19`、`AC-20`、`AC-21`、`AC-48`。

**依赖与前置条件：** 2.1 就绪；用归一化证据构造替身，不依赖 Q-08 的真实事件字段或可达飞书，也不依赖 1.4 的 wire DTO。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.2 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 以账号和资料、任职归属、全端撤销代次和超管资格代次为事务化输出；外部 I/O 在取锁前，合并时核对依据与本地事实版本。已证旧通知不误伤当前任职；待归属事件保持可再次复核。
  - 用归一化已知、缺失、过时和乱序事实断言状态、有效绑定/委派、历史审计及全端撤销代次；用后续会话任务检查真实登录侧效果。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(ResolveLoginEligibility|ApplyQualification)_' ./internal/module/admin`
  Expected: 首建及资料同步不覆盖人工状态；未知事实不误作离职；离职或暂挂相关影响、拒绝及审计顺序与引用场景一致。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/service.go internal/module/admin/service_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.2` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/service.go internal/module/admin/service_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 实现账号资格、资料与任职变更用例" -- internal/module/admin/service.go internal/module/admin/service_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(ResolveLoginEligibility|ApplyQualification)_' ./internal/module/admin`；退出码 0；证据位置 `internal/module/admin/service_test.go:673 Test_ResolveLoginEligibility_FirstLogin：AC-01 首次在职只建一个启用无角色账号、AC-04 首次明确离职建禁用记录、AC-02 资格缺失/目录超时不误判离职且不改旧会话与代次、AC-05 证据租户或主体不匹配不建号`、`internal/module/admin/service_test.go:886 Test_ApplyQualification_SuperAdminQualification：AC-21 首授/撤销后重授推进超管代次并同步内置组、AC-20 明确撤销立即移除内置组且保留普通权限会话、AC-18 暂不可查仅暂停并保留绑定、AC-19 恢复不改代次`、`internal/module/admin/service_test.go:1118 Test_ApplyQualification_ProfileSync：AC-06 四项资料同步不覆盖人工状态/绑定/委派，缺失字段不清空已有资料`、`internal/module/admin/service_test.go:1206 Test_ApplyQualification_StaleIdempotent：缺失证据不变、同依据重复提交陈旧忽略、乱序旧离职不覆盖新确认在职、新依据下重复停用/离职不重复副作用`、`internal/module/admin/service_test.go:1369 Test_ResolveLoginEligibility_Policy：AC-10 人工禁用叠加在职仍拒绝、AC-09 临时停用全端吊销后新代次恢复、查询期间并发新事实使陈旧目录结果失效`、`internal/module/admin/service_test.go:1525 Test_ApplyQualification_EmploymentTransitions：AC-09 停用全端吊销保留绑定/委派并恢复、AC-10 人工禁用保留、AC-11 离职清理普通绑定与全部委派并推进版本、AC-12 返聘不恢复旧绑定/委派/旧会话、AC-14 待归属保留可复核且澄清后不复活旧会话、AC-13 已证旧任职通知仅审计`、`internal/module/admin/service_test.go:1960 Test_ApplyQualification_AuditOrdering：AC-48 权威状态先提交后审计、审计失败不回滚停用/离职/撤销/资料同步结果`、`internal/module/admin/service_test.go:2108、2226、2295：SQLite 进程内适配层测试验证账号插入/更新、成员与委派删除、委派版本推进、内置组绑定插入与审计写入`、`.superpowers/sdd/gin-admin-backend/task-2.2/test-output.txt：10 个顶层测试、31 个子测试 PASS，0 FAIL，0 SKIP，退出码 0`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.2/package-test-output.txt：输出 ok platform-admin/internal/module/admin，受影响包既有与新增测试通过`。
- **行为证据**：命令 `go vet ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.2/vet-output.txt：无诊断输出，受影响包静态检查通过`。
- **行为证据**：命令 `gofmt -l internal/module/admin/service.go internal/module/admin/service_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.2/gofmt-output.txt：空输出，两个手写 Go 文件均无列出路径`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.2/rulecheck-output.txt：rulecheck: 通过；导出声明文档注释、结构体字段注释与 gofmt 检查通过`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.2/openspec-status.json：changeRoot 为 E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend，与派发资料一致`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.2/workflow-check.txt：使用 DSH bundled Python 3.12.14 运行，退出码 0，输出 Workflow structure check: OK；注明 Implementation anchors not checked，不构成验收或独立复核`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend --task 2.2 --base ba1afaee852dafe9dcaae550a0a66123e7eb42df --id-only`；退出码 0；证据位置 `使用 DSH bundled Python 3.12.14 运行；定向验证前后各运行一次 --id-only，两次均输出 tree:0474611c4cceba8436fba8ce26e80ab7532f3f72（snapshot-before.txt、snapshot-after.txt）；固定 base 为 ba1afaee852dafe9dcaae550a0a66123e7eb42df`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `仅显示 ?? internal/module/admin/service.go 与 ?? internal/module/admin/service_test.go；本实现者未暂存、未提交、未勾选；未修改 store.go、迁移或生成物`。
- **规范证据**：
  - 实现者：`implement-2-2`
  - 复核者：`review-2-2`
  - 复核候选：`tree:0474611c4cceba8436fba8ce26e80ab7532f3f72`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | `service.go:106-122` 归一化证据/IDirectory，缺失不伪造否定；`:1160-1176` 使用方接口；`:1178-1320` 写入规则留在 admin |
  | 项目规范 §3.4.8 | 通过 | 仅 admin 包 service.go/service_test.go；无 init/跨模块私有实现；状态写原语与 SQL 均包内且租户限定 |
  | 项目规范 §3.4.9 | 通过 | 权威资格/状态/代次/关系规则均在 admin；IDirectory 由业务模块定义 |
  | 项目规范 §3.4.10 | 通过 | IDirectory/IQualificationStateWriter 由使用方定义，仅传必要结构和结果；无跨模块表键访问 |
  | 代码规范 §6.4.3 | 通过 | `service.go:226-233` 目录错误 `%w` 包装并映射 QUALIFICATION_UNAVAILABLE；`:215,273` nil ctx 兜底；测试断言错误链且不建号/不审计 |
  | 代码规范 §8.1.3 | 通过 | 数据库/I/O 入口 ctx 首参（`service.go:211-214,260-273,311-347,1202-1320`），不存 context，无 Background/TODO |
  | 代码规范 §9.3 | 通过 | SQL 参数化（`service.go:1207,1233-1300`）；`:360-373` 校验租户/主体；`:907-961` 审计白名单；无硬编码密钥 |
  | 代码规范 §10.1.2 | 通过 | IDirectory/IQualificationStateWriter 为 admin 使用方小接口（`service.go:117-122,1162-1176`），生产/测试实现编译期断言 |
  | 测试规范 §2.3 | 通过 | AC-01/02/04/05 `service_test.go:673-883`、AC-06 `:1118-1203`、AC-09～14 `:1206-1956`、AC-18～21 `:886-1114`、AC-48 `:1960-2105`；拒绝断言无写入/无审计/无清绑定，10 顶层/31 子测试 PASS |
  | 测试规范 §5.1 | 通过 | 31 子测试含 `[BR-xx/AC-xx]`；受控时钟与确定 ID，公开入口驱动；`:1475-1521` 并发新事实；无真实时钟/Sleep |
  | 测试规范 §5.2 | 通过 | 仅进程内 serviceTestDirectory/serviceTestTx/serviceTestFake 与内存 SQLite（`service_test.go:211-446,2108-2378`），无真实外部服务 |
  | 测试规范 §5.3 | 通过 | 精确断言状态/代次/版本/动作/调用序列（`:1978-1998,1715-1723`）；拒绝断言副作用（`:1224-1227,1259-1262,2016-2046`）；helper 标 t.Helper，got/want |

- **复核结论**：`review-2-2` 独立复核通过；账号资格、资料同步、离职返聘、待归属、超管代次、幂等/陈旧证据及自动止损独立审计均满足；真实 MySQL/飞书、会话签发及待归属复核索引留给后续任务。

### Task 2.3: 实现拒旧凭证和恢复证据的业务安全门

**Files:**
- Create: `internal/module/admin/security.go`
- Test: `internal/module/admin/security_test.go`
- 路径来源：`design.md` §3.3 放置决议第 135、136 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §3.4.10
- 项目规范 §3.7.15
- 代码规范 §8.1.3
- 代码规范 §9.2.1
- 代码规范 §9.3
- 代码规范 §10.1.2
- 测试规范 §4.2.1
- 测试规范 §4.2.2
- 测试规范 §4.2.5
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 2.1 持久化安全代次和权威读写；模块 `ISecurityEvidence` 返回给定写端/实例集合的证明状态。
- Produces: 业务 `Admit` / `RequireFence`：只产生服务器内的请求栅栏和语义拒绝；供后续 IIngressGate 接入和会话、管理读写重验。

**关联：** `R-09`；`BR-19`；`AC-50`、`AC-51`、`AC-52`。

**依赖与前置条件：** 2.1 就绪。用替身先验证关闭与推进代次。Q-11 的可信生产证据没有确认时不接通自动开放；Q-09 只影响如何证明 OAuth 认证已跨过切换边界，不允许用换 Nonce 代替。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.3 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 匹配已校验防重放结果与 MySQL 代次；为服务入口、读快照和提交前重验提供同一规则。持久化未知切换的关闭边界，拒绝旧代次会话、旧签发声明和已入站的旧请求。 不把重新连通、Ping、空库标记或旧代次证明当作占用成功；替身必须能表示判据未知。
  - 模拟旧端状态、部分实例就绪、已切换但未核验资格、重入网及全证据有效；用屏障在受保护读/写、登录和刷新检查之间推进代次，断言落地副作用。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -race -count=10 -run '^Test_(Admit|RequireFence|RecoverSecurity)_' ./internal/module/admin`
  Expected: 断开或证据不全无业务放行；代次越过旧请求被拒，证据完整才可受理新登录；不依赖真实 Redis 拓扑。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/security.go internal/module/admin/security_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.3` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/security.go internal/module/admin/security_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 实现拒旧凭证和恢复证据的业务安全门" -- internal/module/admin/security.go internal/module/admin/security_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -race -count=10 -run '^Test_(Admit|RequireFence|RecoverSecurity)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/test-output.txt：退出码 0；16 个顶层测试各 10 次共 160 个顶层 PASS，含子测试共 700 个 PASS，0 FAIL，0 SKIP；CGO_ENABLED=1 且 PATH 含 D:/TDM-GCC-64/bin`、`internal/module/admin/security_test.go:627 Test_Admit_RejectsMalformedOrExpiredReceipts：[BR-19/AC-50] 作用域/Nonce/到期时间/写端证据缺失与到期边界拒绝，无栅栏、无提交`、`internal/module/admin/security_test.go:663 Test_Admit_MatchesMySQLGenerationAndIssuesServerFence：[BR-19/AC-50] 未关闭代次匹配签发只读栅栏；[BR-19/AC-52] 已关闭代次证据完整才签发当前代次栅栏`、`internal/module/admin/security_test.go:705 Test_Admit_UnknownWriterGenerationClosesGateAndRejects：[BR-19/AC-51] 写端代次不一致拒绝并持久化推进关闭代次、围栏旧证据；[BR-19/AC-50] 空账本上的不匹配不当作占用成功`、`internal/module/admin/security_test.go:761 Test_Admit_RequiresCurrentGenerationRecoveryEvidenceWhenClosed：[BR-19/AC-52] 写端缺失/旧代次、实例旧代次、未拒绝旧凭证、不能重新核验资格、无接流量实例、旧证据或空证据均拒绝；完整证据才允许`、`internal/module/admin/security_test.go:853 Test_RequireFence_MatchesTenantAndCurrentGeneration：[BR-19/AC-50] 同租户同代次同边界通过，缺栅栏/快照或状态不唯一拒绝；[BR-19/AC-51] 旧代次/跨租户/边界不同拒绝`、`internal/module/admin/security_test.go:912 Test_RequireFence_BarrierGenerationAdvanceInvalidatesInFlightBoundaries：[BR-19/AC-50] 屏障推进代次后受保护读、受保护写、登录与刷新检查均拒绝旧栅栏/旧会话且无副作用`、`internal/module/admin/security_test.go:1003 Test_RequireFence_RejectsOldSessionsAndOldLoginDeclarations：[BR-19/AC-51] 旧代次会话、切换前 OAuth 时间的登录声明被拒；[BR-19/AC-52] 提交重验证据不全拒绝；未关闭时按正常规则`、`internal/module/admin/security_test.go:1074 Test_RecoverSecurity_RequiresCompleteCurrentGenerationEvidence：[BR-19/AC-52] 写端缺失/旧代次、实例旧代次、未拒绝旧凭证、不能重新核验、无接流量实例等每种不完整保持关闭并告警；全证据匹配才开放`、`internal/module/admin/security_test.go:1185 Test_RecoverSecurity_RejectsIncompleteOrMalformedProof：[BR-19/AC-52] 未注入证据源、证据源报错、少返回已声明实例、返回未请求/重复主体、观测时间非法/未声明类型均保持关闭并告警且不写证据`、`internal/module/admin/security_test.go:1291 Test_RecoverSecurity_OpensNewLoginOnlyAfterAllInstancesRejoin：[BR-19/AC-52] 旧端状态→部分实例就绪→资格核验不全→全部实例重入当前代次证据完整后开放；随后边界验证新声明可受理、旧声明/旧会话/旧栅栏/旧写端证明被拒`、`internal/module/admin/security_test.go:1396 Test_RecoverSecurity_StaleProbeCannotCrossClosure：恢复探测期间新关闭推进代次时旧观测不覆盖新代次证据也不开放`、`internal/module/admin/security_test.go:1460 Test_RecoverSecurity_ConcurrentCloseAdvancesGenerationOnce：锁前屏障使两个关闭调用同时到达，仅一次推进代次`、`internal/module/admin/security_test.go:1522 Test_RecoverSecurity_ReplacesEvidenceWithGivenSubjectSet：恢复观测替换当前入网证据，集合外旧实例被移除`、`internal/module/admin/security_test.go:1559 Test_RecoverSecurity_NoClosureKeepsNormalRules：从未关闭按正常规则，不要求证据、不写库`、`internal/module/admin/security_test.go:1584 Test_RecoverSecurity_RejectsInvalidSubjectSet：空集合、重复、未声明类型、空白或超长主体标识在调用证据源前被拒`、`internal/module/admin/security_test.go:1630 Test_RecoverSecurity_SQLitePersistence：进程内 SQLite 验证状态/证据插入更新、重复恢复不重复、创建时间保留、过期期望不推进、集合外证据删除与围栏`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/package-test-output.txt：ok platform-admin/internal/module/admin；受影响包既有与新增测试全部通过`。
- **行为证据**：命令 `go vet -mod=readonly ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/vet-output.txt：无诊断输出`。
- **行为证据**：命令 `gofmt -l internal/module/admin/security.go internal/module/admin/security_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/gofmt-output.txt：空输出，两个手写 Go 文件均无列出路径`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/rulecheck-output.txt：rulecheck: 通过（修复导出测试方法文档注释后）`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/openspec-status.json：changeRoot 为 E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend，与派发资料一致`。
- **行为证据**：命令 `wsl.exe -d Ubuntu -- bash -lc 'export GIT_DIR=/mnt/e/project/src/refactor/.git/worktrees/refactor-gin-admin-backend GIT_WORK_TREE=/mnt/e/project/src/refactor-gin-admin-backend GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.autocrlf GIT_CONFIG_VALUE_0=true; cd /mnt/e/project/src/refactor-gin-admin-backend && python3 -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir openspec/changes/gin-admin-backend --task 2.3 --base 92fbc29a0c96859d950c9040ccb3b5af575b45ab --id-only'`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/snapshot-before.txt：tree:13f228179d2048fa8f95b28ca13841ebdec80034`、`.superpowers/sdd/gin-admin-backend/task-2.3/snapshot-after.txt：tree:13f228179d2048fa8f95b28ca13841ebdec80034；定向验证前后 ID 一致`。
- **行为证据**：命令 `wsl.exe -d Ubuntu -- bash -lc 'export GIT_DIR=/mnt/e/project/src/refactor/.git/worktrees/refactor-gin-admin-backend GIT_WORK_TREE=/mnt/e/project/src/refactor-gin-admin-backend GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.autocrlf GIT_CONFIG_VALUE_0=true; cd /mnt/e/project/src/refactor-gin-admin-backend && python3 -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend'`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/workflow-check.txt：Workflow structure check: OK；Implementation anchors not checked（不构成验收或独立复核）`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.3/git-status.txt：仅 ?? internal/module/admin/security.go 与 ?? internal/module/admin/security_test.go；未暂存、未提交`。
- **规范证据**：
  - 实现者：`implement-2-3`
  - 复核者：`review-2-3`
  - 复核候选：`tree:13f228179d2048fa8f95b28ca13841ebdec80034`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | `security.go:77-86` 模块内定义 ISecurityEvidence，事务与 SQL 原语留模块私有（`:812-916`）；仅测试侧替身（`security_test.go:112-355`），无跨模块表键访问 |
  | 项目规范 §3.4.8 | 通过 | 仅同包 `security.go`/`security_test.go` 两文件；业务规则、状态与私有 SQL 全在 admin（`security.go:190-252,363-421,429-489,620-724,812-916`） |
  | 项目规范 §3.4.9 | 通过 | 安全代次、关闭边界、旧凭证拒绝和恢复裁决均归 admin（`security.go:3-6,88-110,187-252,363-421,429-489,620-724`）；framework 只传不透明栅栏 |
  | 项目规范 §3.4.10 | 通过 | `SecurityFence` 字段不导出（`:63-69`），ISecurityEvidence 由模块定义；框架不读 admin 安全表/内部证据模型 |
  | 项目规范 §3.7.15 | 通过 | SecurityReceipt/SecurityFence 为 admin 边界类型，ISecurityEvidence 为模块自有端口，安全代次与恢复规则未移入 framework |
  | 代码规范 §8.1.3 | 通过 | 事务/I/O 入口 Admit（`:190-251`）、CloseSecurity（`:432-489`）、RecoverSecurity（`:624-724`）、SQL 原语（`:815-916`）均 ctx 首参，context 不入结构体 |
  | 代码规范 §9.2.1 | 通过 | 生产代码无共享可变状态；测试替身用 Mutex/atomic/channel 保护共享状态（`security_test.go:36-130,291-299,922-975`）；-race -count=10 通过 |
  | 代码规范 §9.3 | 通过 | 先校验状态/回执/主体 ID/恢复集合/证据观测（`security.go:145-185,423-427,539-618`）；SQL 全参数化并租户限定（`:833-914`），无硬编码密钥/拼接 |
  | 代码规范 §10.1.2 | 通过 | ISecurityEvidence 仅 Prove（`:77-86`），ISecurityStateWriter 仅实际调用的 4 个写原语（`:798-810`）；同包实现且编译期断言 |
  | 测试规范 §4.2.1 | 通过 | 并发窗口用 goroutine+channel 屏障（`security_test.go:910-999,1394-1518`）；未用 Sleep 猜时序，5 秒仅超时保护 |
  | 测试规范 §4.2.2 | 通过 | 拒绝无栅栏/无提交（`security_test.go:627-659,761-850`），旧栅栏/会话/声明在读写/登录/刷新被拒且无副作用（`:912-1070`），并发关闭仅推进一次（`:1460-1518`） |
  | 测试规范 §4.2.5 | 通过 | 独立复跑指定 `-race -count=10` 退出 0：16 顶层×10 共 160 PASS，含子测试 700 PASS，0 FAIL/SKIP；测试替身与 SQLite 均进程内，不证明真实 Redis/MySQL 拓扑或 EV-03 |
  | 测试规范 §5.2 | 通过 | 只替换租户事务开启器、部署证据输入和时钟（`security_test.go:112-355`）；SQLite 往返（`:1628-1768`）为内存适配器；保留被测入口，无真实外部服务 |
  | 测试规范 §5.3 | 通过 | 断言 *uerror.UError 错误码、状态/计数/时间/栅栏具体值（`security_test.go:600-614`）；got/want 失败信息；helper 使用 t.Helper |

- **复核结论**：`review-2-3` 独立复核通过；14 条绑定条款全部通过，安全代次/关闭边界/全部实例恢复证据与失败无副作用证据完整；真实 Redis/MySQL、HTTP 接入与 EV-03 留后续。

### Task 2.4: 实现声明消费、双 Token 轮换与会话查验

**Files:**
- Create: `internal/module/admin/session.go`
- Test: `internal/module/admin/session_test.go`
- 路径来源：`design.md` §3.3 放置决议第 133、134 行。

**规范条款：**
- 项目规范 §1.2
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §3.4.10
- 代码规范 §6.6.5
- 代码规范 §8.1.3
- 代码规范 §8.2.2
- 代码规范 §9.2.1
- 代码规范 §9.3
- 测试规范 §4.2.1
- 测试规范 §4.2.2
- 测试规范 §4.2.3
- 测试规范 §4.2.5
- 测试规范 §4.3
- 测试规范 §5.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 2.1–2.3 的权威存储、资格结果和安全栅栏；注入时钟和凭证材料保护依赖。
- Produces: 登录、认证、刷新、退出与成功活动记账入口（`Login` / `Authenticate` / `Refresh` / `Logout`）。内部分支保留可区分的原因；公开业务码使用 1.4 唯一枚举，由掌握语义的模块边界赋码，不自建同义常量。

**关联：** `R-04`、`R-05`、`R-06`、`R-09`；`BR-01`、`BR-02`、`BR-07`、`BR-08`、`BR-09`、`BR-10`、`BR-11`、`BR-19`；`AC-01`、`AC-02`、`AC-03`、`AC-05`、`AC-16`、`AC-17`、`AC-18`、`AC-19`、`AC-21`、`AC-23`、`AC-24`、`AC-25`、`AC-26`、`AC-27`、`AC-28`、`AC-29`、`AC-30`、`AC-50`、`AC-51`。

**依赖与前置条件：** 2.1、2.2、2.3 的对应入口就绪。已确认的会话期限和不复活行为可先用注入时钟；Q-09/Q-11 已按 design §2.4 冻结精确边缘、凭证封装、保留与版本根。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.4 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 以独立声明 ID 与新会话同事务完成消费；具备可信在职证据才签发。实现活动、到龄拒绝、吊销、超管资格代次、当前和历史刷新证明及同尝试结果取回，不刷新硬上限或扩大吊销范围。 对声明过期、跨租户和重复使用先拒绝；首次普通账号建号与留痕、消费声明与建立会话按设计共享相应提交边界。
  - 显式覆盖 AC-16/17 在 Authenticate 和 Refresh：到龄不更新活动、不吊销，恢复时重验代次和期限。Use-case 只给出实际未执行的可恢复过期；HTTP 映射和未知响应策略分别在 3.5 / 3.7 校验。 期限测试以确认精度检查紧邻边界的前、等于、后；不把失败、轮询、静默刷新或浏览器标记计作主动操作。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -race -count=10 -run '^Test_(Login|Authenticate|Refresh|Logout|RecordActivity)_' ./internal/module/admin`
  Expected: 核对并发唯一声明消费、三类期限、同尝试取回与不同尝试竞争、重用吊销范围、停用恢复及禁止的活动记录或签发。
  Run: `go test -mod=readonly -run '^$' -bench '^Benchmark_Refresh$' -benchmem ./internal/module/admin`
  Expected: 记录受测轮换路径的替身基线，不据此断言真实存储性能。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/session.go internal/module/admin/session_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.4` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/session.go internal/module/admin/session_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 实现声明消费、双 Token 轮换与会话查验" -- internal/module/admin/session.go internal/module/admin/session_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -race -count=10 -run '^Test_(Login|Authenticate|Refresh|Logout|RecordActivity)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/test-output.txt：退出码 0；25 个顶层测试各 10 次共 250 顶层 PASS，含子测试共 1100 PASS，0 FAIL，0 SKIP；CGO_ENABLED=1 且 PATH 含 D:/TDM-GCC-64/bin。`、`internal/module/admin/session_test.go:1054 Test_Login_FirstLoginPersistsAccountAuditSessionAndConsumption：[BR-01/AC-01] 首次登录建号/资料/审计、会话与消费同事务及摘要断言。`、`internal/module/admin/session_test.go:1224 Test_Login_DuplicateDeclarationRejectedBeforeQualification：[BR-01/AC-03] 重复声明先拒绝不查资格，并发同登录结果只建一条会话。`、`internal/module/admin/session_test.go:1461 Test_Authenticate_ValidAndAccessWindowBoundaries：[BR-09/AC-23] Access 窗口前 1 微秒允许、等于及之后 TOKEN_EXPIRED 且无副作用。`、`internal/module/admin/session_test.go:1519 Test_Authenticate_IdleAndAbsoluteHardLimits：[BR-09/AC-24] 闲置与 [BR-09/AC-25] 绝对上限前/相等/后边界，验证硬上限不伪造 TOKEN_EXPIRED。`、`internal/module/admin/session_test.go:1624 Test_Authenticate_QualificationStalenessRecovery：[BR-07/AC-16] 到龄暂拒及 [BR-07/AC-17] 恢复后仍重验期限/吊销。`、`internal/module/admin/session_test.go:1789 Test_Authenticate_SuperAdminPrivilegeGenerationAndRefresh：[BR-08/AC-19] 暂挂恢复、UNAVAILABLE 期间新登录恢复后不升权；[BR-08/AC-21] 新授予旧会话及刷新不升权。`、`internal/module/admin/session_test.go:2034 Test_Refresh_SameAttemptRetryWithinWindowAndBoundary：[BR-10/AC-28] 同尝试取回不轮换及 [BR-10/AC-30] 3 秒边界重用吊销。`、`internal/module/admin/session_test.go:2088 Test_Refresh_WindowCompetingAttemptRejectedWithoutRevocation：[BR-10/AC-29] 窗口内不同尝试仅拒绝记告警不吊销。`、`internal/module/admin/session_test.go:2128 Test_Refresh_ConcurrentSameAndCompetingAttempts：真实 goroutine+通道屏障的同尝试并发取回与不同尝试并发竞争，验证恰好一次轮换/预期拒绝/无非法副作用。`、`internal/module/admin/session_test.go:2296 Test_Refresh_ReuseRevokesOnlyCorrespondingSession：[BR-10/AC-30] 重用吊销范围仅所属会话。`、`internal/module/admin/session_test.go:2646 Test_Refresh_InvalidInputsAndProtectionFailures：未知合法随机 Refresh 凭证 INVALID_CREDENTIAL 且不误判重用不告警不变更；封装/解封失败原子性。`、`internal/module/admin/session_test.go:2755 Test_Logout_RevokesOnlyCurrentSession：[BR-09/AC-27] 仅当前会话失效；:2861/:2954 覆盖 [BR-09/AC-26] 成功交互记账与失败/非交互不记账；:3246 SQLite GORM 往返。`。
- **行为证据**：命令 `go test -mod=readonly -run '^$' -bench '^Benchmark_Refresh$' -benchmem ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/benchmark-output.txt：退出码 0；Benchmark_Refresh-28 188625 次，6915 ns/op，9208 B/op，91 allocs/op，28 cpus/gomaxprocs，go1.27.4 windows/amd64，Intel(R) Core(TM) i7-14700F。`、`.superpowers/sdd/gin-admin-backend/task-2.4/environment.txt：实际主机为 Windows 11 家庭版 22631、CHINAMI-OL6OHAI、Manufacturer=edianyun、HypervisorPresent=True、20 核 28 逻辑 CPU i7-14700F、68.5GB 内存；无容器环境变量/无可用 Docker daemon；非容器、虚拟化、可能共享开发主机且未作独占隔离，无法从 guest 证实是否共享物理机。`、`internal/module/admin/session_test.go:3349 Benchmark_Refresh：进程内会话/事务替身上的成功轮换路径基线；只作观测，不外推真实存储性能。`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/package-test-output.txt：ok platform-admin/internal/module/admin 0.049s。`。
- **行为证据**：命令 `go test -mod=readonly -race -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/race-package-output.txt：ok platform-admin/internal/module/admin 1.441s（CGO_ENABLED=1）。`。
- **行为证据**：命令 `go vet -mod=readonly ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/vet-output.txt：无输出，退出码 0。`。
- **行为证据**：命令 `gofmt -l internal/module/admin/session.go internal/module/admin/session_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/gofmt-output.txt：无列出路径。`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/rulecheck-output.txt：rulecheck: 通过。`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/workflow-check.txt：Workflow structure check: OK；Implementation anchors not checked。用捆绑 Python 执行。`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/openspec-status.json：changeRoot=E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend。`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir openspec/changes/gin-admin-backend --task 2.4 --base bcb1ce5d0bb4301988665b22833ee2c367e813ac --id-only`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/snapshot-before.txt 与 snapshot-after.txt 均为 tree:eb28e77c1324726e15cc1847980bb5dd9a50c1bc；前后一致。`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.4/git-status.txt：仅 ?? internal/module/admin/session.go 与 ?? internal/module/admin/session_test.go 为本实现者新增；另有主执行者回填的 M openspec/changes/gin-admin-backend/tasks.md；head.txt 记录 HEAD=bcb1ce5d0bb4301988665b22833ee2c367e813ac。`。
- **规范证据**：
  - 实现者：`implement-2-4`
  - 复核者：`review-2-4`
  - 复核候选：`tree:eb28e77c1324726e15cc1847980bb5dd9a50c1bc`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.2 | 通过 | 失败码取 `pb.ErrorCode_*`（`session.go:247,253,588,842,934`），无自建同义码；`TOKEN_EXPIRED` 仅可恢复未执行时（`:584-589`） |
  | 项目规范 §1.4 | 通过 | 会话/消费/历史/重试表与行转换均在 admin 私有（`session.go:1205-1525`）；接口由使用方定义（`:56-91,1205-1226`）；替身仅测试 |
  | 项目规范 §3.4.8 | 通过 | 仅同包 `session.go`/`session_test.go`；无 init/跨模块私有实现；SQL/表名常量均在 admin（`:50-54,1225-1525`） |
  | 项目规范 §3.4.9 | 通过 | 签发/轮换/吊销/活动规则归 admin（`:353-1201`）；framework/shared 不持权威状态 |
  | 项目规范 §3.4.10 | 通过 | 对外仅最小身份结果 `AuthenticatedSession`（`:118-126`）与必要凭证；无跨模块表键访问 |
  | 代码规范 §6.6.5 | 通过 | 无自动重试，commit 结果未知不重试由 store 保证；错误用 `%w` 保留原因 |
  | 代码规范 §8.1.3 | 通过 | I/O 入口 ctx 首参：Login:353/Authenticate:564/Refresh:754/Logout:1117/RecordActivity:1155 及 ledger；不存 context |
  | 代码规范 §8.2.2 | 通过 | 30m/24h/7d/3s/15m/60s/5s、表名、吊销原因均命名常量（`:27-54`），业务判断无魔法数 |
  | 代码规范 §9.2.1 | 通过 | 服务构造后只读，并发测试通道同步；`-race -count=10` 250 顶层/1100 PASS，0 FAIL/SKIP |
  | 代码规范 §9.3 | 通过 | ledger SQL 全 `?` 参数绑定（`:1357-1525`）；仅存摘要（`:229-233`）；输入校验（`:213-244`），无硬编码密钥 |
  | 测试规范 §4.2.1 | 通过 | Login 并发（`session_test.go:1244-1298`）与 Refresh 同/不同尝试并发（`:2128-2293`）用 goroutine+屏障，无 Sleep 猜时序 |
  | 测试规范 §4.2.2 | 通过 | 并发断言 1 成功/1 拒绝、仅 1 次轮换和 seal、无非法吊销/告警（`:2169-2200,2248-2291`）；拒绝无副作用断言保留 |
  | 测试规范 §4.2.3 | 通过 | 真实 withTenantTx/withTenantReadSnapshot 经 fake 执行；SQLite GORM 往返 `:3246`；未声称替身证明 MySQL 行锁/约束 |
  | 测试规范 §4.2.5 | 通过 | 独立复跑 `-race -count=10`：25 顶层×10=250 PASS，含子测试 1100 PASS，0 FAIL/SKIP |
  | 测试规范 §4.3 | 通过 | `Benchmark_Refresh`（`:3349`）按 b.N/预热/ResetTimer/ReportAllocs/GOMAXPROCS；`environment.txt` 补容器及共享环境记录 |
  | 测试规范 §5.1 | 通过 | 新增 UNAVAILABLE 期间登录恢复不升权 `:1871-1918`、合法未知 Refresh 凭证 `:2670-2693`、并发取回/竞争 `:2128-2293`；原边界/时钟/表驱动保留 |
  | 测试规范 §5.3 | 通过 | 具体错误码（`:936-952`）、proto.Equal、计数断言、got/want、helper t.Helper；新增用例断言状态/告警/凭证 |

- **复核结论**：`review-2-4` 第 1 轮复审通过；超管暂挂期间新会话不升权、环境证据、合法未知 Refresh 凭证及 Refresh 并发覆盖均已闭环。

### Task 2.5: 复核在职与超管资格的时限和部分失败

**Files:**
- Create: `internal/module/admin/review.go`
- Test: `internal/module/admin/review_test.go`
- 路径来源：`design.md` §3.3 放置决议第 139、140 行。

**规范条款：**
- 项目规范 §1.3
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 代码规范 §6.6.4
- 代码规范 §8.1.3
- 代码规范 §9.1.1
- 代码规范 §9.1.3
- 代码规范 §9.2.3
- 测试规范 §4.2.1
- 测试规范 §4.2.4
- 测试规范 §4.2.5
- 测试规范 §4.3
- 测试规范 §5.1
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 2.1 的候选索引和工作租约、2.2 的 `IDirectory` 与权威合并；与 2.4 的会话新鲜度路径协同验证。
- Produces: `RecheckBatch` 和支持取消/停止的复核循环；组合根随 admin 组件托管。

**关联：** `R-05`、`R-10`；`BR-05`、`BR-06`、`BR-07`、`BR-08`；`AC-14`、`AC-15`、`AC-16`、`AC-17`、`AC-18`、`AC-19`、`AC-20`、`AC-21`。

**依赖与前置条件：** 2.1、2.2 就绪；和会话路径协同验证时需 2.4。替身批次可先测，不等待真实飞书。Q-10 提供生产预算与批次租约参数；Q-08/Q-11 已按 design §2.4–2.5 保守冻结。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.5 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 按会话索引按员工去重，保留暂拒和待归属重查；一次失败不丢整批。分配并隔离批次预算、观察从事实首次可查到生效的时延；取消和租约接管不丢处理进度，过时证据不覆盖新判定。
  - 用模拟时钟覆盖典型和 500 人、漏送、部分查询失败、重复/超时接管以及资格撤销与普通会话能力的对照；记录进程内调度基线。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -race -count=10 -run '^Test_(RecheckBatch|RecheckLoop)_' ./internal/module/admin`
  Expected: 断言单员工去重，按首次可查时点计时，确认两类撤权上限、暂拒未出队及取消释放资源。
  Run: `go test -mod=readonly -run '^$' -bench '^Benchmark_RecheckBatch$' -benchmem ./internal/module/admin`
  Expected: 记录含批次与替身的基线，不把它当真实飞书或多实例容量。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/review.go internal/module/admin/review_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.5` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/review.go internal/module/admin/review_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 复核在职与超管资格的时限和部分失败" -- internal/module/admin/review.go internal/module/admin/review_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -race -count=10 -run '^Test_(RecheckBatch|RecheckLoop)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/test-output.txt：退出码 0；24 个顶层测试 × 10 共 240 顶层 PASS，含子测试 580 PASS，0 FAIL，0 SKIP；CGO_ENABLED=1 且 PATH 含 D:/TDM-GCC-64/bin。`、`internal/module/admin/review_test.go:811 Test_RecheckBatch_DeduplicatesEmployeesAndAppliesEvidence：[BR-07/AC-15] 同一员工双会话仅查询一次；离职推进账号代次并使旧会话 INVALID_CREDENTIAL；在职刷新 LastVerifiedAt。`、`internal/module/admin/review_test.go:895 Test_RecheckBatch_PendingAttributionRemainsReviewableAfterRevoke：[BR-06/BR-07/AC-14/AC-15] 待归属后 SESSION 工作项移除但 PENDING_ATTRIBUTION 保留并再次查询；旧通知解除待归属保留绑定。`、`internal/module/admin/review_test.go:989 Test_RecheckBatch_TemporarilyRejectedEmployeeStaysInReview：[BR-07/AC-16/AC-17] 3 次查询失败暂拒（QUALIFICATION_UNAVAILABLE）不吊销不改代次、工作项保留；恢复后原会话校验通过。`、`internal/module/admin/review_test.go:1054 Test_RecheckBatch_DepartureDeadlineFromFirstVisible：[BR-07/AC-15] 首次可查离职当次即生效，时延为 0（不超过 15 分钟，不按首次查询重新计时）。`、`internal/module/admin/review_test.go:1111 Test_RecheckBatch_SuperAdminRevocationDeadlineKeepsOrdinarySession：[BR-08/AC-20/AC-21] 超管明确撤销 15 分钟内生效、代次+1、移除内置组，账号代次不变、原会话仍有效、普通权限保留。`、`internal/module/admin/review_test.go:1196 Test_RecheckBatch_SuperAdminUnavailableAndRecovery：[BR-08/AC-18/AC-19] 超管暂不可查仅暂停特权并保留绑定/会话/普通权限，重新确认 ELIGIBLE 后原会话恢复。`、`internal/module/admin/review_test.go:1272 Test_RecheckBatch_PartialFailureKeepsOthersAndRetries：[BR-07/AC-15] 单员工失败 3 次后其余在职/离职员工照常生效；失败工作项保留且下批成功重试。`、`internal/module/admin/review_test.go:1348 Test_RecheckBatch_LeaseTakeoverAndStaleEvidence：[BR-07/AC-15] 租约过期后 B 接管生效、A 旧结果不覆盖；依据版本过时返回 Stale 且不覆盖较新判定。`、`internal/module/admin/review_test.go:1455 Test_RecheckBatch_ConcurrentWorkersClaimOnce：[BR-07/AC-15] 两个实例并发时一个认领、一个 Claimed=0；目录总查询 2 次、每员工证据版本只推进一次、无残留租约。`、`internal/module/admin/review_test.go:1517 Test_RecheckBatch_CancellationReleasesLeases：[BR-07/AC-15] 取消返回 context.Canceled、不应用证据、释放租约，后续批次正常处理。`、`internal/module/admin/review_test.go:1577 Test_RecheckBatch_BatchBudgetIsolation：[BR-07/AC-15] 3 名员工 BatchSize=1、Budget=99s 临界最坏队列恰好通过且单次 RecheckBatch 内部连续 3 批；4 名员工最坏 132s 超过 99s 在认领前拒绝且无目录查询、无状态变化、无租约。`、`internal/module/admin/review_test.go:1672 Test_RecheckBatch_500EmployeesWithinRevocationDeadline：[BR-07/AC-15] 500 员工×2 会话按员工去重总查询 500 次；单次 RecheckBatch 内部 5 批共 450s 小于 9 分钟 Budget；50 名离职者在首次可查后 15 分钟内生效。`、`internal/module/admin/review_test.go:1771 Test_RecheckBatch_QueryTimeout：[BR-07/AC-15] 单次查询 30ms 超时（context.DeadlineExceeded）在预算内记 Failed、不计成功、不刷新核验时间并释放租约。`、`internal/module/admin/review_test.go:1809 Test_RecheckBatch_RejectsUnsafeParameters：表驱动覆盖 TenantKey 空/空白、InstanceID 空/空白/控制字符/过长、LeaseDuration 零/负/不长于 BatchTimeout、DueAfter 零/负、PersistenceBudget 零/负、满批最坏耗时超过 batch_timeout、15 分钟窗口超 1 纳秒、ReviewOptions 的 BatchSize/BatchTimeout/QueryTimeout/RetryLimit/RetryInterval/Budget 非法值与重试预算上限，并验证 15 分钟窗口恰好等于上限、满批最坏耗时恰好等于 batch_timeout 的合法临界。`、`internal/module/admin/review_test.go:1920 Test_RecheckBatch_WorkItemSQLitePersistence：进程内 SQLite GORM 往返验证工作项插入、租约更新、清空租约与删除。`、`internal/module/admin/review_test.go:2047 Test_RecheckLoop_RejectsIntervalThatBreaksDeadline：轮询间隔与复核窗口之和超过 15 分钟时拒绝装配。`、`internal/module/admin/review_test.go:2061 Test_RecheckLoop_StartStopCancelsInFlightBatchAndIsIdempotent：停止取消在途协程、Stop 幂等、停止后禁止再 Start。`、`internal/module/admin/review_test.go:2102 Test_RecheckLoop_CancelViaContextStops：Run 的父上下文取消后退出并返回 nil。`、`internal/module/admin/review_test.go:2128 Test_RecheckLoop_DrainsBacklogWithoutWaiting：积压数大于 0 时连续取批，空批后才按注入间隔等待。`、`internal/module/admin/review_test.go:2173 Test_RecheckLoop_SurfacesBatchErrorOnStop：批次级错误与失败次数经 Stop 返回值报告并保留 errors.Is 原因链。`、`internal/module/admin/review_test.go:2216 Test_RecheckLoop_SurfacesItemFailureOnStop：结果中的员工级失败也经 Stop 返回值报告。`、`internal/module/admin/review_test.go:2308 Test_RecheckBatch_RetryWaitUsesInjectedBudget：[BR-07/AC-15] 重试间隔由注入等待消耗、按 RetryLimit 停止并释放租约，失败不刷新核验时间。`、`internal/module/admin/review_test.go:2358 Test_RecheckBatch_500PersonSlowDirectoryRejectsWorstCase：[BR-07/AC-15] 500 人、BatchSize=100、每员工 2s 的满批/整轮最坏耗时超过 15 分钟且超过 Budget 时在认领前拒绝，目录 0 次查询、0 应用、时钟不推进、工作项事务回滚。`、`internal/module/admin/review_test.go:2413 Test_RecheckBatch_HardCutsWhenPersistenceExceedsReserve：[BR-07/AC-15] 写事务钩子模拟锁等待/落库越过 PersistenceBudget 后硬截断：首名 Applied，后续 Skipped 且 BudgetExhausted=true，返回 errReviewBudgetExhausted，后续员工核验时间/证据版本不变，无残留租约。`。
- **行为证据**：命令 `go test -mod=readonly -run '^$' -bench '^Benchmark_RecheckBatch$' -benchmem ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/benchmark-output.txt：退出码 0；Benchmark_RecheckBatch-28 14 次，118968421 ns/op，56382577 B/op，93804 allocs/op，28 cpus/gomaxprocs，CPU Intel(R) Core(TM) i7-14700F，go1.27.4 windows/amd64。`、`internal/module/admin/review_test.go:2258 Benchmark_RecheckBatch：预热后 ResetTimer、ReportAllocs、GOMAXPROCS/NumCPU 指标；200 名员工各 2 条会话，进程内事务替身与合成通讯录替身返回空证据以保持稳定无副作用；仅记录进程内调度基线，不外推真实飞书或多实例容量。`、`.superpowers/sdd/gin-admin-backend/task-2.5/environment.txt：Windows 11 家庭版 22631、go1.27.4、CGO_ENABLED=1 与 D:/TDM-GCC-64/bin（TDM gcc 10.3.0）、i7-14700F、28 逻辑处理器、68,553,486,336 bytes 内存；HypervisorPresent=True、Manufacturer=edianyun；无容器环境变量/容器标记、未发现运行中 dockerd/docker；是否共享机器/宿主机无法从 guest 证实，未验证。`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/package-test-output.txt：ok platform-admin/internal/module/admin 1.640s。`。
- **行为证据**：命令 `go vet ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/vet-output.txt：文件已生成、长度 0（无输出），退出码 0。`。
- **行为证据**：命令 `gofmt -l internal/module/admin/review.go internal/module/admin/review_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/gofmt-output.txt：文件已生成、长度 0（空输出），两个手写 Go 文件均无列出路径。`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/rulecheck-output.txt：rulecheck: 通过。`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/workflow-check.txt：Workflow structure check: OK（Implementation anchors not checked，不构成验收或独立复核）；使用捆绑 Python C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe 运行。`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/openspec-status.json：changeRoot=E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend，与派发资料一致。`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend --task 2.5 --base 5abf27244a1973564d4c8a90dbff4811d2808023 --id-only`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/snapshot-before.txt 与 snapshot-after.txt：两次均输出 tree:57658cda128319742546c7d50e9c25f281399d96。`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.5/git-status.txt：M openspec/changes/gin-admin-backend/tasks.md（主执行者上一轮 prepare-review 的旧候选证据回填，本实现者未触碰）与 ?? internal/module/admin/review.go、?? internal/module/admin/review_test.go；本实现者未暂存、未提交、未勾选，未改其他任务文件。`。
- **规范证据**：
  - 实现者：`implement-2-5`
  - 复核者：`review-2-5`
  - 复核候选：`tree:57658cda128319742546c7d50e9c25f281399d96`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.3 | 通过 | `review.go:1316-1352,1441-1504,1536-1539` ReviewLoop 实现 Start/Stop 契约及编译期断言；仅 Start 启动受 cancel 控制协程，无 init/全局注册 |
  | 项目规范 §1.4 | 通过 | `review.go:210-218,1222-1291` IReviewWorkStore 与模块内 gorm 原语只用 admin_review_work_items/pb 且参数化；仅测试替身，无跨模块/框架依赖 |
  | 项目规范 §3.4.8 | 通过 | 仅同包 review.go/review_test.go；复核调度与工作项原语均在 admin，按职责分文件，不访问其他模块表或私有实现 |
  | 项目规范 §3.4.9 | 通过 | `review.go:1-6,230-258,969-1034` 持续复核/时限/租约归 admin，复用模块资格合并与权威事务 |
  | 代码规范 §6.6.4 | 通过 | `review.go:346-407,1411-1426,1483-1495` 批次/清理/条目错误经返回值/errors.Join/Stop 返回，保留 `%w`；协程 recover 写 terminalErr（`:1354-1398`） |
  | 代码规范 §8.1.3 | 通过 | `review.go:346,646,705,746` 等 I/O 入口 ctx 首参；context 不入结构体；Apply/收尾派生带期限 ctx（`:596-628`） |
  | 代码规范 §9.1.1 | 通过 | `review.go:1332-1352` 唯一后台协程由 Stop cancel 控制，run 循环查 ctx（`:1354-1380`），Run 父 ctx（`:1497-1504`）；用例 `review_test.go:2061-2126` |
  | 代码规范 §9.1.3 | 通过 | `review.go:1354-1361` run 入口 defer recover，ERROR 日志+debug.Stack，并写 terminalErr |
  | 代码规范 §9.2.3 | 通过 | done 由发送方 defer close（`:1355`），Stop select done/ctx（`:1463-1474`），reviewWait select ctx/timer（`:1429-1438`）；测试通道单次 close/Once/屏障 |
  | 测试规范 §4.2.1 | 通过 | `review_test.go:1348-1493,1455-1515,1517-1573,2047-2126` goroutine+通道屏障/sync.Once 制造接管、并发认领、取消；无 Sleep 猜时序 |
  | 测试规范 §4.2.4 | 通过 | `review_test.go:1517-1573,1771-1806,2061-2126` 断言 context.Canceled/DeadlineExceeded、不应用证据、释放租约、协程退出 |
  | 测试规范 §4.2.5 | 通过 | 独立复跑 `-race -count=10` 退出 0；24 顶层×10=240 PASS、580 子 PASS、0 FAIL/SKIP；全包测试通过 |
  | 测试规范 §4.3 | 通过 | `review_test.go:2258-2305` b.N/预热/ResetTimer/ReportAllocs/GOMAXPROCS；benchmark 与 environment.txt 含 CPU/内存/容器及共享宿主机未验证记录 |
  | 测试规范 §5.1 | 通过 | 31 项表驱动（`:1809-1917`）覆盖非法参数与合法临界；`:2358-2409` 500 人 2s 慢目录拒绝、`:2413-2468` 持久化越界硬截断、`:1577-1669` 总预算临界/拒绝；暂拒/待归属/部分失败/撤销恢复保留 |
  | 测试规范 §5.2 | 通过 | 只替换 reviewTestDirectory、时钟、事务替身与注入等待（`review_test.go:148-481,564-611`）；无真实 DB/Redis/HTTP，SQLite 为进程内往返 |
  | 测试规范 §5.3 | 通过 | 断言具体错误码/状态/代次/LastVerifiedAt/租约计数（`:1551-1572,1654-1667,2392-2408,2444-2465`）；拒绝无副作用；t.Helper 与 got/want helper |

- **复核结论**：`review-2-5` 第 1 轮复审通过；总预算/逐员工硬截止、500 人慢目录、环境证据与覆盖缺口均闭环；真实 MySQL/多实例/飞书及 Q-10 参数仍属未验证边界。

### Task 2.6: 计算有效权限并划定操作范围

**Files:**
- Create: `internal/module/admin/permissions.go`
- Test: `internal/module/admin/permissions_test.go`
- 路径来源：`design.md` §3.3 放置决议第 141、142 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §3.4.10
- 代码规范 §3.1.6
- 代码规范 §8.2.2
- 代码规范 §9.3
- 测试规范 §2.3
- 测试规范 §5.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 权威账户、启用组、成员和委派信息，以及当前会话记录的超管资格。
- Produces: `ResolvePermissions` 和写入使用的授权判定；七项标识、超管与各组授权边界独立于 Gin 注册路由。

**关联：** `R-07`；`BR-03`、`BR-08`、`BR-12`、`BR-13`、`BR-14`、`BR-15`、`BR-16`；`AC-18`、`AC-19`、`AC-21`、`AC-22`、`AC-33`、`AC-34`、`AC-35`、`AC-41`、`AC-42`、`AC-44`。

**依赖与前置条件：** 先用内存状态验证确定规则；实际调用由 2.4 及 2.7 接入。Q-12 的不可用目标、人工防锁死计数和委派对象未定分支不得硬编码或对外放行。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.6 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 实现启用组并集、当前会话内置组、增删组差集和当前委派范围的判定。不要把有委派资格等同于获得组权限，不按路由字符串或展示名推断业务授权。
  - 用表驱动对照目标状态、本人、内置组、角色项与成员范围；只锚定已确认的保护规则和授权结果。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(ResolvePermissions|AuthorizeMutation)_' ./internal/module/admin`
  Expected: 相同权限的剩余贡献、旧会话的超管约束、差集和拒绝结果均可观察；待定分支未被默认为业务规则。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/permissions.go internal/module/admin/permissions_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.6` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/permissions.go internal/module/admin/permissions_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 计算有效权限并划定操作范围" -- internal/module/admin/permissions.go internal/module/admin/permissions_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(ResolvePermissions|AuthorizeMutation)_' ./internal/module/admin`；退出码 0；证据位置 `internal/module/admin/permissions_test.go:251 Test_ResolvePermissions_EffectiveSet：启用组并集与停用组退出后剩余贡献、当前会话内置组资格和委派不授权`、`internal/module/admin/permissions_test.go:587 Test_AuthorizeMutation_Bindings：绑定差集、逐变动组委派、自绑/超管目标、人工禁用与停用组边界`、`internal/module/admin/permissions_test.go:885 Test_AuthorizeMutation_AccountStates：账号目标范围、启用资格、最后一位有效超管拒绝与仍有其他有效超管放行`、`internal/module/admin/permissions_test.go:1109 Test_AuthorizeMutation_RoleGroups：新建/复制权限覆盖、编辑改前改后覆盖与自绑、成员绑定额外分配权限和委派、删除/内置保护`、`internal/module/admin/permissions_test.go:1630 Test_AuthorizeMutation_Delegates：仅有效超管可维护名单、保留/移除既有对象与新增资格待定拒绝`、`internal/module/admin/permissions_test.go:1765 Test_AuthorizeMutation_RequiresActiveActor：缺失或非启用操作人与未知变更拒绝`、`internal/module/admin/permissions_test.go:774、794、997、1059、1698、1714：Q-12 不可用目标、暂停超管计数与新增委派对象分支均拒绝而非默认授权`、`internal/module/admin/permissions.go:126 ResolvePermissions；:253 AuthorizeMutation：纯读取实现与各变更类型授权入口`、`.superpowers/sdd/gin-admin-backend/task-2.6/test-output.txt：实际输出 6 个顶层测试与 91 个子测试 PASS、0 SKIP、退出码 0`。
- **行为证据**：命令 `gofmt -l internal/module/admin/permissions.go internal/module/admin/permissions_test.go`；退出码 0；证据位置 `两个手写 Go 文件均无列出路径，gofmt 检查通过`。
- **行为证据**：命令 `go vet ./internal/module/admin`；退出码 0；证据位置 `受影响包静态检查通过，无诊断输出`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `受影响包全部测试通过，包括既有的 options_test.go；输出 ok platform-admin/internal/module/admin`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `rulecheck: 通过；导出声明文档注释、结构体字段注释与 gofmt 检查通过`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `changeRoot 为 E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend，与派发资料一致`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `使用 DSH bundled Python 3.12.14 运行；输出 Workflow structure check: OK；未检查 implementation anchors，不构成验收或独立复核`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir "E:\project\src\refactor-gin-admin-backend\openspec\changes\gin-admin-backend" --task 2.6 --base d7abb76f0bb58a378fb98faa29a8fe7eb2dfa18f --id-only`；退出码 0；证据位置 `使用 DSH bundled Python 3.12.14 运行；定向验证前输出 tree:0e01077b98473c6bbbee91c8f96d2689ca0a1972，定向验证后再次输出同一候选；固定 base d7abb76f0bb58a378fb98faa29a8fe7eb2dfa18f`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `仅显示 ?? internal/module/admin/permissions.go 与 ?? internal/module/admin/permissions_test.go；未暂存、未提交、未修改其他任务文件`。
- **规范证据**：
  - 实现者：`implement-2-6`
  - 复核者：`review-2-6`
  - 复核候选：`tree:0e01077b98473c6bbbee91c8f96d2689ca0a1972`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | `permissions.go:1,109-121,126-150,253-289` 为 admin 模块内纯内存权限/授权判定，无其他模块表键或框架持久化模型访问 |
  | 项目规范 §3.4.8 | 通过 | 标识/模型、有效权限、统一授权入口、分类裁决与私有辅助分别位于 `permissions.go:6-121,123-150,250-289,291-622,624-735`；测试同包 `permissions_test.go:1`；无 import、无 init、未引用其他模块私有实现 |
  | 项目规范 §3.4.9 | 通过 | 仅消费已核验账户/组/成员/委派快照与当前会话资格（`permissions.go:109-121,261-269`），不依据 Gin 路由或展示名（`3-4,133-148`） |
  | 项目规范 §3.4.10 | 通过 | 只暴露决策输入值类型与 `PermissionSet`/`MutationDecision`（`permissions.go:109-121,237-241`），无内部持久化模型/表键，无 framework 或其他模块依赖 |
  | 代码规范 §3.1.6 | 通过 | 导出类型、常量、函数与字段均有文档说明（`permissions.go:6-7,26-27,67-68,79-121,152-241`）；`rulecheck` 退出 0 |
  | 代码规范 §8.2.2 | 通过 | 权限、状态、变更类型、拒绝原因均为命名常量（`permissions.go:9-24,70-77,155-170,188-235`）；分支比较常量/布尔值，无业务魔法值 |
  | 代码规范 §9.3 | 通过 | 无 SQL/密钥；nil 请求、操作人、未知 Kind、目标/组存在性、未识别状态、增删重叠与停用/内置保护均先校验（`permissions.go:258-311,392-449,509-622`），拒绝不产生变更 |
  | 测试规范 §2.3 | 通过 | 6 个顶层测试 91 个子测试覆盖 `ResolvePermissions` 与 `AuthorizeMutation` 的允许/拒绝路径（`permissions_test.go:251,587,885,1109,1630,1765`）；AC-18/19/21/22/33/34/35/41/42/44 均有对应子用例，22 个拒绝常量均被引用 |
  | 测试规范 §5.1 | 通过 | 表驱动、中文 name、t.Run；子测试含 `[BR-xx/AC-xx]`，Q-12 子用例含 `[Q-12]`；覆盖空集、多组、停用组、人工禁用、缺失对象、未知状态，无真实 I/O/时钟/随机，公开入口构造前置状态 |
  | 测试规范 §5.3 | 通过 | 精确断言权限集合或 `Allowed+Reason`（`permissions_test.go:43-76`）；每例拒绝前后比较输入状态未变（`:579-581,877-879`）；helper 标 `t.Helper`，失败信息含 got/want 及 session/state/request |

- **复核结论**：`review-2-6` 独立复核通过；有效权限、授权范围与 Q-12 待定分支均符合任务约定，未测的 HTTP/事务/持久化边界留给后续任务。

### Task 2.7: 在生效边界执行账号与角色管理写入

**Files:**
- Create: `internal/module/admin/mutations.go`
- Test: `internal/module/admin/mutations_test.go`
- 路径来源：`design.md` §3.3 放置决议第 143、144 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §4.3
- 代码规范 §6.4.3
- 代码规范 §6.6.5
- 代码规范 §8.1.3
- 代码规范 §9.2.2
- 代码规范 §9.3
- 测试规范 §4.2.1
- 测试规范 §4.2.2
- 测试规范 §4.2.3
- 测试规范 §4.2.5
- 测试规范 §5.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 2.1 事务和审计、2.2 资格事实、2.3 栅栏、2.4 会话时限与 2.6 实时授权。
- Produces: `SetAccountEnabled`、`ReplaceBindings`、新建/复制/编辑/启停/删除组与替换权限项/名单的管理用例。

**关联：** `R-04`、`R-07`、`R-08`；`BR-03`、`BR-07`、`BR-08`、`BR-11`、`BR-12`、`BR-13`、`BR-14`、`BR-15`、`BR-16`、`BR-17`、`BR-18`、`BR-19`；`AC-07`、`AC-08`、`AC-16`、`AC-17`、`AC-22`、`AC-23`、`AC-34`、`AC-35`、`AC-36`、`AC-37`、`AC-38`、`AC-39`、`AC-40`、`AC-41`、`AC-42`、`AC-43`、`AC-44`、`AC-45`、`AC-46`、`AC-47`。

**依赖与前置条件：** 2.1–2.4、2.6 的接口可用。仅 Q-12 命中的人工绑定、计数和名单分支待需求方确认；Q-13 仅影响审计内容，不能放松人工同成同败。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.7 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 用提交锁内的最新会话、在职新鲜度、栅栏、授权和目标版本决策。对三类整份替换分别判版本，拒绝不写部分状态及成功审计。对可开启的账户另外核对可信在职事实仍有效。
  - 用同步屏障造撤权先/写入先两种排序，以及已入站请求越过新鲜度、并发停组、旧配置覆盖和审计失败；按关联场景覆盖目标、组与审计的状态和副作用。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -race -count=10 -run '^Test_(SetAccountEnabled|ReplaceBindings|CreateRole|CopyRole|EditRole|DeleteRole|ReplaceDelegates|ManageMutation)_' ./internal/module/admin`
  Expected: 只允许当前合法的整次变更；过期、撤权、栅栏变化和版本冲突按各自原因拒绝；失败不生成成功审计。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/mutations.go internal/module/admin/mutations_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.7` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/mutations.go internal/module/admin/mutations_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 在生效边界执行账号与角色管理写入" -- internal/module/admin/mutations.go internal/module/admin/mutations_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -race -count=10 -run '^Test_(SetAccountEnabled|ReplaceBindings|CreateRole|CopyRole|EditRole|DeleteRole|ReplaceDelegates|ManageMutation)_' ./internal/module/admin`；退出码 0；证据位置 `在 WSL Ubuntu（go1.26.8、gcc 15.2.0）以同一命令参数运行并启用真实 -race；870 行 PASS（含顶层与子测试）、0 FAIL、0 SKIP；日志 .superpowers/sdd/gin-admin-backend/task-2.7/targeted-test-wsl-race.log；宿主 Windows 无 cgo 编译器，故竞态验证由 WSL 完成`。
- **行为证据**：命令 `go test -v -mod=readonly -count=10 -run '^Test_(SetAccountEnabled|ReplaceBindings|CreateRole|CopyRole|EditRole|DeleteRole|ReplaceDelegates|ManageMutation)_' ./internal/module/admin`；退出码 0；证据位置 `Windows 上去除不可用的 -race 后定向匹配 12 个顶层测试及全部子测试并重复 10 次，870 行 PASS（含顶层与子测试）、0 FAIL、0 SKIP；日志 .superpowers/sdd/gin-admin-backend/task-2.7/targeted-test.log`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `受影响 admin 包全部测试通过；日志 .superpowers/sdd/gin-admin-backend/task-2.7/admin-package-test.log`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `补齐 mutations_test.go 的 37 个导出声明文档注释后输出 rulecheck: 通过；日志 .superpowers/sdd/gin-admin-backend/task-2.7/rulecheck.log`。
- **行为证据**：命令 `go vet -mod=readonly ./internal/module/admin`；退出码 0；证据位置 `受影响 admin 包静态检查无输出且退出码 0`。
- **行为证据**：命令 `gofmt -l internal/module/admin/mutations.go internal/module/admin/mutations_test.go`；退出码 0；证据位置 `无列出路径，两个任务文件格式检查通过`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `使用 DSH bundled Python 3.12.14 运行；输出 Workflow structure check: OK；未检查 implementation anchors，不构成验收或独立复核；日志 .superpowers/sdd/gin-admin-backend/task-2.7/check-workflow.log`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `实现者写范围仅 ?? internal/module/admin/mutations.go 与 ?? internal/module/admin/mutations_test.go；另有修复循环前已存在的 M openspec/changes/gin-admin-backend/tasks.md，本实现者未修改该文件；未暂存、未提交、未派生代理`。
- **规范证据**：
  - 实现者：`implement-2-7`
  - 复核者：`review-2-7`
  - 复核候选：`tree:ca387e7fd5227e5fd2ad9a1e95622ba635c201d2`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | `mutations.go:109-178` 模块私有 IMutationStateWriter/MutationService，经 withAuditedTenantTx；`:1574-1678` 只写 admin 表；测试替身仅替换事务 I/O |
  | 项目规范 §3.4.8 | 通过 | 用例/校验/审计/版本/GORM 原语按职责在 admin 的 mutations.go，测试同包；无 init/跨模块私有实现 |
  | 项目规范 §3.4.9 | 通过 | 账号启停、绑定、角色组授权/版本/审计在 admin 内裁决执行（`:159-221,642-1547`），未外移 framework/shared |
  | 项目规范 §4.3 | 通过 | 未改生成物、无根 util/空目录/密钥/跨模块表键；SQL 全参数化（`:1591-1675`）；Input 为模块用例入参 |
  | 代码规范 §6.4.3 | 通过 | ctx 经 mutate→withAuditedTenantTx 原样传递（`:160-178`）；取消/超时由 store `%w` 保留，未吞掉/降级 |
  | 代码规范 §6.6.5 | 通过 | 无内部重试；提交结果未知保留 errCommitOutcomeUnknown 且不再写（`store.go:523-531`；测试 `:3107-3126`） |
  | 代码规范 §8.1.3 | 通过 | I/O/事务入口 ctx 首参（`mutations.go:160-164,644,720,895,975,1068,1132,1213,1325,1436`），ctx 不入结构 |
  | 代码规范 §9.2.2 | 通过 | 本候选不持共享内存锁，经 store 租户事务锁串行（`store.go:547-592`）；无持 Go 锁做 I/O；测试 fake 互斥仅在 test |
  | 代码规范 §9.3 | 通过 | 32hex ID/重复/交叠校验（`:428-498,725-738,1218-1224,1330-1336`）；名称/权限范围校验，SQL 参数化，无硬编码密钥 |
  | 测试规范 §4.2.1 | 通过 | `mutations_test.go:2770-2980` 用 commitEntered/beforeWrite 通道屏障造撤权/写入顺序、停组/绑定顺序、同版本并发；无 Sleep 猜时序 |
  | 测试规范 §4.2.2 | 通过 | 断言成功数/错误码/状态/成员/版本/审计条数（`:2832-2845,2910-2922,2966-2978,2986-3049`）；拒绝无部分副作用 |
  | 测试规范 §4.2.3 | 通过 | 测试 fake 互斥写事务串行提交，真实 MutationService 锁内裁决；注释明确不证明 MySQL 行锁/隔离 |
  | 测试规范 §4.2.5 | 通过 | WSL Ubuntu Go1.26.8/gcc15.2.0 原样 `-race -count=10` 退出 0：12 顶层×10=120 PASS、870 行 PASS、0 FAIL/SKIP/DATA RACE |
  | 测试规范 §5.1 | 通过 | 受控 mutationTestClock，仅替换事务/时钟；表驱动+t.Run，子测试带 BR/AC；覆盖正常/边界/异常，无真实 I/O；首个停用组子测试已补 AC-38 |
  | 测试规范 §5.3 | 通过 | mutationTestRequireCode/RequireNoError 断言具体 UError code；状态/版本/审计精确断言（`:1064-1077,1293-1302,2325-2346`）；t.Helper 与 got/want |

- **复核结论**：`review-2-7` 第 1 轮复审通过；补 37 个导出声明文档注释后 rulecheck 通过，唯一缺 AC 子测试已补 AC-38，WSL 原样 -race -count=10 通过。

### Task 2.8: 在权威读快照内提供授权分页和本人信息

**Files:**
- Create: `internal/module/admin/queries.go`
- Test: `internal/module/admin/queries_test.go`
- 路径来源：`design.md` §3.3 放置决议第 145、146 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 代码规范 §6.5.2
- 代码规范 §8.1.3
- 代码规范 §8.1.5
- 代码规范 §9.3
- 测试规范 §4.1
- 测试规范 §5.1
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 2.1 权威读、2.3 栅栏、2.4 会话、新鲜度与活动记账、2.6 权限结果。
- Produces: `QueryAccounts`、`QueryGroups`、`QueryAudit` 和本人资料/权限查询；分页排序和对外映射独立。

**关联：** `R-01`、`R-07`、`R-08`；`BR-02`、`BR-07`、`BR-09`、`BR-12`、`BR-18`、`BR-19`；`AC-01`、`AC-16`、`AC-17`、`AC-26`、`AC-49`、`AC-50`。

**依赖与前置条件：** 2.1、2.3、2.4、2.6 就绪。先按稳定排序和注入的分页参数验证；Q-09 已按 design §2.4 冻结分页，Q-13 未确认的快照/补记字段不得默认发布。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 2.8 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 普通读取先在同一权威快照用相应会话检查与权限判定，再读数据；只成功的合格操作走活动记账。历史审计无需目标还存在，失败或拒绝不得泄漏列表条目。
  - 验证稳定次序、空/首/末页、非法参数与未授权查询；显式证明 BR-07 满界时读请求无数据和无活动副作用及恢复条件。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(QueryAccounts|QueryGroups|QueryAudit|QuerySelf)_' ./internal/module/admin`
  Expected: 按权限返回正确条目和分页，历史可查；拒绝时无敏感记录、无非法续期。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/queries.go internal/module/admin/queries_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 2.8` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/queries.go internal/module/admin/queries_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 在权威读快照内提供授权分页和本人信息" -- internal/module/admin/queries.go internal/module/admin/queries_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(QueryAccounts|QueryGroups|QueryAudit|QuerySelf)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-2.8/query-test-final.log：退出码 0，ok platform-admin/internal/module/admin 0.024s；18 个顶层测试与 60 个子测试 PASS，0 FAIL，0 SKIP`、`internal/module/admin/queries_test.go:287 Test_QueryAccounts_PaginationStableOrder：同创建时间账号按 ID 降序、created_at 主键、首/末/越界页、默认分页与视图秒/布尔映射`、`internal/module/admin/queries_test.go:438 Test_QueryAccounts_PaginationValidation 与 :464 Test_QueryAccounts_PermissionScope：非法分页、权限分离、AC-01 无权限 403、AC-18/AC-19 超管资格暂停与恢复`、`internal/module/admin/queries_test.go:544 Test_QueryAccounts_QualificationBoundary：AC-16 恰满 15 分钟拒绝且不吊销/不记账，AC-17 恢复后同会话可读并记账`、`internal/module/admin/queries_test.go:609、637、677：AC-23 Access 过期不续期、AC-50 缺失或旧栅栏拒绝、AC-26 interactive 成功记账/background 与 refresh 不记账/活动记账失败丢弃结果`、`internal/module/admin/queries_test.go:761 Test_QueryAccounts_DetailAndBindings：账号详情与绑定读模型的授权、错误与排序`、`internal/module/admin/queries_test.go:860、972、1064：Test_QueryGroups 分页、详情名单排序与权限、在职边界与活动记账`、`internal/module/admin/queries_test.go:1120、1224、1285：Test_QueryAudit 历史稳定分页与删除目标仍可查、Q-13 保守快照/保留、权限与非法分页、活动记账`、`internal/module/admin/queries_test.go:1325 Test_QueryAudit_SQLiteAdapter：GORM SQLite 只读事务内 ListTenantAudits 与账号/组/本人授权查询`、`internal/module/admin/queries_test.go:1534、1571、1648：Test_QuerySelf 本人资料与字典序权限、超管资格暂停恢复、AC-33 停用组与拒绝/活动记账`。
- **行为证据**：命令 `gofmt -l internal/module/admin/queries.go internal/module/admin/queries_test.go`；退出码 0；证据位置 `两个手写 Go 文件均无列出路径，gofmt 检查通过`。
- **行为证据**：命令 `go vet -mod=readonly ./internal/module/admin`；退出码 0；证据位置 `受影响包无诊断输出，go vet 通过`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck -root internal/module/admin`；退出码 0；证据位置 `rulecheck: 通过；补齐导出测试方法与 Test_ 文档注释后用于受影响模块，退出码 0`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `Workflow structure check: OK；Implementation anchors not checked；只做结构与落位核对，不构成验收或独立复核；系统 PATH 的 python 为 WindowsApps 占位，使用 DSH bundled Python`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `changeRoot=E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend；planningComplete=true；仅确认变更根，不表示验收通过`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend --task 2.8 --base 84787bb7755cef0a8aaf0466a67e882045133c24 --id-only`；退出码 0；证据位置 `定向验证前后各运行一次 --id-only，两次均输出 tree:6c9990891e6ade4a4c84683abdf091824daec3dd；固定 base 为 84787bb7755cef0a8aaf0466a67e882045133c24，与 HEAD 一致`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `仅显示 ?? internal/module/admin/queries.go 与 ?? internal/module/admin/queries_test.go；无本任务范围外改动，未暂存、未提交`。
- **规范证据**：
  - 实现者：`implement-2-8`
  - 复核者：`review-2-8`
  - 复核候选：`tree:6c9990891e6ade4a4c84683abdf091824daec3dd`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | `queries.go:170-200` 消费侧 IAuditReader，`*gormTenantTransaction` 生产实现、测试替身 `queries_test.go:42-77`；`:221-243` 复用 withTenantReadSnapshot，仅读写 admin 自有表/pb 模型 |
  | 项目规范 §3.4.8 | 通过 | 仅 `internal/module/admin/queries.go`、`queries_test.go`；查询/校验/排序映射与测试同模块；无 init/其他模块表或私有实现引用 |
  | 项目规范 §3.4.9 | 通过 | `queries.go:252-286` 授权查询复用 admin 的会话/栅栏/权限判定；RecordActivity 走 admin SessionService，未外移 framework/shared |
  | 代码规范 §6.5.2 | 通过 | 固定中文错误仅含固定字段名，不含凭证/token/签名/密钥/手机号；`invalidQueryID` 不回显输入值（`:258-291,642-645,849-855`） |
  | 代码规范 §8.1.3 | 通过 | withReadView:222、7 个 Query* 与 ListTenantAudits:179 均 ctx 首参；ctx 不入结构（`:130-148`），并传入活动记账（`:332-342`） |
  | 代码规范 §8.1.5 | 通过 | 只读事务由既有 withTenantReadSnapshot 管理，成功/错误/提前返回均 rollback（`store.go:615-653`）；withReadView `queries.go:221-243` 不另持资源 |
  | 代码规范 §9.3 | 通过 | opaque hex ID 校验（`:411-449,553-555`）；分页负值/过大拒绝、0 取默认（`:293-329`）；ListTenantAudits 参数化且租户限定（`:186-192`），无 SQL 拼接/硬编码密钥 |
  | 测试规范 §4.1 | 通过 | 正常分页/详情/本人查询 `queries_test.go:287-435,860-969,1120-1221`；参数、鉴权、错误码、副作用均有覆盖；拒绝无敏感条目且不续期；无排序入参故非法排序不适用 |
  | 测试规范 §5.1 | 通过 | mutationTestClock 受控时钟，`:140-181` 走真实 SessionService.Authenticate；表驱动/paging，t.Run 名含 `[BR-xx/AC-xx]`；覆盖首末越界空页、非法页/ID、15 分钟边界、超管暂停恢复、停用组和权限矩阵 |
  | 测试规范 §5.2 | 通过 | 仅替换事务开启器/时钟（`queries_test.go:20-77` 内存 fake）；`:1325-1531` 用既有内存 SQLite/GORM 只读事务，保留真实 SessionService/权限/查询入口，不连真实外部 |
  | 测试规范 §5.3 | 通过 | queryTestRequireCode 断言具体 UError code；`queryTestAssertSessionUnchanged`（`:207-222`）断言拒绝后不续期；got/want、t.Helper、子测试独立断言 |

- **复核结论**：`review-2-8` 独立复核通过；18 顶层/60 子测试 PASS；权威快照、分页稳定排序、历史审计、本人信息与成功 interactive 活动记账均满足，Q-13 保持保守；真实 MySQL/HTTP 适配留后续。

## Phase 3: Interface Adapters & Bootstrap

### Task 3.1: 托管依赖启动、HTTPS 排空与超时停机

**Files:**
- Create: `framework/lifecycle/lifecycle.go`、`framework/transport/http.go`
- Test: `framework/lifecycle/lifecycle_test.go`、`framework/transport/http_test.go`
- 路径来源：`design.md` §3.3 放置决议第 151、152、153、154 行。

**规范条款：**
- 项目规范 §1.3
- 项目规范 §3.7.2
- 项目规范 §3.7.8
- 项目规范 §3.7.14
- 项目规范 §3.7.17
- 项目规范 §4.1
- 项目规范 §4.2
- 代码规范 §6.2.2
- 代码规范 §6.6.6
- 代码规范 §8.1.3
- 代码规范 §9.1.1
- 测试规范 §4.2.1
- 测试规范 §4.2.4
- 测试规范 §4.2.5
- 测试规范 §5.1
- 测试规范 §5.3

**Interfaces:**
- Consumes: 注入组件、监听器与 `context.Context` 停机预算。
- Produces: `lifecycle.IComponent`、生命周期管理入口和 `transport` 的 HTTPS 组件；组合根可显式注册业务及传输组件。

**关联：** `R-01`、`R-02`；`BR-23`；`AC-60`、`AC-61`、`AC-64`。

**依赖与前置条件：** 可独立实现，不等 BFF 契约和飞书。Q-10 不阻塞按注入时限实现；实际网络和进程信号留给 EV-02。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.1 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 按注册顺序启用；失败组件清理本次已取得资源，管理器仅逆序回滚已启动的组件。停止先拒收新请求，再排空、逆序释放；重复停机不重复操作。
  - 用进程内组件和回环传输驱动启动失败、正常排空、超时、重复停机；超时时取消或关闭在途入口并返回未排空的错误，继续有界清理，不能把仍在运行的调用视作已结束。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -race -count=10 -run '^Test_(Run|Start|Stop|Drain)_' ./framework/lifecycle ./framework/transport`
  Expected: 在两个包内分别命中测试，断言访问就绪、失败回滚顺序、排空、超时及资源只停止一次；不启动完整服务进程。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l framework/lifecycle/lifecycle.go framework/lifecycle/lifecycle_test.go framework/transport/http.go framework/transport/http_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.1` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- framework/lifecycle/lifecycle.go framework/transport/http.go framework/lifecycle/lifecycle_test.go framework/transport/http_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 托管依赖启动、HTTPS 排空与超时停机" -- framework/lifecycle/lifecycle.go framework/lifecycle/lifecycle_test.go framework/transport/http.go framework/transport/http_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -race -count=10 -run '^Test_(Run|Start|Stop|Drain)_' ./framework/lifecycle ./framework/transport`；退出码 2；证据位置 `按 Step 2 原样在最终候选 tree:ceaf387855b39232c28e52540e214feae844d729 上执行；Go 1.27.4 windows/amd64；默认 go env CGO_ENABLED=0，输出 go: -race requires cgo; enable cgo by setting CGO_ENABLED=1；测试用例未执行`。
- **行为证据**：命令 `$env:CGO_ENABLED='1'; go test -v -mod=readonly -race -count=10 -run '^Test_(Run|Start|Stop|Drain)_' ./framework/lifecycle ./framework/transport`；退出码 1；证据位置 `在同一最终候选上诊断复跑；两个包均 build failed；stderr 为 cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%；gcc/cc/clang/zig 均缺失，竞态检查未验证`。
- **行为证据**：命令 `go test -v -mod=readonly -count=10 -run '^Test_(Run|Start|Stop|Drain)_' ./framework/lifecycle ./framework/transport`；退出码 0；证据位置 `最终候选上非竞态重复验证通过；framework/lifecycle 与 framework/transport 均 ok；16 个顶层测试各运行 10 次，共 160 个顶层 PASS，含子测试共 470 条 PASS，0 FAIL，0 SKIP；临时完整日志 %TEMP%/gin-admin-task-3.1-norace-count10-final.log`、`framework/lifecycle/lifecycle_test.go:76 Test_Start_RollsBackStartedPrefix：[BR-23/AC-60] 第三组件失败逆序回滚 A/B，仅停止成功前缀，合并回滚错误且失败组件不停止`、`framework/lifecycle/lifecycle_test.go:154 Test_Start_RejectsInvalidTransitions：[BR-23/AC-60] 零/负停机预算、启动前取消；[BR-23/AC-61] 注册关闭、空组件、重复 Start`、`framework/lifecycle/lifecycle_test.go:254 Test_Stop_ReverseOrderAndMergesErrors：[BR-23/AC-61] 逆序停止 C/B/A、合并 B 清理错误、重复 Stop 不再调用、停止后禁止 Start`、`framework/lifecycle/lifecycle_test.go:340 Test_Stop_ConcurrentCallsStopOnce：[BR-23/AC-61] 4 个并发 Stop 共享结果，组件 Stop 只调用一次`、`framework/lifecycle/lifecycle_test.go:411 Test_Stop_BoundsBlockingComponentAndContinues：[BR-23/AC-64] 组件忽略期限时 Stop 仍返回 DeadlineExceeded 并继续逆序清理后续组件`、`framework/lifecycle/lifecycle_test.go:481 Test_Stop_HonorsContextDeadlineAndContinuesCleanup：[BR-23/AC-64] 调用方截止时间收紧当前组件预算，到期后为后续组件提供新的有界上下文`、`framework/lifecycle/lifecycle_test.go:546 Test_Run_CancelStopsInReverse：[BR-23/AC-61] 取消触发正常逆序停机并保留清理错误；lifecycle_test.go:607：[BR-23/AC-60] 启动失败立即返回且不停止失败组件`、`framework/transport/http_test.go:249 Test_Start_ReadyServesHTTPS：[BR-23/AC-61] Start 返回后立即经 TLS 调用注入处理器，r.TLS 非 nil，停机后拒绝新连接`、`framework/transport/http_test.go:278 Test_Start_RejectsInvalidOptions：[BR-23/AC-60] 空监听器/处理器/TLS 配置、各时限及请求头上限的零/负边界均返回 UNKNOWN 错误；http_test.go:312：[BR-23/AC-60] 缺证书与已取消上下文启动失败后释放监听器且不报告就绪`、`framework/transport/http_test.go:430 Test_Drain_WaitsForInflightBeforeReleasingDependency：[BR-23/AC-61] 先关闭监听器拒绝新连接，在途请求阻塞期间不停止依赖，释放后才逆序停止依赖；重复 Stop 不再释放`、`framework/transport/http_test.go:537 Test_Stop_IncompleteDrainReportsTimeoutOrCancel：[BR-23/AC-64] 截止时间到期与主动取消均在 Stop 返回前取消在途请求上下文，处理器仍未退出时返回非 nil 未排空错误，重复 Stop 不再关闭监听器`、`framework/transport/http_test.go:638 Test_Stop_RepeatedAndBeforeStart：[BR-23/AC-61] 正常停机与启动前停机幂等，重复 Stop 不再关闭监听器，启动前停机后拒绝 Start`。
- **行为证据**：命令 `gofmt -l framework/lifecycle/lifecycle.go framework/lifecycle/lifecycle_test.go framework/transport/http.go framework/transport/http_test.go`；退出码 0；证据位置 `最终候选上输出为空，四个手写 Go 文件均符合 gofmt`。
- **行为证据**：命令 `go vet ./framework/lifecycle ./framework/transport`；退出码 0；证据位置 `最终候选上无输出，两个受影响包通过 go vet`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck -root framework/lifecycle; go run ./openspec/scripts/rulecheck -root framework/transport`；退出码 0；证据位置 `两个已改变包均输出 rulecheck: 通过，格式与导出文档规则检查通过`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `changeRoot=E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend；planningComplete=true；仅确认变更根，不表示验收通过`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `Workflow structure check: OK；Implementation anchors not checked；只做结构与落位核对，不构成验收或独立复核；系统 PATH 的 python 为 WindowsApps 占位，使用 DSH bundled Python 3.12`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir "E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend" --task 3.1 --base 74ccd0fba52e429f3d1cc2f90560fecf36788d23 --id-only`；退出码 0；证据位置 `最终定向验证前后两次均输出 tree:ceaf387855b39232c28e52540e214feae844d729，固定 base 为 74ccd0fba52e429f3d1cc2f90560fecf36788d23；两次 ID 一致`。
- **行为证据**：命令 `go list -f '{{.ImportPath}} {{.Imports}}' ./framework/lifecycle ./framework/transport`；退出码 0；证据位置 `lifecycle 仅导入标准库 context/errors/fmt/log/slog/runtime/debug/sync/time；transport 导入标准库及 platform-admin/framework/lifecycle、framework/packet、pkg/uerror，符合项目规范 §4.1 与 §4.2 分层`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `最终仅显示预存的 M openspec/changes/gin-admin-backend/tasks.md 与本任务四个未跟踪新文件 framework/lifecycle/lifecycle.go、lifecycle_test.go、framework/transport/http.go、http_test.go；无本任务范围外改动，未提交未暂存`。
- **独立复核复跑**：`review-3-1` 在同一候选上通过 WSL Ubuntu（Linux amd64，Go 1.26.8，CGO_ENABLED=1，gcc）执行 `go test -v -mod=readonly -race -count=10 -run '^Test_(Run|Start|Stop|Drain)_' ./framework/lifecycle ./framework/transport`，退出码 0；lifecycle ok、transport ok，16 个顶层测试各 10 次共 160 个顶层 PASS，含子测试共 470 PASS，0 FAIL、0 SKIP、0 `WARNING: DATA RACE`。
- **规范证据**：
  - 实现者：`implement-3-1`
  - 复核者：`review-3-1`
  - 复核候选：`tree:ceaf387855b39232c28e52540e214feae844d729`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.3 | 通过 | `framework/lifecycle/lifecycle.go:58-69,75-124,179-231,237-245` 显式注册、注册顺序启动、失败只逆序回滚已启动前缀、有界停机与 Run；`framework/transport/http.go:60,138-194,244-319` 实现 IComponent 并自清理；无 init/全局注册表 |
  | 项目规范 §3.7.2 | 通过 | `framework/lifecycle/lifecycle.go:20-23,40-55`、`framework/transport/http.go:34-90` 为通用生命周期/传输机制，依赖注入、无业务语义，符合准入与放置 |
  | 项目规范 §3.7.8 | 通过 | `http.go:7-21` 仅导入 std、framework/lifecycle、framework/packet、pkg/uerror；监听器、处理器、TLS 与上限全注入，无业务配置或状态管理 |
  | 项目规范 §3.7.14 | 通过 | `lifecycle.go:40-48` Manager 仅保存启停状态/组件前缀，`http.go:47-58` HTTPServer 仅保存传输运行态，无权威业务状态、规则或持久化 |
  | 项目规范 §3.7.17 | 通过 | 生命周期托管与传输排空分别由 `lifecycle.go:75-109,131-174`、`http.go:138-194,244-319` 实现，并有回滚、就绪、排空、超时测试 |
  | 项目规范 §4.1 | 通过 | 直接导入实测 lifecycle 仅标准库；transport 为标准库加 framework/lifecycle、framework/packet、pkg/uerror，无 internal/cmd/业务 protobuf/tools |
  | 项目规范 §4.2 | 通过 | `go list -deps` 实测无项目 protobuf/pb、pbconv、存储实现；lifecycle 仅标准库，transport 为机制层到基础层/契约层/pkg 单向无环 |
  | 代码规范 §6.2.2 | 通过 | lifecycle 使用标准库错误链（§6.2.2 例外一）；transport 新建/包装使用 `uerror.New/Errorf` 与 `errors.Join`，错误码均为 `packet.ErrorCode_UNKNOWN`，无 `-1` 字面量 |
  | 代码规范 §6.6.6 | 通过 | `http.go:150-157,181-192,207-217,298-318` 先取消/关闭监听器及在途上下文，再等 serveDone 并 errors.Join；注释说明清理顺序与责任 |
  | 代码规范 §8.1.3 | 通过 | I/O 与耗时入口首参为 ctx（`lifecycle.go:75,131,179,237`、`http.go:138,244,298`）；未把 context.Context 存进结构体 |
  | 代码规范 §9.1.1 | 通过 | `lifecycle.go:179-218` Stop goroutine 携带独立可取消/有期 stepCtx，主协程等待 done 或超时并回传错误；`http.go:166-194,298-318` serve goroutine 由 Shutdown/Close 触发退出并等待 serveDone；测试无 Sleep 猜时序 |
  | 测试规范 §4.2.1 | 通过 | `lifecycle_test.go:340-407` 用 stopEntered 与 ready/gate 屏障并发调用 Stop；`http_test.go:430-534` 用在途请求阻塞与通道同步验证排空、拒绝新连接和依赖停止顺序 |
  | 测试规范 §4.2.4 | 通过 | `lifecycle_test.go:411-478,481-543,546-604` 与 `http_test.go:537-635` 覆盖超时、调用方期限、取消后在途上下文被取消，且重复 Stop 不再关闭 |
  | 测试规范 §4.2.5 | 通过 | Windows 默认 CGO 关闭且缺少 gcc，已记录限制；独立复核者在 WSL Ubuntu Go 1.26.8/CGO/gcc 上对同一候选执行原样 `-race -count=10`，exit 0、470 PASS、0 FAIL/SKIP/DATA RACE |
  | 测试规范 §5.1 | 通过 | 子测试名含 `[BR-23/AC-6x]`（`lifecycle_test.go:77,154,254,340,411,481,546,607`、`http_test.go:250,278,312,430,537,638`）；表驱动、公开构造入口、上下文期限与同步屏障，无固定 Sleep 猜时序，覆盖正常/边界/取消/超时 |
  | 测试规范 §5.3 | 通过 | 精确断言 `errors.Is`、`*uerror.UError`/UNKNOWN 码与消息（`http_test.go:184-201`）、回滚顺序和拒绝副作用（`lifecycle_test.go:129-149,214-219`、`http_test.go:487-532`）；helper 标 `t.Helper`，失败信息含 got/want |

- **复核结论**：`review-3-1` 独立复核通过；Windows 原生 `-race` 的 C 工具链限制已记录，同一候选经 WSL/Ubuntu Go 竞态与 10 次重复检查通过。

### Task 3.2: 提供按 HTTP 方法绑定的统一请求与响应处理器

**Files:**
- Create: `framework/handler/handler.go`、`framework/handler/response.go`
- Modify: `go.mod`、`go.sum`
- Test: `framework/handler/handler_test.go`
- 路径来源：`design.md` §3.3 放置决议第 107、108、155、156、157 行。

**规范条款：**
- 项目规范 §1.1
- 项目规范 §1.2
- 项目规范 §1.4
- 项目规范 §3.7.2
- 项目规范 §3.7.8
- 项目规范 §3.7.14
- 项目规范 §3.7.17
- 项目规范 §4.2
- 代码规范 §2.2.7
- 代码规范 §6.3.3
- 代码规范 §6.5.4
- 代码规范 §6.6.3
- 代码规范 §8.2.1
- 代码规范 §10.1.2
- 测试规范 §4.1
- 测试规范 §4.3
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 1.1 的 `packet` 信封、Gin 方法语义和 1.4 可结构化实现的 `IRsp`；框架测试自行构造契约。
- Produces: `handler.Register`、`IRsp`、通用处理器输出及单一 `ErrorResponder`，暴露给安全管线和模块注册。

**关联：** `R-01`、`R-02`；`BR-22`；`AC-57`、`AC-59`、`AC-62`。

**依赖与前置条件：** 依赖 1.1；若 1.2 做了依赖变更则以该提交为基线，不并行写依赖文件。框架只依赖自己的结构化接口和数据驱动映射，不等待 1.4 的生成物或 Q-09 的业务码。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.2 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 按 `BR-22` 分别实现路径/查询/已解密 JSON 的适用组合；读取已验请求视图而非再解读外部输入，绝不读 GET 请求体。参数不合法不进业务。
  - 接受结构化响应及注入的业务码映射；失败非零和公开 msg，`UNKNOWN` 兜底；框架信封和业务响应的 trace 放置不同。以 `Written` 等实际提交标志控制单次输出；设置状态码不算提交。
  - 用动态描述符/本包夹具验证错误语义，不导入业务生成码。将实际 Gin 依赖加入现有模块并用工具更新 go.sum。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -count=1 -run '^Test_(Register|ErrorResponder)_' ./framework/handler`
  Expected: 覆盖 GET 不读有体请求、其他方法合法/非法输入、失败时调用计数、响应形状、公开文案和已提交边界。
  Run: `go test -run '^$' -bench '^Benchmark_Register$' -benchmem ./framework/handler`
  Expected: 记录绑定和响应序列化的进程内资源成本，不外推生产容量。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l framework/handler/handler.go framework/handler/response.go framework/handler/handler_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.2` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- framework/handler/handler.go framework/handler/response.go framework/handler/handler_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 提供按 HTTP 方法绑定的统一请求与响应处理器" -- go.mod go.sum framework/handler/handler.go framework/handler/response.go framework/handler/handler_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -count=1 -run '^Test_(Register|ErrorResponder)_' ./framework/handler`；退出码 0；证据位置 `framework/handler/handler_test.go:278 Test_Register_BindingByMethod：GET 绑定路径与查询且不读请求体，POST/PUT/PATCH 绑定路径与解密 JSON，DELETE 绑定路径、查询及可选 JSON`、`framework/handler/handler_test.go:474 Test_Register_InvalidParametersDoNotCallBusiness：类型、必填、JSON 与路径非法时统一 400 错误且业务调用计数为 0`、`framework/handler/handler_test.go:675-934：非法注册、缺失或方法不匹配的已验视图、ProtoJSON 成功形状、未提交 panic 恢复与已提交不重复写`、`framework/handler/handler_test.go:935-1376：注入业务码映射、公开文案、UNKNOWN 兜底、框架信封 trace_id、已提交边界与映射构造校验`、`framework/handler/handler.go:69-236 与 framework/handler/response.go:62-243：Register、方法绑定与 ErrorResponder 实现`、`修复轮 1：framework/handler/response.go:32-33,65 将业务码区间下界常量为 _MIN_BUSINESS_ERROR_FLOOR=10001，业务码大于等于 10001 的构造校验未削弱，且不再命中 R2 的 *code 数字常量模式`、`静态自查结果：gofmt -l 无输出；go vet ./framework/handler 退出码 0；go run ./openspec/scripts/rulecheck 输出 rulecheck: 通过（退出码 0）；bash openspec/scripts/lint-rules.sh 输出 R1/R2/R3/R4 通过、R5 因未发现 scripts/generate-proto.sh 跳过、规则检查通过（退出码 0）；check-workflow.py 输出 Workflow structure check: OK（退出码 0）`。
- **行为证据**：命令 `go test -run '^$' -bench '^Benchmark_Register$' -benchmem ./framework/handler`；退出码 0；证据位置 `framework/handler/handler_test.go:1377 Benchmark_Register：进程内 POST 路径与 JSON 绑定后序列化 jsonRsp，预热后 ResetTimer 并 ReportAllocs`、`Go 1.27.4 windows/amd64，Intel(R) Core(TM) i7-14700F，GOMAXPROCS 28（基准输出后缀 -28）；280020 次，4079 ns/op，4.17 MB/s，7765 B/op，37 allocs/op；仅为进程内观测，不外推生产容量`、`环境记录（是否共享机器或容器）：Microsoft Windows 11 家庭版 10.0.22631、28 逻辑处理器、约 64GB 内存；Win32_ComputerSystem Manufacturer=edianyun、HypervisorPresent=True，主机名 CHINAMI-OL6OHAI、用户 CHINAMI-OL6OHAI\EDY；未检测到容器标记（C:\.dockerenv 不存在，CONTAINER_SANDBOX_MOUNT_POINT/DOTNET_RUNNING_IN_CONTAINER 为空，C:\Program Files\Docker 不存在）；当前非管理员会话无法枚举其它登录会话，因此共享机器状况未验证，不声明独占`。
- **规范证据**：
  - 实现者：`implement-3-2`
  - 复核者：`review-3-2`
  - 复核候选：`tree:7848e49c947de98d120c70ff0b0630832b4c17a5`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.1 | 通过 | `go.mod:1-3,7-8` 单模块与新增 Gin/validator 依赖；`go mod tidy -diff` 无 diff、`go mod verify` 通过；`framework/handler/handler.go:69-96`、`response.go:62-78` 显式注入且无 init |
  | 项目规范 §1.2 | 通过 | `response.go:102-168,208-225,236-243` 强制失败码非零/消息非空、UNKNOWN 兜底、trace 仅框架信封；`handler.go:126-167` 与 `response.go:106,145,194,209` 以 Written 控制单次输出；ProtoJSON 用例见 `handler_test.go:793-831` |
  | 项目规范 §1.4 | 通过 | `handler.go:43-61,169-177` 使用只读 IRequestView 与 IRsp；不回退读原始请求、不访问业务持久化模型或业务生成码 |
  | 项目规范 §3.7.2 | 通过 | `handler.go:1-4,23-35,63-96`、`response.go:52-56` 为通用注册/绑定/响应机制，单一小写能力域，无业务语义 |
  | 项目规范 §3.7.8 | 通过 | `go list -deps ./framework/handler` 项目依赖仅 framework/packet、pkg/uerror；`handler.go:35,69-74,114-119` 泛型/接口擦除，无 internal/cmd/业务 protobuf/pb |
  | 项目规范 §3.7.14 | 通过 | `response.go:52-78` ErrorResponder 只存构造时复制的只读注入映射；`handler.go:1-4` 无业务码枚举，无权威业务状态、规则或持久化 |
  | 项目规范 §3.7.17 | 通过 | `handler.go:69-236` 请求绑定与 `response.go:132-168` 统一响应信封属框架机制，仅用 packet 框架码，无认证/会话逻辑 |
  | 项目规范 §4.2 | 通过 | `go list -deps ./framework/handler` 仅见 framework/packet、pkg/uerror；无 protobuf/pb、pbconv、mysql/redis；`go list -deps ./pkg/...` 无 framework/internal/cmd |
  | 代码规范 §2.2.7 | 通过 | `handler.go:24,29,45`、`response.go:41` 的 IRsp、IRspPtr、IRequestView、ICodedError 均导出且 I 前缀；lint-rules R3 通过 |
  | 代码规范 §6.3.3 | 通过 | `response.go:33,65` 使用 `_MIN_BUSINESS_ERROR_FLOOR=10001`（R2 命名冲突已消除），错误码均取 packet 常量；`lint-rules.sh` 退出 0（R1-R4），`rulecheck` 退出 0 |
  | 代码规范 §6.5.4 | 通过 | `response.go:28-31,102-122` 输出固定公开文案或注入的 PublicError.Msg，不写 Error()/GetMsg()；`handler.go:142,213` 仅内部 c.Error；脱敏断言见 `handler_test.go:529-531,601-603,884-893,1029-1031` |
  | 代码规范 §6.6.3 | 通过 | `response.go:102-130,136-168` 仅已映射业务码输出结构化失败，其余回 UNKNOWN 通用 500，框架信封只输出公开字段；`handler_test.go:968-985` 覆盖未映射/未赋码错误 |
  | 代码规范 §8.2.1 | 通过 | `handler.go:126-166`、`response.go:102-108,142-156,193-195,208-210` 先做 nil/Written/参数/方法卫语句返回；最深条件分支不超过 3 层，无重复业务裁决 |
  | 代码规范 §10.1.2 | 通过 | `handler.go:43-56` IRequestView 仅含实际使用的方法；`handler.go:23-26` IRsp 仅 SetErrorRsp；`response.go:40-44` ICodedError 仅 GetCode，无实现方大接口 |
  | 测试规范 §4.1 | 通过 | 正常 5 方法绑定 `handler_test.go:278-471`；参数校验且业务调用计数 0 为 `474-672`；错误映射 `935-1048`；副作用与已提交边界 `1144-1290`；无业务状态/下游 I/O，认证/分页等不适用 |
  | 测试规范 §4.3 | 通过 | `handler_test.go:1377-1427` 使用 b.N、预热后 ResetTimer、ReportAllocs 并断言状态；`tasks.md:1131` 记录 Go/CPU/GOMAXPROCS 28/进程内不外推及容器/共享环境；复核复跑 287671 次、3999 ns/op、7765 B/op、37 allocs/op |
  | 测试规范 §5.2 | 通过 | 不连真实 DB/Redis/HTTP；`handler_test.go:62-118` 用 descriptorpb+dynamicpb，`132-185` 用内存 view/reader，仅进程内 gin/httptest；无业务生成码依赖 |
  | 测试规范 §5.3 | 通过 | 精确断言 code/msg/status/trace/绑定值和形状（`handler_test.go:308-332,451-459,772-788,1011-1045`）；拒绝断言调用计数 0（`519-521,591-593,657-659`）；helper 标 t.Helper，失败信息含 got/want |

- **复核结论**：`review-3-2` 独立复核通过；修复轮 1 已解决 lint-rules R2 与 benchmark 环境证据缺项，最终候选标识一致。

### Task 3.3: 编排 BFF 传输安全、容量限制和请求身份接力

**Files:**
- Create: `framework/middleware/pipeline.go`、`framework/middleware/security.go`
- Modify: `framework/handler/response.go`（仅增加缓冲响应器的 panic 接管契约）
- Test: `framework/middleware/pipeline_test.go`、`framework/middleware/security_test.go`、`framework/handler/handler_test.go`
- 路径来源：`design.md` §3.3 放置决议第 158、159、160、161 行，以及第 156、157 行。

**规范条款：**
- 项目规范 §1.2
- 项目规范 §1.4
- 项目规范 §3.4.10
- 项目规范 §3.7.8
- 项目规范 §3.7.14
- 项目规范 §3.7.15
- 项目规范 §3.7.17
- 项目规范 §4.2
- 代码规范 §6.6.3
- 代码规范 §6.7.3
- 代码规范 §7.3
- 代码规范 §7.4
- 代码规范 §9.3
- 代码规范 §10.1.2
- 代码规范 §10.1.4
- 测试规范 §4.1
- 测试规范 §4.2.5
- 测试规范 §4.3
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 3.2 的有界响应接口；传输验证配置、Nonce 占用兼写端证明、`IIngressGate` 和 `IAuthenticator` 由组合根注入。
- Produces: `BuildPipeline` 及仅含最小身份、请求标识和不透明栅栏的上下文，BFF 专用已验请求与原请求绑定的响应保护。

**关联：** `R-02`、`R-03`、`R-06`、`R-09`；`BR-09`、`BR-19`、`BR-20`、`BR-22`；`AC-50`、`AC-53`、`AC-54`、`AC-55`、`AC-57`、`AC-58`、`AC-59`。

**依赖与前置条件：** 3.2 可用。通用编排及失败边界可用假的已验证视图、时钟和 Nonce 屏障。Q-09/Q-11 已按 design §2.4 冻结签名字段、线格式与存储边界；Q-10 未确认时不冻结生产容量、限流与部署参数。

**边界调整记录：** 实施中独立复核发现 `handler.Register` 的内部 panic 恢复先于中间件外层恢复，必须有一个最小的跨层接管接口使统一错误响应能够在尚未真正对外提交时替换缓冲。Task 3.3 因此允许修改 `framework/handler/response.go` 及 `framework/handler/handler_test.go`，仅限该 panic 错误接管契约和回归测试，不改变 3.2 的普通成功/失败响应语义。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.3 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 编排标识、结构化脱敏日志、恢复、限流、预解密报文上限、验签、防重放和解密。Nonce 作用域与占用证据必须绑定验证过的写端代次；占用/过期原子，错误及未知状态不继续调用。使用标准库实现所需密码原语的调用，不新增密码库或业务 DTO。
  - 每条 BFF 路由先取入站栅栏，再对指定会话入口提取 Bearer；不从 Cookie 取身份。未提交异常由统一响应器接管，正常和失败都须有界保护并绑定请求；缺可信上下文不可产生误判为可信业务结果的正文，已提交不重复写。
  - 在依赖替身中覆盖限流和过大输入无处理、保护范围被篡改、不同时钟和同 Nonce 竞用、响应只适配原请求、独立密钥轮换以及敏感内容不出现在日志。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -race -count=10 -run '^Test_(BuildPipeline|VerifyRequest|ClaimNonce|ProtectResponse|Recover)_' ./framework/middleware`
  Expected: 未可信、过期/重放、超限或限流不触发任何业务，原请求绑定和拒绝副作用可见；恢复单次写入，日志只含可公开上下文。
  Run: `go test -mod=readonly -run '^$' -bench '^Benchmark_ProtectResponse$' -benchmem ./framework/middleware`
  Expected: 记录有界保护通道的内存基线，真实容量仍由 Q-10/工程验证决定。
  Run: `go test -v -count=1 -run '^Test_(Register|ErrorResponder)_' ./framework/handler`
  Expected: handler 的既有成功、错误与 panic 行为保持且缓冲 panic 通过最小接管契约得到统一 INTERNAL 响应，不破坏已提交不重写。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go framework/handler/response.go framework/handler/handler_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.3` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 编排 BFF 传输安全、容量限制和请求身份接力" -- framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go framework/handler/response.go framework/handler/handler_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -race -count=10 -run '^Test_(BuildPipeline|VerifyRequest|ClaimNonce|ProtectResponse|Recover)_' ./framework/middleware`；退出码 2；证据位置 `按 Step 2 原样在最终候选 tree:a34a2f443de57bffa2aaf40deb6a953dd9b9f78b 上执行；Go 1.27.4 windows/amd64；默认 go env CGO_ENABLED=0；stderr 为 go: -race requires cgo; enable cgo by setting CGO_ENABLED=1；测试用例未执行`。
- **行为证据**：命令 `$env:CGO_ENABLED='1'; go test -v -mod=readonly -race -count=10 -run '^Test_(BuildPipeline|VerifyRequest|ClaimNonce|ProtectResponse|Recover)_' ./framework/middleware`；退出码 1；证据位置 `同一最终候选上诊断复跑；build failed，stderr 为 cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%；gcc/cc/clang/zig 缺失，Windows 原生竞态检查未验证`。
- **行为证据**：命令 `wsl -d Ubuntu -- bash -lc "cd /mnt/e/project/src/refactor-gin-admin-backend && go test -v -mod=readonly -race -count=10 -run '^Test_(BuildPipeline|VerifyRequest|ClaimNonce|ProtectResponse|Recover)_' ./framework/middleware"`；退出码 0；证据位置 `同一最终候选 tree:a34a2f443de57bffa2aaf40deb6a953dd9b9f78b；WSL Ubuntu Go 1.26.8 linux/amd64，CGO_ENABLED=1，gcc 就绪`、`退出 0；22 个顶层测试各运行 10 次共 220 个顶层 PASS，含子测试共 1600 个 PASS，0 FAIL，0 SKIP，0 WARNING: DATA RACE；日志 /tmp/gin-admin-task-3.3-r3-final-race.log`。
- **行为证据**：命令 `go test -v -mod=readonly -count=10 -run '^Test_(BuildPipeline|VerifyRequest|ClaimNonce|ProtectResponse|Recover)_' ./framework/middleware`；退出码 0；证据位置 `最终候选上非竞态重复验证通过；22 个顶层测试各 10 次共 220 个顶层 PASS，含子测试共 1600 个 PASS，0 FAIL，0 SKIP；日志 %TEMP%/gin-admin-task-3.3-r3-final-norace.log`、`framework/middleware/pipeline_test.go:32 Test_BuildPipeline_RejectsInvalidOptions：[BR-20/AC-54] 时钟/响应器/限流器/容量/作用域/时间窗/Nonce 保留期/密钥环/各注入接口缺失均被 UNKNOWN 诊断拒绝；密钥环标识、重复、活跃密钥与长度校验`、`framework/middleware/pipeline_test.go:125 Test_BuildPipeline_GeneralMiddleware：[BR-22/AC-59] 通用链请求标识与脱敏访问日志；[BR-22/AC-58] 限流拒绝和限流器错误不调用业务、通用链按注入上限截断过大请求体；[BR-22/AC-59] 未提交 panic 由统一响应器接管且日志不含 panic 文本`、`framework/middleware/pipeline_test.go:272 Test_Recover_UncommittedAndCommitted：[BR-22/AC-59] 未提交异常经统一响应器写 INTERNAL 错误；已提交真实 writer 响应不重复写信封，日志仅含链路标识、panic 类型与堆栈`、`framework/middleware/pipeline_test.go:334 Test_BuildPipeline_SignatureClockAndTamperRejectBeforeBusiness：[BR-20/AC-54] 签名、请求体、查询、授权、用途、作用域篡改与过期/未来时间窗均在业务、占用、安全门、认证之前被拒`、`framework/middleware/pipeline_test.go:457 Test_BuildPipeline_SecurityGateFailuresStopBeforeBusiness：[BR-19/AC-50] 屏障错误、缺写端代次回执、入站安全门错误、nil/typed-nil 栅栏均返回 503 且不调用业务或认证；[BR-20/AC-54] 解码失败不占用 Nonce`、`framework/middleware/pipeline_test.go:559 Test_BuildPipeline_DecryptFailureStopsBeforeBusiness：签名通过且安全门通过后密文损坏仍被拒，不调用认证或业务`、`framework/middleware/pipeline_test.go:588 Test_BuildPipeline_SessionRequiresHeaderBearer：[BR-09/AC-53] Cookie 不认证、非 Bearer 不认证、认证器错误/空身份拒绝且响应受保护；认证通过写身份且安全门先于认证；非会话入口不提取 Bearer`、`framework/middleware/pipeline_test.go:800 Test_BuildPipeline_SessionRelaysIdentityFenceAndVerifiedView：[BR-22/AC-57] handler.Register 从已验视图绑定 POST 体和 GET 查询，GET 不读携带的请求体，身份与栅栏经上下文转交`、`framework/middleware/pipeline_test.go:948 Test_BuildPipeline_NonceReplayConcurrentOnlyOneBusiness：两个同 Nonce 并发签名请求经屏障同步后仅一个进入业务，安全门只调用一次`、`framework/middleware/pipeline_test.go:1017 Test_BuildPipeline_ResponseProtectedBoundAndFailuresProtected：[BR-20/AC-55] 成功响应只适配原请求；[BR-22/AC-59] 失败响应同样受保护并绑定原请求`、`framework/middleware/pipeline_test.go:1156 Test_BuildPipeline_OversizeRequestResponseAndRateLimit：[BR-22/AC-58] 限流、请求超限在解码/占用之前拒绝且无业务副作用，响应超限不泄露明文并返回受保护错误；[BR-22/AC-59] 编码失败丢弃明文只写脱敏框架错误`、`framework/middleware/pipeline_test.go:1275 Test_BuildPipeline_RecoveryLoggingAndNoSecrets：[BR-22/AC-59] 未提交 panic 受协议保护；缓冲已写但未对外提交时 panic 由受保护 INTERNAL 错误接管且不泄漏旧缓冲；handler.Register 未提交 panic 同样 INTERNAL；已对外层 writer 提交后 panic 不重复写；日志关联 trace_id 且不含凭证、Cookie、请求/响应敏感内容`、`framework/middleware/pipeline_test.go:1499 Test_BuildPipeline_KeyRotationAcceptance：轮换重叠期旧签名/加密密钥请求被接纳，响应使用当前活跃密钥`、`framework/middleware/pipeline_test.go:1537 Test_BuildPipeline_SessionWithoutIngressFailsClosed：缺少 Ingress 可信上下文时 Session 拒绝且不调用认证或业务`、`framework/middleware/security_test.go:819 Test_VerifyRequest_AcceptsValidRequestAndCoversAllFields：签名范围覆盖方法/路径/路径参数/查询/Authorization/用途/时间/Nonce/作用域/请求体，摘要稳定；旧签名密钥在重叠期可用`、`framework/middleware/security_test.go:875 Test_VerifyRequest_RejectsTamperingTimeWindowAndInvalidScope：覆盖字段篡改、时间窗恰边界与越界、作用域、密钥标识、空规范与规范化失败均拒绝`、`framework/middleware/security_test.go:1107 Test_ClaimNonce_AtomicallyBindsScopeWriterGenerationAndReceipt：占用回执作用域/Nonce/写端代次/证据/到期校验，屏障错误、残缺回执、重复 Nonce 拒绝，8 路并发仅 1 个成功，不同作用域同 Nonce 不互占，注入时钟驱动到期`、`framework/middleware/security_test.go:1307 Test_ProtectResponse_RoundTripsOriginalRequestBinding：[BR-20/AC-55] 合法响应验证、密文不含明文、方法/路径/作用域/Nonce/请求摘要不同的原请求均拒绝`、`framework/middleware/security_test.go:1369 Test_ProtectResponse_RejectsTamperedExpiredAndMalformedResponses：[BR-20/AC-55] 签名/密文/nonce/密钥标识/状态/时间篡改、缺体、非法状态、错误密钥签名、密文损坏与响应越窗均拒绝`、`framework/middleware/security_test.go:1521 Test_ProtectResponse_EnforcesLimitAndSupportsIndependentKeyRotation：[BR-22/AC-58] 响应明文上限精确边界；[BR-20/AC-54] 签名与加密密钥独立轮换，旧密钥响应仍可验证，新响应用当前活跃密钥`、`framework/middleware/security_test.go:1600 Test_ProtectResponse_ResponseFromTamperedRequestIsRejectedByBinding：不同原请求绑定不可接纳该响应`、`修复轮 2 回归：pipeline_test.go:800 业务自定义成功响应不被默认信封覆盖；pipeline_test.go:1088 Test_BuildPipeline_ResponseStatusSemantics 三例覆盖后置同状态 200、正文已写后状态变更被忽略、写正文前重复状态取最后值；pipeline_test.go:1275 覆盖缓冲已写但未提交 panic 的受保护 INTERNAL 接管、handler.Register 未提交 panic、已对外提交后不重写；失败信息补齐 got/want`、`修复轮 3：pipeline_test.go:1275 新增 handler.Register 内 c.String 后 panic 的受保护 INTERNAL 回归（旧正文与 panic 文本不泄漏），保留未写正文 panic、已对外层 writer 提交后不重写、业务自行写成功响应、普通成功与普通错误路径；全部 Fatalf 失败信息已补 got/want 与输入上下文`。
- **行为证据**：命令 `go test -mod=readonly -run '^$' -bench '^Benchmark_ProtectResponse$' -benchmem ./framework/middleware`；退出码 0；证据位置 `framework/middleware/security_test.go:1617 Benchmark_ProtectResponse：进程内使用固定 binding 与 1024B 明文，预热一次后 b.ReportAllocs/ResetTimer，循环 b.N 并保留最后一次 ProtectedResponse，覆盖 AES-256-GCM 封装与签名`、`最终候选 Windows Go 1.27.4 windows/amd64，Intel(R) Core(TM) i7-14700F，GOMAXPROCS 28（输出后缀 -28）：322434 次，3679 ns/op，5182 B/op，16 allocs/op；仅为进程内观测，不外推生产容量，真实容量仍由 Q-10/工程验证决定`、`环境：Microsoft Windows 11 家庭版 10.0.22631；Win32_ComputerSystem Manufacturer=edianyun、HypervisorPresent=True，约 64GB 内存；未检测到容器标记；非管理员会话无法枚举其它登录会话，共享机器状况未验证，不声明独占`。
- **行为证据**：命令 `go test -v -count=1 -run '^Test_(Register|ErrorResponder)_' ./framework/handler`；退出码 0；证据位置 `最终候选上退出 0；11 个顶层测试通过，含子测试共 58 PASS，0 FAIL；日志 %TEMP%/gin-admin-task-3.3-r3-final-handler.log`、`framework/handler/handler_test.go:1003 Test_ErrorResponder_PanicResponseTakeover：[BR-22/AC-59] 缓冲已写未提交时 RespondPanic 在 Written 检查前通过 IPanicResponseTakeover 接管并写 INTERNAL，旧缓冲/panic 文本不泄漏；已对外提交时 TakeOverPanic 返回 false 且不重写`、`既有 Test_Register_* 与 Test_ErrorResponder_* 全部回归通过（普通成功、绑定、错误映射、已提交边界、未提交 panic 恢复、业务已写成功响应不追加信封）`。
- **行为证据**：命令 `gofmt -l framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go framework/handler/response.go framework/handler/handler_test.go`；退出码 0；证据位置 `最终候选上输出为空，六个手写 Go 文件（含 handler/response.go、handler/handler_test.go）均符合 gofmt；无超过 120 字符的源码行`。
- **行为证据**：命令 `go vet ./framework/middleware ./framework/handler`；退出码 0；证据位置 `最终候选上无输出，middleware 与 handler 两个受影响包均通过 go vet`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck -root framework/middleware; go run ./openspec/scripts/rulecheck -root framework/handler`；退出码 0；证据位置 `最终候选上两个已改变包均输出 rulecheck: 通过（导出文档、I 前缀接口命名、格式等机械规则）；新增 IPanicResponseTakeover 与 TakeOverPanic 文档及测试替身断言均通过`。
- **行为证据**：命令 `wsl -d Ubuntu -- bash -lc "cd /mnt/e/project/src/refactor-gin-admin-backend && export GIT_DIR=/mnt/e/project/src/refactor/.git/worktrees/refactor-gin-admin-backend GIT_WORK_TREE=/mnt/e/project/src/refactor-gin-admin-backend && bash openspec/scripts/lint-rules.sh"`；退出码 0；证据位置 `最终候选上退出 0；R1 错误码未使用数值字面量、R2 无同义错误码常量、R3 导出接口 I 前缀、R4 pkg/ 未依赖 framework|internal|cmd 通过；R5 按脚本在无 scripts/generate-proto.sh 时跳过（仓库尚无协议生成链）；WSL 需用 GIT_DIR/GIT_WORK_TREE 覆盖 worktree 的 Windows .git 路径才能按 git ls-files 扫描`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `changeRoot=E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend；isPlanningComplete=true；仅确认变更根，不表示验收通过`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `Workflow structure check: OK；Implementation anchors not checked；只做结构与落位核对，不构成验收或独立复核；使用 DSH bundled Python 3.12.14`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir "E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend" --task 3.3 --base bd3f265794fc1c0ca1dbe3fda8a173a52d6842f0 --id-only`；退出码 0；证据位置 `最终定向验证前后两次均输出 tree:a34a2f443de57bffa2aaf40deb6a953dd9b9f78b；固定 base 为 bd3f265794fc1c0ca1dbe3fda8a173a52d6842f0；两次 ID 一致，验证后未再改动源码`。
- **行为证据**：命令 `go list -f '{{.ImportPath}} {{.Imports}}' ./framework/middleware ./framework/handler; go list -deps ./framework/middleware`；退出码 0；证据位置 `middleware 仅导入标准库与第三方 gin，以及本项目 platform-admin/framework/handler、platform-admin/framework/packet、platform-admin/pkg/uerror；项目传递依赖仅 framework/packet、framework/handler、pkg/uerror，无 internal、cmd、业务 protobuf/pb、pbconv、存储包或 tools，符合项目规范 §4.1/§4.2 组合层依赖`、`handler 只导入标准库、gin、validator、protobuf 运行时与 framework/packet、pkg/uerror，不导入 middleware 或其实现；middleware 导入 framework/handler 的新导出接口，单向无 import cycle`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `最终显示 M framework/handler/response.go、M framework/handler/handler_test.go、M openspec/changes/gin-admin-backend/tasks.md（tasks.md 为主执行者维护的审查回填，本实现者未触碰）与四个未跟踪 middleware 文件；本实现者未修改任务范围外其他文件，未提交未暂存`。
- **规范证据**：
  - 实现者：`implement-3-3`
  - 复核者：`review-3-3`
  - 复核候选：`tree:a34a2f443de57bffa2aaf40deb6a953dd9b9f78b`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.2 | 通过 | `pipeline.go:623-624,764-766` 仅在 finalize 外层 WriteHeader 后 markCommitted；未提交 panic 由 INTERNAL 接管（`771-777`、`handler/response.go:192-200`）；成功/失败信封经统一响应器 |
  | 项目规范 §1.4 | 通过 | `security.go:28-32,75-85,181-238`、`pipeline.go:61-85,340-354` 仅注入接口并传递最小身份/不透明栅栏，不接触业务持久化模型 |
  | 项目规范 §3.4.10 | 通过 | `pipeline.go:325-354` 只转交已验标识、Nonce 回执与 fence，无业务表/键/模型读取 |
  | 项目规范 §3.7.8 | 通过 | `pipeline.go:209-236,514-583`、`security.go:240-328` 仅运行时机制；`go list -deps` 无 internal/cmd/业务 protobuf/pb |
  | 项目规范 §3.7.14 | 通过 | `pipeline.go:98-108` Pipeline 只存注入配置与请求序号；Nonce 运行态由 INonceBarrier 注入，无业务裁决 |
  | 项目规范 §3.7.15 | 通过 | 接口在调用方包定义（`pipeline.go:55-59,75-85`、`security.go:28-32,200-238`）；只传 Identity/回执/fence；`IPanicResponseTakeover` 在 handler 消费方定义、middleware 实现，依赖倒置 |
  | 项目规范 §3.7.17 | 通过 | Ingress 先 Gate 后 Session；Session 仅从 Authorization 取 Bearer（`pipeline.go:216-236,505-512`），无令牌签发/账本/撤销逻辑 |
  | 项目规范 §4.2 | 通过 | `go list -deps` middleware 项目依赖仅 handler/packet/uerror；handler 不导入 middleware，无环、无 internal/cmd/pb |
  | 代码规范 §6.6.3 | 通过 | `pipeline.go:295-335,470-479,624-635`、`handler/response.go:192-200` 输出固定公开码/文案，无内部原因外泄 |
  | 代码规范 §6.7.3 | 通过 | `pipeline.go:537-570` 记录 ERROR+类型+堆栈并写 INTERNAL；`handler/response.go:192-200` 通过 IPanicResponseTakeover 在 Written 检查前接管；`pipeline_test.go:1389-1432` 真实 Register 缓冲 panic 用例通过 |
  | 代码规范 §7.3 | 通过 | `pipeline.go:566-582` 仅记 trace/method/route/status/duration/outcome；Recover/RespondPanic 不记 panic 文本；敏感日志断言 `pipeline_test.go:1268-1449` |
  | 代码规范 §7.4 | 通过 | `pipeline.go:514-523,645-652` 同步 trace/request 头；访问与异常日志均带 trace_id |
  | 代码规范 §9.3 | 通过 | `security.go:242-279,57-84,337-376,422-473` 验签/时间/作用域/Nonce/常量时间比较/GCM 有界；`pipeline.go:367-403` 有界读取；无真实密钥硬编码，未冻结 Q-09/Q-10 |
  | 代码规范 §10.1.2 | 通过 | 接口均调用方定义、最小化并 I 前缀导出；`handler/response.go:46-52` 的单方法接口，handler 不依赖 middleware 实现 |
  | 代码规范 §10.1.4 | 通过 | `pipeline.go:434,684,686`、`pipeline_test.go:763,782`、`security_test.go:49,81,143,225,274,309,362`、`handler_test.go:944-945` 均有编译期接口校验 |
  | 测试规范 §4.1 | 通过 | 覆盖正常/参数/状态/认证/错误映射/副作用/重放并发；`pipeline_test.go:911-945,1088-1147,1389-1432` 及 `handler_test.go:1003` 覆盖成功自写、状态语义、缓冲 panic、接管契约 |
  | 测试规范 §4.2.5 | 通过 | 独立 WSL `go test -v -mod=readonly -race -count=10 -run '^Test_' ./framework/middleware` 退出 0：220 顶层 PASS、1600 条 PASS、0 FAIL/SKIP/DATA RACE；handler `-race -count=1` 也通过 |
  | 测试规范 §4.3 | 通过 | `security_test.go:1617-1647` 用 testing.B、预热后 ResetTimer、ReportAllocs、b.N 并保留结果；独立复跑 300073 次、3786 ns/op、5182 B/op、16 allocs/op |
  | 测试规范 §5.2 | 通过 | `security_test.go` 用内存时钟/编解码/屏障/Gate/认证/限流替身，`handler_test.go:933-1000` 用内存 writer；无真实 DB/Redis/外部 HTTP，保留被测入口 |
  | 测试规范 §5.3 | 通过 | `pipeline_test.go:159,230`、`security_test.go:855,1223,1608` 等失败信息已含输入/got/want；本次修改测试断言独立抽检完整 |

- **复核结论**：`review-3-3` 第 3 轮复审通过；原成功正文/状态语义回归、handler.Register 缓冲 panic 接管和断言证据缺项均已解决，最终候选一致。

### Task 3.4: 适配飞书查询与独立事件回调

**Files:**
- Create: `internal/module/admin/directory.go`、`internal/module/admin/events.go`
- Test: `internal/module/admin/directory_test.go`、`internal/module/admin/events_test.go`
- 路径来源：`design.md` §3.3 放置决议第 147、148、149、150 行。

**规范条款：**
- 项目规范 §1.4
- 项目规范 §3.4.6
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §4.1
- 代码规范 §6.5.2
- 代码规范 §6.6.5
- 代码规范 §8.1.3
- 代码规范 §8.1.5
- 代码规范 §9.3
- 代码规范 §10.1.4
- 测试规范 §4.1
- 测试规范 §4.2.2
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 2.2 的 `IDirectory`、资格归并；2.1 的权威事务和事件唯一键。
- Produces: 使用 Gin 自身飞书应用的 `DirectoryClient` 与独立回调 `HandleFeishuEvent`，为回调路由和 2.5 注入可验证的证据。

**关联：** `R-03`、`R-04`、`R-05`；`BR-01`、`BR-02`、`BR-04`、`BR-05`、`BR-06`、`BR-07`、`BR-08`、`BR-21`；`AC-01`、`AC-02`、`AC-05`、`AC-06`、`AC-09`、`AC-11`、`AC-13`、`AC-14`、`AC-15`、`AC-20`、`AC-56`。

**依赖与前置条件：** 2.1、2.2 就绪。Q-08 已按 design §2.5 保守冻结，可接供应商字段、事件与验签映射；真实租户权限、回调联调和挑战流程现场验证仍属 EV-01。若复用已存在的 Gin 绑定，先完成 3.2；回调不进入 BFF 管线。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.4 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 用目标 `tenant_key` 与 `union_id` 匹配；忽略作为身份来源的 open_id、BFF 自报和未确认字段。把调用级与员工级超时、缺失、明确否定分别传回；带请求上下文取消和有界读取。
  - 回调校验来源、应用与租户，原子记录可信事件已应用结果与实际更新，不让失败提前吞掉可重投事件；不读取或修改 BFF 重放账本。旧归属、未知归属和无副作用重复回执按基线。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(LookupDirectory|HandleFeishuEvent)_' ./internal/module/admin`
  Expected: 异租户/应用和无效事件不改变状态，可信重复投递只产生一次业务效果；部分失败不等同离职，返回契约约定回执。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/directory.go internal/module/admin/directory_test.go internal/module/admin/events.go internal/module/admin/events_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.4` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/directory.go internal/module/admin/events.go internal/module/admin/directory_test.go internal/module/admin/events_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 适配飞书查询与独立事件回调" -- internal/module/admin/directory.go internal/module/admin/directory_test.go internal/module/admin/events.go internal/module/admin/events_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(LookupDirectory|HandleFeishuEvent)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/test-output.txt：18 个顶层测试、97 个子测试 PASS，0 FAIL，0 SKIP，EXIT_CODE=0；定向验证前后 candidate 输入均为 tree:ad0842f043e8f6a94c0c9a26d2cf58e0b4acd182（snapshot-before.txt、snapshot-after.txt）`、`internal/module/admin/directory_test.go: Test_LookupDirectory_ActiveEmployee/EmploymentMapping/SuperAdminMapping/ProfileMissingFields/ProviderFailuresDoNotInferDeparture/TokenFailures/TokenCacheAndConcurrency/BoundsAndCancellation/NewClientValidation（含 [BR-xx/AC-xx] 子测试名与等待令牌取消/截止用例）`、`internal/module/admin/events_test.go: Test_HandleFeishuEvent_RejectsUntrustedRequests/VerificationChallenge/TrustedContactEvents/AppliesQualificationEvidence/IgnoresUnknownTypeAndMissingUnion/IdempotentConcurrentDelivery/FailureDoesNotConsumeEvent/NewServiceValidation/EventRecordSQLitePersistence（含 [BR-xx/AC-xx] 子测试名）`。
- **行为证据**：命令 `CGO_ENABLED=1 (PATH 含 D:/TDM-GCC-64/bin) go test -race -mod=readonly -count=10 -run '^Test_(LookupDirectory|HandleFeishuEvent)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/race-output.txt：ok platform-admin/internal/module/admin；并发事件投递、令牌 in-flight 等待与取消/截止用例重复 10 次无 DATA RACE`。
- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_LoadFeishuSecrets_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/secrets-test-output.txt：env/file 引用解析与缺失/明文拒绝 PASS`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/package-test-output.txt：ok platform-admin/internal/module/admin`。
- **行为证据**：命令 `go vet ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/vet-output.txt：空输出，受影响包静态检查通过`。
- **行为证据**：命令 `gofmt -l internal/module/admin/directory.go internal/module/admin/directory_test.go internal/module/admin/events.go internal/module/admin/events_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/gofmt-output.txt：空输出，四个手写 Go 文件均无列出路径`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/rulecheck-output.txt：rulecheck: 通过（导出文档、结构体字段注释、gofmt）`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/workflow-check.txt：Workflow structure check: OK；Implementation anchors not checked；使用 DSH bundled Python 3.12.14`。
- **行为证据**：命令 `openspec status --change gin-admin-backend --json`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/openspec-status.json：changeRoot=E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend，与派发资料一致`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir E:/project/src/refactor-gin-admin-backend/openspec/changes/gin-admin-backend --task 3.4 --base ffda13f869391246937d629b8234e48c71daaadb --id-only`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/snapshot-before.txt 与 snapshot-after.txt：两次均输出 tree:ad0842f043e8f6a94c0c9a26d2cf58e0b4acd182，与固定 base 一致`。
- **行为证据**：命令 `git status --short --untracked-files=all`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.4/git-status.txt：M openspec/changes/gin-admin-backend/tasks.md（主执行者维护，本实现者未触碰）与 ?? internal/module/admin/directory.go、directory_test.go、events.go、events_test.go；本实现者未暂存、未提交、未勾选，未改其他任务文件`。
- **规范证据**：
  - 实现者：`implement-3-4`
  - 复核者：`review-3-4`
  - 复核候选：`tree:ad0842f043e8f6a94c0c9a26d2cf58e0b4acd182`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.4 | 通过 | IDirectory/DirectoryClient（`directory.go:127,182`）；替身仅在 *_test；事件存储/资格合并在 admin；SQL 只访问 admin_events |
  | 项目规范 §3.4.6 | 通过 | 新逻辑仅 `internal/module/admin`，未提升到 shared/pkg |
  | 项目规范 §3.4.8 | 通过 | 仅四声明文件；无 init/跨模块引用；SQL 仅 admin_events（`events.go:748-782`），与迁移列一致 |
  | 项目规范 §3.4.9 | 通过 | 权威资格状态/事件去重/审计仍归 admin，无 framework 持久化模型访问 |
  | 项目规范 §4.1 | 通过 | imports 仅标准库、gorm、packet（测试）、uerror、pb；无 cmd/bootstrap/tools/其他模块 |
  | 代码规范 §6.5.2 | 通过 | 错误消息/回执不含密钥、签名原文、原始回调体；`events_test.go:138-168` 断言回执不含 token/encrypt key/app_id |
  | 代码规范 §6.6.5 | 通过 | 无盲目重试；错误用 `%w` 保留原因链并映射错误码（`events.go:288-292` 等） |
  | 代码规范 §8.1.3 | 通过 | I/O 入口 ctx 首参（`directory.go:182,47`、`events.go:133,748,770`），不存 context |
  | 代码规范 §8.1.5 | 通过 | `directory.go:229-282` 锁内仅 token/validUntil/inflight 状态，HTTP fetch 锁外；等待者 select pending.done/ctx.Done，取消/截止及时返回 |
  | 代码规范 §9.3 | 通过 | 参数有界校验、URL 转义、SQL 全参数化（`events.go:752-781`）、无硬编码生产密钥 |
  | 代码规范 §10.1.4 | 通过 | `directory.go:127`、`events.go:745` 及测试替身有编译期接口断言 |
  | 测试规范 §4.1 | 通过 | 正常/参数/来源认证/错误映射/副作用/幂等/并发/取消均覆盖；错误码、回执 code/msg 与构造拒绝测试见 `directory_test.go:41-64,1204-1302`、`events_test.go:138-168,1644-1729` |
  | 测试规范 §4.2.2 | 通过 | 通道屏障、等待者截止/取消用例（`directory_test.go:828-989`）；`-race -count=10` 通过且无 time.Sleep |
  | 测试规范 §5.2 | 通过 | RoundTripper/受控时钟/内存事务与目录替身/SQLite，无真实外部 I/O；保留被测入口 |
  | 测试规范 §5.3 | 通过 | 具体 `*UError` code、回执字段、状态/副作用断言；helper 标 t.Helper，got/want；旧弱断言已补强 |

- **复核结论**：`review-3-4` 第 1 轮复审通过；令牌锁外 I/O 与 ctx-aware 等待、错误码/回执断言、通道屏障及 challenge 三字段校验均已闭环。

### Task 3.5: 注册后台模块及版本化业务端点

**Files:**
- Create: `internal/module/admin/module.go`、`internal/module/admin/routes.go`、`internal/module/admin/handlers.go`
- Modify: `framework/middleware/pipeline.go`（传递已验 purpose）、`framework/middleware/security.go`（校验 purpose 允许值）
- Test: `internal/module/admin/routes_test.go`、`framework/middleware/pipeline_test.go`、`framework/middleware/security_test.go`
- 路径来源：`design.md` §3.3 放置决议第 162、163、164、165 行。

**规范条款：**
- 项目规范 §1.2
- 项目规范 §1.3
- 项目规范 §1.4
- 项目规范 §3.4.8
- 项目规范 §3.4.9
- 项目规范 §3.4.10
- 项目规范 §3.7.15
- 项目规范 §4.1
- 代码规范 §6.3.3
- 代码规范 §6.5.4
- 代码规范 §6.6.3
- 代码规范 §8.1.3
- 代码规范 §9.3
- 代码规范 §10.1.4
- 测试规范 §4.1
- 测试规范 §4.2.3
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 1.4 的 BFF ProtoJSON 契约；2.2–2.8 的核心用例；3.1–3.4 的生命周期、处理器、管线接口和独立回调。
- Produces: `admin.Module`、BFF 与飞书各自注册入口、Method + 注册路由权限表、统一错误码输入及鉴权、安全门的装配适配。

**关联：** `R-01`、`R-02`、`R-03`、`R-06`、`R-07`、`R-08`；`BR-01`、`BR-02`、`BR-07`、`BR-09`、`BR-10`、`BR-11`、`BR-12`、`BR-17`、`BR-18`、`BR-19`、`BR-20`、`BR-21`、`BR-22`、`BR-23`；`AC-01`、`AC-16`、`AC-17`、`AC-23`、`AC-31`、`AC-32`、`AC-33`、`AC-35`、`AC-45`、`AC-46`、`AC-49`、`AC-50`、`AC-51`、`AC-52`、`AC-53`、`AC-56`、`AC-57`、`AC-59`。

**依赖与前置条件：** 所接的用例及框架接口就绪。Q-09 已按 design §2.4 冻结，可以据此承诺线行为；Q-12/Q-13 已按 design §2.5 保守冻结，未确认分支拒绝且不默认授权。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.5 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 让模块显式注册路由；查询与写入只复用对应的业务裁决，普通路由不跳过 BFF 安全门。模块反向依赖框架使用方接口或上层构造，不让框架引用内部模型。
  - 协议转换层输出 ProtoJSON 结构及生成枚举，保留内部错误链而不公开；仅确定未执行且仍可按基线恢复的 Access 过期能够输出 `TOKEN_EXPIRED`，其他拒绝和未知结果保持可区分。 登录另校验声明身份、认证时刻、期限、作用域和独立登录结果 ID，不用传输签名本身替代声明裁决。
  - 模块托管复核组件，回调保留独立入口；在进程内调用实际已注册路由，逐入口核对认证、鉴权、参数、错误映射和副作用，包含同注册路径不同方法与未登录但需要栅栏的登录/刷新。
  - 按 design §2.4，把签名已验证 purpose 通过 `middleware.RequestContext.Purpose` 交给 admin handler；middleware 拒绝未知 purpose，handler 拒绝路由与 purpose 不匹配，Query/Write 活动记账只使用实际已验 interactive 用途，补 `[BR-09/AC-26]` 正反测试（background/refresh/失败不续期、浏览器自报无影响）。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(RegisterRoutes|BFFRoute|EventRoute|Module)_' ./internal/module/admin`
  Expected: 匹配的路由与权限表一一相符；拒绝和错误映射不产生不允许的写入/审计或响应泄漏，飞书路径不暴露 BFF 方法。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/module.go internal/module/admin/routes.go internal/module/admin/handlers.go internal/module/admin/routes_test.go framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.5` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/module.go internal/module/admin/routes.go internal/module/admin/handlers.go internal/module/admin/routes_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 注册后台模块及版本化业务端点" -- internal/module/admin/module.go internal/module/admin/routes.go internal/module/admin/handlers.go internal/module/admin/routes_test.go framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(RegisterRoutes|BFFRoute|EventRoute|Module)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/test-output.txt：退出码 0；13 个顶层测试、110 个 PASS、0 FAIL、0 SKIP；含新增 [BR-09/AC-26] Test_BFFRoute_ActivityPurpose 表驱动正反用例`、`.superpowers/sdd/gin-admin-backend/task-3.5/snapshot-before.txt 与 snapshot-after.txt 均为 tree:20a7980d2c5f1ba66dcf2d9bc2b65e1e1ea6775c`。
- **行为证据**：命令 `go test -v -mod=readonly -count=1 ./framework/middleware`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/middleware-test-output.txt：退出码 0；24 个顶层测试、169 个 PASS、0 FAIL、0 SKIP；含 Test_VerifyRequest_PurposeAllowlist 与 Test_BuildPipeline_RequestContextCarriesVerifiedPurpose`。
- **行为证据**：命令 `CGO_ENABLED=1 (PATH 含 D:/TDM-GCC-64/bin) go test -race -mod=readonly -count=10 -run '^Test_(RegisterRoutes|BFFRoute|EventRoute|Module)_' ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/race-output.txt：ok platform-admin/internal/module/admin；admin 目标测试重复 10 次无 DATA RACE`。
- **行为证据**：命令 `CGO_ENABLED=1 (PATH 含 D:/TDM-GCC-64/bin) go test -race -mod=readonly -count=10 ./framework/middleware`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/middleware-race-output.txt：ok platform-admin/framework/middleware；middleware 包重复 10 次无 DATA RACE`。
- **行为证据**：命令 `go vet ./internal/module/admin ./framework/middleware`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/vet-output.txt：空输出，两个受影响包静态检查通过`。
- **行为证据**：命令 `gofmt -l internal/module/admin/module.go internal/module/admin/routes.go internal/module/admin/handlers.go internal/module/admin/routes_test.go framework/middleware/pipeline.go framework/middleware/security.go framework/middleware/pipeline_test.go framework/middleware/security_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/gofmt-output.txt：空输出，八个任务 Go 文件均无需格式修正`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/workflow-check.txt：Workflow structure check: OK（Implementation anchors not checked）`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.5/rulecheck-output.txt：rulecheck: 通过`。
- **规范证据**：
  - 实现者：`implement-3-5`
  - 复核者：`review-3-5`
  - 复核候选：`tree:20a7980d2c5f1ba66dcf2d9bc2b65e1e1ea6775c`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.2 | 通过 | `module.go:70-125,152-159` 业务码映射来自 pb 枚举且与 error_code.proto 一致；`routes.go:266-278` 统一 handler+ErrorResponder；无手写信封，装配码用 packet.UNKNOWN |
  | 项目规范 §1.3 | 通过 | `module.go:62-66,238-258` 实现 lifecycle.IComponent；`routes.go:150-263,324-338` 两个显式注册入口；无 init/全局注册，NewModule 不启协程；启停测试 `routes_test.go:2713-2746` |
  | 项目规范 §1.4 | 通过 | `module.go:32-45,127-231` 显式注入；框架经 RequestContext 的已验身份/栅栏/用途与 NonceReceipt 使用结果，不读业务内部模型 |
  | 项目规范 §3.4.8 | 通过 | 仅更新后 Files 的 8 个文件；module/routes/handlers 按职责分文件，无 init，不引用其他模块私有实现 |
  | 项目规范 §3.4.9 | 通过 | `module.go:48-60,162-216` 会话/资格/查询/写入/安全门/复核由 admin 用例持有；purpose 校验是入口协议层，活动/会话规则仍在 admin |
  | 项目规范 §3.4.10 | 通过 | 框架仅新增已验 Purpose string（`pipeline.go:71-77,351-355`）；IIngressGate/IAuthenticator 由 admin 实现，不共享内部模型/表键 |
  | 项目规范 §3.7.15 | 通过 | 使用方接口由 framework/middleware 定义、admin Module 实现；middleware 不导入 admin，RequestContext 只携最小已验身份/栅栏/用途 |
  | 项目规范 §4.1 | 通过 | middleware 改动未新增 internal 导入；admin 仅用框架公开契约/pb/uerror/gin/标准库；go build ./... 与 import 核对通过 |
  | 代码规范 §6.3.3 | 通过 | 失败均 uerror + pb 枚举；purpose 失配走 INVALID_REQUEST，合法性白名单在 security；无错误码数值字面量/同义常量 |
  | 代码规范 §6.5.4 | 通过 | 响应只经 ErrorResponder 取固定公开 msg；内部 purpose 文案不直出；403 不泄漏权限的断言保留 |
  | 代码规范 §6.6.3 | 通过 | 唯一对外映射边界 handler.Register→ErrorResponder；非法 purpose 在 VerifyRequest 框架拒绝，handler 路由失配业务拒绝，错误可区分且保留原因链 |
  | 代码规范 §8.1.3 | 通过 | gin 入口 I/O 派生自 c.Request.Context()；新增 purpose 校验为纯上下文读取；Module 适配器 ctx 首参，不存 context |
  | 代码规范 §9.3 | 通过 | purpose 先做四值白名单审计且位于 Nonce/安全门前（`security.go:257-262,289-297`），pipeline 仅转交已验值（`:351-355`），handler 按路由匹配（`handlers.go:66-90,109-152,375-378,407-410`） |
  | 代码规范 §10.1.4 | 通过 | `module.go:62-66` 三个接口编译期校验；测试替身校验保留（`routes_test.go:80,104-107,242,271`） |
  | 测试规范 §4.1 | 通过 | 13 个 `[BR-09/AC-26]` 用例 `routes_test.go:1599-1930` 覆盖 interactive/background/refresh/失败/未授权/浏览器自报/路由失配/缺/未知 purpose；middleware 白名单/转交 `security_test.go:1107-1159`、`pipeline_test.go:804-877`；原路由维度保留 |
  | 测试规范 §4.2.3 | 通过 | 本层无新增锁/裁决点；版本冲突由既有 mutation 用例比较，路由只验映射与无副作用；两包 -race 通过且不冒充 DB 唯一约束 |
  | 测试规范 §5.2 | 通过 | `routes_test.go:368-403` 内存事务/受控时钟/目录替身，测试入口按路由写 RequestContext；无真实外部 I/O，保留真实路由/handler/用例入口 |
  | 测试规范 §5.3 | 通过 | 新测试断言具体 HTTP/业务码/状态/活动字段并含 got/want；helper t.Helper；拒绝状态不变；旧断言未削弱（两处 !=200 为后续改进） |

- **复核结论**：`review-3-5` 第 1 轮复审通过；middleware 四值白名单、RequestContext.Purpose 转交、admin 路由与用途匹配及 AC-26 正反测试均已闭环，原 16 项通过项保持。

### Task 3.6: 装配生产适配器和受限入口，交付构建目标

**Files:**
- Create: `internal/bootstrap/bootstrap.go`、`cmd/admin/main.go`、`Makefile`
- Modify: `internal/module/admin/store.go`、`internal/module/admin/session.go`、`internal/module/admin/security.go`、`internal/module/admin/module.go`、`internal/config/config.go`、`configs/local/config.example.yaml`（仅必要的最小生产构造/配置字段）
- Modify: `internal/config/config_test.go`（对应配置测试）
- Test: `internal/bootstrap/bootstrap_test.go`
- 路径来源：`design.md` §3.3 放置决议第 169、170、171、172 行。

**规范条款：**
- 项目规范 §1.1
- 项目规范 §1.3
- 项目规范 §1.4
- 项目规范 §1.5
- 项目规范 §3.8.1
- 项目规范 §3.8.8
- 项目规范 §3.9
- 项目规范 §4.1
- 项目规范 §4.3
- 代码规范 §6.3.3
- 代码规范 §8.1.5
- 代码规范 §9.3
- 代码规范 §10.1.4
- 测试规范 §4.1
- 测试规范 §4.2.4
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 1.2 的归一化配置、1.3 迁移基线、2.3 部署证据边界、3.1–3.5 模块与框架构造器、3.7 的 BFF v1 规范化器/编解码适配器、现有连接池。
- Produces: `bootstrap.Build` 与单一 `cmd/admin`；显式基础设施→模块→传输依赖图，`make build` 产出到 output，`make test` 为项目统一测试入口。

**关联：** `R-01`、`R-02`、`R-03`、`R-09`；`BR-19`、`BR-20`、`BR-21`、`BR-23`；`AC-50`、`AC-51`、`AC-52`、`AC-56`、`AC-60`、`AC-61`、`AC-64`。

**依赖与前置条件：** 所装配的构造器已提交，且 3.7 的 `framework/middleware/bff_v1.go` 适配器已可用。Q-10 确认实际运行配置；Q-11 已按 design §2.4 冻结结构边界，但仍不得虚构可用的生产恢复证据，证据不全时保持关闭并告警。EV-02/EV-03 需另行授权、真实设施和相应观测。Windows 缺 make 时，编译使用本任务 Go 命令并将 make 目标执行记未验证；预备好真实 Git Bash 与 GNU Make 后补其定向检查。

**边界调整记录：** 实施中发现生产 opener、刷新结果保护器/告警 sink、Redis Nonce/限流与复核运行参数无可注入实现；经审查允许本任务在既有 admin 构造文件追加最小导出构造器、在 bootstrap 中实现传输/部署适配器，并仅在 Q-10 必需时扩展 config。不得复制 admin 私有持久化模型或绕过业务构造器，Q-10 缺失值必须由显式配置注入，不给未确认生产默认值。

**补充边界：** 允许 Module 暴露最小安全门/恢复组件访问器供组合根调用，并在 config 增加独立的飞书回调监听地址及 BFF active/previous key_id、review runtime 等必要的显式运行参数（严格校验，无静默默认）；两份监听器分别只挂 BFF 与飞书路由，共享服务生命周期但入口隔离。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.6 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 显式装配已有 MySQL、Redis 单写端客户端、飞书客户端和安全证据提供方式；启动/释放与使用不交错，连接自动恢复不是安全恢复，关键写不隐式重试。直接构造的配置先校验；环境或证据不能确认时不放行业务。
  - 组装两个独立路由集和 HTTPS 传输，仅符合证书运维条件才开启 mTLS 要求并校验身份。入口只加载、装配和运行；不通过公网回调暴露业务。装配期失败用框架 UNKNOWN 做内部诊断。
  - 加可覆盖构建参数的 build/test 目标；定向检查 build 输出及 test 配方不带真实服务依赖，本任务不执行全仓测试。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -v -mod=readonly -count=1 -run '^Test_(Build|StartupRollback|RouteIsolation|SecurityWiring)_' ./internal/bootstrap`
  Expected: 直接配置校验、依赖顺序、故障回滚、独立路由集、证据不全拒绝与条件 mTLS 均可进程内观察。
  Run: `go build -mod=readonly -o output/admin.exe ./cmd/admin`
  Expected: 只编译入口并在约定目录产出 Windows 二进制；不启动服务。其他平台用对应的 output/admin 名称。
  Run: `make build`
  Expected: GNU Make 与真实 Git Bash/受支持的 POSIX 环境齐备时执行；产物位于 output 且未跟踪，无真实服务依赖。
  Run: `make -n test`
  Expected: 装有 Make 时静态核对 test 为统一入口，不执行全量测试；工具缺失不是该检查通过。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/bootstrap/bootstrap.go internal/bootstrap/bootstrap_test.go cmd/admin/main.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.6` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/bootstrap/bootstrap.go cmd/admin/main.go Makefile internal/bootstrap/bootstrap_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 装配生产适配器和受限入口，交付构建目标" -- internal/bootstrap/bootstrap.go internal/bootstrap/bootstrap_test.go cmd/admin/main.go Makefile openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -v -mod=readonly -count=1 -run '^Test_(Build|StartupRollback|RouteIsolation|SecurityWiring)_' ./internal/bootstrap`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/bootstrap-test-output.txt：退出码 0；6 个顶层测试、31 个子测试、37 个 PASS、0 FAIL、0 SKIP`、`internal/bootstrap/bootstrap_test.go：Test_Build_ValidatesConfiguration（含仓库样例装配、缺失 Q-10/密钥/入口配置拒绝）、Test_Build_ExplicitComponentOrder、Test_Build_ProductionAdapters（protector/限流/Redis Nonce 屏障/告警 sink）、Test_StartupRollback_Lifecycle（AC-60/61/64 回滚、逆序、幂等、有界停机）、Test_RouteIsolation_BFFAndFeishu、Test_SecurityWiring_MTLSAndEvidence（条件 mTLS、真实 TLS 握手、证据缺失/不完整关闭告警且无写事务）`。
- **行为证据**：命令 `go build -mod=readonly -o output/admin.exe ./cmd/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/build-output.txt：退出码 0，空输出；output/admin.exe 已生成且 output/ 被 .gitignore 忽略、未跟踪`、`cmd/admin/main.go：仅 -config/ADMIN_BACKEND_CONFIG 加载配置、bootstrap.Build 与 app.Run(signal context)，不启动额外服务`。
- **行为证据**：命令 `make build`；退出码 1；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/make-build-output.txt：'make' is not recognized...；本机 PATH 与 Git 安装均无 GNU make/gmake，目标未实测（未记为通过）；Makefile 待预备真实 Git Bash + GNU Make 补验证`。
- **行为证据**：命令 `make -n test`；退出码 1；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/make-test-output.txt：'make' is not recognized...；make 缺失，test 配方静态核对未执行；Makefile 源码中 test 为 go test -mod=readonly ./... 统一入口`。
- **行为证据**：命令 `go test -v -mod=readonly -count=1 ./internal/config`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/config-test-output.txt：退出码 0；7 个顶层测试全部 PASS，含旧样例 Load、直接构造校验、Q-10 运行参数结构与校验、YAML/环境变量解码、config.example.yaml 在补齐合成字段后可加载与 ValidateRuntime`。
- **行为证据**：命令 `go test -mod=readonly -count=1 ./internal/module/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/admin-regression-output.txt：退出码 0；admin 模块回归全部通过，store opener 导出重命名与 Module.SecurityGate 访问器未破坏既有测试`。
- **行为证据**：命令 `CGO_ENABLED=1 (PATH 含 D:/TDM-GCC-64/bin) go test -race -mod=readonly -count=10 -run '^Test_(Build|StartupRollback|RouteIsolation|SecurityWiring)_' ./internal/bootstrap`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/bootstrap-race-count10-output.txt：退出码 0；ok platform-admin/internal/bootstrap，10 次重复未报告 DATA RACE`。
- **行为证据**：命令 `go vet -mod=readonly ./internal/bootstrap ./internal/config ./internal/module/admin ./cmd/admin`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/vet-output.txt：退出码 0，空输出，4 个受影响包静态检查通过`。
- **行为证据**：命令 `gofmt -l internal/bootstrap/bootstrap.go internal/bootstrap/bootstrap_test.go cmd/admin/main.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/gofmt-output.txt：退出码 0，空输出；另已对 internal/config/config.go、config_test.go、internal/module/admin/store.go、module.go 执行 gofmt 无差异`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/rulecheck-output.txt：退出码 0；rulecheck: 通过`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/workflow-check-output.txt：退出码 0；Workflow structure check: OK（Implementation anchors not checked）`。
- **行为证据**：命令 `python -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir openspec/changes/gin-admin-backend --task 3.6 --base 233606104764d204dfab228b0fe2e0bab346fd42 --id-only（执行前后各一次）`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.6/snapshot-before.txt 与 snapshot-after.txt：退出码 0，两次均为 tree:ebefd46083ae7854ae4285b5eed0afece9b1ec1e，与 implementer-result.json candidate 一致`、`.superpowers/sdd/gin-admin-backend/task-3.6/head.txt：HEAD=233606104764d204dfab228b0fe2e0bab346fd42，与固定 base 一致；git-status-output.txt 仅列本任务路径与 lead 维护的 tasks.md`。
- **规范证据**：
  - 实现者：`implement-3-6`
  - 复核者：`review-3-6`
  - 复核候选：`tree:ebefd46083ae7854ae4285b5eed0afece9b1ec1e`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.1 | 通过（make 执行未验证） | `bootstrap.go:100-113` Validate+ValidateRuntime；`config.go:171-236,240-293,787-850`；`Makefile:1-24` build/test 可覆盖且输出 output；go build/test/vet/gofmt 均退出 0；GNU make 不在本机，make 目标未实测 |
  | 项目规范 §1.3 | 通过 | `bootstrap.go:160-186` 注册顺序 MySQL→Redis→admin→security.recovery→BFF→飞书；`:190-220` 委托 lifecycle.Manager；`bootstrap_test.go:886-1005` 覆盖正序、失败回滚、逆序、重复/超时停机 |
  | 项目规范 §1.4 | 通过 | `bootstrap.go:345-479` 经注入接口装配 protector/告警/限流/Nonce/事务 opener；opener 在 admin（`store.go:828-861`），生产适配器在组合根，测试替身仅 _test；框架不触 admin 私有模型 |
  | 项目规范 §1.5 | 通过 | 无生成物改动；`output/` 被忽略且未跟踪；未提交密钥/临时文件，docs 不引用本次命令 |
  | 项目规范 §3.8.1 | 通过 | 仅新增 `cmd/admin/main.go`，只加载 -config/ADMIN_BACKEND_CONFIG、Build、Run signal ctx，无路由/业务/SQL/DTO |
  | 项目规范 §3.8.8 | 通过 | `bootstrap.go:104-113` 装配前校验；`:276-319,423-479` 只装配部署适配器；`:284-288` admin 私有配置交 admin.ParseOptions；config 不导入业务模块；BFF/飞书由 admin 各自注册 |
  | 项目规范 §3.9 | 通过（make 执行未验证） | `Makefile` build/test 与可覆盖选项，产物 output/；example 配置全合成/env 引用并声明非生产；无迁移/生成物改动 |
  | 项目规范 §4.1 | 通过 | `go list` 核实 bootstrap 仅引入 admin/config/framework(lifecycle,handler,middleware,packet,transport)/pkg/pb；cmd 仅 bootstrap/config/packet/uerror/gin；无越界直接导入 |
  | 项目规范 §4.3 | 通过 | cmd 无业务/路由；framework/pkg 无反向依赖；无手改 pb、同义错误码、跨模块私有表、硬编码密钥或构建产物 |
  | 代码规范 §6.3.3 | 通过 | 新装配/启动错误统一 `packet.ErrorCode_UNKNOWN`（`bootstrap.go:105,268,286,504` 等），uerror+`%w`，无数字错误码/同义常量，模块业务码透传 |
  | 代码规范 §8.1.5 | 通过 | Build 监听清理 defer `:138-149`、第二监听失败关闭第一 `:601-605`、`closeBuildListeners:611-623`；HTTPServer 自身负责启动失败/Stop 清理 |
  | 代码规范 §9.3 | 通过 | 密钥仅 env:/file:（`:686-713`），错误不回显；TLS≥1.2、mTLS 校验 `:563-587`；AES-256-GCM 随机 nonce `:855-927`；Nonce 键 SHA-256 `:1103-1107`；无硬编码密钥 |
  | 代码规范 §10.1.4 | 通过 | 修复轮已补 `systemClock`（`bootstrap.go:683`）、`bootstrapTestClock`、`bootstrapTestWrappedComponent` 的 var _ 断言；其余新增适配器/组件编译期断言保留 |
  | 测试规范 §4.1 | 通过 | `bootstrap_test.go:404-589` 配置/缺省失败/顺序/BFF未签名拒绝；`:886-1005` 启停回滚/有界停机；`:1008-1058` 路由隔离；`:1198-1398` mTLS/证据拒绝；`:592-809` 保护器/限流/Nonce/告警（含4096键窗口边界） |
  | 测试规范 §4.2.4 | 通过 | `bootstrap_test.go:725-750` 8路并发 Nonce 仅1成功；修复轮 `-race -count=10` bootstrap 退出0；复跑 `-race -count=1` 通过，测试时钟有 mutex |
  | 测试规范 §5.2 | 通过 | 只替换 DBFactory/RedisFactory（miniredis）/Opener/Listeners/Clock/证书临时文件；无真实 DB/Redis/飞书访问；回环 HTTPS 仅进程内传输验证 |
  | 测试规范 §5.3 | 通过 | 具体错误码/返回值断言，got/want，helper t.Helper；`:1265-1280,1308-1310` 断言证据不全无写事务；`:805-807` 告警日志不含 token |

- **复核结论**：`review-3-6` 第 1 轮复审通过；编译期接口断言和限流器 4096 键窗口推进边界已修复；除本机无 GNU make 导致的 make 目标未验证外，其余任务检查通过。

### Task 3.7: 交付 BFF 对接样例并回放关键失败场景

**Files:**
- Create: `internal/module/admin/test/testdata/bff_v1.json`、`docs/bff-admin-v1.md`
- Create: `framework/middleware/bff_v1.go`
- Test: `internal/module/admin/test/bff_test.go`、`framework/middleware/bff_v1_test.go`
- 路径来源：`design.md` §3.3 放置决议第 166、167、168 行及 BFF v1 线协议规范化与编解码行。

**规范条款：**
- 项目规范 §1.2
- 项目规范 §1.5
- 项目规范 §3.4.8
- 项目规范 §3.9
- 项目规范 §3.7.14
- 项目规范 §3.7.17
- 代码规范 §7.3
- 代码规范 §9.3
- 测试规范 §4.1
- 测试规范 §5.1
- 测试规范 §5.2
- 测试规范 §5.3

**Interfaces:**
- Consumes: 已冻结的线协议、3.3 的保护机制和 3.5 的真实路由用例；由合成向量、假时钟和飞书/数据依赖替身驱动。
- Produces: 供 BFF 可复跑的签名、登录、刷新及拒绝向量；文档描述可恢复过期与结果不明的不同处置。

**关联：** `R-03`、`R-06`、`R-08`、`R-09`、`R-10`；`BR-01`、`BR-09`、`BR-10`、`BR-11`、`BR-17`、`BR-19`、`BR-20`、`BR-24`；`AC-01`、`AC-03`、`AC-23`、`AC-28`、`AC-29`、`AC-30`、`AC-31`、`AC-32`、`AC-45`、`AC-46`、`AC-50`、`AC-51`、`AC-52`、`AC-53`、`AC-54`、`AC-55`、`AC-63`。

**依赖与前置条件：** 1.4、3.3、3.5 完成所需冻结分支，不依赖真实环境或 BFF 的生产实现；Q-09 已按 design §2.4 冻结，任务 3.7 落成样例和传输适配器。EV-01–EV-03 独立于此测试。

- [x] **Step 0: 写前读规（IMPLEMENTATION）**
  - 本人从实际工作树根读 `AGENTS.md`，按 `IMPLEMENTATION` 白名单读《项目规范》《代码规范》和命中的《测试规范》原文及上方每条叶子；补入实际命中条款和证据行。写入或运行生成命令前，记录实际工作树、关键条款及其落实；规范读不到、路径或归属冲突时只停受影响部分、退回设计。
  - 逐任务固定实现基线；SDD 主执行者先确认草稿目录已被 Git 忽略，若任务 1.1 还未提交则先使用已忽略的本地执行位置或入口排除规则。使用 `python -X utf8 openspec/scripts/sdd_candidate.py dispatch --change-dir openspec/changes/gin-admin-backend --task 3.7 --role implementer` 生成派发材料。前序任务、他人和旧摘要不能替代本人读规。
- [x] **Step 1: 实现**
  - 只使用合成密钥、声明和凭证；逐步复跑合法签名、被篡改/重复 Nonce、响应原请求绑定、登录一次消费、过期、轮换同尝试命中、不同尝试竞争与明确重用。文档的测试入口与实际版本一致。
  - 在 `framework/middleware/bff_v1.go` 实现 `ISignatureCanonicalizer` 与 `ITransportCodec` 的 BFF v1 生产适配器，严格遵循 design §2.4 的信封字段、签名规范字节、时间窗/base64url 约束和响应绑定格式；框架包不导入业务生成码。样例与测试用同一实现独立验证。
  - 把 BFF 重试行为限制在样例/对接说明，不实现 BFF 服务。验证可信 `TOKEN_EXPIRED` 且未执行才刷新并补发一次；补发照常查实时权限/版本。未知结果、签名无法验证或普通 401 不触发重试，先查状态或人工确认。
  - 以最小合成负例复跑安全状态不明和旧凭证不能恢复；不把真实应用权限、网络隔离或多实例恢复标记为通过。
  - 按基线关联场景先写定向测试再实现：子测试名含 `[BR-xx/AC-xx]`，使用受控时钟或依赖输出，只替换外部 I/O；保留被测入口，断言允许或禁止的状态及副作用。若本任务只覆盖一个边界，证据注明未测的后续边界。
- [x] **Step 2: 定向验证**
  Run: `go test -mod=readonly -v -count=1 -run '^Test_(BFFVectors|WriteRetryContract|RecoveryContract)_' ./internal/module/admin/test`
  Expected: 所有约定的正反用例运行；断言实际 Gin 返回值、是否进入处理、轮换和写入次数与审计，且无外部服务调用。
  Run: `go test -mod=readonly -v -count=1 ./framework/middleware`
  Expected: BFF v1 规范化/编解码与既有 middleware 回归全部通过。
  失败只修复并复跑受影响检查；命令实际匹配的用例、退出码、跳过项或环境限制均如实记录。
- [x] **Step 3: 写后检查与独立规范复核**
  - 对照固定基线用 `git status --short --untracked-files=all` 核对真实改动与生成物；Step 2 结果仅在后续改动影响时重跑。以 `openspec status --change gin-admin-backend --json` 的 `changeRoot` 确认当前变更，运行 `python -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend` 核对结构/落位，只检查本任务文件及受影响包，不跑全量门禁。
  - 手写及已生成 Go 范围：`gofmt -l internal/module/admin/test/bff_test.go framework/middleware/bff_v1.go framework/middleware/bff_v1_test.go` 无列出路径才通过；其他改动仅按本任务条款检查。未执行或不支持的检查不能记通过。
  - 实现者记录受测候选、定向命令与证据位置，停在未提交状态。主执行者用 `python -X utf8 openspec/scripts/sdd_candidate.py prepare-review --change-dir openspec/changes/gin-admin-backend --task 3.7` 取固定 `tree` 候选标识、manifest 和派发材料，固定基线与实际受测内容必须一致；旧报告无基线时显式传入实际受测的 `--base`。
  - 将派发材料交给 fresh、非实现者；其本人读规范原文，逐条对同一候选快照回报署名、候选 ID、结论和文件位置或证据。无独立复核则记「未验证」、停止。发现问题集中修复，只重跑受影响检查，形成新候选复审（最多 5 轮）；仍不通过则停，不以 ruling / parked 放行。
- [x] **Step 4: 提交（仅同一候选独立复核通过后）**
  主执行者核对候选 ID、范围和证据，回填同一变更的任务记录；将 `$manifest` 指向 Step 3 返回的该候选 manifest。在 PowerShell 中逐行执行并在失败时停止。只提交被复核的任务路径与本变更记录；内容变化须先重审，校验通过才确认任务完成。

  ```powershell
  git add --intent-to-add -- internal/module/admin/test/testdata/bff_v1.json docs/bff-admin-v1.md internal/module/admin/test/bff_test.go framework/middleware/bff_v1.go framework/middleware/bff_v1_test.go openspec/changes/gin-admin-backend
  git commit --only -m "feat: 交付 BFF 对接样例并回放关键失败场景" -- internal/module/admin/test/bff_test.go internal/module/admin/test/testdata/bff_v1.json docs/bff-admin-v1.md framework/middleware/bff_v1.go framework/middleware/bff_v1_test.go openspec/changes/gin-admin-backend
  python -X utf8 openspec/scripts/sdd_candidate.py verify --manifest "$manifest" --commit HEAD
  ```

- **行为证据**：命令 `go test -mod=readonly -v -count=1 -run '^Test_(BFFVectors|WriteRetryContract|RecoveryContract)_' ./internal/module/admin/test`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/admin-test-output.txt：退出码 0；6 个顶层测试、48 个 PASS（含子测试）、0 FAIL、0 SKIP；覆盖固定向量登录与真实路由、篡改/重放/时间窗/响应绑定、字段大小写别名与逻辑重复键拒绝、base64url 换行注入拒绝、TOKEN_EXPIRED 与未知结果、权限撤回与版本冲突下补发拒绝、恢复与安全代次`、`internal/module/admin/test/bff_test.go：Test_BFFVectors_FixedFixturesAndRouteLoginRefresh、Test_BFFVectors_RejectTamperReplayAndBindResponses、Test_WriteRetryContract_TokenExpiredOnlyAndUnknownNoRetry、Test_RecoveryContract_SecurityUnavailableRejectsAccessAndRefresh、Test_RecoveryContract_IncompleteEvidenceKeepsClosed、Test_RecoveryContract_NewGenerationRejectsOldCredentialsAndAllowsNewLogin`。
- **行为证据**：命令 `go test -mod=readonly -v -count=1 ./framework/middleware`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/middleware-test-output.txt：退出码 0；31 个顶层测试、269 个 PASS（含子测试）、0 FAIL、0 SKIP；含 BFF v1 规范化/编解码、严格字段拼写与 base64url 字符集、管线绑定与既有 middleware 回归`、`framework/middleware/bff_v1_test.go：Test_BFFV1Canonicalize_Vectors、Test_BFFV1Canonicalize_RejectsMalformedScope、Test_BFFV1Codec_DecodeRequest_AcceptsFrozenEnvelope、Test_BFFV1Codec_DecodeRequest_RejectsMalformedEnvelopes、Test_BFFV1Codec_StrictBase64URL、Test_BFFV1Codec_EncodeResponse_RoundTripAndRejectsInvalid、Test_BFFV1Pipeline_RequestResponseBindingAndDecryptOrder`。
- **行为证据**：命令 `CGO_ENABLED=1 (PATH 含 D:/TDM-GCC-64/bin) go test -race -mod=readonly -count=1 -run '^Test_(BFFVectors|WriteRetryContract|RecoveryContract)_' ./internal/module/admin/test`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/admin-race-output.txt：退出码 0；ok platform-admin/internal/module/admin/test，定向测试无 DATA RACE`。
- **行为证据**：命令 `CGO_ENABLED=1 (PATH 含 D:/TDM-GCC-64/bin) go test -race -mod=readonly -count=1 ./framework/middleware`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/middleware-race-output.txt：退出码 0；ok platform-admin/framework/middleware，无 DATA RACE`。
- **行为证据**：命令 `gofmt -l framework/middleware/bff_v1.go framework/middleware/bff_v1_test.go internal/module/admin/test/bff_test.go`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/gofmt-output.txt：退出码 0；输出为空，三个受测 Go 文件无需格式修正`。
- **行为证据**：命令 `go vet ./framework/middleware ./internal/module/admin/test`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/vet-output.txt：退出码 0；空输出，两个受影响包静态检查通过`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/sdd_candidate.py snapshot --change-dir openspec/changes/gin-admin-backend --task 3.7 --base a973693efd2724c5fa66c721ddf6723e3ad3b5bc --id-only`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/snapshot-before.txt 与 snapshot-after.txt：退出码 0，两次均为 tree:aa25f0ed90e1dd1953174df9005422f05cd87e7d，与 implementer-result.json 的 candidate 一致`、`git status --short --untracked-files=all：仅本任务 5 个新增文件以及 lead 维护的 openspec/changes/gin-admin-backend/design.md 与 tasks.md 修改`。
- **行为证据**：命令 `C:/Users/EDY/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/python/python.exe -X utf8 openspec/scripts/check-workflow.py --change-dir openspec/changes/gin-admin-backend`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/workflow-check.txt：退出码 0；Workflow structure check: OK（Implementation anchors not checked）`。
- **行为证据**：命令 `go run ./openspec/scripts/rulecheck`；退出码 0；证据位置 `.superpowers/sdd/gin-admin-backend/task-3.7/rulecheck-output.txt：退出码 0；rulecheck: 通过`。
- **规范证据**：
  - 实现者：`implement-3-7`
  - 复核者：`review-3-7`
  - 复核候选：`tree:aa25f0ed90e1dd1953174df9005422f05cd87e7d`

  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §1.2 | 通过 | 错误码/HTTP/msg 映射与 module.go 一致；统一响应器未变；测试断言可信业务错误和不可信框架错误 |
  | 项目规范 §1.5 | 通过 | 仅新增声明路径，无生成物改写；docs 命令路径与实际一致，fixture 全为合成数据 |
  | 项目规范 §3.4.8 | 通过 | `bff_test.go:906,1012,1202` 真实 admin.NewModule/RegisterBFF/Gin ServeHTTP；仅替换外部 I/O；新增拒绝无副作用真实路由测试 |
  | 项目规范 §3.9 | 通过 | 版本化对接文档路径/命令有效，严格解析说明与实际实现同步 |
  | 代码规范 §7.3 | 通过 | 适配器不写敏感载荷/密钥，错误仅字段与位置；测试日志含脱敏断言；合成密钥不含真实凭据 |
  | 代码规范 §9.3 | 通过 | `bff_v1.go:362-426` 严格 JSON 字段拼写/重复键扫描、base64url 字符集/无填充/Strict 解码；拒绝大小写别名、CR/LF、非规范字符；真实路由拒绝且无副作用 |
  | 测试规范 §4.1 | 通过 | 正常/参数/错误映射/重放/副作用/重试有覆盖；新增实时权限撤回后补发 403 用例 `bff_test.go:2581-2622` |
  | 测试规范 §5.1 | 通过 | 表驱动、受控时钟、正常/边界/异常；大小写别名/重复键/base64url CR/LF 正反测试已补，子测试名含 `[BR-xx/AC-xx]` |
  | 测试规范 §5.2 | 通过 | 仅替换时钟/Opener/通讯录/Protector/告警/限流/NonceBarrier；真实模块、注册路由、管线保留，无真实外部服务 |
  | 测试规范 §5.3 | 通过 | 行为断言具体值/拒绝副作用明确，前轮指出的 got/want 缺失已补，helper t.Helper |
  | 项目规范 §3.7.14 | 通过 | `bff_v1.go` 仅标准库依赖，无业务 pb/internal 导入，无业务状态/权限裁决 |
  | 项目规范 §3.7.17 | 通过 | 只实现 ISignatureCanonicalizer/ITransportCodec 传输机制；认证/会话/权限/恢复仍属 admin |

- **复核结论**：`review-3-7` 第 1 轮复审通过；严格字段拼写/重复键/base64url 校验、got-want 与实时权限补发拒绝均在最终候选闭环；EV-01–EV-03 仍属未验证工程证据。

## 验证

验证：见 acceptance.md
