package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckProjectPath 检查项目相对路径或绝对路径。拒绝已存在的链接、连接点和目录穿越。
// 调用方应在写入或清理前再次检查，不能仅依赖预演时的快照。
func CheckProjectPath(root, path string) error {
	base, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) {
		if !filepath.IsLocal(path) {
			return fmt.Errorf("非项目路径 %q", path)
		}
		path = filepath.Join(base, path)
	}
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("路径超出项目根目录 %q", path)
	}
	if info, err := os.Lstat(base); err == nil {
		if !info.IsDir() || hasReparsePoint(info) {
			return fmt.Errorf("项目根目录异常 %q", base)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	current := base
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || hasReparsePoint(info) {
			return fmt.Errorf("拒绝经符号链接或重解析点操作项目文件 %q", current)
		}
	}
	return nil
}

// IsLegacyMap 兼容迁移前的地图模板，排除仅用于 Codex 规约分发的入口。
func IsLegacyMap(data []byte) bool {
	s := string(data)
	if strings.Contains(s, "agate:codex-rules:") {
		return false
	}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# 项目模块地图") || strings.HasPrefix(line, "# 项目架构地图") || line == "<!-- agate scan autogen start -->" || (strings.HasPrefix(line, "## ") && strings.Contains(line, "模块拓扑与职责分工")) {
			return true
		}
	}
	return false
}
