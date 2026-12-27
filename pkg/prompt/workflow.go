package prompt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"agate/pkg/harness"
)

const RuleVersion = "intent-diagnosis-1"

// DiagnosisStatus 是进入修复方案前必须单独记录的状态。
type DiagnosisStatus string

const (
	DiagnosisUndiagnosed   DiagnosisStatus = "undiagnosed"
	DiagnosisHypothesis    DiagnosisStatus = "hypothesis"
	DiagnosisConfirmed     DiagnosisStatus = "confirmed"
	DiagnosisNotApplicable DiagnosisStatus = "not_applicable"
)

// RequestState 保存一次请求的编译、交付和诊断结果。回执不是用户授权。
type RequestState struct {
	RequestID        string          `json:"request_id"`
	InstructionHash  string          `json:"instruction_hash"`
	WorkspaceID      string          `json:"workspace_id"`
	RuleVersion      string          `json:"rule_version"`
	CompileStatus    string          `json:"compile_status"`
	ContextPath      string          `json:"context_path,omitempty"`
	DeliveryMode     string          `json:"delivery_mode"`
	DeliveryEvidence string          `json:"delivery_evidence,omitempty"`
	Diagnosis        DiagnosisStatus `json:"diagnosis"`
	DiagnosisSummary string          `json:"diagnosis_summary,omitempty"`
	PendingPlan      *pendingPlan    `json:"pending_plan,omitempty"`
	PlanConfirmed    bool            `json:"plan_confirmed"`
	ConfirmedFiles   []string        `json:"confirmed_files,omitempty"`
	ApprovedPlanID   string          `json:"approved_plan_id,omitempty"`
	ApprovedPlanHash string          `json:"approved_plan_hash,omitempty"`
	ApprovedAt       *time.Time      `json:"approved_at,omitempty"`
	Failure          string          `json:"failure,omitempty"`
}

type pendingPlan struct {
	ResponseHash string          `json:"response_hash"`
	Diagnosis    DiagnosisStatus `json:"diagnosis"`
	Summary      string          `json:"diagnosis_summary,omitempty"`
	Files        []string        `json:"files"`
}

// RecordID 把会话和请求标识规范化成文件名，避免把原始标识拼进路径。
func RecordID(sessionKey, requestKey, workspace string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sessionKey) + "\n" + strings.TrimSpace(requestKey) + "\n" + strings.TrimSpace(workspace)))
	return hex.EncodeToString(sum[:])
}

func hashText(value string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return hex.EncodeToString(sum[:])
}

// RepairPlanAllowed 判断当前记录能否进入已确认根因的修复方案。
func RepairPlanAllowed(state RequestState) error {
	switch state.Diagnosis {
	case DiagnosisConfirmed, DiagnosisNotApplicable:
		return nil
	case DiagnosisHypothesis:
		return fmt.Errorf("诊断状态为待验证假设，只能继续排查，不能进入已确认根因的修复方案")
	default:
		return fmt.Errorf("诊断状态为未诊断，不能仅凭解码标题、explicit 或 Plan 进入修复方案")
	}
}

// ReuseAllowed 拒绝把另一条指令或另一个工作区的成功状态借过来。
func ReuseAllowed(saved RequestState, instruction, workspace string) error {
	if saved.InstructionHash != hashText(instruction) || saved.WorkspaceID != hashText(workspace) {
		return fmt.Errorf("目标或指令已变化，不能复用旧的编译、诊断或授权状态")
	}
	return nil
}

// SaveRequestState 幂等写入私有运行时记录。相同内容重复保存不改变结果。
func SaveRequestState(dir string, state RequestState) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建请求记录目录失败: %w", err)
	}
	if state.RequestID == "" || strings.Contains(state.RequestID, ".") || strings.Contains(state.RequestID, "/") || strings.Contains(state.RequestID, "\\") {
		return fmt.Errorf("请求标识不能作为路径")
	}
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, state.RequestID+".json")
	return harness.WriteFileAtomic(target, body, 0o600)
}

// LoadRequestState 读取一条请求记录。
func LoadRequestState(dir, requestID string) (RequestState, error) {
	var state RequestState
	if !filepath.IsLocal(requestID) || strings.ContainsAny(requestID, "./\\:") {
		return state, fmt.Errorf("请求标识不能作为路径")
	}
	body, err := os.ReadFile(filepath.Join(dir, requestID+".json"))
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return state, err
	}
	return state, nil
}

