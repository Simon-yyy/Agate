package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agate/pkg/config"
	"agate/pkg/git"
	"agate/pkg/guard"
	"agate/pkg/reporter"

	"github.com/spf13/cobra"
)

var (
	flagSkipGuard        bool
	flagStrict           bool
	flagStaged           bool
	flagReport           bool
	flagResumeAfterBreak bool
	flagStaticOnly       bool
	flagVerifyCommit     string
	flagVerifyShareable  bool
	flagVerifyDiffBase   string
	flagVerifyDiffHead   string
	flagVerifyDiffSource string
)

var verifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "执行工程闭环自检，输出 PASS 物证",
	Long: `优先调度工程自定义自检脚本（verify.sh 或 verify.cmd）或 .agate/config*.toml [verify] 命令；
若未配置自定义脚本，则自动探测主流工程测试框架（Maven / Gradle / npm / Go / Rust / Python / .NET / PHP）执行测试；
无任何工程测试套件时，执行通用完备性扫描，确保代码无破坏并输出物证。`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		out := cmd.OutOrStdout()
		startTime := time.Now()
		fmt.Fprintln(out, "=== [agate verify] 闭环自检 ===")

		if flagStaged && strings.TrimSpace(flagVerifyCommit) != "" {
			return fmt.Errorf("--staged 与 --commit 不能同时使用")
		}
		if flagStaticOnly && flagSkipGuard {
			return &UsageError{Err: fmt.Errorf("--static-only 与 --skip-guard 不能同时使用")}
		}
		if flagStaticOnly && flagStrict {
			return &UsageError{Err: fmt.Errorf("--static-only 与 --strict 不能同时使用")}
		}

		// 解析统一的仓库/工程根目录，兼容子目录调用 (AG-016)
		workDir := "."
		if repoRoot, err := git.GetRepoRoot("."); err == nil && repoRoot != "" {
			workDir = repoRoot
		}

		// 检出目标快照：
		// 1) --commit：基于只读 worktree 锁定待推送提交快照
		// 2) --staged：在读取策略与静态审计之前先锁定不可变 git write-tree 快照，保证策略、审计、测试、报告严格同源
		auditRoot := workDir
		testRoot := workDir
		configRoot := workDir
		stagedBaseTreeOID := ""
		stagedTreeOID := ""
		lockedBranch := ""
		lockedCommit := ""
		lockedCommitRef := ""
		var idxSnapErr error

		if commitSpec := strings.TrimSpace(flagVerifyCommit); commitSpec != "" {
			snapDir, resolvedSHA, cleanupSnap, snapErr := prepareCommitSnapshot(workDir, commitSpec)
			if snapErr != nil {
				return snapErr
			}
			defer cleanupSnap()
			auditRoot = snapDir
			configRoot = snapDir
			testRoot = snapDir
			lockedCommitRef = resolvedSHA
			shortSHA := resolvedSHA
			if len(shortSHA) > 7 {
				shortSHA = shortSHA[:7]
			}
			if shortOut, sErr := exec.Command("git", "-C", workDir, "rev-parse", "--short", resolvedSHA).Output(); sErr == nil {
				if parsed := strings.TrimSpace(string(shortOut)); parsed != "" {
					shortSHA = parsed
				}
			}
			lockedCommit = shortSHA
			lockedBranch = "commit:" + shortSHA
			fmt.Fprintf(out, "  [i] 已锁定目标提交快照进行隔离验证: %s\n", commitSpec)
		} else if flagStaged && git.IsGitRepo() {
			baseTreeOID, baseErr := resolveBaseTreeOID(workDir)
			if baseErr != nil {
				idxSnapErr = baseErr
			} else {
				idxSnapDir, treeOID, cleanupIdx, snapErr := prepareIndexSnapshot(workDir)
				if snapErr != nil {
					idxSnapErr = snapErr
				} else {
					defer cleanupIdx()
					stagedBaseTreeOID = baseTreeOID
					stagedTreeOID = treeOID
					configRoot = idxSnapDir
					testRoot = idxSnapDir
					lockedBranch, lockedCommit, _ = git.GetGitMetadata(workDir)
				}
			}
		}
		if lockedCommit == "" && strings.TrimSpace(flagVerifyDiffHead) != "" {
			if shortOut, sErr := exec.Command("git", "-C", workDir, "rev-parse", "--short", strings.TrimSpace(flagVerifyDiffHead)+"^{commit}").Output(); sErr == nil {
				if shortSHA := strings.TrimSpace(string(shortOut)); shortSHA != "" {
					lockedCommit = shortSHA
					liveBranch, _, _ := git.GetGitMetadata(workDir)
					if liveBranch != "" && liveBranch != "HEAD" {
						lockedBranch = liveBranch
					} else {
						lockedBranch = "commit:" + shortSHA
					}
				}
			}
		}

		projectConfig, configPath, configErr := config.Load(configRoot)
		if configErr != nil {
			return configErr
		}
		if configPath != "" {
			for _, warning := range projectConfig.Warnings {
				fmt.Fprintf(out, "  \033[93m[i] %s\033[0m\n", warning)
			}
		}

		effectiveStrict := projectConfig.Guard.Strict
		if flagStrict || cmd.Flags().Changed("strict") {
			effectiveStrict = flagStrict
		}

		streak, generation, streakErr := beginVerification(workDir)
		if streakErr != nil {
			return streakErr
		}
		if streak >= 2 {
			if !flagResumeAfterBreak {
				return fmt.Errorf("两振熔断已开启：请由人类确认修复后使用 --resume-after-break 恢复自检")
			}
			fmt.Fprintln(out, "[i] 已收到人工恢复指令，重新自检通过后方可解除熔断")
		}

		projectConfig.Guard.Strict = effectiveStrict
		reportStatus := ""
		var latestAuditResult *guard.AuditResult
		triggerReport := func(forceFail bool, staticStatusOverride, staticReasonOverride, auditErrMsg string, testExecuted bool, testPassed bool, dynamicStatus, dynamicReason, testOutput string) error {
			if flagReport {
				staticStatus := strings.TrimSpace(staticStatusOverride)
				staticReason := strings.TrimSpace(staticReasonOverride)
				if staticStatus == "" {
					staticStatus = reporter.CheckPassed
					if flagSkipGuard {
						staticStatus = reporter.CheckSkipped
						if staticReason == "" {
							staticReason = "已启用 --skip-guard 跳过 Phase 0 静态审计"
						}
					} else if strings.TrimSpace(auditErrMsg) != "" {
						staticStatus = reporter.CheckFailed
					} else if latestAuditResult != nil && latestAuditResult.HasErrors() {
						staticStatus = reporter.CheckBlocked
					}
				}
				outPath, report, err := reporter.BuildReport(reporter.ReportOptions{
					ToolVersion:       version,
					PolicyDigest:      reporter.PolicyDigest(projectConfig),
					RootDir:           workDir,
					Staged:            flagStaged,
					StagedBaseTreeOID: stagedBaseTreeOID,
					StagedTreeOID:     stagedTreeOID,
					CommitRef:         lockedCommitRef,
					GitBranch:         lockedBranch,
					GitCommit:         lockedCommit,
					SkipGuard:         flagSkipGuard,
					Shareable:         flagVerifyShareable,
					DiffBase:          flagVerifyDiffBase,
					DiffHead:          flagVerifyDiffHead,
					DiffSource:        flagVerifyDiffSource,
					Duration:          time.Since(startTime).Round(time.Millisecond).String(),
					ForceFail:         forceFail,
					AuditError:        auditErrMsg,
					StaticStatus:      staticStatus,
					StaticReason:      staticReason,
					TestExecuted:      testExecuted,
					TestPassed:        testPassed,
					DynamicStatus:     dynamicStatus,
					DynamicReason:     dynamicReason,
					TestOutput:        testOutput,
					AuditResult:       latestAuditResult,
				})
				if err != nil {
					return fmt.Errorf("生成 HTML 审查物证报告失败: %w", err)
				}
				fmt.Fprintf(out, "  \033[92m[+] 已生成自包含 HTML 审查物证报告: %s\033[0m\n", outPath)
				reportStatus = report.Status
				if !forceFail && (report.Status == "FAIL" || (effectiveStrict && report.Status != "PASS")) {
					reason := strings.TrimSpace(report.DiffError + " " + report.ContextError)
					if reason == "" {
						reason = "验证物证未满足交付条件"
					}
					return fmt.Errorf("审查报告综合结论 %s，%s", report.Status, reason)
				}
			}
			return nil
		}

		// Phase 0: 仓库安全与代码洁癖前置拦截（支持 --skip-guard 应急逃生与 --staged 暂存区定向模式）
		onFail := func(staticStatusOverride, staticReasonOverride, auditErrMsg string, testExecuted bool, dynamicStatus, dynamicReason, summary string, err error) error {
			elapsed := time.Since(startTime).Round(time.Millisecond)
			fmt.Fprintf(out, "\033[91m[FAIL] %s (耗时: %v)\033[0m\n", summary, elapsed)
			newStreak, recErr := recordVerifyFailureE(workDir)
			if recErr != nil {
				return fmt.Errorf("%w (同时记录两振计数失败: %v)", err, recErr)
			}
			printCircuitBreakerWarning(out, newStreak)
			if reportErr := triggerReport(true, staticStatusOverride, staticReasonOverride, auditErrMsg, testExecuted, false, dynamicStatus, dynamicReason, summary); reportErr != nil {
				return reportErr
			}
			return err
		}

		onSuccess := func(testExecuted bool, testPassed bool, skipReason, dynamicStatus, dynamicReason, summary string) error {
			elapsed := time.Since(startTime).Round(time.Millisecond)
			allowStaticRecovery := streak >= 2 && flagResumeAfterBreak && latestAuditResult != nil && !effectiveStrict && !flagSkipGuard && !flagStaticOnly && skipReason == dynamicSkipNoTestSuite
			incompleteCheck := flagSkipGuard || (!allowStaticRecovery && (!testExecuted || !testPassed || dynamicStatus != reporter.CheckPassed))
			if streak >= 2 && flagResumeAfterBreak && incompleteCheck {
				failMsg := fmt.Sprintf("两振熔断尚未解除：本次未执行完整静态与动态自检（%s），保留两振熔断计数 (%d) 不予清零", summary, streak)
				fmt.Fprintf(out, "\033[91m[FAIL] %s (耗时: %v)\033[0m\n", failMsg, elapsed)
				if reportErr := triggerReport(true, "", "", "", testExecuted, false, dynamicStatus, dynamicReason, failMsg); reportErr != nil {
					return reportErr
				}
				return fmt.Errorf("%s", failMsg)
			}

			if reportErr := triggerReport(false, "", "", "", testExecuted, testPassed, dynamicStatus, dynamicReason, summary); reportErr != nil {
				fmt.Fprintf(out, "[FAIL] %s\n", reportErr)
				return reportErr
			}
			// G05: 仅当静态门禁未跳过且动态测试实际执行并通过时（或非严格且确无测试套件时），才允许清零两振熔断计数；
			// 空暂存、--skip-guard、--static-only 或缺少工具链（如 [SKIP:NO_TOOLCHAIN]）严禁解除熔断。
			if incompleteCheck || (reportStatus == "PARTIAL" && !allowStaticRecovery) {
				fmt.Fprintf(out, "[PARTIAL] %s (耗时: %v)\n", summary, elapsed)
				if streak > 0 {
					fmt.Fprintln(out, "  [i] 本次自检或报告证据不完整，保留两振熔断计数不予清零")
				}
				return nil
			}
			if clrErr := recordCurrentSuccessE(workDir, generation); clrErr != nil {
				return fmt.Errorf("自检通过，但清理两振熔断计数失败: %w", clrErr)
			}
			if streak >= 2 && flagResumeAfterBreak && allowStaticRecovery {
				fmt.Fprintln(out, "  [i] 当前非严格工程未配置动态测试套件，Phase 0 静态合规已通过，已按人工指令解除两振熔断（建议通过 verify.cmd/verify.sh 或 .agate/config.toml [verify] 接入动态测试）")
			}
			fmt.Fprintf(out, "\033[92m[PASS] %s (耗时: %v)\033[0m\n", summary, elapsed)
			return nil
		}

		if idxSnapErr != nil {
			latestAuditResult = &guard.AuditResult{}
			return onFail(reporter.CheckFailed, "物化暂存区索引快照失败", idxSnapErr.Error(), false, reporter.CheckFailed, "物化暂存区索引快照失败，未执行动态测试", fmt.Sprintf("物化暂存区索引快照失败: %v", idxSnapErr), idxSnapErr)
		}

		// Phase 0 扫描
		var verifiedStagedChanges []git.StagedChange
		if flagSkipGuard {
			fmt.Fprintln(out, "  \033[93m[!] 已启用 --skip-guard 应急模式，跳过 Phase 0 安全红线扫描\033[0m")
		} else if flagStaged {
			if !git.IsGitRepo() {
				fmt.Fprintln(out, "  \033[93m[!] 当前目录不在 Git 仓库，平滑回退全量扫描\033[0m")
				auditResult := guard.RunPreflightAudit(auditRoot)
				latestAuditResult = auditResult
				auditResult.PrintReport()
				if auditResult.HasErrors() {
					return onFail(reporter.CheckBlocked, "", "", false, reporter.CheckSkipped, "Phase 0 安全红线拦截，未执行动态测试", "Phase 0 安全红线拦截", fmt.Errorf("触发安全护栏拦截"))
				}
			} else {
				stagedChanges, err := getStagedChangesFromTree(workDir, stagedBaseTreeOID, stagedTreeOID)
				if err != nil {
					latestAuditResult = &guard.AuditResult{}
					return onFail(reporter.CheckFailed, "读取 Git 暂存区快照失败", err.Error(), false, reporter.CheckSkipped, "读取 Git 暂存区快照失败，未执行动态测试", fmt.Sprintf("读取 Git 暂存区失败: %v", err), err)
				}
				if len(stagedChanges) == 0 {
					fmt.Fprintln(out, "  [i] 当前 Git 暂存区 (Index) 无待提交变动，跳过自检")
					return onSuccess(false, false, dynamicSkipNone, reporter.CheckSkipped, "当前 Git 暂存区无待提交变动，未执行动态测试", "暂存区无变动 (未执行动态测试)")
				}

				fmt.Fprintf(out, "  [i] 命中 Git 暂存区审查模式，定向审查 %d 条待提交变更...\n", len(stagedChanges))
				verifiedStagedChanges = stagedChanges
				entries := make([]guard.StagedEntry, 0, len(stagedChanges))
				for _, ch := range stagedChanges {
					entries = append(entries, guard.StagedEntry{
						Status:  ch.Status,
						Path:    ch.Path,
						OldPath: ch.OldPath,
					})
				}
				auditResult := guard.RunStagedChangesAuditWithSnapshot(workDir, configRoot, stagedTreeOID, entries)
				latestAuditResult = auditResult
				auditResult.PrintReport()
				if auditResult.HasErrors() {
					return onFail(reporter.CheckBlocked, "", "", false, reporter.CheckSkipped, "Phase 0 暂存区安全红线拦截，未执行动态测试", "Phase 0 暂存区安全红线拦截", fmt.Errorf("触发安全护栏拦截"))
				}
			}
		} else {
			auditResult := guard.RunPreflightAudit(auditRoot)
			latestAuditResult = auditResult
			auditResult.PrintReport()
			if auditResult.HasErrors() {
				return onFail(reporter.CheckBlocked, "", "", false, reporter.CheckSkipped, "Phase 0 全量安全红线拦截，未执行动态测试", "Phase 0 全量安全红线拦截", fmt.Errorf("触发安全护栏拦截"))
			}
		}

		// Phase 1 动态测试调度（effectiveStrict 已前置计算，供 onSuccess 统一判定）
		if flagStaticOnly {
			if effectiveStrict {
				return onFail("", "", "", false, reporter.CheckBlocked, "严格模式禁止 --static-only 跳过动态测试", "严格模式已启用（guard.strict=true），禁止使用 --static-only 跳过动态测试", fmt.Errorf("严格模式禁止使用 --static-only 跳过动态测试"))
			}
			fmt.Fprintln(out, "  [i] 已启用 --static-only，仅执行 Phase 0 静态合规审计，跳过全仓动态测试与构建")
			return onSuccess(false, false, dynamicSkipNone, reporter.CheckSkipped, "已启用 --static-only，仅完成 Phase 0 静态合规审计，跳过动态测试与构建", "静态合规审计通过 (--static-only，未执行动态测试)")
		}
		if !effectiveStrict && !flagSkipGuard && !flagResumeAfterBreak && streak < 2 {
			if docsOnly, docCount := detectPureDocsChanges(workDir, flagStaged, verifiedStagedChanges, lockedCommitRef); docsOnly && docCount > 0 {
				fmt.Fprintf(out, "  [i] 检测到本次仅涉及纯文档变更 (%d 个文件)，已完成 Phase 0 静态合规审计，跳过全仓动态测试与构建\n", docCount)
				return onSuccess(false, false, dynamicSkipNone, reporter.CheckSkipped, fmt.Sprintf("检测到本次仅涉及纯文档变更 (%d 个文件)，跳过动态测试与构建", docCount), fmt.Sprintf("纯文档静态合规审计通过 (%d 个文档文件，未执行动态测试)", docCount))
			}
		}
		outcome := runDynamicTestsWithConfig(testRoot, effectiveStrict, projectConfig.Verify)
		if outcome.Err != nil || !outcome.Passed {
			dynStatus := reporter.CheckFailed
			dynReason := string(outcome.Status)
			if outcome.Skipped {
				dynStatus = reporter.CheckBlocked
				dynReason = "严格模式拦截：缺少可用测试套件或运行工具链"
			}
			return onFail("", "", "", outcome.Executed, dynStatus, dynReason, fmt.Sprintf("自检未通过，拒绝交付：%s", outcome.Summary), outcome.Err)
		}

		if outcome.Skipped {
			skipReasonMsg := "未检测到测试套件或自检脚本，仅完成静态合规检查"
			if outcome.SkipReason == dynamicSkipNoToolchain {
				skipReasonMsg = "未检测到可用运行工具链，仅完成静态合规检查"
			}
			return onSuccess(false, false, outcome.SkipReason, reporter.CheckSkipped, skipReasonMsg, outcome.Summary)
		}
		return onSuccess(true, true, dynamicSkipNone, reporter.CheckPassed, "", outcome.Summary)
	},
}

