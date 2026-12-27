package git

import (
	"agate/pkg/agent"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"agate/pkg/harness"
)

const preCommitScriptTemplate = `#!/usr/bin/env bash
# --- agate hook: pre-commit ---
# agate-template: 2
# agate 自动生成的 pre-commit 验证门禁 (针对 Git 暂存区 Index 精准审计)
set -e

# 先执行既有第三方 pre-commit 钩子，确保其格式化或重新暂存的结果随后统一受 Agate 暂存快照校验
HOOK_DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -f "$HOOK_DIR/pre-commit.agate.bak" ] && [ -x "$HOOK_DIR/pre-commit.agate.bak" ]; then
    "$HOOK_DIR/pre-commit.agate.bak" "$@" || exit $?
fi
if [ -n "__ORIG_HOOKS_DIR__" ] && [ -f "__ORIG_HOOKS_DIR__/pre-commit" ] && [ -x "__ORIG_HOOKS_DIR__/pre-commit" ]; then
    "__ORIG_HOOKS_DIR__/pre-commit" "$@" || exit $?
fi

AGATE_BIN=""
if command -v agate >/dev/null 2>&1; then
    AGATE_BIN="agate"
elif [ -n "__AGATE_BIN__" ] && [ -x "__AGATE_BIN__" ]; then
    AGATE_BIN="__AGATE_BIN__"
else
    echo -e "\n\033[91m[FAIL] pre-commit 门禁拦截: 未找到可执行的 agate 程序！\033[0m" >&2
    echo -e ">> 为防止丢失 Phase 0 静态安全审计，禁止降级跳过 agate。" >&2
    echo -e ">> 请确保系统 PATH 包含 agate，或使用 git commit --no-verify 应急跳过。\n" >&2
    exit 1
fi

"$AGATE_BIN" verify --staged || exit 1

exit 0
`

