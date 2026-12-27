package cmd

import (
	"fmt"
	"strings"

	"agate/pkg/config"
	"agate/pkg/git"
	"agate/pkg/guard"
	"agate/pkg/relay"
	"agate/pkg/reporter"

	"github.com/spf13/cobra"
)

var (
	flagTaskAgent      string
	flagTaskForce      bool
	flagTaskNextAgent  string
	flagTaskRole       string
	flagTaskNextRole   string
	flagTaskNote       string
	flagTaskSkipVerify bool
)

var taskCmd = &cobra.Command{
	Use:   "task",
	Short: "跨 Agent 协同任务接力与状态机管理",
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return &UsageError{Err: fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
	Long: `跨编程工具 (Cursor, Antigravity, Claude Code, Windsurf) 任务接力中枢。
负责管理 TASK.md 状态机流转、多 Agent 租约互斥锁、自检门禁核验与机器交付物证留痕。`,
}

var taskStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "查看当前任务看板状态、持锁人与交付物证",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		res, err := relay.GetTaskStatus(".")
		if err != nil {
			return fmt.Errorf("获取任务状态失败: %w", err)
		}

		cmd.Println("\033[94m=== [agate task] 协同任务看板状态 ===\033[0m")
		cmd.Printf("  任务编号: \033[1m%s\033[0m\n", res.Manifest.TaskId)
		cmd.Printf("  任务标题: %s\n", res.Manifest.Title)

		statusColor := "\033[92m" // green
		if res.Manifest.Status == relay.StatusBlocked {
			statusColor = "\033[91m" // red
		} else if res.Manifest.Status == relay.StatusHandoverReady {
			statusColor = "\033[96m" // cyan
		} else if res.Manifest.Status == relay.StatusInProgress {
			statusColor = "\033[93m" // yellow
		}
		cmd.Printf("  当前状态: %s[%s]\033[0m\n", statusColor, res.Manifest.Status)
		cmd.Printf("  当前执行: %s | 指定接棒: %s\n", res.Manifest.CurrentAgent, res.Manifest.NextAgent)
		curRole := res.Manifest.CurrentRole
		if curRole == "" {
			curRole = "none"
		}
		nextRole := res.Manifest.NextRole
		if nextRole == "" {
			nextRole = "any"
		}
		cmd.Printf("  当前角色: %s | 下一接棒角色: %s\n", curRole, nextRole)
		digest := res.Manifest.SnapshotDigest
		if digest == "" {
			digest = "none"
		}
		cmd.Printf("  快照指纹: %s\n", digest)
		cmd.Printf("  验证模式: %s\n", res.Manifest.VerifyMode)
		cmd.Printf("  更新时间: %s\n", res.Manifest.UpdatedAt)

		if res.Lock != nil {
			if res.Lock.IsExpired() {
				cmd.Printf("  互斥锁状态: \033[90m已过期 (前持有人: %s)\033[0m\n", res.Lock.OwnerAgent)
			} else {
				cmd.Printf("  互斥锁状态: \033[93m施工锁定中 (持有人: %s, 租约至: %s)\033[0m\n",
					res.Lock.OwnerAgent, res.Lock.ExpiresAt.Format("15:04:05"))
			}
		} else {
			cmd.Printf("  互斥锁状态: \033[90m空闲无锁\033[0m\n")
		}

		if res.Manifest.ReceiptHTML != "none" && res.Manifest.ReceiptHTML != "" {
			cmd.Printf("  最新交付物证: \033[94m%s\033[0m\n", res.Manifest.ReceiptHTML)
		}

		if strings.TrimSpace(res.Quartet.NextAction) != "" {
			cmd.Printf("\n  \033[1m[下一步建议]\033[0m:\n    %s\n",
				strings.ReplaceAll(strings.TrimSpace(res.Quartet.NextAction), "\n", "\n    "))
		}

		if len(res.RecentTimeline) > 0 {
			cmd.Printf("\n  \033[1m[最近交接记录]\033[0m:\n")
			for _, row := range res.RecentTimeline {
				cmd.Printf("    %s\n", row)
			}
		}

		return nil
	},
}

