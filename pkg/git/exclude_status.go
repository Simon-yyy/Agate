package git

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ExclusionStatus 分别记录本地排除文本、索引和实际匹配，通配符只检查代表路径。
type ExclusionStatus struct {
	Pattern string
	Probe   string
	Listed  bool
	Tracked bool
	Ignored bool
}

// InspectPrivateExclusions 只读检查，--no-index 使已跟踪文件的匹配状态也可独立观察。
func InspectPrivateExclusions(root string, patterns []string) ([]ExclusionStatus, error) {
	common, err := GetGitCommonDir(root)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(common, "info", "exclude"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	listed := make(map[string]bool)
	for _, line := range strings.Split(string(raw), "\n") {
		listed[strings.TrimSpace(line)] = true
	}
	if len(patterns) == 0 {
		patterns = DefaultExcludedItems
	}
	status := make([]ExclusionStatus, 0, len(patterns))
	paths := []string{"--no-optional-locks", "-C", root, "ls-files", "-z", "--"}
	var stdin bytes.Buffer
	for _, pattern := range patterns {
		probe := strings.ReplaceAll(pattern, "*", "agate-probe")
		if strings.HasSuffix(probe, "/") {
			probe += "agate-probe"
		}
		status = append(status, ExclusionStatus{Pattern: pattern, Probe: probe, Listed: listed[pattern]})
		paths = append(paths, ":(icase,literal)"+probe)
		stdin.WriteString(probe)
		stdin.WriteByte(0)
	}
	index, err := exec.Command("git", paths...).Output()
	if err != nil {
		return nil, fmt.Errorf("读取 Git 索引失败: %w", err)
	}
	cmd := exec.Command("git", "--no-optional-locks", "-C", root, "check-ignore", "--no-index", "--verbose", "--non-matching", "-z", "--stdin")
	cmd.Stdin = &stdin
	matches, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); err != nil && (!ok || exit.ExitCode() != 1) {
		return nil, fmt.Errorf("核验实际忽略规则失败: %w", err)
	}
	// Git -v -z 依次返回来源文件、行号、实际规则与查询路径，未匹配时前三项为空。
	fields := strings.Split(string(matches), "\x00")
	if len(fields) != len(status)*4+1 {
		return nil, fmt.Errorf("Git 忽略结果数量与请求不一致")
	}
	indexPaths := strings.Split(string(index), "\x00")
	for i := range status {
		s := &status[i]
		if fields[i*4+3] != s.Probe {
			return nil, fmt.Errorf("Git 忽略结果路径与请求不一致")
		}
		pattern := fields[i*4+2]
		s.Ignored = pattern != "" && !strings.HasPrefix(pattern, "!")
		for _, tracked := range indexPaths {
			if strings.EqualFold(tracked, s.Probe) {
				s.Tracked = true
				break
			}
		}
	}
	return status, nil
}
