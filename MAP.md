# 项目模块地图 (MAP.md)

从本页定位命令和源码，再读 [技术契约](contexts/context.md) 核对行为与边界。[设计文档](docs/DESIGN.md) 记录架构设计，[协议规范](docs/SPEC.md) 收录规约和文件格式。

## 一、 项目架构与工程定位

- **定位**：`agate`（Agent Gate）是一个零外部运行时依赖的单文件 Go 命令行工具，专为 AI 编程助手设计的工程护栏与安全门禁。
- **技术栈**：Go 1.21+ (标准库 + Cobra CLI + Pflag) / 零 CGO 静态编译。
- **运行平台**：Windows (amd64) / Linux (amd64) / macOS (amd64, arm64)。
- **核心契约**：单一事实源规约分发、Git 本地隐形隔离治理、双地图架构资产、两振熔断自检交付。

---

## 二、 关键入口与常用命令

### 1. 编译构建与归档

- **版本升级与归档 (Linux/macOS)**：`./scripts/bump.sh [patch|minor|major|<version>]`（支持加 `--release` 自动推送到 GitHub 发布）
- **版本升级与归档 (Windows)**：`.\scripts\bump.ps1 -Type <patch|minor|major|版本>`。仅需重建当前版本时，运行 `.\scripts\archive.cmd`。
- **本地开发构建**：`go build -mod=vendor -o agate main.go`
- **跨平台全量归档**：`./scripts/archive.sh`（生成 Windows/Linux/macOS 产物至 `bin/v<version>/`）
- **Windows 本地归档**：`.\scripts\archive.cmd` 调用 `scripts/archive.ps1`，将各平台产物写入 `bin/v<version>/` 下的 `windows`、`linux` 和 `darwin`，并刷新 `bin/agate.exe`。用 `agate --version` 核对 PATH 上实际安装的版本。

### 2. 闭环自检与校验

- **执行本地自检**：`./verify.sh`（Linux/macOS）或 `verify.cmd`（Windows）
- **调度 CLI 门禁**：`agate verify [--staged] [--strict] [--skip-guard] [--static-only] [--report] [--commit <ref>]`（优先调度脚本，无脚本时探测语言测试套件；支持 `--commit` 针对指定提交隔离快照验证；非严格/非熔断状态下仅改动普通文档时自动走 Phase 0 静态快路径跳过全仓单测）
- **熔断人工恢复**：`agate verify --resume-after-break`（由人类确认已排查修复后解除两振硬熔断并重试验证）
- **CI 远程门禁**：`agate ci verify [--base <ref>] [--head <ref>]`（强制严格模式并生成可分享脱敏审查报告，供 GitHub Actions/GitLab CI 调用）
- **单元测试套件**：`go test -mod=vendor -v ./...`（单测已隔离宿主机全局 Git 配置及 9 项 CI 环境变量，保障本地与 GitHub Actions 流水线一致通过）

### 3. 工程初始化与治理

- **工程护栏挂载**：`agate init` 支持 `--native-hooks=auto|off|require`，优先采用显式 `-t`，其次为有效配置中的 `agent.targets`，再尝试从当前环境确定工具。无法确定时，命令列出发现的入口，并提示用 `agate init -t <工具>` 重试。当前目录还不是 Git 仓库时，先通过物理路径解析穿透符号链接与目录联接校验受保护目录（家目录、文件系统根目录以及 `--no-git` 不建仓库），写完地图后执行 `git init`，再写入私有排除和门禁。已有仓库不重复初始化。
- **分发计划预览**：`agate init -t <工具> --dry-run`（只读展示创建、更新、跳过与冲突，列出已有入口及潜在重叠读取）；Git 已跟踪规则需要 `--allow-tracked` 明确允许更新。
- **开放工具档案管理**：`agate profile list` 查看工具档案。用 `agate profile add <名称> --path <相对路径>` 注册自定义工具。可用 `--process-name`、`--env` 和 `--term-program` 提供识别信号，完整参数见 `agate profile add --help`。
- **多源环境指纹诊断**：`agate detect [--explain] [--json]`（只读诊断当前 Editor 宿主、Runner 执行者、远程白名单路径、受限祖先进程与跨会话信封状态）
- **自然语言提示词编译**：`agate prompt "<instruction>" [-s <scope>] [--no-dirty] [--json] [--hook]`（四源物理现场动态锚定、置信度分级、显式范围纠偏与宿主模型指令执行信封编译）
- **多工具独立窗口视图**：`agate workspace [plan|apply|restore|open <target>]`（支持 `-t cursor,antigravity,windsurf` 逗号分隔多目标或 `all`，在 `.ai-memory/workspaces/<target>.code-workspace` 生成带托管归属标记 `agateManaged`/`agateTarget`/`agateDigest` 的窗口独立规则过滤视图，防误覆盖用户文件且零侵入 `.vscode/settings.json`）
- **技术拓扑回填**：`agate scan --write`（自动探测技术栈与端口，同步回填 MAP.md 与 contexts/context.md）
- **三层策略配置**：支持 `~/.agate/config.toml`（个人全局）+ `.agate/config.toml`（团队共享）+ `.agate/config.local.toml`（本机私有覆写，安全门禁遵循单调收紧只升不降）
- **Git 私有隔离**：`agate isolate`（静默配置 `.git/info/exclude`）
- **门禁生命周期**：`agate hook [install|uninstall|status]` 与 `agate hook native [status|rollback --host <宿主>]`（分别管理本地 Git 门禁与多宿主原生 Hook 配置）

