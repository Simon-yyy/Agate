package workspace

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReviewViewsRejectLinkedParent(t *testing.T) {
	base := t.TempDir()
	outside, root := filepath.Join(base, "outside"), filepath.Join(base, "root")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	p, err := BuildViewPlan(outside, []string{"cursor"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := ApplyViewPlan(p)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	p, err = BuildViewPlan(root, []string{"windsurf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		junction := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", ".ai-memory", `..\outside\.ai-memory`)
		junction.Dir = root
		if result, err := junction.CombinedOutput(); err != nil {
			t.Skipf("无法创建目录联接: %v %s", err, result)
		}
	} else if err := os.Symlink(filepath.Join(outside, ".ai-memory"), filepath.Join(root, ".ai-memory")); err != nil {
		t.Skipf("无法创建目录符号链接: %v", err)
	}
	if linked, err := os.ReadFile(filepath.Join(root, ".ai-memory", "workspaces", "cursor.code-workspace")); err != nil || !bytes.Equal(linked, before) {
		t.Fatalf("未能构造真实目录链接: %v", err)
	}
	if _, err := ApplyViewPlan(p); err == nil {
		t.Fatal("计划后替换目录应阻止写入")
	}
	for _, targets := range [][]string{nil, {"cursor"}} {
		if _, err := RestoreViews(root, targets); err == nil {
			t.Fatal("链接目录不能恢复")
		}
	}
	if after, _ := os.ReadFile(paths[0]); !bytes.Equal(after, before) {
		t.Fatal("改动了外部文件")
	}
}
