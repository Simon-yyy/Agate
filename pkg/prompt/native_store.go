package prompt

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agate/pkg/git"
	"agate/pkg/harness"
)

// NativePlanCandidate 记录由模型回复生成的候选方案。
type NativePlanCandidate struct {
	TurnID      string          `json:"turn_id"`
	RequestID   string          `json:"request_id"`
	TurnSeq     int             `json:"turn_seq"`
	PlanSummary string          `json:"plan_summary"`
	Diagnosis   DiagnosisStatus `json:"diagnosis"`
	Files       []string        `json:"files"`
	CreatedAt   time.Time       `json:"created_at"`
}

// NativeSnapshot 记录统一宿主会话的完整门禁快照。
type NativeSnapshot struct {
	Host                   string               `json:"host"`
	SessionID              string               `json:"session_id"`
	WorkspaceID            string               `json:"workspace_id"`
	WorkspaceRoot          string               `json:"workspace_root,omitempty"`
	ActiveTurnID           string               `json:"active_turn_id"`
	ActiveTurnExplicit     bool                 `json:"active_turn_explicit,omitempty"`
	ActiveUserInput        string               `json:"active_user_input,omitempty"`
	PrevUserInput          string               `json:"prev_user_input,omitempty"`
	TurnSeq                int                  `json:"turn_seq,omitempty"`
	MinResponseStep        int                  `json:"min_response_step,omitempty"`
	MaxObservedStep        int                  `json:"max_observed_step,omitempty"`
	ResponseFromTranscript bool                 `json:"response_from_transcript,omitempty"`
	TranscriptID           string               `json:"transcript_id,omitempty"`
	UserStep               int                  `json:"user_step,omitempty"`
	ContextPath            string               `json:"context_path,omitempty"`
	DeliveryMode           string               `json:"delivery_mode,omitempty"`
	ObservedRead           bool                 `json:"observed_read"`
	ObservedReadPath       string               `json:"observed_read_path,omitempty"`
	Diagnosis              DiagnosisStatus      `json:"diagnosis"`
	DiagnosisSummary       string               `json:"diagnosis_summary,omitempty"`
	PlanCandidate          *NativePlanCandidate `json:"plan_candidate,omitempty"`
	PlanConfirmed          bool                 `json:"plan_confirmed"`
	ConfirmedFiles         []string             `json:"confirmed_files,omitempty"`
	ConfirmedTurnID        string               `json:"confirmed_turn_id,omitempty"`
	ConfirmEventID         string               `json:"confirm_event_id,omitempty"`
	ApprovalDigest         string               `json:"approval_digest,omitempty"`
	ConfirmationHistory    map[string]string    `json:"confirmation_history,omitempty"`
	ApprovedAt             *time.Time           `json:"approved_at,omitempty"`
	Consumed               bool                 `json:"consumed"`
	UpdatedAt              time.Time            `json:"updated_at"`
}

// NativeStore 提供基于磁盘和跨进程文件锁的会话快照持久化管理。
type NativeStore struct {
	Dir string
}

// ResolveNativeStoreDir 解析并返回多宿主统一会话存储目录。
// 规则：<gitCommonDir>/agate/requests/v2/<host>/<workspace-hash>/
func ResolveNativeStoreDir(root, host, workspace, override string) (string, error) {
	if !filepath.IsLocal(host) || filepath.Base(host) != host || host == "." {
		return "", fmt.Errorf("原生宿主名称无效")
	}
	base := override
	subdir := "v2"
	if strings.TrimSpace(base) == "" {
		common, err := git.GetGitCommonDir(firstText(root, workspace, "."))
		if err != nil {
			return "", fmt.Errorf("无法确定 Git 公共目录: %w", err)
		}
		base, subdir = common, filepath.Join("agate", "requests", "v2")
	}
	wsHash := hashText(filepath.Clean(firstText(workspace, root, ".")))
	dir, err := filepath.Abs(filepath.Join(base, subdir, host, wsHash))
	if err != nil {
		return "", err
	}
	return dir, harness.CheckProjectPath(base, filepath.Join(dir, ".snapshot"))
}

// NewNativeStore 创建指定目录的 NativeStore 实例。
func NewNativeStore(dir string) *NativeStore {
	return &NativeStore{Dir: dir}
}

func (s *NativeStore) snapshotFilePath(sessionID string) (string, error) {
	cleanID := strings.TrimSpace(sessionID)
	if cleanID == "" {
		return "", fmt.Errorf("会话标识不能为空")
	}
	fileKey := hashText(cleanID)
	return filepath.Join(s.Dir, fileKey+".json"), nil
}

func (s *NativeStore) lockFilePath(sessionID string) (string, error) {
	cleanID := strings.TrimSpace(sessionID)
	if cleanID == "" {
		return "", fmt.Errorf("会话标识不能为空")
	}
	return filepath.Join(s.Dir, hashText(cleanID)+".lock"), nil
}

