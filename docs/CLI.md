# Agate 命令行参考

适用版本 **v0.8.0** · [文档索引](INDEX.md) · [安装与升级](INSTALL.md) · [配置](CONFIGURATION.md) · [故障排查](TROUBLESHOOTING.md)

建议在项目根目录运行。用 `agate --version`（`-v`）核对当前程序，用 `agate help <命令>` 或给任一级命令加 `--help`（`-h`）查看用法。下文的 `<名称>` 表示需要替换的参数，表格内的子命令均接在 `agate` 后。

## 按操作影响选择命令

| 目的 | 先只读查看 | 确认操作范围后再用 |
| --- | --- | --- |
| 核对工具和规则 | `detect`、`profile list`、`init --dry-run` | `profile add` 写配置，`init` 分发文件，可能建库及安装 Hook |
| 核对 Git 与原生 Hook | `isolate --dry-run`、`hook status`、`hook native status` | `isolate`、`hook install`、`hook uninstall`、`hook native rollback` 修改本机文件或 Git 设置 |
| 查看项目或窗口 | `scan`、`workspace plan`、`workspace apply --dry-run` | `scan --write` 和 `workspace apply` 写文件，`workspace restore` 清理视图，`workspace open` 还会启动客户端 |
| 理解请求或查看接力 | 普通 `prompt`、`task status` | 原生事件和诊断更新会记录状态。`task claim`、`task resume`、`task handover`、`task done` 都会写入 |
| 检查或交付证据 | 直接阅读已生成的报告 | `verify`、`ci verify`、交接和归档可执行项目脚本。`export` 写报告。`view` 可能先生成报告，再启动浏览器 |

`agate completion bash` 可把补全脚本输出到终端，也可选 `fish`、`powershell`、`zsh`。用 `--no-descriptions` 省略说明。生成输出不会自动修改 Shell 配置。

## 识别工具和初始化

```powershell
agate detect --explain
agate profile list
agate init -t codex --dry-run
```

