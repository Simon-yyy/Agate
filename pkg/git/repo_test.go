package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitInitPathRefusal(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitInitPathRefusal(home), "家目录") {
		t.Fatalf("家目录应拒绝，实际: %q", gitInitPathRefusal(home))
	}
	root := filepath.VolumeName(filepath.Clean(home)) + string(filepath.Separator)
	if !strings.EqualFold(filepath.Dir(filepath.Clean(root)), filepath.Clean(root)) {
		root = string(filepath.Separator)
	}
	if !strings.Contains(gitInitPathRefusal(root), "根目录") {
		t.Fatalf("根目录 %q 应拒绝，实际: %q", root, gitInitPathRefusal(root))
	}
	if reason := gitInitPathRefusal(t.TempDir()); reason != "" {
		t.Fatalf("普通目录不应拒绝: %s", reason)
	}
}

func TestEnsureRepositoryCreatesOnce(t *testing.T) {
	dir := t.TempDir()
	created, err := EnsureRepository(dir)
	if err != nil || !created {
		t.Fatalf("首次应创建仓库: created=%v err=%v", created, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("未生成 .git: %v", err)
	}
	created, err = EnsureRepository(dir)
	if err != nil || created {
		t.Fatalf("已有仓库不应再次初始化: created=%v err=%v", created, err)
	}
	if reason := AutoGitInitBlockReason(dir); reason != "" {
		t.Fatalf("已有仓库不应再被路径规则拒绝: %s", reason)
	}
}
