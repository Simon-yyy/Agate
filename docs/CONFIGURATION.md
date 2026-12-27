# Agate 配置指南

适用版本 **v0.8.0** · [文档索引](INDEX.md) · [命令行参考](CLI.md) · [故障排查](TROUBLESHOOTING.md)

配置文件均可省略。只为某次初始化选择工具时，直接用 `agate init -t codex --dry-run`。团队希望每次采用相同目标时，再将默认值写进项目配置。

## 一个可预览的项目配置

将下例保存为目标项目的 `.agate/config.toml`。已有配置时合并到同名区块，避免重复定义键。

```toml
[agent]
targets = ["codex"]

[guard]
strict = false
todo = "warning"
absolute_path = "error"
large_file_mb = 5

[hooks]
install = true
```

在项目根目录运行以下只读命令。第一条核对档案是否能加载。第二条故意不传 `-t`，检查默认目标、配置文件来源与合并警告，同时避免尝试装配原生 Hook。

```powershell
agate profile list
agate init --dry-run --native-hooks=off
```

本机层没有另设目标时，预览应指向 `codex`，入口为 `AGENTS.md`。如已跟踪或受管标记冲突，计划仍可能被阻止。预览不能证明客户端已加载文件，也不运行验证命令。

Agate 使用 [逐行 TOML 解析器](../pkg/config/config.go)。区块标题单独一行，每行一个键值对，用双引号字符串、`true` 或 `false`、非负整数、单行字符串数组。引号外的 `#` 开始注释。避免单引号和跨行数组。未知键、重复键、互斥命令或不合规档案会使加载失败。

## 配置来源与顺序

| 先后顺序 | 来源 | 哪些命令会使用 |
| --- | --- | --- |
| 1 | `~/.agate/config.toml` | `init`、`detect`、`profile list`、窗口计划和接力写操作等读取默认个人文件，只合入 `agent.targets` 和工具档案。`verify` 和静态审计不自动加载此文件 |
| 1 的替代路径 | 环境变量 `AGATE_GLOBAL_CONFIG` 指向的文件 | 非空且非纯空白时取代默认个人文件。此时验证、静态审计也会加载，允许门禁、Hook 和验证命令参与合并 |
| 2 | `.agate/config.toml` | 项目共享配置。项目层可覆盖上层已声明的选项 |
| 3 | `.agate/config.local.toml` | 本机私有配置，按字段限制覆盖。使用前用 `agate isolate --dry-run` 核对实际忽略与跟踪状态 |

默认个人文件仍需通过语法及档案校验。排查不同终端结果不一致时，先在对应进程环境核对 `AGATE_GLOBAL_CONFIG`。指向含验证命令的文件前请确认来源可信。

**快照会改变实际读取的项目配置。** `verify --staged` 读取冻结的暂存树，`verify --commit <引用>` 读取锁定提交。仅在工作区修改的项目配置和尚未纳入快照的本机文件不会随之复制。显式指定的外部全局配置仍可能生效。

## 字段、默认值和覆盖

| 字段 | 取值与默认行为 | 本机层合并方式 |
| --- | --- | --- |
| `agent.targets` | 工具名数组。无有效目标时 `init` 才尝试检测，窗口命令另有默认列表 | 整组替换，空数组清空上层选择 |
| `agent.profiles.<名称>` | 同名自定义档案使用后出现的完整定义 | 按名称替换整份档案，每层都应独立有效 |
| `guard.strict` | 默认 `false`。启用后缺少测试套件或工具链也会失败 | 已为 `true` 时不接受 `false` |
| `guard.todo` | 默认为 `warning`，控制待办项检查等级 | 只能保持或提高有效等级 |
| `guard.absolute_path` | 默认为 `error`，控制本机绝对路径检查等级 | 只能保持或提高有效等级 |
| `guard.large_file_mb` | 正整数按 MiB 计，未设或为 `0` 时采用 5 MiB | 直接覆盖，可以增大或减小 |
| `hooks.install` | 默认 `true`，控制初始化时的 Git Hook 安装 | 已为 `true` 时不接受 `false` |
| `verify.command`、`verify.commands` | 单条命令或有序命令数组。同层只能选一个 | 仅在前面各层均无有效命令时补充 |

检查等级从低到高为 `off`、`warning`、`error`，别名 `ignore` 等同 `off`，`warn` 等同 `warning`。本机层尝试降低受限策略或替换既有验证命令时，加载器保留原值并记录警告。

例如上面的项目配置再叠加以下 `.agate/config.local.toml`，有效目标改为 `cursor`，待办项从警告升为错误，大文件阈值变为 8 MiB。其余字段沿用项目值。

```toml
[agent]
targets = ["cursor"]

[guard]
todo = "error"
large_file_mb = 8
```

执行 `agate init --dry-run --native-hooks=off`，核对加载路径、目标和策略提示。显式 `-t` 优先于合并后的目标。`init --no-hook` 可单次跳过 Git Hook 安装，原生装配使用 `--native-hooks` 单独选择。修改配置不会卸载已经存在的脚本。