- `detect` 分开显示编辑器（Editor）、实际执行者（Runner）和传输环境。`--explain` 列出线索和候选，`--json` 输出机器可读结果。仅安装了客户端或在其终端中操作，不能确定当前执行者。
- `profile list` 查看内置及已声明的自定义档案。`profile add <名称> --path <相对路径>` 新增或更新项目配置中的同名档案，`--global` 和 `--local` 分别写个人或本机配置，二者互斥。`--local` 还会检查跟踪状态并写入本地排除规则。详见[档案参数表](CONFIGURATION.md#自定义工具档案)。
- `init` 依次采用 `-t`（`--targets`）、`agent.targets`、唯一已知 Runner。仅当 Runner 未知时，才尝试唯一已知 Editor。冲突时请显式选择工具。已有规则入口仅作线索。

| `init` 选项 | 作用 |
| --- | --- |
| `-t cursor,codex` | 多个目标可用逗号分隔或重复 `-t`。`-t all` 包含自定义档案 |
| `--dry-run` | 预览目标、差异、冲突和装配计划，遇冲突可返回失败 |
| `--allow-tracked` | 允许更新计划涉及的已跟踪入口或原生配置，不改变 Git 跟踪状态 |
| `--no-git` | 跳过新建仓库。现有仓库仍可写入排除与 Git Hook |
| `--no-hook` | 跳过 Git Hook 安装。原生 Hook 单独控制 |
| `--native-hooks=auto` | 默认尝试匹配宿主、协议和版本。`off` 不装配，`require` 缺少必要证据时拒绝继续 |

去掉 `--dry-run` 后，初始化还会补齐缺失的工程骨架并处理本地隔离。各步骤可能部分成功，失败后重新预览并核对文件。只想预览规则时可用 `agate init -t codex --native-hooks=off --dry-run`。各工具可用能力见[兼容性说明](COMPATIBILITY.md)。

## 扫描和窗口视图

| 命令 | 行为 |
| --- | --- |
| `scan` | 读取当前目录的构建清单及当前目录、部分一级子目录的端口配置。输出是声明值，无法证明服务正在监听 |
| `scan -w` 或 `scan --write` | 更新 `MAP.md` 和 `contexts/context.md` 的自动生成区块，之后核对两份差异 |
| `workspace plan -t cursor,windsurf` | 预览要展示和隐藏的文件。`plan`、`apply` 依次采用 `-t/--targets`、配置、默认目标 `cursor,antigravity,windsurf` |
| `workspace apply` | 写入 `.ai-memory/workspaces/<目标>.code-workspace`。加 `--dry-run` 只预览，`-t all` 仍会跳过不适用的工具 |
| `workspace open <目标>` | 生成视图并启动单个客户端，支持 `cursor`、`antigravity`、`windsurf` |
| `workspace restore -t cursor` | 删除所选的未改动受管视图。省略 `-t/--targets` 会清理所有符合条件的视图 |

窗口过滤只改变展示。客户端仍可能读取隐藏的规则文件。

## Git 隔离和两类 Hook

- `isolate --dry-run` 核对本地排除、索引跟踪和忽略匹配。`isolate` 将缺少的默认项加入 Git 公共目录的 `info/exclude`，不修改团队 `.gitignore`，已跟踪文件仍受跟踪。
- `hook status` 检查生效目录、脚本、元数据和模板。`hook install` 写入 Git 双 Hook 并设置本地 `core.hooksPath`。`hook uninstall` 核验受管脚本后恢复原有脚本及配置。提交前检查暂存快照，推送前检查授权和相关提交，实际操作会触发验证及保留的第三方脚本。
- `hook native status` 盘点客户端配置。`4/4` 只表示四个计划事件的配置情况。`hook native rollback --host <宿主>` 移除可核实归属且未改动的受管条目，处理已跟踪配置另需 `--allow-tracked`。宿主可选 `cursor`、`claude`、`codex`、`windsurf`、`antigravity`。

## 请求定位和原生确认

```powershell
agate prompt "说明验证对象如何选择" -s cmd/verify.go --no-dirty --json
```

将示例路径换成当前项目内的文件或模块。`-s/--scope` 可重复或用逗号分隔。启用 `--no-dirty` 后仍采集 Git 快照，但不再利用未提交的变更推断目标或补选地图切片。`--json` 可省略。`explicit` 表示定位明确，`inferred_dirty` 表示根据变更推断，`unresolved` 表示缺少定位信息。这三种结果都不能证明故障根因。

| 模式 | 输入与影响 |
| --- | --- |
| `prompt --hook` | 未给位置参数时从标准输入读取文本或带指令的 JSON，输出编译结果 |
| `prompt --hook --host <宿主> --event <事件>` | 由客户端传入原生载荷，可能写入会话和请求状态，按协议返回决策。不可加 `--json` |
| `prompt --set-diagnosis <状态> --request-id <请求ID>` | 更新本工作树活跃、未消费的请求。可选 `hypothesis`、`confirmed`、`not_applicable`。`confirmed` 需通过 `--evidence` 提供五项诊断说明 |

在 0.8.0 中，`agate prompt --help` 对 `--host` 和 `--event` 的说明只列出 Cursor。实际已注册 `cursor`、`claude`、`codex`、`windsurf`、`antigravity` 五种宿主协议。各宿主的事件名、载荷和返回值不同，能处理事件也不代表客户端会自动安装或加载配置。详见[兼容性说明](COMPATIBILITY.md)。

原生编辑按轮次核验。助手成功读取本轮上下文后，在最终答复中给出诊断、唯一的 `agate-plan` 围栏、具体文件清单及确认提示。用户在同一会话单独回复“执行”，助手再读取确认轮的新上下文。预写时逐个核对目标，新增或改名涉及的路径也要在范围内。更新诊断本身不授予写权限。详见[事件和确认契约](../contexts/context.md#多宿主统一-native-hook-契约)。

## 验证对象和报告

`verify` 管理本地验证状态，可能运行目标项目的脚本、配置命令或测试套件。即使用了临时快照，脚本仍拥有当前账号权限。先检查目标代码及[验证入口](CONFIGURATION.md#验证命令的选择)。

| 命令或选项 | 对象和限制 |
| --- | --- |
| `verify` | 当前工作区。符合条件的纯文档改动可自动只做静态检查 |
| `verify --staged` | 冻结 Git 暂存树，按该快照读取配置和测试。空暂存通常部分完成，非 Git 目录回退全量检查 |
| `verify --commit <引用>` | 锁定一个提交并使用临时分离工作树。与 `--staged` 互斥 |
| `--strict` | 要求可运行的动态验证。显式 `--strict=true` 或 `--strict=false` 优先于本次 `verify` 读取的 `guard.strict` |
| `--static-only` | 只做 Phase 0，仍涉及状态管理。与启用的 `--strict` 或 `--skip-guard` 互斥，生效的严格配置也会阻止仅静态验证 |
| `--skip-guard` | 跳过 Phase 0，不能证明静态合规 |
| `--resume-after-break` | 连续失败触发熔断后，仅在人已确认修复时使用。仍须重新验证 |
| `--report` | 将本次验证和差异绑定到 HTML 报告。报告为 `FAIL` 时命令失败，严格模式还要求报告为 `PASS` |
| `ci verify --base <基线> --head <目标>` | 两个引用均可省略，由 CI 环境和 Git 历史推断。固定严格模式，生成可分享模式的脱敏报告。无效的显式引用会报错 |

`export` 单独采集静态审计和差异，默认写入 `.ai-memory/reviews/`。它不运行测试，也不继承上次动态结果。

- `export --staged` 从报告生成时的 Git 索引读取暂存变更、差异和技术契约。静态策略仍按工作区配置加载，报告还可能包含工作区的 `TASK.md` 正文。要固定暂存快照并执行验证，请用 `verify --staged --report`。
- `-o/--output <路径>` 可以写到项目外，**会替换已存在的目标文件**。请选择新路径，分享前检查任务记录和代码差异。`--open` 在生成后打开默认浏览器。
- `view` 从默认目录中按文件名排序，打开排在最后的 `review-*.html`。查找失败时会尝试先生成一份报告。

**自动化应同时检查退出码、报告对象与综合结论。** `0` 表示命令按自身策略完成，单独导出成功仍可能写出 `PARTIAL` 或 `FAIL`。`1` 常见于执行失败或状态冲突，`--staged` 与 `--commit` 同用也返回 `1`。`2` 通常是用法错误，Windsurf 预写拒绝也使用 `2`。报告 `PASS` 要求静态、动态和差异证据完整通过。`PARTIAL` 表示有跳过或证据不足。`FAIL` 要查失败或被阻断的项目。

## 任务接力

只有进入接力的任务才使用写入命令。先读 `TASK.md` 并运行 `agate task status`，核对任务、当前持有人、角色和下一步。接力仅自动采用唯一已知的 Runner，无法确定时用 `-a/--agent` 指定真实执行者。`--role` 指职责，可选 `dev`、`test` 或 `ops`。

| 子命令 | 参数与成功后的变化 |
| --- | --- |
| `task claim` | `-a/--agent`、`-r/--role`。取得租约，通常进入 `CLAIMED`，进行中续租保留状态 |
| `task handover` | `-a/--agent`、`--role`、`-t/--to`（默认 `any`）、`--next-role`（也可设 `any`）、`-n/--note`。正常执行验证，生成报告并释放租约，进入 `HANDOVER_READY` |
| `task resume` | `-a/--agent`、`-r/--role`。从 `HANDOVER_READY` 或 `BLOCKED` 接手，取得租约并进入 `IN_PROGRESS` |
| `task done` | `-a/--agent`、`-r/--role`、`-n/--note`。获准归档后验证、生成报告、释放租约，进入不可重新认领的 `DONE` |

`claim`、`handover`、`done` 的 `-f/--force` 可能覆盖他人的租约或改派。`handover`、`done` 的 `--skip-verify` 会跳过本轮自检，`ops` 仍须核实前序测试证据。验收时读 `verify_mode` 及正式报告，详见[接力证据](../contexts/context.md#交接证据与复用)。