### 4. 审查报告与物证导出

- **导出自包含 HTML 报告**：`agate export`（支持 `--open`, `--staged`, `-o <path>`）
- **浏览器极速预览**：`agate view`
- **自检联动报告生成**：`agate verify --report`

### 5. 跨 Agent 任务接力中枢

- **查看任务看板与状态**：`agate task status`
- **认领任务并加锁**：`agate task claim [--agent <name>] [--role dev|test|ops] [--force]`
- **自检交接并生成物证**：`agate task handover [--to <agent>] [--role dev|test|ops] [--next-role dev|test|ops] [--note <text>]`
- **新 Agent 唤醒接棒**：`agate task resume [--role dev|test|ops]`
- **终态交付归档与释放锁**：`agate task done [--role dev|test|ops] [--note <text>]`

---

## 三、 模块拓扑与职责分工 (3-Hop Navigation)

### 1. 命令行交互层 (`cmd/`)

- [cmd/root.go](cmd/root.go)：CLI 根命令定义、当前主程序版本号（`0.7.0`）与全局通用配置。
- [cmd/init.go](cmd/init.go)：`agate init` 编排入口，先预览并校验规则计划，再装配受管入口、双地图、协同资产。目录还不是 Git 仓库时执行 `git init`，然后写入私有排除和 Git 本地门禁。家目录、文件系统根目录和 `--no-git` 不建仓库。
- [cmd/verify.go](cmd/verify.go)：`agate verify` 自检引擎，执行 Phase 0 安全红线审计、暂存区/指定提交（`--commit`）隔离快照测试套件调度（`verify.cmd`/`verify.sh` 仅认 `[SKIP:NO_TOOLCHAIN]` + 退出码 `3` 为工具链缺失跳过；`--staged` 先冻结 `HEAD^{tree}`/`empty-tree` 与暂存区树 OID 保证审计、测试、报告同源；`--commit` 绑定不可变 40 位提交 SHA，防止分支推进漂移）、通用纯文档静态快路径与 `--static-only`（工作区/`--staged`/`--commit` 仅变更普通文档扩展名且不涉及 `internal/templates/`、`templates/`、`testdata/`、`fixtures/`、`.github/`、`.agate/` 等目录，且非严格/非熔断恢复时，完整完成 Phase 0 审计后跳过动态测试；`--static-only` 与 `--strict`/`--skip-guard` 互斥返回退出码 `2`）、`.verify_streak` 并发互斥锁保护（Windows 下对 `DELETE_PENDING` 权限竞态做短时退避重试），以及 `--resume-after-break` 在未执行完整静态+动态自检或空暂存时保持熔断并失败退出。
- [cmd/ci.go](cmd/ci.go)：`agate ci verify` 远程门禁入口，固定启用严格校验、可分享脱敏模式与基于基线提交范围的 HTML 物证报告；优先采用不可变 PR 基线 SHA（`GITHUB_PR_BASE_SHA` / `GITHUB_EVENT_PATH` / 合并提交首父提交 `head^1`），目标 `head` 存在时始终通过 `--commit <head>` 隔离校验，且当显式参数或 CI 环境变量指定了不可解析的目标提交时直接硬阻断（拒绝回退当前工作树）。
- [cmd/scan.go](cmd/scan.go)：`agate scan` 静态技术栈嗅探器与端口提取器（支持行内注释剥离与单文件多端口提取），支持双地图回填。
- [cmd/isolate.go](cmd/isolate.go)：`agate isolate` 命令行入口，独立触发 Git 隔离治理。
- [cmd/hook.go](cmd/hook.go)：`agate hook` 命令行入口，管理本地 Git 门禁挂载状态，并提供 `hook native status/rollback` 查看或回退宿主原生 Hook 条目。
- [cmd/export.go](cmd/export.go)：`agate export` 命令行入口，导出自包含单文件 HTML 审查报告。
- [cmd/view.go](cmd/view.go)：`agate view` 命令行入口，在浏览器中打开最新生成的审查报告。
- [cmd/task.go](cmd/task.go)：`agate task` 命令行入口，跨 Agent 与多角色（`dev`/`test`/`ops`）任务认领、状态机流转、交接与唤醒接棒（统一前置校验配置文件合法性与非空白 `--agent` 参数，`handover` 与 `done` 联动 `guard.strict`、Phase 0 静态审计与两振熔断，且仅在非 `--skip-verify` 且动态测试实际执行通过后才清零熔断计数；`task done` 按 `verify_mode` 区分 `reverified`/`reused`/`static_only`/`skipped` 终态输出口径）。
- [cmd/profile.go](cmd/profile.go)：`agate profile` 命令行入口，列出与注册内置/自定义 AI 工具档案（支持项目级、本机私有与个人全局三层配置落盘）。
- [cmd/workspace.go](cmd/workspace.go)：`agate workspace` 命令行入口，预览、生成、恢复或直接启动按工具隔离的 `.code-workspace` 独立视图窗口（支持逗号分隔 `-t` 目标列表与空白参数前置拦截）。
- [cmd/detect.go](cmd/detect.go)：`agate detect` 命令行入口，只读诊断当前宿主编辑器（Editor）、执行 Agent（Runner）、白名单路径与网络传输环境指纹（支持 `--explain` 脱敏详细证据链及 `--json` 机器格式输出）。
- [cmd/prompt.go](cmd/prompt.go)：`agate prompt` 命令行入口，自然语言意图物理锚定与结构化 Prompt 编译器（支持 `-s/--scope` 显式目标纠偏、`--no-dirty` 排除无关脏文件、`--json` 结构化输出、`--hook` 标准输入注入、`--host`/`--event` 宿主原生 Hook 适配及 `--set-diagnosis`/`--request-id`/`--evidence` 受校验诊断状态更新，含空指令、显式空白 `-s ""` 与孤立顶层容器目录 `pkg`/`internal` 前置拦截及 `Flag.Changed` 状态归零）。

