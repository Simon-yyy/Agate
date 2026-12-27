package cmd

import (
	"agate/pkg/config"
	"agate/pkg/guard"
	"agate/pkg/verification"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

const (
	dynamicSkipNone        = ""
	dynamicSkipNoToolchain = string(verification.TestNoToolchain)
	dynamicSkipNoTestSuite = string(verification.TestNoSuite)
)

type dynamicTestOutcome struct {
	Status     verification.TestStatus
	Executed   bool
	Passed     bool
	Skipped    bool
	SkipReason string
	Summary    string
	Err        error
}

// runDynamicTests 调度 Phase 1 动态测试（优先自检脚本，其次框架探测）
func runDynamicTests(workDir string, strict bool) (passed bool, summary string, err error) {
	outcome := runDynamicTestsWithOutcome(workDir, strict)
	return outcome.Passed, outcome.Summary, outcome.Err
}

const scriptExitNoToolchain = 3

func runDynamicTestsWithOutcome(workDir string, strict bool) dynamicTestOutcome {
	return runDynamicTestsWithConfig(workDir, strict, config.VerifyConfig{})
}

func wrapShellCommand(rawCmd string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/c", rawCmd}
	}
	return "sh", []string{"-c", rawCmd}
}

// maxTestLogLines 审查报告中测试控制台日志保留的最大行数 (尾部截断，防止报告体积失控)
const maxTestLogLines = 400

// tailLines 保留日志尾部最多 maxLines 行，被截断时头部追加省略标注
func tailLines(s string, maxLines int) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	if len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	return fmt.Sprintf("... (前 %d 行已截断，仅保留尾部 %d 行) ...\n%s",
		len(lines)-maxLines, maxLines, strings.Join(lines[len(lines)-maxLines:], "\n"))
}

const (
	maxTestLogBytes = 64 << 10
	skipMarker      = "[SKIP:NO_TOOLCHAIN]"
)

// syncBuffer 边接收边裁剪，标记扫描跨写入边界，独立于可见日志的尾部。
type syncBuffer struct {
	mu      sync.Mutex
	buf     []byte
	clipped bool
	marked  bool
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if !b.marked {
		tail := b.buf
		if len(tail) >= len(skipMarker) {
			tail = tail[len(tail)-len(skipMarker)+1:]
		}
		head := p
		if len(head) > len(skipMarker) {
			head = head[:len(skipMarker)]
		}
		b.marked = bytes.Contains(p, []byte(skipMarker)) || bytes.Contains(append(append([]byte(nil), tail...), head...), []byte(skipMarker))
	}
	if n >= maxTestLogBytes {
		b.clipped = b.clipped || n+len(b.buf) > maxTestLogBytes
		b.buf = append(b.buf[:0], p[n-maxTestLogBytes:]...)
	} else {
		if len(b.buf)+n > maxTestLogBytes {
			b.clipped = true
			b.buf = b.buf[len(b.buf)+n-maxTestLogBytes:]
		}
		b.buf = append(b.buf, p...)
	}
	return n, nil
}
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := strings.ToValidUTF8(string(b.buf), "�")
	if b.clipped {
		// 避免从敏感值中间开始显示一行。
		if pos := strings.IndexByte(s, '\n'); pos >= 0 {
			s = s[pos+1:]
		} else {
			s = "[超长单行已省略]"
		}
		s = "[日志已截断]\n" + s
	}
	return tailLines(s, maxTestLogLines)
}

var sensitiveOption = regexp.MustCompile("(?i)(--?(?:password|passwd|token|secret|api[_-]?key|access[_-]?key|authorization)(?:=|[ \\t]+))[^\\r\\n]*")

// 参数值可能单独出现在输出中。带敏感参数的命令只报告序号与状态。
var sensitiveCommand = regexp.MustCompile(`(?i)(password|passwd|token|secret|api[-_]?key|access[-_]?key|authorization|bearer|credential)([[:space:]"'=]|$)`)

func safeTestOutput(logText, rawCommand string) string {
	if rawCommand != "" {
		if sensitiveCommand.MatchString(rawCommand) || guard.MaskSensitiveText(rawCommand) != rawCommand {
			return "[敏感配置命令的输出已省略]"
		}
		logText = strings.ReplaceAll(logText, rawCommand, "[配置命令已隐藏]")
	}
	return guard.MaskSensitiveText(sensitiveOption.ReplaceAllString(logText, "${1}[REDACTED]"))
}

func executeTest(dir, command string, args []string, rawCommand string) (string, bool, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	var output syncBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	cmd.Stdin = os.Stdin
	err := cmd.Run()
	return safeTestOutput(output.String(), rawCommand), output.marked, err
}

