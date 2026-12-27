# Agate 接口与文件协议

本文供接入客户端、解析命令输出或维护接力工具时查阅。基线为 Agate v0.8.0。命令示例见 [命令手册](CLI.md)，设计理由见 [设计说明](DESIGN.md)。本地会话快照、锁和摘要属于实现状态，请通过对应命令更新。

| 接口 | 版本标识 | 对接时先检查 |
| --- | --- | --- |
| [身份检测](#身份检测) | 检测输出 `version="1.0"`，环境声明 `v=1` | 解析是否成功，Editor 与 Runner 是否明确 |
| [提示词](#提示词与项目地图) | 普通模式输出 `CompileResult` | `anchor_confidence` 与匹配范围 |
| [原生事件](#原生事件与编辑判定) | 本地存储目录 `requests/v2` | 宿主协议、工作树、会话和轮次 |
| [HTML 报告](#报告与退出状态) | 元数据 `schema_version=2` | 本次验证对象、各分项与综合结论 |
| [接力看板](#任务接力) | `revision` 表示任务更新序号 | 当前状态、角色、租约和报告摘要 |

这些标识各有用途。版本比较应使用对应接口的标识，不能把 CLI 版本号填入协议版本字段。

## 身份检测

[`agate detect --json`](../cmd/detect.go) 成功时返回一个对象。配置加载失败时输出 `version` 与脱敏后的 `config_error`，并以失败状态退出。调用方应先检查退出码。

| 字段 | 含义 |
| --- | --- |
| `editor`、`editor_status` | 宿主及其状态 |
| `runner`、`runner_status` | 正在执行任务的工具及其状态 |
| `effective_target`、`has_conflict` | 自动选择结果与是否有冲突 |
| `transports`、`candidates`、`evidences` | 传输环境、分角色候选、命中依据。单项依据含 `source`、`key`、`target_role`、`target_agent`、`matched` 和可选说明 |
| `session_context`、`warnings` | 可选。会话声明仅输出版本、Editor、Runner 和来源，省略会话标识与时间 |

状态为 `known`、`unknown` 或 `ambiguous`。[自动选择](../pkg/agent/context.go) 优先取唯一已知的 Runner，仅当 Runner 为 `unknown` 时才考虑唯一已知的 Editor。初始化可通过显式目标或配置消除分发歧义，原生配置仍须核对真实宿主与版本。

### 会话声明

[`AGATE_SESSION_CONTEXT`](../pkg/agent/session.go) 以分号分隔 `key=value` 项，去除两端空白后最多 512 字节。空项跳过，非空项缺少等号、命中特定凭据特征或已知字段格式错误会使声明失效。未知键当前会被忽略。不要在声明中放入凭据。

| 字段 | 约束 |
| --- | --- |
| `v` | 必填，值为 `1` |
| `editor`、`runner` | 可分别提供。转小写后只含英文字母、数字、短横线或下划线，长度 1 至 64 字节 |
| `src` 或 `source` | 采用声明时须为 `terminal`、`ssh`、`extension`、`ide` 或 `ci`。`ssh` 还须有 SSH 环境证据。来源缺失或不受支持时不采信 |
| `ts` 或 `timestamp` | 可选生成时间，正整数 Unix 秒。`iat` 不会设置该字段 |
| `exp` 或 `expires_at` | 必填过期时间，正整数 Unix 秒。提供生成时间时必须晚于它。当前时间大于 `exp` 时过期 |
| `sid` 或 `session_id` | 可选，长度 1 至 128 字节。允许字母、数字、下划线、短横线、点、冒号和路径分隔符。与现场都有值时须一致，现场先取 `AGATE_SESSION_ID`，再取 `TERM_SESSION_ID` |

声明只参与身份判断。解析器未单独限制生成时间相对当前时间的未来偏移，也不把声明视为用户对修改或推送的批准。

## 规则入口与本地配置

### 配置合并

[配置加载器](../pkg/config/config.go) 依次合入已启用的全局层、项目 `.agate/config.toml` 和本机 `.agate/config.local.toml`。`LoadWithGlobal` 默认从 `~/.agate/config.toml` 取目标和档案。验证与静态审计使用 `Load`，默认不读该文件。非空 `AGATE_GLOBAL_CONFIG` 为两种入口指定全局文件，并允许其中的策略参与合并。

- `agent.targets` 后值整组替换，档案按名称合并。`verify.command` 与 `verify.commands` 互斥，本机层不能替换已有验证命令。
- 本机层不能关闭已经生效的 `guard.strict` 或 `hooks.install`。`guard.todo`、`guard.absolute_path` 按 `off`、`warning`、`error` 递增，只能维持或提高原等级。`guard.large_file_mb` 可单独覆盖，未设置或为零时用 5 MiB。
- 自定义[工具档案](../pkg/agent/profile.go) 使用小写字母开头的名称，后续可含小写字母、数字和短横线，最长 64 字节。保留 `all` 和内置名称。入口使用项目内正斜杠相对路径。`reads` 只提示重叠，`process_names` 按文件名忽略大小写精确匹配。完整示例见 [配置说明](CONFIGURATION.md)。

### 受管正文

[规则加载器](../pkg/adapter/adapter.go) 从当前账号家目录依次查找 `~/.agate/rules.md`、`~/.config/agate/rules.md`、`~/my_skills/SKILL.md`、`~/.gemini/config/SKILL.md`。首个命中项不可读或为空即报错，全部缺失才用 [内置正文](../internal/templates/SKILL.md)。

[合并器](../pkg/adapter/plan.go) 使用成对的 HTML 注释标记 `agate:<target>-rules:start` 与 `agate:<target>-rules:end`。区块内依次为标题、`agate:rules-sha256:<摘要>` 注释和正文。来源正文先把 CRLF 转为 LF，再去除首尾空白，计算 SHA-256 并输出十六进制。区块外的手写内容保留。

| 格式 | 实际写入与检查 |
| --- | --- |
| `markdown` | 合入规约正文，分别检查来源摘要及实际正文摘要 |
| `frontmatter-md` | 保留现有 YAML 文件头，缺失时按档案生成，再合入正文 |
| `pointer` | 声明来源规约摘要，实际内容按固定寻路提示核对 |

Antigravity IDE 与 CLI 共用入口。新文件采用 IDE 标记，已有 CLI 标记沿用其归属。标记冲突、已声明摘要与内容不符、执行前文件或跟踪状态变化都要重新核对。处理已跟踪规则或原生配置需要 `--allow-tracked`。分发使用 `.ai-memory/locks/rules-distribution.lock` 和单文件原子替换，多步骤初始化可能部分完成。

### 其他受管文件

| 文件 | 归属和更新条件 |
| --- | --- |
| [原生 Hook 配置](../pkg/adapter/native_plan.go) | 通过 `agateManaged`、宿主和事件识别命令，再核对 `agateDigest`。首次修改已有配置时保留 `.agate-backup`。冲突或重复需人工核对。回退仅移除可以确认归属的条目 |
| `.ai-memory/workspaces/<target>.code-workspace` | 检查 `agateManaged`、`agateTarget` 和 `agateDigest`。自建或手改视图保留并报告冲突。视图只影响展示 |
| Git 公共目录下的 `info/exclude` | 在 `# --- agate private tracking start ---` 与 `# --- agate private tracking end ---` 之间补充规则。[默认清单](../pkg/git/exclude.go) 有 18 项，初始化可追加入口与备份。核对时区分规则存在、实际匹配与已跟踪状态 |

## 提示词与项目地图

[`agate prompt --json`](../pkg/prompt/compiler.go) 返回定位结果。`-s` 可以重复或用英文逗号分隔。`--no-dirty` 停用变更推断及相应切片回退，仍然采集 Git 快照。可选字段在没有内容时可能省略。

| 信息 | JSON 字段 |
| --- | --- |
| 输入与结论 | `raw_instruction`、`anchor_confidence`、`target_description`、`compiled_prompt` |
| 范围线索 | `explicit_scopes`、`ignore_dirty`、`confirmed_files`、`matched_modules`、`matched_files` |
| Git 与验证 | `git_branch`、`git_commit`、`dirty_files`、`verify_streak` |
| 任务 | `task_active`、`task_title`、`task_status`、`task_role`、`task_next`、`task_breakpoint`、`task_next_step` |
| 上下文 | `map_excerpts`、`memory_cards` |

`explicit` 表示给出了范围或指令匹配实际路径，`inferred_dirty` 表示从 Git 变更推断，`unresolved` 表示尚未定位。即便输出中出现 `confirmed_files`，也不能据此判断原生方案已获批准。

- `MAP.md` 用三级标题标明模块路径，如 `### 验证结果模型 (pkg/verification/)`。切片到下一个二级或三级标题为止。无匹配时截取 `## 二、` 前的开头部分，最多 21 行。
- 双地图检查要求已接入项目的 `MAP.md` 与 `contexts/context.md` 非空。仅缺失 `MAP.md` 且 [旧地图判定](../pkg/harness/path.go) 成立时，才可回退到 `AGENTS.md`。空白文件不触发回退。
- 提示词使用 `TASK.md` 中状态非空且未完成的任务。`MEMORY.md` 按三级标题分卡片，用“生效范围”指定英文逗号分隔的路径或全局值 `all`、`global`、`*`。缺少范围的卡片不自动加入。

## 原生事件与编辑判定

单用 `prompt --hook` 可以从标准输入提取指令。接入原生协议时调用 `agate prompt --hook --host <宿主> --event <事件>`，通过标准输入传入宿主载荷，不能同时用 `--json`。宿主协议由 [NativeAdapter](../pkg/prompt/native_hook.go) 的 `Decode` 和 `Encode` 转换，中间执行 [ApplyNativeWorkflow](../pkg/prompt/native_workflow.go)。

### 事件名称与预写拒绝

| 宿主 | 提交 | 工具完成 | 最终回复 | 预写 | 拒绝信号 |
| --- | --- | --- | --- | --- | --- |
| `cursor` | `beforeSubmitPrompt` | `postToolUse` | `afterAgentResponse` | `preToolUse` | `permission=deny` 和 `user_message` |
| `antigravity` | `PreInvocation` | `PostToolUse` | `PostInvocation` | `PreToolUse` | `decision=deny` 和 `reason` |
| `claude`、`codex` | `UserPromptSubmit` | `PostToolUse` | `Stop` | `PreToolUse` | `hookSpecificOutput.permissionDecision=deny` |
| `windsurf` | `pre_user_prompt` | `post_read_code` | `post_cascade_response` | `pre_write_code` | 标准错误输出原因，退出码 `2` |

表中是适配器计划的事件名。自动配置还要通过 [运行环境检查](../pkg/agent/native_runtime.go)。v0.8.0 只有 Cursor 在匹配的可执行文件提供非空版本时可通过其版本检查，当前读取器依赖 Windows。其他四种宿主的正式版本登记表为空。`auto` 可跳过不满足条件的目标，`require` 在不满足时失败，`off` 不装配。`4/4` 仅说明配置盘点结果，实测范围见 [兼容性说明](COMPATIBILITY.md)。

### 内部事件和状态

`NativeEvent` 内部以 `kind` 区分 `submit`、`read_completed`、`response_completed`、`before_tool` 和 `observe`。`session_id` 关联会话，`turn_id`、`event_id`、`tool_use_id` 等按宿主能力提供。未提供独立轮次时可能需要转录记录、用户输入和步数边界。`claimed_roots`、`claimed_cwd` 用于核对工作区。`action` 区分 `read`、`edit`、`shell`、`mcp`、`other`。`NativeDecision` 给出 `block`、可选 `reason` 和 `additional_context`。宿主应消费适配器编码后的输出。

| 阶段 | 必须核对的条件 | 关键状态 |
| --- | --- | --- |
| 提交请求 | 工作树、会话和本轮输入可关联 | 记录 `active_turn_id` 和 `turn_seq`，`context_path` 指向本轮 `<request-id>.context.md` |
| 读取上下文 | 宿主报告成功，路径命中当前文件 | `delivery_mode=observed_read`，`observed_read=true`，`observed_read_path` 匹配 |
| 登记方案 | 本轮最终回复通过语法和诊断检查 | `plan_candidate` 保存请求标识、轮次、围栏前的方案正文、诊断、文件清单与创建时间 |
| 独立确认 | 同一会话的可信用户单独回复“执行”，确认可归属且未被其他方案使用 | 消费候选，记录 `confirmed_turn_id`、`confirmed_files`、`approval_digest` 等，重置读取状态 |
| 预写判定 | 确认轮的新上下文已读，批准有效，目标非空且全部命中 | 任一目标不合规或补丁无法解析时拒绝整次编辑 |

### 候选方案格式

回复末尾给出唯一的 `agate-plan` JSON 围栏，围栏后另起一行提示用户确认。以下示例演示一项已明确的文档需求。

````markdown
[Plan] 更新命令示例，核对示例参数与当前命令定义。

```agate-plan
{"diagnosis":"not_applicable","files":["docs/CLI.md"]}
```
请回复‘执行’。
````

- 只接受 `diagnosis` 与非空 `files`。后者逐项列出相对仓库根目录的具体文件，可含待创建文件。越界路径、现有目录、符号链接路径不合规。多文件补丁和重命名要覆盖所有涉及的目标。
- 明确的需求改动用 `not_applicable`。根因已证实的故障用 `confirmed`，在方案之前每行写一项，使用 `现象与预期：`、`问题位置与证据：`、`因果解释：`、`不确定项：`、`方案依据：`，给出可核对的位置或日志。通过 [格式校验](../pkg/prompt/workflow.go) 仍需人工核实证据。
- 只读请求、`undiagnosed` 和 `hypothesis` 阶段不登记执行方案。`--set-diagnosis` 使用活跃且未消费的 `--request-id`，设置 `confirmed` 还需 `--evidence` 提供五项说明。更新诊断不会生成批准。
- 会话标识缺失会使工具预调用被拒绝。有效会话内只有结构化编辑进入文件范围判定。Shell、MCP、外部进程以及客户端未上报的操作不由该判定解析。

### 重投与旧会话

[本地存储](../pkg/prompt/native_store.go) 位于 Git 公共目录的 `agate/requests/v2/<host>/<workspace-hash>/`，按工作树和会话隔离。同一工作树的子目录共享根目录索引。锁在 Windows 使用 `LockFileEx`，Unix 使用 `Flock`。

[批准核对](../pkg/prompt/native_binding.go) 要求候选轮紧邻确认轮，候选请求仍能由会话、轮次和工作树复算，文件列表及顺序一致，候选摘要匹配。对仍有效的同一批准，重复投递可以返回已有上下文。不能把旧事件转给新候选。旧版记录缺少可验证的 `approval_digest` 时，重新提交任务、读取本轮上下文、登记方案、单独确认，最后读取确认轮的新文件。

## Git Hook 与验证对象

[双 Hook 安装器](../pkg/git/hook.go) 使用 Git 公共目录的 `custom-hooks`，设置仓库本地 `core.hooksPath` 后核对生效路径。`.agate_hooks_meta.json` 记录脚本摘要、安装时的程序位置、原配置、受管目录和代理条目。检查状态要区分文件存在、归属 Agate、符合当前模板以及执行条件。脚本先找 PATH 中的 `agate`，再用安装时记录的位置。

| 调用 | 对象和执行顺序 |
| --- | --- |
| `pre-commit` | 先运行保留的第三方钩子，再 `verify --staged`。固定暂存树，对比固定的 HEAD 树，首个提交以空树为基线。动态验证使用展开的快照 |
| `pre-push` | 先检查自动化权限，再解析标准输入中的引用更新。目标提交和新增历史去重后逐个 `verify --commit <oid>`，通过后再执行保留的第三方钩子 |
| `ci verify` | 对解析出的目标提交执行严格验证，生成可分享模式报告。目标解析失败时终止。基线选择见 [CI 的目标与基线](../contexts/context.md#ci-的目标与基线) |

推送检查优先枚举 `old..target`。新引用或旧对象不可用时，按指定远端已有跟踪历史排除，缺少跟踪引用时枚举目标可达历史。删除引用没有新增目标。解析目标或枚举失败会阻止推送。仅在明确授权自动代推时才可设置 `ALLOW_AUTOMATED_PUSH=1`，后续验证仍会执行。

### 验证状态

[静态检查](../pkg/guard/preflight.go) 覆盖私有文件、凭据、文件类型和大小、本机路径、残留标记、依赖目录及双地图。工作区、暂存区、历史提交分别使用自己的内容。非 Git 目录的 `--staged` 回退到全量检查。仅当变更非空且全部命中 [普通文档快路径](../contexts/context.md#phase-0-静态检查) 等条件时，才可自动省略动态验证。HTML、模板、夹具和构建清单不按普通文档处理。

[动态入口](../cmd/verify_detection.go) 优先项目验证脚本，再选配置命令，最后探测首个匹配框架。某入口执行失败后不会换下一个入口重试。多条配置命令按顺序运行，首个未通过的结果终止本次调度。

| 动态结果 | 非严格模式 | 严格模式 |
| --- | --- | --- |
| `passed` | 通过 | 通过 |
| `no_test_suite`、`no_toolchain` | 跳过 | 失败 |
| `failed`、`invalid_config`、`no_test_cases` | 失败 | 失败 |

脚本或配置命令要声明工具链不可用，需同时输出 `[SKIP:NO_TOOLCHAIN]` 并以 `3` 退出。自动探测的 pytest 返回 `5` 表示没有收集到用例。[执行器](../cmd/verify_runner.go) 的日志缓冲上限为 64 KiB，最多展示末尾 400 行，跳过标志另行检测。

[熔断计数](../cmd/verify_streak.go) 保存在 `.ai-memory/.verify_streak`，同目录的 `.verify_generation` 防止较早启动的成功验证清除后续失败。计数达到两次后需人工确认原因已经处理，再用 `--resume-after-break` 复验。通常静态与动态均须通过。只有非严格且确实无测试套件时，人工恢复才可凭完整静态通过解除熔断。空暂存、缺工具链或显式仅静态检查不能用于恢复。

## 报告与退出状态

[一般命令](../cmd/root.go) 退出码 `0` 表示按当前策略成功，`1` 表示运行错误、检查失败或状态冲突，`2` 通常表示用法错误。`--staged` 与 `--commit` 同用返回 `1`。原生 Hook 还要按宿主协议判断。动态子进程的退出码与 CLI 最终退出码分开处理。

[报告模板](../internal/templates/review.html.tpl) 在 HTML 中写入一个 `<meta name="agate-evidence">` 元素。`content` 由分号分隔的 `key=value` 组成。[读取方](../pkg/relay/relay.go) 先还原 HTML 实体，再拆分字段并按 URL 查询参数解码值。重复元数据、重复键、格式错误或解码失败会影响复用。

| 字段 | 读取方式 |
| --- | --- |
| `schema_version`、`tool_version`、`policy_digest` | 格式版本、实际工具版本、[验证策略摘要](../pkg/reporter/report.go)。摘要取合并后的 `Guard` 和 `Verify` 配置，序列化为 JSON 后计算 SHA-256 |
| `task`、`role`、`snapshot`、`verify_mode` | 接力时与任务、报告出具角色、工作区摘要、验证模式关联 |
| `static`、`dynamic`、`diff_status`、`diff_source` | 三项分别记录 `passed`、`failed`、`skipped` 或 `blocked`。`diff_source` 说明差异来源 |
| `overall_status` | `PASS` 表示三项通过且无其他失败，`PARTIAL` 表示检查或证据不完整，`FAIL` 表示检查失败、受阻或必要证据采集出错 |

`verify --report` 绑定本次验证，`FAIL` 使命令失败，严格模式还要求 `PASS`。`export` 单独采集静态审计与差异，不继承上次动态结果。自动化需要完整验收时，同时检查进程退出状态、目标与报告结论。

默认报告为 `.ai-memory/reviews/review-<timestamp>.html`。本地报告可能包含任务正文与代码。CI 可分享模式省略私有看板正文，遮盖敏感路径或内容，技术契约最多保留前 60 行，差异最多前 600 行。对外分享前仍需审阅。

## 任务接力

[`TASK.md` 看板](../pkg/relay/manifest.go) 使用文件头与 Markdown 正文。文件头以 `---` 分隔，字段逐行写为 `key: value`。正文记录已完成事项、进行中工作、下一步与暗坑。读看板不会取得租约。

| 字段 | 含义 |
| --- | --- |
| `task_id`、`title`、`status`、`revision`、`updated_at` | 任务身份、标题、状态、修订序号与更新时间 |
| `current_agent`、`current_role`、`next_agent`、`next_role` | 当前与指定接棒的执行者和角色。工作角色为 `dev`、`test`、`ops` |
| `last_verified_at`、`verify_mode`、`snapshot_digest` | 验证时间、模式与工作区摘要 |
| `receipt_html`、`receipt_digest` | 项目内正式报告路径与报告文件 SHA-256 |

### 正常流转

| 操作 | 条件与结果 |
| --- | --- |
| `claim` | 未归档且租约允许时认领，通常由 `TODO` 进入 `CLAIMED`。进行中续租保留 `IN_PROGRESS` 和已有角色 |
| `handover` | 从 `CLAIMED`、`IN_PROGRESS` 或 `BLOCKED` 交接。成功后写入接棒信息，释放租约，进入 `HANDOVER_READY` |
| `resume` | 从 `HANDOVER_READY` 或 `BLOCKED` 获取租约并进入 `IN_PROGRESS`。这两种状态下普通认领或接手均须检查指定接棒人和角色 |
| `done` | 已获准归档并满足身份与证据条件时，从可交接状态或 `HANDOVER_READY` 进入 `DONE`，释放租约。终态不可重新认领 |

[租约](../pkg/relay/lock.go) 位于 `.ai-memory/locks/task.lock`，默认有效期两小时，关联任务、工具、角色与会话。角色卡位于 `.ai-memory/sessions/active-role.md`。交接或归档在验证后重新核对看板版本、租约和工作区，`.pending-review-*.html` 属于临时文件。

### 证据复用

`reverified` 表示本次重新验证并取得完整证据。`partial` 表示静态与动态通过但其他证据不完整。`static_only` 只有静态通过证据。`skipped` 表示非运维角色跳过本次验证。`reused` 表示运维核对并沿用前序证据。单看 `DONE` 无法判断覆盖范围。

[接力实现](../pkg/relay/relay.go) 在 `ops` 使用 `--skip-verify` 时要求下列条件同时成立。

1. 前序报告在项目内，可读取，文件摘要与看板相同，元数据版本为 `2`。
2. 报告来自同一任务的 `test` 角色，看板与报告均为 `reverified`。三项状态均为 `passed`，综合结论为 `PASS`。
3. 工具版本、验证策略和重新计算的工作区摘要均匹配。快照要同时对应看板与报告。

快照覆盖 HEAD、公共 `info/exclude`、逻辑暂存索引、工作树中的未跟踪和被忽略文件、依赖目录及符号链接目标内容。跳过 `.git`、`.ai-memory` 目录及根目录的 `TASK.md`、`MEMORY.md`。任何一项复用条件不满足，都应重新验证，排查入口见 [故障排查](TROUBLESHOOTING.md)。
