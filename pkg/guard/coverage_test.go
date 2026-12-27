package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func guardGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = root
	out, err := c.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func putGuardFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestTrackedPrivateFilesBeforeDirectoryExemptions(t *testing.T) {
	dir := initGuardFixesTempDir(t)
	guardGit(t, dir, "init")
	putGuardFixture(t, dir, ".gitignore", "vendor/\ntarget/\n")
	want := []string{"vendor/p/.env", "target/p/TASK.md", "vendor/p/.agate/config.local.toml", ".claude/settings.json.agate-backup"}
	files := append(append([]string{}, want...), "vendor/p/.env.sample", "vendor/p/normal.go")
	for _, name := range files {
		putGuardFixture(t, dir, name, "")
	}
	guardGit(t, dir, "add", "-f", "vendor", "target", ".claude")
	tree := guardGit(t, dir, "write-tree")
	var entries []StagedEntry
	for _, name := range files {
		entries = append(entries, StagedEntry{Path: name, Status: "A"})
	}
	for mode, result := range map[string]*AuditResult{
		"工作区": RunPreflightAudit(dir),
		"索引":  RunStagedChangesAudit(dir, entries),
		"冻结树": RunStagedChangesAuditWithSnapshot(dir, dir, tree, entries),
	} {
		seen := map[string]int{}
		for _, v := range result.Violations {
			if v.Level == "ERROR" {
				seen[v.File]++
			}
		}
		if len(seen) != len(want) {
			t.Errorf("%s 拦截集合有误 %v", mode, seen)
		}
		for _, p := range want {
			if seen[p] != 1 {
				t.Errorf("%s 应恰好阻断一次 %s", mode, p)
			}
		}
	}
}

func TestAuditCoverageGaps(t *testing.T) {
	dir := initGuardFixesTempDir(t)
	putGuardFixture(t, dir, ".agate/config.toml", "[guard]\nlarge_file_mb = 20\n")
	putGuardFixture(t, dir, "oversize.go", strings.Repeat("x", maxScanTokenSize+1)+"\ndebugger\n")
	for _, root := range []string{dir, filepath.Join(dir, "missing")} {
		r := RunPreflightAudit(root)
		if !r.HasErrors() || r.Violations[0].Category != "审计不完整" {
			t.Errorf("未能覆盖的文件或目录必须报告明确错误，实际 %v", r.Violations)
		}
	}
}

func TestUnreadableRepositoryIsNotPlainDirectory(t *testing.T) {
	dir := initGuardFixesTempDir(t)
	putGuardFixture(t, dir, ".git", "gitdir: missing-git-dir\n")
	result := RunPreflightAudit(dir)
	if !result.HasErrors() || result.Violations[0].Category != "审计不完整" {
		t.Fatalf("已发现 Git 标记但无法读取索引，不能降级放行 %v", result.Violations)
	}
}

func TestArchitectureMapSourcesAgree(t *testing.T) {
	for _, tc := range []struct {
		name, agents, projectMap, context string
		block                             bool
	}{
		{"普通仓库", "# Ordinary rules", "", "", false},
		{"旧地图", "# 项目模块地图\n\n## 模块拓扑与职责分工\n", "", "# ctx", false},
		{"纯规则", "# Rules", "", "# ctx", true},
		{"已迁移", "<!-- agate:codex-rules:start -->\n# Rules\n<!-- agate:codex-rules:end -->", "", "# ctx", true},
		{"空地图", "# 项目模块地图\n", "  \n", "# ctx", true},
		{"空契约", "", "# MAP", " \n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := initGuardFixesTempDir(t)
			guardGit(t, dir, "init")
			for path, data := range map[string]string{"AGENTS.md": tc.agents, "MAP.md": tc.projectMap, "contexts/context.md": tc.context} {
				if data != "" {
					putGuardFixture(t, dir, path, data)
				}
			}
			guardGit(t, dir, "add", ".")
			tree := guardGit(t, dir, "write-tree")
			if got := RunPreflightAudit(dir).HasErrors(); got != tc.block {
				t.Errorf("工作区阻断 %v，期望 %v", got, tc.block)
			}
			putGuardFixture(t, dir, "MAP.md", "# 修改后的工作区")
			r := RunStagedChangesAuditWithSnapshot(dir, dir, tree, []StagedEntry{{Status: "D", Path: "other.go"}})
			if r.HasErrors() != tc.block {
				t.Errorf("冻结树审计期望阻断 %v，实际 %v", tc.block, r.Violations)
			}
		})
	}
}