const prePushScriptTemplate = `#!/usr/bin/env bash
# --- agate hook: pre-push ---
# agate-template: 2
# agate 自动生成的 pre-push 验证门禁与防越权硬卡口
set -e

# 1. 物理防 AI/脚本自动化偷跑推流 (Anti-Automation Gate, Fail-Fast 毫秒短路)
# 注意：Git 调用 pre-push 时会将待推送分支列表通过 stdin (fd 0) 管道喂入，因此 fd 0 永远为管道；
# 必须检测 stdout (fd 1) 或 stderr (fd 2) 是否连接至真实终端，或检查环境变量显式授权 (仅认 1 或 true)。
is_authorized=0
if [ "$ALLOW_AUTOMATED_PUSH" = "1" ] || [ "$ALLOW_AUTOMATED_PUSH" = "true" ]; then
    is_authorized=1
fi

# 增加 Agent/CI 自动化环境指纹检测 (防 PTY 伪终端伪造 TTY 绕过 RSK-001)
is_agent_env=0
if __RUNNER_ENV_CHECK__; then
    is_agent_env=1
fi
if [ -n "$AGATE_SESSION_CONTEXT" ]; then
    ctx_lower=$(printf '%s' "$AGATE_SESSION_CONTEXT" | tr '[:upper:]' '[:lower:]')
    case "$ctx_lower" in
        *runner=*|*editor=*)
            is_agent_env=1
            ;;
    esac
fi

if [ "$is_authorized" -eq 0 ]; then
    if [ "$is_agent_env" -eq 1 ] || { [ ! -t 1 ] && [ ! -t 2 ]; }; then
        echo -e "\n\033[91m=================================================================\033[0m"
        echo -e "\033[91m[BLOCKED] 触发 Agate pre-push 物理硬门禁拦截！\033[0m"
        echo -e ">> 检测到当前处于非交互终端或智能体自动化环境尝试执行 git push。"
        echo -e ">> 安全保护：未获得人类用户显式授权，严禁任何 AI/脚本擅自偷跑推流！"
        echo -e ">> 授权通道：唯有在用户明确指令推送时，声明 ALLOW_AUTOMATED_PUSH=1 方可执行；"
        echo -e ">> 常规场景：请由人类用户在交互式终端中手动敲击 git push。"
        echo -e "\033[91m=================================================================\033[0m\n"
        exit 1
    fi
fi

# 2. 捕获 Git pre-push stdin 待推送引用列表，用于绑定目标提交快照及透传第三方 Hook
REMOTE_NAME="${1:-}"
push_refs=""
if [ ! -t 0 ]; then
    push_refs=$(cat)
fi

ZERO_OID="0000000000000000000000000000000000000000"
ref_lines=0
delete_only=1
commit_list=""

append_commit() {
    cand="$1"
    [ -z "$cand" ] && return
    case " $commit_list " in
        *" $cand "*) ;;
        *) commit_list="$commit_list $cand" ;;
    esac
}

while IFS=' ' read -r local_ref local_oid remote_ref remote_oid; do
    [ -z "$local_ref" ] && [ -z "$local_oid" ] && continue
    ref_lines=$((ref_lines + 1))
    if [ -n "$local_oid" ] && [ "$local_oid" != "$ZERO_OID" ]; then
        delete_only=0
        target_commit=$(git rev-parse --verify --quiet "${local_oid}^{commit}" 2>/dev/null || true)
        if [ -z "$target_commit" ]; then
            echo -e "\n\033[91m[FAIL] pre-push 阻断: 无法解析目标提交快照 ${local_oid}，禁止推流！\033[0m" >&2
            exit 1
        fi
        if [ -n "$remote_oid" ] && [ "$remote_oid" != "$ZERO_OID" ] && git cat-file -e "${remote_oid}^{commit}" 2>/dev/null; then
            if ! range_commits=$(git rev-list "${remote_oid}..${target_commit}" 2>/dev/null); then
                echo -e "\n\033[91m[FAIL] pre-push 阻断: 枚举待推送历史提交范围 (${remote_oid}..${target_commit}) 失败，禁止退化为仅验证尖端！\033[0m" >&2
                exit 1
            fi
        else
            if [ -n "$REMOTE_NAME" ] && [ -n "$(git for-each-ref --count=1 "refs/remotes/${REMOTE_NAME}" 2>/dev/null || true)" ]; then
                if ! range_commits=$(git rev-list "${target_commit}" --not --glob="refs/remotes/${REMOTE_NAME}/*" 2>/dev/null); then
                    echo -e "\n\033[91m[FAIL] pre-push 阻断: 枚举待推送至 ${REMOTE_NAME} 的历史提交 (${target_commit}) 失败，禁止退化为仅验证尖端！\033[0m" >&2
                    exit 1
                fi
            else
                if ! range_commits=$(git rev-list "${target_commit}" 2>/dev/null); then
                    echo -e "\n\033[91m[FAIL] pre-push 阻断: 枚举待推送新增历史提交 (${target_commit}) 失败，禁止退化为仅验证尖端！\033[0m" >&2
                    exit 1
                fi
            fi
        fi
        for oid in $range_commits; do
            append_commit "$oid"
        done
        append_commit "$target_commit"
    fi
done <<EOF
$push_refs
EOF

# 3. 查找可用 agate，并按待推送提交（含新增历史中间提交）绑定静态审计与动态自检
AGATE_BIN=""
if command -v agate >/dev/null 2>&1; then
    AGATE_BIN="agate"
elif [ -n "__AGATE_BIN__" ] && [ -x "__AGATE_BIN__" ]; then
    AGATE_BIN="__AGATE_BIN__"
fi

if [ "$ref_lines" -eq 0 ]; then
    if [ ! -t 0 ]; then
        echo "  [i] pre-push: 无待更新的远端引用，跳过提交校验"
    else
        echo -e "\n\033[91m[FAIL] pre-push 阻断: 未接收到待推送引用列表，无法获取目标快照！\033[0m" >&2
        exit 1
    fi
elif [ "$delete_only" -eq 0 ]; then
    if [ -z "$AGATE_BIN" ]; then
        echo -e "\n\033[91m[FAIL] pre-push 阻断: 未找到可执行的 agate 程序，禁止降级跳过静态审计！\033[0m" >&2
        exit 1
    fi
    if [ -z "$commit_list" ]; then
        echo -e "\n\033[91m[FAIL] pre-push 阻断: 未能解析待推送提交列表，禁止推流！\033[0m" >&2
        exit 1
    fi
    for oid in $commit_list; do
        "$AGATE_BIN" verify --commit "$oid" || {
            echo -e "\033[91m[FAIL] pre-push 阻断: 待推送提交 $oid 未通过工程自检或代码洁癖门禁，禁止推流至远端!\033[0m" >&2
            exit 1
        }
    done
fi

# 4. 链式保留既有第三方 pre-push 钩子
HOOK_DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -f "$HOOK_DIR/pre-push.agate.bak" ] && [ -x "$HOOK_DIR/pre-push.agate.bak" ]; then
    printf '%s\n' "$push_refs" | "$HOOK_DIR/pre-push.agate.bak" "$@" || exit $?
fi
if [ -n "__ORIG_HOOKS_DIR__" ] && [ -f "__ORIG_HOOKS_DIR__/pre-push" ] && [ -x "__ORIG_HOOKS_DIR__/pre-push" ]; then
    printf '%s\n' "$push_refs" | "__ORIG_HOOKS_DIR__/pre-push" "$@" || exit $?
fi

exit 0
`

// 保留用于静态断言的默认脚本文本
var (
	preCommitScript = renderHookScript(preCommitScriptTemplate, "", "")
	prePushScript   = renderHookScript(prePushScriptTemplate, "", "")
)

// agateHookMarker SPEC 3.2.2 规定的 Hook 专用标识行前缀，用于精准识别 agate 托管钩子
const agateHookMarker = "# --- agate hook: "
const agateHookProxyMarker = "# --- agate hook-proxy: "
const hooksMetaFileName = ".agate_hooks_meta.json"
const legacyOrigHooksFileName = ".agate_orig_hooks_path"

type hooksInstallMeta struct {
	ScriptDigests   map[string]string `json:"script_digests,omitempty"`
	AgateBin        string            `json:"agate_bin,omitempty"`
	HadLocalConfig  bool              `json:"had_local_config"`
	LocalHooksPath  string            `json:"local_hooks_path,omitempty"`
	OrigEffective   string            `json:"orig_effective_dir,omitempty"`
	ManagedHooksDir string            `json:"managed_hooks_dir,omitempty"`
	ProxiedHooks    []string          `json:"proxied_hooks,omitempty"`
}