// resolveTaskAgent 统一前置解析并校验任务操作的 Agent 标识。
// (R6-02: 显式传参不能为空白字符串，未指定时探测环境，缺失时阻断)
func resolveTaskAgent(cmd *cobra.Command, workDir string) (string, error) {
	if cmd.Flags().Changed("agent") {
		clean := strings.TrimSpace(flagTaskAgent)
		if clean == "" {
			return "", fmt.Errorf("参数 --agent 不能为空白字符串")
		}
		return clean, nil
	}
	agent := relay.DetectCurrentAgent(workDir)
	if strings.TrimSpace(agent) == "" {
		return "", fmt.Errorf("未识别到当前 Agent 身份，请通过 --agent 显式指定")
	}
	return agent, nil
}

var taskClaimCmd = &cobra.Command{
	Use:   "claim",
	Short: "认领任务并抢占租约互斥锁",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}
		if _, _, err := config.LoadWithGlobal(workDir); err != nil {
			return err
		}
		agent, err := resolveTaskAgent(cmd, workDir)
		if err != nil {
			return err
		}

		manifest, lock, err := relay.ClaimTaskWithRole(workDir, agent, flagTaskRole, flagTaskForce)
		if err != nil {
			return fmt.Errorf("认领任务失败: %w", err)
		}

		cmd.Printf("\033[92m[+] 任务认领成功！\033[0m\n")
		cmd.Printf("  任务编号: %s (%s)\n", manifest.TaskId, manifest.Title)
		cmd.Printf("  当前执行者: \033[1m%s\033[0m (角色: %s)\n", agent, manifest.CurrentRole)
		cmd.Printf("  租约锁已生效至: \033[93m%s\033[0m (防多 Agent 冲突)\n", lock.ExpiresAt.Format("15:04:05"))
		return nil
	},
}

var taskHandoverCmd = &cobra.Command{
	Use:   "handover",
	Short: "执行安全自检、编译 HTML 物证并流转至交接就绪状态",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}
		cfg, _, cfgErr := config.LoadWithGlobal(workDir)
		if cfgErr != nil {
			return cfgErr
		}

		if _, err := relay.NormalizeRole(flagTaskRole); err != nil {
			return err
		}
		if _, err := relay.NormalizeRole(flagTaskNextRole); err != nil {
			return err
		}

		agent, err := resolveTaskAgent(cmd, workDir)
		if err != nil {
			return err
		}

		// 只读前置校验状态机、租约归属与角色绑定：未通过前绝不执行动态测试或改变熔断计数
		handoverOpts := relay.HandoverOptions{
			RootDir:      workDir,
			CurrentAgent: agent,
			NextAgent:    flagTaskNextAgent,
			CurrentRole:  flagTaskRole,
			NextRole:     flagTaskNextRole,
			Note:         flagTaskNote,
			SkipVerify:   flagTaskSkipVerify,
			Force:        flagTaskForce,
			ToolVersion:  version,
			PolicyDigest: reporter.PolicyDigest(cfg),
		}
		baseline, err := relay.PreflightHandoverBaseline(handoverOpts)
		if err != nil {
			return fmt.Errorf("交接前置校验失败: %w", err)
		}
		handoverOpts.Baseline = baseline

		cmd.Printf("\033[94m[agate task] [%s] 正在准备交接并编译可核验物证...\033[0m\n", agent)

		preDigest := relay.ComputeWorkspaceDigest(workDir)
		var testPassed = false
		var testExecuted = false
		var testOutput = ""
		var generation string
		if !flagTaskSkipVerify {
			var streak int
			var streakErr error
			streak, generation, streakErr = beginVerification(workDir)
			if streakErr != nil {
				return streakErr
			}
			if streak >= 2 {
				return fmt.Errorf("两振熔断已开启：请由人类确认修复后使用 agate verify --resume-after-break 恢复自检")
			}
			cmd.Printf("  [1/2] 调度动态自检套件与安全门禁...\n")
			auditResult := guard.RunPreflightAudit(workDir)
			if auditResult.HasErrors() {
				auditResult.PrintReport()
				newStreak, recErr := recordVerifyFailureE(workDir)
				if recErr != nil {
					return recErr
				}
				printCircuitBreakerWarning(cmd.OutOrStdout(), newStreak)
				return fmt.Errorf("交接拒绝: Phase 0 门禁自检未通过，发现 %d 处阻断违规项", len(auditResult.Violations))
			}
			outcome := runDynamicTestsWithConfig(workDir, cfg.Guard.Strict, cfg.Verify)
			if outcome.Err != nil || !outcome.Passed {
				newStreak, recErr := recordVerifyFailureE(workDir)
				if recErr != nil {
					return recErr
				}
				printCircuitBreakerWarning(cmd.OutOrStdout(), newStreak)
				return fmt.Errorf("交接拒绝: 动态自检未通过 (%s)", guard.MaskSensitiveText(outcome.Summary))
			}
			testExecuted = !outcome.Skipped
			testPassed = outcome.Passed
			testOutput = outcome.Summary
		} else {
			cmd.Printf("  \033[93m[提示] 启用 --skip-verify 跳过动态自检\033[0m\n")
		}

		handoverOpts.TestPassed = testPassed
		handoverOpts.TestExecuted = testExecuted
		handoverOpts.TestOutput = testOutput
		handoverOpts.PreVerifyDigest = preDigest
		manifest, reportPath, err := relay.HandoverTask(handoverOpts)
		if err != nil {
			return fmt.Errorf("任务交接失败: %w", err)
		}
		if manifest.VerifyMode == "reverified" && !flagTaskSkipVerify && testExecuted && testPassed {
			if clrErr := recordCurrentSuccessE(workDir, generation); clrErr != nil {
				return clrErr
			}
		}

		cmd.Printf("  \033[92m[✓] 任务交接就绪！状态已流转为 [HANDOVER_READY]\033[0m\n")
		cmd.Printf("  指定接棒目标: \033[1m%s\033[0m (角色: %s -> %s)\n", manifest.NextAgent, manifest.CurrentRole, manifest.NextRole)
		cmd.Printf("  审查报告: \033[94m%s\033[0m (verify_mode=%s)\n", reportPath, manifest.VerifyMode)
		cmd.Printf("  租约锁已释放，请切换至接棒工具执行 \033[93magate task resume\033[0m\n")
		return nil
	},
}