func envWithoutGitRepoOverrides() []string {
	var out []string
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "GIT_DIR=") ||
			strings.HasPrefix(upper, "GIT_WORK_TREE=") ||
			strings.HasPrefix(upper, "GIT_INDEX_FILE=") ||
			strings.HasPrefix(upper, "GIT_OBJECT_DIRECTORY=") ||
			strings.HasPrefix(upper, "GIT_ALTERNATE_OBJECT_DIRECTORIES=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func prepareCommitSnapshot(repoDir, commitRef string) (string, string, func(), error) {
	cleanRef := strings.TrimSpace(commitRef)
	if cleanRef == "" || strings.HasPrefix(cleanRef, "-") {
		return "", "", nil, fmt.Errorf("非法的目标提交引用: %q", commitRef)
	}
	cleanEnv := envWithoutGitRepoOverrides()
	revCmd := exec.Command("git", "rev-parse", "--verify", "--quiet", cleanRef+"^{commit}")
	revCmd.Dir = repoDir
	revCmd.Env = cleanEnv
	revOut, err := revCmd.Output()
	if err != nil {
		return "", "", nil, fmt.Errorf("无法解析目标提交快照 %q: %w", cleanRef, err)
	}
	resolvedCommit := strings.TrimSpace(string(revOut))
	if resolvedCommit == "" {
		return "", "", nil, fmt.Errorf("目标提交 %q 解析结果为空", cleanRef)
	}

	tmpDir, err := os.MkdirTemp("", "agate-verify-commit-*")
	if err != nil {
		return "", "", nil, fmt.Errorf("创建提交快照临时目录失败: %w", err)
	}

	wtCmd := exec.Command("git", "worktree", "add", "--detach", tmpDir, resolvedCommit)
	wtCmd.Dir = repoDir
	wtCmd.Env = cleanEnv
	if out, wtErr := wtCmd.CombinedOutput(); wtErr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", nil, fmt.Errorf("检出提交快照 %s 失败: %s: %w", resolvedCommit, strings.TrimSpace(string(out)), wtErr)
	}

	cleanup := func() {
		rmCmd := exec.Command("git", "worktree", "remove", "--force", tmpDir)
		rmCmd.Dir = repoDir
		rmCmd.Env = cleanEnv
		_ = rmCmd.Run()
		_ = os.RemoveAll(tmpDir)
	}
	return tmpDir, resolvedCommit, cleanup, nil
}