// SaveContextArtifact 将编译后的执行信封落盘为独立私有上下文文件，供宿主模型读取。
func SaveContextArtifact(dir, requestID, compiledPrompt string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建上下文产物目录失败: %w", err)
	}
	if requestID == "" || strings.Contains(requestID, ".") || strings.Contains(requestID, "/") || strings.Contains(requestID, "\\") {
		return "", fmt.Errorf("请求标识不能作为路径")
	}
	target := filepath.Join(dir, requestID+".context.md")
	if err := harness.WriteFileAtomic(target, []byte(compiledPrompt), 0o600); err != nil {
		return "", err
	}
	return target, nil
}

// SaveSessionActiveRequest 记录某会话最近一次提交生成的请求 ID，供无 generation_id 的后续事件关联。
func SaveSessionActiveRequest(dir, sessionKey, workspace, requestID string) error {
	if strings.TrimSpace(sessionKey) == "" || strings.TrimSpace(requestID) == "" {
		return nil
	}
	sessionsDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		return err
	}
	key := hashText(strings.TrimSpace(sessionKey) + "\n" + strings.TrimSpace(workspace))
	target := filepath.Join(sessionsDir, key+".active")
	return harness.WriteFileAtomic(target, []byte(requestID), 0o600)
}

// LoadSessionActiveRequest 读取某会话最近一次激活的请求 ID。
func LoadSessionActiveRequest(dir, sessionKey, workspace string) (string, error) {
	if strings.TrimSpace(sessionKey) == "" {
		return "", fmt.Errorf("缺少会话标识")
	}
	key := hashText(strings.TrimSpace(sessionKey) + "\n" + strings.TrimSpace(workspace))
	data, err := os.ReadFile(filepath.Join(dir, "sessions", key+".active"))
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if id == "" {
		return "", fmt.Errorf("会话活跃请求记录为空")
	}
	return id, nil
}

// 仅解析正文，代码围栏里的示例、引用和方案之后的确认提示都不是证据。
func diagnosisProse(text string) string {
	var prose strings.Builder
	var fence string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			continue
		}
		if strings.HasPrefix(line, ">") {
			continue
		}
		prose.WriteString(line)
		prose.WriteByte('\n')
	}
	return prose.String()
}

var executionPrompt = regexp.MustCompile(`^(?:👉\s*)?(?:请确认方案[：:]\s*)?(?:(?:确认无误|如无异议|如确认|确认后|若同意)[，, ]*)?(?:请)?(?:回复|输入|发送|确认)?\s*[‘“'「"]?执行[’”'」"]?(?:[。！!\s]|[；;，,].*)?$`)

func hasExecutionPrompt(text string) bool {
	text = strings.TrimSpace(diagnosisProse(text))
	line, _, _ := strings.Cut(text, "\n")
	line = strings.NewReplacer("*", "", "`", "").Replace(line)
	return executionPrompt.MatchString(line) && !containsAny(text, "不要执行", "请勿执行", "禁止执行", "暂不执行", "无需执行", "不要回复", "请勿回复")
}

var diagnosisField = regexp.MustCompile(`^(现象[与和及]预期|现象|问题位置[与和及]证据|位置[与和及]证据|因果解释|原因|根因|不确定项|方案依据|依据)\s*[：:]\s*(.*)$`)
var evidenceLocator = regexp.MustCompile(`[\p{L}\d_-]+\.[[:alnum:]]+|[[:alnum:]_-]+/[[:alnum:]_-]+|第\s*\d+\s*行|[[:alnum:]_]+\(\)|(?:日志|堆栈|报错|测试|错误码)\s*[：:]?\s*\S{2,}`)