var taskResumeCmd = &cobra.Command{
	Use:   "resume",
	Short: "新 Agent 唤醒接棒，提取前序断点与接力四要素",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}
		if _, _, err := config.LoadWithGlobal(workDir); err != nil {
			return err
		}
		agent, err := resolveTaskAgent(cmd, workDir)
		if err != nil {
			return err
		}

		res, err := relay.ResumeTaskWithRole(workDir, agent, flagTaskRole)
		if err != nil {
			return fmt.Errorf("接棒失败: %w", err)
		}

		cmd.Printf("\033[92m=== [agate task] 成功接棒任务: %s ===\033[0m\n", res.Manifest.TaskId)
		cmd.Printf("  任务标题: %s\n", res.Manifest.Title)
		cmd.Printf("  接棒执行者: \033[1m%s\033[0m (角色: %s, 状态已流转为 IN_PROGRESS)\n", agent, res.Manifest.CurrentRole)
		if res.ReceiptHTML != "none" && res.ReceiptHTML != "" {
			cmd.Printf("  前任物证凭单: \033[94m%s\033[0m\n", res.ReceiptHTML)
		}
		for _, w := range res.Warnings {
			cmd.Printf("  \033[93m[!] 告警: %s\033[0m\n", w)
		}

		cmd.Println("\n\033[1m📋 接力四要素感知基线 (Handover Quartet):\033[0m")
		if strings.TrimSpace(res.Quartet.Done) != "" {
			cmd.Printf("  \033[92m[已完成]\033[0m: %s\n", strings.ReplaceAll(res.Quartet.Done, "\n", " "))
		}
		if strings.TrimSpace(res.Quartet.InProgress) != "" {
			cmd.Printf("  \033[93m[在途断点]\033[0m: %s\n", strings.ReplaceAll(res.Quartet.InProgress, "\n", " "))
		}
		if strings.TrimSpace(res.Quartet.NextAction) != "" {
			cmd.Printf("  \033[96m[下一步建议]\033[0m: %s\n", strings.ReplaceAll(res.Quartet.NextAction, "\n", " "))
		}
		if strings.TrimSpace(res.Quartet.Traps) != "" {
			cmd.Printf("  \033[91m[在途暗坑]\033[0m: %s\n", strings.ReplaceAll(res.Quartet.Traps, "\n", " "))
		}

		cmd.Println("\n\033[90m提示: 租约锁已生效，请严格遵循 3-Hop 寻径开展工作。\033[0m")
		return nil
	},
}