func shellSingleQuoteEscape(s string) string {
	// 当前模板片段置于双引号中，先转义双引号安全字符避免注入
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
	return replacer.Replace(filepath.ToSlash(s))
}

func renderHookScript(tpl, agateBin, origHooksDir string) string {
	keys := append([]string{"CI", "GITHUB_ACTIONS", "AI_AGENT"}, agent.RunnerEnvKeys()...)
	checks := make([]string, 0, len(keys))
	for _, key := range keys {
		checks = append(checks, `[ -n "$`+key+`" ]`)
	}
	return strings.NewReplacer("__AGATE_BIN__", shellSingleQuoteEscape(agateBin), "__ORIG_HOOKS_DIR__", shellSingleQuoteEscape(origHooksDir), "__RUNNER_ENV_CHECK__", strings.Join(checks, " || ")).Replace(tpl)
}

// isAgateManagedHook 判断钩子脚本内容是否由 agate 管理。
// 新版按 SPEC 标识行识别；同时兼容历史版本脚本注释 ("agate 自动生成") 与代理脚本。
func isAgateManagedHook(content string) bool {
	return strings.Contains(content, agateHookMarker) ||
		strings.Contains(content, agateHookProxyMarker) ||
		strings.Contains(content, "agate 自动生成")
}

func hookDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// 在写元数据或还原备份之前核对安装时的脚本。版本升级与用户手改要分开判断。
func checkManagedScripts(hookDir string, meta hooksInstallMeta) error {
	for _, name := range []string{"pre-commit", "pre-push"} {
		if err := harness.CheckProjectPath(hookDir, name); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(hookDir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !isAgateManagedHook(string(data)) {
			continue
		}
		stored := meta.ScriptDigests[name]
		if stored == "" && !strings.Contains(string(data), "# agate-template:") {
			continue
		}
		if stored != hookDigest(data) {
			return fmt.Errorf("%s 带有受管标记但内容与安装记录不符，保留原文件，请先核对手工修改", name)
		}
	}
	return nil
}

// backupExistingHook 在覆盖写入前，将已存在的非 agate 托管钩子自动备份为 *.agate.bak
func backupExistingHook(hookPath string) error {
	content, err := os.ReadFile(hookPath)
	if err != nil {
		return nil // 无既有文件，无需备份
	}
	if isAgateManagedHook(string(content)) {
		return nil // agate 自己的旧版本钩子，直接覆盖即可
	}
	backupPath := hookPath + ".agate.bak"
	if existing, err := os.ReadFile(backupPath); err == nil {
		if !bytes.Equal(existing, content) {
			return fmt.Errorf("旧备份与当前钩子内容不同，拒绝覆盖 %s", backupPath)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := harness.CopyFile(hookPath, backupPath); err != nil {
		return fmt.Errorf("备份既有自定义钩子失败 [%s -> %s]: %w", hookPath, backupPath, err)
	}
	fmt.Printf("  \033[93m[!] 发现既有自定义钩子 [%s]，已自动安全备份至 %s\033[0m\n", hookPath, backupPath)
	return nil
}

// restoreHookBackupFile 还原单个既有自定义钩子备份；当 Rename 与兜底 Copy 均失败时严禁删除原备份文件
func restoreHookBackupFile(bak, dst string, renameFn func(string, string) error, copyFn func(string, string) error) error {
	if _, err := os.Stat(bak); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("检查自定义钩子备份失败 [%s]: %w", bak, err)
	}
	if dstContent, err := os.ReadFile(dst); err == nil {
		if !isAgateManagedHook(string(dstContent)) {
			fmt.Printf("  \033[93m[!] 检测到目标钩子 [%s] 已被用户自定义替换，跳过恢复早期备份 [%s]\033[0m\n", dst, bak)
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查目标钩子归属失败 [%s]: %w", dst, err)
	}
	if renameErr := renameFn(bak, dst); renameErr != nil {
		if copyErr := copyFn(bak, dst); copyErr != nil {
			return fmt.Errorf("还原自定义钩子备份失败 [%s -> %s]（已保留原备份文件）: rename=%v; copy=%w", bak, dst, renameErr, copyErr)
		}
		if rmErr := os.Remove(bak); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("已还原钩子 [%s]，但清理备份文件 [%s] 失败: %w", dst, bak, rmErr)
		}
	}
	return nil
}

// restoreHookBackups 在卸载时还原安装前的自定义钩子备份 (SPEC 3.2.1: 精准清理还原)
func restoreHookBackups(hookDir string) error {
	for _, name := range []string{"pre-commit", "pre-push"} {
		p := filepath.Join(hookDir, name)
		bak := p + ".agate.bak"
		if err := restoreHookBackupFile(bak, p, os.Rename, harness.CopyFile); err != nil {
			return err
		}
	}
	return nil
}

func resolveGitConfigValue(workDir string, localOnly bool, key string) (val string, present bool, err error) {
	if localOnly {
		return resolveGitConfigValueByScope(workDir, "--local", key)
	}
	return resolveGitConfigValueByScope(workDir, "", key)
}

func resolveGitConfigValueByScope(workDir, scopeFlag, key string) (val string, present bool, err error) {
	args := []string{"config"}
	if scopeFlag != "" {
		args = append(args, scopeFlag)
	}
	args = append(args, "--get", key)
	cmd := exec.Command("git", args...)
	cmd.Dir = workDir
	out, runErr := cmd.Output()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("读取 git config %s 失败: %w", key, runErr)
	}
	return strings.TrimSpace(string(out)), true, nil
}

// resolveNonLocalHooksPath 解析除 local 作用域外实际生效的 core.hooksPath，
// 以便重装托管门禁时刷新已变更或已撤销的全局/系统配置。
func resolveNonLocalHooksPath(workDir, gitCommonDir, hookDir string) (string, error) {
	cmd := exec.Command("git", "config", "--show-scope", "--get-all", "core.hooksPath")
	cmd.Dir = workDir
	out, runErr := cmd.Output()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			switch exitErr.ExitCode() {
			case 1:
				return "", nil
			case 129:
				if val, ok, err := resolveGitConfigValueByScope(workDir, "--global", "core.hooksPath"); err != nil {
					return "", err
				} else if ok {
					return val, nil
				}
				if val, ok, err := resolveGitConfigValueByScope(workDir, "--system", "core.hooksPath"); err != nil {
					return "", err
				} else if ok {
					return val, nil
				}
				return "", nil
			}
		}
		return "", fmt.Errorf("读取非本地 git config core.hooksPath 失败: %w", runErr)
	}

	effective := ""
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		scope := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if scope == "local" {
			continue
		}
		if scope == "worktree" && samePhysicalPath(resolveEffectiveHookDir(workDir, gitCommonDir, val), hookDir) {
			continue
		}
		effective = val
	}
	return effective, nil
}

