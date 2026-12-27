package cmd

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"agate/pkg/harness"

	"github.com/spf13/cobra"
)

var flagWriteScan bool

type ProjectTopology struct {
	TechStack []string
	PortInfo  map[string]string
	Services  []string
	Warnings  []string
}

var scanPortRegex = regexp.MustCompile(`(?i)(?:^|[\s{,])['"]?(?:server\.port|port)['"]?\s*[:=]\s*['"]?(\d{1,5})['"]?(?:\s*(?:#|//|,|}|$))`)

var scanCmd = &cobra.Command{
	Use:   "scan",
	Short: "扫描当前工程配置，自动提取技术栈与端口拓扑",
	Long: `智能扫描当前代码库中的描述文件与配置文件：
- 识别技术栈（Maven/Spring Boot、npm/前端框架、Go、Python等）；
- 检索端口配置（server.port、vite port、.env 等）；
- 输出架构拓扑报告，支持通过 --write 自动丰富 MAP.md 与 contexts/context.md。`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println("=== [agate scan] 正在深度扫描工程技术拓扑 ===")

		topo := scanProject()

		fmt.Println("\n【识别到的技术栈】")
		if len(topo.TechStack) == 0 {
			fmt.Println("  - 未识别到标准技术栈描述文件（通用环境）")
		} else {
			for _, tech := range topo.TechStack {
				fmt.Printf("  - %s\n", tech)
			}
		}

		fmt.Println("\n【识别到的端口矩阵】")
		if len(topo.PortInfo) == 0 {
			fmt.Println("  - 未检测到显式端口配置（默认端口或纯库函数项目）")
		} else {
			var files []string
			for file := range topo.PortInfo {
				files = append(files, file)
			}
			sort.Strings(files)
			for _, file := range files {
				fmt.Printf("  - %-25s -> %s\n", file, topo.PortInfo[file])
			}
		}
		if len(topo.Warnings) > 0 {
			fmt.Println("\n【读取告警】")
			for _, w := range topo.Warnings {
				fmt.Printf("  - %s\n", w)
			}
		}

		if flagWriteScan {
			if err := harness.CheckProjectPath(".", "contexts/context.md"); err != nil {
				return err
			}
			if err := appendTopologyToAgents(topo); err != nil {
				return err
			}
			if err := appendTopologyToContext(topo); err != nil {
				return err
			}
			return nil
		}

		fmt.Println("\n💡 提示：运行 `agate scan --write` 可将上述扫描结果自动合并回填至 MAP.md 与 contexts/context.md")
		return nil
	},
}

func scanProject() *ProjectTopology {
	topo := &ProjectTopology{
		PortInfo: make(map[string]string),
	}

	// 1. 扫描构建与依赖文件
	if _, err := os.Stat("pom.xml"); err == nil {
		topo.TechStack = append(topo.TechStack, "Java / Maven / Spring Boot 体系")
	}
	if _, err := os.Stat("package.json"); err == nil {
		topo.TechStack = append(topo.TechStack, "Node.js / 前端包管理体系")
	}
	if _, err := os.Stat("go.mod"); err == nil {
		topo.TechStack = append(topo.TechStack, "Go 1.21+ / 单二进制 CLI 体系")
	}
	if _, err := os.Stat("requirements.txt"); err == nil {
		topo.TechStack = append(topo.TechStack, "Python 数据处理 / 脚本体系")
	}

	// 2. 扫描端口定义（固定键名边界与合法端口号 1..65535，区分无声明与读取失败）
	configCandidates := []string{
		"application.yml", "application.yaml", "application.properties",
		"vite.config.ts", "vite.config.js", ".env", ".env.local",
	}

	scanCandidate := func(path string) {
		if _, err := os.Stat(path); err != nil {
			if !os.IsNotExist(err) {
				topo.Warnings = append(topo.Warnings, fmt.Sprintf("检查配置文件 %s 状态失败: %v", filepath.ToSlash(path), err))
			}
			return
		}
		ports, err := extractPortsFromFile(path, scanPortRegex)
		slash := filepath.ToSlash(path)
		if err != nil {
			topo.Warnings = append(topo.Warnings, fmt.Sprintf("读取配置文件 %s 失败: %v", slash, err))
			return
		}
		if len(ports) > 0 {
			topo.PortInfo[slash] = "端口 " + strings.Join(ports, ", ")
		}
	}

	for _, cand := range configCandidates {
		scanCandidate(cand)
	}

	// 递归浅层检索一级子目录配置
	entries, _ := os.ReadDir(".")
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && entry.Name() != "node_modules" && entry.Name() != "vendor" {
			for _, cand := range configCandidates {
				scanCandidate(filepath.Join(entry.Name(), cand))
			}
		}
	}

	return topo
}

func stripInlinePortComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && (inSingle || inDouble) {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			continue
		}
		if ch == '#' {
			return strings.TrimSpace(line[:i])
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return strings.TrimSpace(line[:i])
		}
	}
	return line
}