var taskDoneCmd = &cobra.Command{
	Use:   "done",
	Short: "完成任务交付，执行全量门禁自检，流转至 [DONE] 终态并释放锁",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}
		cfg, _, cfgErr := config.LoadWithGlobal(workDir)
		if cfgErr != nil {
			return cfgErr
		}

		if _, err := relay.NormalizeRole(flagTaskRole); err != nil {
			return err
		}

		agent, err := resolveTaskAgent(cmd, workDir)
		if err != nil {
			return err
		}

		// 只读前置校验状态机、租约归属与角色绑定：未通过前绝不执行动态测试或改变熔断计数
		doneOpts := relay.HandoverOptions{
			RootDir:      workDir,
			CurrentAgent: agent,
			CurrentRole:  flagTaskRole,
			Note:         flagTaskNote,
			SkipVerify:   flagTaskSkipVerify,
			Force:        flagTaskForce,
			ToolVersion:  version,
			PolicyDigest: reporter.PolicyDigest(cfg),
		}
		baseline, err := relay.PreflightDoneBaseline(doneOpts)
		if err != nil {
			return fmt.Errorf("任务归档前置校验失败: %w", err)
		}
		doneOpts.Baseline = baseline

		cmd.Printf("\033[94m[agate task] [%s] 正在执行任务终态自检与归档...\033[0m\n", agent)

		preDigest := relay.ComputeWorkspaceDigest(workDir)
		var testPassed = false
		var testExecuted = false
		var testOutput = ""
		var generation string
		if !flagTaskSkipVerify {
			var streak int
			var streakErr error
			streak, generation, streakErr = beginVerification(workDir)
			if streakErr != nil {
				return streakErr
			}
			if streak >= 2 {
				return fmt.Errorf("两振熔断已开启：请由人类确认修复后使用 agate verify --resume-after-break 恢复自检")
			}
			cmd.Printf("  [1/2] 调度终态动态测试套件与安全门禁...\n")
			auditResult := guard.RunPreflightAudit(workDir)
			if auditResult.HasErrors() {
				auditResult.PrintReport()
				newStreak, recErr := recordVerifyFailureE(workDir)
				if recErr != nil {
					return recErr
				}
				printCircuitBreakerWarning(cmd.OutOrStdout(), newStreak)
				return fmt.Errorf("交付被拒绝: Phase 0 门禁自检未通过，发现 %d 处阻断违规项", len(auditResult.Violations))
			}
			outcome := runDynamicTestsWithConfig(workDir, cfg.Guard.Strict, cfg.Verify)
			if outcome.Err != nil || !outcome.Passed {
				newStreak, recErr := recordVerifyFailureE(workDir)
				if recErr != nil {
					return recErr
				}
				printCircuitBreakerWarning(cmd.OutOrStdout(), newStreak)
				return fmt.Errorf("交付被拒绝: 动态自检未通过 (%s)", guard.MaskSensitiveText(outcome.Summary))
			}
			testExecuted = !outcome.Skipped
			testPassed = outcome.Passed
			testOutput = outcome.Summary
		} else {
			cmd.Printf("  \033[93m[提示] 启用 --skip-verify 跳过动态自检\033[0m\n")
		}

		doneOpts.TestPassed = testPassed
		doneOpts.TestExecuted = testExecuted
		doneOpts.TestOutput = testOutput
		doneOpts.PreVerifyDigest = preDigest
		manifest, reportPath, err := relay.DoneTask(doneOpts)
		if err != nil {
			return fmt.Errorf("任务归档失败: %w", err)
		}
		if manifest.VerifyMode == "reverified" && !flagTaskSkipVerify && testExecuted && testPassed {
			if clrErr := recordCurrentSuccessE(workDir, generation); clrErr != nil {
				return clrErr
			}
		}

		switch manifest.VerifyMode {
		case "reverified":
			cmd.Printf("  \033[92m[✓] 任务已终态交付！状态流转为 [DONE]\033[0m\n")
			cmd.Printf("  任务编号: %s (%s)\n", manifest.TaskId, manifest.Title)
			cmd.Printf("  交付证明单: \033[94m%s\033[0m\n", reportPath)
			cmd.Printf("  租约锁已彻底释放，工程已通过完整静态与动态自检，本次物证仅用于代码验收，发布和部署需另行授权。\033[0m\n")
		case "reused":
			cmd.Printf("  \033[92m[✓] 任务已终态交付！状态流转为 [DONE]（已核验并复用测试角色完整验收物证，本次未重新执行）\033[0m\n")
			cmd.Printf("  任务编号: %s (%s)\n", manifest.TaskId, manifest.Title)
			cmd.Printf("  交付证明单: \033[94m%s\033[0m\n", reportPath)
			cmd.Printf("  租约锁已彻底释放，前序测试验收物证与当前快照校验一致。\033[0m\n")
		case "partial":
			cmd.Printf("  [!] 任务已归档为 [DONE]（PARTIAL：静态和动态检查通过，缺少 Git 差异物证），不可作为完整验收凭据。\n")
			cmd.Printf("  任务编号: %s (%s)\n  审查报告: %s\n", manifest.TaskId, manifest.Title, reportPath)
		case "static_only":
			cmd.Printf("  \033[93m[!] 任务已归档为 [DONE]（PARTIAL：仅完成静态合规检查，未执行动态测试）\033[0m\n")
			cmd.Printf("  任务编号: %s (%s)\n", manifest.TaskId, manifest.Title)
			cmd.Printf("  交付证明单: \033[94m%s\033[0m\n", reportPath)
			cmd.Printf("  租约锁已释放；未包含动态测试通过物证，不可仅凭本次归档判定具备正式上线/合并条件。\n")
		default:
			cmd.Printf("  \033[93m[!] 任务已应急归档为 [DONE]（SKIPPED：已通过 --skip-verify 跳过验证）\033[0m\n")
			cmd.Printf("  任务编号: %s (%s)\n", manifest.TaskId, manifest.Title)
			cmd.Printf("  交付证明单: \033[94m%s\033[0m\n", reportPath)
			cmd.Printf("  租约锁已释放；本次跳过安全与测试门禁，不具备正式上线/合并条件。\n")
		}
		return nil
	},
}

