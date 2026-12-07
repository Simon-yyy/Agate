# Agate (Agent Gate) 系统架构与技术设计文档

## 一、 核心问题与设计考量

### 1.1 现实痛点
在实际混合使用 Cursor、Antigravity、Claude Code 等 AI 工具时，主要有三个工程痛点：

- **工具生态分裂**：每款工具各认各的规则路径（`.cursorrules`、`GEMINI.md`、`CLAUDE.md`）。换个环境就得重新教一遍，久而久之各处规则严重漂移。
- **团队代码库被污染**：AI 生成的会话缓存、任务清单（`TASK.md`）和临时文件经常被误提交。直接改团队公共 `.gitignore` 又会把个人偏好强加给同事。
- **代码变动缺乏闭环证据**：AI 经常未经方案确认就大幅覆写代码，改坏后又盲目乱试，甚至提交编译不通过的半成品。

### 1.2 核心防线
针对这些问题，`agate` 确立了三条务实的工程防线：

1. **规约单一事实源**：全局只维护一份核心规范，由工具自动分发到各个编辑器的对应目录，杜绝规则多头维护；
2. **本地隐形隔离**：利用 Git 原生的本地私有机制（`.git/info/exclude`）静默隐藏 AI 专有文件，对团队公共提交树完全透明；
3. **两阶段门禁与自检闭环**：代码改动前必须输出方案等待确认；改动后必须在终端执行自检并拿到绿色的通过物证；同一错误连续两次未过强制熔断交还主控权。


---

## 二、 架构总览与核心分层

```
+-------------------------------------------------------------------------------+
|                             AI Agent 交互层 (LLM Context)                      |
|  - 两阶段硬门禁 (Two-Phase Gate)          - 3-Hop 寻路协议 (MAP -> Context)    |
|  - 中文原生 & 代码完整性保证               - 两振硬熔断机制 (Two-Strike Failsafe)|
+---------------------------------------+---------------------------------------+
                                        | 规则分发 & 约束对齐
+---------------------------------------v---------------------------------------+
|                      agate 核心分发与适配引擎 (CLI Engine)                    |
|  - 模板自包含引擎 (go:embed)               - 跨平台软链/拷贝自适应 (Symlink Fallback)|
|  - 索引防爆仓生成 (.ignore)               - 目标环境探测与受管分发计划 (Adapter/Plan)|
+---------------------------------------+---------------------------------------+
                                        | 挂载与拦截
+---------------------------------------v---------------------------------------+
|                            本地 Git & 物理文件系统层                          |
|  - 私有跟踪隔离 (.git/info/exclude)        - 提交硬门禁 (.git/custom-hooks)        |
|  - 闭环验证执行器 (agate verify)           - 架构地图资产 (MAP.md / contexts)       |
+-------------------------------------------------------------------------------+
```

### 2.1 Agent 交互层
约束 AI 行为的规则引擎，无论用户接入何种 IDE 或模型，均统一注入以下基线：
- **A 级只读诊断**：遇疑问句、报错信息或模糊需求，强制只读分析，严禁调用写操作工具；
- **C 级实施确认**：实施前必须输出精简 Plan，等待用户显式回复“执行”；
- **交付闭环**：修改后自动调起自检命令，获取 `[PASS]` 退出码与物证方可交付。