func resolveBaseTreeOID(repoDir string) (string, error) {
	headCmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "HEAD^{tree}")
	headCmd.Dir = repoDir
	if out, err := headCmd.Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		return strings.TrimSpace(string(out)), nil
	}
	emptyCmd := exec.Command("git", "hash-object", "-t", "tree", "--stdin")
	emptyCmd.Dir = repoDir
	emptyCmd.Stdin = strings.NewReader("")
	emptyOut, emptyErr := emptyCmd.Output()
	if emptyErr != nil {
		return "", fmt.Errorf("计算 Git 空树基准失败: %w", emptyErr)
	}
	return strings.TrimSpace(string(emptyOut)), nil
}

func prepareIndexSnapshot(repoDir string) (string, string, func(), error) {
	writeCmd := exec.Command("git", "write-tree")
	writeCmd.Dir = repoDir
	var writeStderr strings.Builder
	writeCmd.Stderr = &writeStderr
	treeOut, err := writeCmd.Output()
	if err != nil {
		return "", "", nil, fmt.Errorf("锁定 Git 暂存区树快照失败: %s: %w", strings.TrimSpace(writeStderr.String()), err)
	}
	treeOID := strings.TrimSpace(string(treeOut))
	if treeOID == "" {
		return "", "", nil, fmt.Errorf("锁定 Git 暂存区树快照返回空对象")
	}

	tmpDir, err := os.MkdirTemp("", "agate-verify-index-*")
	if err != nil {
		return "", "", nil, fmt.Errorf("创建暂存区快照临时目录失败: %w", err)
	}
	tmpIdxFile, err := os.CreateTemp("", "agate-idx-*")
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", nil, fmt.Errorf("创建临时索引文件失败: %w", err)
	}
	tmpIdxPath := tmpIdxFile.Name()
	_ = tmpIdxFile.Close()
	_ = os.Remove(tmpIdxPath)
	defer os.Remove(tmpIdxPath)

	env := append(os.Environ(), "GIT_INDEX_FILE="+tmpIdxPath)

	readCmd := exec.Command("git", "read-tree", treeOID)
	readCmd.Dir = repoDir
	readCmd.Env = env
	if out, readErr := readCmd.CombinedOutput(); readErr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", nil, fmt.Errorf("加载 Git 暂存区树快照 %s 失败: %s: %w", treeOID, strings.TrimSpace(string(out)), readErr)
	}

	prefix := filepath.ToSlash(tmpDir)
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	cmd := exec.Command("git", "checkout-index", "-a", "-f", "--prefix="+prefix)
	cmd.Dir = repoDir
	cmd.Env = env
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", nil, fmt.Errorf("导出 Git 暂存区快照失败: %s: %w", strings.TrimSpace(string(out)), runErr)
	}
	cleanup := func() {
		_ = os.RemoveAll(tmpDir)
	}
	return tmpDir, treeOID, cleanup, nil
}

