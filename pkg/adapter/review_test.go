package adapter

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agate/pkg/agent"
)

func writeReviewFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReviewRejectsBlankRules(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".agate", "rules.md")
	writeReviewFile(t, filepath.Join(home, ".config", "agate", "rules.md"), "备用")
	for _, data := range []string{"", "\n\r\n\t ", "\ufeff\n"} {
		writeReviewFile(t, path, data)
		if _, source, err := loadGlobalRulesFrom(home); err == nil || source != path {
			t.Errorf("全局规约为空应指出原文件并停止: %q, %v", source, err)
		}
		if _, err := BuildPlan(home, []byte(data), []AgentTarget{TargetCursor}, nil, false); err == nil {
			t.Errorf("显式空白正文不应回退内置: %q", data)
		}
	}
}

func TestReviewRuleBodyAndSource(t *testing.T) {
	for _, format := range []string{"markdown", "frontmatter-md", "pointer"} {
		t.Run(format, func(t *testing.T) {
			root := t.TempDir()
			custom := map[string]agent.Profile{"example": {Path: "example.md", Format: format, Source: "手册", Version: "1", Confirmed: true}}
			rules := []byte("规则版本 A\n第二行")
			build := func() *Plan {
				p, err := BuildPlan(root, rules, []AgentTarget{"example"}, custom, true)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			if err := build().Apply(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "example.md")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			outside := strings.ReplaceAll(string(data)+"用户私有后记\n", "\n", "\r\n")
			writeReviewFile(t, path, outside)
			if p := build(); p.Entries()[0].Action != "skip" {
				t.Fatalf("换行或区块外内容误报: %+v", p.Entries())
			}
			needle := "第二行"
			if format == "pointer" {
				needle = "轻量引导"
			}
			changed := strings.Replace(outside, needle, "手改", 1)
			writeReviewFile(t, path, changed)
			p := build()
			if !p.HasConflicts() || !strings.Contains(strings.Join(p.Diagnostics(), " "), "正文") || p.Apply() == nil {
				t.Fatalf("同来源的手改正文未拦截: %+v", p.Entries())
			}
			if got, _ := os.ReadFile(path); string(got) != changed {
				t.Fatal("手工改动被覆盖")
			}
		})
	}
}

func TestReviewSharedRuleEntry(t *testing.T) {
	for _, old := range []AgentTarget{"", agent.Antigravity, agent.AntigravityCLI} {
		root := t.TempDir()
		path := filepath.Join(root, ".gemini", "GEMINI.md")
		if old != "" {
			start, end := markers(old)
			writeReviewFile(t, path, "前言\n"+start+"\n旧版\n"+end+"\n后记\n")
		}
		p := applyTestPlan(t, root, "共享规则", agent.AntigravityCLI, agent.Antigravity)
		if len(p.Entries()) != 1 {
			t.Fatalf("共享路径重复规划: %+v", p.Entries())
		}
		data, err := os.ReadFile(path)
		if err != nil || bytes.Count(data, []byte("共享规则")) != 1 || old != "" && !containsAll(string(data), []string{"前言", "后记"}) {
			t.Fatalf("未保留用户内容或重复渲染: %s %v", data, err)
		}
		for _, target := range []AgentTarget{agent.Antigravity, agent.AntigravityCLI} {
			p = applyTestPlan(t, root, "共享规则", target)
			if p.Entries()[0].Action != "skip" || len(p.Inventory()) != 1 {
				t.Fatalf("共享路径不幂等: %+v", p.Entries())
			}
		}
	}
	p := applyTestPlan(t, t.TempDir(), "全部工具规则", agent.All()...)
	if len(p.Entries()) != len(agent.All())-1 {
		t.Fatalf("all 共享入口未合并: %+v", p.Entries())
	}
}

func cursorReviewPlan(t *testing.T, root string) *NativeHookPlan {
	t.Helper()
	rt := agent.NativeRuntime{Host: agent.Cursor, ClientVer: "1.2.3", SupportsHook: true}
	t.Cleanup(agent.TestingAcceptNativeHookVersion(agent.Cursor, rt.ClientVer))
	p, err := PlanNativeHooks(root, agent.Cursor, rt, agent.NativeModeAuto)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReviewNativeOwnership(t *testing.T) {
	for _, host := range []agent.Kind{agent.Cursor, agent.Antigravity} {
		root := t.TempDir()
		rel, _, _, _ := desiredHookEvents(host, "agate")
		path := filepath.Join(root, rel)
		content := `{"hooks":{"preToolUse":[{"command":"agate prompt --hook --host cursor --event preToolUse","timeout":15,"custom":true}]}}`
		if host == agent.Antigravity {
			content = `{"agate":{"PreToolUse":[{"matcher":"*","hooks":[{"command":"agate prompt --hook --host antigravity --event PreToolUse","timeout":15,"custom":true}]}]}}`
		}
		writeReviewFile(t, path, content)
		rt := agent.NativeRuntime{Host: host, ClientVer: "1.2.3", SupportsHook: true}
		t.Cleanup(agent.TestingAcceptNativeHookVersion(host, rt.ClientVer))
		p, err := PlanNativeHooks(root, host, rt, agent.NativeModeAuto)
		if err != nil || !p.Conflict {
			t.Fatalf("%s 未标记命令必须报告冲突: %v %+v", host, err, p)
		}
		if err := ExecuteNativeHookPlan(p); err != nil {
			t.Fatal(err)
		}
		if n, err := RollbackNativeHooksCount(root, host); err != nil || n != 0 {
			t.Fatalf("回退不应移除用户条目: %d %v", n, err)
		}
		if after, _ := os.ReadFile(path); string(after) != content {
			t.Fatal("用户字段被改写")
		}
	}
}

func TestReviewNativeRecheckAndBackup(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, scenario := range []string{"empty", "tracked", "backup", "repeat", "edited"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			allowGitCleanup(t, root)
			path := filepath.Join(root, ".cursor", "hooks.json")
			content := `{"hooks":{},"custom":9007199254740993}`
			if scenario != "empty" {
				writeReviewFile(t, path, content)
			}
			if scenario == "tracked" {
				gitCmd(t, root, "init", "--quiet")
			}
			p := cursorReviewPlan(t, root)
			switch scenario {
			case "empty", "tracked":
				if scenario == "empty" {
					writeReviewFile(t, path, "")
				} else {
					gitCmd(t, root, "add", "--", ".cursor/hooks.json")
				}
				if err := ExecuteNativeHookPlan(p); err == nil {
					t.Fatal("文件存在性或索引变化未阻断")
				}
				if _, err := os.Stat(p.BackupPath); !os.IsNotExist(err) {
					t.Fatal("失效计划写入了备份")
				}
			case "backup":
				writeReviewFile(t, p.BackupPath, "原有文件")
				_ = ExecuteNativeHookPlan(p)
				if data, _ := os.ReadFile(p.BackupPath); string(data) != "原有文件" {
					t.Fatal("覆盖已有备份")
				}
			case "repeat", "edited":
				if err := ExecuteNativeHookPlan(p); err != nil {
					t.Fatal(err)
				}
				if scenario == "repeat" {
					if err := ExecuteNativeHookPlan(cursorReviewPlan(t, root)); err != nil {
						t.Fatal(err)
					}
					if data, _ := os.ReadFile(p.BackupPath); string(data) != content {
						t.Fatal("重复执行丢失原始备份")
					}
				} else {
					modified := strings.Replace(string(p.Content), `"agateManaged": true`, `"agateManaged": true,"custom":18`, 1)
					writeReviewFile(t, path, modified)
					if _, err := RollbackNativeHooksCount(root, agent.Cursor); err != nil {
						t.Fatal(err)
					}
					data, _ := os.ReadFile(path)
					if !json.Valid(data) || !containsAll(string(data), []string{"9007199254740993", `"custom": 18`}) {
						t.Fatalf("手改或大整数未保留: %s", data)
					}
				}
			}
		})
	}
}