### 2. 规约适配与分发 (`pkg/adapter/`)

- [pkg/adapter/adapter.go](pkg/adapter/adapter.go)：多 Agent 目标嗅探器与规约分发器。
  - 支持内置目标：Codex (`AGENTS.md` 受管区块)、Cursor (`.cursorrules`)、Antigravity (`.gemini/GEMINI.md`)、Claude Code (`CLAUDE.md`)、Windsurf (`.windsurfrules`)，并开放支持任意声明式自定义工具档案。
  - 支持优先加载用户全局规约，无全局时降级使用内置单一事实源，并提供历史规约陈旧模式探测（`CheckDeprecatedRulePatterns`，含旧版 `AGENTS.md` 寻路、缺失 `Intent Expansion`、把只读排查直接推向 Plan 及缺失“诊断状态/诊断连续性”告警）与 `PreviewRuleDrift` 只读差异预览。
- [pkg/adapter/plan.go](pkg/adapter/plan.go)：只读分发计划与执行、三大规则渲染范式（`markdown` 受管区块合并、`frontmatter-md` 保留或生成 YAML Frontmatter 的 `.mdc` 规则、`pointer` 轻量寻路引用引导并内嵌规则哈希摘要）、Git 跟踪保护（含大小写不敏感文件系统下基于 Git 索引与 `os.SameFile` 的物理文件校验）、路径与符号链接检查、过期快照检查、分发写入锁、双向重叠读取及正文版本诊断。诊断不等于客户端加载证明。
- [pkg/adapter/native_plan.go](pkg/adapter/native_plan.go)：多宿主原生 Hook 配置文件规划器，安全渲染并落盘各宿主 Hook 配置（`.cursor/hooks.json`、`.agents/hooks.json`、`.claude/settings.json`、`.codex/hooks.json`、`.windsurf/hooks.json`），支持 `--native-hooks=auto|off|require` 模式（`require` 遇跳过或阻塞即报错），基于稳定受管特征而非当前 `PATH` 前缀识别 Agate 条目，并提供 `ListNativeHookStatus` 与 `RollbackNativeHooksCount` 状态巡检及精准回退。

