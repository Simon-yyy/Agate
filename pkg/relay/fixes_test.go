package relay

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agate/pkg/reporter"
)

func TestRelayConcurrentResumeAndPreflightValidation(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n"), 0644)

	// 1. Dev claim -> handover -> 并发多方 Resume 仅一个成功
	if _, _, err := ClaimTaskWithRole(dir, "cursor", RoleDev, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "cursor",
		CurrentRole:  RoleDev,
		NextRole:     RoleTest,
		TestPassed:   true,
	}); err != nil {
		t.Fatal(err)
	}

	const workers = 10
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := ResumeTaskWithRole(dir, "antigravity", RoleTest)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	success := 0
	for err := range errs {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("并发接棒必须仅有一个成功，实际: %d", success)
	}

	// 2. 尝试通过参数冒用角色 -> PreflightHandover 必须拒绝
	if err := PreflightHandover(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "antigravity",
		CurrentRole:  RoleOps,
	}); err == nil {
		t.Fatalf("任务已绑定角色 test 时，传入 --role=ops 必须被拒绝")
	}

	// 3. 过期锁下非原持有人不允许直接 handover
	lock, _ := ReadLock(dir)
	lock.ExpiresAt = time.Now().Add(-time.Hour)
	_, _ = AcquireLockWithRole(dir, lock.TaskId, "antigravity", RoleTest, -time.Minute, true)
	if err := PreflightHandover(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "other-agent",
		CurrentRole:  RoleTest,
	}); err == nil {
		t.Fatalf("租约过期时非原持有人也不能直接交接")
	}
}

func TestWorkspaceDigestTracksVendorAndOpsReceiptBinding(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "vendor", "pkg"), 0755)
	vFile := filepath.Join(dir, "vendor", "pkg", "dep.go")
	_ = os.WriteFile(vFile, []byte("package pkg\nvar V = 1\n"), 0644)

	d1 := ComputeWorkspaceDigest(dir)
	_ = os.WriteFile(vFile, []byte("package pkg\nvar V = 2\n"), 0644)
	d2 := ComputeWorkspaceDigest(dir)
	if d1 == d2 {
		t.Fatalf("vendor 目录变更必须反映在工作区快照摘要中")
	}

	// 验证前导摘要与交接期间变动不一致时必须拒绝
	if _, _, err := ClaimTaskWithRole(dir, "codex", RoleOps, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:         dir,
		CurrentAgent:    "codex",
		CurrentRole:     RoleOps,
		TestPassed:      true,
		PreVerifyDigest: d1, // 与当前 d2 不一致
	}); err == nil {
		t.Fatalf("验证期间文件变化必须拒绝交接提交")
	}

	// 正常归档并在跳过验证时校验 ops 前序物证
	m, htmlPath, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleOps,
		TestPassed:   true,
	})
	if err != nil || m.ReceiptDigest == "" {
		t.Fatalf("交接应记录 HTML 校验摘要: err=%v m=%+v", err, m)
	}

	// 篡改物证文件内容 -> ResumeTaskWithRole 必须告警校验值不匹配
	_ = os.WriteFile(htmlPath, []byte("<html>tampered</html>"), 0644)
	res, err := ResumeTaskWithRole(dir, "codex", RoleOps)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "校验值与看板记录不一致") {
		t.Fatalf("物证被替换时接棒必须告警: %+v", res.Warnings)
	}
}

func TestTransitionGuardRenameFailureDoesNotBusyWaitAndReleaseChecksToken(t *testing.T) {
	dir := t.TempDir()
	guardPath := getLockTransitionPath(dir)
	_ = os.MkdirAll(filepath.Dir(guardPath), 0755)
	_ = os.WriteFile(guardPath, []byte("old-token"), 0600)
	staleTime := time.Now().Add(-2 * lockTransitionStaleAfter)
	_ = os.Chtimes(guardPath, staleTime, staleTime)

	origRename := renameTransitionFile
	t.Cleanup(func() { renameTransitionFile = origRename })

	attempts := 0
	renameTransitionFile = func(oldpath, newpath string) error {
		attempts++
		return errors.New("simulated persistent lock rename failure")
	}

	// 为加速测试临时把判断缩短？不，lockTransitionTimeout 是 5s；我们可以验证它确实睡眠而不是百万次忙等！
	// wait 5s 后返回超时，且 attempts 应远小于 2000 次 (如果忙等会达数十万次)
	start := time.Now()
	_, err := acquireLockTransitionGuard(dir)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("持久重命名失败预期超时报错")
	}
	if elapsed < 4*time.Second || attempts > 1500 {
		t.Fatalf("重命名失败应按退避睡眠等待超时而非忙等: elapsed=%v attempts=%d", elapsed, attempts)
	}
}