func getStagedChangesFromTree(repoDir, baseTreeOID, treeOID string) ([]git.StagedChange, error) {
	baseRef := strings.TrimSpace(baseTreeOID)
	if baseRef == "" {
		var err error
		baseRef, err = resolveBaseTreeOID(repoDir)
		if err != nil {
			return nil, err
		}
	}

	diffCmd := exec.Command("git", "diff-tree", "-r", "-M", "--no-commit-id", "--name-status", "-z", baseRef, treeOID)
	diffCmd.Dir = repoDir
	out, err := diffCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("比较暂存区树快照变更失败: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return parseDiffTreeNameStatusZ(out), nil
}

func parseDiffTreeNameStatusZ(out []byte) []git.StagedChange {
	tokens := strings.Split(string(out), "\x00")
	var changes []git.StagedChange
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "" {
			continue
		}
		status := tok
		if len(status) > 0 && (status[0] == 'R' || status[0] == 'C') {
			if i+2 >= len(tokens) {
				break
			}
			oldPath := tokens[i+1]
			newPath := tokens[i+2]
			i += 2
			changes = append(changes, git.StagedChange{
				Status:  string(status[0]),
				OldPath: filepath.ToSlash(oldPath),
				Path:    filepath.ToSlash(newPath),
			})
			continue
		}
		if i+1 >= len(tokens) {
			break
		}
		pathTok := tokens[i+1]
		i++
		if pathTok == "" {
			continue
		}
		changes = append(changes, git.StagedChange{
			Status: string(status[0]),
			Path:   filepath.ToSlash(pathTok),
		})
	}
	return changes
}

