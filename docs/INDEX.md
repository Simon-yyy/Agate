# Agate 文档索引

[项目首页](../README.md) · [变更记录](CHANGELOG.md) · [故障排查](TROUBLESHOOTING.md)

适用范围为 **v0.8.0 工作区**，核对日期为 **2026-12-27**。首次接入先运行 `agate --version` 确认本机程序，再在项目中用 `agate init --dry-run` 预览。实机使用时还要核对客户端实际调用的 Hook 程序。

## 按任务查找

| 我想做什么 | 从这里读 | 重点核对 |
| --- | --- | --- |
| 安装、升级或卸载 | [安装指南](INSTALL.md) | 安装来源、摘要、既有脚本备份和回退步骤 |
| 首次接入一个项目 | [快速开始](../README.md) | 规则目标、预览差异、初始化写入和首次验证 |
| 决定使用哪些工具 | [宿主兼容性与验收清单](COMPATIBILITY.md) | 规则入口、事件适配器、自动装配和真实客户端证据 |
| 查命令、参数和副作用 | [命令行参考](CLI.md) | 只读操作、文件写入、验证范围及退出码 |
| 设置项目策略或验证脚本 | [配置指南](CONFIGURATION.md) | 配置优先级、Hook 开关和脚本选择顺序 |
| 处理初始化失败、编辑被拒或验证熔断 | [故障排查](TROUBLESHOOTING.md) | 先收集现场，再选择恢复步骤 |
| 了解架构与设计取舍 | [设计说明](DESIGN.md) | 系统边界、模块协作和未覆盖的场景 |
| 对接工具或解释报告 | [协议规范](SPEC.md) | 请求、事件、状态转换、证据和错误处理 |
| 对比版本 | [变更记录](CHANGELOG.md) | 区分工作区变更、本地验收和 Git 标签 |

## 阅读源码和维护文档

在源码仓库中先读 [项目地图](../MAP.md)，再读 [技术契约](../contexts/context.md)，随后按模块定位实现和测试。发行包读者如需打开源码、双地图或历史附件链接，请在相应版本的完整仓库中查阅。

- 用户操作变化时，同步首页、相应手册及版本记录。变更涉及协议和运行约束时，更新规范、技术契约和对应的代码引用。
- 修改内嵌模板后，用新构建在空项目验证生成结果。已有项目、全局规则副本和已安装的可执行文件要分别检查。
- 历史材料保留当时的结论。发现后续变化时，在现行手册或变更记录补充日期、适用版本及证据。私人交接记录、原始日志和未脱敏的本机报告放在发布目录之外。

## 审查与验收记录

| 日期 | 记录 | 适用范围 |
| --- | --- | --- |
| 2026-12-27 | [v0.8.0 重新打包](reviews/HarnessGate-v0.8.0-Upgrade-Verification-2026-12-26.html#build) | 四平台新旧归档的 SHA-256、内嵌模板、Windows 安装副本与严格自检结果 |
| 2026-12-27 | [符号链接专项补测](reviews/HarnessGate-v0.8.0-Upgrade-Verification-2026-12-26.html#symlink-retest) | Windows 原生环境和 Linux 虚拟机各执行三轮，每轮 3 项全部通过 |
| 2026-12-26 | [v0.8.0 本地升级验收](reviews/HarnessGate-v0.8.0-Upgrade-Verification-2026-12-26.html) | 升级当日的 Windows 全量测试、安装与 Git Hook 检查、Cursor 模拟事件回放 |
| 2026-12-18 | [项目代码审查](reviews/HarnessGate-Code-Review-2026-12-18.html) | 当日设计与源码对照。原行号仅供追溯，后续状态查阅变更记录 |

HTML 报告可下载后用浏览器离线阅读。外部参考资料和指向源码的链接仍需对应资源。

## 历史方案与会话复盘

下列清单保留决策过程。执行接入和验收时请使用上方现行手册。

- [2026-11-19 初始化与原生 Hook 会话复盘](archive/retrospectives/harnessgate-session-findings-2026-11-19.md) 记录当时的环境、问题复现和客户端试验。
- [2026-11-19 自动初始化与 Cursor 整改方案](archive/plans/harnessgate-auto-init-and-cursor-remediation-plan-2026-11-19.md) 记录多宿主接入的设计演进。仍需实机确认的事项见 [待验收项](COMPATIBILITY.md#保留的待验收项)。
- [2026-11-19 初始化和诊断实施清单](archive/plans/2026-11-19-harnessgate-init-and-diagnostics-implementation-plan.md) 已停用。复核当前实现请查阅协议规范。
- [2026-11-13 Windows 宿主识别方案](archive/plans/2026-11-13-windows-host-auto-detection.md) 记录早期识别策略与平台限制。