func resolveEffectiveHookDir(workDir, gitCommonDir, rawHooksPath string) string {
	if rawHooksPath == "" {
		return filepath.Join(gitCommonDir, "hooks")
	}
	if filepath.IsAbs(rawHooksPath) {
		return filepath.Clean(rawHooksPath)
	}
	if repoRoot, err := GetRepoRoot(workDir); err == nil && repoRoot != "" {
		return filepath.Clean(filepath.Join(repoRoot, rawHooksPath))
	}
	return filepath.Clean(filepath.Join(workDir, rawHooksPath))
}

func samePhysicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	realA, rErrA := filepath.EvalSymlinks(absA)
	if rErrA == nil {
		absA = realA
	}
	realB, rErrB := filepath.EvalSymlinks(absB)
	if rErrB == nil {
		absB = realB
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(absA), filepath.Clean(absB))
	}
	return filepath.Clean(absA) == filepath.Clean(absB)
}

func currentAgateExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	base := strings.ToLower(filepath.Base(exe))
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return ""
	}
	return filepath.ToSlash(exe)
}

func proxyScriptFor(dir, name string) string {
	return fmt.Sprintf("#!/usr/bin/env bash\n%s%s ---\nexec \"%s\" \"$@\"\n",
		agateHookProxyMarker, name, shellSingleQuoteEscape(filepath.Join(dir, name)))
}

func eligibleProxyName(name string) bool {
	return filepath.IsLocal(name) && filepath.Base(name) == name && !strings.ContainsAny(name, "\r\n") &&
		name != "pre-commit" && name != "pre-push" && !strings.HasSuffix(name, ".sample") &&
		!strings.HasSuffix(name, ".agate.bak") && !strings.HasPrefix(name, ".")
}

// 只清理在元数据中登记且正文仍与原代理完全相同的脚本。
func pruneProxies(hookDir, oldDir string, previous []string, keep map[string]bool) error {
	for _, name := range previous {
		if !eligibleProxyName(name) || keep[name] {
			continue
		}
		p := filepath.Join(hookDir, name)
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if string(data) == proxyScriptFor(oldDir, name) {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
	}
	return nil
}

func reconcileProxies(origDir, hookDir, oldDir string, previous []string) ([]string, error) {
	var entries []os.DirEntry
	if origDir != "" && !samePhysicalPath(origDir, hookDir) {
		var err error
		entries, err = os.ReadDir(origDir)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("读取上游钩子失败: %w", err)
		}
	}
	owned := make(map[string]bool)
	for _, name := range previous {
		owned[name] = true
	}
	var proxied []string
	keep := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if !eligibleProxyName(name) {
			continue
		}
		info, err := os.Stat(filepath.Join(origDir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0111 == 0) {
			continue
		}
		dst := filepath.Join(hookDir, name)
		if err := harness.CheckProjectPath(hookDir, name); err != nil {
			return nil, err
		}
		existing, err := os.ReadFile(dst)
		if err == nil && (!owned[name] || string(existing) != proxyScriptFor(oldDir, name)) {
			continue
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err := harness.WriteFileAtomic(dst, []byte(proxyScriptFor(origDir, name)), 0755); err != nil {
			return nil, err
		}
		keep[name] = true
		proxied = append(proxied, name)
	}
	return proxied, pruneProxies(hookDir, oldDir, previous, keep)
}

func checkHookOverride(gitCommonDir, hookDir string) error {
	out, err := exec.Command("git", "config", "--show-scope", "--get", "core.hooksPath").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && (exit.ExitCode() == 1 || exit.ExitCode() == 129) {
			return nil
		}
		return fmt.Errorf("读取 core.hooksPath 作用域失败: %w", err)
	}
	scope, value, ok := strings.Cut(strings.TrimRight(string(out), "\r\n"), "\t")
	if ok && (scope == "worktree" || scope == "command") && !samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, value), hookDir) {
		return fmt.Errorf("%s 级 core.hooksPath 会覆盖本地门禁，请先处理该配置", scope)
	}
	return nil
}

