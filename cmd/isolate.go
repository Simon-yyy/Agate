package cmd

import (
	"fmt"

	"agate/pkg/git"

	"github.com/spf13/cobra"
)

var isolateCmd = &cobra.Command{
	Use:   "isolate",
	Short: "配置 .git/info/exclude 隐形隔离 AI 私有状态",
	Long: `向当前 Git 仓库的本地私有排除配置（.git/info/exclude）注入敏感与 AI 元数据清单。
该操作仅对当前开发者本地生效，不会修改 .gitignore，对团队公共仓库保持零侵入。`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := git.GetRepoRoot(".")
		if err != nil {
			return fmt.Errorf("无法确定当前 Git 工作树: %w", err)
		}
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		if dryRun {
			rows, err := git.InspectPrivateExclusions(root, nil)
			if err != nil {
				return err
			}
			cmd.Println("本地隔离只读预览（目录和通配符仅检查代表路径，已跟踪文件不受忽略规则保护）")
			for _, row := range rows {
				cmd.Printf("%s  检查路径=%s  本地规则=%t  已跟踪=%t  忽略匹配=%t\n", row.Pattern, row.Probe, row.Listed, row.Tracked, row.Ignored)
			}
			return nil
		}

		addedCount, err := git.ApplyPrivateExclusions(nil, root)
		if err != nil {
			return fmt.Errorf("应用隐形隔离失败: %w", err)
		}

		if addedCount > 0 {
			cmd.Printf("\033[92m[+] 成功注入 %d 项隔离配置至 .git/info/exclude\033[0m\n", addedCount)
		} else {
			cmd.Println("本地隔离规则文本无需追加。可用 agate isolate --dry-run 核对跟踪与匹配状态。")
		}
		return nil
	},
}

func init() {
	isolateCmd.Flags().Bool("dry-run", false, "只读核对默认隔离清单、本地排除文本、索引和 Git 实际匹配")
	rootCmd.AddCommand(isolateCmd)
}