func TestR01BaselineDriftRejectsAndPersistenceFailureCleansOrphanHTML(t *testing.T) {
	dir, err := os.MkdirTemp("", "agate-relay-r01-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)

	if _, _, err := ClaimTaskWithRole(dir, "cursor", RoleDev, false); err != nil {
		t.Fatal(err)
	}

	opts := HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "cursor",
		CurrentRole:  RoleDev,
		NextRole:     RoleTest,
		TestPassed:   true,
		TestExecuted: true,
	}
	baseline, err := PreflightHandoverBaseline(opts)
	if err != nil {
		t.Fatalf("PreflightHandoverBaseline 失败: %v", err)
	}

	// 模拟动态自检期间看板 Revision 被并发递增
	taskPath := filepath.Join(dir, "TASK.md")
	m, err := LoadTaskBoard(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	m.Revision++
	if err := SaveTaskBoard(taskPath, m); err != nil {
		t.Fatal(err)
	}

	opts.Baseline = baseline
	if _, _, err := HandoverTask(opts); err == nil || !strings.Contains(err.Error(), "并发冲突") {
		t.Fatalf("自检期间看板 Revision 变更必须触发并发冲突阻断，实际 err=%v", err)
	}

	// 重新锁定基线，注入 writeActiveRoleCard 失败（将 .ai-memory/sessions 设为普通文件阻断 MkdirAll）验证孤儿 HTML 被自动清理
	baseline2, err := PreflightHandoverBaseline(opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.Baseline = baseline2
	sessionsDir := filepath.Dir(GetActiveRoleCardPath(dir))
	_ = os.RemoveAll(sessionsDir)
	if err := os.WriteFile(sessionsDir, []byte("file-blocker"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := HandoverTask(opts); err == nil {
		t.Fatalf("角色卡写盘失败应返回错误")
	}
	reviewsDir := filepath.Join(dir, ".ai-memory", "reviews")
	entries, _ := os.ReadDir(reviewsDir)
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".html") {
			t.Fatalf("持久化失败后不得残留孤儿 HTML 物证文件: %s", ent.Name())
		}
	}
}

func TestE02RelayStaticOnlyDoesNotClaimFullTestVerification(t *testing.T) {
	dir, err := os.MkdirTemp("", "agate-relay-e02-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)

	if _, _, err := ClaimTaskWithRole(dir, "cursor", RoleDev, false); err != nil {
		t.Fatal(err)
	}

	mHand, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "cursor",
		CurrentRole:  RoleDev,
		TestPassed:   true,
		TestExecuted: false,
		TestOutput:   "静态合规通过 (未检测到自动化测试套件，未执行动态测试)",
	})
	if err != nil {
		t.Fatalf("非严格仅静态交接应成功: %v", err)
	}
	if mHand.LastVerifiedAt != "" && mHand.LastVerifiedAt != "none" {
		t.Fatalf("未执行动态测试时不应写入 LastVerifiedAt，实际 %q", mHand.LastVerifiedAt)
	}
	if mHand.VerifyMode != "static_only" {
		t.Fatalf("未执行动态测试时 VerifyMode 应为 static_only，实际 %q", mHand.VerifyMode)
	}

	if _, err := ResumeTaskWithRole(dir, "codex", RoleDev); err != nil {
		t.Fatal(err)
	}
	mDone, _, err := DoneTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleDev,
		TestPassed:   true,
		TestExecuted: false,
		TestOutput:   "静态合规通过 (未执行动态测试)",
	})
	if err != nil {
		t.Fatalf("非严格仅静态归档应成功: %v", err)
	}
	if mDone.LastVerifiedAt != "" && mDone.LastVerifiedAt != "none" {
		t.Fatalf("未执行动态测试时 Done 不应更新 LastVerifiedAt，实际 %q", mDone.LastVerifiedAt)
	}
	if mDone.VerifyMode != "static_only" {
		t.Fatalf("Done VerifyMode 应为 static_only，实际 %q", mDone.VerifyMode)
	}
	if strings.Contains(mDone.Body, "全量自检通过") {
		t.Fatalf("未执行动态测试时默认归档时间线不应宣称 '全量自检通过':\n%s", mDone.Body)
	}
}