// InstallHooks 安装基于 core.hooksPath 的本地 pre-commit 与 pre-push 双重物理硬门禁，
// 同时保留安装前原有 Hook 目录下其它事件脚本与原 pre-commit / pre-push 的链式执行。
func InstallHooks() error {
	gitCommonDir, err := GetGitCommonDir()
	if err != nil {
		return fmt.Errorf("当前目录不是 Git 仓库或工作树根目录: %w", err)
	}

	hookDir := filepath.Join(gitCommonDir, "custom-hooks")
	if repoRoot, rErr := GetRepoRoot("."); rErr == nil && repoRoot != "" {
		absCommon, cErr := filepath.Abs(gitCommonDir)
		absRoot, rootErr := filepath.Abs(repoRoot)
		if cErr == nil && rootErr == nil {
			if rel, relErr := filepath.Rel(absRoot, filepath.Join(absCommon, "custom-hooks")); relErr == nil && !strings.HasPrefix(rel, "..") {
				hookDir = filepath.Join(absRoot, rel)
			} else {
				hookDir = filepath.Join(absCommon, "custom-hooks")
			}
		}
	}
	if err := checkHookOverride(gitCommonDir, hookDir); err != nil {
		return err
	}
	if err := harness.CheckProjectPath(gitCommonDir, "custom-hooks"); err != nil {
		return err
	}
	if err := os.MkdirAll(hookDir, 0755); err != nil {
		return fmt.Errorf("创建 Hook 目录失败: %w", err)
	}

	// 1. 解析并记录安装前的有效 core.hooksPath 与实际 Hook 目录（兼容旧版 .agate_orig_hooks_path 继承）
	metaPath := filepath.Join(hookDir, hooksMetaFileName)
	origHooksPathFile := filepath.Join(hookDir, legacyOrigHooksFileName)
	var meta hooksInstallMeta
	if data, readErr := os.ReadFile(metaPath); readErr == nil {
		if err := json.Unmarshal(data, &meta); err != nil {
			return fmt.Errorf("钩子元数据损坏: %w", err)
		}
	} else if !os.IsNotExist(readErr) {
		return readErr
	}
	if err := checkManagedScripts(hookDir, meta); err != nil {
		return err
	}
	prevOrigEffective := meta.OrigEffective
	if meta.ManagedHooksDir == "" {
		absHookDir, _ := filepath.Abs(hookDir)
		legacyOrig := ""
		if legacyData, legacyErr := os.ReadFile(origHooksPathFile); legacyErr == nil {
			cand := strings.TrimSpace(string(legacyData))
			if cand != "" && !samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, cand), hookDir) {
				legacyOrig = cand
			}
		}

		localVal, hasLocal, cfgErr := resolveGitConfigValue(".", true, "core.hooksPath")
		if cfgErr != nil {
			return cfgErr
		}
		effectiveVal, _, effErr := resolveGitConfigValue(".", false, "core.hooksPath")
		if effErr != nil {
			return effErr
		}

		if legacyOrig != "" && (!hasLocal || samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, localVal), hookDir)) {
			origDir := resolveEffectiveHookDir(".", gitCommonDir, legacyOrig)
			if samePhysicalPath(origDir, hookDir) {
				origDir = ""
			}
			meta = hooksInstallMeta{
				HadLocalConfig:  true,
				LocalHooksPath:  legacyOrig,
				OrigEffective:   origDir,
				ManagedHooksDir: absHookDir,
			}
		} else {
			origDir := resolveEffectiveHookDir(".", gitCommonDir, effectiveVal)
			if samePhysicalPath(origDir, hookDir) {
				origDir = ""
			}
			meta = hooksInstallMeta{
				HadLocalConfig:  hasLocal && !samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, localVal), hookDir),
				LocalHooksPath:  localVal,
				OrigEffective:   origDir,
				ManagedHooksDir: absHookDir,
			}
			if samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, localVal), hookDir) {
				meta.HadLocalConfig = false
				meta.LocalHooksPath = ""
			}
		}
	} else {
		localVal, hasLocal, cfgErr := resolveGitConfigValue(".", true, "core.hooksPath")
		if cfgErr != nil {
			return cfgErr
		}
		localEffective := resolveEffectiveHookDir(".", gitCommonDir, localVal)
		localPointsToManaged := hasLocal && (samePhysicalPath(localEffective, hookDir) ||
			(meta.ManagedHooksDir != "" && samePhysicalPath(localEffective, meta.ManagedHooksDir)))
		if hasLocal && !localPointsToManaged {
			origDir := localEffective
			if samePhysicalPath(origDir, hookDir) {
				origDir = ""
			}
			meta.HadLocalConfig = true
			meta.LocalHooksPath = localVal
			meta.OrigEffective = origDir
			if absHookDir, absErr := filepath.Abs(hookDir); absErr == nil {
				meta.ManagedHooksDir = absHookDir
			}
			if meta.LocalHooksPath != "" {
				if err := harness.WriteFileAtomic(origHooksPathFile, []byte(meta.LocalHooksPath), 0644); err != nil {
					return fmt.Errorf("保存原 core.hooksPath 失败: %w", err)
				}
			}
		} else if !meta.HadLocalConfig {
			nonLocalVal, nlErr := resolveNonLocalHooksPath(".", gitCommonDir, hookDir)
			if nlErr != nil {
				return nlErr
			}
			newOrigDir := resolveEffectiveHookDir(".", gitCommonDir, nonLocalVal)
			if samePhysicalPath(newOrigDir, hookDir) {
				newOrigDir = ""
			}
			meta.OrigEffective = newOrigDir
		}
	}

	// 兼容原有测试及旧路径备份文件
	if meta.HadLocalConfig && meta.LocalHooksPath != "" {
		if _, statErr := os.Stat(origHooksPathFile); os.IsNotExist(statErr) {
			if err := harness.WriteFileAtomic(origHooksPathFile, []byte(meta.LocalHooksPath), 0644); err != nil {
				return fmt.Errorf("保存原 core.hooksPath 失败: %w", err)
			}
		}
	}

	// 按当前可执行事件集合对账，包括同一上游目录内已删除的事件。
	if meta.OrigEffective != "" {
		meta.OrigEffective, err = filepath.Abs(meta.OrigEffective)
		if err != nil {
			return err
		}
	}
	meta.ProxiedHooks, err = reconcileProxies(meta.OrigEffective, hookDir, prevOrigEffective, meta.ProxiedHooks)
	if err != nil {
		return fmt.Errorf("更新第三方钩子代理失败: %w", err)
	}
	meta.AgateBin = currentAgateExecutable()
	preCommitContent := renderHookScript(preCommitScriptTemplate, meta.AgateBin, meta.OrigEffective)
	prePushContent := renderHookScript(prePushScriptTemplate, meta.AgateBin, meta.OrigEffective)
	meta.ScriptDigests = map[string]string{"pre-commit": hookDigest([]byte(preCommitContent)), "pre-push": hookDigest([]byte(prePushContent))}

	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 Hook 元数据失败: %w", err)
	}
	if err := harness.WriteFileAtomic(metaPath, metaBytes, 0644); err != nil {
		return fmt.Errorf("写入 Hook 元数据失败: %w", err)
	}

	// 3. 写入 pre-commit (若已存在非 agate 管理的钩子，先备份并在脚本中链式保留执行)
	preCommitPath := filepath.Join(hookDir, "pre-commit")
	if err := backupExistingHook(preCommitPath); err != nil {
		return err
	}

	if err := harness.WriteFileAtomic(preCommitPath, []byte(preCommitContent), 0755); err != nil {
		return fmt.Errorf("写入 pre-commit 脚本失败: %w", err)
	}

	// 4. 写入 pre-push
	prePushPath := filepath.Join(hookDir, "pre-push")
	if err := backupExistingHook(prePushPath); err != nil {
		return err
	}

	if err := harness.WriteFileAtomic(prePushPath, []byte(prePushContent), 0755); err != nil {
		return fmt.Errorf("写入 pre-push 脚本失败: %w", err)
	}

	// 5. 配置本地 core.hooksPath 为规范化绝对路径，确保主工作树、子目录及 linked worktree 解析到同一位置
	configHookPath := filepath.ToSlash(hookDir)
	if absDir, absErr := filepath.Abs(hookDir); absErr == nil {
		if realDir, realErr := filepath.EvalSymlinks(absDir); realErr == nil {
			configHookPath = filepath.ToSlash(realDir)
		} else {
			configHookPath = filepath.ToSlash(absDir)
		}
	}
	cmd := exec.Command("git", "config", "--local", "core.hooksPath", configHookPath)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("配置 git core.hooksPath 失败: %w", err)
	}

	effective, _, err := resolveGitConfigValue(".", false, "core.hooksPath")
	if err != nil {
		return err
	}
	if !samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, effective), hookDir) {
		return fmt.Errorf("本地门禁已写入，但 Git 生效的 core.hooksPath 与安装目录不一致")
	}
	return nil
}

