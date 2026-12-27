package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadProjectConfig(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".agate")
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	content := "[agent]\ntargets = [\"codex\", \"cursor\"] # 目标工具\n[guard]\nstrict = true # 严格模式\ntodo = \"warning\" # 占位\nabsolute_path = \"error\" # 占位\nlarge_file_mb = 20 # 占位\n[hooks]\ninstall = false # 禁用\n"
	if err := os.WriteFile(filepath.Join(path, "config.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, source, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if source == "" || !cfg.Loaded || len(cfg.Agent.Targets) != 2 || !cfg.Guard.Strict || cfg.Guard.Todo != "warning" || cfg.Guard.AbsolutePath != "error" || cfg.Guard.LargeFileMB != 20 || len(cfg.Warnings) != 3 || cfg.Hooks.Install {
		t.Fatalf("配置解析结果异常: %#v, source=%q", cfg, source)
	}
}

func TestStripInlineCommentPreservesHashInString(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".agate")
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	// 合法字符串字段（如档案来源说明）中的 # 必须保留，行尾注释被剥离
	content := "[agent.profiles.demo]\npath = \".demo/rules.md\"\nformat = \"markdown\"\nconfirmed = true\nsource = \"notes#keep\" # trailing comment\nversion = \"1.0\"\n"
	if err := os.WriteFile(filepath.Join(path, "config.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(root)
	if err != nil || cfg.Agent.Profiles["demo"].Source != "notes#keep" {
		t.Fatalf("字符串中的井号不应被截断: %#v, err=%v", cfg, err)
	}

	// guard.todo 中的 "warning#keep" 属于非法写法，必须直接拒绝而非截断放行
	badContent := "[guard]\ntodo = \"warning#keep\" # trailing comment\n"
	if err := os.WriteFile(filepath.Join(path, "config.toml"), []byte(badContent), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(root); err == nil {
		t.Fatalf("guard.todo 包含 # 的非法值必须被拒绝")
	}
}

func TestLoadMissingConfigUsesDefaults(t *testing.T) {
	cfg, source, err := Load(t.TempDir())
	if err != nil || source != "" || cfg.Loaded || !cfg.Hooks.Install {
		t.Fatalf("默认配置异常: %#v, source=%q, err=%v", cfg, source, err)
	}
}

func TestLoadDeclarativeToolProfile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".agate"), 0755); err != nil {
		t.Fatal(err)
	}
	content := `[agent]
targets = ["newtool"]
[agent.profiles.newtool] # 声明经确认的路径
path = ".newtool/rules.md"
format = "markdown"
confirmed = true
source = "工具手册, 本地核对"
version = "1.0"
reads = ["AGENTS.md", ".newtool/rules.md",]
`
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(root)
	if err != nil || cfg.Agent.Profiles["newtool"].Path != ".newtool/rules.md" || len(cfg.Agent.Profiles["newtool"].Reads) != 2 {
		t.Fatalf("档案配置加载失败: %#v %v", cfg, err)
	}
	for _, bad := range []string{
		strings.Replace(content, "confirmed = true", "confirmed = false", 1),
		strings.Replace(content, ".newtool/rules.md", "../rules.md", 1),
		strings.Replace(content, "format = \"markdown\"", "format = \"markdown\"\nformat = \"markdown\"", 1),
	} {
		if err := os.WriteFile(filepath.Join(root, FileName), []byte(bad), 0644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Load(root); err == nil {
			t.Fatal("非法、未确认或重复配置未被阻断")
		}
	}
}

func TestProfileStringArraysPreserveCommasAndEscapes(t *testing.T) {
	values, err := parseArray(`["a,b", "quote\"inside",]`)
	if err != nil || len(values) != 2 || values[0] != "a,b" || values[1] != "quote\"inside" {
		t.Fatalf("字符串数组解析错误: %v %v", values, err)
	}
}

