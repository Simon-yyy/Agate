package reporter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agate/pkg/guard"
)

func TestReportSourcesAndPrivatePaths(t *testing.T) {
	root := initReporterTestGitRepo(t)
	put := func(path, body string) {
		t.Helper()
		name := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put("contexts/context.md", "COMMIT_CONTEXT")
	put("MEMORY.md", "PRIVATE_DELETE")
	put("notes/TASK.md", "PRIVATE_RENAME_FROM")
	put("readme.md", "PRIVATE_RENAME_TO")
	runGitForReporterTest(t, root, "add", ".")
	runGitForReporterTest(t, root, "commit", "-m", "历史快照")
	base := runGitForReporterTest(t, root, "rev-parse", "HEAD")
	put("contexts/context.md", "INDEX_CONTEXT")
	put("TASK.md", "PRIVATE_ADD")
	runGitForReporterTest(t, root, "rm", "MEMORY.md")
	runGitForReporterTest(t, root, "mv", "notes/TASK.md", "public.md")
	runGitForReporterTest(t, root, "mv", "readme.md", "notes/MEMORY.md")
	runGitForReporterTest(t, root, "add", ".")
	tree := runGitForReporterTest(t, root, "write-tree")
	runGitForReporterTest(t, root, "commit", "-m", "新快照")
	head := runGitForReporterTest(t, root, "rev-parse", "HEAD")
	put("contexts/context.md", "WORKTREE_CONTEXT")
	for _, tc := range []struct {
		opts ReportOptions
		want string
	}{
		{ReportOptions{CommitRef: base}, "COMMIT_CONTEXT"},
		{ReportOptions{Staged: true, StagedTreeOID: tree, StagedBaseTreeOID: base}, "INDEX_CONTEXT"},
		{ReportOptions{DiffHead: head, DiffBase: base}, "INDEX_CONTEXT"},
		{ReportOptions{}, "WORKTREE_CONTEXT"},
	} {
		opts := tc.opts
		opts.RootDir, opts.Shareable, opts.AuditResult = root, true, &guard.AuditResult{}
		opts.TestExecuted, opts.TestPassed = true, true
		path, data, err := BuildReport(opts)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if data.ContextContent != tc.want || !strings.Contains(string(raw), tc.want) {
			t.Errorf("期望契约 %s，实际 %q", tc.want, data.ContextContent)
		}
		private := []string{"PRIVATE_ADD", "PRIVATE_DELETE", "PRIVATE_RENAME_FROM"}
		if tc.opts.CommitRef != base {
			// 首次提交时 readme.md 仍为普通文件，此次改名后才有私有路径。
			private = append(private, "PRIVATE_RENAME_TO")
		}
		for _, marker := range private {
			if strings.Contains(string(raw), marker) {
				t.Errorf("%s 报告包含私有正文 %s", tc.want, marker)
			}
		}
		if !strings.Contains(string(raw), "overall_status=PASS") || !strings.Contains(string(raw), "diff_status=passed") {
			t.Errorf("%s 报告凭据缺少综合结果与 Diff 状态", tc.want)
		}
	}
}

func TestPrivatePatchRenamesAndCopies(t *testing.T) {
	for _, kind := range []string{"copy", "rename"} {
		for _, names := range [][2]string{{"p/TASK.md", "q.txt"}, {"notes.md", "p/MEMORY.md"}, {"config.json.agate-backup", "new.json"}} {
			old, next := names[0], names[1]
			raw := "diff --git a/" + old + " b/" + next + "\n" + kind + " from " + old + "\n" + kind + " to " + next + "\n@@ -1 +1 @@\n-PRIVATE_OLD\n+PRIVATE_NEW\n"
			for _, l := range ParseDiffLines(raw) {
				if strings.Contains(l.Content, "PRIVATE_") {
					t.Errorf("%s 未隐藏私有路径补丁", kind)
				}
			}
		}
	}
}

func TestSharedReportSuppressesTeamPolicyPatch(t *testing.T) {
	root := initReporterTestGitRepo(t)
	if err := os.MkdirAll(filepath.Join(root, ".agate"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(marker string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, ".agate", "config.toml"), []byte("[guard]\nstrict = true\ntodo = \"warning\"\nabsolute_path = \"error\"\n[verify]\ncommand = \"echo "+marker+"\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("POLICY_ORIGINAL")
	runGitForReporterTest(t, root, "add", ".agate/config.toml")
	runGitForReporterTest(t, root, "commit", "-m", "初始验证策略")
	write("POLICY_NEW")
	check := func(staged, shareable bool) {
		t.Helper()
		path, data, err := BuildReport(ReportOptions{RootDir: root, Staged: staged, Shareable: shareable, AuditResult: &guard.AuditResult{}, TestPassed: true, TestExecuted: true})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		html := string(raw)
		if data.Status != "PASS" || data.DiffStatus != CheckPassed || !strings.Contains(html, ".agate/config.toml") {
			t.Fatalf("脱敏不得改变 Diff 状态或删除文件头，状态 %s/%s", data.Status, data.DiffStatus)
		}
		if strings.Contains(html, "POLICY_") == shareable {
			t.Fatalf("共享模式应隐藏验证策略正文，本地仍可审查，shareable=%t", shareable)
		}
	}
	check(false, false)
	check(false, true)
	runGitForReporterTest(t, root, "mv", ".agate/config.toml", "public.toml")
	runGitForReporterTest(t, root, "add", "public.toml")
	if !strings.Contains(runGitForReporterTest(t, root, "diff", "--cached"), "rename from .agate/config.toml") {
		t.Fatal("夹具未构成同一份配置的改名补丁")
	}
	check(true, true)
	runGitForReporterTest(t, root, "commit", "-m", "配置改名")
	runGitForReporterTest(t, root, "mv", "public.toml", ".agate/config.toml")
	write("POLICY_RESTORED")
	runGitForReporterTest(t, root, "add", ".agate/config.toml")
	check(true, true)
}

func TestFrozenMissingContextDoesNotReadWorkspace(t *testing.T) {
	root := initReporterTestGitRepo(t)
	runGitForReporterTest(t, root, "commit", "--allow-empty", "-m", "无契约快照")
	sha := runGitForReporterTest(t, root, "rev-parse", "HEAD")
	tree := runGitForReporterTest(t, root, "rev-parse", "HEAD^{tree}")
	if err := os.MkdirAll(filepath.Join(root, "contexts"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "contexts", "context.md"), []byte("LIVE_ONLY"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitForReporterTest(t, root, "add", "contexts/context.md")
	for _, opts := range []ReportOptions{{CommitRef: sha}, {Staged: true, StagedTreeOID: tree, StaticStatus: CheckPassed}} {
		opts.RootDir = root
		path, data, err := BuildReport(opts)
		if err != nil {
			t.Fatal(err)
		}
		html, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if data.ContextContent != "" || strings.Contains(string(html), "LIVE_ONLY") || data.StaticStatus != CheckSkipped {
			t.Error("历史快照缺少契约时不得回退工作区或实时索引")
		}
	}
}

func TestReportRejectsBrokenRepository(t *testing.T) {
	root := t.TempDir()
	isolateGlobalGitConfig(t)
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: missing-git-dir\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, report, err := BuildReport(ReportOptions{RootDir: root, TestPassed: true, TestExecuted: true, AuditResult: &guard.AuditResult{}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "FAIL" || report.DiffStatus != CheckFailed {
		t.Error("Git 仓库不可读应判定为 Diff 采集失败")
	}
}