## 自定义工具档案

下例假设已确认示例编辑器的入口及适用版本。独立使用时可把整段放入项目配置。若合并到上面的示例，请修改已有的 `targets`，再新增档案区块。

```toml
[agent]
targets = ["example-tool"]

[agent.profiles.example-tool]
path = ".example-tool/rules/agate.mdc"
format = "frontmatter-md"
confirmed = true
source = "示例编辑器的项目规则说明"
version = "1.0"
reads = ["AGENTS.md"]
env_keys = ["EXAMPLE_TOOL_SESSION"]
term_programs = ["example-ide"]
process_names = ["example-ide.exe"]
```

用 `agate profile list` 查看档案及其来源，再用 `agate init -t example-tool --native-hooks=off --dry-run` 检查目标路径。此操作只证明工具档案被识别。客户端会否读取规则需另行验证。新增档案不会注册新的原生事件协议。

也可以运行 `agate profile add example-tool --path .example-tool/rules/agate.mdc --format frontmatter-md --source "示例编辑器的项目规则说明" --version 1.0`。该命令写入或替换整个同名档案，自动写入 `confirmed = true`，不会顺带设置 `agent.targets`。默认写项目文件，`--local` 写本机文件，`--global` 写当前有效全局路径。后两项互斥。

| 档案键 | `profile add` 参数 | 要求 |
| --- | --- | --- |
| `path` | `--path` | 项目内正斜杠相对路径，支持 `.md`、`.mdc`、`.rules` 或以 `rules` 结尾的隐藏文件 |
| `format` | `--format` | 命令默认 `markdown`，管理正文区块。`frontmatter-md` 保留或生成 YAML 头，`pointer` 写寻路提示和规则摘要 |
| `confirmed`、`source`、`version` | 自动确认、`--source`、`--version` | 手写时三项必填，确认值须为 `true`，来源与适用版本均非空 |
| `frontmatter` | `--frontmatter` | 可选，仅在需要自定义 YAML 头时填写，换行用转义字符 `\n` |
| `reads` | `--reads` | 其他可能被读取的相对路径，仅用于提示重叠 |
| `env_keys`、`term_programs` | `--env`、`--term-program` | 环境变量名列表、`TERM_PROGRAM` 匹配子串列表。不要填写环境变量值 |
| `process_names` | `--process-name` | 祖先进程文件名列表，忽略大小写精确匹配，不含路径或通配符 |

档案名以小写英文字母开头，后续可用小写字母、数字、连字符，总长最多 64 个字符。避开 `all`、内置名称及其别名。规则路径不得越界、指向保留资产，或与其他入口在忽略大小写后相同或形成文件与目录冲突。具体限制见[档案校验](../pkg/agent/profile.go)。

## 验证命令的选择

动态阶段按以下顺序选择入口，已运行的入口失败时就停止。

1. **项目根目录脚本**。Windows 依次检查 `verify.cmd`、`verify.bat` 和可用 Bash 下的 `verify.sh`。Linux 和 macOS 检测到 `verify.sh` 就会尝试直接执行 `./verify.sh`。缺少执行权限时验证失败，不会转去执行配置命令。本仓库自带脚本，通常优先于 TOML。
2. **配置命令**。Windows 使用 `cmd.exe /c`，其他平台使用 `sh -c`。数组按顺序执行，任一命令未通过即停止。
3. **自动探测**。依次检查 Maven、Gradle、npm、Go、Rust、Python、.NET、PHP，采用首个匹配的框架。多框架项目可用脚本或命令数组明确覆盖范围。

项目脚本或配置命令如果要向 Agate 报告工具链缺失，须同时输出 `[SKIP:NO_TOOLCHAIN]` 并以退出码 `3` 结束。单独返回 `3` 会按命令失败处理。严格模式下，即便正确报告了工具链缺失，验证仍会失败。

例如在没有优先脚本的 Go 项目中，可追加以下区块。只跑一条命令时用 `command = "go test ./..."` 替换整行 `commands`。命令和各数组元素均不得为空。

```toml
[verify]
commands = ["go vet ./...", "go test ./..."]
```

先预览以排除配置错误。已确认允许执行项目代码后，运行 `agate verify --strict --report`，核对实际选择的入口、每条命令结果及报告。`verify` 未传严格选项时采用合并后的 `guard.strict`，显式的 `--strict` 或 `--strict=false` 优先，只影响本次调用。`ci verify` 固定启用严格模式。

## 规则正文单独查找

`init` 按运行账号的家目录依次查找 `~/.agate/rules.md`、`~/.config/agate/rules.md`、`~/my_skills/SKILL.md`、`~/.gemini/config/SKILL.md`。首个命中但不可读或为空时会报错。全部缺失时才使用二进制内嵌的[通用规约](../internal/templates/SKILL.md)。调整 `AGATE_GLOBAL_CONFIG` 只改变配置文件来源。升级后规则未变时，请同时核对正文和当前程序版本。