### 3. Git 治理与安全门禁 (`pkg/git/`)

- [pkg/git/exclude.go](pkg/git/exclude.go)：基于 `.git/info/exclude` 的私有状态隐形隔离治理（内置 18 项默认隐形隔离清单，含 `.agate/config.local.toml`），支持 Git Worktree 动态寻径、规则幂等去重与原子写入。
- [pkg/git/hook.go](pkg/git/hook.go)：管理本地 `pre-commit`（提纯自检）与 `pre-push`（防偷跑硬阻断，覆盖全量 Agent 与 CI 环境指纹及大小写无关的 `AGATE_SESSION_CONTEXT` 会话身份拦截，并读取 stdin 待推送引用列表按目标远端 `refs/remotes/<remote>/*` 枚举增量提交逐提交调用 `agate verify --commit <oid>` 绑定快照，历史枚举 `rev-list` 失败即阻断绝不退化为仅验尖端）双物理钩子；安装时记录 `.agate_hooks_meta.json` 并通过 `.agate.bak` 与代理脚本链式保留既有第三方 Hook，卸载先校验目标 Hook 仍为 Agate 托管（不覆盖用户后来更新的自定义 Hook 并保留 `.agate.bak`）、且仅在备份恢复成功后才恢复或撤销 `core.hooksPath`，支持相对 `core.hooksPath` 跨子目录状态解析。
- [pkg/git/diff.go](pkg/git/diff.go)：提取分支（兼容尚无 Commit 的 Unborn HEAD 空仓库回退）、Commit 元数据与 UTF-8 路径 Diff 差异行流（提供 `GetGitDiffRange(base, head)` 用于 CI 基线范围对比与 `GetGitDiffBetweenTrees(baseTreeOID, targetTreeOID)` 用于冻结暂存双树对比，Git 采集失败显式返回错误不再混同为空差异）。
- [pkg/git/repo.go](pkg/git/repo.go)：无仓库工程自动执行 `git init` 与物理路径解析（`EnsureRepository` / `AutoGitInitBlockReason` / `ResolvePhysicalDir`），穿透符号链接与目录联接，并拒绝在家目录或文件系统根目录建库。

### 4. 代码洁癖与安全审计 (`pkg/guard/`)

- [pkg/guard/preflight.go](pkg/guard/preflight.go)：Phase 0 静态合规拦截引擎（支持工作区全量审计与 `RunStagedChangesAuditWithSnapshot` 基于固定 Git Tree OID 索引快照审计，含双地图暂存校验、不回退工作树；基于 `--directory` 区分整目录忽略防父目录误判，且 `MaskSensitiveText` 在构造期即覆盖多行 PEM 私钥块与常见引号密钥脱敏），包含 7 大检查卡口：
  1. 私有密钥与草稿文件泄露拦截（`.env`, `.env.*`, `*.agate.bak`, `TASK.md`, `MEMORY.md` 等）；
  2. 二进制与超大图片文件拦截；
  3. 机器绝对路径硬编码拦截（Windows/Unix 路径硬编码）；
  4. 临时残留与调试草稿拦截；
  5. 源码洁癖（Git 冲突标记、debugger 断点、TODO/占位符未完工拦截）；
  6. vendor 依赖目录纯净度；
  7. 3-Hop 双地图完备性校验（MAP.md 与 contexts/context.md 成对存在）。

### 5. 跨 Agent 任务接力与防撞车锁 (`pkg/relay/`)

