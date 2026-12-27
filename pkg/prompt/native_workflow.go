package prompt

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agate/pkg/git"
	"agate/pkg/harness"
)

// NativePlanFormatGuide 返回共享的原生 Hook 候选方案登记格式说明，确保编译器信封与解析器完全一致。
func NativePlanFormatGuide() string {
	return `### 原生 Hook 候选方案登记格式（仅可执行修改阶段输出）
- 当请求为**只读探查/提问 (A 级)**，或故障排查尚处于 **待验证假设 (` + "`hypothesis`" + `)** 时，严禁输出 ` + "`agate-plan`" + ` 围栏，仅交付探查结果或排查计划。
- 当故障已完成 5 要素诊断 (` + "`confirmed`" + `) 或属于明确新功能/常规改动 (` + "`not_applicable`" + `) 准备进入确认时，**必须在正文方案末尾附带唯一一个 ` + "`agate-plan`" + ` JSON 围栏**，否则回复「执行」后仍无法解锁结构化编辑：
` + "```agate-plan" + `
{
  "diagnosis": "confirmed",
  "files": ["相对仓库根路径/目标文件.go"]
}
` + "```" + `
- 字段约定：` + "`diagnosis`" + ` 仅允许 ` + "`\"confirmed\"`" + ` 或 ` + "`\"not_applicable\"`" + `；` + "`files`" + ` 必须是非空的仓库内相对路径数组。
- confirmed 需在方案前的正文逐项填写「现象与预期：」「问题位置与证据：」「因果解释：」「不确定项：」「方案依据：」，每项一行，证据应包含真实文件名、行号或可核对的日志。
- 围栏后另起一行写「请回复‘执行’」。`
}

// ParseNativePlan 解析模型回复中的 ```agate-plan 标准声明块。
func ParseNativePlan(response, workspace string) *NativePlanCandidate {
	const opening = "\n```agate-plan\n"
	text := "\n" + strings.ReplaceAll(response, "\r\n", "\n")
	if strings.Count(text, opening) != 1 {
		return nil
	}
	summary, block, _ := strings.Cut(text, opening)
	body, rest, closed := strings.Cut(block+"\n", "\n```\n")
	if !closed || !hasExecutionPrompt(rest) {
		return nil
	}
	var raw struct {
		Diagnosis DiagnosisStatus `json:"diagnosis"`
		Files     []string        `json:"files"`
	}
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(body)) || decoder.Decode(&raw) != nil || len(raw.Files) == 0 ||
		(raw.Diagnosis != DiagnosisConfirmed && raw.Diagnosis != DiagnosisNotApplicable) {
		return nil
	}
	if raw.Diagnosis == DiagnosisConfirmed {
		if err := ValidateDiagnosisOutput(summary, raw.Diagnosis); err != nil {
			return nil
		}
	}
	cleanedFiles := make([]string, 0, len(raw.Files))
	for _, file := range raw.Files {
		clean := filepath.Clean(filepath.FromSlash(file))
		if strings.TrimSpace(file) != file || clean == "." || !filepath.IsLocal(clean) || !IsTargetInConfirmedScope(clean, []string{clean}, workspace) {
			return nil
		}
		cleanedFiles = append(cleanedFiles, filepath.ToSlash(clean))
	}
	return &NativePlanCandidate{
		PlanSummary: strings.TrimSpace(summary),
		Diagnosis:   raw.Diagnosis,
		Files:       cleanedFiles,
		CreatedAt:   time.Now().UTC(),
	}
}

// IsTargetInConfirmedScope 判断 target 是否完全在 confirmedFiles 授权范围之内。
func IsTargetInConfirmedScope(target string, confirmedFiles []string, workspace string) bool {
	if strings.TrimSpace(target) == "" || strings.TrimSpace(workspace) == "" || len(confirmedFiles) == 0 {
		return false
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	normTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, normTarget)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || harness.CheckProjectPath(root, normTarget) != nil {
		return false
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if current == normTarget && !info.Mode().IsRegular() {
			return false
		}
	}
	for _, cf := range confirmedFiles {
		if strings.TrimSpace(cf) == "" {
			continue
		}
		if !filepath.IsAbs(cf) {
			cf = filepath.Join(root, cf)
		}
		confirmed, err := filepath.Abs(cf)
		if err == nil && (normTarget == confirmed || (runtime.GOOS == "windows" && strings.EqualFold(normTarget, confirmed))) {
			return true
		}
	}
	return false
}