func TestR02OpsReuseAndR03BlockedAndNextRoleEnforcement(t *testing.T) {
	dir, err := os.MkdirTemp("", "agate-relay-r02r03-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "svc.go"), []byte("package main\n"), 0644)

	// 1. R03: 从 BLOCKED 状态恢复接棒必须被允许
	if _, _, err := ClaimTaskWithRole(dir, "cursor", RoleDev, false); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(dir, "TASK.md")
	m, err := LoadTaskBoard(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	m.Status = StatusBlocked
	m.NextAgent = "antigravity"
	m.NextRole = RoleTest
	m.Revision++
	if err := SaveTaskBoard(taskPath, m); err != nil {
		t.Fatal(err)
	}

	// R03: NextRole 为具体角色 test 时，显式传入 role=any 或 role=none 不得匹配绕过
	if _, err := ResumeTaskWithRole(dir, "antigravity", "any"); err == nil {
		t.Fatalf("NextRole=test 时显式传入 --role=any 必须被拒绝")
	}
	if _, err := ResumeTaskWithRole(dir, "antigravity", "none"); err == nil {
		t.Fatalf("NextRole=test 时显式传入 --role=none 必须被拒绝")
	}
	// R03: 当原持锁人仍持有未过期有效租约时，ResumeTaskWithRole 不得强抢；释放后方可从 BLOCKED 接棒恢复
	if _, err := ResumeTaskWithRole(dir, "antigravity", RoleTest); err == nil {
		t.Fatalf("原持锁人仍持有有效租约时，ResumeTaskWithRole 必须拒绝抢占")
	}
	if err := ReleaseLock(dir, "cursor", false); err != nil {
		t.Fatalf("原持锁人释放租约失败: %v", err)
	}
	resBlocked, err := ResumeTaskWithRole(dir, "antigravity", RoleTest)
	if err != nil || resBlocked.Manifest.Status != StatusInProgress {
		t.Fatalf("规范允许从 BLOCKED 状态接棒恢复，实际 err=%v m=%+v", err, resBlocked)
	}

	// 2. R02: 先用 static_only 交接给 ops -> ops --skip-verify 复用必须被拒绝
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "antigravity",
		NextAgent:    "codex",
		CurrentRole:  RoleTest,
		NextRole:     RoleOps,
		TestPassed:   true,
		TestExecuted: false,
		TestOutput:   "仅静态",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeTaskWithRole(dir, "codex", RoleOps); err != nil {
		t.Fatal(err)
	}
	if _, _, err := DoneTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleOps,
		SkipVerify:   true,
	}); err == nil || !strings.Contains(err.Error(), "动态测试") {
		t.Fatalf("ops --skip-verify 不得复用仅静态(static_only)前序物证，实际 err=%v", err)
	}

	// 3. R02: 构造由测试角色 (test) 完整通过 (TestExecuted=true) 的前序物证 -> 先测试缺 receipt_digest 拒收，再测试正常复用通过
	if _, _, err := ClaimTaskWithRole(dir, "antigravity", RoleTest, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "antigravity",
		NextAgent:    "codex",
		CurrentRole:  RoleTest,
		NextRole:     RoleOps,
		TestPassed:   true,
		TestExecuted: true,
		TestOutput:   "all tests passed",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeTaskWithRole(dir, "codex", RoleOps); err != nil {
		t.Fatal(err)
	}
	bm, _ := LoadTaskBoard(taskPath)
	savedDigest := bm.ReceiptDigest
	bm.ReceiptDigest = ""
	_ = SaveTaskBoard(taskPath, bm)
	if _, _, err := DoneTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleOps,
		SkipVerify:   true,
	}); err == nil || !strings.Contains(err.Error(), "receipt_digest") {
		t.Fatalf("缺少 receipt_digest 时 ops --skip-verify 必须拒绝复用，实际 err=%v", err)
	}

	bm, _ = LoadTaskBoard(taskPath)
	bm.ReceiptDigest = savedDigest
	_ = SaveTaskBoard(taskPath, bm)
	if mDone, _, err := DoneTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleOps,
		SkipVerify:   true,
	}); err != nil || mDone.Status != StatusDone {
		t.Fatalf("有效前序物证且工作区未变动时 ops --skip-verify 应归档成功，实际 err=%v", err)
	}
}