- [pkg/relay/manifest.go](pkg/relay/manifest.go)：`TASK.md` 双模解析器（YAML Frontmatter 元数据含 `current_role`、`next_role` 多角色字段与 `snapshot_digest`、`receipt_digest`、`verify_mode`、`revision` 字段 + 接力四要素 Markdown 正文）。
- [pkg/relay/lock.go](pkg/relay/lock.go)：`.ai-memory/locks/task.lock` 租约互斥锁（含 `role` 角色标识与 `session_id` 同工具多窗口会话隔离，锁带有非空 `session_id` 时严格拒绝空会话调用方除非 `--force`）与 `.transition` 过渡守护锁（覆盖加锁、释放锁及过期过渡锁原子重命名回收），防止多 Agent / 多会话并发修改踩脚。
- [pkg/relay/lock_os_windows.go](pkg/relay/lock_os_windows.go) / [pkg/relay/lock_os_unix.go](pkg/relay/lock_os_unix.go)：跨进程 OS 级文件互斥锁（`acquireOSFileMutex`：Windows `LockFileEx` / Unix `Flock`），保护 `task.lock.transition` 的原子创建与令牌核验清理。
- [pkg/relay/relay.go](pkg/relay/relay.go)：认领（Claim，生成 `.ai-memory/sessions/active-role.md` 独立会话角色边界卡，非 `--force` 在 `HANDOVER_READY`/`BLOCKED` 状态与 Resume 共用 `validateHandoffTarget` 核验 `next_agent`/`next_role`）、只读预检前置（`PreflightHandoverBaseline`/`PreflightDoneBaseline`，先校验锁/角色/状态再执行动态自检）、事务化基线比对与失败回滚（先在锁外写 `.pending-review-*.html`，锁内提交角色卡、看板与释放锁后再原子重命名为正式 `review-*.html`，任一步失败全量回滚并通过 `errors.Join` 透传 `removeReportFile` 清理错误）、安全自检交接（Handover，`ComputeWorkspaceDigest` 通过 `git --no-optional-locks ls-files --stage -z` 免疫 `git status` 索引 stat 刷新假漂移，完整纳入 `vendor/`、`node_modules/` 与防环路符号链接真实目标文件内容并自动绑定角色交接方向）、唤醒接棒（Resume，含指定 `next_agent`、`next_role` 核验与 `test`/`ops` 角色级代码快照过期阻断告警）与终态交付（Done，`ops` 角色复用物证时强制核验 HTML SHA-256 与 `<meta name="agate-evidence">` 绑定）编排总控。

### 6. 审查报告与物证导出 (`pkg/reporter/`)

- [pkg/reporter/report.go](pkg/reporter/report.go)：汇聚任务、已脱敏审计结果与四态检查结论（`passed`/`failed`/`blocked`/`skipped`，区分“未执行动态测试”与“动态测试未通过”），支持 `StagedBaseTreeOID` 冻结暂存双树 Diff、`Shareable` 可分享脱敏模式（敏感文件 Diff 脱敏、限制私密看板与超长日志）、`DiffSource`/`DiffError` 显式区分 Git 采集报错与非 Git 环境（Git 仓库内 Diff 采集失败强制输出 `FAIL`，非 Git 缺失 Diff 或存在跳过检查输出 `PARTIAL`，均禁止输出 `PASS`），并在编译的自包含 HTML 报告中注入 `<meta name="agate-evidence">` 结构化摘要绑定。
- [pkg/reporter/browser.go](pkg/reporter/browser.go)：跨平台浏览器安全打开实现（Windows 采用 `rundll32 url.dll,FileProtocolHandler` 免 Shell 注入启动并异步回收子进程句柄）。

### 7. 底层脚手架与跨平台工具 (`pkg/harness/`)

- [pkg/harness/fs.go](pkg/harness/fs.go)：原子性安全文件写入、跨平台物理拷贝与相对路径自适应软链接平滑降级实现。
- [pkg/harness/scaffold.go](pkg/harness/scaffold.go)：初始化 `.ignore`、`MAP.md` 与 `contexts/context.md` 模板渲染与幂等落盘。

### 8. 核心资产与模板资源 (`internal/templates/`)