func getCommitChanges(repoDir, commitSHA string) ([]git.StagedChange, bool) {
	parentCmd := exec.Command("git", "rev-list", "--parents", "-n", "1", commitSHA)
	parentCmd.Dir = repoDir
	parentOut, err := parentCmd.Output()
	if err != nil {
		return nil, false
	}
	if len(strings.Fields(string(parentOut))) > 2 {
		return nil, false
	}

	diffCmd := exec.Command("git", "diff-tree", "--root", "-r", "-M", "--no-commit-id", "--name-status", "-z", commitSHA)
	diffCmd.Dir = repoDir
	out, err := diffCmd.Output()
	if err != nil || len(out) == 0 {
		return nil, false
	}
	changes := parseDiffTreeNameStatusZ(out)
	return changes, len(changes) > 0
}

func getWorktreeChangedPaths(repoDir string) ([]string, bool) {
	if !git.IsGitRepo() {
		return nil, false
	}
	cmd := exec.Command("git", "--no-optional-locks", "-C", repoDir, "status", "--porcelain=v1", "-z", "-uall")
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, false
	}
	tokens := strings.Split(string(out), "\x00")
	var paths []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "" {
			continue
		}
		if len(tok) < 4 || tok[2] != ' ' {
			return nil, false
		}
		p := filepath.ToSlash(tok[3:])
		if p == "" || strings.HasSuffix(p, "/") {
			return nil, false
		}
		paths = append(paths, p)
		if tok[0] == 'R' || tok[0] == 'C' || tok[1] == 'R' || tok[1] == 'C' {
			if i+1 >= len(tokens) {
				return nil, false
			}
			i++
			oldP := filepath.ToSlash(tokens[i])
			if oldP == "" || strings.HasSuffix(oldP, "/") {
				return nil, false
			}
			paths = append(paths, oldP)
		}
	}
	return paths, len(paths) > 0
}