func init() {
	taskClaimCmd.Flags().StringVarP(&flagTaskAgent, "agent", "a", "", "指定当前执行认领的 Agent 名称 (默认智能推断)")
	taskClaimCmd.Flags().StringVarP(&flagTaskRole, "role", "r", "", "指定当前认领的任务角色 (dev/test/ops)")
	taskClaimCmd.Flags().BoolVarP(&flagTaskForce, "force", "f", false, "强制认领并覆盖现有租约锁")

	taskHandoverCmd.Flags().StringVarP(&flagTaskAgent, "agent", "a", "", "指定当前交接的 Agent 名称 (默认智能推断)")
	taskHandoverCmd.Flags().StringVarP(&flagTaskNextAgent, "to", "t", "any", "指定接棒 Agent 工具 (默认 any)")
	taskHandoverCmd.Flags().StringVar(&flagTaskRole, "role", "", "指定当前交接方角色 (dev/test/ops)")
	taskHandoverCmd.Flags().StringVar(&flagTaskNextRole, "next-role", "", "指定下一接棒方角色 (dev/test/ops/any)")
	taskHandoverCmd.Flags().StringVarP(&flagTaskNote, "note", "n", "", "附加交接备忘或下一步建议批注")
	taskHandoverCmd.Flags().BoolVar(&flagTaskSkipVerify, "skip-verify", false, "跳过交接前门禁自检 (应急模式)")
	taskHandoverCmd.Flags().BoolVarP(&flagTaskForce, "force", "f", false, "强制释放他人持有的锁")

	taskDoneCmd.Flags().StringVarP(&flagTaskAgent, "agent", "a", "", "指定当前执行交付的 Agent 名称 (默认智能推断)")
	taskDoneCmd.Flags().StringVarP(&flagTaskRole, "role", "r", "", "指定执行交付归档的角色 (dev/test/ops)")
	taskDoneCmd.Flags().StringVarP(&flagTaskNote, "note", "n", "", "附加交付备忘或完成说明")
	taskDoneCmd.Flags().BoolVar(&flagTaskSkipVerify, "skip-verify", false, "跳过最终自检 (应急模式)")
	taskDoneCmd.Flags().BoolVarP(&flagTaskForce, "force", "f", false, "强制释放并完成他人持有的任务")

	taskResumeCmd.Flags().StringVarP(&flagTaskAgent, "agent", "a", "", "指定接棒的 Agent 名称 (默认智能推断)")
	taskResumeCmd.Flags().StringVarP(&flagTaskRole, "role", "r", "", "指定接棒角色 (dev/test/ops，默认继承任务指定角色)")

	taskCmd.AddCommand(taskStatusCmd)
	taskCmd.AddCommand(taskClaimCmd)
	taskCmd.AddCommand(taskHandoverCmd)
	taskCmd.AddCommand(taskResumeCmd)
	taskCmd.AddCommand(taskDoneCmd)

	rootCmd.AddCommand(taskCmd)
}