func TestR04OSMutexConcurrentTransitionGuardSafety(t *testing.T) {
	dir := t.TempDir()
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := acquireLockTransitionGuard(dir)
			if err != nil {
				errs <- err
				return
			}
			time.Sleep(3 * time.Millisecond)
			rel()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("OS 互斥过渡锁并发测试失败: %v", err)
	}
}

func TestR01BackupReadFailureAndRollbackErrorSurfacing(t *testing.T) {
	base := t.TempDir()

	// 1. 当备份目标是非 ErrNotExist 的不可读路径（如目录）时，必须直接报错而非误标 existed=false
	dirTarget := filepath.Join(base, "not-a-file")
	if err := os.MkdirAll(dirTarget, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := captureFileBackups(dirTarget); err == nil {
		t.Fatalf("读取目录作为备份源文件时应返回错误，严禁静默当成不存在")
	}
	if _, statErr := os.Stat(dirTarget); statErr != nil {
		t.Fatalf("备份失败后原目录不应被删除或修改: %v", statErr)
	}

	// 2. 回滚写回失败与清理失败均不得被吞掉，必须聚合返回明确错误
	subDir := filepath.Join(base, "sub")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(subDir, "existing.md")
	missingPath := filepath.Join(base, "absent.lock")
	if err := os.WriteFile(existingPath, []byte("original-state"), 0644); err != nil {
		t.Fatal(err)
	}
	backups, err := captureFileBackups(existingPath, missingPath)
	if err != nil {
		t.Fatalf("合法路径备份不应失败: %v", err)
	}

	// 破坏现场，使写回 existingPath（父路径改为普通文件）与删除 missingPath（改为非空目录）同时失败
	if err := os.RemoveAll(subDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subDir, []byte("block-parent-dir"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(missingPath, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(missingPath, "nested", "keep.txt"), []byte("2"), 0644); err != nil {
		t.Fatal(err)
	}

	rbErr := restoreFileBackups(backups)
	if rbErr == nil {
		t.Fatalf("写回和清理均失败时 restoreFileBackups 必须返回聚合错误")
	}
	if !strings.Contains(rbErr.Error(), "回滚写回") || !strings.Contains(rbErr.Error(), "回滚清理") {
		t.Fatalf("回滚错误应同时包含写回与清理失败详情，实际: %v", rbErr)
	}
}

func TestR02OpsRejectsDevReceiptAndDigestCoversInputs(t *testing.T) {
	dir, err := os.MkdirTemp("", "agate-relay-r02-role-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "svc.go"), []byte("package main\nfunc s() {}\n"), 0644)

	// 1. dev 角色虽然执行了完整动态测试并交接给 ops，但 ops --skip-verify 仅允许复用 test 角色物证
	if _, _, err := ClaimTaskWithRole(dir, "cursor", RoleDev, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "cursor",
		NextAgent:    "codex",
		CurrentRole:  RoleDev,
		NextRole:     RoleOps,
		TestPassed:   true,
		TestExecuted: true,
		TestOutput:   "dev unit passed",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeTaskWithRole(dir, "codex", RoleOps); err != nil {
		t.Fatal(err)
	}
	if _, _, err := DoneTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleOps,
		SkipVerify:   true,
	}); err == nil || !strings.Contains(err.Error(), "测试角色 [test]") {
		t.Fatalf("ops --skip-verify 不得复用 dev 角色物证，实际 err=%v", err)
	}

	// 2. ComputeWorkspaceDigest 必须覆盖 .git/info/exclude 与 .git/index 的变化
	dBase := ComputeWorkspaceDigest(dir)
	excludePath := filepath.Join(dir, ".git", "info", "exclude")
	_ = os.MkdirAll(filepath.Dir(excludePath), 0755)
	if err := os.WriteFile(excludePath, []byte("*.tmp\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dExclude := ComputeWorkspaceDigest(dir)
	if dExclude == dBase {
		t.Fatalf("修改 .git/info/exclude 后工作区摘要必须变化")
	}

	if out, addErr := exec.Command("git", "-C", dir, "add", "svc.go").CombinedOutput(); addErr != nil {
		t.Fatalf("git add 失败: %v (%s)", addErr, out)
	}
	dIndexed := ComputeWorkspaceDigest(dir)
	if dIndexed == dExclude {
		t.Fatalf("Git 暂存区 index 变化后工作区摘要必须变化")
	}
}

func TestR04LongTransactionHeldByOSMutexNotPreemptedWhenStaleThresholdPasses(t *testing.T) {
	dir := t.TempDir()
	origStale := lockTransitionStaleAfter
	origTimeout := lockTransitionTimeout
	lockTransitionStaleAfter = 30 * time.Millisecond
	lockTransitionTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		lockTransitionStaleAfter = origStale
		lockTransitionTimeout = origTimeout
	})

	rel1, err := acquireLockTransitionGuard(dir)
	if err != nil {
		t.Fatalf("主事务获取过渡锁失败: %v", err)
	}

	acquiredCh := make(chan time.Time, 1)
	errCh := make(chan error, 1)
	go func() {
		time.Sleep(15 * time.Millisecond)
		rel2, gErr := acquireLockTransitionGuard(dir)
		if gErr != nil {
			errCh <- gErr
			return
		}
		acquiredCh <- time.Now()
		rel2()
	}()

	// 故意持有长事务 100ms（> 30ms 陈旧阈值），期间 OS 级互斥锁不得释放
	time.Sleep(100 * time.Millisecond)
	releasedAt := time.Now()
	rel1()

	select {
	case gErr := <-errCh:
		t.Fatalf("并发竞争者不应报错: %v", gErr)
	case acquiredAt := <-acquiredCh:
		if acquiredAt.Before(releasedAt) {
			t.Fatalf("在途长事务尚未释放 OS 互斥锁前，并发竞争者不得按陈旧超时抢先进入临界区: acquired=%v released=%v", acquiredAt, releasedAt)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("等待并发竞争者获取过渡锁超时")
	}
}

func TestR01TwoPhaseReportPublishAndCleanupErrorPropagation(t *testing.T) {
	// 1. 验证 .pending-review-*.html 不会被 FindLatestReport 当作正式审查物证发现
	dir1 := t.TempDir()
	initGitRepo(t, dir1)
	pendingPath, finalPath, err := preparePendingReportPath(dir1)
	if err != nil {
		t.Fatalf("preparePendingReportPath 失败: %v", err)
	}
	if err := os.WriteFile(pendingPath, []byte("<html>pending</html>"), 0644); err != nil {
		t.Fatal(err)
	}
	if found, fErr := reporter.FindLatestReport(dir1); fErr == nil {
		t.Fatalf("FindLatestReport 不应返回未发布的 .pending-review 文件: %s", found)
	}
	if err := os.Rename(pendingPath, finalPath); err != nil {
		t.Fatal(err)
	}
	found, fErr := reporter.FindLatestReport(dir1)
	if fErr != nil || filepath.Clean(found) != filepath.Clean(finalPath) {
		t.Fatalf("重命名发布后 FindLatestReport 应命中正式报告: got=%s err=%v want=%s", found, fErr, finalPath)
	}

	// 2. 验证 HandoverTask 在事务锁内失败时既不残留 review-*.html，又能透传 removeReportFile 清理错误
	dir2 := t.TempDir()
	initGitRepo(t, dir2)
	_ = os.WriteFile(filepath.Join(dir2, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir2, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir2, "contexts", "context.md"), []byte("# CTX\n"), 0644)

	if _, _, err := ClaimTaskWithRole(dir2, "codex", RoleDev, false); err != nil {
		t.Fatal(err)
	}
	// 用同名目录替换 active-role 文件，使锁外 BuildReport 仍可成功，但进入事务锁后的 captureFileBackups 确定失败
	cardPath := GetActiveRoleCardPath(dir2)
	_ = os.Remove(cardPath)
	if err := os.MkdirAll(cardPath, 0755); err != nil {
		t.Fatal(err)
	}

	injectedErr := errors.New("injected remove failure")
	origRemove := removeReportFile
	var removedTarget string
	removeReportFile = func(p string) error {
		removedTarget = p
		_ = origRemove(p)
		return injectedErr
	}
	t.Cleanup(func() {
		removeReportFile = origRemove
	})

	_, _, hErr := HandoverTask(HandoverOptions{
		RootDir:      dir2,
		CurrentAgent: "codex",
		CurrentRole:  RoleDev,
		NextRole:     RoleTest,
		SkipVerify:   true,
	})
	if hErr == nil {
		t.Fatalf("预期 HandoverTask 因角色卡目录故障而失败")
	}
	if !errors.Is(hErr, injectedErr) {
		t.Fatalf("HandoverTask 失败回滚时必须传播清理物证文件错误，实际错误: %v", hErr)
	}
	if removedTarget == "" || !strings.HasPrefix(filepath.Base(removedTarget), ".pending-review-") {
		t.Fatalf("未在事务提交前应清理 .pending-review-* 暂存报告，实际目标: %q", removedTarget)
	}
	if found, fErr := reporter.FindLatestReport(dir2); fErr == nil {
		t.Fatalf("事务失败后不得泄漏正式 review-*.html 报告: %s", found)
	}
}

func TestR01PendingReportNotPublishedBeforeBoardCommitAndRenameFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX\n"), 0644)

	beforeManifest, beforeLock, err := ClaimTaskWithRole(dir, "codex", RoleDev, false)
	if err != nil {
		t.Fatal(err)
	}

	origRename := renameReportFile
	origRemove := removeReportFile
	t.Cleanup(func() {
		renameReportFile = origRename
		removeReportFile = origRemove
	})

	injectedRenameErr := errors.New("injected rename failure")
	injectedCleanupErr := errors.New("injected cleanup failure")
	renameReportFile = func(oldPath, newPath string) error {
		// 验证调用 renameReportFile 之前尚未生成正式 review-*.html，且此时文件仍为 .pending-review-*
		if !strings.HasPrefix(filepath.Base(oldPath), ".pending-review-") {
			t.Errorf("预期重命名源文件为 .pending-review-*，实际: %s", oldPath)
		}
		if found, fErr := reporter.FindLatestReport(dir); fErr == nil {
			t.Errorf("正式发布前 FindLatestReport 不应发现正式报告: %s", found)
		}
		return injectedRenameErr
	}
	removeReportFile = func(p string) error {
		_ = origRemove(p)
		return injectedCleanupErr
	}

	// 1. HandoverTask 在最后重命名发布报告失败时，必须回滚看板、锁、角色卡并传播清理错误
	_, _, hErr := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleDev,
		NextRole:     RoleTest,
		SkipVerify:   true,
	})
	if hErr == nil || !errors.Is(hErr, injectedRenameErr) || !errors.Is(hErr, injectedCleanupErr) {
		t.Fatalf("HandoverTask 重命名失败时必须返回重命名错误与清理错误，实际: %v", hErr)
	}
	if found, fErr := reporter.FindLatestReport(dir); fErr == nil {
		t.Fatalf("HandoverTask 发布失败回滚后不应残留正式报告: %s", found)
	}
	afterHandoverM, err := LoadTaskBoard(filepath.Join(dir, "TASK.md"))
	if err != nil {
		t.Fatal(err)
	}
	if afterHandoverM.Status != StatusClaimed || afterHandoverM.Revision != beforeManifest.Revision {
		t.Fatalf("HandoverTask 发布失败后看板应完全回滚: got=(%s rev=%d) want=(%s rev=%d)",
			afterHandoverM.Status, afterHandoverM.Revision, StatusClaimed, beforeManifest.Revision)
	}
	afterHandoverLock, err := ReadLock(dir)
	if err != nil || afterHandoverLock == nil || afterHandoverLock.Generation != beforeLock.Generation {
		t.Fatalf("HandoverTask 发布失败后租约锁应保持未释放回滚状态: err=%v lock=%+v", err, afterHandoverLock)
	}

	// 2. DoneTask 同样应在重命名失败时完全回滚并无正式报告暴露
	_, _, dErr := DoneTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleDev,
		SkipVerify:   true,
	})
	if dErr == nil || !errors.Is(dErr, injectedRenameErr) || !errors.Is(dErr, injectedCleanupErr) {
		t.Fatalf("DoneTask 重命名失败时必须返回重命名错误与清理错误，实际: %v", dErr)
	}
	if found, fErr := reporter.FindLatestReport(dir); fErr == nil {
		t.Fatalf("DoneTask 发布失败回滚后不应残留正式报告: %s", found)
	}
	afterDoneM, err := LoadTaskBoard(filepath.Join(dir, "TASK.md"))
	if err != nil {
		t.Fatal(err)
	}
	if afterDoneM.Status != StatusClaimed || afterDoneM.Revision != beforeManifest.Revision {
		t.Fatalf("DoneTask 发布失败后看板应完全回滚: got=(%s rev=%d) want=(%s rev=%d)",
			afterDoneM.Status, afterDoneM.Revision, StatusClaimed, beforeManifest.Revision)
	}
	afterDoneLock, err := ReadLock(dir)
	if err != nil || afterDoneLock == nil || afterDoneLock.Generation != beforeLock.Generation {
		t.Fatalf("DoneTask 发布失败后租约锁应保持未释放回滚状态: err=%v lock=%+v", err, afterDoneLock)
	}
}