// InstallPreCommitHook 向后兼容别名
func InstallPreCommitHook() error {
	return InstallHooks()
}

// restoreHookBackupsInDir 允许单测注入的钩子备份还原入口
var restoreHookBackupsFn = restoreHookBackups

// UninstallHooks 卸载私有 Hook 配置与物理脚本，绝不破坏用户其它自定义钩子或用户后来改写的 core.hooksPath
func UninstallHooks() error {
	gitCommonDir, err := GetGitCommonDir()
	if err != nil {
		return nil
	}

	hookDir := filepath.Join(gitCommonDir, "custom-hooks")
	metaPath := filepath.Join(hookDir, hooksMetaFileName)
	origHooksPathFile := filepath.Join(hookDir, legacyOrigHooksFileName)

	var meta hooksInstallMeta
	hasMeta := false
	if data, readErr := os.ReadFile(metaPath); readErr == nil {
		if jsonErr := json.Unmarshal(data, &meta); jsonErr == nil {
			hasMeta = true
		}
	}

	if err := checkManagedScripts(hookDir, meta); err != nil {
		return err
	}
	// 1. 仅当本地 core.hooksPath 仍归 Agate 所有时才需要还原备份与撤销配置，防止误删用户或第三方设置
	localVal, hasLocal, cfgErr := resolveGitConfigValue(".", true, "core.hooksPath")
	if cfgErr != nil {
		return cfgErr
	}
	ownedByAgate := false
	if hasLocal {
		currentEffective := resolveEffectiveHookDir(".", gitCommonDir, localVal)
		ownedByAgate = samePhysicalPath(currentEffective, hookDir) ||
			(meta.ManagedHooksDir != "" && samePhysicalPath(currentEffective, meta.ManagedHooksDir))
	}

	// 2. G03: 在还原前记录是否存在 Agate 托管脚本，先还原备份；若恢复失败则立即中止，绝不先行切换 core.hooksPath 留下半卸载状态
	hadManagedScript := hasAnyAgateScript(hookDir)
	if err := restoreHookBackupsFn(hookDir); err != nil {
		return err
	}

	// 3. 备份安全还原后，再恢复或撤销本地 core.hooksPath
	if ownedByAgate {
		if hasMeta {
			restorePath := ""
			if meta.HadLocalConfig && strings.TrimSpace(meta.LocalHooksPath) != "" {
				restorePath = strings.TrimSpace(meta.LocalHooksPath)
			} else if origContent, readLegacyErr := os.ReadFile(origHooksPathFile); readLegacyErr == nil {
				cand := strings.TrimSpace(string(origContent))
				if cand != "" && !samePhysicalPath(resolveEffectiveHookDir(".", gitCommonDir, cand), hookDir) {
					restorePath = cand
				}
			}
			if restorePath != "" {
				if out, runErr := exec.Command("git", "config", "--local", "core.hooksPath", restorePath).CombinedOutput(); runErr != nil {
					return fmt.Errorf("恢复原 core.hooksPath (%s) 失败: %s: %w", restorePath, strings.TrimSpace(string(out)), runErr)
				}
			} else {
				if out, runErr := exec.Command("git", "config", "--local", "--unset", "core.hooksPath").CombinedOutput(); runErr != nil {
					return fmt.Errorf("取消 core.hooksPath 配置失败: %s: %w", strings.TrimSpace(string(out)), runErr)
				}
			}
		} else if origContent, err := os.ReadFile(origHooksPathFile); err == nil {
			oldPath := strings.TrimSpace(string(origContent))
			if oldPath != "" {
				if out, runErr := exec.Command("git", "config", "--local", "core.hooksPath", oldPath).CombinedOutput(); runErr != nil {
					return fmt.Errorf("恢复原 core.hooksPath (%s) 失败: %s: %w", oldPath, strings.TrimSpace(string(out)), runErr)
				}
			} else {
				if out, runErr := exec.Command("git", "config", "--local", "--unset", "core.hooksPath").CombinedOutput(); runErr != nil {
					return fmt.Errorf("取消 core.hooksPath 配置失败: %s: %w", strings.TrimSpace(string(out)), runErr)
				}
			}
		} else {
			if hadManagedScript {
				if out, runErr := exec.Command("git", "config", "--local", "--unset", "core.hooksPath").CombinedOutput(); runErr != nil {
					return fmt.Errorf("取消 core.hooksPath 配置失败: %s: %w", strings.TrimSpace(string(out)), runErr)
				}
			}
		}
	}

	// 4. 精准清理 agate 托管钩子及代理脚本
	for _, name := range []string{"pre-commit", "pre-push"} {
		p := filepath.Join(hookDir, name)
		if content, err := os.ReadFile(p); err == nil {
			if isAgateManagedHook(string(content)) {
				_ = os.Remove(p)
			}
		}
	}
	if err := pruneProxies(hookDir, meta.OrigEffective, meta.ProxiedHooks, nil); err != nil {
		return err
	}
	_ = os.Remove(metaPath)
	_ = os.Remove(origHooksPathFile)

	// 3. 仅当目录为空时，才安全移除 custom-hooks 目录
	entries, err := os.ReadDir(hookDir)
	if err == nil && len(entries) == 0 {
		_ = os.Remove(hookDir)
	}

	return nil
}