// LoadSnapshot 加载会话快照，若不存在返回空的初始化快照。
func (s *NativeStore) LoadSnapshot(sessionID, host, workspace string) (NativeSnapshot, error) {
	path, err := s.snapshotFilePath(sessionID)
	if err != nil {
		return NativeSnapshot{}, err
	}
	if err := harness.CheckProjectPath(s.Dir, path); err != nil {
		return NativeSnapshot{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			absWS, absErr := filepath.Abs(filepath.Clean(workspace))
			if absErr != nil {
				absWS = filepath.Clean(workspace)
			}
			return NativeSnapshot{
				Host:          host,
				SessionID:     sessionID,
				WorkspaceID:   hashText(filepath.Clean(workspace)),
				WorkspaceRoot: absWS,
				Diagnosis:     DiagnosisUndiagnosed,
			}, nil
		}
		return NativeSnapshot{}, fmt.Errorf("读取快照失败: %w", err)
	}
	var snap NativeSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return NativeSnapshot{}, fmt.Errorf("快照损坏，拒绝受控写入: %w", err)
	}
	if snap.SessionID != strings.TrimSpace(sessionID) || !strings.EqualFold(host, snap.Host) ||
		!sameWorkspacePath(snap.WorkspaceRoot, workspace) || snap.WorkspaceID != hashText(filepath.Clean(workspace)) {
		return NativeSnapshot{}, fmt.Errorf("快照与工作区、宿主或会话不匹配")
	}
	return snap, nil
}

// SaveSnapshot 原子保存会话快照；临时文件名唯一，失败时不覆盖原快照。
func (s *NativeStore) SaveSnapshot(snap NativeSnapshot) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("创建存储目录失败: %w", err)
	}
	path, err := s.snapshotFilePath(snap.SessionID)
	if err != nil {
		return err
	}
	snap.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化快照失败: %w", err)
	}
	tmp, err := os.CreateTemp(s.Dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时快照失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("写入临时快照失败: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil && !os.IsPermission(err) {
		return fmt.Errorf("设置临时快照权限失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时快照失败: %w", err)
	}
	if err := harness.CheckProjectPath(s.Dir, path); err != nil {
		return err
	}
	if err := harness.ReplaceAtomicFile(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// WithLock 持有跨进程会话锁执行安全读写操作。
func (s *NativeStore) WithLock(sessionID string, fn func() error) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("创建存储目录失败: %w", err)
	}
	lockPath, err := s.lockFilePath(sessionID)
	if err != nil {
		return err
	}
	if err := harness.CheckProjectPath(s.Dir, lockPath); err != nil {
		return err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("打开会话锁失败: %w", err)
	}
	defer f.Close()
	if err := lockSessionFile(f); err != nil {
		return err
	}
	defer unlockSessionFile(f)
	return fn()
}