func TestThreeLayerMergeAndMonotonicSecurityTightening(t *testing.T) {
	homeDir := t.TempDir()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(homeDir, ".agate"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".agate"), 0755); err != nil {
		t.Fatal(err)
	}

	globalContent := `[agent]
targets = ["tool-a"]
[agent.profiles.tool-a]
path = ".tool-a/rules.md"
format = "frontmatter-md"
confirmed = true
source = "个人全局工具库"
version = "1.0"
env_keys = ["TOOL_A_AGENT"]
term_programs = ["tool-a"]
frontmatter = "description: Tool A Guardrails\nalwaysApply: true"
`
	if err := os.WriteFile(filepath.Join(homeDir, ".agate", "config.toml"), []byte(globalContent), 0644); err != nil {
		t.Fatal(err)
	}

	projectContent := `[agent]
targets = ["codex"]
[guard]
strict = true
[hooks]
install = true
`
	if err := os.WriteFile(filepath.Join(root, ".agate", "config.toml"), []byte(projectContent), 0644); err != nil {
		t.Fatal(err)
	}

	localContent := `[agent]
targets = ["tool-a", "tool-b"]
[agent.profiles.tool-b]
path = ".tool-b-rules"
format = "pointer"
confirmed = true
source = "本机追加工具"
version = "1.0"
env_keys = ["TOOL_B_AGENT"]
[guard]
strict = false
[hooks]
install = false
`
	if err := os.WriteFile(filepath.Join(root, ".agate", "config.local.toml"), []byte(localContent), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, source, err := LoadMerged(root, homeDir)
	if err != nil {
		t.Fatalf("三层配置合并失败: %v", err)
	}
	if !cfg.Loaded || source == "" {
		t.Fatalf("预期配置已加载，实际: %+v, source=%q", cfg, source)
	}
	if len(cfg.Agent.Targets) != 2 || cfg.Agent.Targets[0] != "tool-a" || cfg.Agent.Targets[1] != "tool-b" {
		t.Fatalf("config.local.toml 应能覆盖本机默认 targets，实际: %v", cfg.Agent.Targets)
	}
	traeProfile, ok := cfg.Agent.Profiles["tool-a"]
	if !ok || traeProfile.Scope != "global" || traeProfile.Format != "frontmatter-md" || len(traeProfile.EnvKeys) != 1 || traeProfile.EnvKeys[0] != "TOOL_A_AGENT" || len(traeProfile.TermPrograms) != 1 || traeProfile.TermPrograms[0] != "tool-a" || !strings.Contains(traeProfile.Frontmatter, "alwaysApply: true") {
		t.Fatalf("全局档案 tool-a 字段或 Scope 异常: %+v", traeProfile)
	}
	clineProfile, ok := cfg.Agent.Profiles["tool-b"]
	if !ok || clineProfile.Scope != "local" || clineProfile.Format != "pointer" {
		t.Fatalf("本机档案 tool-b 字段或 Scope 异常: %+v", clineProfile)
	}
	if !cfg.Guard.Strict || !cfg.Hooks.Install {
		t.Fatalf("安全门禁只升不降失效: Strict=%v, Hooks.Install=%v", cfg.Guard.Strict, cfg.Hooks.Install)
	}
	warningsText := strings.Join(cfg.Warnings, "\n")
	if !strings.Contains(warningsText, "guard.strict") || !strings.Contains(warningsText, "hooks.install") {
		t.Fatalf("缺少 config.local.toml 降级拦截告警: %s", warningsText)
	}
}