func diagnosisFields(text string) [5]string {
	var fields [5]string
	seen := map[string]bool{}
	for _, line := range strings.FieldsFunc(diagnosisProse(text), func(r rune) bool { return r == '\n' || r == '。' || r == '；' || r == ';' }) {
		line = strings.TrimLeft(strings.TrimSpace(line), "#* -0123456789.、)")
		if strings.HasPrefix(line, "[Plan]") || strings.HasPrefix(line, "修复方案") || strings.HasPrefix(line, "请确认方案") {
			break
		}
		match := diagnosisField.FindStringSubmatch(strings.ReplaceAll(line, "**", ""))
		if match == nil {
			continue
		}
		value := strings.TrimSpace(match[2])
		if seen[value] || strings.IndexFunc(value, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 ||
			containsAny(value, "请回复", "回复执行", "待填写", "TODO") {
			continue
		}
		var idx int
		switch match[1] {
		case "原因", "根因", "因果解释":
			if containsAny(value, "可能", "猜测", "假设", "疑似", "待验证", "尚未确认", "未确定", "未知", "推测") {
				continue
			}
			idx = 2
		case "不确定项":
			idx = 3
		case "方案依据", "依据":
			if value == "待验证" || value == "验证" || value == "先排查" {
				continue
			}
			idx = 4
		default:
			if strings.Contains(match[1], "位置") {
				if !evidenceLocator.MatchString(value) {
					continue
				}
				idx = 1
			}
		}
		if idx != 3 && (value == "无" || value == "待定" || value == "待验证" || value == "暂无") {
			continue
		}
		fields[idx] = value
		seen[value] = true
	}
	return fields
}

// ValidateDiagnosisOutput 按五个独立字段检查结构，不对根因真实性作语义判断。
func ValidateDiagnosisOutput(output string, status DiagnosisStatus) error {
	if status == DiagnosisNotApplicable {
		return nil
	}
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return fmt.Errorf("缺少诊断说明内容：必须提供现象与预期、位置与证据、因果解释、不确定项及方案依据")
	}

	hasPlanMarker := containsAny(trimmed, "[Plan]", "修复方案", "拟修改", "拟改动")

	if status == DiagnosisHypothesis {
		if hasPlanMarker && !containsAny(trimmed, "排查计划") {
			return fmt.Errorf("诊断状态为待验证假设，仅可交付排查计划，不能输出已确认根因的修复方案")
		}
		return fmt.Errorf("诊断状态为待验证假设，只能继续排查，不能进入已确认根因的修复方案")
	}

	var missing []string
	fields := diagnosisFields(trimmed)
	for i, label := range []string{"现象与预期", "问题位置与证据", "因果解释", "不确定项", "方案依据"} {
		if fields[i] == "" {
			missing = append(missing, label)
		}
	}
	if len(missing) > 0 {
		if hasPlanMarker {
			return fmt.Errorf("检测到修复方案但缺少诊断说明（缺失：%s），严禁仅凭解码标题、explicit 或 Plan 跳过诊断", strings.Join(missing, "、"))
		}
		return fmt.Errorf("诊断说明不完整，缺失：%s", strings.Join(missing, "、"))
	}
	return nil
}

// UpdateDiagnosisState 校验并更新请求记录的诊断状态，防止未提供诊断证据即放行写入。
func UpdateDiagnosisState(dir, requestID string, status DiagnosisStatus, summary string) (RequestState, error) {
	state, err := LoadRequestState(dir, requestID)
	if err != nil {
		return state, err
	}
	switch status {
	case DiagnosisUndiagnosed, DiagnosisHypothesis, DiagnosisConfirmed, DiagnosisNotApplicable:
	default:
		return state, fmt.Errorf("非法的诊断状态 %q", status)
	}
	if status == DiagnosisConfirmed {
		if err := ValidateDiagnosisOutput(summary, status); err != nil {
			return state, err
		}
	}
	state.Diagnosis = status
	if strings.TrimSpace(summary) != "" {
		state.DiagnosisSummary = strings.TrimSpace(summary)
	}
	if err := SaveRequestState(dir, state); err != nil {
		return state, err
	}
	return state, nil
}

func containsAny(text string, keywords ...string) bool {
	lower := strings.ToLower(text)
	for _, kw := range keywords {
		if strings.Contains(lower, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

// UpdatePlanConfirmation 记录用户对具体方案的授权，绑定确认的目标文件清单。
func UpdatePlanConfirmation(dir, requestID string, files []string) (RequestState, error) {
	state, err := LoadRequestState(dir, requestID)
	if err != nil {
		return state, err
	}
	state.PlanConfirmed = true
	var cleaned []string
	for _, f := range files {
		clean := filepath.ToSlash(strings.TrimSpace(f))
		if clean != "" {
			cleaned = append(cleaned, clean)
		}
	}
	state.ConfirmedFiles = cleaned
	return state, SaveRequestState(dir, state)
}
