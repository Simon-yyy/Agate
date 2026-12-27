# Agate 宿主兼容性与验收清单

[文档索引](INDEX.md) · [接入项目](../README.md) · [命令参考](CLI.md) · [技术契约](../contexts/context.md#多宿主统一-native-hook-契约)

**核对基线为 2026-12-27 的 v0.8.0 工作区。** 13 个内置目标可分发规则，5 个具有原生事件适配器。当前自动装配的版本条件只有 Windows 上能读到匹配进程产品版本的 Cursor 可以满足。客户端实际能否触发、交付上下文并拦截越界编辑，需要逐版本验收。

## 接入前先看哪一列

- **规则入口**由 `-t` 或目标解析选定，表示 Agate 能写入的文件。须在实际客户端检查加载和优先级。
- **原生事件配置**列出已有适配器使用的文件。即使适配器存在，初始化仍会核对检测到的宿主、版本和已有配置。
- **自动装配**描述当前默认 `--native-hooks=auto` 的能力上限。`off` 跳过原生装配，`require` 在条件不足时报告错误。已有配置冲突可能使初始化失败。

| 目标 | 规则入口 | 原生事件配置 | 自动装配 |
| --- | --- | --- | --- |
| `cursor` | `.cursorrules` | `.cursor/hooks.json` | Windows 匹配进程且产品版本非空时可进入合并检查 |
| `antigravity` | `.gemini/GEMINI.md` | `.agents/hooks.json` | 尚无登记版本 |
| `claude` | `CLAUDE.md` | `.claude/settings.json` | 尚无登记版本 |
| `codex` | `AGENTS.md` 的受管区块 | `.codex/hooks.json` | 尚无登记版本 |
| `windsurf` | `.windsurfrules` | `.windsurf/hooks.json` | 尚无登记版本 |
| `copilot` | `.github/copilot-instructions.md` | 无 | 不支持 |
| `trae` | `.trae/rules/agate.mdc` | 无 | 不支持 |
| `opencode` | `.opencode/instructions.md` | 无 | 不支持 |
| `qwen-code` | `QWEN.md` | 无 | 不支持 |
| `cline` | `.cline/rules/agate.md` | 无 | 不支持 |
| `kiro` | `.kiro/steering/agate.md` | 无 | 不支持 |
| `antigravity-cli` | `.gemini/GEMINI.md`，与 IDE 共用 | 无 | 不支持 |
| `gemini-cli` | `GEMINI.md` | 无 | 不支持 |

`无` 表示 Agate 目前没有为该目标提供原生适配器。用户自定义档案可扩充规则入口。核对实现时参见 [内置档案](../pkg/agent/profile.go)、[运行环境判定](../pkg/agent/native_runtime.go)、[装配计划](../pkg/adapter/native_plan.go) 和 [事件注册](../pkg/prompt/native_hook.go)。

## 如何判断本机可用性

在目标客户端打开项目，在对应工作区内执行下列只读检查。下例以 Cursor 为目标。

```sh
agate --version
agate detect --explain
agate init -t cursor --native-hooks=auto --dry-run
agate hook native status
```

1. 区分编辑器、执行者和传输环境。通过 SSH 进入终端无法单独证明编辑器身份。手动 `-t cursor` 指定规则目标，不会提供进程版本。
2. 预览中若跳过原生装配，核对宿主、可执行文件和版本。版本来自已匹配的编辑器进程。环境变量、目录名和安装记录均无法替代该版本证据。
3. `status` 的 `4/4` 只说明四个事件的配置情况。核对命令指向的文件及其摘要，尤其注意项目专用 Hook 程序与终端里的 `agate` 可能不同。发现重复、手改或归属不明的配置时先比较备份，见 [故障排查](TROUBLESHOOTING.md)。
4. 在已获授权的隔离示例项目中，通过客户端原生工具验证两轮交付。先读取地图和本轮上下文，登记仅含示例文件的方案。确认前的写入应被拒绝。单独回复“执行”，读取确认轮新上下文，检查范围内编辑成功且越界文件保持不变。保留客户端版本、程序摘要、事件及文件前后状态。

原生门禁检查宿主上报的结构化编辑。在有效会话中，Shell、MCP 等非编辑工具不参与文件范围判定。规则文件的展示、索引、加载、事件拦截和实际文件变化要分别核对。

## 已有记录及其适用范围

| 时间 | 证据 | 仍需验证 |
| --- | --- | --- |
| 2026-11，Windows Cursor 3.30.14 | [历史会话记录](archive/retrospectives/harnessgate-session-findings-2026-11-19.md#8-cursor-真实会话验收) 记录独立项目及早期专用 Hook 的原生读取和编辑结果 | v0.8.0 实际加载的程序和完整两轮流程 |
| 2026-11-24，Windows Antigravity IDE 2.8.0 | [当时的手工配置记录](../contexts/context.md#antigravity-ide-原生-hook) 覆盖方案登记、独立确认、范围内放行及越界拒绝 | 当前构建的自动装配、主动停止事件与客户端复验 |
| 2026-12-26，Windows 本地 v0.8.0 | [升级验收报告](reviews/HarnessGate-v0.8.0-Upgrade-Verification-2026-12-26.html) 记录配置检查和 Cursor 模拟事件回放 | 真实客户端端到端运行、其他操作系统和远端环境 |

Claude Code、Codex 和 Windsurf 可在源码中核对事件协议。当前留档不足以确认这三个客户端按上述矩阵完成了实机验收。其他八个目标仅列规则分发能力。

## 保留的待验收项

旧方案中的编号供追溯。以下事项须取得对应环境的证据后才能关闭。

| 编号 | 所需环境和检查 | 验收依据 |
| --- | --- | --- |
| A-02 | 真实 SSH 远端，分别检查存在与缺少宿主专属线索的场景 | 身份判定可解释，单独的传输线索不会选定客户端 |
| A-11 | 无特权容器、进程已退出、父进程不可读或采集受限 | 记录实际降级结果，不申请提权或扩大扫描范围 |
| A-18 | 本地源码、构建产物、已装程序和远端程序 | 逐项记录版本、文件摘要、运行平台与测试结果，标明不同产物 |
| V-04 | 多宿主及不同角色组合 | 分别验证规则展示、索引和实际加载，排除互相冲突的指令 |
| V-09 | 启用独立工作区或多个 worktree 时 | 核对未提交改动、规则集、任务与报告同步及锁作用域。窗口过滤和 worktree 均不提供访问隔离 |
