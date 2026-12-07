# Agate (Agent Gate)

> 一个专门给 AI 编程助手立规矩、防污染的轻量级命令行工程护栏与安全闸门。

[![Go Version](https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go)](https://golang.org)
[![Latest Release](https://img.shields.io/github/v/release/Simon-yyy/Agate?color=blue&logo=github)](https://github.com/Simon-yyy/Agate/releases)
[![CI Release](https://github.com/Simon-yyy/Agate/actions/workflows/release.yml/badge.svg)](https://github.com/Simon-yyy/Agate/actions/workflows/release.yml)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)](#-跨平台兼容设计)

---

## 📖 为什么需要 Agate？

在日常使用 Cursor、Antigravity (Gemini)、Claude Code 或 Windsurf 等 AI 辅助编程时，开发者常陷入以下三大工程困境：

1. **规约生态分裂与漂移**：每个 AI 工具各自维护私有配置文件（如 `AGENTS.md`、`.cursorrules`、`.gemini/GEMINI.md`、`CLAUDE.md`、`.windsurfrules`）。团队换工具或多人协作时必须重复教导，配置分散且容易各处漂移。
2. **私有状态污染团队 Git**：AI 生成的思考缓存、临时任务清单（`TASK.md`）、记忆文件以及编辑器私有配置，极易被 `git add .` 误提交入库，弄脏公共提交树；直接改团队 `.gitignore` 又会产生强侵入性。
3. **盲目动手与无效死循环**：需求未经对齐，AI 就直接大面积覆写业务代码；修改报错后又盲目乱试、陷入死循环试错，甚至将无法通过编译或缺少测试的半成品直接交付给开发者。

**`agate`（Agent Gate / 玛瑙）** 应运而生。它是一个**零外部运行时依赖的单文件 Go 原生程序**，充当团队协作中的安全工程护栏：
- **单一事实源分发**：一套核心规范自动映射至各大 Agent 工具；
- **隐形隔离治理**：基于 Git 本地机制原生屏蔽 AI 私有资产，对团队公共仓库零污染、无感知；
- **三层严密门禁**：动代码前强制出方案对齐，修改后必须跑通自检并产出物证，连续两次未通过强制熔断；
- **双地图架构认知**：为 AI 提供高信噪比的全局空间认知（`MAP.md` + `contexts/context.md`），杜绝全仓盲扫引发上下文爆仓。

---

## ⚡ 核心能力矩阵

| 命令 / 模块 | 核心功能 | 解决痛点 | 运作机制 |
| :--- | :--- | :--- | :--- |
| **`agate init`** | 一键工程护栏挂载 | 消除配置分裂，规范项目基线 | 先生成只读规则分发计划（支持 `--dry-run` 预览、`--allow-tracked` 跟踪保护与 `--native-hooks=auto\|off\|require` 原生装配），按受管区块合并规约至各 Agent，初始化双地图骨架（`MAP.md` + `contexts/context.md`）。目录还不是 Git 仓库时先穿透符号链接/目录联接校验受保护路径再执行 `git init`，最后挂本地 Git 双重门禁。家目录、文件系统根目录和 `--no-git` 不建仓库。 |
| **`agate profile`** | 开放式工具档案扩展 | 免改源码兼容任意新兴 AI 编程工具 | 提供 `list` 与 `add <name>`，支持声明 `markdown`、`frontmatter-md`（`.mdc`）与 `pointer` 三大渲染范式及 `env_keys` / `term_programs` 环境指纹，支持个人全局、团队项目与本机私有三层落盘。 |
| **`agate detect`** | 多源环境与身份指纹诊断 | 消除远程开发与多工具并存下的身份误判 | 解耦宿主编辑器（Editor）与执行 Agent（Runner），综合环境变量、远程白名单路径（`/.cursor-server/`）、跨平台受限祖先进程链（Windows 8 层 ToolHelp 进程快照/Linux 4 层 `/proc`，精确匹配已确认的本地编辑器如 `Cursor.exe`、`Code.exe`）与 `AGATE_SESSION_CONTEXT` 安全信封输出三态诊断（支持 `--explain` 与 `--json`）。 |
| **`agate prompt`** | 提示词物理锚定与双轨编译器 | 解决口语化指令目标失准与过度扩写 | 自动融合 Git 活跃现场、`MAP.md` 架构切片、`TASK.md` 断点与 `MEMORY.md` 准入卡片，区分三级锚定置信度（`explicit`/`inferred_dirty`/`unresolved`），支持 `-s` 显式目标纠偏、`--no-dirty` 隔离脏文件、`--host`/`--event` 宿主原生 Hook 接入（含 Antigravity `replace_file_content`/`multi_replace_file_content` 门禁）及 `--set-diagnosis` 受校验更新 `v2` 快照诊断状态。 |
| **`agate workspace`** | 多工具独立窗口视图 | 消除同仓多工具规则并存干扰与串味 | 提供 `plan/apply/restore/open`（支持 `-t` 逗号分隔多目标），在 `.ai-memory/workspaces/<target>.code-workspace` 生成带托管归属指纹（`agateManaged`/`agateTarget`/`agateDigest`）的窗口级规则过滤视图，防误覆盖用户文件且零侵入团队 `.vscode/settings.json`。 |
| **`agate isolate`** | Git 私有隔离治理 | 杜绝 AI 私有状态污染团队仓库 | 基于原生 `.git/info/exclude` 隐形屏蔽 18 项 AI 缓存、草稿与私有配置（包含 `.agate/config.local.toml`、`.env*` 与 `*.agate.bak`），不修改公共 `.gitignore`，团队零感知。 |
| **`agate verify`** | 闭环自检物证交付 | 杜绝伪交付与无效死循环试错 | **阶段 0** 静态扫描（拦截密钥、大文件、未完工占位符等 7 大红线，支持 `--staged` 固定索引快照审查与 `--commit <ref>` 指定提交快照验证）+ **阶段 1** 优先调度自检脚本或测试套件，输出绿色 `[PASS]` 物证，连续失败触发**两振硬熔断**。 |
| **`agate task`** | 跨 Agent / 多角色任务接力 | 跨工具任务脱节、多会话串味与冲突 | 提供 `status/claim/handover/resume/done` 全流程状态机驱动，支持 `--role dev\|test\|ops` 多角色协同、只读预检前置、独立会话角色卡、多会话租约互斥锁、代码快照一致性核验、`ops` 物证元数据签名校验与接力四要素结构化传承。 |
| **`agate export / view`** | HTML 审查物证报告 | 异步代码复盘与人类直观核验 | 将任务看板、Git Diff 对比、已脱敏安全审计与四态测试物证（支持 `Shareable` 脱敏模式）一键编译为零网络外链依赖的自包含单文件 HTML 凭单，支持系统默认浏览器安全秒级预览。 |
| **`agate scan`** | 智能拓扑嗅探推导 | 自动化补齐项目架构全景 | 智能分析工程构建文件（Maven / npm / Go / Python 等）与核心端口拓扑，支持 `--write` 确定性正斜杠路径排序稳定回填双地图。 |
| **`agate hook`** | Git 与原生双重物理门禁 | 拦截未验证代码与越权外溢 | 挂载本地 `pre-commit`（暂存区定向自检）与 `pre-push`（白名单授权防偷跑并绑定待推送提交快照，链式保留既有第三方 Hook），支持 `status` 看板与 `native status/rollback`。 |
| **`agate ci`** | 远程 CI/CD 自动化门禁 | 杜绝不合格半成品与风险入库 | `agate ci verify [--base <ref>] [--head <ref>]` 固定启用严格模式与可分享脱敏 HTML 审查物证报告生成，原生适配 GitHub Actions 与 GitLab CI 流水线。 |
| **策略配置** | 项目级声明式规则底座 | 消除配置离散与团队规则漂移 | 识别根目录 `.agate/config.toml`，支持团队统一固化 Agent 规约目标、声明式自定义工具档案、严格测试开关与 Hook 安装策略，支持命令行动态覆盖。 |

---

## 🚀 快速安装

### 方式 1：下载官方预编译二进制（推荐）

前往 [GitHub Releases](https://github.com/Simon-yyy/Agate/releases) 下载最新发行版免安装包，解压后将单文件放入系统 `PATH` 路径即可：

| 平台与架构 | 安装包文件名示例 | 推荐安装路径 |
| :--- | :--- | :--- |
| **Linux (x86_64)** | `agate_<version>_linux_amd64.tar.gz` | `/usr/local/bin/agate` |
| **macOS (Intel)** | `agate_<version>_darwin_amd64.tar.gz` | `/usr/local/bin/agate` |
| **macOS (Apple Silicon)** | `agate_<version>_darwin_arm64.tar.gz` | `/usr/local/bin/agate` |
| **Windows (x64)** | `agate_<version>_windows_amd64.zip` | `%USERPROFILE%\bin\agate.exe` 或任意系统 PATH 目录 |

**Linux / macOS 快速部署示例：**
```bash
# 解压并移至系统命令目录 (以 linux_amd64 为例)
sudo tar -zxvf agate_*_linux_amd64.tar.gz -C /usr/local/bin/
sudo chmod +x /usr/local/bin/agate

# 验证安装
agate --version
```

### 方式 2：通过 Go 命令一键安装

若本地已安装 Go 1.21+ 环境，可直接通过 `go install` 安装最新版本：

```bash
go install github.com/Simon-yyy/Agate@latest
```

> **提示**：请确保 Go 的二进制安装目录（`$GOPATH/bin` 或 `$HOME/go/bin`）已加入系统的环境变量 `PATH` 中。

### 方式 3：源码本地构建（离线零依赖）

若需在离线或受限环境进行构建，可直接拉取源码静态编译：

```bash
git clone https://github.com/Simon-yyy/Agate.git
cd Agate
go build -mod=vendor -o agate main.go
```

---

## 💡 使用指南

### 1. 为新工程挂载护栏

在任意代码工程根目录下执行初始化：

```bash
# 智能探测已有开发环境并挂载对应护栏
agate init

# 或按需为特定 Agent 定向挂载（支持组合与预览）：
agate init -t cursor                  # 仅更新 .cursorrules 受管区块
agate init -t codex                   # 写入 Codex 原生 AGENTS.md 受管区块
agate init -t antigravity             # 针对 Antigravity (.gemini/GEMINI.md)
agate init -t claude                  # 仅针对 Claude Code (CLAUDE.md)
agate init -t windsurf                # 仅针对 Windsurf (.windsurfrules)
agate init -t all                     # 全量挂载所有已注册与项目声明的 Agent 工具
agate init -t cursor --dry-run        # 只读预览分发计划、入口盘点与重叠读取诊断（零文件写入）
agate init -t cursor --no-git               # 不建 Git 仓库；目录已是仓库时仍写入排除和门禁
agate init -t codex --allow-tracked         # 显式允许受管合并已受 Git 跟踪的规则文件
agate init -t cursor --native-hooks=require # 强制装配宿主原生 Hook，遇跳过或阻塞即报错

# 未指定 -t 时，按 [项目 agent.targets 配置 > 当前 Agent 环境指纹 > 已有规则入口] 顺序选择；空白未知环境会提示显式指定 -t

# 可选：项目级配置请保存为 .agate/config.toml，示例见下文
```

执行初始化后，项目即刻具备完整的防护体系：
```text
[agate] 正在为工程 [my-project] 挂载防护体系...
  [+] 已生成 .ignore (索引防爆仓)
  [+] 已向 .git/info/exclude 注入 18 项隔离清单 (私有配置完全隐形)
  [+] 已挂载 cursor 规约 -> .cursorrules
  [+] 已生成 MAP.md 架构地图骨架
  [+] 已生成 contexts/context.md (技术契约骨架)
  [+] 已挂载私有 pre-commit 门禁 -> agate verify --staged
  [+] 已挂载私有 pre-push 门禁 (物理防偷跑)
=== [完成] 工程护栏全量挂载完毕 ===
```

### 1.1 开放式工具扩展体系（Trae / Cline / Roo Code / GitHub Copilot / Continue / Aider 等）

编程工具生态日新月异、无法静态穷举。Agate 提供**开放式工具档案（Open Profile Registry）+ 三大规则范式（Format Archetypes）**，无需修改 Agate 源码即可原生接入任何新兴 AI 编程工具：

```bash
# 查看所有内置工具档案与已注册的自定义工具档案
agate profile list

# 范式 1 (frontmatter-md)：注册支持 .mdc + YAML Frontmatter 的工具（如 Trae），并绑定环境变量自动嗅探
agate profile add trae --path .trae/rules/agate.mdc --format frontmatter-md --env TRAE_AGENT,TRAE_IDE --term-program trae --global

# 范式 2 (pointer)：注册轻量寻路指针模式（如 Cline / GitHub Copilot），仅写入短小 3-Hop 引导块，省去大段重复规约
agate profile add cline --path .clinerules --format pointer --reads AGENTS.md --local

# 范式 3 (markdown)：注册标准受管区块 Markdown 规则（默认写入项目共享 .agate/config.toml）
agate profile add continue --path .continue/rules/agate.md --format markdown
```

- **自动环境嗅探与多源身份诊断（`agate detect`）**：解耦宿主编辑器（Editor）与执行者（Runner），支持识别内置/自定义环境变量、远程服务端路径（`/.cursor-server/`）、Windows 原生进程快照（8 层深度、Unicode 路径与防环/PID 复用校验，精确匹配 `Cursor.exe`、`Code.exe`、`Code - Insiders.exe`）与 `AGATE_SESSION_CONTEXT` 安全信封：
  ```bash
  agate detect                          # 诊断当前宿主编辑器、执行 Agent 与首选装配目标
  agate detect --explain                # 展示脱敏后的详细证据链与冲突告警（不泄露完整安装路径）
  agate detect --json                   # 输出机器可读的结构化 JSON 诊断结果
  ```
- **提示词物理锚定与双轨编译（`agate prompt`）**：将口语化指令与本地四源物理现场动态锚定，支持清晰指令收敛模式、局部纠偏重编、宿主原生 Hook 适配与诊断连续性校验：
  ```bash
  agate prompt "帮我改下锁超时逻辑"                           # 自动采集 Git 现场、MAP.md 切片、TASK.md 与 MEMORY.md 生成执行信封
  agate prompt "改下锁超时逻辑" -s pkg/relay/lock.go --no-dirty # 显式锁定真实目标并排除工作区无关脏文件干扰
  agate prompt "重构 cmd/root.go" --json                     # 输出结构化 JSON 锚定结果与置信度等级

  # Cursor 原生 Hooks。文件编辑仍走上下文已读、诊断、单独「执行」、轮次和文件范围。
  # 只门禁结构化文件编辑。其余工具在会话有效后直接放行，不看命令文本、不看诊断。
  # 没有会话标识时，Read、Shell、MCP 和文件编辑都拒绝，理由为「缺少会话标识，拒绝工具调用」。统一流程与旧的 preToolUse 都是这条规则。
  agate prompt --hook --host cursor --event beforeSubmitPrompt < event.json
  agate prompt --hook --host cursor --event preToolUse < event.json
  agate prompt --hook --host cursor --event postToolUse < event.json

  # Antigravity IDE 2.8.0 已实机通过。replace_file_content/multi_replace_file_content 均纳入结构化编辑门禁；
  # PostInvocation 无 response 时结合轮次下界回读 transcriptPath；确认轮无 TurnID 时绑定 ActiveTurnID。
  # 契约见 contexts/context.md 的「Antigravity IDE 原生 Hook」。版本目录仍为空，init --native-hooks=auto 尚不会按已验收版本自动挂载。
  agate prompt --hook --host antigravity --event PreInvocation < event.json
  agate prompt --hook --host antigravity --event PostInvocation < event.json
  agate prompt --hook --host antigravity --event PreToolUse < event.json

  # 受校验的诊断状态更新（同步更新 v2 会话快照，与 preToolUse 门禁联动拦截未诊断盲目出方案与写入）
  agate prompt --set-diagnosis confirmed --request-id <id> --evidence "现象...原因...依据..."
  ```
- **多工具独立窗口视图（`agate workspace`）**：当同一仓库并存多个工具规则时，可生成带托管归属指纹（`agateManaged`/`agateTarget`/`agateDigest`）的窗口级 `.code-workspace` 过滤视图（防误覆盖或误删用户自建/手改文件），每个 IDE 窗口仅展示自身规则与共享地图，零侵入团队 `.vscode/settings.json`：
  ```bash
  agate workspace plan                  # 只读预览各工具窗口将隐藏的其他规则文件
  agate workspace apply -t cursor,windsurf # 支持 -t 逗号分隔多目标生成 .ai-memory/workspaces/<target>.code-workspace
  agate workspace open cursor           # 直接启动 Cursor 打开专属隔离视图窗口
  agate workspace restore               # 清理私有工作区视图配置（支持 -t 定向清理）
  ```
- **物理安全底座兜底**：无论使用任何软件，`.git/info/exclude` 隐形隔离、`pre-commit`（`agate verify --staged`）与 `pre-push` 物理防偷跑均 100% 自动生效。

### 2. 冷启动快速注入架构认知

挂载完成后，可在与 AI 的首轮对话中发送以下提示词，指导 AI 自动完善架构地图：
> *“阅读 MAP.md 与 contexts/context.md 骨架，结合当前代码目录，简要补齐各模块核心职责与关键入口。”*

### 2.1 三层策略配置（全局 ~/.agate/config.toml + 团队 .agate/config.toml + 本机 .agate/config.local.toml）

Agate 支持**个人全局、团队共享与本机私有**三层配置自动合并，且对安全红线实行**单调收紧（Monotonic Tightening，本机私有配置仅可收紧、不可放宽团队安全门禁）**：

```text
~/.agate/config.toml           <--- 个人全局工具档案库（一次注册自定义工具，本机所有项目通用）
my-project/
├── .agate/
│   ├── config.toml            <--- 团队级共享策略配置（建议提交进 Git 团队共享）
│   └── config.local.toml      <--- 本机私有覆写配置（自动加入 .git/info/exclude 隐形隔离）
├── MAP.md
├── contexts/
│   └── context.md
└── ...
```

#### 配置内容范例：
```toml
# 1. 锁定该项目默认分发的 Agent 规约
[agent]
# 团队成员拉取代码后直接执行 `agate init`，无需追加 -t 参数，自动对齐这组工具
targets = ["codex", "cursor"]

# 2. 审计严格度与红线策略
[guard]
strict = true              # 是否启用严格验证模式
large_file_mb = 20         # 拦截超过 20MB 的未忽略大文件
todo = "warning"           # 未完工 TODO 占位符策略（warning / error / off）
absolute_path = "error"    # 发现硬编码绝对路径策略（error / warning / off）

# 3. 门禁安装策略
[hooks]
install = true             # 执行 init 时默认自动安装 Git pre-commit 与 pre-push 门禁

# 4. 可选：声明开放式工具入口档案（支持 markdown / frontmatter-md / pointer）
[agent.profiles.example-tool]
path = ".example-tool/rules/agate.mdc"
format = "frontmatter-md"
confirmed = true
source = "工具手册与本地路径核对记录"
version = "本机实际版本"
reads = ["AGENTS.md"]
env_keys = ["EXAMPLE_AGENT"]
term_programs = ["example-ide"]
```

#### 核心价值与优先级：
- **团队零心智对齐**：将 `.agate/config.toml` 提交至 Git 仓库，团队新成员克隆代码后只需直接执行 `agate init`，即可自动分发所有预定规约并挂载门禁；
- **配置覆盖优先级**：
  $$\text{命令行参数（如 -t claude）} > \mathbf{.agate/config.toml}\text{（项目默认装配集合）} > \text{当前 Agent 环境指纹} > \text{项目已有规则入口}$$
  配置文件不存在时，Agate 保持默认行为；空白未知环境不盲目猜测工具；若存在未知字段、非法路径或语法错误会立即拦截报错，避免策略静默失效。

### 3. 闭环自检与交付验证

在 AI 修改代码完毕或提交前，执行自检：

```bash
# 基础模式：触发两阶段自检（静态安全审计 + 业务单测/自检脚本调度）
agate verify

# 进阶参数：
agate verify --staged               # 仅定向审查 Git 暂存区冻结树快照（冻结 HEAD^{tree}/空树与暂存树 OID 保证同源；空暂存区快速返回）
agate verify --commit <ref>         # 对指定 Git 提交解析并绑定不可变 40 位 SHA 检出隔离快照执行审计与测试
agate verify --static-only          # 仅执行 Phase 0 静态安全与代码洁癖审计，跳过动态测试与构建（不解除两振熔断）
agate verify --strict               # 严格模式：未检测到自检脚本或测试套件时强制阻断交付
agate verify --skip-guard           # 应急逃生模式：跳过 Phase 0 安全扫描，仅运行测试脚本
agate verify --resume-after-break   # 人工确认排查修复后，解除两振硬熔断并重新执行完整静态+动态验证
```
自检通过将输出 `[PASS]` 结果；如连续两次失败，AI 必须停手熔断交还主控权。
非严格、非熔断恢复状态下，若本次工作区、`--staged` 或 `--commit` 变更集 100% 为普通项目文档（按通用文档后缀匹配并自动排除内嵌模板 `internal/templates/`、测试夹具与 CI/配置目录），`agate verify` 将在完成 Phase 0 静态合规审计后自动跳过耗时的全仓单测与构建（且不清除已有熔断计数、报告标 `PARTIAL`）。
在人工确认已修复后，使用 `agate verify --resume-after-break` 重新验证（唯有当次完整执行静态审计与动态测试并真正通过后，熔断计数才会清零；空暂存或跳过任一检查直接 `[FAIL]` 并保留熔断计数）。

#### CI 与远程合并门禁

仓库提供 `.github/workflows/agate.yml`，会在 Pull Request 和 `main` 分支推送时注入 `GITHUB_PR_BASE_SHA` / `GITHUB_PR_HEAD_SHA` 并执行 `agate ci verify`，同时上传可分享脱敏模式的 HTML 审查报告 Artifact；GitLab 项目可直接使用根目录的 `.gitlab-ci.yml`。请在 GitHub 仓库设置中将 `agate / Verify` 配置为 Required status check，才能把它作为远程合并门禁。

本地 Hook 用于即时反馈，CI 用于远程最终裁决；即使本地绕过 Hook，未通过 CI 的 Pull Request 仍不能合并。

CI 环境也可以直接运行（优先采用显式范围与不可变 PR 事件基线 SHA，目标提交存在时始终通过 `--commit <head>` 隔离校验，若显式参数或 CI 环境变量指定了不可解析提交则报错阻断，严禁回退校验当前工作树）：

```bash
agate ci verify [--base <ref>] [--head <ref>]
```

#### Jev 可选语义决策辅助（规划中）

Agate 的安全扫描、测试、Git Hook 与 CI 仍是本地确定性门禁。若当前 Agent 已安装 [Jev Skills](https://github.com/wuyoscar/jev-skill)，未来可将其作为**可选建议层**，处理不适合硬编码的语义判断，例如：验证失败后的恢复路径、任务交接是否信息充分、多个 Agent 的接手建议，以及审查报告的风险排序。

Jev 结果不具备授权效力，不能放行安全扫描、跳过测试、提交/推送代码或批准合并；`needs_review` 必须转为人工确认。API 模式仅在用户明确同意且本机已配置密钥后使用，并且只允许发送脱敏后的最小必要上下文；未配置 API 时可使用明确标注的 Agent 模拟模式。当前版本不会自动调用 Jev，也不会上传源码或修改现有门禁行为。

### 4. 架构资产智能同步回填

当工程技术栈或依赖发生演进时，利用静态嗅探器自动丰富双地图：

```bash
# 扫描当前工程技术栈与开放端口
agate scan

# 自动将扫描结果确定性排序同步回填至 MAP.md 与 contexts/context.md（零 git diff 噪点）
agate scan --write
```

### 5. Git 门禁生命周期与状态看板

```bash
# 查看当前仓库 Git 门禁与各宿主原生 Hook 状态看板
agate hook status
agate hook native status

# 手动重新挂载或卸载本地 Git 门禁（pre-push 按目标远端 refs/remotes/<remote>/* 枚举提交且 rev-list 失败即阻断；链式保留既有第三方钩子，卸载先校验目标归属不覆盖用户后续新自定义钩子、待备份恢复成功后再调整 core.hooksPath）
agate hook install
agate hook uninstall

# 精准回退指定宿主的 Agate 原生 Hook 条目（保留用户自定义 Hook 条目）
agate hook native rollback --host cursor
```

### 6. 自包含单文件 HTML 审查与复盘报告

针对人类审查、代码评审（Code Review）与合规归档场景，Agate 支持将任务看板、代码变更 Diff、已脱敏安全审计与测试物证一键编译为零网络依赖的单文件 HTML（Self-contained HTML Transcript）：

```bash
# 一键编译并导出 HTML 审查报告（默认写入 .ai-memory/reviews/，受隐形隔离保护）
agate export

# 进阶参数：
agate export --open          # 导出成功后自动在系统默认浏览器中秒级弹出
agate export --staged        # 仅针对 Git 暂存区改动生成审查报告
agate export -o review.html  # 指定自定义导出路径

# 快捷预览最近一次生成的审查报告（若无则现场生成并打开）
agate view

# 在闭环自检时联动生成审查报告（综合状态严格三分：Git Diff 采集失败判 FAIL，非 Git 缺失 Diff 或存在跳过检查判 PARTIAL，均严禁显示 PASS）
agate verify --report
```

### 7. 跨 Agent 任务接力与记忆治理 (Agate Relay)

针对多 Agent 协作或在不同开发工具（如 Codex、Cursor、Antigravity、Claude Code、Windsurf）之间频繁切换的场景，Agate 提供跨工具的任务接力中枢与认知防线：

```bash
# 查看当前任务看板、执行状态、持锁人、交付物证与最近流转历史
agate task status

# 认领当前任务并抢占租约互斥锁（支持 --agent 自定义与 --role dev|test|ops 角色声明，自动生成 .ai-memory/sessions/active-role.md 会话角色卡；处于 HANDOVER_READY/BLOCKED 时非 --force 同样校验 next_agent/next_role，锁持有非空 session_id 时拒绝空会话调用方）
agate task claim --role dev

# 阶段完工并交接：先只读预检锁/角色/状态再自检、ComputeWorkspaceDigest 通过 git --no-optional-locks ls-files --stage -z 绑定工作区（含 vendor/、node_modules/ 与防环路符号链接真实目标），先写 .pending-review-* 并待写看板与释锁完成后再原子发布正式 HTML 物证（仅动态测试实际通过才清零熔断计数）
agate task handover --to cursor --role dev --next-role test --note "阶段1鉴权核心已完成，单测绿灯"

# 切换至新工具或新角色窗口后唤醒接棒：校验指定接棒人、角色身份与代码快照一致性，一键继承在途断点与接力四要素
agate task resume --role test

# 全量任务完工交付：先预检后执行最终全量自检门禁（ops 角色跳过复验时强制核验前序 HTML SHA-256 与 <meta name="agate-evidence"> 元数据签名）、事务核验基线、释放互斥锁后再原子发布正式 HTML，并按 verify_mode（reverified/reused/static_only/skipped）区分终态提示（跳验或纯静态绝不宣称可上线/合并）
agate task done --role ops --note "全量需求已交付，集成测试通过"
```

#### 长期记忆防线（Memory Governance）
- **L0 任务临时避坑**：单次排查中遇到的偶发报错、临时网络状态锁死在 `TASK.md` 的“暗坑警示”中，随任务生命周期自然消亡，**绝不全局泛化**；
- **L1 长期工程记忆**：`MEMORY.md` 默认对 Agent **严格只读**，严禁擅自修改；重大底层暗坑遵循“Agent 提议、人类拍板”的准入制，唯有用户显式下发指令（如“写入记忆”）方可单次追加。

---

## 🛡️ 三层防护机制与协作公理

```mermaid
graph TD
    A[用户在对话框下达需求] --> B[第一层：交互门禁 Two-Phase Gate]
    B -->|只读诊断 & 方案推导| C[输出 Plan & 等待用户确认回复'执行']
    C -->|用户授权执行| D[动手改动代码]
    D --> E[第二层：技术自检 agate verify]
    E -->|自检失败连续2次| F[两振硬熔断：交还主控权]
    E -->|自检通过| G[输出绿色 PASS 退出码与交付物证]
    G --> H[第三层：版本底座 Git 双重门禁]
    H -->|git commit| I[pre-commit 钩子强制执行 agate verify]
    H -->|git push| J[pre-push 钩子拦截外溢与偷跑行为]
    H -->|本地隔离| K[.git/info/exclude 隐形隔离私有状态]
```

### 1. 交互硬门禁与双轨语义解码（先出方案，确认/纠偏后再动代码）
- **模糊指令深度扩写 vs 清晰指令收敛直通**：遇未指明路径的口语化需求，先调用 `agate prompt` 锚定四源物理现场并补齐隐式工程项；遇已指明目标文件与改动逻辑的清晰指令，免调命令并遵循最小影响原则收敛展开（防过度设计）；
- **确认与局部纠偏双通道闭环**：首轮输出 `【指令语义解码与隐式需求展开】` 与精简方案后，用户既可回复“执行”放行落盘，也可直接指出解码偏差触发重新锚定对齐，严禁 AI 带病抢跑改代码。

### 2. 自检物证与两振熔断（凭绿灯交付，拒死循环）
- 修改代码后必须运行 `agate verify`（优先调度项目内置 `verify.sh` 或 `verify.cmd`）；
- 必须拿到 `[PASS]` 退出码方可交付；
- **物理两振硬熔断 (Two-Strike Circuit Breaker)**：系统在 `.ai-memory/.verify_streak` 中原子记录连续失败次数。若同一问题连续 2 次自检未通过，命令行将直接输出高亮醒目的红色熔断警示框，强制阻止 AI 继续盲目猜测与无效重试：
  ```text
  ╔════════════════════════════════════════════════════════════════════════════╗
  ║ 🛑 触发两振熔断警示 (Two-Strike Circuit Breaker: 连续失败第 2 次)          ║
  ║ ────────────────────────────────────────────────────────────────────────── ║
  ║ 根据 AI 协同工程规约：连续 2 次自检未通过，严禁 Agent 继续盲目重试！       ║
  ║ 请立即停止自动化尝试，主动向人类用户发起求助，或重新核对技术方案与契约。   ║
  ╚════════════════════════════════════════════════════════════════════════════╝
  ```

### 3. Git 隐形隔离与外溢物理死锁（私有状态隔离，严守底线）
- **隐形隔离**：AI 私有配置全量注册于本地 `.git/info/exclude`，与团队 `.gitignore` 解耦，互不干扰；
- **显式授权公理 (Explicit Mandate Principle)**：Git 提交推送、Release 发布、环境推流等具外溢效应的动作默认物理死锁，除非用户指令中出现明确指向动词（如“提交代码”、“发布 Release”），严禁 AI 擅作主张私自外溢；
- **双物理卡口守底线**：
  - `pre-commit` 门禁自动对暂存区待提交文件调用 `agate verify --staged`；空暂存区快速返回，有暂存变更时执行完整定向审查与红线拦截；
  - `pre-push` 门禁严格识别终端环境与 Agent 指纹；在非交互式或自动化智能体环境下，唯有用户显式授权且声明 `ALLOW_AUTOMATED_PUSH=1`（或 `true`）时才放行，否则强制阻断偷跑。

---

## 🗺️ 架构认知资产：3-Hop 寻路协议

`agate` 设立标准化的架构双地图体系，约束 AI 按层次由浅入深检索：

1. **第一跳（全局空间感知）**：[MAP.md](MAP.md) —— 模块定位、技术栈速览、核心入口与架构拓扑；
2. **第二跳（契约规则约束）**：[contexts/context.md](contexts/context.md) —— 核心业务规则、环境约定、API 契约与安全红线；
3. **第三跳（精准源码检视）**：直接定位目标业务源码进行定向阅读与编辑。

> **严格禁止**：未查阅双地图直接对全仓执行全量盲目扫盘，避免浪费上下文窗口与产生幻觉。

---

## 🛠️ 项目维护与版本自动化发布

本项目内置面向开发者的全平台一键语义化版本管理与归档构建工具：

### 1. 本地跨平台多架构归档编译
本地无需额外配置交叉编译依赖，即可一键生成全平台免安装二进制产物：
```bash
# Linux / macOS 下执行：
./scripts/archive.sh

# Windows (PowerShell / CMD) 下执行：
.\scripts\archive.cmd
# 或直接调用：powershell -ExecutionPolicy Bypass -File .\scripts\archive.ps1
```
> 产物将自动输出至 `bin/v<version>/` 目录（包含 `windows/agate.exe`、`linux/agate`、`darwin/agate_amd64`、`darwin/agate_arm64`）。当前源码版本是 `0.7.0`，本地归档在 `bin/v0.7.0/`。页首 GitHub Release 徽章指向 GitHub Releases 最新已发布版本。

### 2. 语义化版本升级与云端自动化发布
```bash
# 升级版本号并触发本地归档构建
./scripts/bump.sh patch             # 补丁号自增 (如 0.2.0 -> 0.2.1)
./scripts/bump.sh minor             # 次版本自增 (如 0.2.0 -> 0.3.0)
./scripts/bump.sh 0.3.0             # 指定具体版本号

# 一键自增并推送标签，触发 GitHub Actions 云端 Release 自动化流水线
./scripts/bump.sh patch --release
```

- **Windows 环境**：对应可运行 `.\scripts\bump.ps1 -Type patch`。加上 `-Release` 才会提交、打标签并推送；
- 推送标签后，GitHub Actions 流水线将并发交叉编译各平台免安装包并自动创建 [GitHub Release](https://github.com/Simon-yyy/Agate/releases) 供用户下载。

---

## 💻 跨平台兼容设计

- **纯静态单二进制**：Go 标准库原生编写，无 Node.js、Python、Shell 等多余运行时羁绊；
- **软链接优雅回退**：在 Windows 非开发者模式下（无创建软链接权限时），自动降级为物理拷贝，抹平系统权限差异；
- **跨平台换行符安全**：原生规避 `CRLF/LF` 差异，防止在 Linux/macOS 执行 Shell 钩子时发生 `\r: command not found` 错误。

---

## 📚 详细文档

- 架构设计与推导背景：[系统架构与技术设计白皮书 (docs/DESIGN.md)](docs/DESIGN.md)
- 协议标准与规约正文：[协议与规范标准手册 (docs/SPEC.md)](docs/SPEC.md)

---

## 📄 开源许可证

本项目基于 [MIT 许可证](LICENSE) 发布。