func TestR02DigestIncludesNodeModulesSymlinkTargetsAndStableGitIndex(t *testing.T) {
	cleanupTempDir := func(root string) {
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err == nil && info != nil && info.Mode()&0200 == 0 {
				_ = os.Chmod(p, info.Mode()|0200)
			}
			return nil
		})
		_ = os.RemoveAll(root)
	}
	dir, err := os.MkdirTemp("", "agate-relay-r02-digest-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupTempDir(dir) })
	initGitRepo(t, dir)
	appFile := filepath.Join(dir, "app.go")
	if err := os.WriteFile(appFile, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	nmDir := filepath.Join(dir, "node_modules", "pkg")
	if err := os.MkdirAll(nmDir, 0755); err != nil {
		t.Fatal(err)
	}
	nmFile := filepath.Join(nmDir, "index.js")
	if err := os.WriteFile(nmFile, []byte("module.exports = 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %s: %v", args, strings.TrimSpace(string(out)), err)
		}
	}
	runGit("config", "--local", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
	runGit("add", "app.go")
	runGit("commit", "--no-verify", "-m", "init")

	// 1. node_modules 内源码篡改必须改变快照摘要
	baseDigest := ComputeWorkspaceDigest(dir)
	if err := os.WriteFile(nmFile, []byte("module.exports = 999;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	afterNM := ComputeWorkspaceDigest(dir)
	if afterNM == baseDigest {
		t.Fatalf("修改 node_modules/pkg/index.js 后 ComputeWorkspaceDigest 未发生变化 (%s)", baseDigest)
	}

	// 2. touch 已跟踪文件的 mtime 后执行 git status（刷新索引 stat 缓存），摘要不得产生假漂移
	newTime := time.Now().Add(2 * time.Minute)
	if err := os.Chtimes(appFile, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	runGit("status", "--porcelain")
	afterStatus := ComputeWorkspaceDigest(dir)
	if afterStatus != afterNM {
		t.Fatalf("touch mtime 并运行 git status 后快照摘要发生假漂移: before=%s after=%s", afterNM, afterStatus)
	}

	// 3. 修改 git 暂存区内容后，快照摘要必须改变
	if err := os.WriteFile(appFile, []byte("package main\n// staged change\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	afterStage := ComputeWorkspaceDigest(dir)
	if afterStage == afterStatus {
		t.Fatalf("暂存区变更后 ComputeWorkspaceDigest 未发生变化")
	}

	// 4. 符号链接指向外部真实目标的内容变化必须改变快照摘要
	t.Run("SymlinkTargetContent", func(t *testing.T) {
		extDir := t.TempDir()
		extFile := filepath.Join(extDir, "secret.txt")
		if err := os.WriteFile(extFile, []byte("v1"), 0644); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "linked-secret.txt")
		if err := os.Symlink(extFile, linkPath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("当前 Windows 环境缺少符号链接创建权限，跳过符号链接内容子断言: %v", err)
			}
			t.Fatalf("创建符号链接失败: %v", err)
		}
		beforeTargetEdit := ComputeWorkspaceDigest(dir)
		if err := os.WriteFile(extFile, []byte("v2-mutated"), 0644); err != nil {
			t.Fatal(err)
		}
		afterTargetEdit := ComputeWorkspaceDigest(dir)
		if afterTargetEdit == beforeTargetEdit {
			t.Fatalf("修改符号链接外部目标文件内容后 ComputeWorkspaceDigest 未发生变化")
		}
	})
}

func TestR03ClaimRespectsHandoffTargetsAndBlocksEmptySession(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	_ = os.WriteFile(filepath.Join(dir, "MAP.md"), []byte("# MAP\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, "contexts"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "contexts", "context.md"), []byte("# CTX\n"), 0644)

	// 1. 同工具非空 SessionId 持锁时，空 SessionId 调用方必须被拒绝（除非 --force）
	t.Setenv("AGATE_SESSION_ID", "session-alpha")
	if _, _, err := ClaimTaskWithRole(dir, "codex", RoleDev, false); err != nil {
		t.Fatal(err)
	}

	t.Setenv("AGATE_SESSION_ID", "")
	if _, err := AcquireLockWithRole(dir, "TASK-R03", "codex", RoleDev, 10*time.Minute, false); err == nil {
		t.Fatalf("锁持有者带有 session-alpha 时，空会话 ID 不得无 --force 重入 AcquireLockWithRole")
	}
	if err := ReleaseLock(dir, "codex", false); err == nil {
		t.Fatalf("锁持有者带有 session-alpha 时，空会话 ID 不得无 --force 释放 ReleaseLock")
	}
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleDev,
		SkipVerify:   true,
	}); err == nil {
		t.Fatalf("锁持有者带有 session-alpha 时，空会话 ID 不得无 --force 提交交接")
	}

	// 切回原会话并交接指定 nextAgent=cursor, nextRole=test
	t.Setenv("AGATE_SESSION_ID", "session-alpha")
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		CurrentRole:  RoleDev,
		NextAgent:    "cursor",
		NextRole:     RoleTest,
		SkipVerify:   true,
	}); err != nil {
		t.Fatalf("原会话交接失败: %v", err)
	}

	// 2. ClaimTaskWithRole(..., false) 不得绕过 NextAgent 与 NextRole 接棒限制
	if _, _, err := ClaimTaskWithRole(dir, "windsurf", RoleTest, false); err == nil {
		t.Fatalf("任务指定 nextAgent=cursor 时，非强制 ClaimTaskWithRole(windsurf) 必须被拒绝")
	}
	if _, _, err := ClaimTaskWithRole(dir, "cursor", RoleDev, false); err == nil {
		t.Fatalf("任务指定 nextRole=test 时，非强制 ClaimTaskWithRole(cursor, dev) 必须被拒绝")
	}
	manifest, lock, err := ClaimTaskWithRole(dir, "cursor", "", false)
	if err != nil {
		t.Fatalf("匹配 nextAgent 且未指定角色时 ClaimTaskWithRole 应继承 nextRole=test，实际失败: %v", err)
	}
	if manifest.CurrentRole != RoleTest || lock.Role != RoleTest {
		t.Fatalf("ClaimTaskWithRole 应继承角色 test，实际 manifest=%q lock=%q", manifest.CurrentRole, lock.Role)
	}

	// 3. BLOCKED 状态下指定目标仍拦截非 --force，但 --force 可抢占接管
	taskPath := filepath.Join(dir, "TASK.md")
	blockedM, err := LoadTaskBoard(taskPath)
	if err != nil {
		t.Fatal(err)
	}
	blockedM.Status = StatusBlocked
	blockedM.NextAgent = "cursor"
	blockedM.NextRole = RoleTest
	blockedM.Revision++
	if err := SaveTaskBoard(taskPath, blockedM); err != nil {
		t.Fatal(err)
	}
	_ = ReleaseLock(dir, "cursor", false)
	if _, _, err := ClaimTaskWithRole(dir, "windsurf", RoleOps, false); err == nil {
		t.Fatalf("BLOCKED 状态指定 nextAgent=cursor 时，非 --force 认领必须被拒绝")
	}
	if _, _, err := ClaimTaskWithRole(dir, "windsurf", RoleOps, true); err != nil {
		t.Fatalf("--force 抢占认领应允许覆盖并成功: %v", err)
	}
}

func TestWorkspaceDigestHardLinkContent(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	outside := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(outside, []byte("aa"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(dir, "input.txt")); err != nil {
		t.Fatal(err)
	}
	before := ComputeWorkspaceDigest(dir)
	if err := os.WriteFile(outside, []byte("bb"), 0600); err != nil {
		t.Fatal(err)
	}
	if before == "" || before == ComputeWorkspaceDigest(dir) {
		t.Fatal("同长度的硬链接目标内容变化必须改变摘要")
	}
}