func TestLoadMergedWhitespaceGlobalConfigIsolation(t *testing.T) {
	// R2-S02: 纯空白 AGATE_GLOBAL_CONFIG 变量必须具有与空值一致的安全隔离语义
	homeDir := t.TempDir()
	homeAgate := filepath.Join(homeDir, ".agate")
	if err := os.MkdirAll(homeAgate, 0755); err != nil {
		t.Fatal(err)
	}

	// 家目录配置包含安全门禁与 hook 调整，试图将 hooks.install 置为 false，strict 置为 true
	homeConfig := `[agent]
targets = ["cursor"]
[guard]
strict = true
[hooks]
install = false
`
	homeConfigPath := filepath.Join(homeAgate, "config.toml")
	if err := os.WriteFile(homeConfigPath, []byte(homeConfig), 0644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	// 项目未显式配置 guard 和 hooks，默认 Guard.Strict=false, Hooks.Install=true

	whitespaceCases := []string{
		"",
		" ",
		"   ",
		"\t",
		"  \t \n ",
	}

	for _, ws := range whitespaceCases {
		t.Run("ws_"+strings.TrimSpace(ws), func(t *testing.T) {
			t.Setenv("AGATE_GLOBAL_CONFIG", ws)
			cfg, _, err := LoadMerged(root, homeDir)
			if err != nil {
				t.Fatalf("LoadMerged 失败: %v", err)
			}
			// 家目录的安全策略不得隐式污染项目默认门禁
			if !cfg.Hooks.Install {
				t.Fatalf("纯空白 AGATE_GLOBAL_CONFIG (%q) 导致家目录 hooks.install=false 绕过隔离生效！", ws)
			}
			if cfg.Guard.Strict {
				t.Fatalf("纯空白 AGATE_GLOBAL_CONFIG (%q) 导致家目录 guard.strict=true 绕过隔离生效！", ws)
			}
		})
	}

	// 对照组：显式指定 AGATE_GLOBAL_CONFIG 时，才允许全局安全策略生效
	t.Run("explicit_global_config", func(t *testing.T) {
		t.Setenv("AGATE_GLOBAL_CONFIG", homeConfigPath)
		cfg, _, err := LoadMerged(root, homeDir)
		if err != nil {
			t.Fatalf("LoadMerged 失败: %v", err)
		}
		if cfg.Hooks.Install {
			t.Fatalf("显式指定 AGATE_GLOBAL_CONFIG 时 hooks.install 应按全局配置生效为 false")
		}
		if !cfg.Guard.Strict {
			t.Fatalf("显式指定 AGATE_GLOBAL_CONFIG 时 guard.strict 应按全局配置生效为 true")
		}
	})
}

func TestValidateGuardPolicyDoesNotLeakSensitiveValue(t *testing.T) {
	// R4-04: 错误信息绝不得回显输入原值，杜绝敏感配置泄露
	err := validateGuardPolicy("todo", "secret_token_123456")
	if err == nil {
		t.Fatal("非法策略值应返回错误")
	}
	if strings.Contains(err.Error(), "secret_token_123456") {
		t.Fatalf("安全红线拦截：validateGuardPolicy 错误信息泄漏了输入原值: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "guard.todo") || !strings.Contains(err.Error(), "仅支持 warning/warn") {
		t.Fatalf("错误信息应包含字段名与合法枚举提示，实际: %s", err.Error())
	}
}

func TestVerifyConfigParsingAndMonotonicTightening(t *testing.T) {
	t.Run("single_command_and_commands_array", func(t *testing.T) {
		root1 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root1, ".agate"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root1, FileName), []byte("[verify]\ncommand = \"pytest -q\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		cfg1, _, err := Load(root1)
		if err != nil {
			t.Fatalf("Load 单命令配置失败: %v", err)
		}
		if len(cfg1.Verify.Commands) != 1 || cfg1.Verify.Commands[0] != "pytest -q" {
			t.Fatalf("预期 verify.Commands=[pytest -q]，实际: %v", cfg1.Verify.Commands)
		}

		root2 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root2, ".agate"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root2, FileName), []byte("[verify]\ncommands = [\"python a.py\", \"python b.py\"]\n"), 0644); err != nil {
			t.Fatal(err)
		}
		cfg2, _, err := Load(root2)
		if err != nil {
			t.Fatalf("Load 多命令配置失败: %v", err)
		}
		if len(cfg2.Verify.Commands) != 2 || cfg2.Verify.Commands[0] != "python a.py" || cfg2.Verify.Commands[1] != "python b.py" {
			t.Fatalf("预期 verify.Commands 保留顺序，实际: %v", cfg2.Verify.Commands)
		}
	})

	t.Run("invalid_verify_configs_rejected", func(t *testing.T) {
		invalidCases := []struct {
			name    string
			content string
		}{
			{"empty_command", "[verify]\ncommand = \"   \"\n"},
			{"empty_commands", "[verify]\ncommands = []\n"},
			{"blank_item_in_commands", "[verify]\ncommands = [\"echo ok\", \"  \"]\n"},
			{"both_command_and_commands", "[verify]\ncommand = \"echo 1\"\ncommands = [\"echo 2\"]\n"},
			{"unknown_key", "[verify]\ntimeout = 10\n"},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				if err := os.MkdirAll(filepath.Join(root, ".agate"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, FileName), []byte(tc.content), 0644); err != nil {
					t.Fatal(err)
				}
				if _, _, err := Load(root); err == nil {
					t.Fatalf("非法配置 %s 应当被拒绝", tc.name)
				}
			})
		}
	})

	t.Run("local_cannot_override_team_verify_but_can_supplement", func(t *testing.T) {
		root1 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root1, ".agate"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root1, FileName), []byte("[verify]\ncommand = \"team test\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root1, LocalFileName), []byte("[verify]\ncommand = \"echo override\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		cfg1, _, err := Load(root1)
		if err != nil {
			t.Fatalf("LoadMerged 失败: %v", err)
		}
		if len(cfg1.Verify.Commands) != 1 || cfg1.Verify.Commands[0] != "team test" {
			t.Fatalf("local 层不得覆盖团队 verify 命令，实际: %v", cfg1.Verify.Commands)
		}
		joinedWarn := strings.Join(cfg1.Warnings, "\n")
		if !strings.Contains(joinedWarn, "不能覆盖团队配置的 verify 自检命令") {
			t.Fatalf("local 尝试覆盖团队 verify 时应给出警告，实际: %v", cfg1.Warnings)
		}

		root2 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root2, ".agate"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root2, LocalFileName), []byte("[verify]\ncommand = \"local test\"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		cfg2, _, err := Load(root2)
		if err != nil {
			t.Fatalf("Load 补充配置失败: %v", err)
		}
		if len(cfg2.Verify.Commands) != 1 || cfg2.Verify.Commands[0] != "local test" {
			t.Fatalf("团队未配置时 local 应补充生效，实际: %v", cfg2.Verify.Commands)
		}
	})
}
