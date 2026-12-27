# Agate 故障排查

适用版本 **v0.8.0** · [文档索引](INDEX.md) · [命令行参考](CLI.md) · [配置指南](CONFIGURATION.md) · [兼容性说明](COMPATIBILITY.md)

先记录出错命令、退出码、第一条错误和执行目录。下面的检查命令适用于 PowerShell，按现象选择即可。涉及写入、运行项目代码、打开客户端或接力流转的修复和复验，应在已获授权的范围内进行。

## 同一命令在不同终端表现不同

```powershell
Get-Command agate -All | Select-Object CommandType, Source
agate --version
git rev-parse --show-toplevel
git rev-parse --git-common-dir
Get-Item Env:AGATE_GLOBAL_CONFIG -ErrorAction SilentlyContinue
```

核对实际命中的程序、工作树和全局配置路径。Git 命令只适用于已有仓库。客户端进程可能仍沿用启动时的 PATH，Git Hook 也优先查 PATH，之后才尝试安装时记录的程序。仓库里的版本号不能证明这些进程在用同一个二进制。

按[安装与升级指南](INSTALL.md)核对选用的程序。重新打开受影响的终端或客户端，再从原入口检查版本和原命令的 `--help`。反馈问题时仅保留必要的脱敏路径，不要粘贴完整环境变量、会话或报告正文。

## 工具识别错误或初始化选错目标

```powershell
agate detect --explain
agate profile list
agate init --dry-run
```

| 观察结果 | 处理与复验 |
| --- | --- |
| 编辑器正确，默认工具不同 | 先查 `agent.targets` 和 Runner。唯一已知 Runner 优先于 Editor。用 `agate init -t codex --dry-run` 显式预览，确认路径后再决定是否修改默认目标 |
| `unknown` 或 `ambiguous` | 区分“证据不足”和“候选冲突”。检查远程会话与工具指纹。`TERM_PROGRAM=vscode`、PATH 和已有规则文件都不足以证明身份。复查 `detect --explain` 的候选来源 |
| `task` 要求提供 `--agent` | 接力只自动采用唯一已知 Runner。先查看 `agate task status` 的持有人和接棒人，再在获准的写操作中显式指定真实执行者与角色 |
| 加载配置失败或档案重名 | 按错误中的路径与行号核对三层文件。先纠正重复键、非法值或与内置工具冲突的名称及路径，同时更新 `targets`。再用 `profile list` 和 `init --dry-run` 复查 |

## 初始化冲突或规则没有更新

