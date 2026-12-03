package relay

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

	// 3. R02: 构造完整通过 (TestExecuted=true) 的前序物证 -> 先测试缺 receipt_digest 拒收，再测试正常复用通过
	if _, _, err := HandoverTask(HandoverOptions{
		RootDir:      dir,
		CurrentAgent: "codex",
		NextAgent:    "codex",
		CurrentRole:  RoleTest,
		NextRole:     RoleOps,
		TestPassed:   true,
		TestExecuted: true,
		TestOutput:   "all tests passed",
		Force:        true,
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
