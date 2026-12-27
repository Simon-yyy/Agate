package cmd

import (
	"fmt"
	"strings"

	"agate/pkg/adapter"
	agentinfo "agate/pkg/agent"
	"agate/pkg/git"

	"github.com/spf13/cobra"
)

var hookCmd = &cobra.Command{
	Use:   "hook",
	Short: "管理本地 Git 门禁钩子（pre-commit 提纯自检 + pre-push 防偷跑物理阻断）",
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return &UsageError{Err: fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var hookInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "安装本地 Git 物理双门禁（pre-commit 验证 + pre-push 阻断）",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := git.InstallHooks(); err != nil {
			return fmt.Errorf("挂载钩子失败: %w", err)
		}
		cmd.Println("\033[92m[+] 成功挂载本地 Git 双重物理门禁:\033[0m")
		cmd.Println("    - \033[96mpre-commit\033[0m: 调度 agate verify 执行代码与纯净度自检")
		cmd.Println("    - \033[96mpre-push\033[0m:   物理阻断自动化/AI静默推流，锁定提交权归用户")
		return nil
	},
}

var hookUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "卸载并移除本地 core.hooksPath 与物理钩子",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := git.UninstallHooks(); err != nil {
			return fmt.Errorf("卸载钩子失败: %w", err)
		}
		cmd.Println("\033[92m[+] 成功卸载私有 Git 物理钩子配置\033[0m")
		return nil
	},
}

var hookStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "查看当前 Git 仓库本地门禁挂载状态",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		status, err := git.GetHookStatus()
		if err != nil {
			return fmt.Errorf("获取门禁状态失败: %w", err)
		}
		if !status.IsGitRepo {
			cmd.Println("\033[93m[!] 当前目录不是有效 Git 仓库或工作树\033[0m")
			return nil
		}
		cmd.Println("=== [Git 本地物理门禁状态] ===")
		hooksPathDesc := status.HooksPath
		if hooksPathDesc == "" {
			hooksPathDesc = ".git/hooks (Git 默认)"
		}
		cmd.Printf("  • core.hooksPath: \033[96m%s\033[0m\n", hooksPathDesc)

		printHookLine := func(name string, exists, isAgate, current bool) {
			if !exists {
				cmd.Printf("  • %-12s: \033[90m未安装\033[0m\n", name)
			} else if isAgate && !current {
				cmd.Printf("  • %-12s: \033[93mAgate 脚本与当前版本不一致，审阅后请重新安装\033[0m\n", name)
			} else if isAgate {
				cmd.Printf("  • %-12s: \033[92m已挂载 (Agate 托管)\033[0m\n", name)
			} else {
				cmd.Printf("  • %-12s: \033[93m已存在 (第三方脚本)\033[0m\n", name)
			}
		}

		printHookLine("pre-commit", status.PreCommitExists, status.PreCommitAgate, status.PreCommitCurrent)
		printHookLine("pre-push", status.PrePushExists, status.PrePushAgate, status.PrePushCurrent)
		return nil
	},
}

var hookNativeCmd = &cobra.Command{
	Use:   "native",
	Short: "管理多宿主原生 Hook 配置（status / rollback）",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var hookNativeStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "查看各宿主原生 Hook 装配与阻塞状态",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := resolveProjectRoot()
		if err != nil {
			return err
		}
		list, err := adapter.ListNativeHookStatus(root)
		if err != nil {
			return err
		}
		cmd.Println("=== [原生 Hook 状态] ===")
		cmd.Println("仅检查配置文件。客户端加载、事件到达、版本与通道验收均未在此命令中验证。")
		for _, st := range list {
			state := "未安装"
			if st.Blocked {
				state = "阻塞"
			} else if st.Exists && (st.HasAgate || len(st.UnmanagedEvents) > 0) {
				state = fmt.Sprintf("已托管 %d/%d", len(st.ManagedEvents), st.ExpectedEvents)
				if len(st.UnmanagedEvents) > 0 {
					state += "，发现未托管或手改调用 " + strings.Join(st.UnmanagedEvents, ", ")
				}
				if len(st.MissingEvents) > 0 {
					state += "，缺少受管事件 " + strings.Join(st.MissingEvents, ", ")
				}
			} else if st.Exists {
				state = "已存在(无 Agate 条目)"
			}
			extra := st.Reason
			if st.Tracked {
				if extra != "" {
					extra += "; "
				}
				extra += "Git 跟踪"
			}
			if extra != "" {
				cmd.Printf("  • %-16s %s (%s) %s\n", st.Host, state, st.Path, extra)
			} else {
				cmd.Printf("  • %-16s %s (%s)\n", st.Host, state, st.Path)
			}
		}
		return nil
	},
}

var hookNativeRollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "回退指定宿主中的 Agate Hook 条目，保留用户自定义条目",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		hostName, _ := cmd.Flags().GetString("host")
		hostName = strings.ToLower(strings.TrimSpace(hostName))
		if hostName == "" {
			return &UsageError{Err: fmt.Errorf("必须指定 --host")}
		}
		kind, ok := agentinfo.Parse(hostName)
		if !ok {
			return &UsageError{Err: fmt.Errorf("未知宿主 %q", hostName)}
		}
		root, err := resolveProjectRoot()
		if err != nil {
			return err
		}
		path, err := adapter.NativeHookPath(root, kind)
		if err != nil {
			return err
		}
		cmd.Printf("[回退目标] %s\n", path)
		allowTracked, _ := cmd.Flags().GetBool("allow-tracked")
		removed, err := adapter.RollbackNativeHooksWithOptions(root, kind, allowTracked)
		if err != nil {
			return err
		}
		if removed == 0 {
			cmd.Printf("[!] 未发现 %s 的可回退 Agate 原生 Hook 条目（移除 0 项）\n", kind)
			return nil
		}
		cmd.Printf("[+] 已回退 %s 的 Agate 原生 Hook 条目（移除 %d 项）\n", kind, removed)
		return nil
	},
}

func init() {
	hookNativeRollbackCmd.Flags().String("host", "", "要回退的宿主名称（cursor/claude/codex/windsurf/antigravity）")
	hookNativeRollbackCmd.Flags().Bool("allow-tracked", false, "允许回退 Git 已跟踪配置内未经修改的受管条目")
	hookNativeCmd.AddCommand(hookNativeStatusCmd)
	hookNativeCmd.AddCommand(hookNativeRollbackCmd)
	hookCmd.AddCommand(hookInstallCmd)
	hookCmd.AddCommand(hookUninstallCmd)
	hookCmd.AddCommand(hookStatusCmd)
	hookCmd.AddCommand(hookNativeCmd)
	rootCmd.AddCommand(hookCmd)
}