func runShellCommandInDir(dir, command string, args ...string) (string, error) {
	output, _, err := executeTest(dir, command, args, "")
	return output, err
}
func runShellCommand(command string, args ...string) (string, error) {
	return runShellCommandInDir(".", command, args...)
}

func testResult(status verification.TestStatus, strict bool, summary string) dynamicTestOutcome {
	result := dynamicTestOutcome{Status: status, Passed: status.Accepted(strict), Skipped: status.Skipped(), Summary: summary}
	if result.Skipped {
		result.SkipReason = string(status)
		if strict {
			result.Summary = "严格模式拦截: " + summary
		}
	}
	if !result.Passed {
		result.Err = errors.New(strings.SplitN(result.Summary, "\n", 2)[0])
	}
	return result
}

func runDynamicTestsWithConfig(workDir string, strict bool, verifyCfg config.VerifyConfig) dynamicTestOutcome {
	out := rootCmd.OutOrStdout()
	var combined syncBuffer
	executed := false
	finish := func(status verification.TestStatus, summary string) dynamicTestOutcome {
		if text := combined.String(); text != "" {
			summary += "\n" + text
		}
		result := testResult(status, strict, summary)
		result.Executed = executed && !result.Skipped
		return result
	}
	run := func(label, command string, args []string, rawCommand string, script, pytest bool) dynamicTestOutcome {
		output, marked, err := executeTest(workDir, command, args, rawCommand)
		if output != "" {
			fmt.Fprintln(&combined, output)
		}
		if err == nil {
			executed = true
			return dynamicTestOutcome{Passed: true, Executed: true, Status: verification.TestPassed}
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			executed = true
			if script && marked && exit.ExitCode() == scriptExitNoToolchain {
				return finish(verification.TestNoToolchain, label+" 缺少运行工具链，未执行动态测试")
			}
			if pytest && exit.ExitCode() == 5 {
				return finish(verification.TestNoCases, "pytest 未收集到测试用例")
			}
			return finish(verification.TestFailed, fmt.Sprintf("%s 执行失败 (退出码 %d)", label, exit.ExitCode()))
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return finish(verification.TestNoToolchain, label+" 缺少运行工具链")
		}
		return finish(verification.TestFailed, label+" 无法启动，请检查文件权限和执行环境")
	}

	if script, shell, args := detectCustomScript(workDir); script != "" {
		label := "本地自检脚本 " + script
		fmt.Fprintln(out, "执行"+label)
		if r := run(label, shell, args, "", true, false); r.Status != verification.TestPassed {
			return r
		}
		return finish(verification.TestPassed, label+" 验证通过")
	}
	if len(verifyCfg.Commands) > 0 {
		fmt.Fprintf(out, "执行配置文件自检命令 ([verify]，共 %d 条)\n", len(verifyCfg.Commands))
		for i, raw := range verifyCfg.Commands {
			label := fmt.Sprintf("配置自检命令 #%d", i+1)
			if strings.TrimSpace(raw) == "" {
				return finish(verification.TestInvalidConfig, label+" 为空")
			}
			shell, args := wrapShellCommand(raw)
			if r := run(label, shell, args, raw, true, false); r.Status != verification.TestPassed {
				return r
			}
		}
		return finish(verification.TestPassed, "配置自检命令 ([verify]) 验证通过")
	}
	cand, ok := inspectFrameworkTest(workDir)
	if !ok {
		if hasCustomScriptFile(workDir) {
			return finish(verification.TestNoToolchain, "检测到自检入口但缺少运行工具链")
		}
		return finish(verification.TestNoSuite, "未检测到自检脚本或测试套件，未执行动态测试")
	}
	if cand.invalid != "" {
		return finish(verification.TestInvalidConfig, cand.invalid)
	}
	opt, ready := availableRunner(workDir, cand)
	if !ready {
		return finish(verification.TestNoToolchain, cand.name+" 缺少运行工具链，未执行动态测试")
	}
	fmt.Fprintf(out, "自动调度 %s 测试套件...\n", opt.name)
	for i, args := range append([][]string{opt.args}, opt.additional...) {
		label := opt.name + " 测试"
		if len(opt.additional) > 0 {
			label += fmt.Sprintf(" #%d", i+1)
		}
		if r := run(label, opt.command, args, "", false, opt.name == "Python"); r.Status != verification.TestPassed {
			return r
		}
	}
	return finish(verification.TestPassed, opt.name+" 测试套件验证通过")
}