// isContextReadHit 判定目标事件是否读到了当前轮生成的上下文文件。
func isContextReadHit(targets []string, expectedContextPath string) bool {
	if len(targets) == 0 || strings.TrimSpace(expectedContextPath) == "" {
		return false
	}
	expectedNorm, err := filepath.Abs(filepath.Clean(expectedContextPath))
	if err != nil {
		return false
	}
	for _, raw := range targets {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		norm, err := filepath.Abs(filepath.Clean(raw))
		if err != nil {
			continue
		}
		if norm == expectedNorm || (runtime.GOOS == "windows" && strings.EqualFold(norm, expectedNorm)) {
			return true
		}
	}
	return false
}

func sameWorkspacePath(a, b string) bool {
	absA, errA := filepath.Abs(filepath.Clean(a))
	absB, errB := filepath.Abs(filepath.Clean(b))
	if errA != nil || errB != nil {
		return false
	}
	if absA == absB {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(absA, absB)
}

func claimedRootsConflict(workspace string, claimed []string) bool {
	if len(claimed) == 0 {
		return false
	}
	for _, root := range claimed {
		if strings.TrimSpace(root) == "" {
			continue
		}
		physical, err := git.ResolvePhysicalDir(root)
		if err != nil || !sameWorkspacePath(workspace, physical) {
			return true
		}
	}
	return false
}

func clearNativeApproval(snap *NativeSnapshot) {
	snap.PlanConfirmed = false
	snap.ConfirmedFiles = nil
	snap.ConfirmedTurnID = ""
	snap.ConfirmEventID = ""
	snap.ApprovalDigest = ""
	snap.ApprovedAt = nil
	snap.Consumed = false
}

func clearNativePlan(snap *NativeSnapshot) {
	snap.PlanCandidate = nil
	snap.Diagnosis = DiagnosisUndiagnosed
	snap.DiagnosisSummary = ""
}

func requireControlledSession(event NativeEvent, opts NativeEventOptions, snap NativeSnapshot, workspace string) (NativeDecision, bool) {
	if strings.TrimSpace(event.SessionID) == "" {
		return NativeDecision{Block: true, Reason: "缺少会话标识，拒绝工具调用"}, true
	}
	if claimedRootsConflict(workspace, event.ClaimedRoots) {
		return NativeDecision{Block: true, Reason: "声明工作区与当前根目录冲突，拒绝受控写入"}, true
	}
	if snap.Host != "" && opts.Host != "" && !strings.EqualFold(snap.Host, opts.Host) {
		return NativeDecision{Block: true, Reason: "宿主标识与会话快照不一致，拒绝受控写入"}, true
	}
	if snap.WorkspaceRoot != "" && !sameWorkspacePath(snap.WorkspaceRoot, workspace) {
		return NativeDecision{Block: true, Reason: "工作区根目录冲突，拒绝受控写入"}, true
	}
	return NativeDecision{}, false
}

// ApplyNativeWorkflow 实现多宿主通用的原生生命周期流转与写入判定。
func ApplyNativeWorkflow(opts NativeEventOptions, event NativeEvent) (NativeDecision, error) {
	workspace, workDir, err := nativeDirectories(opts.WorkDir, opts.RootDir, opts.RecordDir)
	if err != nil {
		return NativeDecision{Block: true, Reason: "无法确定工作区路径"}, err
	}
	if event.ClaimedCWD != "" {
		cwd, err := git.ResolvePhysicalDir(event.ClaimedCWD)
		if err != nil || !sameWorkspacePath(cwd, workDir) {
			return NativeDecision{Block: true, Reason: "宿主声明的调用目录与当前工作目录不符"}, fmt.Errorf("工作目录冲突")
		}
	}
	if len(event.Targets) > 0 {
		event.Targets = append([]string(nil), event.Targets...)
		for i, target := range event.Targets {
			event.Targets[i] = nativeTarget(workDir, target)
		}
	}
	storeDir, err := ResolveNativeStoreDir(workspace, opts.Host, workspace, opts.RecordDir)
	if err != nil {
		return NativeDecision{Block: true, Reason: "无法解析会话存储目录"}, err
	}
	store := NewNativeStore(storeDir)

	sessionID := strings.TrimSpace(event.SessionID)
	if sessionID == "" {
		// 工具调用必须带会话标识。放行与否不靠工具名猜测。
		if event.Kind == NativeEventBeforeTool {
			return NativeDecision{Block: true, Reason: "缺少会话标识，拒绝工具调用"}, fmt.Errorf("缺少会话标识")
		}
		if event.Kind == NativeEventSubmit || event.Kind == NativeEventReadCompleted || event.Kind == NativeEventResponseCompleted {
			return NativeDecision{Block: true, Reason: "缺少会话标识"}, fmt.Errorf("缺少会话标识")
		}
		return NativeDecision{Block: false}, nil
	}

	var decision NativeDecision
	var actionErr error

	lockErr := store.WithLock(sessionID, func() error {
		snap, err := store.LoadSnapshot(sessionID, opts.Host, workspace)
		if err != nil {
			decision = NativeDecision{Block: true, Reason: err.Error()}
			actionErr = err
			return nil
		}
		if snap.Host == "" {
			snap.Host = opts.Host
		}
		if snap.WorkspaceRoot == "" {
			snap.WorkspaceRoot = workspace
		}
		if snap.SessionID == "" {
			snap.SessionID = sessionID
		}

		legacyApproval := snap.PlanConfirmed && strings.TrimSpace(snap.ApprovalDigest) == ""
		const legacyReason = "旧版会话缺少可验证的授权摘要，请重新提交任务、读取新上下文并登记方案，再单独回复‘执行’"
		switch event.Kind {
		case NativeEventSubmit:
			if claimedRootsConflict(workspace, event.ClaimedRoots) {
				decision = NativeDecision{Block: true, Reason: "声明工作区与当前根目录冲突"}
				actionErr = fmt.Errorf("工作区冲突")
				return nil
			}

			instruction := strings.TrimSpace(event.Text)
			confirmTurn := firstText(event.TurnID, event.EventID)
			isConfirm := event.TrustedUser && instruction == "执行"

			if legacyApproval {
				snap.rememberLegacyApproval()
				if isConfirm {
					// 被拒绝的确认也可能迟到重投，必须记住标识且不授予权限。
					snap.rememberConfirmation(event, "")
					decision = NativeDecision{Block: true, Reason: legacyReason}
					if err := store.SaveSnapshot(snap); err != nil {
						actionErr = fmt.Errorf("记录旧版会话的拒绝事件失败: %w", err)
						decision.Reason = actionErr.Error()
					}
					return nil
				}
			}
			if isConfirm {
				if replay, seen := snap.confirmationReplay(event); seen {
					decision = replay
					return nil
				}
				if confirmTurn == "" && (opts.Host == "claude" || event.TranscriptID != "") &&
					(event.TranscriptID == "" || event.TranscriptID != snap.TranscriptID || event.UserStep <= snap.MaxObservedStep) {
					decision = NativeDecision{Block: true, Reason: "无法关联新的用户确认记录，保留当前候选方案"}
					return nil
				}
				if confirmTurn == snap.ActiveTurnID && confirmTurn != "" || event.HasStepBound && event.StepIndex < snap.MaxObservedStep {
					decision = NativeDecision{Block: true, Reason: "确认事件早于候选方案或复用了请求轮次"}
					return nil
				}
				snap.rememberConfirmation(event, "")
			}

			canConsume := isConfirm && snap.currentCandidate()
			nextTurnID := firstText(event.TurnID, event.EventID, fmt.Sprintf("%d", time.Now().UnixNano()))

			var confirmedPreview []string
			if canConsume {
				confirmedPreview = append([]string(nil), snap.PlanCandidate.Files...)
			}

			compiled, compErr := CompilePrompt(CompileOptions{
				RootDir:        workspace,
				Instruction:    instruction,
				HookMode:       true,
				ConfirmedFiles: confirmedPreview,
			})
			if compErr != nil || compiled == nil || strings.TrimSpace(compiled.CompiledPrompt) == "" {
				if compErr == nil {
					compErr = fmt.Errorf("编译产物为空")
				}
				clearNativeApproval(&snap)
				clearNativePlan(&snap)
				snap.PrevUserInput = snap.ActiveUserInput
				snap.TurnSeq++
				snap.ActiveTurnID = nextTurnID
				snap.ActiveTurnExplicit = false
				snap.ActiveUserInput = instruction
				if event.HasStepBound && event.StepIndex > snap.MaxObservedStep {
					snap.MaxObservedStep = event.StepIndex
				}
				if snap.MaxObservedStep > snap.MinResponseStep {
					snap.MinResponseStep = snap.MaxObservedStep
				}
				snap.ObservedRead = false
				snap.ObservedReadPath = ""
				snap.ContextPath = ""
				snap.DeliveryMode = "failed"
				_ = store.SaveSnapshot(snap)
				decision = NativeDecision{Block: true, Reason: "上下文编译失败: " + compErr.Error()}
				actionErr = compErr
				return nil
			}

			requestRecordKey := RecordID(sessionID, nextTurnID, workspace)
			contextPath, artErr := SaveContextArtifact(storeDir, requestRecordKey, compiled.CompiledPrompt)
			if artErr != nil {
				clearNativeApproval(&snap)
				clearNativePlan(&snap)
				snap.PrevUserInput = snap.ActiveUserInput
				snap.TurnSeq++
				snap.ActiveTurnID = nextTurnID
				snap.ActiveTurnExplicit = false
				snap.ActiveUserInput = instruction
				if event.HasStepBound && event.StepIndex > snap.MaxObservedStep {
					snap.MaxObservedStep = event.StepIndex
				}
				if snap.MaxObservedStep > snap.MinResponseStep {
					snap.MinResponseStep = snap.MaxObservedStep
				}
				snap.ObservedRead = false
				snap.ObservedReadPath = ""
				snap.ContextPath = ""
				snap.DeliveryMode = "failed"
				_ = store.SaveSnapshot(snap)
				decision = NativeDecision{Block: true, Reason: "上下文产物保存失败: " + artErr.Error()}
				actionErr = artErr
				return nil
			}

			// 编译与产物落盘均成功后，再原子提交批准状态与本轮上下文绑定
			if canConsume {
				now := time.Now().UTC()
				snap.PlanConfirmed = true
				snap.ConfirmedFiles = append([]string(nil), snap.PlanCandidate.Files...)
				snap.ConfirmEventID = event.EventID
				snap.ConfirmedTurnID = firstText(confirmTurn, nextTurnID)
				snap.ApprovalDigest = snap.planDigest()
				snap.rememberConfirmation(event, snap.ApprovalDigest)
				snap.ApprovedAt = &now
				snap.Consumed = true
				if snap.Diagnosis == "" || snap.Diagnosis == DiagnosisUndiagnosed {
					snap.Diagnosis = snap.PlanCandidate.Diagnosis
				}
				if strings.TrimSpace(snap.DiagnosisSummary) == "" {
					snap.DiagnosisSummary = snap.PlanCandidate.PlanSummary
				}
			} else {
				clearNativeApproval(&snap)
				clearNativePlan(&snap)
			}
			snap.PrevUserInput = snap.ActiveUserInput
			snap.TurnSeq++
			snap.ActiveTurnID = nextTurnID
			snap.ActiveTurnExplicit = strings.TrimSpace(event.TurnID) != ""
			snap.ResponseFromTranscript = false
			snap.TranscriptID = event.TranscriptID
			snap.UserStep = event.UserStep
			snap.ActiveUserInput = instruction
			if event.HasStepBound && event.StepIndex > snap.MaxObservedStep {
				snap.MaxObservedStep = event.StepIndex
			}
			if snap.MaxObservedStep > snap.MinResponseStep {
				snap.MinResponseStep = snap.MaxObservedStep
			}
			snap.ObservedRead = false
			snap.ObservedReadPath = ""
			snap.WorkspaceRoot = workspace
			snap.Host = opts.Host
			snap.ContextPath = contextPath
			snap.DeliveryMode = "pending_read"
			if saveErr := store.SaveSnapshot(snap); saveErr != nil {
				clearNativeApproval(&snap)
				snap.ContextPath = ""
				snap.DeliveryMode = "failed"
				decision = NativeDecision{Block: true, Reason: "保存会话快照失败: " + saveErr.Error()}
				actionErr = saveErr
				return nil
			}

			decision = NativeDecision{
				Block:             false,
				AdditionalContext: contextPath,
			}
			return nil

		case NativeEventReadCompleted:
			if dec, blocked := requireControlledSession(event, opts, snap, workspace); blocked {
				decision = dec
				return nil
			}
			if snap.DeliveryMode == "failed" || strings.TrimSpace(snap.ContextPath) == "" {
				decision = NativeDecision{Block: false}
				return nil
			}
			// 成功的普通读取在待交付时返回本轮路径；只有精确命中本轮上下文文件才登记回执。
			turnOK := event.TurnID == "" || snap.ActiveTurnID == "" || event.TurnID == snap.ActiveTurnID
			if event.Success && turnOK && isContextReadHit(event.Targets, snap.ContextPath) {
				snap.ObservedRead = true
				snap.ObservedReadPath = snap.ContextPath
				snap.DeliveryMode = "observed_read"
				decision = NativeDecision{Block: false, AdditionalContext: snap.ContextPath}
				if saveErr := store.SaveSnapshot(snap); saveErr != nil {
					actionErr = saveErr
					decision.Reason = "保存会话快照失败: " + saveErr.Error()
					return nil
				}
				return nil
			}
			if event.Success && turnOK && snap.DeliveryMode == "pending_read" && strings.TrimSpace(snap.ContextPath) != "" &&
				(event.Action == NativeActionRead || event.Action == "") {
				decision = NativeDecision{Block: false, AdditionalContext: snap.ContextPath}
				return nil
			}
			decision = NativeDecision{Block: false}
			return nil

		case NativeEventResponseCompleted:
			if dec, blocked := requireControlledSession(event, opts, snap, workspace); blocked {
				decision = dec
				return nil
			}
			if event.ParseError != "" || strings.TrimSpace(event.Text) == "" || !snap.ObservedRead || snap.PlanConfirmed || snap.Consumed {
				decision.Reason = event.ParseError
				return nil
			}
			if event.HasStepBound {
				// Antigravity 同一步显式正文优先于记录回读，其余重复事件一律忽略。
				upgrade := opts.Host == "antigravity" && snap.ResponseFromTranscript && !event.FromTranscript
				if event.StepIndex <= snap.MinResponseStep || event.StepIndex < snap.MaxObservedStep ||
					(event.StepIndex == snap.MaxObservedStep && !upgrade) {
					return nil
				}
			}
			if opts.Host == "claude" && (event.TurnID == "" || event.FromTranscript) {
				if !event.FromTranscript || !event.HasStepBound || event.UserStep <= 0 || event.UserStep >= event.StepIndex ||
					event.UserInput != snap.ActiveUserInput || event.TranscriptID == "" || snap.TranscriptID != event.TranscriptID ||
					(snap.UserStep > 0 && event.UserStep != snap.UserStep) || (snap.UserStep == 0 && event.UserStep <= snap.MinResponseStep) {
					decision.Reason = "无法证明 Claude 对话记录属于当前请求，忽略候选方案"
					return nil
				}
			}
			// 迟到的旧轮或无归属轮次回复不得登记方案
			if snap.ActiveTurnID != "" {
				if event.TurnID != "" && event.TurnID != snap.ActiveTurnID {
					decision = NativeDecision{Block: false}
					return nil
				}
				if event.TurnID == "" {
					if snap.ActiveTurnExplicit || snap.PlanConfirmed || snap.Consumed {
						decision = NativeDecision{Block: false}
						return nil
					}
					hostLower := strings.ToLower(strings.TrimSpace(opts.Host))
					if hostLower != "antigravity" && hostLower != "claude" {
						decision = NativeDecision{Block: false}
						return nil
					}
					evUser := strings.TrimSpace(event.UserInput)
					actUser := strings.TrimSpace(snap.ActiveUserInput)
					prevUser := strings.TrimSpace(snap.PrevUserInput)
					if evUser != "" && actUser != "" && evUser != actUser {
						decision = NativeDecision{Block: false}
						return nil
					}
					if event.HasStepBound && snap.MinResponseStep > 0 && event.StepIndex <= snap.MinResponseStep {
						decision = NativeDecision{Block: false}
						return nil
					}
					if snap.TurnSeq >= 2 && !event.HasStepBound {
						hasDistinctUser := evUser != "" && actUser != "" && evUser == actUser && (prevUser == "" || actUser != prevUser)
						if !hasDistinctUser {
							decision = NativeDecision{Block: false}
							return nil
						}
					}
				}
			}
			if event.HasStepBound {
				snap.MaxObservedStep = event.StepIndex
				snap.ResponseFromTranscript = event.FromTranscript
			}
			if candidate := ParseNativePlan(event.Text, workspace); candidate != nil {
				candidate.TurnID = snap.ActiveTurnID
				candidate.RequestID = RecordID(sessionID, snap.ActiveTurnID, workspace)
				candidate.TurnSeq = snap.TurnSeq
				snap.PlanCandidate = candidate
				snap.Diagnosis = candidate.Diagnosis
				snap.DiagnosisSummary = candidate.PlanSummary
			} else if containsAny(event.Text, "撤回方案", "撤销方案", "取消方案", "撤回原方案", "撤销原方案", "```agate-plan") {
				clearNativePlan(&snap)
			} else if !event.HasStepBound {
				return nil
			}
			actionErr = store.SaveSnapshot(snap)
			decision = NativeDecision{Block: false}
			return nil

		case NativeEventBeforeTool:
			if dec, blocked := requireControlledSession(event, opts, snap, workspace); blocked {
				decision = dec
				actionErr = fmt.Errorf("%s", dec.Reason)
				return nil
			}

			// 只门禁结构化文件编辑。其余工具由宿主 Agent 按规约判断，这里不看命令文本、不看诊断。
			if event.Action != NativeActionEdit {
				decision = NativeDecision{Block: false}
				return nil
			}
			if strings.TrimSpace(event.ParseError) != "" {
				decision = NativeDecision{Block: true, Reason: event.ParseError}
				return nil
			}

			if legacyApproval {
				decision = NativeDecision{Block: true, Reason: legacyReason}
				return nil
			}
			if !snap.ObservedRead {
				decision = NativeDecision{Block: true, Reason: "上下文尚未交付，不能执行写入"}
				return nil
			}

			switch snap.Diagnosis {
			case DiagnosisConfirmed, DiagnosisNotApplicable:
			case DiagnosisHypothesis:
				decision = NativeDecision{Block: true, Reason: "诊断状态为待验证假设，只能继续排查，不能进入已确认根因的修复方案"}
				return nil
			default:
				decision = NativeDecision{Block: true, Reason: "诊断状态为未诊断，不能仅凭解码标题、explicit 或 Plan 进入修复方案"}
				return nil
			}

			if !snap.validApproval() || len(snap.ConfirmedFiles) == 0 {
				decision = NativeDecision{Block: true, Reason: "方案尚未获得用户显式确认（缺少‘执行’授权），不能执行修改"}
				return nil
			}

			// 预写必须核对确认轮：旧轮写入一律拒绝。
			// 宿主未提供轮次字段时，回退到本会话活跃轮，仅允许与确认轮同一 ActiveTurnID。
			eventTurn := firstText(event.TurnID, event.EventID, snap.ActiveTurnID)
			if snap.ConfirmedTurnID == "" || eventTurn == "" || eventTurn != snap.ConfirmedTurnID {
				decision = NativeDecision{Block: true, Reason: "写入事件轮次与确认轮不一致，拒绝复用旧批准"}
				return nil
			}

			if len(event.Targets) == 0 {
				decision = NativeDecision{Block: true, Reason: "缺少明确目标文件，无法核验修改范围"}
				return nil
			}
			for _, target := range event.Targets {
				if !IsTargetInConfirmedScope(target, snap.ConfirmedFiles, workspace) {
					decision = NativeDecision{
						Block:  true,
						Reason: fmt.Sprintf("目标文件 %q 超出已确认方案范围 %v", target, snap.ConfirmedFiles),
					}
					return nil
				}
			}
			decision = NativeDecision{Block: false}
			return nil

		case NativeEventObserve:
			decision = NativeDecision{Block: false}
			return nil

		default:
			decision = NativeDecision{Block: false}
			return nil
		}
	})

	if lockErr != nil {
		return NativeDecision{Block: true, Reason: "会话锁执行失败: " + lockErr.Error()}, lockErr
	}
	return decision, actionErr
}
