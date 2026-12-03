package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agate/pkg/agent"
)

func TestNormalizeGuardPolicyI02RejectsEmbeddedHashAndAliases(t *testing.T) {
	cases := []struct {
		field   string
		input   string
		want    string
		wantErr bool
	}{
		{"todo", "error", "error", false},
		{"todo", "warn", "warning", false},
		{"todo", "warning", "warning", false},
		{"todo", "off", "off", false},
		{"todo", "ignore", "off", false},
		{"absolute_path", "warning#keep", "", true},
		{"todo", "invalid-level", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeGuardPolicy(tc.field, tc.input)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("NormalizeGuardPolicy(%q, %q) 预期返回错误，实际 got=%q", tc.field, tc.input, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("NormalizeGuardPolicy(%q, %q) 意外出错: %v", tc.field, tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeGuardPolicy(%q, %q) = %q, 期望 %q", tc.field, tc.input, got, tc.want)
		}
	}
}

func TestLoadMergedI02MonotonicLocalGuardAndWarnings(t *testing.T) {
	dir := t.TempDir()
	agateDir := filepath.Join(dir, ".agate")
	if err := os.MkdirAll(agateDir, 0755); err != nil {
		t.Fatal(err)
	}
	homeDir := t.TempDir()

	projectCfg := "[guard]\ntodo = \"error\"\nabsolute_path = \"warn\"\n"
	if err := os.WriteFile(filepath.Join(agateDir, "config.toml"), []byte(projectCfg), 0644); err != nil {
		t.Fatal(err)
	}
	// config.local.toml attempts to relax todo from error -> ignore (must be ignored)
	// and tighten absolute_path from warn -> error (must apply).
	localCfg := "[guard]\ntodo = \"ignore\"\nabsolute_path = \"error\"\n"
	if err := os.WriteFile(filepath.Join(agateDir, "config.local.toml"), []byte(localCfg), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, _, err := LoadMerged(dir, homeDir)
	if err != nil {
		t.Fatalf("LoadMerged 失败: %v", err)
	}
	if cfg.Guard.Todo != "error" {
		t.Fatalf("config.local.toml 不应放宽 guard.todo，期望 error，实际 %q", cfg.Guard.Todo)
	}
	if cfg.Guard.AbsolutePath != "error" {
		t.Fatalf("config.local.toml 应允许收紧 guard.absolute_path 为 error，实际 %q", cfg.Guard.AbsolutePath)
	}
	if len(cfg.Warnings) == 0 {
		t.Fatalf("预期生成策略生效提示 Warnings")
	}
	foundEffectiveMsg := false
	for _, w := range cfg.Warnings {
		if strings.Contains(w, "guard.") && strings.Contains(w, "策略已生效") {
			foundEffectiveMsg = true
			break
		}
	}
	if !foundEffectiveMsg {
		t.Fatalf("预期 Warnings 包含 'guard.* 策略已生效'，实际: %v", cfg.Warnings)
	}
}

func TestUpsertProfileI03ConcurrentAtomicWrites(t *testing.T) {
	dir := t.TempDir()
	agateDir := filepath.Join(dir, ".agate")
	if err := os.MkdirAll(agateDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(agateDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[guard]\ntodo = \"warning\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			name := fmt.Sprintf("agent-%d", idx)
			err := UpsertProfile(cfgPath, name, agent.Profile{
				Path:      fmt.Sprintf(".agent-%d.md", idx),
				Format:    "markdown",
				Confirmed: true,
				Source:    fmt.Sprintf("custom-%d", idx),
				Version:   "1.0",
				Scope:     "project",
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发 UpsertProfile 失败: %v", err)
	}

	cfg, _, err := Load(dir)
	if err != nil {
		t.Fatalf("并发写入后解析 config.toml 失败: %v", err)
	}
	for i := 0; i < workers; i++ {
		name := fmt.Sprintf("agent-%d", i)
		if _, ok := cfg.Agent.Profiles[name]; !ok {
			t.Fatalf("并发 UpsertProfile 丢失 profile %s: %+v", name, cfg.Agent.Profiles)
		}
	}
}

func TestI02DefaultPhase0BaselineProtectionAndI03ExternalCAS(t *testing.T) {
	// I02: 团队配置未显式声明 guard.todo / guard.absolute_path 时，按 Phase 0 实际默认级别 (warning / error) 拦截本机降级
	dir := t.TempDir()
	agateDir := filepath.Join(dir, ".agate")
	_ = os.MkdirAll(agateDir, 0755)
	homeDir := t.TempDir()

	_ = os.WriteFile(filepath.Join(agateDir, "config.toml"), []byte("[guard]\nstrict = false\n"), 0644)
	_ = os.WriteFile(filepath.Join(agateDir, "config.local.toml"), []byte("[guard]\ntodo = \"off\"\nabsolute_path = \"warning\"\n"), 0644)
	cfg, _, err := LoadMerged(dir, homeDir)
	if err != nil {
		t.Fatalf("LoadMerged 失败: %v", err)
	}
	if cfg.Guard.Todo == "off" {
		t.Fatalf("团队未显式填写 guard.todo 时默认级别为 warning，config.local.toml 不得降级为 off")
	}
	if cfg.Guard.AbsolutePath == "warning" {
		t.Fatalf("团队未显式填写 guard.absolute_path 时默认级别为 error，config.local.toml 不得降级为 warning")
	}

	// I03: 写入期间检测到外部修改时必须中止覆盖，并保留外部修改内容
	casDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(casDir, ".agate"), 0755)
	casFile := filepath.Join(casDir, ".agate", "config.toml")
	_ = os.WriteFile(casFile, []byte("[guard]\ntodo = \"warning\"\n"), 0644)

	origHook := beforeConfigAtomicWriteHook
	t.Cleanup(func() { beforeConfigAtomicWriteHook = origHook })
	beforeConfigAtomicWriteHook = func(target string) {
		_ = os.WriteFile(target, []byte("[guard]\ntodo = \"error\"\n"), 0644)
	}
	if err := UpsertProfile(casFile, "extcas", agent.Profile{
		Path:      ".extcas.md",
		Format:    "markdown",
		Confirmed: true,
		Source:    "test",
		Version:   "1.0",
	}); err == nil || !strings.Contains(err.Error(), "并发冲突") {
		t.Fatalf("写入前发生外部修改时 UpsertProfile 必须中止覆盖，实际 err=%v", err)
	}
	afterRaw, _ := os.ReadFile(casFile)
	if !strings.Contains(string(afterRaw), `todo = "error"`) {
		t.Fatalf("并发冲突中止后必须保留外部修改内容，实际:\n%s", afterRaw)
	}
	beforeConfigAtomicWriteHook = nil

	// I03: 配置文件为 symlink 时应更新其目标文件而不替换符号链接本身
	symDir := t.TempDir()
	realFile := filepath.Join(symDir, "real-config.toml")
	linkFile := filepath.Join(symDir, "link-config.toml")
	_ = os.WriteFile(realFile, []byte("[guard]\ntodo = \"warning\"\n"), 0644)
	if symErr := os.Symlink(realFile, linkFile); symErr == nil {
		if err := UpsertProfile(linkFile, "symagent", agent.Profile{
			Path:      ".symagent.md",
			Format:    "markdown",
			Confirmed: true,
			Source:    "test",
			Version:   "1.0",
		}); err != nil {
			t.Fatalf("symlink 目标 UpsertProfile 失败: %v", err)
		}
		linfo, lerr := os.Lstat(linkFile)
		if lerr != nil || linfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("UpsertProfile 不得破坏符号链接本身: err=%v mode=%v", lerr, linfo.Mode())
		}
		realBytes, _ := os.ReadFile(realFile)
		if !strings.Contains(string(realBytes), "[agent.profiles.symagent]") {
			t.Fatalf("symlink 指向的目标文件未更新:\n%s", realBytes)
		}
	}
}
