package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agate/internal/templates"
	"agate/pkg/adapter"
	agentinfo "agate/pkg/agent"
	"agate/pkg/config"
	"agate/pkg/git"
	"agate/pkg/harness"

	"github.com/spf13/cobra"
)

// newInitCommand 让测试通过与用户相同的命令入口，并隔离各实例的参数状态。
func newInitCommand() *cobra.Command {
	return newInitCommandWithInspector(nil)
}

// newInitCommandWithInspector 注入祖先进程采集器。生产入口传入 nil，使用平台默认采集。
func newInitCommandWithInspector(inspector agentinfo.ProcessInspector) *cobra.Command {
	var targets []string
	var noHook, dryRun, allowTracked, noGit bool
	var nativeHooksMode string
	command := &cobra.Command{
		Use:   "init",
		Short: "为当前项目挂载 agate 护栏体系",
		Long: `预览并安全装配工程护栏：
- 解析内置工具及 .agate/config.toml 中声明的 Markdown 工具档案；
- 展示规则分发计划、已有入口和可能的重叠读取；
- 通过受管区块保留用户内容，已跟踪文件需要 --allow-tracked；
- 生成地图、任务看板；目录还不是 Git 仓库时执行 git init，再按项目策略安装 Git 门禁。
- 家目录和文件系统根目录不自动建库。--no-git 跳过建库；目录已是仓库时仍写入排除并安装门禁。
--dry-run 只预览，不生成文件、不修改 Git 配置。规则落盘不表示客户端已加载。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			defer func() {
				targets = nil
				noHook, dryRun, allowTracked, noGit = false, false, false, false
				nativeHooksMode = "auto"
			}()
			origPwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("获取当前工作目录失败: %w", err)
			}
			pwd, err := resolveProjectRoot()
			if err != nil {
				return err
			}
			if pwd != origPwd {
				if err := os.Chdir(pwd); err != nil {
					return fmt.Errorf("切换至项目根目录失败: %w", err)
				}
				defer func() { _ = os.Chdir(origPwd) }()
			}
			cfg, configPath, err := config.LoadWithGlobal(pwd)
			if err != nil {
				return err
			}
			if configPath != "" {
				cmd.Printf("[i] 已加载团队级项目策略 -> %s\n", configPath)
				for _, warning := range cfg.Warnings {
					cmd.Printf("[i] %s\n", warning)
				}
			}
			// R2-F01 闭环：清洗有效目标，严禁纯空白目标绕过冲突门禁
			validTargets := filterValidTargets(targets)
			if len(targets) > 0 && len(validTargets) == 0 {
				return fmt.Errorf("显式指定的装配目标 (-t/--targets) 不能为空白字符，请传入有效的工具名称（如 -t cursor）")
			}
			validConfigTargets := filterValidTargets(cfg.Agent.Targets)

			detectionCtx := agentinfo.InspectContextFull(os.Getenv, os.Getenv("TERM_PROGRAM"), os.Getenv("VSCODE_GIT_IPC_HANDLE"), cfg.Agent.Profiles, inspector, time.Now())
			if len(validTargets) == 0 && len(validConfigTargets) == 0 {
				if detectionCtx.RunnerStatus == agentinfo.StatusAmbiguous {
					return fmt.Errorf("环境检测到相互冲突的 Agent 身份指纹: %v；未解决身份冲突前拒绝回退已有规则入口，请使用 -t <工具> 显式指定装配目标", detectionCtx.Warnings)
				}
				if detectionCtx.RunnerStatus != agentinfo.StatusKnown && detectionCtx.EditorStatus == agentinfo.StatusAmbiguous {
					return fmt.Errorf("环境检测到相互冲突的 Editor 宿主环境: %v；未解决身份冲突前拒绝回退已有规则入口，请使用 -t <工具> 显式指定装配目标", detectionCtx.Warnings)
				}
			}
			var detectedAgent agentinfo.Kind
			detected := false
			if target, ok := detectionCtx.EffectiveTarget(); ok {
				detectedAgent = agentinfo.Kind(target)
				detected = true
			}
			inputs := validTargets
			selection := "显式目标"
			if len(inputs) == 0 && len(validConfigTargets) > 0 {
				inputs, selection = validConfigTargets, "项目默认装配集合"
			} else if len(inputs) == 0 && detected {
				selection = "当前 Agent 环境"
			} else if len(inputs) == 0 {
				existing := adapter.DetectExistingTargets(pwd)
				if data, err := os.ReadFile(filepath.Join(pwd, "AGENTS.md")); err == nil && strings.Contains(string(data), adapter.CodexRulesStart) {
					existing = append(existing, agentinfo.Codex)
				}
				if len(existing) > 0 {
					cmd.Printf("[i] 仓库中检测到已有规则入口线索: %v\n", existing)
					cmd.Printf("👉 请使用 -t <工具名> 显式指定装配目标，例如:\n")
					for _, ext := range existing {
						cmd.Printf("   agate init -t %s\n", ext)
					}
				} else {
					cmd.Printf("👉 请通过 -t/--targets 选择工具（如 agate init -t cursor），未知工具需先声明档案\n")
				}
				return fmt.Errorf("未识别当前 Agent，已停止自动分发；请通过 -t/--targets 指定装配目标")
			}
			resolved, err := adapter.ResolveTargetsWithProfiles(inputs, pwd, detectedAgent, detected, cfg.Agent.Profiles)
			if err != nil {
				return err
			}
			cmd.Printf("[i] 目标选择依据: %s；所选目标: %v\n", selection, resolved)
			rules, source, err := adapter.LoadGlobalRules()
			if err != nil {
				return fmt.Errorf("全局规约读取失败，未执行初始化: %w", err)
			}
			if source == "" {
				cmd.Println("[i] 使用 Agate 内置规约")
			} else {
				cmd.Printf("[i] 使用用户全局规约 -> %s（替代内置正文）\n", source)
				for _, warning := range adapter.CheckDeprecatedRulePatterns(rules) {
					cmd.Printf("[!] 全局规约需复核: %s\n", warning)
				}
				for _, note := range adapter.PreviewRuleDrift(rules, templates.SkillMD) {
					cmd.Printf("[!] 规约差异预览（未覆写）: %s\n", note)
				}
			}
			plan, err := adapter.BuildPlan(pwd, rules, resolved, cfg.Agent.Profiles, allowTracked)
			if err != nil {
				return err
			}
			cmd.Println("=== 规则分发计划 ===")
			for _, entry := range plan.Entries() {
				cmd.Printf("[%s] %s -> %s (Git 跟踪=%t): %s\n", entry.Action, entry.Target, entry.Path, entry.Tracked, entry.Note)
			}
			for _, file := range plan.Inventory() {
				cmd.Printf("[现有入口] %s (Git 跟踪=%t，受管=%t，客户端加载=未知)\n", file.Path, file.Tracked, file.Managed)
				if file.Managed {
					cmd.Printf("  来源摘要=%s，正文实测=%s，完整性已核对通过=%t\n", file.Digest, file.BodyDigest, file.BodyValid)
				}
			}
			for _, diagnostic := range plan.Diagnostics() {
				cmd.Printf("[!] %s\n", diagnostic)
			}
			printEditorSuggestions(cmd, plan, resolved)
			if plan.HasConflicts() {
				hasTrackedConflict := false
				for _, entry := range plan.Entries() {
					if entry.Action == "conflict" && entry.Tracked && strings.Contains(entry.Note, "--allow-tracked") {
						hasTrackedConflict = true
						break
					}
				}
				if hasTrackedConflict {
					cmd.Println("[👉 操作指引] 检测到部分规则文件（如 AGENTS.md）已被 Git 跟踪。若确认覆盖更新，请追加 --allow-tracked 参数；或使用 -t <目标> 单独初始化目标工具。")
				}
				return fmt.Errorf("分发计划存在冲突，工程未初始化；请处理冲突后重新预览")
			}
			nativeMode, modeErr := agentinfo.ParseNativeMode(nativeHooksMode)
			if modeErr != nil {
				return modeErr
			}
			nativeRt := agentinfo.DetectNativeRuntime(detectionCtx, pwd)
			var hookPlans []*adapter.NativeHookPlan
			for _, target := range resolved {
				hp, planErr := adapter.PlanNativeHooksWithOptions(pwd, agentinfo.Kind(target), nativeRt, nativeMode, allowTracked)
				if planErr != nil {
					return planErr
				}
				if hp == nil {
					continue
				}
				if hp.Conflict {
					cmd.Printf("[原生 Hook 冲突] %s: %s\n", hp.Target, hp.Reason)
					return fmt.Errorf("原生 Hook 计划存在冲突，规则与 Hook 均未写入；请处理冲突后重试")
				}
				if hp.Skipped {
					if nativeMode == agentinfo.NativeModeRequire {
						return fmt.Errorf("原生 Hook 安装要求未满足 (%s): %s", hp.Target, hp.Reason)
					}
					if hp.Reason != "" {
						cmd.Printf("[原生 Hook 跳过] %s: %s\n", hp.Target, hp.Reason)
					}
					continue
				}
				if hp.Unchanged {
					cmd.Printf("[原生 Hook 保留] %s 配置已一致，未改写文件或备份\n", hp.Target)
				}
				if hp.Reason != "" {
					cmd.Printf("[原生 Hook 说明] %s: %s\n", hp.Target, hp.Reason)
				}
				hookPlans = append(hookPlans, hp)
			}

			if dryRun {
				for _, hp := range hookPlans {
					if hp.Unchanged {
						continue
					}
					cmd.Printf("[原生 Hook 预览] 将为 %s 合并写入配置文件: %s\n", hp.Target, hp.Path)
				}
				if !noGit {
					if reason := git.AutoGitInitBlockReason(pwd); reason != "" {
						cmd.Printf("[预览] %s\n", reason)
					} else if _, repoErr := git.GetGitCommonDir(pwd); repoErr != nil {
						cmd.Println("[预览] 当前目录不是 Git 仓库，将执行 git init")
					}
				}
				cmd.Println("[预览完成] 未写入规则、地图或 Git 配置")
				return nil
			}
			if !noGit {
				if reason := git.AutoGitInitBlockReason(pwd); reason != "" {
					return fmt.Errorf("%s", reason)
				}
			}
			if err := plan.Apply(); err != nil {
				return err
			}
			for _, hp := range hookPlans {
				if err := adapter.ExecuteNativeHookPlan(hp); err != nil {
					return fmt.Errorf("规则已写入，原生 Hook 未写入: %w", err)
				}
				if hp.Unchanged {
					continue
				}
				cmd.Printf("[+] 已合并装配 %s 原生 Hook -> %s\n", hp.Target, hp.Path)
			}
			projectName := filepath.Base(pwd)
			cmd.Printf("[agate] 正在为工程 [%s] 装配其余护栏...\n", projectName)
			steps := []struct {
				name string
				run  func() (bool, error)
			}{
				{".ignore", harness.EnsureIgnore},
				{"MAP.md", func() (bool, error) { return harness.EnsureMap(projectName) }},
				{"contexts/context.md", harness.EnsureContext},
				{"TASK.md", harness.EnsureTaskBoard},
				{"MEMORY.md", harness.EnsureMemory},
			}
			for _, step := range steps {
				created, err := step.run()
				if err != nil {
					return err
				}
				if created {
					cmd.Printf("[+] 已生成 %s\n", step.name)
				}
			}
			if !noGit {
				created, err := git.EnsureRepository(pwd)
				if err != nil {
					return fmt.Errorf("规则和地图已写入，但 Git 仓库未就绪: %w", err)
				}
				if created {
					cmd.Println("[+] 已初始化 Git 仓库")
				}
			}
			if git.IsGitRepo() {
				extraItems := append([]string(nil), git.DefaultExcludedItems...)
				for _, hp := range hookPlans {
					if hp.CreatesBackup() {
						if rel, err := filepath.Rel(pwd, hp.BackupPath); err == nil {
							extraItems = append(extraItems, filepath.ToSlash(rel))
						}
					}
				}
				if _, err := os.Stat(filepath.Join(pwd, filepath.FromSlash(config.LocalFileName))); err == nil {
					extraItems = append(extraItems, config.LocalFileName)
				}
				for _, entry := range plan.Entries() {
					if !entry.Tracked && entry.Path != "" {
						extraItems = append(extraItems, entry.Path)
					}
				}
				added, err := git.ApplyPrivateExclusions(extraItems, pwd)
				if err != nil {
					return err
				}
				cmd.Printf("[i] Git 私有排除新增 %d 项；不影响编辑器展示或客户端加载\n", added)
				if !noHook && cfg.Hooks.Install {
					if err := git.InstallHooks(); err != nil {
						return fmt.Errorf("规则和地图已写入，但 Git 门禁未就绪，请运行 agate hook install 重试: %w", err)
					}
					cmd.Println("[+] 已安装 pre-commit 与 pre-push 门禁")
				}
			}
			cmd.Println("=== [完成] 工程护栏装配完成 ===")
			cmd.Println("规约已落盘；请在实际客户端中验证入口加载与关键约束，不以落盘结果代替生效证明。")
			cmd.Println("可选冷启动：阅读 MAP.md 与 contexts/context.md，结合当前代码目录，简要补齐各模块核心职责与关键入口。")
			return nil
		},
	}
	command.Flags().StringSliceVarP(&targets, "targets", "t", nil, "目标工具名称或 all；未知工具先在项目配置声明档案")
	command.Flags().BoolVar(&noHook, "no-hook", false, "跳过本地 Git 门禁安装")
	command.Flags().BoolVar(&noGit, "no-git", false, "不初始化 Git 仓库；目录已是仓库时仍写入排除并安装门禁")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "只读预览分发计划与并存诊断")
	command.Flags().BoolVar(&allowTracked, "allow-tracked", false, "明确允许更新计划中的 Git 已跟踪规则文件")
	command.Flags().StringVar(&nativeHooksMode, "native-hooks", "auto", "原生 Hook 装配模式：auto|off|require")
	return command
}

func printEditorSuggestions(cmd *cobra.Command, plan *adapter.Plan, targets []adapter.AgentTarget) {
	selected := make(map[adapter.AgentTarget]bool)
	for _, target := range targets {
		selected[target] = true
	}
	var paths []string
	for _, file := range plan.Inventory() {
		if !selected[file.Target] {
			paths = append(paths, file.Path)
		}
	}
	if len(paths) > 0 {
		cmd.Printf("[展示建议] 如编辑器支持本地文件树过滤，可按需隐藏 %v；保留检查全部入口的途径。隐藏不阻止规则加载，Agate 未修改编辑器设置。\n", paths)
	}
}

var initCmd = newInitCommand()

func filterValidTargets(raw []string) []string {
	var res []string
	for _, t := range raw {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" {
			res = append(res, trimmed)
		}
	}
	return res
}

func init() { rootCmd.AddCommand(initCmd) }