// UpdateDiagnosisForWorkspace 统一更新诊断状态：优先定位当前工作区的 v2 会话快照，
// 持锁校验工作区、会话与当前轮次（拒绝跨工作区或已结束轮次），并向后兼容 v1 请求记录。
func UpdateDiagnosisForWorkspace(commonDir, workDir, reqID string, status DiagnosisStatus, summary string) (string, DiagnosisStatus, error) {
	switch status {
	case DiagnosisUndiagnosed, DiagnosisHypothesis, DiagnosisConfirmed, DiagnosisNotApplicable:
	default:
		return "", "", fmt.Errorf("非法的诊断状态 %q", status)
	}
	if status == DiagnosisConfirmed {
		if err := ValidateDiagnosisOutput(summary, status); err != nil {
			return "", "", err
		}
	}

	absWork, err := NativeWorkspaceRoot(workDir)
	if err != nil {
		return "", "", fmt.Errorf("无法解析当前工作区路径: %w", err)
	}
	targetWSHash := hashText(absWork)

	v2Root := filepath.Join(commonDir, "agate", "requests", "v2")
	if err := harness.CheckProjectPath(commonDir, filepath.Join(v2Root, ".snapshot")); err != nil {
		return "", "", err
	}
	hostEntries, readErr := os.ReadDir(v2Root)
	if readErr == nil {
		type v2Match struct {
			storeDir  string
			host      string
			sessionID string
			turnID    string
			wsRoot    string
			staleTurn bool
		}
		var currentMatch *v2Match
		var endedMatch bool
		var sessionOnlyMatch bool
		var otherWorkspaceMatch bool

		for _, hostEntry := range hostEntries {
			if !hostEntry.IsDir() {
				continue
			}
			hostDir := filepath.Join(v2Root, hostEntry.Name())
			wsEntries, wsErr := os.ReadDir(hostDir)
			if wsErr != nil {
				continue
			}
			for _, wsEntry := range wsEntries {
				if !wsEntry.IsDir() {
					continue
				}
				storeDir := filepath.Join(hostDir, wsEntry.Name())
				files, fErr := os.ReadDir(storeDir)
				if fErr != nil {
					continue
				}
				for _, f := range files {
					if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
						continue
					}
					data, err := os.ReadFile(filepath.Join(storeDir, f.Name()))
					if err != nil {
						continue
					}
					var snap NativeSnapshot
					if json.Unmarshal(data, &snap) != nil || strings.TrimSpace(snap.SessionID) == "" {
						continue
					}
					snapWS := filepath.Clean(firstText(snap.WorkspaceRoot, absWork))
					isSameWS := wsEntry.Name() == targetWSHash && sameWorkspacePath(snapWS, absWork)
					activeKey := ""
					if strings.TrimSpace(snap.ActiveTurnID) != "" {
						activeKey = RecordID(snap.SessionID, snap.ActiveTurnID, snapWS)
					}
					planKey := ""
					if snap.PlanCandidate != nil && strings.TrimSpace(snap.PlanCandidate.TurnID) != "" {
						planKey = RecordID(snap.SessionID, snap.PlanCandidate.TurnID, snapWS)
					}
					matchesActive := activeKey != "" && activeKey == reqID
					matchesEndedPlan := planKey != "" && planKey == reqID && planKey != activeKey

					if !matchesActive && !matchesEndedPlan {
						if isSameWS && snap.SessionID == reqID {
							sessionOnlyMatch = true
						}
						continue
					}
					if !isSameWS {
						otherWorkspaceMatch = true
						continue
					}
					if matchesEndedPlan || snap.Consumed {
						endedMatch = true
						continue
					}
					currentMatch = &v2Match{
						storeDir:  storeDir,
						host:      hostEntry.Name(),
						sessionID: snap.SessionID,
						turnID:    snap.ActiveTurnID,
						wsRoot:    snapWS,
					}
					break
				}
				if currentMatch != nil {
					break
				}
			}
			if currentMatch != nil {
				break
			}
		}

		if currentMatch != nil {
			store := NewNativeStore(currentMatch.storeDir)
			var updatedStatus DiagnosisStatus
			var updateErr error
			lockErr := store.WithLock(currentMatch.sessionID, func() error {
				snap, err := store.LoadSnapshot(currentMatch.sessionID, currentMatch.host, absWork)
				if err != nil {
					updateErr = err
					return nil
				}
				if !sameWorkspacePath(firstText(snap.WorkspaceRoot, absWork), absWork) {
					updateErr = fmt.Errorf("工作区已变化，拒绝更新跨工作区诊断状态")
					return nil
				}
				if snap.SessionID != currentMatch.sessionID {
					updateErr = fmt.Errorf("会话标识不匹配，拒绝更新诊断状态")
					return nil
				}
				if strings.TrimSpace(snap.ActiveTurnID) == "" || snap.Consumed {
					updateErr = fmt.Errorf("请求轮次已结束，拒绝更新过期轮次的诊断状态")
					return nil
				}
				curActiveKey := RecordID(snap.SessionID, snap.ActiveTurnID, firstText(snap.WorkspaceRoot, absWork))
				if snap.ActiveTurnID != currentMatch.turnID || curActiveKey != reqID {
					updateErr = fmt.Errorf("请求轮次已切换，拒绝更新过期轮次的诊断状态")
					return nil
				}
				snap.Diagnosis = status
				if strings.TrimSpace(summary) != "" {
					snap.DiagnosisSummary = strings.TrimSpace(summary)
				}
				if snap.PlanCandidate != nil {
					snap.PlanCandidate.Diagnosis = status
					if strings.TrimSpace(summary) != "" {
						snap.PlanCandidate.PlanSummary = strings.TrimSpace(summary)
					}
				}
				if err := store.SaveSnapshot(snap); err != nil {
					updateErr = err
					return nil
				}
				updatedStatus = snap.Diagnosis
				return nil
			})
			if lockErr != nil {
				return "", "", lockErr
			}
			if updateErr != nil {
				return "", "", updateErr
			}
			return reqID, updatedStatus, nil
		}
		if endedMatch {
			return "", "", fmt.Errorf("请求轮次已结束，拒绝更新过期轮次的诊断状态")
		}
		if sessionOnlyMatch {
			return "", "", fmt.Errorf("诊断状态更新必须绑定具体请求轮次标识 (--request-id)，禁止仅按会话 ID 跨轮更新")
		}
		if otherWorkspaceMatch {
			return "", "", fmt.Errorf("请求属于其他工作区，拒绝跨工作区更新诊断状态")
		}
	}

	// 兼容旧版 v1 请求记录（校验工作区一致）
	v1Dir := filepath.Join(commonDir, "agate", "requests")
	state, loadErr := LoadRequestState(v1Dir, reqID)
	if loadErr != nil {
		return "", "", loadErr
	}
	if state.WorkspaceID != "" && state.WorkspaceID != targetWSHash {
		return "", "", fmt.Errorf("请求属于其他工作区，拒绝跨工作区更新诊断状态")
	}
	updated, diagErr := UpdateDiagnosisState(v1Dir, reqID, status, summary)
	if diagErr != nil {
		return "", "", diagErr
	}
	return updated.RequestID, updated.Diagnosis, nil
}