### 2.2 CLI 核心引擎
采用 Go 编写的单二进制可执行文件：
- **`pkg/adapter`**：统一规约分发器、只读计划引擎与宿主原生 Hook 规划器（`adapter.go` / `plan.go` / `native_plan.go`），将内嵌或全局规约按三大渲染范式（`markdown` 受管区块、`frontmatter-md` 保留或生成 YAML 头部的 `.mdc`、`pointer` 轻量寻路指针并内嵌规则哈希摘要）合并至 `AGENTS.md`、`.gemini/GEMINI.md`、`.cursorrules`、`CLAUDE.md`、`.windsurfrules` 及开放式自定义入口，支持双重快照复核、跨工具受管标记拦截、Git 跟踪保护（含大小写不敏感 `os.SameFile` 校验）、双向重叠读取诊断，以及原生 Hook 装配（`--native-hooks=auto|off|require`、基于稳定特征识别、`ListNativeHookStatus` 与 `RollbackNativeHooksCount`）；
- **`pkg/git`**：Git 仓库探查与自动化建库引擎（`exclude.go` / `hook.go` / `diff.go` / `repo.go`），管理 18 项默认 `.git/info/exclude` 受管块、Git Worktree 寻径、物理路径穿透（`ResolvePhysicalDir`）与受保护根目录拦截、空仓库（Unborn HEAD）分支回退、`GetGitDiffRange` / `GetGitDiffBetweenTrees` 显式错误采集与双树对比，以及本地 Hook 生命周期（`pre-push` 按目标远端 `refs/remotes/<remote>/*` 枚举增量提交逐提交调用 `agate verify --commit` 且 `rev-list` 失败即阻断；`.agate_hooks_meta.json` + `.agate.bak` 第三方链式代理；卸载先校验目标归属防止覆盖用户后续新 Hook 并先恢复备份再改 `core.hooksPath`）；
- **`pkg/guard`**：Phase 0 静态合规与安全审计引擎，执行敏感凭据、超大文件、断点残留、绝对路径等 7 大红线拦截，支持固定 Git Tree OID 索引快照暂存区定向审查（`RunStagedChangesAuditWithSnapshot`，含双地图暂存校验、不回退工作树）、`MaskSensitiveText` 多行 PEM 私钥与引号密钥脱敏、基于 `--directory` 的整目录忽略缓存查询，以及 `guard.large_file_mb`、`guard.todo`、`guard.absolute_path` 策略覆盖；
- **`pkg/relay`**：跨 Agent 与多角色（`dev`/`test`/`ops`）任务接力状态机中枢，管理双模 `TASK.md`（含 `snapshot_digest`、`receipt_digest`、`verify_mode`、`revision` 字段）、`.ai-memory/sessions/active-role.md` 会话角色卡、租约互斥锁（含同工具多窗口 `session_id` 隔离，锁含非空 `session_id` 时拒绝空会话调用方除非 `--force`）、`task.lock.transition` 过渡锁及 OS 级文件互斥锁（`lock_os_windows.go` / `lock_os_unix.go`）、只读预检前置与锁事务基线回滚、`Claim` 与 `Resume` 共用 `validateHandoffTarget` 核验目标、两阶段延迟 HTML 报告发布（先写 `.pending-review-*`，完成角色卡/看板/释锁后再原子 `os.Rename` 为 `review-*` 并透传清理错误）、`ComputeWorkspaceDigest`（`git --no-optional-locks ls-files --stage -z` + `vendor/` + `node_modules/` + 防环路符号链接真实目标内容）、`ops` 物证 SHA-256 + `<meta name="agate-evidence">` 绑定校验及接力四要素；
- **`pkg/reporter`**：自包含单文件 HTML 审查报告引擎，汇聚已脱敏安全审计、Diff 对比、任务看板与四态检查结论（`passed`/`failed`/`blocked`/`skipped`，明确区分“未执行动态测试”与“动态测试未通过”），支持 `StagedBaseTreeOID` 冻结双树 Diff、`Shareable` 脱敏模式、`DiffSource`/`DiffError` 显式区分及 `<meta name="agate-evidence">` 签名注入（综合状态严格三分：Git Diff 采集失败强制判 `FAIL`，非 Git 缺失 Diff 或存在跳过检查判 `PARTIAL`，均禁出 `PASS`），并支持跨平台浏览器安全唤起；
- **`pkg/harness`**：地图骨架生成器、跨平台文件操作、相对路径自适应软链回退与真原子写入机制；
- **`internal/templates`**：通过 `go:embed` 将标准规约、地图骨架、任务模板与审查 HTML 模板固化进可执行二进制中，支持脱网离线运行；
- **`pkg/agent`**：多源身份感知、宿主探测与冲突仲裁引擎（`context.go`、`registry.go`、`collector.go`、`collector_windows.go`、`collector_linux.go`、`collector_other.go`、`session.go`、`profile.go`、`native_runtime*.go`），解耦宿主编辑器（Editor）与执行者（Runner），综合内置/自定义档案指纹、远程白名单路径（`/.cursor-server/`）、跨平台受限祖先进程探针（Windows 采用 8 层深度 ToolHelp 进程快照/Unicode 路径/防环/PID 复用校验，精确匹配 `Cursor.exe`、`Code.exe`、`Code - Insiders.exe` 并脱敏；Linux 保持 4 层 `/proc`）、Windows 可执行文件版本资源探测（`ProductVersion`/`FileVersion`）与 `AGATE_SESSION_CONTEXT` 跨会话安全信封（缺失 `src`/`source` 归一化为 `unknown` 并降级拒绝）执行三态仲裁（`known`/`unknown`/`ambiguous`），并提供开放式工具档案校验；
- **`pkg/config`**：三层策略配置中心（个人全局 `~/.agate/config.toml` + 团队项目 `.agate/config.toml` + 本机私有 `.agate/config.local.toml`），支持解析期 `NormalizeGuardPolicy` 策略规范化、基于文件级互斥锁与原子替换的 `UpsertProfile` 及本机安全门禁单调收紧（Monotonic Tightening）；
- **`pkg/workspace`**：多工具窗口级独立视图引擎（`workspace.go`），在 `.ai-memory/workspaces/<target>.code-workspace` 生成带托管归属指纹（`agateManaged`/`agateTarget`/`agateDigest`）且规则过滤清单动态派生自 `pkg/agent` 注册表的 `files.exclude` 视图，零侵入团队 `.vscode/settings.json`；
- **`pkg/prompt`**：提示词物理锚定、双轨编译与多宿主统一原生 Hook 引擎（`compiler.go`、`native_hook.go`、`native_workflow.go`、`native_store.go`、`native_store_lock_windows.go`、`native_store_lock_unix.go`、`cursor_hook.go`、`antigravity_hook.go`、`claude_hook.go`、`codex_hook.go`、`windsurf_hook.go`、`workflow.go`），通过 `git --no-optional-locks status --porcelain=v1 -z` 自动采集 Git 活跃现场、`MAP.md` 关联模块切片、`TASK.md` 在途断点与 `MEMORY.md` 准入卡片，区分 `explicit`/`inferred_dirty`/`unresolved` 三级锚定置信度，支持 `-s/--scope` 显式目标纠偏、`--no-dirty` 脏文件隔离、清晰指令收敛模式、内置 `agate-plan` 候选格式要求、多宿主 `v2` OS 会话锁隔离与 `--set-diagnosis` 同步更新 `v2` 快照、诊断五要素结构化校验（`ValidateDiagnosisOutput` / `UpdateDiagnosisState`）、Windsurf `execution_id`/`turn_id` 绑定、Claude `transcript_path` 步界扫描与基于 `TurnSeq`/`PrevUserInput`/`MinResponseStep` 的空 `TurnID` 迟到回复防护。原生 Hook 只门禁结构化文件编辑（含 Antigravity `replace_file_content`/`multi_replace_file_content` 与 Codex 支持 heredoc/缩进头/引号与无前缀 unified diff 的 `apply_patch` 严格解析）：上下文已读、诊断状态、单独「执行」、轮次和目标路径。其余工具在会话有效后直接放行，不看命令文本、不看诊断。没有会话标识时，Read、Shell、MCP 和文件编辑都拒绝，理由为「缺少会话标识，拒绝工具调用」。统一流程与旧的 Cursor `preToolUse` 都执行这条规则。是否该查、该改、该提交由宿主 Agent 按规约判断。Antigravity IDE 2.8.0 的 `PostInvocation` 无 `response` 时结合 `USER_INPUT` 下界与 `lastUserInput` 回读 `transcriptPath`，确认轮缺少 TurnID 时绑定当前 `ActiveTurnID`。契约见 [多宿主统一 Native Hook 契约](../contexts/context.md#多宿主统一-native-hook-契约) 与 [Antigravity IDE 原生 Hook](../contexts/context.md#antigravity-ide-原生-hook)。

### 2.3 底层 Git 与执行层
- **隐形隔离机制**：利用 Git 内置的 `.git/info/exclude` 本地私有忽略文件，采用受管标记块（Managed Block）增量原子注入 18 项默认清单（含 `.agate/config.local.toml`），避免修改团队共用的 `.gitignore`；
- **双重物理 Hook 路径**：通过本地 Hook 与原有效目录代理机制同时挂载私有 `pre-commit`（暂存区定向自检）与 `pre-push`（绑定待推送提交快照并物理阻断 AI/脚本自动化偷跑推流，锁定提交权 100% 归人类），并在 `.agate_hooks_meta.json` 记录元数据，通过 `.agate.bak` 与代理脚本链式保留用户既有第三方 Hook。

---

## 三、 详细模块设计

### 3.1 目录结构规划
```
agate/
├── cmd/
│   ├── root.go             # 根命令定义、三态退出码契约、版本信息与全局 Flag
│   ├── init.go             # agate init 规则计划预览与护栏编排逻辑 (--dry-run, --allow-tracked, --no-git, --native-hooks)
│   ├── detect.go           # agate detect 多源环境与身份指纹只读诊断 (--explain, --json)
│   ├── prompt.go           # agate prompt 物理锚定、信封编译、原生 Hook 模式与诊断状态更新 (--hook, --host, --event, --set-diagnosis)
│   ├── profile.go          # agate profile 开放式工具档案列表与注册 (list/add)
│   ├── workspace.go        # agate workspace 多工具独立窗口视图管理 (plan/apply/restore/open)
│   ├── verify.go           # agate verify 自检引擎 (--staged, --strict, --skip-guard, --report, --resume-after-break, --commit)
│   ├── ci.go               # agate ci verify 远程 CI/CD 严格门禁与报告入口 (--base, --head)
│   ├── export.go           # agate export 自包含 HTML 审查报告导出
│   ├── view.go             # agate view 快速浏览器预览审查报告
│   ├── task.go             # agate task 跨 Agent 与多角色任务接力 (status/claim/handover/resume/done)
│   ├── isolate.go          # agate isolate 隐形隔离逻辑
│   ├── scan.go             # agate scan 拓扑扫描与确定性回填
│   └── hook.go             # agate hook install / uninstall / status & native status / rollback
├── pkg/
│   ├── adapter/
│   │   ├── adapter.go      # 多 Agent 目标解析、优先级决策与规约源加载
│   │   ├── plan.go         # 只读分发计划、三大渲染范式合并、快照复核、跟踪保护与双向重叠诊断
│   │   └── native_plan.go  # 多宿主原生 Hook 配置规划、稳定特征识别、状态巡检与精准回退
│   ├── agent/
│   │   ├── context.go      # Editor/Runner 角色解耦、三态模型与 DetectionContext 证据容器
│   │   ├── registry.go     # 全候选汇总、多源证据分级与冲突仲裁引擎 (InspectContext / DetectEnvironmentFull)
│   │   ├── collector.go    # 跨平台祖先进程接口、本地 Editor 精确匹配与远程白名单路径特征
│   │   ├── collector_windows.go # Windows 原生 ToolHelp 进程快照 (8 层上限/防环/PID 复用/Unicode 路径)
│   │   ├── collector_linux.go   # Linux /proc 受限祖先进程链探测 (保持 4 层)
│   │   ├── collector_other.go   # 其余平台安全降级实现
│   │   ├── session.go      # AGATE_SESSION_CONTEXT 跨会话安全信封解析器与五重校验防线
│   │   ├── profile.go      # 内置与开放式工具档案、三大格式范式、跨平台路径边界与碰撞校验
│   │   ├── native_runtime.go         # 原生 Hook 运行时状态映射 (auto/off/require)
│   │   ├── native_runtime_windows.go # Windows 宿主可执行文件版本资源探测
│   │   └── native_runtime_other.go   # 非 Windows 平台版本探测降级
│   ├── config/
│   │   └── config.go       # 全局/项目/本机三层配置合并、策略规范化、UpsertProfile 文件锁与安全单调收紧
│   ├── workspace/
│   │   └── workspace.go    # .code-workspace 独立窗口视图计划、托管归属校验、原子生成、恢复与受控启动
│   ├── prompt/
│   │   ├── compiler.go     # 四源物理现场采集、三级置信度判定、双轨分流与纠偏信封编译器
│   │   ├── native_hook.go  # 统一原生 Hook 事件/决策模型与适配器注册表
│   │   ├── native_workflow.go         # 跨宿主上下文交付、诊断、执行确认与文件范围判定
│   │   ├── native_store.go            # Git worktree 隔离的 v2 会话快照持久化与诊断同步更新
│   │   ├── native_store_lock_windows.go # Windows 跨进程会话 LockFileEx 文件锁
│   │   ├── native_store_lock_unix.go    # Unix 跨进程会话 Flock 文件锁
│   │   ├── cursor_hook.go       # Cursor 原生 Hook 适配器 (beforeSubmitPrompt / preToolUse / postToolUse / afterAgentResponse)
│   │   ├── antigravity_hook.go  # Antigravity IDE 原生 Hook；空 response 回读 transcript，空 TurnID 绑定 ActiveTurnID
│   │   ├── claude_hook.go       # Claude Code 原生 Hook 适配器
│   │   ├── codex_hook.go        # Codex 原生 Hook 适配器（含 apply_patch 严格解析）
│   │   ├── windsurf_hook.go     # Windsurf Cascade 原生 Hook 适配器（退出码 2 阻断）
│   │   └── workflow.go          # 上下文产物落盘、会话活跃指针、诊断五要素结构化校验与状态机
│   ├── git/
│   │   ├── exclude.go      # .git/info/exclude 受管块管理、去重与根目录寻径
│   │   ├── hook.go         # Git Hooks 安装、第三方链式代理、卸载恢复、状态查询与防偷跑
│   │   ├── diff.go         # 原生 Git Diff 提取、范围对比与分支元数据读取（兼容空仓库）
│   │   └── repo.go         # 无仓库工程自动 git init 与物理路径穿透校验
│   ├── guard/
│   │   └── preflight.go    # Phase 0 静态安全红线、违规行自动脱敏与固定 Tree OID 暂存区定向审计
│   ├── relay/
│   │   ├── manifest.go     # TASK.md Frontmatter 双模解析（含多角色、快照与物证摘要字段）
│   │   ├── lock.go         # .ai-memory/locks/task.lock 租约锁（含 SessionId 隔离）与 .transition 守护锁
│   │   ├── lock_os_windows.go # Windows 跨进程 LockFileEx 过渡互斥锁
│   │   ├── lock_os_unix.go    # Unix 跨进程 Flock 过渡互斥锁
│   │   └── relay.go        # 认领、只读预检、会话角色卡、事务交接、指定接棒人与角色核验及终态归档编排
│   ├── reporter/
│   │   ├── report.go       # 四态数据汇聚、Shareable 脱敏、HTML 模板编译落盘与历史查找
│   │   └── browser.go      # 跨平台系统浏览器安全拉起实现 (rundll32 / open / xdg-open)
│   └── harness/
│       ├── fs.go           # 跨平台软链、拷贝降级与崩溃安全原子写 (WriteFileAtomic)
│       └── scaffold.go     # MAP.md / contexts / TASK / MEMORY 骨架初始化
├── internal/
│   └── templates/
│       ├── embed.go        # go:embed 静态资源声明
│       ├── review.html.tpl # 自包含 HTML 审查报告模板 (零 CDN 外链依赖)
│       ├── task.tpl        # YAML Frontmatter + 接力四要素任务看板模板
│       ├── SKILL.md        # 核心 AI 协同规约 (SSOT)
│       ├── ignore.tpl      # .ignore 索引防爆仓模板
│       ├── agents.tpl      # MAP.md 初始骨架模板
│       ├── context.tpl     # contexts/context.md 技术契约模板
│       └── memory.tpl      # MEMORY.md 长期记忆模板
├── vendor/                 # 离线打包依赖
├── go.mod
├── go.sum
└── main.go
```

### 3.2 三层策略配置与开放式 Agent 分发策略

配置采用“个人全局（`~/.agate/config.toml`）$\rightarrow$ 团队项目（`.agate/config.toml`）$\rightarrow$ 本机私有（`.agate/config.local.toml`）”三层合并架构，解析期通过 `NormalizeGuardPolicy` 统一规范化策略值并拒绝非法写法，`UpsertProfile` 使用文件级互斥锁与原子替换防止并发覆盖，本机私有配置对安全门禁（`guard.strict`、`hooks.install`、`guard.todo`、`guard.absolute_path`）强制执行**单调收紧（只升不降）**。初始化目标采用确定性优先级：显式 `-t` 参数优先，其次读取配置中的 `agent.targets`，再通过两阶段指纹（含自定义档案的 `env_keys` 与 `term_programs`）识别当前 Agent 环境，最后探测项目已有规则入口；当上述线索均无法确定目标时，返回明确错误要求显式传入 `--targets`，绝不盲目猜测默认工具。

规则分发采用 `BuildPlan`（只读预览）与 `Plan.Apply`（排他锁 + 双重快照复核 + 原子落盘）分离架构，支持 `markdown`（标准受管区块）、`frontmatter-md`（保留或注入 YAML Frontmatter 的 `.mdc` 规则）与 `pointer`（轻量寻路指针并内嵌 SHA-256 摘要）三大渲染范式，保留区块外用户自定义内容；对 Git 已跟踪文件（含大小写不敏感文件系统下的同名物理文件）默认阻断，须由用户显式传入 `--allow-tracked` 方可合并；原生 Hook 装配支持 `--native-hooks=auto|off|require`，`require` 模式遇跳过或阻塞即报错。

### 3.3 CI 远程门禁

`.github/workflows/agate.yml` 在 Pull Request 和 `main` 推送事件中注入不可变 PR 基线环境变量（`GITHUB_PR_BASE_SHA` / `GITHUB_PR_HEAD_SHA`）并执行 `agate ci verify [--base <ref>] [--head <ref>]`；GitLab 可使用 `.gitlab-ci.yml`。该入口固定启用严格验证、`Shareable` 可分享脱敏模式与 HTML 报告：优先采用显式范围与不可变 PR 基线（`GITHUB_PR_BASE_SHA` / `GITHUB_EVENT_PATH` / 合并提交首父提交 `head^1`），次选 `GITHUB_BASE_REF` 等分支/CI 变量或回退 `HEAD~1..HEAD`；只要目标 `head` 存在即始终通过 `--commit <head>` 隔离校验，若显式参数或 CI 环境变量给出了不可解析的目标提交则直接报错阻断（严禁回退校验当前工作树）。本地 `pre-commit` / `pre-push` 属于开发体验层，远程 CI 才是最终合并裁决层；即使本地使用 `--no-verify` 绕过 Hook，Required status check 仍会阻止未通过的 Pull Request 合并。

### 3.4 可选 Jev 语义决策适配层（规划）

Agate 的核心职责是可复现的确定性门禁：扫描、测试、Hook 与 CI 的结果直接形成允许或阻断。Jev Skills 适合承担另一类问题：当证据完整但结论无法用简单规则描述时，对候选恢复路径、任务交接完整度、Agent 接手建议和审查优先级给出结构化判断。

```text
确定性事实（Guard / Test / Hook / CI）
                ↓
可选 Jev 语义建议（choice / score / needs_review）
                ↓
当前 Agent 或人类确认下一步
```

该适配层必须保持可插拔和默认关闭，避免破坏 Agate 的单二进制、离线可用与零外部运行时依赖特征。Jev 的选择结果不等价于授权：不能放行安全问题、绕过测试、解除 Git Hook，也不能触发提交、推送或合并。API 调用前需用户明确同意，输入必须脱敏并最小化；无法判断、`needs_review` 或 API 失败时只能转人工，不得静默模拟或放行。

### 3.5 跨平台软链与优雅降级算法
在 Windows 环境下，普通用户通常没有 `SeCreateSymbolicLinkPrivilege` 权限。若盲目调用 `os.Symlink` 会抛出 `A required privilege is not held by the client` 错误。

`agate` 采用如下两段式容错机制（非 Windows 下对相对路径自动计算相对于目标父目录的路径后再创建软链）：
```go
func LinkOrCopy(src, dst string) error {
    // 1. 尝试符号链接 (Linux / macOS / 开启开发者模式的 Windows)
    err := os.Symlink(linkTarget, dst)
    if err == nil {
        return nil
    }

    // 2. 捕获权限不足或 Windows 特殊错误，平滑降级为物理文件拷贝
    if runtime.GOOS == "windows" || isPrivilegeError(err) {
        return copyFile(src, dst)
    }

    return err
}
```

### 3.6 验证调度状态机 (`agate verify`)
`agate verify` 为 Agent 提供确定性的交付验收门禁，其执行遵循严格的两阶段防御：

```mermaid
graph TD
    Start[执行 agate verify] --> Phase0[Phase 0: 仓库纯净度与安全合规前置拦截]
    Phase0 --> CheckClean{通过合规扫描?<br/>- 绝对路径泄露<br/>- 二进制/大图片<br/>- 未隔离私有文件<br/>- vendor上游污染}
    CheckClean -->|违规报错| ExitFail[输出 FAIL 退出码 1 熔断拦截]
    CheckClean -->|合规通过| CheckCustom{是否存在自定义脚本?}
    CheckCustom -->|存在 verify.sh 或 verify.cmd| RunCustom[执行项目专属验证脚本]
    CheckCustom -->|不存在| CheckBuild{探测常见构建配置文件?}
    CheckBuild -->|pom.xml| RunMaven[mvn test-compile -q]
    CheckBuild -->|package.json| RunNpm[npm test --if-present]
    CheckBuild -->|go.mod| RunGo[go test ./...]
    CheckBuild -->|无上述文件| RunFallback[通用轻量语法/文件完备性扫描]
    RunCustom --> ResultCheck{退出码 == 0 ?}
    RunMaven --> ResultCheck
    RunNpm --> ResultCheck
    RunGo --> ResultCheck
    RunFallback --> ResultCheck
    ResultCheck -->|是| ExitPass[输出 PASS 退出码 0]
    ResultCheck -->|否| ExitFail
```

### 3.7 关键工程优化与安全设计

#### 1. 崩溃安全原子写入 (`pkg/harness/fs.go:WriteFileAtomic`)
规约分发或模板更新时，直接调用 `os.WriteFile` 在遇到断电或强杀时容易造成半截文件损坏。Agate 采用标准的崩溃安全原子模式：
- 在目标文件同卷目录下创建临时文件；
- 将内容完全写入后调用 `file.Sync()` 强制将数据刷入物理磁盘介质；
- 调用操作系统原生原子重命名（`os.Rename`）瞬间替换目标文件，确保任何意外场景下原文件完整无损。

#### 2. 大仓库批量内存忽略优化与防父目录污染 (`pkg/guard/preflight.go:newGitContext`)
在包含数万未跟踪文件的大型仓库中，对每个文件调用一次 `git check-ignore` 子进程会产生秒级甚至十秒级的进程创建开销。
Agate 在初始化扫描上下文时，批量执行 `git -c core.quotepath=false ls-files --others -i --exclude-standard`（缓存被忽略文件）及 `--directory`（仅将以 `/` 结尾的整目录忽略项写入 `ignoredDirs`），既将常规忽略检测系统调用降为 0，又防止目录内单个被忽略普通文件污染父目录导致新创建的未跟踪违规文件漏检。

#### 3. 暂存区与提交快照精准审查 (`agate verify --staged` / `--commit <ref>`)
解决工作区脏代码与实际准备提交或推送内容脱节的痛点：
- `--staged` 固定锁定基准树（`HEAD^{tree}` 或空树）与 Git 索引（Index）Tree OID 快照，结合 `git show` 与双树对比 `GetGitDiffBetweenTrees` 直接审查待提交内容（包含双地图暂存校验、不回退工作树）与隔离测试，保障验证期 `HEAD` 漂移不污染报告 Diff；
- `--commit <ref>`（由 `pre-push` 或 `agate ci verify` 按目标提交触发）先将 `<ref>` 解析为不可变 40 位提交 SHA 并检出隔离快照执行静态审计、动态测试与报告 Diff 绑定；
- 仅当暂存区或待推送提交内容触发安全红线或测试失败时阻断，未暂存的本地探索性脏代码互不干扰；
- **纯文档静态快路径与 `--static-only`**：在工作区、`--staged` 与 `--commit` 模式下，当非严格（`!strict`）且非熔断恢复状态、且变更集全部命中通用纯文档后缀白名单（`.md`/`.markdown`/`.mdx`/`.txt`/`.rst`/`.adoc` 及 `LICENSE`/`NOTICE`/`AUTHORS`/`CHANGELOG`，并 fail-closed 排除 `internal/templates/`、`templates/`、`testdata/`、`fixtures/`、`.github/`、`.agate/` 及多父合并提交）时，完整执行 Phase 0 静态安全审计后自动跳过动态测试与构建；同时提供显式 `--static-only` 参数（与 `--strict`/`--skip-guard` 互斥）。

#### 4. 自举验证退出码透传与 CI/宿主机单测环境隔离 (`verify.cmd` / `cmd/*_test.go`)
保障本地与 GitHub Actions/GitLab CI 流水线测试结果确定一致：
- 根目录自举脚本 `verify.cmd` / `verify.sh` 严格透传 `go test` 与 `go build` 退出码，避免批处理块内错误码被吞没导致假绿；
- 涉及临时 Git 仓库与 `agate ci verify` 的单元测试统一隔离宿主机全局 Git 配置（`GIT_CONFIG_GLOBAL`/`core.hooksPath`）并通过 `clearCIEnv` 清空 9 项 CI 环境变量（`GITHUB_SHA`、`GITHUB_PR_*`、`GITHUB_EVENT_PATH`、`CI_COMMIT_*` 等），防止宿主 Runner 环境变量泄漏进临时测试仓触发误报。

### 3.8 跨 Agent 任务接力与状态机设计 (Agate Relay)
为了支持开发者在多款 AI 编程助手（Codex、Cursor、Antigravity、Claude Code、Windsurf）之间丝滑接力，Agate 引入了轻量级离线任务中枢：

1. **状态机全生命周期驱动**：
   ```
   [TODO / 空闲]
         │  agate task claim (HANDOVER_READY/BLOCKED 且非 --force 时同样核验 next_agent / next_role)
         ▼
     [CLAIMED]
         │  代码编辑中
         ▼
   [IN_PROGRESS]
         │  agate task handover (只读预检前置 -> Phase 0 + 动态测试门禁 -> 锁内写看板/释锁 -> 原子重命名发布 HTML 物证)
         ▼
   [HANDOVER_READY] ──── agate task resume (核验 next_agent / next_role) ────► [IN_PROGRESS] (新 Agent 接棒)
         │
         │  agate task done (只读预检前置 -> 全量门禁/ops 物证核验 -> 事务写看板/解绑锁 -> 原子重命名发布 HTML)
         ▼
      [DONE] (终态归档)
   ```
2. **多 Agent / 多会话租约互斥锁与 OS 级过渡守护 (`pkg/relay/lock.go` & `lock_os_*.go`)**：
   - 采用 `.ai-memory/locks/task.lock` 软互斥保护，配对 `task.lock.transition` 原子排他过渡锁与跨进程 OS 级文件互斥锁 `task.lock.oslock`（Windows `LockFileEx` / Unix `Flock`，覆盖 `AcquireLock`、`ReleaseLock` 及过期过渡锁原子重命名回收），记录持有者 Agent、角色（`role`）、会话标识（`session_id`）与到期时间；当现行锁带有非空 `session_id` 时，严格拒绝空会话 ID 调用方（除非传入 `--force`）；
   - 默认 2 小时租约，超时自动释放，杜绝 Agent 异常退出导致的死锁；支持同工具多窗口会话隔离与 `--force` 应急强制抢占。
3. **多角色协同、事务基线、延迟发布与代码快照绑定 (`pkg/relay/relay.go`)**：
   - 支持 `--role dev|test|ops` 与 `--next-role` 角色流转，在 `.ai-memory/sessions/active-role.md` 生成当前会话专属角色边界卡（零侵入根目录共享 `AGENTS.md`/`.cursorrules`）；
   - `handover` 与 `done` 先执行只读预检（`PreflightHandoverBaseline` / `PreflightDoneBaseline`）再调度动态自检，锁外先写入 `.pending-review-*.html`（不暴露给 `FindLatestReport`），事务锁内复核基线并依次完成角色卡、看板写入与租约释放后再原子 `os.Rename` 发布正式 `review-*.html`（任一步失败全量回滚并通过 `errors.Join` 透传 `removeReportFile` 清理错误）；`ComputeWorkspaceDigest` 通过 `git --no-optional-locks ls-files --stage -z` 免疫 `git status` 索引 stat 刷新假漂移，并完整纳入 `vendor/`、`node_modules/` 与防环路符号链接真实目标内容；`ops` 角色跳过复验时强制核验前序 HTML 的 SHA-256 与 `<meta name="agate-evidence">` 结构化绑定；`task done` 按 `verify_mode` 区分终态输出口径（跳验或纯静态绝不宣称具备上线/合并条件）。
4. **不可篡改流转审计时间线 (Handover Timeline)**：
   - 每次交接在 `TASK.md` 正文末尾自动追加结构化表格行（自动转义备注中的 `|` 分隔符），记录交接时间、From/To、HTML 审查物证与批注；
   - 解析时采用通用非贪婪二级标题截断与 CRLF 归一化，彻底防御 Markdown 表格对“暗坑警示”四要素的污染。

### 3.9 自包含单文件 HTML 审查报告引擎 (Agate Reporter)
用于解决团队异步代码评审、自检物证核验与合规归档：
- **纯原生自包含**：HTML 模板内嵌样式与折叠脚本，零外部 CDN 网络依赖，脱网双击即看；
- **四态汇聚、三态综合结论、脱敏与元数据绑定**：采用 `passed`/`failed`/`blocked`/`skipped` 四态检查结论并显式区分 `DiffSource`/`DiffError`（Git 仓库内 Diff 采集报错直接纳入 `hasFailure` 输出 `FAIL`，非 Git 缺失 Diff 或存在跳过项降级为 `PARTIAL`，两者均禁止给出 `PASS`），聚合展示已脱敏（覆盖多行 PEM 私钥与引号密钥）的 Phase 0 7 大安全红线体检、Git 分支与冻结双树暂存/工作区/范围 Diff 对比、当前任务状态机与自动化单测日志；`Shareable` 模式进一步限制私有看板与敏感文件 Diff 并注入 `<meta name="agate-evidence">`；
- **跨平台安全弹出**：`pkg/reporter/browser.go` 原生支持 Windows (`rundll32 url.dll,FileProtocolHandler`，规避 `cmd.exe` 元字符注入)、macOS (`open`) 与 Linux (`xdg-open`) 浏览器秒级自动唤起并异步回收子进程句柄。

### 3.10 两振熔断机制 (Two-Strike Circuit Breaker) 物理实现
为了在物理层彻底杜绝 AI Agent 面对报错盲目猜测、反复死循环改动代码：
- `cmd/verify.go` 在 `.ai-memory/.verify_streak` 中原子维护连续自检失败计数，并由 `.ai-memory/locks/verify-streak.lock` 串行化保护（Windows 下对 `DELETE_PENDING` 权限竞态做短时退避重试）；
- 唯有当静态审计未跳过且动态测试实际执行并通过时（包括 `agate task handover`/`done`），计数器才重置归零；空暂存、`--skip-guard`、`--static-only`、纯文档静态快路径或 `[SKIP:NO_TOOLCHAIN]` 等未完整校验分支均保留原有失败计数；
- 当检测到连续自检失败次数 `>= 2` 时，CLI 强行向终端输出醒目红色熔断警示框，提示 Agent 必须停手交还主控权；人类传入 `--resume-after-break` 后，唯有当次完整执行静态+动态自检并真正通过才会解除熔断计数，未完整执行时直接返回红色 `[FAIL]` 并保留原计数。

### 3.11 开放式工具扩展体系与多工具独立窗口视图 (`agate profile` & `agate workspace`)
针对 AI 编程工具生态无法静态穷举以及同仓多工具规则并存干扰两大架构挑战：
1. **三大规则范式抽象 (`pkg/agent/profile.go` & `pkg/adapter/plan.go`)**：
   - 将所有 AI 编程工具的规则文件归纳为三种通用范式：`markdown`（标准受管区块合并）、`frontmatter-md`（保留或生成顶部 YAML Frontmatter 的 `.mdc` 规则）与 `pointer`（轻量寻路指针引用并内嵌规则 SHA-256 摘要）；
   - 支持在自定义档案中声明 `env_keys`（强指纹）与 `term_programs`（弱指纹），通过 `DetectEnvironmentWithProfiles` 实现免 `-t` 自动环境识别。
2. **三层配置、规范化与文件锁保护 (`pkg/config/config.go` & `cmd/profile.go`)**：
   - 支持 `~/.agate/config.toml`（个人全局工具库）+ `.agate/config.toml`（团队共享）+ `.agate/config.local.toml`（本机私有覆写）三层叠加，解析期通过 `NormalizeGuardPolicy` 统一规范化策略值并拒绝非法写法，`UpsertProfile` 通过文件级互斥锁与原子替换防止并发覆盖；
   - 本机私有配置对安全门禁（`guard.strict`、`hooks.install`、`guard.todo`、`guard.absolute_path`）实行**单调收紧（Monotonic Tightening，只升不降）**，杜绝本机配置私自放宽团队安全红线。
3. **窗口级独立视图隔离 (`pkg/workspace/workspace.go` & `cmd/workspace.go`)**：
   - 通过 `agate workspace plan/apply/restore/open` 在 `.ai-memory/workspaces/<target>.code-workspace` 生成带托管归属指纹（`agateManaged`/`agateTarget`/`agateDigest`，遇用户自建或手改文件保留并报冲突）的窗口独立 `files.exclude` 视图文件，过滤清单从 `pkg/agent` 注册表动态生成，仅隐藏其他工具规则并保留当前工具规则与共享双地图，完全不触碰团队共享 `.vscode/settings.json`。

### 3.12 多源身份感知与跨会话安全信封 (`pkg/agent/*` & `cmd/detect.go`)
针对 SSH Remote、WSL、容器与 `tmux` 复用终端中环境变量丢失或残留导致身份误判的问题：
1. **宿主 (`Editor`) 与执行者 (`Runner`) 严格解耦**：避免将仅处于某 IDE 集成终端内的人类普通命令误判为自动化 Agent 正在执行，`agate task` 仅采信确凿的 `Runner` 身份，而 `agate init` 通过 `EffectiveTarget()` 优先采信确知 `Runner`、次选确知 `Editor`；
2. **远程路径与受限祖先进程印证**：区分当前会话专有路径变量（如 `VSCODE_GIT_ASKPASS_NODE`）与全局残余 `PATH`；Linux 下沿 PPID 向上受限采集最多 4 层祖先进程（内置 `visited` 防环且禁读 `cmdline`），并以活跃父进程压制跨宿主残留环境变量；
3. **跨会话安全信封 (`AGATE_SESSION_CONTEXT`)**：支持受控来源（`terminal`/`ssh`/`extension`/`ide`/`ci`；缺失 `src`/`source` 时归一化为 `unknown` 并在仲裁校验阶段同等降级拒绝）在子会话间传递带 `exp` 时效与凭据防火墙保护的身份声明，并在 `agate detect --explain` 与 JSON 输出中自动抹除内部 `SessionID`。

### 3.13 提示词物理锚定编译器、双轨纠偏与多宿主 Native Hook (`pkg/prompt/*` & `cmd/prompt.go`)
针对开发者在日常使用中常输入简短口语指令导致 AI 盲猜文件、或工作区残留脏文件误导 AI、或指令已清晰却被过度扩写三大痛点：
1. **四源物理现场动态锚定**：零硬编码模糊词，通过 `git --no-optional-locks status --porcelain=v1 -z` 确定性聚合 Git 活跃现场（分支、Commit、兼容中文/转义与重命名的脏文件列表及 `.verify_streak` 熔断计数）、`MAP.md` 关联模块切片、`TASK.md` 非 `DONE` 在途断点与 `MEMORY.md` 精确匹配生效范围的卡片；
2. **三级锚定置信度与清晰指令收敛**：
   - `explicit`（高置信度）：指令包含明确路径或传入 `-s/--scope` 时，自动折叠无关工作区脏文件列表（仅保留脏文件总数摘要），并将 `agate-intent` 指引切换为“防画蛇添足收敛模式”（遵循最小影响原则，无额外连带直接填“无”）；
   - `inferred_dirty`（推测兜底）：指令未指明路径且仅靠 Git 脏文件关联时，显式打上 `[推测锚定-待核验]` 警示，防止无关脏文件误导模型；
   - `unresolved`（未决澄清）：未命中路径且无关联脏文件（或启用 `--no-dirty`）时，引导模型结合 3-Hop 双地图向用户澄清；
3. **显式纠偏参数、v2 会话隔离、多宿主轮次归属与原生 Hook 门禁闭环**：支持 `-s/--scope` 强制锁定目标（拦截空白字符串与孤立顶层容器目录 `pkg`/`internal` 并自动去重）及 `--no-dirty` 排除脏文件干扰；内置信封同步要求 `agate-plan` 候选格式登记；多宿主原生 Hook 快照存储于 `.git/agate/requests/v2/<host>/<workspace-hash>/` 并受跨进程 OS 级文件锁（`LockFileEx`/`Flock`）保护，`--set-diagnosis` 同步更新 `v2` 快照；Windsurf 提取 `execution_id`/`turn_id`、Claude Code 扫描 `transcript_path` 步界与用户输入、Antigravity `PreInvocation` 记录步界下限并结合 `TurnSeq`/`PrevUserInput`/`MinResponseStep` 阻断空 `TurnID` 迟到回复；Antigravity `replace_file_content`/`multi_replace_file_content` 与 Codex（支持 heredoc 解包、显式状态机识别缩进头部、引号 `diff --git`/时间戳/无前缀 unified diff）严格解析校验的 `apply_patch` 均统一纳入结构化文件编辑门禁。

---

## 四、 跨平台与技术选型论证

### 4.1 为什么选择 Go 而非 Node.js (npx) / Python / Shell？

| 考量维度 | Go 单二进制方案 | Node.js (npx) 方案 | Shell 脚本方案 |
| :--- | :--- | :--- | :--- |
| **外部运行时依赖** | **零依赖**。开箱即用，无环境绑架 | 强依赖宿主机已安装 Node.js/npm | 依赖 Bash/PowerShell，语法差异大 |
| **Git Hook 启动耗时** | **< 10ms**，无感知极速拦截 | 200~800ms，每次提交明显卡顿 | 10~50ms，但在 Windows 上极不稳定 |
| **跨平台路径与权限** | 标准库原生抽象抹平 OS 差异 | 需要第三方 npm 模块拼接处理 | Windows 与 Linux 脚本逻辑完全分裂 |
| **分发与更新** | 单文件拷贝、Homebrew、Scoop | `npm install -g` 或 `npx` | 手动下载 `curl | bash`，维护繁琐 |
| **后端/运维无前端场景** | 100% 友好，纯 Java/Go/C++ 项目无负担 | 纯后端服务器需被迫额外安装 Node 运行时 | 勉强支持，但跨系统难以移植 |

结论：对于底层 Git 治理与轻量门禁工具，编译型单二进制（Go）在启动性能、通用性与系统侵入性上具有压倒性优势。

---

## 五、 后续演进路线图 (Roadmap)

### Phase 1: 核心基础（已完成落地）
- [x] CLI 根命令骨架与嵌入式模板（`go:embed`）；
- [x] 多 Agent 规则分发与软链降级拷贝；
- [x] `.git/info/exclude` 自动化去重注入与隔离；
- [x] `agate verify` 自检门禁与本地 `pre-commit` 拦截。

### Phase 2: 动态架构地图与多 Agent 接力（已完成落地）
- [x] `agate scan`：自动解析项目 `pom.xml`、`package.json`、`go.mod` 等，自动丰富 `MAP.md` 端口拓扑；
- [x] `agate task`：跨 Agent 与多角色（`dev`/`test`/`ops`）协同接力看板、同工具多窗口 `SessionId` 租约锁、独立会话角色卡与 `snapshot_digest` 代码快照一致性核验；
- [x] `agate export` & `agate view`：自包含 HTML 审查物证报告导出与极速预览；
- [x] 两振熔断机制（Two-Strike Circuit Breaker）：物理失败计数器与终端红框拦截；
- [x] `agate profile` & `agate workspace`：开放式工具档案扩展（三大规则范式、动态环境指纹嗅探、三层配置与安全单调收紧）及多工具 `.code-workspace` 窗口级独立视图隔离；
- [x] `agate detect`：宿主 Editor 与执行 Runner 解耦、远程服务端路径白名单、受限祖先进程探针与 `AGATE_SESSION_CONTEXT` 跨会话安全信封；
- [x] `agate prompt`：四源物理现场动态锚定、三级置信度分级、清晰/模糊双轨自适应分流与局部纠偏重锚定闭环。

### Phase 3: CI/CD 接入与云端发布（部分完成）
- [x] GitHub Actions Goreleaser 跨平台全自动发版流水线；
- [x] 语义化版本自动化发布脚本（`./scripts/bump.sh`）；
- [x] Pull Request 与 `main` 推送的 Agate 严格验证及 HTML 报告 Artifact；
- [ ] 规则一致性校验（`agate check --strict`），防止本地规约被手动意外篡改。

### Phase 4: 可选语义决策辅助（规划）
- [ ] 定义 Jev 适配器接口与本地审查物证格式；
- [ ] 在 `agate task` 中提供交接完整度与接手建议，但不自动流转状态；
- [ ] 在 `agate verify` 中提供失败分流建议，但不改变 PASS/FAIL 结果；
- [ ] 建立脱敏、用户同意与 `needs_review` 人工升级机制。