func detectPureDocsChanges(workDir string, isStaged bool, stagedChanges []git.StagedChange, commitSHA string) (bool, int) {
	if isStaged {
		if len(stagedChanges) == 0 {
			return false, 0
		}
		for _, ch := range stagedChanges {
			if !isPureDocPath(ch.Path) {
				return false, 0
			}
			if strings.TrimSpace(ch.OldPath) != "" && !isPureDocPath(ch.OldPath) {
				return false, 0
			}
		}
		return true, len(stagedChanges)
	}
	if commitSHA != "" {
		changes, ok := getCommitChanges(workDir, commitSHA)
		if !ok || len(changes) == 0 {
			return false, 0
		}
		for _, ch := range changes {
			if !isPureDocPath(ch.Path) {
				return false, 0
			}
			if strings.TrimSpace(ch.OldPath) != "" && !isPureDocPath(ch.OldPath) {
				return false, 0
			}
		}
		return true, len(changes)
	}
	paths, ok := getWorktreeChangedPaths(workDir)
	if !ok || len(paths) == 0 {
		return false, 0
	}
	for _, p := range paths {
		if !isPureDocPath(p) {
			return false, 0
		}
	}
	return true, len(paths)
}

func isPureDocPath(rawPath string) bool {
	p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rawPath)), "./")
	if p == "" || strings.HasSuffix(p, "/") {
		return false
	}
	lower := strings.ToLower(p)
	if strings.HasPrefix(lower, "internal/templates/") {
		return false
	}
	segs := strings.Split(lower, "/")
	for _, seg := range segs[:len(segs)-1] {
		switch seg {
		case "templates", "testdata", "fixtures", "__fixtures__", "__snapshots__", ".github", ".gitlab", ".agate":
			return false
		}
	}
	base := segs[len(segs)-1]
	if strings.HasSuffix(base, ".txt") {
		if base == "cmakelists.txt" || base == "meson_options.txt" || base == "meson.options.txt" || strings.HasPrefix(base, "requirements") || strings.HasPrefix(base, "constraints") || strings.HasSuffix(base, "-requirements.txt") {
			return false
		}
		for _, segment := range segs[:len(segs)-1] {
			if segment == "requirements" || segment == "constraints" {
				return false
			}
		}
	}
	switch base {
	case "license", "notice", "authors", "changelog":
		return true
	}
	switch filepath.Ext(base) {
	case ".md", ".markdown", ".mdx", ".txt", ".rst", ".adoc":
		return true
	default:
		return false
	}
}

