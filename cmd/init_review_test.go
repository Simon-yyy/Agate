package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agate/pkg/config"
	"github.com/spf13/cobra"
)

func writeInitReviewFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReviewWorkspaceOpenRequiresOneLauncher(t *testing.T) {
	dir := t.TempDir()
	chdirTemp(t, dir)
	for _, target := range []string{" ", "all", "cursor,antigravity", "cursor,", "codex", "trae", "unknown"} {
		if err := workspaceOpenCmd.Args(workspaceOpenCmd, []string{target}); err == nil {
			t.Errorf("必须在写入前拒绝 %q", target)
		}
	}
	for _, target := range []string{"cursor", "gemini", "windsurf"} {
		if err := workspaceOpenCmd.Args(workspaceOpenCmd, []string{target}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(".ai-memory"); !os.IsNotExist(err) {
		t.Fatal("参数检查写入了视图目录")
	}
}

func TestReviewPrivateProfileIsolation(t *testing.T) {
	for _, scenario := range []string{"tracked", "negated", "nonrepo", "ordinary"} {
		t.Run(scenario, func(t *testing.T) {
			isolateGlobalGitConfig(t)
			root := t.TempDir()
			chdirTemp(t, root)
			if scenario != "nonrepo" {
				runFixesGit(t, root, "init", "--quiet")
			}
			file := filepath.Join(root, config.LocalFileName)
			writeInitReviewFile(t, file, "# 私有配置\n")
			switch scenario {
			case "tracked":
				runFixesGit(t, root, "add", "-f", "--", config.LocalFileName)
			case "negated":
				writeInitReviewFile(t, filepath.Join(root, ".gitignore"), "!"+config.LocalFileName+"\n")
			}
			c := newProfileCommand()
			c.SetArgs([]string{"add", "example-tool", "--path", "example.md", "--local"})
			c.SilenceUsage = true
			err := c.Execute()
			after, _ := os.ReadFile(file)
			if scenario == "ordinary" {
				if err != nil || !strings.Contains(string(after), "example-tool") {
					t.Fatalf("私有写入错误: %v", err)
				}
				runFixesGit(t, root, "check-ignore", "--quiet", "--", config.LocalFileName)
			} else if err == nil || string(after) != "# 私有配置\n" {
				t.Fatalf("未隔离时不应写入: %v", err)
			}
		})
	}
}

func TestReviewProfileMigrationScopes(t *testing.T) {
	for _, layer := range []string{"global", "project", "local"} {
		t.Run(layer, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			t.Setenv("AGATE_GLOBAL_CONFIG", "")
			path := map[string]string{"global": filepath.Join(home, config.FileName), "project": filepath.Join(root, config.FileName), "local": filepath.Join(root, config.LocalFileName)}[layer]
			body := "[agent.profiles.trae]\npath = \"example.md\"\nformat = \"markdown\"\nsource = \"manual\"\nversion = \"1\"\nconfirmed = true\n"
			writeInitReviewFile(t, path, body)
			_, _, err := config.LoadMerged(root, home)
			if err == nil || !strings.Contains(err.Error(), layer) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "targets") {
				t.Fatalf("同名冲突应说明具体层、文件及迁移步骤: %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != body {
				t.Fatal("隐式改写了用户配置")
			}
			writeInitReviewFile(t, path, strings.Replace(body, "profiles.trae", "profiles.example-trae", 1))
			cfg, _, err := config.LoadMerged(root, home)
			if err != nil || cfg.Agent.Profiles["example-trae"].Source != "manual" {
				t.Fatalf("改名后字段丢失: %v", err)
			}
		})
	}
}

func TestReviewNativeRootAndStatus(t *testing.T) {
	root, _ := initFixesGitRepo(t)
	sub := filepath.Join(root, "nested")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	chdirTemp(t, sub)
	path := filepath.Join(root, ".cursor", "hooks.json")
	body := `{"hooks":{"preToolUse":[{"command":"agate prompt --hook --host cursor --event preToolUse"}],"afterAgentResponse":[{"command":"agate prompt --hook --host cursor --event afterAgentResponse","agateManaged":true}]}}`
	writeInitReviewFile(t, path, body)
	c := &cobra.Command{}
	var out bytes.Buffer
	c.SetOut(&out)
	if err := hookNativeStatusCmd.RunE(c, nil); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"1/4", "未托管", "preToolUse"} {
		if !strings.Contains(out.String(), term) {
			t.Fatalf("子目录缺少 %s: %s", term, out.String())
		}
	}
	c.Flags().String("host", "cursor", "")
	if err := hookNativeRollbackCmd.RunE(c, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); bytes.Contains(got, []byte("afterAgentResponse")) || !bytes.Contains(got, []byte("preToolUse")) {
		t.Fatalf("回退误删: %s", got)
	}
}

func TestReviewIsolatePreview(t *testing.T) {
	root, _ := initFixesGitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	original, _ := os.ReadFile(exclude)
	c := &cobra.Command{}
	c.Flags().Bool("dry-run", true, "")
	var out bytes.Buffer
	c.SetOut(&out)
	if err := isolateCmd.RunE(c, nil); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(exclude)
	if !bytes.Equal(after, original) || !strings.Contains(out.String(), config.LocalFileName) {
		t.Fatalf("预览写入或遗漏私有文件: %s", out.String())
	}
}