func extractPortsFromFile(path string, re *regexp.Regexp) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var ports []string
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		cleanLine := stripInlinePortComment(line)
		if cleanLine == "" {
			continue
		}
		for _, matches := range re.FindAllStringSubmatch(cleanLine, -1) {
			if len(matches) <= 1 {
				continue
			}
			val := matches[1]
			num, convErr := strconv.Atoi(val)
			if convErr != nil || num < 1 || num > 65535 {
				continue
			}
			if !seen[val] {
				seen[val] = true
				ports = append(ports, val)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return ports, nil
}

// writeTopology 避免在扫描期间覆盖刚被用户修改的地图。
func writeTopology(path string, old []byte, content string) error {
	if err := harness.CheckProjectPath(".", path); err != nil {
		return err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, old) {
		return fmt.Errorf("地图 %s 已变化，请重新扫描", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("地图必须是普通文件 %s", path)
	}
	return harness.WriteFileAtomic(path, []byte(content), info.Mode().Perm())
}

func appendTopologyToAgents(topo *ProjectTopology) error {
	agentsFile := "MAP.md"
	if _, err := os.Lstat(agentsFile); os.IsNotExist(err) {
		// 兼容尚未迁移的旧项目。
		if _, legacyErr := os.Stat("AGENTS.md"); legacyErr == nil {
			agentsFile = "AGENTS.md"
		} else {
			return fmt.Errorf("未找到 MAP.md，请先执行 agate init")
		}
	}

	if err := harness.CheckProjectPath(".", agentsFile); err != nil {
		return err
	}
	content, err := os.ReadFile(agentsFile)
	if err != nil {
		return err
	}

	if agentsFile == "AGENTS.md" && !harness.IsLegacyMap(content) {
		return fmt.Errorf("AGENTS.md 不是旧版地图，请先初始化 MAP.md")
	}
	var sb strings.Builder
	sb.WriteString("\n\n<!-- agate scan autogen start -->\n")
	sb.WriteString("## 自动扫描推导拓扑\n")
	if len(topo.TechStack) > 0 {
		sb.WriteString("### 侦测技术栈:\n")
		for _, t := range topo.TechStack {
			sb.WriteString(fmt.Sprintf("- %s\n", t))
		}
	}
	if len(topo.PortInfo) > 0 {
		sb.WriteString("### 侦测端口矩阵:\n")
		var files []string
		for f := range topo.PortInfo {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			sb.WriteString(fmt.Sprintf("- `%s`: %s\n", f, topo.PortInfo[f]))
		}
	}
	sb.WriteString("<!-- agate scan autogen end -->\n")

	// 若已存在标记则替换，否则追加
	original := string(content)
	startTag := "<!-- agate scan autogen start -->"
	endTag := "<!-- agate scan autogen end -->"

	var finalContent string
	if startIdx := strings.Index(original, startTag); startIdx != -1 {
		if endIdx := strings.Index(original, endTag); endIdx > startIdx {
			finalContent = original[:startIdx] + strings.TrimSpace(sb.String()) + original[endIdx+len(endTag):]
		} else {
			finalContent = original + sb.String()
		}
	} else {
		finalContent = original + sb.String()
	}

	if err := writeTopology(agentsFile, content, finalContent); err != nil {
		return fmt.Errorf("写入 MAP.md 失败: %w", err)
	}

	fmt.Printf("  \033[92m[+] 扫描结果已成功合并回填至 %s\033[0m\n", agentsFile)
	return nil
}

func appendTopologyToContext(topo *ProjectTopology) error {
	contextFile := filepath.Join("contexts", "context.md")
	if err := harness.CheckProjectPath(".", contextFile); err != nil {
		return err
	}
	if _, err := os.Stat(contextFile); os.IsNotExist(err) {
		if _, err := harness.EnsureContext(); err != nil {
			return fmt.Errorf("初始化 contexts/context.md 失败: %w", err)
		}
	}

	content, err := os.ReadFile(contextFile)
	if err != nil {
		return err
	}

	var sb strings.Builder
	sb.WriteString("\n\n<!-- agate scan autogen start -->\n")
	sb.WriteString("## 自动推导运行时与端口契约\n")
	if len(topo.TechStack) > 0 {
		sb.WriteString("### 侦测技术栈与运行环境:\n")
		for _, t := range topo.TechStack {
			sb.WriteString(fmt.Sprintf("- %s\n", t))
		}
	}
	if len(topo.PortInfo) > 0 {
		sb.WriteString("### 侦测服务与端口契约:\n")
		var files []string
		for f := range topo.PortInfo {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			sb.WriteString(fmt.Sprintf("- `%s`: %s\n", f, topo.PortInfo[f]))
		}
	}
	sb.WriteString("<!-- agate scan autogen end -->\n")

	original := string(content)
	startTag := "<!-- agate scan autogen start -->"
	endTag := "<!-- agate scan autogen end -->"

	var finalContent string
	if startIdx := strings.Index(original, startTag); startIdx != -1 {
		if endIdx := strings.Index(original, endTag); endIdx > startIdx {
			finalContent = original[:startIdx] + strings.TrimSpace(sb.String()) + original[endIdx+len(endTag):]
		} else {
			finalContent = original + sb.String()
		}
	} else {
		finalContent = original + sb.String()
	}

	if err := writeTopology(contextFile, content, finalContent); err != nil {
		return fmt.Errorf("写入 contexts/context.md 失败: %w", err)
	}

	fmt.Println("  \033[92m[+] 扫描结果已成功合并回填至 contexts/context.md\033[0m")
	return nil
}

func init() {
	scanCmd.Flags().BoolVarP(&flagWriteScan, "write", "w", false, "将扫描出的技术拓扑自动回填至 MAP.md 与 contexts/context.md")
	rootCmd.AddCommand(scanCmd)
}