func init() {
	verifyCmd.Flags().BoolVar(&flagSkipGuard, "skip-guard", false, "跳过 Phase 0 安全红线与代码洁癖前置扫描")
	verifyCmd.Flags().BoolVar(&flagStrict, "strict", false, "严格模式：要求必须存在并执行有效的测试套件或自检脚本，无测试时拒绝交付")
	verifyCmd.Flags().BoolVar(&flagStaged, "staged", false, "仅针对 Git 暂存区 (Index) 待提交文件进行高精度定向审查")
	verifyCmd.Flags().BoolVar(&flagReport, "report", false, "自检完成后自动在 .ai-memory/reviews/ 生成自包含 HTML 审查物证报告")
	verifyCmd.Flags().BoolVar(&flagResumeAfterBreak, "resume-after-break", false, "由人类确认后解除两振熔断并重新执行自检")
	verifyCmd.Flags().BoolVar(&flagStaticOnly, "static-only", false, "仅执行 Phase 0 静态安全与代码洁癖审计，跳过动态测试与构建（不解除两振熔断）")
	verifyCmd.Flags().StringVar(&flagVerifyCommit, "commit", "", "针对指定 Git 提交对象执行隔离快照验证（用于 pre-push 绑定待推送提交）")
	rootCmd.AddCommand(verifyCmd)
}