1. **计划指向已跟踪文件**。用 `git ls-files -- AGENTS.md` 核对示例入口，再检查 `git diff -- AGENTS.md` 与 `git diff --cached -- AGENTS.md`。确实允许修改时，先用 `agate init -t codex --allow-tracked --dry-run` 查看完整计划。该选项不会自动取消跟踪。
2. **受管标记重复、缺失或摘要不一致**。对照版本历史和备份，分别核对手写内容、受管区块和声明摘要。保留手写内容，解决冲突后重新预览。初始化后段失败时前面的文件可能已经写入，先看已落地内容。
3. **升级后正文仍旧**。按[规则正文查找顺序](CONFIGURATION.md#规则正文单独查找)检查实际运行账号的个人规约。首个匹配文件为空或不可读会中断初始化。修正目标来源后重新预览，更新后核对实际正文与客户端读取结果。

## 原生 Hook 被跳过或显示 4/4 却不能编辑

```powershell
agate detect --explain
agate init -t cursor --native-hooks=auto --dry-run
agate hook native status
```

将 `cursor` 换成实际目标。若计划跳过装配，先核对宿主匹配和版本条件。v0.8.0 只有 Cursor 可凭当前 Windows 读取器取得的匹配程序版本通过自动装配的版本检查。其余四种已有适配器的宿主未登记正式支持版本。`require` 会在条件不足时失败。仅需规则分发时可预览 `--native-hooks=off`。

**配置完整后仍需核对客户端事件。** 在同一工作树、同一会话按顺序定位中断点。

| 停在哪一步 | 检查与恢复 |
| --- | --- |
| 客户端无响应 | 检查实际加载的项目配置、客户端日志、工作目录和能否找到 `agate`。核对[对应宿主的事件名](../contexts/context.md#多宿主统一-native-hook-契约)与返回字段 |
| 无上下文或未登记读取 | 确认收到用户请求、会话标识有效，助手成功读取本轮指定文件，读取后事件记录了 `observed_read` 及正确路径。旧文件或仅收到提示均不够 |
| 方案无法确认 | 检查本轮最终回复是否包含唯一 `agate-plan` 围栏、精确相对文件列表和确认提示。故障修复需说明现象与预期、位置与证据、因果解释、不确定项、方案依据。`hypothesis` 仅用于排查 |
| 已回复“执行”仍拒绝 | 确认用户在同一会话单独确认当前方案，随后成功读取确认轮的新上下文。逐一核对补丁涉及的路径、重命名双方与方案文件。范围改变时重新列出方案并确认 |
| 提示旧版授权摘要缺失、轮次过期或确认已消费 | 重新陈述任务，读取新上下文，登记当前方案后再独立确认并读取新文件。不要重放旧事件或反复发送旧确认 |

复验应分别观察客户端加载、消息到达、预写决策与实际文件变化。`hook native status` 只能证明配置盘点结果。执行回退前核对宿主、受管摘要、备份和跟踪状态，`hook native rollback --host <宿主>` 会修改配置。

## 已隔离却仍能看见私有文件

例如，先在普通目录中用 `init --no-git` 生成看板和记忆文件，再用 Git 建仓。此时尚未写入仓库的本地排除规则，报告可能将 `TASK.md`、`MEMORY.md` 列为“私有文件泄露”。这项检查关注文件能否被 Git 收录。是否已经提交或对外发送，须另查索引及历史记录。

```powershell
agate isolate --dry-run
git ls-files -- TASK.md MEMORY.md .agate/config.local.toml
git check-ignore -v --no-index TASK.md MEMORY.md .agate/config.local.toml
```

- `ls-files` 有输出说明文件已跟踪。即使 `check-ignore --no-index` 找到匹配规则，索引仍可保留它。先评估是否有敏感内容和历史暴露，单独决定如何处理跟踪状态。
- 文件未跟踪且缺少本地规则时，可获准后运行 `agate isolate`。已有规则仍未匹配时检查更近的排除或反向规则。目录和通配符预览只检查代表路径，应换成实际文件复验。
- 补齐规则后重新执行上面的命令。私有文件应没有跟踪记录，且能定位到实际生效的忽略规则。只需补齐默认排除项时，无需重新初始化、删除看板或重写记忆。

## Git Hook 未生效、过期或推送被拦截

```powershell
agate hook status
git config --show-scope --get core.hooksPath
git diff --cached --name-status
```

核查生效目录、脚本归属、元数据、摘要与执行条件。未设置 `core.hooksPath` 时第二条命令可能没有输出。更高优先级配置、旧模板和手动替换脚本需要分别处理。先核对并保留第三方脚本，确认允许修改后再用 `agate hook install` 更新。复查 `hook status` 及生效目录。

提交前先执行保留的第三方脚本，之后再验暂存树。推送前会检查自动化授权和新增历史，失败可能来自较早的提交。按日志中的提交号用 `git show --stat <提交号>` 定位。获准运行项目代码后，可用 `agate verify --commit <提交号> --report` 单独复验。无需通过实际提交或推送测试配置。

## 工作区验证通过，暂存、提交或 CI 失败

```powershell
git diff --name-status
git diff --cached --name-status
git ls-files --stage -- .agate/config.toml verify.cmd verify.bat verify.sh
git rev-parse HEAD
```

先确认仓库已有提交，再使用最后一条命令。依次核对以下差异。

- **对象**。`git diff` 查看未暂存差异，`git diff --cached` 查看暂存差异。按需用 `git show :文件路径` 与 `git show HEAD:文件路径` 比对目标内容，避免输出敏感配置。暂存树和历史提交可能缺少工作区独有的配置、依赖或脚本。
- **范围**。CI 检查实际锁定的目标与比较基线，可能包含合并结果。核对日志、事件和本地历史是否具备相应对象。无效的显式引用应修正，不能用当前工作区结果代替。
- **策略**。CI 固定严格。普通 `verify` 的显式 `--strict` 或 `--strict=false` 优先于配置。严格模式不允许只做静态检查。`--static-only` 与启用的 `--strict` 或 `--skip-guard` 同用属于参数冲突。

解决差异后，用原目标对应的 `verify --staged --report`、`verify --commit <引用> --report` 或 `ci verify --base <基线> --head <目标>` 复验。后两种使用提交快照，只有工作区中的修改不会进入验证对象。

## 动态检查没跑或发生熔断

| 现象 | 检查、处理和复验 |
| --- | --- |
| 动态阶段未运行 | 检查 `--static-only`、空暂存及[纯文档快路径](../contexts/context.md#phase-0-静态检查)。空暂存可能连静态检查也一起跳过。HTML、内嵌模板等不会自动命中普通文档快路径。需要工作区动态证据时，在获准后用 `agate verify --strict --report` |
| 配置命令没运行 | 检查[入口优先级](CONFIGURATION.md#验证命令的选择)。项目脚本优先，多个配置命令遇到首个未通过结果即停止。复查日志中的实际入口 |
| `no_test_suite` 或 `no_toolchain` | 前者检查有无可发现的套件，后者检查对应进程的工具链和 PATH。非严格时可能跳过，严格时失败。提供有效入口或补齐环境后以相同目标复验 |
| `invalid_config`、`no_test_cases` 或 `failed` | 依次检查配置、测试是否被收集、最先失败的命令和日志。三者均须处理，即使未开启严格模式 |
| 连续两次失败被阻止 | 停止盲目重试，保留原始错误和 `.ai-memory/.verify_streak`，由人工确认修复后再运行 `agate verify --resume-after-break --report`，查看本轮检查与恢复结果 |

通常只有静态和动态都通过才能解除熔断。例外是非严格项目确实没有测试套件，且人工恢复时完整通过静态检查。空暂存、仅静态、跳过静态或工具链缺失都无法解除。

## 命令返回 0，报告却是 PARTIAL 或 FAIL

先核对报告生成时间、验证对象、静态、动态和差异三项结果。`agate export` 只导出本次审计与差异。`agate view` 会打开浏览器，查找不到正式报告时还会尝试生成新文件。它按文件名选择报告，修改时间不会改变选择顺序。只想核对已有报告时，可按文件名倒序列出，先看第一份。

```powershell
Get-ChildItem .ai-memory/reviews -File -Filter 'review-*.html' | Sort-Object Name -Descending
```

`PARTIAL` 常见于只做静态检查、动态跳过或无法取得完整差异。`FAIL` 要检查失败、阻断、差异采集及契约读取错误。需要完整证据时用带 `--report` 的原目标验证命令，核对本次输出路径和综合结论。`.pending-review-*.html` 是接力中的临时文件。对外分享前检查本地报告是否包含私有任务或代码片段。

## 接力被拒或运维无法复用报告

先读 `TASK.md` 和 `agate task status`，核对任务 ID、状态、租约持有人、接棒对象、角色及报告路径。`task resume` 会接管任务，仅适用于 `HANDOVER_READY` 或 `BLOCKED`。租约冲突时先联系原持有人确认交接，避免直接用 `--force` 覆盖。已归档的 `DONE` 不能重新认领。

运维复用要求同一任务的 `test` 角色产出 `reverified`、`PASS` 的正式报告。报告摘要、格式版本、验证策略、工具版本及当前工作区摘要均须匹配。报告被移动、工作区改变、策略升级或前序证据不完整时，先恢复可核验的原报告或重新验证。重新导出 HTML 无法补齐测试证据。

复验时检查 `verify_mode`。`reverified` 表示本次完整复验，`reused` 表示复用前序证据，`partial`、`static_only`、`skipped` 均不能证明本次完成全部检查。详见[接力证据要求](../contexts/context.md#交接证据与复用)。

## 扫描端口不符或窗口视图冲突

`agate scan` 显示配置声明。核对当前目录、一级子目录和实际生效的配置文件，再单独核对运行环境中的端口。需要更新地图时用 `agate scan --write`，随后复核两份地图的差异。

窗口问题先用 `agate workspace plan -t cursor` 核对目标。已有自建或手改视图时，先保留其内容并核对受管标记、目标名与摘要。解决冲突后用 `agate workspace apply -t cursor --dry-run` 预览。`workspace restore` 省略目标会清理全部符合条件的受管视图，`workspace open` 则会写视图并启动客户端。