func TestReviewNativeRollbackTracked(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	allowGitCleanup(t, root)
	gitCmd(t, root, "init", "--quiet")
	plan := cursorReviewPlan(t, root)
	if err := ExecuteNativeHookPlan(plan); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, root, "add", "-f", "--", ".cursor/hooks.json")
	if removed, err := RollbackNativeHooksCount(root, agent.Cursor); err == nil || removed != 0 {
		t.Fatalf("已跟踪配置未经授权回退: %v", err)
	}
	status := statusFor(t, root, agent.Cursor)
	if len(status.ManagedEvents) != 4 || len(status.MissingEvents) != 0 || len(status.UnmanagedEvents) != 0 || !status.Tracked {
		t.Fatalf("完整受管配置状态异常: %+v", status)
	}
	if removed, err := RollbackNativeHooksWithOptions(root, agent.Cursor, true); err != nil || removed != 4 {
		t.Fatalf("授权回退失败: %v %d", err, removed)
	}
}

func TestReviewNativeRejectsLinkedParent(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	plan := cursorReviewPlan(t, root)
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		junction := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", ".cursor", `..\outside`)
		junction.Dir = root
		if out, err := junction.CombinedOutput(); err != nil {
			t.Skipf("无法创建目录联接: %v %s", err, out)
		}
	} else if err := os.Symlink(outside, filepath.Join(root, ".cursor")); err != nil {
		t.Skipf("无法创建目录符号链接: %v", err)
	}
	if err := ExecuteNativeHookPlan(plan); err == nil {
		t.Fatal("链接目录不应写入 Hook")
	}
	if _, err := os.Lstat(filepath.Join(outside, "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("外部目录被写入")
	}
	writeReviewFile(t, filepath.Join(outside, "hooks.json"), string(plan.Content))
	if _, err := RollbackNativeHooksCount(root, agent.Cursor); err == nil {
		t.Fatal("链接目录不应回退 Hook")
	}
	if data, err := os.ReadFile(filepath.Join(outside, "hooks.json")); err != nil || !bytes.Equal(data, plan.Content) {
		t.Fatalf("外部文件被回退: %v", err)
	}
}