func hasAnyAgateScript(hookDir string) bool {
	for _, name := range []string{"pre-commit", "pre-push"} {
		p := filepath.Join(hookDir, name)
		if content, err := os.ReadFile(p); err == nil && isAgateManagedHook(string(content)) {
			return true
		}
	}
	return false
}

// UninstallPreCommitHook 向后兼容别名
func UninstallPreCommitHook() error {
	return UninstallHooks()
}

// HookStatusInfo 描述本地 Git 门禁配置与物理钩子状态
type HookStatusInfo struct {
	PreCommitCurrent bool   `json:"pre_commit_current"`
	PrePushCurrent   bool   `json:"pre_push_current"`
	IsGitRepo        bool   `json:"is_git_repo"`
	HooksPath        string `json:"hooks_path"`
	PreCommitExists  bool   `json:"pre_commit_exists"`
	PreCommitAgate   bool   `json:"pre_commit_agate"`
	PrePushExists    bool   `json:"pre_push_exists"`
	PrePushAgate     bool   `json:"pre_push_agate"`
}

// GetHookStatus 查询并返回当前 Git 仓库的门禁挂载状态
func GetHookStatus(dir ...string) (HookStatusInfo, error) {
	var status HookStatusInfo

	workDir := "."
	if len(dir) > 0 && dir[0] != "" {
		workDir = dir[0]
	}

	cmd := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	cmd.Dir = workDir
	if err := cmd.Run(); err != nil {
		status.IsGitRepo = false
		return status, nil
	}
	status.IsGitRepo = true

	// 按 Git 配置优先级读取实际生效的 core.hooksPath
	hooksPathVal, _, cfgErr := resolveGitConfigValue(workDir, false, "core.hooksPath")
	if cfgErr != nil {
		return status, cfgErr
	}
	status.HooksPath = hooksPathVal

	gitCommonDir, err := GetGitCommonDir(workDir)
	if err != nil {
		return status, err
	}

	effectiveHookDir := resolveEffectiveHookDir(workDir, gitCommonDir, status.HooksPath)

	var meta hooksInstallMeta
	raw, metaErr := os.ReadFile(filepath.Join(effectiveHookDir, hooksMetaFileName))
	validMeta := metaErr == nil && json.Unmarshal(raw, &meta) == nil && samePhysicalPath(meta.ManagedHooksDir, effectiveHookDir)
	current := func(path, tpl string, content []byte) bool {
		info, err := os.Lstat(path)
		return validMeta && meta.ScriptDigests[filepath.Base(path)] == hookDigest(content) && err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode()&0111 != 0) &&
			string(content) == renderHookScript(tpl, meta.AgateBin, meta.OrigEffective)
	}

	// 检查 pre-commit
	preCommitPath := filepath.Join(effectiveHookDir, "pre-commit")
	if content, err := os.ReadFile(preCommitPath); err == nil {
		status.PreCommitExists = true
		status.PreCommitAgate = isAgateManagedHook(string(content))
		status.PreCommitCurrent = current(preCommitPath, preCommitScriptTemplate, content)
	}

	// 检查 pre-push
	prePushPath := filepath.Join(effectiveHookDir, "pre-push")
	if content, err := os.ReadFile(prePushPath); err == nil {
		status.PrePushExists = true
		status.PrePushAgate = isAgateManagedHook(string(content))
		status.PrePushCurrent = current(prePushPath, prePushScriptTemplate, content)
	}

	return status, nil
}

