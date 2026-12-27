# 技术契约与运行边界

**适用版本　Agate v0.8.0**　先在 [项目模块地图](../MAP.md) 定位入口。本页说明命令读取什么、写入什么、依据什么放行。若现场结果与文档不一致，先核对实际二进制、工作树、配置来源和事件记录。

[地图与上下文](#地图与上下文) · [配置](#配置合并) · [初始化](#初始化与规则分发) · [窗口](#扫描与窗口视图) · [原生 Hook](#多宿主统一-native-hook-契约) · [Git](#git-隔离与提交检查) · [验证](#验证与熔断) · [报告](#报告与退出码) · [接力](#任务接力) · [构建](#构建与发布) · [故障定位](#故障定位)

## 读结果时先看这四件事

| 要判断的事 | 可用证据 | 仍需单独确认 |
| --- | --- | --- |
| 规则是否就绪 | `init --dry-run` 的计划、入口文件、受管正文及摘要 | 客户端是否真的读取了该入口 |
| 写入是否获准 | 当前会话、已读上下文、诊断、用户确认和精确文件列表 | 宿主是否发出预写事件，写入结果是否符合方案 |
| 测试是否通过 | 验证对象、静态与动态状态、报告综合结论、跳过原因 | 退出码 `0` 也可能对应 `PARTIAL`。单独导出不会运行测试 |
| 版本是否发布 | 归档来源、目标架构、散列值、安装路径和版本 | 远端标签、工作流和附件各自需要远端证据 |

### 操作权限

- 查询现状优先用 [只读入口](../MAP.md#先检查现场)。`task resume` 会改写任务状态。`verify` 会管理本地验证状态，动态阶段还能执行项目脚本。`--static-only` 表示跳过动态测试与构建，不能据此把它当成纯读取命令。
- 本地实施与验证按当前任务的授权范围执行。提交、打标签、推送、上传附件、发布、部署、数据库变更和破坏性操作须分别获得明确授权。常规方案确认不包含这些动作。
- `MEMORY.md` 默认只读，只有明确授权才追加长期事实。仅在当期接力已启用并获准更新时，才把临时问题写入 `TASK.md`。只读排查直接在回复里说明限制。

## 地图与上下文

### 地图如何被读取

1. `MAP.md` 定位模块，`contexts/context.md` 说明行为，再进入目标源码与直接关联测试。`AGENTS.md` 是本项目的 Codex 规约入口。
2. [提示词编译器](../pkg/prompt/compiler.go) 按三级标题提取模块内容。标题中保留完整路径，例如 `### 验证结果模型 (pkg/verification/)`。切片在下一个二级或三级标题处结束。没有匹配时取开头至 `## 二、` 之前，最多 21 行。
3. [静态审计](../pkg/guard/preflight.go) 对已接入项目检查两份地图是否非空。仅当 `MAP.md` 缺失且 [旧版地图判定](../pkg/harness/path.go) 成立时，才回退到 `AGENTS.md`。空白 `MAP.md` 不触发回退。没有双地图、旧地图或 Codex 受管标记的普通仓库可跳过此项。
4. 暂存树与历史提交从自己的快照读取地图。报告也从对应来源读取技术契约，快照缺失时不借用当前工作区的同名文件。

### 如何理解提示词的范围

`agate prompt "核对旧确认的重投处理" -s pkg/prompt/native_binding.go --no-dirty --json` 可以只读检查匹配结果。省去 `--json` 可查看供助手阅读的文本。

| 结果 | 含义与处理 |
| --- | --- |
| `explicit` | 显式范围或指令匹配了真实路径。继续核对调用方、测试和故障证据 |
| `inferred_dirty` | 用 Git 变更推断目标。变更与需求无关时用 `-s` 纠正，或用 `--no-dirty` 禁用该推断 |
| `unresolved` | 现有信息无法确定目标。先按地图定位，仍有歧义再向用户确认 |

`-s` 可重复或用逗号分隔。孤立的 `pkg`、`internal` 不能作为精确范围。`--no-dirty` 只停用变更推断与切片回退，仍采集 Git 快照。Git 路径以 NUL 分隔解析，支持重命名和中文文件名。

除 Git 现场和地图外，编译器读取 `TASK.md` 中非空且未完成的任务状态，并按 `MEMORY.md` 的三级标题和“生效范围”筛选卡片。缺少范围的卡片不自动纳入。全局范围可用 `all`、`*` 或 `global`，局部范围可列出用英文逗号分隔的路径。

局部匹配时会过滤过宽的顶层目标 `pkg`、`cmd`、`internal`、`docs`。要核对某个模块的专用卡片，可指定具体文件，例如 `-s cmd/verify.go`。

## 配置合并

### 配置从哪里来

[配置加载器](../pkg/config/config.go) 按全局、项目、本机顺序处理已启用的层。规约正文和 TOML 配置有独立的查找路径。

| 层 | 路径 | 读取与覆盖规则 |
| --- | --- | --- |
| 默认个人配置 | `~/.agate/config.toml` | `LoadWithGlobal` 供初始化、档案、检测、工作区和接力写操作使用。默认只合入工具目标与档案 |
| 显式全局配置 | 非空 `AGATE_GLOBAL_CONFIG` 指向的文件 | 替代默认全局路径。`Load` 和 `LoadWithGlobal` 都读取，允许门禁、Hook 和自检策略参与合并 |
| 项目配置 | `.agate/config.toml` | 可由团队共享。项目层可以指定验证命令、规则目标和安全策略 |
| 本机配置 | `.agate/config.local.toml` | 私有设置，受字段级限制。Git 跟踪与实际忽略状态须分别检查 |

`verify` 和静态审计使用 `Load`，不会自动加载默认个人文件。`agent.targets` 由后出现的整组值替换，档案按名称合并。配置中同层重复定义、无效策略或同时指定 `verify.command` 与 `verify.commands` 会报错。

| 字段 | 默认或有效值 | 本机层的限制 |
| --- | --- | --- |
| `guard.strict`、`hooks.install` | 分别默认为 `false`、`true` | 不能把已有的 `true` 改成 `false` |
| `guard.todo`、`guard.absolute_path` | 分别默认为 `warning`、`error`。强度依次为 `off`、`warning`、`error` | 只能维持或提高等级，尝试降低时保留原值并告警 |
| `guard.large_file_mb` | 非负整数，未设置或 `0` 时使用 5 MiB | 可直接覆盖，未按上述等级规则合并 |
| `verify.command`、`verify.commands` | 单条命令或有序命令数组 | 已有有效命令时保留原配置，不能由本机层替换 |

### 工具档案示例

假设某个编辑器已确认读取 `.example-tool/rules/agate.mdc`，可按下列格式声明。名称、来源和版本均为示例。实际接入前应核实该工具的读取约定。

```toml
[agent]
targets = ["example-tool"]

[agent.profiles.example-tool]
path = ".example-tool/rules/agate.mdc"
format = "frontmatter-md"
confirmed = true
source = "示例编辑器规则手册"
version = "1.0"
reads = ["AGENTS.md"]
env_keys = ["EXAMPLE_AGENT"]
term_programs = ["example-ide"]
process_names = ["example-ide.exe"]
```

- `agate profile add <名称> --path <相对路径>` 默认写项目配置。若要改写其他层，只能选择 `--global` 和 `--local` 中的一个。`--local` 先拒绝已跟踪文件，补入私有排除后再核实实际忽略匹配。`UpsertProfile` 通过文件锁与原子替换写入。
- 入口使用项目内的正斜杠相对路径，支持 `.md`、`.mdc`、`.rules` 和隐藏的 rules 文件。拒绝越界、系统保留名、配置与私有资产路径、项目保留入口及与内置档案的冲突。`process_names` 只接受文件名，忽略大小写精确匹配。
- `markdown` 合并受管区块。`frontmatter-md` 保留已有 YAML 头，必要时按配置生成。`pointer` 写入寻路提示和规则摘要。`reads` 仅用于提示可能的重叠读取。

## 初始化与规则分发

### 选择目标与正文

`agate init` 先采用显式 `-t`，其次看有效的 `agent.targets`，最后尝试从环境确定工具。`-t all` 包括内置目标和已声明的自定义工具。无法确定时列出线索并要求指定目标，已有规则文件不构成自动选择的充分条件。

[环境识别](../pkg/agent/context.go) 分开判断 Editor 与 Runner。优先采用唯一已知的 Runner，只有 Runner 为 `unknown` 时才使用唯一已知的 Editor。`ambiguous` 表示候选冲突。`agate detect --explain` 可查看脱敏证据。

- Windows 默认采集 8 层祖先进程，Linux 默认 4 层，上限 8 层。进程名、受支持的远程路径和环境指纹共同参与识别。通用 `TERM_PROGRAM=vscode` 与 PATH 里有工具都不足以单独证明当前宿主。
- `AGATE_SESSION_CONTEXT` 最长 512 字节，检查版本、时间、来源和会话一致性。允许 `terminal`、`ssh`、`extension`、`ide`、`ci`。`src` 和 `source` 都缺失时按未知来源处理。诊断中不展示原始会话标识。

[规则加载器](../pkg/adapter/adapter.go) 按运行账号的家目录依次查询 `~/.agate/rules.md`、`~/.config/agate/rules.md`、`~/my_skills/SKILL.md`、`~/.gemini/config/SKILL.md`。首个命中文件不可读或为空会终止初始化。全部缺失时使用二进制内嵌的 [通用规约](../internal/templates/SKILL.md)。更新内置模板后，已有全局规约仍优先。

### 预览、写入与冲突

1. 用 `agate init -t codex --dry-run` 预览目标、规则差异、潜在重叠、原生 Hook 和建库条件。计划冲突可能直接导致命令失败。预览不写入项目文件或 Git 配置。
2. 正式执行时，[初始化入口](../cmd/init.go) 先验证规则和原生计划，再应用规则、合并原生配置，随后补齐 `.ignore`、双地图、`TASK.md` 和 `MEMORY.md`。缺少仓库时才尝试 `git init`，再配置私有排除，并按策略安装 Git Hook。
3. 自动建库会解析符号链接和目录联接，拒绝家目录与文件系统根目录。不会配置用户身份、提交文件或指定分支。`--no-git` 仅跳过建库，现有仓库仍可被写入。`--no-hook` 仅跳过 Git Hook 安装。`--native-hooks=off` 仅停用原生装配。
4. `--allow-tracked` 允许计划处理已跟踪的规则或原生配置，不会改变跟踪状态或授予提交权限。受管区块外的手写内容保留。盘点时分别核对声明的规则摘要和实际正文。检查 Git 跟踪时也会核对大小写不同的路径是否指向同一文件。重复、残缺、其他工具的标记以及执行前文件或跟踪状态发生变化都需要先解决。
5. 规则分发以 `.ai-memory/locks/rules-distribution.lock` 串行化并按文件原子替换。初始化各阶段没有统一事务，后续步骤失败时前面写入的文件可能已经生效。先复查计划与实际状态，避免直接覆盖备份。

### 内置目标与原生配置

下表以 [内置工具档案](../pkg/agent/profile.go) 和 [原生配置计划](../pkg/adapter/native_plan.go) 为准。13 个规则目标中，5 个有事件适配器。自定义档案扩展规则入口，不会自动创建新的事件协议。

| `-t` 目标 | 规则入口 | 原生配置 |
| --- | --- | --- |
| `cursor` | `.cursorrules` | `.cursor/hooks.json` |
| `codex` | `AGENTS.md` 的受管区块 | `.codex/hooks.json` |
| `antigravity` | `.gemini/GEMINI.md` | `.agents/hooks.json` |
| `claude` | `CLAUDE.md` | `.claude/settings.json` |
| `windsurf` | `.windsurfrules` | `.windsurf/hooks.json` |
| `copilot` | `.github/copilot-instructions.md` | 未核对协议 |
| `trae` | `.trae/rules/agate.mdc` | 未核对协议 |
| `opencode` | `.opencode/instructions.md` | 未核对协议 |
| `qwen-code` | `QWEN.md` | 未核对协议 |
| `cline` | `.cline/rules/agate.md` | 未核对协议 |
| `kiro` | `.kiro/steering/agate.md` | 未核对协议 |
| `antigravity-cli` | 与 IDE 共用 `.gemini/GEMINI.md` | 未核对协议 |
| `gemini-cli` | `GEMINI.md` | 未核对协议 |

[版本判定](../pkg/agent/native_runtime.go) 独立于 `-t`。当前只有 Cursor 可凭已匹配可执行文件的非空版本通过自动装配的版本检查，单独设置环境变量不够。非 Windows 平台当前无法通过该读取器取得版本。其余四个已适配宿主的正式版本登记表为空。

- `auto` 为默认值。宿主不匹配、能力或版本证据不足时可跳过。配置合并冲突仍会阻止执行。`require` 要求目标与检测到的宿主匹配且协议和版本通过检查，不能强行开启未验收的支持。
- `agate hook native status` 只盘点配置。每种适配器的计划含 4 个事件。`4/4` 表示条目托管情况，仍需在客户端确认加载、事件到达、命令返回和实际文件变化。
- 更新已有配置前检查来源快照与备份，首次更新保留 `.agate-backup`。通过 `agateManaged`、宿主与事件签名核对归属，再检查 `agateDigest` 与条目内容。匹配命令缺少归属标记、摘要异常或重复时先人工核对。`agate hook native rollback --host <宿主>` 只移除可确认的受管条目，保留用户配置。回退已跟踪的配置还需 `--allow-tracked`。

各宿主的实机记录和待验证项见 [兼容性与验收清单](../docs/COMPATIBILITY.md)。

## 扫描与窗口视图

- [工程扫描](../cmd/scan.go) 从当前目录的 `pom.xml`、`package.json`、`go.mod`、`requirements.txt` 推断技术栈。在当前目录和符合条件的一级子目录中读取 Spring、Vite、`.env` 与 `.env.local` 的端口声明。无声明、读取失败和实际监听是不同情况。
- `agate scan --write` 逐份替换或追加自动生成区块。不要在正文或示例中逐字复制扫描区块的起止注释。扫描结果不能代替 `verify` 的测试入口探测。
- `agate workspace plan` 和 `apply` 依次选用 `-t`、配置目标、默认的 Cursor、Antigravity、Windsurf。`apply` 生成 `.ai-memory/workspaces/<target>.code-workspace`，按工具过滤其他规则的展示，不修改 `.vscode/settings.json` 或实际规则文件。
- 视图跳过 `codex`、`claude`、`opencode`、`qwen-code`、`antigravity-cli`、`gemini-cli`。`open <target>` 仅支持上述三种默认图形客户端中的单个目标，会生成视图并启动客户端。隐藏文件不限制客户端读取。
- `restore` 不带 `-t` 时会清理全部符合条件的托管视图。`apply` 和 `restore` 核验 `agateManaged`、`agateTarget` 与 `agateDigest`，遇自建或手改文件应保留并报告冲突。

## 多宿主统一 Native Hook 契约

### 从用户请求到允许写入

`agate prompt` 普通模式输出文本或 JSON。单独使用 `--hook` 可从标准输入提取指令。原生事件须同时指定 `--hook --host <宿主> --event <事件>`，不可与 `--json` 组合。各适配器将载荷解码为 `NativeEvent`，由 [统一流程](../pkg/prompt/native_workflow.go) 返回 `NativeDecision`，再编码为客户端要求的输出。

| 阶段 | 需要满足的条件 | 记录或结果 |
| --- | --- | --- |
| 1. 提交请求 | 宿主、工作区和会话可关联，用户指令非空 | 编译本轮 `<request-id>.context.md`，等待原生读取 |
| 2. 交付上下文 | 读取事件成功并命中本轮文件路径 | `delivery_mode=observed_read`，记录 `observed_read` 与 `observed_read_path` |
| 3. 登记候选 | 当前轮最终回复含有效诊断、唯一方案声明和确认提示 | 绑定当前请求与精确文件清单，仍不能修改 |
| 4. 确认方案 | 同一会话中由可信用户单独回复“执行”，确认事件可归属且未被其他方案使用 | 消费候选，绑定确认轮、文件范围与授权摘要，生成该轮新上下文 |
| 5. 执行编辑 | 重新读取确认轮的上下文。预写事件命中确认轮，能解析出全部目标 | 每个文件逐一比对，任一越界或无法判断即拒绝 |

原生文件编辑没有按改动大小或冷启动任务跳过确认的特例。方案轮与确认轮分别核对当轮交付。

可执行方案在正文末尾给出唯一的 `agate-plan` JSON 围栏，只含 `diagnosis` 与非空 `files`。例如 `{"diagnosis":"not_applicable","files":["cmd/scan.go"]}`。围栏后另起一行明确提示用户回复“执行”。多个同名围栏、未知字段、目录目标或缺少确认提示都会影响登记。

- 故障根因已证实时用 `confirmed`。在方案前的正文逐项写明现象与预期、问题位置与证据、因果解释、不确定项、方案依据。写出可核对的文件、行号或日志。格式检查不能判断证据真伪。
- 明确的新功能或常规改动使用 `not_applicable`。只读排查、`undiagnosed` 或 `hypothesis` 阶段不登记执行方案。
- `agate prompt --set-diagnosis <状态> --request-id <记录ID>` 会写入诊断记录。使用当前工作树中活跃、未消费的请求 ID，不能用会话 ID 代替。登记 `confirmed` 时用 `--evidence` 提供五项说明。该操作不等于用户批准。
- 目标按仓库根目录下的具体文件列出。支持尚未创建的文件，拒绝现有目录、越界路径与符号链接路径。预写缺少目标或补丁无法解析时也会拒绝。
- 有效会话中的非编辑动作不进入结构化编辑检查。会话标识缺失时，Read、Shell、MCP 与编辑预调用都会被拒绝。Hook 不解释任意 Shell 命令，也不能覆盖宿主未上报的行为。执行者仍须遵守操作权限。

### 会话、重投与旧版本

[会话存储](../pkg/prompt/native_store.go) 使用 Git 公共目录下的 `agate/requests/v2/<host>/<workspace-hash>/`。同一工作树的子目录共用根目录索引，其他工作树独立。会话快照和锁按会话散列隔离。Windows 用 `LockFileEx`，Unix 用 `Flock`。

[确认绑定](../pkg/prompt/native_binding.go) 核对候选、请求、轮次与确认记录。宿主没有轮次标识时，按协议检查事件 ID、转录记录或步数边界。相同事件重投到仍有效的同一批准时可幂等返回上下文，不能把旧确认迁移到新方案。

**升级后遇到“旧版会话缺少可验证的授权摘要”时**，先重新陈述任务，读取新上下文并登记方案，再单独确认，随后读取确认轮的新文件。普通读取仍可进行。旧确认标识、已拒绝的确认及旧步数不能在新方案中复用。宿主没有可区分标识时，不应靠反复发送“执行”重试。

### Cursor 原生 Hook

| 事件 | 处理与核查 |
| --- | --- |
| `beforeSubmitPrompt` | 读取用户消息和 `conversation_id`。`continue` 表示是否允许提交，不能证明已读上下文 |
| `postToolUse` | 通过 `additional_context` 提示路径，成功读取本轮文件后记录交付。方案轮与确认轮分别核对 |
| `afterAgentResponse` | 从当前轮的最终回复解析候选。未读上下文、回复迟到或声明无效时无法据此授权 |
| `preToolUse` | 用 `permission` 返回 `allow` 或 `deny`，拒绝时附 `user_message`。多文件操作逐个检查 |

v0.8.0 的 [本地验收记录](../docs/reviews/HarnessGate-v0.8.0-Upgrade-Verification-2026-12-26.html) 覆盖配置命令及模拟事件回放。真实客户端加载、事件到达与编辑效果仍需在目标客户端核实。

### Antigravity IDE 原生 Hook

- `PreInvocation` 优先取显式 `prompt`。否则要求 `invocationNum` 明确为 0 且 `lastUserInput` 非空，避免把模型续跑识别成新提交。`PostToolUse` 仅在成功读取本轮上下文时登记交付。
- `PostInvocation` 缺少 `response` 时可以回读 `transcriptPath`，依据 `USER_INPUT`、`lastUserInput` 与 `initialNumSteps` 限制可用的 `PLANNER_RESPONSE`。无独立 TurnID 时仍需核对步数与活跃轮次。
- `PreToolUse` 检查 `replace_file_content`、`multi_replace_file_content` 等结构化编辑，拒绝时返回 `decision=deny` 与 `reason`。`Stop` 有解码分支，未列入默认四事件计划。
- 2026-11-24 的 Windows 临时仓库记录只覆盖 IDE 2.8.0、手工 Hook 与当时的候选程序。已观察到方案登记、独立确认、范围内放行与越界拒绝。该记录不能证明当前版本自动安装或主动停止事件已验收。

### 其他宿主

| 宿主 | 计划事件 | 关键差异 |
| --- | --- | --- |
| Claude Code | `UserPromptSubmit`、`PostToolUse`、`Stop`、`PreToolUse` | 按 `transcript_path` 的 JSONL 记录核对用户输入与步数。`NotebookEdit` 使用 `notebook_path`。拒绝时返回 `hookSpecificOutput.permissionDecision=deny` |
| Codex | 与 Claude Code 同名的四个事件 | 严格解析 `apply_patch` 的补丁头、重命名与多文件目标。畸形或无法识别的补丁被拒绝，拒绝字段同上 |
| Windsurf | `pre_user_prompt`、`post_read_code`、`post_cascade_response`、`pre_write_code` | 使用执行或轮次标识关联。预写拒绝把原因写入标准错误，并以退出码 `2` 结束 |

## Git 隔离与提交检查

### 忽略规则

`agate isolate` 在 Git 公共目录的 `info/exclude` 中幂等加入 [默认 18 项](../pkg/git/exclude.go)，包含 `.env` 系列、`.ai-memory/`、`TASK.md`、`MEMORY.md`、`.agate/config.local.toml` 和 `*.agate.bak`。初始化还会按计划补入未跟踪的规则入口与相关备份路径。该操作不编辑团队 `.gitignore`，也不会取消已经被 Git 跟踪的文件。

`agate isolate --dry-run` 分别展示本地规则、跟踪与忽略匹配。目录和通配符使用代表路径。检查单个文件时可组合 `git ls-files -- <路径>` 和 `git check-ignore -v --no-index <路径>`，避免把规则存在误判成文件已隔离。

### 双 Hook 的实际执行顺序

[安装器](../pkg/git/hook.go) 使用 Git 公共目录的 `custom-hooks`，设置仓库本地 `core.hooksPath` 并复查实际生效路径。安装时保存 `.agate_hooks_meta.json`，通过备份或代理保留第三方脚本。两个脚本都先找 PATH 中的 `agate`，再尝试安装时记录的路径。

| 阶段 | 顺序和检查对象 |
| --- | --- |
| `pre-commit` | 先运行保留的第三方钩子，再执行 `agate verify --staged`，检查格式化或重新暂存后的内容 |
| `pre-push` | 先检查自动化身份与授权，读取标准输入中的引用更新，解析并去重目标提交和新增历史，对每个提交执行 `agate verify --commit <oid>`，随后调用保留的第三方脚本 |

- 推送检查优先使用可解析的 `old..target`。新引用或旧对象不可用时，按指定远端已有的跟踪历史排除，缺少该远端跟踪引用时检查目标可达历史。删除引用没有新增目标。解析目标或枚举历史失败会阻止推送。
- Agent、CI 或非交互推送受额外限制。仅在明确获准代推时，执行者才能按规约设置 `ALLOW_AUTOMATED_PUSH=1`。获准推送仍须通过提交校验。
- `agate hook status` 按生效的目录检查脚本归属、元数据、摘要、当前模板与平台执行条件。可用 `git config --show-scope --get core.hooksPath` 查配置来源。覆盖本地路径的更高优先级设置可能导致安装失败。
- `agate hook uninstall` 在恢复前核查所有权。早期脚本如同时缺少模板标记和摘要记录，将跳过摘要检查。升级或卸载前先备份并比对这类脚本及原有备份。成功恢复备份后才恢复或撤销由 Agate 管理的路径配置。原生配置的回退走另一套命令。

## 验证与熔断

### 先选验证对象

| 命令 | 配置、审计和动态测试的来源 | 差异范围 |
| --- | --- | --- |
| `agate verify` | 当前工作区，全量静态扫描 | 当前工作区的 Git 差异 |
| `agate verify --staged` | 冻结暂存树，以临时索引展开快照读取配置和运行测试。静态检查针对暂存变更及快照双地图 | 固定的 `HEAD^{tree}` 与暂存树。无首提交时以空树为基线 |
| `agate verify --commit <ref>` | 把引用解析成固定提交，在临时分离工作树中验证 | 锁定的提交，后续分支移动不改变对象 |
| `agate ci verify` | 固定开启严格模式、报告和可分享脱敏。有有效目标时走提交验证 | 可显式指定 `--base` 与 `--head`，也可从 CI 环境解析 |

`--staged` 在非 Git 目录回退到全量检查。在仓库内没有暂存变更时，通常报告部分完成。`--staged` 和 `--commit` 不能同用。临时目录隔离的是源码快照，运行的测试脚本仍有当前账号的权限。工作区里尚未暂存或被忽略的文件不一定存在于快照里，排查差异时先比对测试脚本、配置和依赖。

### Phase 0 静态检查

[静态检查器](../pkg/guard/preflight.go) 检查私有文件和凭据、二进制与大文件、本机绝对路径、临时残留、冲突标记与调试占位、`vendor/` 纯净度及双地图。文件无法读取、Git 采集失败与文件确实不存在要分开处理。忽略缓存仅把整目录匹配视为目录忽略，单个文件被忽略不会使同级文件自动免检。

**普通文档快路径**要求变更非空、非严格、没有跳过静态检查且未进入熔断恢复。工作区、暂存区或提交的变更须全部符合条件。重命名检查新旧路径，多父合并提交不使用此优化。

- 可命中 `.md`、`.markdown`、`.mdx`、`.txt`、`.rst`、`.adoc` 或无扩展名的 `LICENSE`、`NOTICE`、`AUTHORS`、`CHANGELOG`。HTML 文件不在自动白名单中。
- 排除路径中的 `templates`、`testdata`、`fixtures`、`__fixtures__`、`__snapshots__`、`.github`、`.gitlab`、`.agate`。例如 `internal/templates/SKILL.md` 会影响构建，需要动态验证。
- 排除 `CMakeLists.txt`、`meson_options.txt`、`meson.options.txt`、以 `requirements` 或 `constraints` 开头的文本清单、`*-requirements.txt`，以及 `requirements/` 和 `constraints/` 中的文本文件。

`verify` 默认使用生效配置中的 `guard.strict`。显式传入 `--strict` 或 `--strict=false` 时使用对应命令行值。

`--static-only` 显式只执行静态检查，成功通常显示 `PARTIAL`。它与显式 `--strict` 或 `--skip-guard` 同用会报用法错误，生效的严格策略也会阻止仅静态检查。`--skip-guard` 跳过静态检查，无法据此证明完整验证。

### Phase 1 动态检查

[入口探测](../cmd/verify_detection.go) 与 [执行器](../cmd/verify_runner.go) 按下列顺序选择。前一入口已经执行但失败时，不会换一个入口继续尝试以取得通过结果。

1. **项目脚本**　Windows 依次检查 `verify.cmd`、`verify.bat` 和可用 Bash 下的 `verify.sh`。其他平台使用 `verify.sh`。本仓库的脚本会核对核心文件、运行 Go 测试并验证主程序编译。
2. **配置命令**　使用 `[verify]` 的 `command` 或 `commands`。Windows 经 `cmd.exe /c`，其他平台经 `sh -c`。多条命令依次运行，首个未通过的结果会终止本次调度。
3. **框架探测**　依次尝试 Maven、Gradle、npm、Go、Rust、Python、.NET、PHP。混合仓库只选首个匹配的框架。检测到多个 .NET 测试项目时，会分别传入项目路径。多套件仓库宜用明确的脚本或命令数组。

| 动态状态 | 非严格模式 | 严格模式 |
| --- | --- | --- |
| `passed` | 本次动态检查通过 | 本次动态检查通过 |
| `no_test_suite` | 未发现套件，按跳过处理 | 失败 |
| `no_toolchain` | 入口存在但工具不可用，按跳过处理 | 失败 |
| `invalid_config`、`no_test_cases`、`failed` | 失败 | 失败 |

脚本或配置命令主动声明缺少工具链时，必须同时输出 `[SKIP:NO_TOOLCHAIN]` 并以 `3` 退出。自动探测的 pytest 返回 `5` 表示未收集到测试。日志采用 64 KiB 有界缓冲并限制到尾部 400 行，跳过标志单独检测，不能仅凭显示出来的末尾文本推断原因。

### 连续失败后的恢复

[失败计数](../cmd/verify_streak.go) 使用 `.ai-memory/.verify_streak`，同目录的 `.verify_generation` 标记代次，`locks/verify-streak.lock` 串行化更新。后发生的失败会改变代次，早先启动的成功验证不能抹去新失败。

- 计数达到两次后，停止重复修复。人工核实问题已解决后才可用 `agate verify --resume-after-break` 重新检查。该参数本身不会清零。
- 正常恢复要求静态和动态检查都通过。唯一的静态恢复例外是非严格工程确实没有测试套件，人工恢复时完整通过 Phase 0。
- 空暂存、跳过静态、仅静态、缺工具链都不能解除熔断。单次失败后的一次普通跳过也不会重置计数。

## 报告与退出码

### 如何读结论

[退出码](../cmd/root.go)、[验证策略](../pkg/verification/status.go) 与 [HTML 报告](../pkg/reporter/report.go) 表达不同信息。自动化若要求完整验收，应检查命令退出码和报告综合结论。

| 信号 | 含义 |
| --- | --- |
| CLI `0` | 当前命令按其策略成功。可能只完成导出或静态审计 |
| CLI `1` | 运行错误、校验失败、状态冲突等。`verify --staged` 与 `--commit` 同用目前也走该分支 |
| CLI `2` | 通常为参数或用法错误。原生协议有独立约定，例如 Windsurf 的预写拒绝 |
| 报告 `PASS` | 静态与动态均为 `passed`，差异证据完整且没有其他失败 |
| 报告 `PARTIAL` | 某项未执行、证据不完整或非 Git 项目无法采集差异，例如只做了 Phase 0 |
| 报告 `FAIL` | 检查失败或被阻止、仓库内差异采集出错、技术契约读取异常等 |

单项状态有 `passed`、`failed`、`blocked`、`skipped`。报告保留静态、动态和差异各自的结果。运行了测试套件也可能有单个用例跳过，具体覆盖情况要读测试日志。

- `agate verify --report` 绑定本次验证。报告为 `FAIL` 会让命令失败，严格模式还要求报告为 `PASS`。默认输出 `.ai-memory/reviews/review-<timestamp>.html`。结构化证据保存在 HTML 的 `<meta name="agate-evidence">` 中。
- `agate export` 单独采集审计和 Diff，不运行或继承前次动态验证。`--staged` 读取实时索引中的变更与契约，任务看板仍取自工作区。`-o <路径>` 可替换已有文件，`--open` 请求打开浏览器。导出成功仍可能得到 `PARTIAL` 或 `FAIL`。暂存审计或差异采集错误还会使导出命令失败。
- `agate view` 按文件名字典序打开默认目录最后一份 `review-*.html`。查找失败时会尝试生成报告并打开，可能写入文件。`.pending-review-*.html` 只用于接力过程，不能当成交付结果。
- 本地报告可能包含任务正文与代码差异。CI 可分享模式省略私有看板正文，检查新旧文件路径并遮盖敏感内容，技术契约最多保留前 60 行，Diff 最多保留前 600 行。对外发送前仍需核对内容和授权。

### CI 的目标与基线

[CI 入口](../cmd/ci.go) 先解析目标，再确定差异的基线。目标依次取 `--head`、`CI_COMMIT_SHA`、`GITHUB_SHA`、`GITHUB_PR_HEAD_SHA`、GitHub 事件中的 PR 头提交、`HEAD`。显式指定或 CI 提供的目标不可解析时终止，禁止静默改验当前工作区。

基线优先用 `--base`。否则优先取 `GITHUB_PR_BASE_SHA` 或事件中的 PR 基线并尝试计算共同祖先。后续候选包括 PR 合并提交的第一父提交、目标分支、GitHub 推送前提交、GitLab 合并请求或推送前提交、目标的父提交。显式范围无效时会报错。

[GitHub Actions](../.github/workflows/agate.yml) 和 [GitLab CI](../.gitlab-ci.yml) 都检出完整历史，分别用 Go 1.21.13 和 [.go-version](../.go-version) 指定的正式版本执行 `go vet`、构建 CLI 并运行 `agate ci verify`。两组任务设置 `GOTOOLCHAIN=local` 并核验实际版本，防止兼容性测试自动改用更高版本。GitLab 在检出前选择镜像，更新正式版本时须同步修改 `release` 矩阵项的 `GO_VERSION`，两者不一致会终止验证。

GitHub 正式版本组还执行 `goreleaser check`。`agate / Verify` 汇总两组结果，任一组失败或取消都不能通过。两个平台即使验证失败也会尝试从 `.ai-memory/reviews/review-*.html` 按组保存 `agate-review-minimum` 和 `agate-review-release`。实际运行结果、报告是否上传成功和分支保护要求须分别核实。

## 任务接力

### 状态流转与职责

接力仅用于已进入该流程的当期任务。跨工具接手前先核对 `TASK.md` 的任务 ID、持有人、角色、当前状态和接力四要素，即已完成事项、在途断点、接棒建议、暗坑警示。普通问答和无关任务不修改看板或释放租约。

| 操作 | 正常前置条件 | 成功后的变化 |
| --- | --- | --- |
| `agate task status` | 可读取看板 | 只读展示状态、锁、交接摘要和近期时间线 |
| `agate task claim` | 非 `DONE`，租约允许认领。从交接或阻塞状态认领时还要匹配指定接棒对象 | 取得租约，通常进入 `CLAIMED`。进行中续租保留 `IN_PROGRESS` 和已绑定角色 |
| `agate task handover` | `CLAIMED`、`IN_PROGRESS` 或 `BLOCKED`，通过身份及交接预检 | 设置接棒人和角色，生成报告，释放租约，进入 `HANDOVER_READY` |
| `agate task resume` | `HANDOVER_READY` 或 `BLOCKED`，接棒人及角色匹配 | 取得租约并进入 `IN_PROGRESS`。测试或运维接到过期快照、缺失报告时仍须复验 |
| `agate task done` | 已获准归档，处于可交接状态或 `HANDOVER_READY`，身份、租约及证据满足要求 | 发布本机交付报告并释放租约，进入不可重新认领的 `DONE` |

`--agent` 指定执行者，`--role` 可选 `dev`、`test`、`ops`。交接用 `--to`、`--next-role` 指定接棒人及角色，用 `--note` 附说明。`--force` 涉及覆盖原有租约或改派，不能当成常规重试选项。

[租约实现](../pkg/relay/lock.go) 默认有效期为两小时。`.ai-memory/locks/task.lock` 绑定任务、执行者、角色和会话。已有会话标识时，普通调用不能用空标识接管。`.transition` 过渡锁与系统级文件锁保护流转过程。角色边界卡位于 `.ai-memory/sessions/active-role.md`。

### 交接证据与复用

[交接实现](../pkg/relay/relay.go) 先只读校验角色、状态与锁，正常路径再执行静态审计和动态自检。报告先写到临时路径，提交状态时重新检查任务版本、租约及工作区。完成看板与角色卡更新、租约释放后，才将报告改为正式名称。验证期间发生并发变更或报告结论为 `FAIL` 时阻止流转。写入失败时尝试回滚并报告清理错误。

`DONE` 只表示任务已经归档。查看 `verify_mode` 判断证据覆盖了哪些步骤。

| 模式 | 实际含义 |
| --- | --- |
| `reverified` | 本次静态与动态检查实际通过，报告证据完整 |
| `reused` | `ops` 已核对并复用前序测试证据，本次没有重新执行测试 |
| `partial` | 静态和动态检查通过，但差异等证据不完整 |
| `static_only` | 只完成了静态合规，未取得动态通过证据 |
| `skipped` | 非运维角色按应急选项跳过本次验证 |

`--skip-verify` 跳过本次静态、动态和验证计数流程。`ops` 使用该选项时仍须满足以下全部条件，否则不能复用。

1. 前序报告位于项目内，文件可读且 SHA-256 与 `receipt_digest` 相同。报告的 `agate-evidence` 元数据符合当前格式版本 `2`。
2. 同一任务的 `test` 角色产出报告，看板与报告模式均为 `reverified`。静态、动态和差异均通过，综合状态为 `PASS`。
3. 当前验证策略摘要、工具版本与前序报告一致。重新计算的工作区摘要须同时匹配看板和报告。

`ComputeWorkspaceDigest` 纳入 HEAD、公共 `info/exclude`、逻辑暂存索引、未跟踪文件、被忽略输入、`vendor/`、`node_modules/` 和符号链接目标内容。跳过 `.git`、`.ai-memory` 目录及根目录的 `TASK.md`、`MEMORY.md`。建议把会持久保留的测试输出放到工作树外，避免单纯生成文件就使快照失效。

## 构建与发布

### 开发验证

在仓库根目录按授权范围选择入口。[go.mod](../go.mod) 声明最低兼容版本 Go 1.21，依赖随 `vendor/` 提供。开发自检使用当前工具链。Git 相关测试还需要 Git。Windows 中部分脚本测试需要可用的 Bash，真实符号链接用例还受系统权限影响。

[.gitattributes](../.gitattributes) 规定 `.cmd` 检出为 CRLF，`.sh`、`.ps1`、Go 源码与嵌入模板检出为 LF。可用 `git ls-files --eol -- verify.cmd verify.sh` 对照当前工作区与检出规则。已有工作区的文件在重新检出前可能仍沿用旧换行。

| 目的 | 命令或入口 |
| --- | --- |
| 检查普通文档 | 非严格模式用 `agate verify --static-only`，严格模式用完整验证。再执行 `git diff --check`。另核对相对链接、章节锚点及地图切片 |
| 无缓存运行 Go 测试 | `go test -mod=vendor -count=1 -v ./...`，检查 `SKIP` 原因 |
| Go 静态分析 | `go vet -mod=vendor ./...` |
| 构建开发版 | `go build -mod=vendor -o bin/agate-dev.exe ./main.go`，类 Unix 系统可用 `bin/agate-dev` |
| 代码、脚本、配置或嵌入模板变更 | `agate verify` 完整验证。需要完整报告时用 `agate verify --strict --report` |

为临时 Git 仓库编写测试时隔离宿主全局 Git 配置、`core.hooksPath` 和 CI 环境变量，参见 [CI 测试](../cmd/ci_test.go)。记录工具链、实际运行的平台、跳过项与构建来源，不能用交叉编译代替目标系统实测。

### 归档来源与安装核对

本地归档、GitHub Release 和 [GoReleaser](../.goreleaser.yaml) 共用 [.go-version](../.go-version) 中的完整补丁版本。直接运行 GoReleaser 需使用支持 `mustReadFile` 的 v2.12 或更高的 v2 版本。归档脚本从实际构建的源码目录读取该文件，在构建进程中指定 `GOTOOLCHAIN` 并用 `go env GOVERSION` 校验。首次使用时 Go 可能下载指定工具链，离线构建需提前备好该版本。版本缺失、格式无效或工具链不符时停止归档。

1. **本地归档**　Windows 使用 `.\scripts\archive.cmd` 或 `.\scripts\archive.ps1`，Linux 和 macOS 使用 `./scripts/archive.sh`。读取 `cmd/root.go` 版本，关闭 CGO，输出到 `bin/v<version>/`。普通归档记录 `worktree` 或 `dirty-worktree`。后者包含未提交修改，仅检出所列提交不能保证复现。
2. **按提交归档**　工作区须干净，提供当前 HEAD 的完整 SHA。使用 `.\scripts\archive.ps1 -Commit <SHA>` 或 `./scripts/archive.sh <SHA>`，从 `git archive` 的源码构建，来源标记为 `commit`。Windows 的 `archive.cmd` 不转发该参数。
3. **安装核对**　先核对 `BUILD-INFO` 中的版本、提交、来源和 `go_version`，再用 `SHA256SUMS` 校验目标文件。旧包缺少 `go_version` 时可用 `go version -m <程序路径>` 核对工具链。Windows 归档同时刷新 `bin/agate.exe`。检查 PATH 命中的程序、根目录副本和 Hook 实际调用路径，分别比较 `--version` 与文件摘要。

| 本地归档文件 | 目标平台 |
| --- | --- |
| `windows/agate.exe` | Windows amd64 |
| `linux/agate` | Linux amd64 |
| `darwin/agate_amd64` | macOS Intel |
| `darwin/agate_arm64` | macOS Apple Silicon |

### 版本变更与对外发布

[bump.ps1](../scripts/bump.ps1) 的 `-Type` 和 [bump.sh](../scripts/bump.sh) 的位置参数支持 `patch`、`minor`、`major` 或具体版本，要求开始时工作区干净。默认更新源码版本并归档。Bash 脚本在支持的 Linux 和 macOS 上还会同步用户安装目录中的 `agate`。只需重建当前版本时选用归档脚本。

发布选项 `-Release` 或 `--release` 会涉及提交、按提交归档、创建标签和推送，使用前须逐项确认授权。[Release 工作流](../.github/workflows/release.yml) 在推送 `v*` 标签后运行测试与 GoReleaser。按 [发布配置](../.goreleaser.yaml)，远端构建比本地四个目标多 Linux arm64，Windows 使用 ZIP，其余使用 tar.gz，校验清单为 `checksums.txt`。实际附件以该次远端运行结果为准。

## 故障定位

| 现象 | 先查哪一项 | 下一步判断 |
| --- | --- | --- |
| 修改了内置规约，初始化内容没变化 | 运行用户的全局规约与实际二进制 | 对照 [查找顺序](#选择目标与正文)，确认是否命中旧全局文件或旧版本 |
| 规则已生成，原生 Hook 却跳过 | `detect --explain`、`init --dry-run`、`hook native status` | 分别核对目标、协议、匹配进程、版本、配置归属与客户端加载 |
| 回复“执行”仍报上下文尚未交付 | 确认轮的 `.context.md` 路径和读取事件 | 核对读取的是新一轮文件，再检查请求、轮次与授权摘要 |
| 本机私有配置仍出现在 Git 中 | `isolate --dry-run` 与 `git ls-files` | 已跟踪和忽略未命中分开处理，不自动改变用户索引 |
| 工作区通过，暂存或 CI 失败 | 固定树或目标提交里的配置、脚本、依赖与双地图 | 检查未暂存输入、缺失的历史基线和严格模式下的跳过原因 |
| 报告只有 `PARTIAL` | 先看静态、动态、差异三项 | 分辨单独导出、文档快路径、缺工具链、无套件或无 Git 差异来源 |
| 接力时提示快照过期 | `task status`、版本与前序证据摘要 | 核对被忽略的依赖、输出文件和暂存内容。过期物证须重新验证 |

**规划边界**　Jev Skills 尚未接入当前运行流程。设计中的语义建议不授予操作权限，不能替代静态检查、测试、Git Hook 或 CI。若以后接入外部 API，需先获授权，只传递必要且已脱敏的内容。未知结果和调用失败交由人工复核，模拟输出应明确标注。
