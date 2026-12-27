package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFailedRenamePreservesUnrelatedBackup(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "original")
	for _, p := range []string{dst, dst + ".replacing"} {
		if err := os.WriteFile(p, []byte(p), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ReplaceAtomicFile(filepath.Join(root, "missing"), dst); err == nil {
		t.Fatal("不存在的源文件不应写入成功")
	}
	for _, p := range []string{dst, dst + ".replacing"} {
		if data, err := os.ReadFile(p); err != nil || string(data) != p {
			t.Errorf("原有文件被破坏 %s: %v", p, err)
		}
	}
}

func TestProjectPathAndMap(t *testing.T) {
	root := t.TempDir()
	if CheckProjectPath(root, filepath.Join(root, "contexts", "context.md")) != nil || CheckProjectPath(root, filepath.Join(root, "..", "escaped")) == nil {
		t.Fatal("项目路径边界判断错误")
	}
	if IsLegacyMap([]byte("# Codex 项目规约入口")) || !IsLegacyMap([]byte("# 项目模块地图")) {
		t.Fatal("旧地图判定错误")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "contexts")); err != nil {
		if runtime.GOOS != "windows" {
			t.Skip(err)
		}
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", filepath.Join(root, "contexts"), t.TempDir()).CombinedOutput(); err != nil {
			t.Skipf("目录联接不可用 %v %s", err, out)
		}
	}
	if err := CheckProjectPath(root, "contexts/context.md"); err == nil {
		t.Fatal("父目录链接应被拒绝")
	}
}
