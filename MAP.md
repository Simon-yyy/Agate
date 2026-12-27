# 项目模块地图 (MAP.md)

## 一、项目架构与工程定位

HarnessGate 的命令行程序是 **Agate（`agate`）**。它把团队规约分发给编程助手，在编辑、提交和推送前分别检查修改范围与代码质量，并为跨角色交接生成可复核的 HTML 报告。

- **源码基线**　v0.8.0，版本定义见 [cmd/root.go](cmd/root.go)。安装版本请另查 `agate --version`、实际命令路径和 Hook 状态。
- **运行入口**　[main.go](main.go) 调用 `cmd.Execute`。[go.mod](go.mod) 声明 Go 1.21，命令层使用 Cobra 与 pflag，依赖随 `vendor/` 提供。CLI 没有常驻服务或监听端口。Git 操作、项目自检和打开编辑器分别依赖相应的本机工具。
- **寻路顺序**　先在本页定位模块，再读 [技术契约](contexts/context.md)，最后进入对应源码与测试。需要了解设计取舍时再读 [架构设计](docs/DESIGN.md) 和 [协议规范](docs/SPEC.md)。
- **证据范围**　规约文件、编辑器原生 Hook、Git Hook 和远端 CI 各有独立的启用条件。某一层检查通过，不能据此推断其他层已生效。

## 二、按任务选择入口

### 先检查现场

以下命令供在目标项目根目录核对现状。预览可能指出冲突或证据不足，先读提示，再决定是否执行写入。

| 要确认的事情 | 只读入口 | 重点看什么 |
| --- | --- | --- |
| 当前调用哪份程序 | `agate --version`，PowerShell 用 `Get-Command agate`，Bash 用 `command -v agate` | 源码、归档和 PATH 中的程序可能来自不同构建 |
| 助手识别是否准确 | `agate detect --explain --json`、`agate profile list` | 宿主 Editor、执行者 Runner、冲突和档案路径 |
| 初始化会改哪些入口 | `agate init -t cursor --dry-run` | 规则更新、Git 跟踪、原生配置和建库预告 |
| 私有文件是否真的被忽略 | `agate isolate --dry-run` | 同时看本地规则、已跟踪状态和实际忽略匹配 |
| Git 与原生 Hook 分别装了什么 | `agate hook status`、`agate hook native status` | 前者检查生效目录与脚本，后者只盘点配置 |
| 能否定位到正确模块 | `agate prompt "核对验证结论" -s pkg/verification --no-dirty --json` | 目标、锚定来源、地图切片。显式路径不代表已确诊 |
| 依赖和端口声明 | `agate scan` | 读取项目文件，不探测运行中的服务 |
| 多窗口如何展示规则 | `agate workspace plan -t cursor,windsurf` | 预览视图文件、保留项和隐藏项 |
| 当前任务由谁持有 | `agate task status` | 任务、角色、接棒对象与租约。`resume` 会写入状态 |

### 需要写入或运行程序时