// StagedChange 表示 Git 暂存区 (Index) 中的单条变更记录
type StagedChange struct {
	Status  string // A, C, M, R, D, T 等 Git 状态首字母
	Path    string // 标准化正斜杠相对路径
	OldPath string // 重命名或复制时的源路径
}

// GetStagedChanges 使用 NUL 分隔精准读取 Git 暂存区全部变更状态与路径（含删除、类型变更、空白与 Unicode 路径）
func GetStagedChanges(dir ...string) ([]StagedChange, error) {
	workDir := "."
	if len(dir) > 0 && dir[0] != "" {
		workDir = dir[0]
	}

	cmd := exec.Command("git", "-c", "core.quotepath=false", "diff", "--cached", "--name-status", "-z")
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("读取 Git 暂存区失败: %w", err)
	}

	if len(out) == 0 {
		return nil, nil
	}

	tokens := bytes.Split(out, []byte{0})
	var changes []StagedChange
	for i := 0; i < len(tokens); {
		rawStatus := string(tokens[i])
		i++
		if rawStatus == "" {
			continue
		}
		statusCode := rawStatus[:1]
		if i >= len(tokens) {
			return nil, fmt.Errorf("解析 Git 暂存区输出失败: 缺少路径字段 (%q)", rawStatus)
		}
		firstPath := filepath.ToSlash(string(tokens[i]))
		i++

		if statusCode == "R" || statusCode == "C" {
			if i >= len(tokens) {
				return nil, fmt.Errorf("解析 Git 暂存区重命名输出失败: 缺少目标路径 (%q)", firstPath)
			}
			newPath := filepath.ToSlash(string(tokens[i]))
			i++
			changes = append(changes, StagedChange{
				Status:  statusCode,
				OldPath: firstPath,
				Path:    newPath,
			})
			continue
		}

		changes = append(changes, StagedChange{
			Status: statusCode,
			Path:   firstPath,
		})
	}
	return changes, nil
}

// GetStagedFiles 返回当前 Git 暂存区 (Index) 中非删除变动的文件列表
func GetStagedFiles(dir ...string) ([]string, error) {
	changes, err := GetStagedChanges(dir...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, ch := range changes {
		if ch.Status == "D" || ch.Path == "" {
			continue
		}
		files = append(files, ch.Path)
	}
	return files, nil
}