- [internal/templates/SKILL.md](internal/templates/SKILL.md)：单一事实源通用规约（两阶段硬门禁与指令语义扩写解码、3-Hop 寻路协议、三层门禁、接力协议与记忆防线）。
- [internal/templates/task.tpl](internal/templates/task.tpl)：升级版 YAML Frontmatter + 接力四要素任务看板模板。
- [internal/templates/review.html.tpl](internal/templates/review.html.tpl)：自包含 HTML 审查报告模板（零 CDN 外链依赖）。
- [internal/templates/agents.tpl](internal/templates/agents.tpl)：架构地图骨架模板。
- [internal/templates/context.tpl](internal/templates/context.tpl)：技术契约基线模板。
- [internal/templates/memory.tpl](internal/templates/memory.tpl)：长期工程记忆库（`MEMORY.md`）初始骨架模板。
- [internal/templates/ignore.tpl](internal/templates/ignore.tpl)：防检索爆仓 .ignore 模板。
- [internal/templates/embed.go](internal/templates/embed.go)：Go 标准库 `//go:embed` 静态编译资源入口。

### 9. 智能体指纹与注册中心 (`pkg/agent/`)

- [pkg/agent/context.go](pkg/agent/context.go)：统一身份感知模型，解耦宿主编辑器（Editor）与执行者（Runner），定义 `known`/`unknown`/`ambiguous` 状态模型、`EffectiveTarget()` 首选装配目标判定与 `HasConflict()` 冲突检测容器。
- [pkg/agent/registry.go](pkg/agent/registry.go)：多 Agent 协同类型定义（Codex, Cursor, Antigravity, Claude, Windsurf 及开放自定义工具）、支持自定义档案的全候选汇总与冲突仲裁引擎（`InspectContext`/`InspectContextFull`/`DetectEnvironmentFull`：进程级强指纹 `env_keys` 优先于宿主弱指纹 `term_programs`/`gitIPC` 与路径白名单，活跃祖先进程压制跨宿主残留会话变量，冲突时严禁顺序短路盲选）。
- [pkg/agent/collector.go](pkg/agent/collector.go)：把祖先进程转换为 Editor 证据。内置精确匹配 Cursor、Antigravity、Windsurf 和 VS Code 的可执行文件名，也支持档案声明的 `process_names` 与远程服务端白名单路径。Windows 默认采集 8 层，Linux 默认 4 层，硬上限 8 层。
- [pkg/agent/collector_windows.go](pkg/agent/collector_windows.go)：Windows 进程快照、受限路径与创建时间查询。访问被拒绝、链路断裂、PID 复用或成环时保留已核验节点并降级。
- [pkg/agent/collector_linux.go](pkg/agent/collector_linux.go)：Linux `/proc` 采集，保持原有行为。
- [pkg/agent/collector_other.go](pkg/agent/collector_other.go)：其余平台安全降级，不请求提权。
- [pkg/agent/session.go](pkg/agent/session.go)：跨会话声明上下文协议解析器（`AGATE_SESSION_CONTEXT`，包含长度 ≤512B、版本锁定、凭据防火墙、过期拦截、缺少 `src`/`source` 字段时归一化为 `unknown` 并在仲裁与校验阶段同等降级拒绝、受控来源白名单 `terminal`/`ssh`/`extension`/`ide`/`ci` 及 `SessionID` 脱敏与终端会话一致性校验）。
- [pkg/agent/profile.go](pkg/agent/profile.go)：定义内置和自定义工具的规则入口、渲染格式、读取线索及识别信号，并校验工具名、项目内相对路径和可执行文件名。支持 `markdown`、`frontmatter-md` 和 `pointer` 三种格式。
- [pkg/agent/native_runtime.go](pkg/agent/native_runtime.go)：客户端运行环境感知与原生 Hook 兼容状态映射（支持 `auto`/`off`/`require` 模式探测）。
- [pkg/agent/native_runtime_windows.go](pkg/agent/native_runtime_windows.go) / [pkg/agent/native_runtime_other.go](pkg/agent/native_runtime_other.go)：Windows 平台读取宿主可执行文件版本资源（`ProductVersion`/`FileVersion`）辅助原生 Hook 版本探测，其余平台安全降级。

### 10. 三层策略配置加载 (`pkg/config/`)

- [pkg/config/config.go](pkg/config/config.go)：支持个人全局（`~/.agate/config.toml` 或 `AGATE_GLOBAL_CONFIG`）、团队项目级（`.agate/config.toml`）与本机私有（`.agate/config.local.toml`）三层配置合并（解析期通过 `NormalizeGuardPolicy` 统一规范化策略值并拒绝非法写法）、工具档案持久化写入（`UpsertProfile` 通过文件级互斥锁 `acquireConfigFileLock` 与原子替换防并发覆盖）及本机安全门禁单调收紧（Monotonic Tightening，本机配置仅可收紧不可放宽团队安全红线）。