| 目标 | 入口与影响 | 对应契约 |
| --- | --- | --- |
| 注册工具、安装规则 | `agate profile add` 写配置，`agate init` 按计划写入规则、地图及其他项目资产 | [配置合并](contexts/context.md#配置合并) · [初始化与规则分发](contexts/context.md#初始化与规则分发) |
| 配置隔离与本地门禁 | `agate isolate` 修改 Git 私有排除，`agate hook install` 和 `uninstall` 管理本地脚本与路径 | [Git 隔离与提交检查](contexts/context.md#git-隔离与提交检查) |
| 排查编辑被拒绝 | 先核对会话、确认轮和目标路径。`agate hook native rollback --host <宿主>` 会修改客户端配置 | [原生事件与确认](contexts/context.md#多宿主统一-native-hook-契约) |
| 刷新技术栈或窗口 | `agate scan --write` 回填双地图。`workspace apply` 生成视图，`restore` 清理视图，`open` 启动客户端 | [扫描与窗口视图](contexts/context.md#扫描与窗口视图) |
| 验证代码或特定版本 | `agate verify` 检查工作区，`--staged` 检查暂存树，`--commit <ref>` 检查提交。`--strict --report` 要求完整证据 | [验证与熔断](contexts/context.md#验证与熔断) |
| 查看或生成报告 | `agate view` 按文件名打开最新报告，查找失败时尝试现场导出。`agate export` 单独导出，`agate verify --report` 随验证生成 | [报告与退出码](contexts/context.md#报告与退出码) |
| 跨角色接力 | `agate task claim`、`handover`、`resume`、`done` 均改变任务或租约。只对已授权的当期任务使用 | [任务接力](contexts/context.md#任务接力) |
| 构建与交付 | 本地归档、安装、提交、标签、推送和对外发布是分开的动作 | [构建与发布](contexts/context.md#构建与发布) |

### 从现象追到实现

- **初始化找不到目标**　先检查 `agent.targets`，再沿 `EffectiveTarget` → 规则分发计划 → 原生配置计划排查。已有文件只说明发现了入口。
- **回复“执行”后仍不能写入**　从宿主事件解码进入 `ApplyNativeWorkflow`，核对两轮上下文读取、候选方案、确认记录与每个文件的相对路径。
- **本地通过，提交或 CI 失败**　先比对工作区、暂存树和目标提交，再看各快照中的配置、脚本与依赖，最后检查报告中跳过和失败的原因。
- **接棒时报告已过期**　比对任务、角色、工作区摘要、报告摘要、验证策略和工具版本。忽略的依赖及生成文件也可能改变摘要。

## 三、模块拓扑与职责分工

### 命令行与验证编排 (`cmd/`)

[root.go](cmd/root.go) 管理版本、Cobra 分发与通用退出码。[main.go](main.go) 是程序入口。子命令解析选项、选择数据来源并调用下层包。

| 命令 | 实现及排查顺序 | 代表性测试 |
| --- | --- | --- |
| `init`、`detect`、`profile` | [init.go](cmd/init.go) 编排分发与建库。[detect.go](cmd/detect.go) 展示证据，[profile.go](cmd/profile.go) 管理档案 | [初始化边界](cmd/init_review_test.go) · [环境识别](cmd/detect_test.go) |
| `prompt` | [prompt.go](cmd/prompt.go) 区分普通编译、标准输入、宿主事件和诊断登记 | [参数与协议](cmd/prompt_test.go) |
| `scan`、`workspace` | [scan.go](cmd/scan.go) 解析声明并回填地图，[workspace.go](cmd/workspace.go) 选择视图目标 | [扫描](cmd/scan_test.go) · [窗口](cmd/workspace_test.go) |
| `isolate`、`hook` | [isolate.go](cmd/isolate.go) 预览或写入排除项，[hook.go](cmd/hook.go) 分别调用 Git 和宿主配置接口 | [Hook 命令](cmd/hook_test.go) |
| `verify` | [verify.go](cmd/verify.go) 冻结快照并组织静态审计。[verify_detection.go](cmd/verify_detection.go) 找入口，[verify_runner.go](cmd/verify_runner.go) 执行与裁剪日志，[verify_streak.go](cmd/verify_streak.go) 管理连续失败 | [验证模式](cmd/verify_test.go) · [调度与恢复](cmd/verification_regression_test.go) |
| `ci verify`、`export`、`view` | [ci.go](cmd/ci.go) 确定基线和目标，[export.go](cmd/export.go) 导出报告，[view.go](cmd/view.go) 打开报告 | [CI 范围](cmd/ci_test.go) · [报告导出](cmd/export_test.go) |
| `task` | [task.go](cmd/task.go) 预检任务身份、调度验证并提交状态变更 | [状态流转](cmd/task_test.go) · [失败保留租约](cmd/task_evidence_test.go) |

### 工具识别与档案 (`pkg/agent/`)

- [context.go](pkg/agent/context.go) 定义 Editor、Runner 和 `EffectiveTarget`。[registry.go](pkg/agent/registry.go) 汇总候选，[profile.go](pkg/agent/profile.go) 校验内置和自定义入口，[session.go](pkg/agent/session.go) 解析 `AGATE_SESSION_CONTEXT`。
- [collector.go](pkg/agent/collector.go) 处理祖先进程证据，平台实现见 [Windows](pkg/agent/collector_windows.go)、[Linux](pkg/agent/collector_linux.go) 和 [其他平台](pkg/agent/collector_other.go)。
- [native_runtime.go](pkg/agent/native_runtime.go) 分别判断协议和版本。[Windows 版本读取](pkg/agent/native_runtime_windows.go) 与 [其他平台实现](pkg/agent/native_runtime_other.go) 的能力不同。核对 [协议与版本测试](pkg/agent/native_runtime_test.go)。

### 分层配置 (`pkg/config/`)

[config.go](pkg/config/config.go) 的 `Load` 与 `LoadWithGlobal` 决定读取范围，`mergeLayer` 处理各字段优先级，`UpsertProfile` 在文件锁内更新档案。策略变更同时检查 [配置测试](pkg/config/config_test.go) 和 [边界回归](pkg/config/fixes_test.go)。

### 规则与原生配置分发 (`pkg/adapter/`)

- [adapter.go](pkg/adapter/adapter.go) 查找全局正文、识别旧规约并预览差异。[plan.go](pkg/adapter/plan.go) 处理规则入口、重叠读取、跟踪保护、受管区块与执行前复核。
- [native_plan.go](pkg/adapter/native_plan.go) 定义每种宿主的计划事件、配置合并、备份、归属检查、状态与回退。实际事件处理位于 `pkg/prompt/`。
- 验证入口包括 [规则渲染](pkg/adapter/plan_test.go)、[原生计划](pkg/adapter/native_plan_test.go) 和 [所有权及冲突](pkg/adapter/review_test.go)。

### 提示词与原生事件 (`pkg/prompt/`)

- [compiler.go](pkg/prompt/compiler.go) 结合路径、Git 变更、地图、任务与记忆卡片编译提示词。[workflow.go](pkg/prompt/workflow.go) 管理请求状态及诊断五要素。
- [native_hook.go](pkg/prompt/native_hook.go) 注册适配器。客户端载荷经过 `Decode` → [native_workflow.go](pkg/prompt/native_workflow.go) 的 `ApplyNativeWorkflow` → `Encode`。文件范围与确认重投要同时检查 [native_binding.go](pkg/prompt/native_binding.go)。
- [native_store.go](pkg/prompt/native_store.go) 隔离工作树和会话记录。跨进程锁见 [Windows](pkg/prompt/native_store_lock_windows.go) 与 [Unix](pkg/prompt/native_store_lock_unix.go)。
- 按宿主查 [Cursor](pkg/prompt/cursor_hook.go)、[Antigravity IDE](pkg/prompt/antigravity_hook.go)、[Claude Code](pkg/prompt/claude_hook.go)、[Codex](pkg/prompt/codex_hook.go)、[Windsurf](pkg/prompt/windsurf_hook.go)。对照 [多宿主用例](pkg/prompt/multi_host_test.go) 和 [旧会话及重投回归](pkg/prompt/review_regression_test.go)。

### 窗口视图 (`pkg/workspace/`)

[workspace.go](pkg/workspace/workspace.go) 从工具档案推导过滤项，生成、核验及恢复 `.code-workspace`。操作对象仅限托管视图。参见 [窗口行为](pkg/workspace/workspace_test.go) 与 [父路径检查](pkg/workspace/review_test.go)。

### Git 仓库与本地门禁 (`pkg/git/`)

- [repo.go](pkg/git/repo.go) 判断能否自动建库并解析物理路径。[exclude.go](pkg/git/exclude.go) 定位 Git 公共目录并更新 `info/exclude`，[exclude_status.go](pkg/git/exclude_status.go) 分别检查本地规则、跟踪和忽略状态。
- [hook.go](pkg/git/hook.go) 包含双 Hook 模板、元数据、旧脚本代理、安装、卸载和状态判断。排查门禁失效请同时检查 Git 实际配置和 [生命周期测试](pkg/git/hook_review_test.go)。
- [diff.go](pkg/git/diff.go) 采集分支、提交、路径和差异。区间比较、暂存双树、无首提交和非 Git 目录的处理见 [Diff 测试](pkg/git/diff_test.go)。

### 静态合规审计 (`pkg/guard/`)

[preflight.go](pkg/guard/preflight.go) 负责 Phase 0。工作区执行全量审计，暂存模式通过 `RunStagedChangesAuditWithSnapshot` 检查固定树及变更路径。这里还处理忽略缓存、双地图检查、读取失败和敏感文本遮盖。可从 [覆盖检查](pkg/guard/coverage_test.go) 与 [审计用例](pkg/guard/preflight_test.go) 入手。

### 验证结果模型 (`pkg/verification/`)

[status.go](pkg/verification/status.go) 用 `TestStatus` 表达动态检查结果，用 `Accepted` 决定当前策略是否接受，再用 `OverallStatus` 汇总报告。修改结果分类时需同时核对命令、报告、接力及 [状态测试](pkg/verification/status_test.go)。

### HTML 审查报告 (`pkg/reporter/`)

[report.go](pkg/reporter/report.go) 选择技术契约和 Diff 来源，汇总审计、测试与任务信息，脱敏后套用 [HTML 模板](internal/templates/review.html.tpl)。[browser.go](pkg/reporter/browser.go) 负责打开报告。快照缺失、改名与可分享模式见 [证据测试](pkg/reporter/evidence_test.go)。

### 跨角色接力 (`pkg/relay/`)

- [manifest.go](pkg/relay/manifest.go) 读写 `TASK.md` 的元数据和正文。[relay.go](pkg/relay/relay.go) 校验状态与角色，计算快照，复核报告，协调看板、角色卡、租约和报告落盘。
- [lock.go](pkg/relay/lock.go) 管理租约和过渡锁。系统级互斥见 [Windows](pkg/relay/lock_os_windows.go) 与 [Unix](pkg/relay/lock_os_unix.go)。
- 遇到交接异常先看 [证据复用](pkg/relay/evidence_test.go)、[并发锁](pkg/relay/lock_test.go) 和 [交接回归](pkg/relay/fixes_test.go)。

### 路径与工程骨架 (`pkg/harness/`)

[scaffold.go](pkg/harness/scaffold.go) 补齐缺少的项目文件。[fs.go](pkg/harness/fs.go) 实现原子替换、复制与链接。`LinkOrCopy` 在 Windows 直接复制，在其他平台先尝试符号链接，失败时再复制。[path.go](pkg/harness/path.go) 检查项目边界和旧版地图，平台差异见 [Windows](pkg/harness/path_windows.go) 和 [其他平台](pkg/harness/path_other.go)。相关用例见 [路径安全测试](pkg/harness/safety_test.go)。

### 编译进程序的资源 (`internal/templates/`)

[embed.go](internal/templates/embed.go) 嵌入 [内置规约](internal/templates/SKILL.md)、[模块地图骨架](internal/templates/agents.tpl)、[技术契约骨架](internal/templates/context.tpl)、[任务看板](internal/templates/task.tpl)、[记忆卡片](internal/templates/memory.tpl)、[忽略清单](internal/templates/ignore.tpl) 和 [审查报告](internal/templates/review.html.tpl)。

修改这些资源会影响新构建的程序，需要完整验证。编辑本项目的 `MAP.md` 与 `contexts/context.md` 不会同步改变上述模板。

### 自检、归档与升级 (`scripts/`)

- [verify.cmd](verify.cmd) 和 [verify.sh](verify.sh) 是仓库根目录的动态自检入口，检查核心文件后运行 Go 测试与主程序编译。[.gitattributes](.gitattributes) 固定各类脚本、Go 源码和嵌入模板的换行。
- 重新构建当前版本用 [archive.ps1](scripts/archive.ps1)、[archive.cmd](scripts/archive.cmd) 或 [archive.sh](scripts/archive.sh)。正式工具链取自 [.go-version](.go-version)，构建后核对 `BUILD-INFO` 和 `SHA256SUMS`。
- 改变版本用 [bump.ps1](scripts/bump.ps1)、[bump.cmd](scripts/bump.cmd) 或 [bump.sh](scripts/bump.sh)。先读 [构建与发布](contexts/context.md#构建与发布)，再核对 [归档回归](scripts/archive_test.go) 和 [脚本边界](scripts/review_test.go)。

### 远端工作流 (`.github/workflows/`)

[GitHub Actions](.github/workflows/agate.yml) 在 PR 和推送 `main` 时验证最低兼容版本和正式构建版本。[GitLab CI](.gitlab-ci.yml) 使用相同的双版本矩阵。两套配置分别保留各版本的审查报告。[release.yml](.github/workflows/release.yml) 在推送 `v*` 标签时使用正式工具链运行测试与 GoReleaser。发布矩阵、压缩格式和校验清单由 [.goreleaser.yaml](.goreleaser.yaml) 定义。

## 四、文档与维护约定

### 当前行为与技术契约 (`contexts/`)

[contexts/context.md](contexts/context.md) 记录运行条件、配置覆盖、协议、状态与故障定位。`agate prompt` 按本页带目录路径的三级标题提取模块内容，新模块应有独立三级标题。双地图的维护规则见 [地图与上下文](contexts/context.md#地图与上下文)。

### 设计演进与版本记录 (`docs/`)

| 阅读目的 | 参考资料 |
| --- | --- |
| 入门及操作 | [文档索引](docs/INDEX.md) · [安装](docs/INSTALL.md) · [命令](docs/CLI.md) · [配置](docs/CONFIGURATION.md) |
| 核对架构与协议 | [设计说明](docs/DESIGN.md) · [协议规范](docs/SPEC.md) |
| 判断工具支持与恢复路径 | [兼容性与验收清单](docs/COMPATIBILITY.md) · [故障排查](docs/TROUBLESHOOTING.md) |
| 追溯决策与版本证据 | [变更记录](docs/CHANGELOG.md) · [历史方案与会话复盘](docs/INDEX.md#历史方案与会话复盘) · [审查与验收记录](docs/INDEX.md#审查与验收记录) |

历史材料仅反映当时的环境与实现。核对现行能力时，分别查阅技术契约、对应源码和实际运行结果。
