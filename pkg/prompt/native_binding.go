package prompt

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"agate/pkg/git"
)

// NativeWorkspaceRoot 固定会话与诊断的索引根，独立的工作树不能共享授权。
func NativeWorkspaceRoot(dir string) (string, error) {
	root, err := git.GetRepoRoot(dir)
	if err != nil {
		return "", err
	}
	return git.ResolvePhysicalDir(root)
}

func nativeDirectories(workDir, root, override string) (string, string, error) {
	cwd, err := git.ResolvePhysicalDir(firstText(workDir, root, "."))
	if err != nil {
		return "", "", err
	}
	var workspace string
	if override != "" && root != "" {
		// 显式记录目录允许无 Git 的协议回放。
		workspace, err = git.ResolvePhysicalDir(root)
	} else {
		workspace, err = NativeWorkspaceRoot(cwd)
		if err != nil && override != "" {
			workspace, err = cwd, nil
		}
	}
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(workspace, cwd)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", fmt.Errorf("调用目录不属于当前工作区")
	}
	return workspace, cwd, nil
}

func nativeTarget(cwd, target string) string {
	if strings.TrimSpace(target) == "" || filepath.IsAbs(target) {
		return target
	}
	return filepath.Join(cwd, target)
}

// 旧版批准没有可校验的摘要。仅迁移已消费的事件标识，不为历史会话补签授权。
func (s *NativeSnapshot) rememberLegacyApproval() {
	s.rememberConfirmation(NativeEvent{TurnID: s.ConfirmedTurnID, EventID: s.ConfirmEventID, UserStep: s.UserStep, TranscriptID: s.TranscriptID}, "")
	if !s.ActiveTurnExplicit && s.ConfirmEventID == "" {
		s.rememberConfirmation(NativeEvent{}, "")
		// 旧版无轮次标识时，确认所在的步数仍可能被宿主重投。
		if s.MinResponseStep > 0 {
			s.rememberConfirmation(NativeEvent{HasStepBound: true, StepIndex: s.MinResponseStep}, "")
		}
	}
}

// 确认身份独立于候选方案。任一已见标识重投，都不能绑定到别的候选。
func confirmationKeys(e NativeEvent) []string {
	var keys []string
	for _, id := range []string{e.TurnID, e.EventID} {
		if strings.TrimSpace(id) != "" {
			keys = append(keys, hashText("id:"+strings.TrimSpace(id)))
		}
	}
	if len(keys) == 0 {
		if e.UserStep > 0 && e.TranscriptID != "" {
			return []string{fmt.Sprintf("user:%s:%d", e.TranscriptID, e.UserStep)}
		}
		if e.HasStepBound && e.StepIndex > 0 {
			return []string{fmt.Sprintf("step:%d", e.StepIndex)}
		}
		// 兼容首次没有轮次和步数的确认。后续若仍无可区分标识，无法证明不是重投。
		return []string{"anonymous"}
	}
	return keys
}

func (s *NativeSnapshot) rememberConfirmation(e NativeEvent, digest string) {
	if s.ConfirmationHistory == nil {
		s.ConfirmationHistory = make(map[string]string)
	}
	for _, k := range confirmationKeys(e) {
		s.ConfirmationHistory[k] = digest
	}
}

func (s *NativeSnapshot) confirmationReplay(e NativeEvent) (NativeDecision, bool) {
	for _, key := range confirmationKeys(e) {
		digest, seen := s.ConfirmationHistory[key]
		if !seen {
			continue
		}
		if s.validApproval() && digest == s.ApprovalDigest &&
			s.ConfirmEventID == e.EventID && (e.TurnID == "" || e.TurnID == s.ConfirmedTurnID) {
			return NativeDecision{AdditionalContext: s.ContextPath}, true
		}
		return NativeDecision{Block: true, Reason: "已处理过该确认，拒绝将其用于新的请求"}, true
	}
	return NativeDecision{}, false
}

func (s *NativeSnapshot) currentCandidate() bool {
	p := s.PlanCandidate
	if p == nil || len(p.Files) == 0 || s.Consumed || s.PlanConfirmed || !s.ObservedRead ||
		s.DeliveryMode != "observed_read" || s.ContextPath == "" || s.ObservedReadPath != s.ContextPath ||
		p.TurnSeq != s.TurnSeq || p.TurnID != s.ActiveTurnID {
		return false
	}
	return p.RequestID == RecordID(s.SessionID, s.ActiveTurnID, s.WorkspaceRoot) &&
		filepath.Base(s.ContextPath) == p.RequestID+".context.md"
}

func (s *NativeSnapshot) planDigest() string {
	if s.PlanCandidate == nil {
		return ""
	}
	data, _ := json.Marshal(s.PlanCandidate)
	return hashText(string(data))
}

func (s *NativeSnapshot) validApproval() bool {
	p := s.PlanCandidate
	if !s.PlanConfirmed || !s.Consumed || p == nil || p.TurnSeq+1 != s.TurnSeq ||
		s.ConfirmedTurnID != s.ActiveTurnID || s.ApprovalDigest == "" || s.ApprovalDigest != s.planDigest() ||
		p.RequestID != RecordID(s.SessionID, p.TurnID, s.WorkspaceRoot) || len(s.ConfirmedFiles) != len(p.Files) {
		return false
	}
	for i, file := range p.Files {
		if file != s.ConfirmedFiles[i] {
			return false
		}
	}
	return true
}
