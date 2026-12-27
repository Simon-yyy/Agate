# Agate (Agent Gate)

[![Go Version](https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go)](https://go.dev/)
[![Latest Release](https://img.shields.io/github/v/release/Simon-yyy/Agate?color=blue&logo=github)](https://github.com/Simon-yyy/Agate/releases)
[![Release](https://github.com/Simon-yyy/Agate/actions/workflows/release.yml/badge.svg)](https://github.com/Simon-yyy/Agate/actions/workflows/release.yml)
[![License](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)](docs/INSTALL.md)

Agate 是为 AI 编程协作设计的本地命令行工具。它把同一份项目规约分发给不同助手，用 Git 本地排除规则减少私有文件误入提交的机会，并把改动、测试结果和交接记录整理成可复核的 HTML 报告。

例如，你用 Cursor 修改功能，同事用 Codex 复查。两边可以共用项目地图和技术契约，各自保留工具入口。提交前可以检查实际暂存的内容，交接时可以看到哪些测试运行过、哪些跳过了。

[安装、升级与卸载](docs/INSTALL.md) · [文档索引](docs/INDEX.md) · [命令参考](docs/CLI.md) · [版本记录](docs/CHANGELOG.md)

本文对应源码版本 **0.8.0**。页首 Release 徽章反映 GitHub 上的发布情况。请用 `agate --version` 核对本机实际运行的版本。

## 第一次接入项目

### 1. 安装并预览

按[安装指南](docs/INSTALL.md)选择二进制包或从源码构建。Agate 本身是单个可执行文件。Git 集成需要 Git，Git Hook 使用 Bash，运行测试还需要项目自己的工具链。

进入**要接入的项目根目录**。以 Cursor 为例，先运行以下只读命令。

```sh
agate --version
agate detect --explain
agate profile list
agate init -t cursor --dry-run
```

查看检测到的执行助手与编辑器、规约来源、计划写入的文件、跟踪状态和原生 Hook 提示。使用 Codex 时将 `-t cursor` 换成 `-t codex`。需要同时分发时用 `-t cursor,codex`。已有规则文件只会作为线索，身份不明确时请显式选择目标。

### 2. 确认写入范围

正式初始化会更新选定工具的受管规则，按条件合并客户端 Hook 配置，补齐 `.ignore`、`MAP.md`、`contexts/context.md`、`TASK.md` 和 `MEMORY.md`。普通目录可能自动执行 `git init`。在 Git 仓库内还会更新本地排除项，并按策略安装 `pre-commit` 和 `pre-push`。

在已有项目中，先保留原配置和本地修改。遇到冲突时检查预览中的文件，再按[排障指南](docs/TROUBLESHOOTING.md)处理。确认接受上述写入后执行以下命令。

```sh
agate init -t cursor
agate hook status
agate hook native status
git status --short
```

如果只需要分发规则和生成项目文档，可在初始化时同时指定 `--no-git --no-hook --native-hooks=off`。已有仓库仍会更新私有排除项。想完全避免写入，请保留 `--dry-run`。

如果当时没有 Git 仓库，后来才执行 `git init`，请在首次暂存前运行 `agate isolate --dry-run`，确认 `TASK.md`、`MEMORY.md` 等本机文件已被排除。缺少规则时按[私有文件排查步骤](docs/TROUBLESHOOTING.md#已隔离却仍能看见私有文件)处理。

### 3. 验证一次改动

先根据项目现状补充两份地图。用 `MAP.md` 说明模块入口和职责，用 `contexts/context.md` 说明技术约束、测试方式和故障处理。`agate scan` 可预览部分技术栈与端口声明。

确认信任当前项目的脚本和验证命令后，执行严格检查。

```sh
agate verify --strict --report
```

在终端输出的路径打开 HTML 报告。检查验证对象、静态审计、动态测试和差异范围。`PASS` 表示本次检查通过且证据完整，`PARTIAL` 表示有环节未执行或信息不完整，`FAIL` 表示检查失败或被阻止。严格模式下，缺少测试套件或工具链也会失败。

非严格模式下，普通文档改动可用 `agate verify --static-only` 检查。它跳过动态测试，仍可能更新本地验证状态。若项目启用了 `guard.strict = true`，请使用上面的严格检查命令。仅做静态检查会被严格策略拒绝并计入连续失败。**退出码为 0 不能单独证明所有测试均已通过。**

## 日常使用

| 需要做什么 | 从哪里开始 |
| --- | --- |
| 让新工具沿用团队规约 | `agate profile list` 查看内置与自定义档案，按[配置指南](docs/CONFIGURATION.md)指定项目默认目标 |
| 减少本地文件误提交 | `agate isolate --dry-run` 预览 Git 私有排除项。已跟踪文件仍由 Git 跟踪 |
| 在多个编辑器间切换 | `agate workspace plan -t cursor,windsurf` 预览窗口视图。隐藏文件只影响展示 |
| 在改动前整理需求 | `agate prompt "检查项目说明" -s README.md` 指定上下文范围，查看任务、地图和文件线索 |
| 复查提交内容 | `agate verify --staged --report` 检查暂存快照。已安装的 Git Hook 还会在推送前按提交验证新增历史 |
| 分享改动或交接任务 | `agate export` 只导出报告，不运行测试。`agate task status` 查看接力状态。外发前请检查差异和日志中的私有内容 |
| 接入自动化检查 | 先读[命令参考](docs/CLI.md)中的 `agate ci verify`，确认流水线的提交范围、环境和报告保存位置 |

## 哪些约束会实际生效

- **助手规约**　当前内置 13 个规则目标。规则写入成功后，仍需在实际客户端确认入口被读取。Git 排除、窗口隐藏和助手读写权限各自独立。
- **原生 Hook**　已实现 Cursor、Codex、Claude Code、Antigravity IDE 和 Windsurf 的事件适配。自动安装还需要宿主和版本证据，目前只有 Windows 上符合条件的 Cursor 可通过版本检查。配置显示 `4/4` 后还需验证真实事件。原生流程检查可识别的结构化编辑，无法覆盖任意 Shell 写入。详见[兼容性说明](docs/COMPATIBILITY.md)。
- **Git 与测试**　本地 Hook 在 Git 调用时运行。团队需要统一执行检查时，应同时配置 CI。混合技术栈项目建议显式列出各项验证命令，自动探测只选择首个匹配的框架。

## 进一步阅读

[设计初衷与取舍](docs/DESIGN.md) · [行为规范](docs/SPEC.md) · [项目地图](MAP.md) · [技术契约](contexts/context.md) · [MIT 许可证](LICENSE)