### 11. 多工具独立窗口视图 (`pkg/workspace/`)

- [pkg/workspace/workspace.go](pkg/workspace/workspace.go)：生成与清理 `.ai-memory/workspaces/<target>.code-workspace` 窗口级独立视图文件（写入托管归属标记 `agateManaged`/`agateTarget`/`agateDigest`，防止覆盖或误删用户自建或手改文件），在不触碰团队 `.vscode/settings.json` 与物理规则文件的前提下，基于 `pkg/agent` 注册表动态生成的规则过滤清单（覆盖全部扩展内置及自定义档案）隐藏其他工具规则，并保留当前工具规则与 `MAP.md`、`contexts/context.md`、`TASK.md`、`MEMORY.md`。

### 12. 提示词物理锚定与编译器 (`pkg/prompt/`)

- [pkg/prompt/compiler.go](pkg/prompt/compiler.go)：零模糊词硬编码的确定性物理锚定引擎（提取真实路径与声明模块、通过 `git --no-optional-locks status --porcelain=v1 -z` 解析中文/特殊字符与重命名脏路径、区分 `explicit`/`inferred_dirty`/`unresolved` 锚定置信度、支持清晰指令收敛模式与脏文件精简、支持 `--scope` 显式覆写与 `--no-dirty` 脏文件隔离、切片 `MAP.md` 关联模块、提取 `TASK.md` 断点与 `MEMORY.md` 按需准入），合成强制包含 `agate-intent` 解码块、`agate-plan` 候选方案登记格式要求、双轨自适应分流、双通道确认、诊断五要素交付要求与局部纠偏重锚定闭环（Correction Loop）的高密度结构化执行信封。
- [pkg/prompt/cursor_hook.go](pkg/prompt/cursor_hook.go)：处理 Cursor 的提交、工具调用和回复事件，串联上下文交付、方案登记与原生文件写入授权。统一流程与旧的 `HandleCursorEvent` `preToolUse` 都要求会话标识；没有 `conversation_id` 时 Read、Shell、MCP 和文件编辑一律拒绝，理由为「缺少会话标识，拒绝工具调用」。事件顺序和判定条件见 [Cursor 原生 Hook 契约](contexts/context.md#cursor-原生-hook)。
- [pkg/prompt/native_hook.go](pkg/prompt/native_hook.go)：定义统一原生事件模型（`NativeEvent`）、统一判定决策（`NativeDecision`）、分宿主编解码协议适配器接口（`NativeAdapter`）与分发注册表。
- [pkg/prompt/native_workflow.go](pkg/prompt/native_workflow.go)：跨宿主生命周期状态流转与写入前拦截判定引擎（`ApplyNativeWorkflow`）。原生 Hook 只门禁结构化文件编辑：上下文已读、诊断状态、用户显式「执行」、轮次和目标路径。其余工具在会话有效后直接放行，不看命令文本、不看诊断。没有会话标识时，Read、Shell、MCP 和文件编辑都拒绝，理由为「缺少会话标识，拒绝工具调用」。规则见 [多宿主统一 Native Hook 契约](contexts/context.md#多宿主统一-native-hook-契约)。
- [pkg/prompt/native_store.go](pkg/prompt/native_store.go)：基于 Git worktree 隔离的会话快照持久化与并发互斥锁（存储于 `.git/agate/requests/v2/<host>/<workspace-hash>/`），记录 `TurnSeq`、`PrevUserInput` 与步界下限 `MinResponseStep` 以防范空 `TurnID` 场景下的跨轮迟到响应串轮，并提供 `UpdateDiagnosisForWorkspace` 同步更新 `v2` 快照诊断状态。
- [pkg/prompt/native_store_lock_windows.go](pkg/prompt/native_store_lock_windows.go) / [pkg/prompt/native_store_lock_unix.go](pkg/prompt/native_store_lock_unix.go)：跨进程会话文件互斥锁（Windows `LockFileEx` / Unix `Flock`），保障多进程并发更新会话快照安全。
- [pkg/prompt/antigravity_hook.go](pkg/prompt/antigravity_hook.go)：Antigravity IDE 原生 Hook 适配器，适配 `.agents/hooks.json`（`PreInvocation`, `PostToolUse`, `PostInvocation`, `PreToolUse`, `Stop`）与 `{"decision":"deny","reason":"..."}` 输出契约；将 `replace_file_content` / `multi_replace_file_content` 纳入结构化文件编辑门禁。`PreInvocation` 采样步界下限，`PostInvocation` 无 `response` 时结合 `USER_INPUT` 轮次下界与 `lastUserInput` 回读 `transcriptPath` 中不超出 `initialNumSteps` 的最后一条 `PLANNER_RESPONSE`，防止跨轮串状态；确认轮缺少 TurnID 时绑定当前 `ActiveTurnID`。事件与实机边界见 [Antigravity IDE 原生 Hook](contexts/context.md#antigravity-ide-原生-hook)。
- [pkg/prompt/claude_hook.go](pkg/prompt/claude_hook.go)：Claude Code 原生 Hook 适配器，适配 `.claude/settings.json` 与 `hookSpecificOutput` 阻断契约；支持解析 `transcript_path` JSONL 步界与用户输入内容以支撑无 `TurnID` 场景轮次归属与迟到响应隔离。
- [pkg/prompt/codex_hook.go](pkg/prompt/codex_hook.go)：Codex 原生 Hook 适配器，采用 `extractTargetsFromApplyPatchStrict`（支持 heredoc 解包、显式状态机识别缩进补丁头并忽略正文 ` `/`+`/`-` 行，以及带引号 `diff --git`/时间戳/无前缀 unified diff 路径提取）对 `apply_patch` 执行严格解析（遇到畸形补丁或路径解析失败时直接阻断）并执行预写门禁。
- [pkg/prompt/windsurf_hook.go](pkg/prompt/windsurf_hook.go)：Windsurf Cascade 原生 Hook 适配器，提取 `execution_id`/`executionId`/`turn_id`/`turnId` 绑定执行轮次，适配 `pre_write_code` 并在拒绝时以退出码 2 与 stderr 阻断。
- [pkg/prompt/workflow.go](pkg/prompt/workflow.go)：请求状态机、会话活跃指针持久化与诊断连续性校验引擎（`RequestState` 原子落盘、`ValidateDiagnosisOutput` 拦截“有 Plan 无原因说明”与“待验证假设伪装已确认结论”、`UpdateDiagnosisState` 受校验状态流转及 `ReuseAllowed` 跨指令/跨工作区复用拦截）。

### 13. 可选语义决策适配层（规划）

- **定位**：未来以独立适配器接入已安装的 Jev Skills，为任务接力、验证失败分流和审查排序提供语义建议。
- **边界**：Jev 只输出建议与待复核信号，不替代 `pkg/guard`、测试、Git Hook 或 CI 的确定性放行条件；尚未引入运行时代码或网络依赖。

### 14. 构建与发布自动化脚本 (`scripts/`)

- [scripts/archive.sh](scripts/archive.sh) / [scripts/archive.ps1](scripts/archive.ps1) / [scripts/archive.cmd](scripts/archive.cmd)：跨平台零 CGO 静态交叉编译归档脚本，生成 Windows/Linux/macOS 二进制产物并校验编译失败阻断。
- [scripts/bump.sh](scripts/bump.sh) / [scripts/bump.ps1](scripts/bump.ps1) / [scripts/bump.cmd](scripts/bump.cmd)：语义化版本号升级、源码版本常量同步与可选 Git Tag 自动化发布脚本（`bump.ps1`/`bump.sh` 逐步校验每个 Git 命令退出码与发布前状态检查，失败即中止后续动作）。
- [scripts/archive_test.go](scripts/archive_test.go)：归档脚本在 `go build` 失败时的快速阻断回归测试。

---

## 四、 3-Hop 寻路协议指南

AI 在处理本仓库任何编码与排查需求时，必须严格执行 3 跳寻径：

1. **第 1 跳 (全局拓扑)**：阅读 [MAP.md](MAP.md)，定位功能模块归属与关键文件；
2. **第 2 跳 (技术契约)**：阅读 [contexts/context.md](contexts/context.md)，核对运行环境、核心约束与业务契约；
3. **第 3 跳 (目标实现)**：直接进入对应子目录（如 `cmd/` 或 `pkg/guard/`）针对性检视源码，严禁全仓盲目扫描。
