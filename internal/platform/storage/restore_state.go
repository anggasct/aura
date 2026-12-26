package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	restoreControlDirName = "restore"
	restoreRequestFile    = "request.json"
	restoreStateFile      = "state.json"
	RestoredEffectsSessID = "aura-restored-effects"
)

type RestoreMode string

const (
	RestoreModeInPlace RestoreMode = "in_place"
	RestoreModeUndo    RestoreMode = "undo"
	RestoreModeExact   RestoreMode = "exact"
)

type RestorePhase string

const (
	PhaseStaged            RestorePhase = "staged"
	PhaseMergedVerified    RestorePhase = "merged_verified"
	PhaseSwappingDB        RestorePhase = "swapping_db"
	PhaseSwappingFiles     RestorePhase = "swapping_files"
	PhaseBootVerifying     RestorePhase = "boot_verifying"
	PhaseDone              RestorePhase = "done"
	PhaseRevertingToBefore RestorePhase = "reverting_to_before"
	PhaseReverted          RestorePhase = "reverted"
	PhaseFailed            RestorePhase = "failed"
)

func (p RestorePhase) IsActive() bool {
	switch p {
	case PhaseStaged, PhaseMergedVerified, PhaseSwappingDB, PhaseSwappingFiles, PhaseBootVerifying, PhaseRevertingToBefore:
		return true
	default:
		return false
	}
}

type RestoreRequest struct {
	BackupID       string      `json:"backup_id"`
	ManifestSHA256 string      `json:"manifest_sha256"`
	BeforeBackupID string      `json:"before_backup_id,omitempty"`
	Mode           RestoreMode `json:"mode"`
	ActorDeviceID  string      `json:"actor_device_id,omitempty"`
	RequestedAt    time.Time   `json:"requested_at"`
}

type ClampedSettingNote struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type AutomationRunNote struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	LastDueAt  time.Time `json:"last_due_at,omitempty"`
	MissedRuns int       `json:"missed_runs,omitempty"`
}

type RestoreState struct {
	Phase                 RestorePhase         `json:"phase"`
	BackupID              string               `json:"backup_id"`
	ManifestSHA256        string               `json:"manifest_sha256,omitempty"`
	BeforeBackupID        string               `json:"before_backup_id,omitempty"`
	Mode                  RestoreMode          `json:"mode"`
	BootAttempts          int                  `json:"boot_attempts"`
	DataEpochBefore       int64                `json:"data_epoch_before"`
	DataEpochAfter        int64                `json:"data_epoch_after"`
	NotTaken              []ClampedSettingNote `json:"not_taken,omitempty"`
	MissingKeys           []string             `json:"missing_keys,omitempty"`
	AutomationsMayHaveRun []AutomationRunNote  `json:"automations_may_have_run,omitempty"`
	Error                 string               `json:"error,omitempty"`
	UpdatedAt             time.Time            `json:"updated_at"`
	CompletedAt           *time.Time           `json:"completed_at,omitempty"`
}

func RestoreControlDir(dataRoot string) string {
	return filepath.Join(strings.TrimSpace(dataRoot), restoreControlDirName)
}

func WriteRestoreRequest(dataRoot string, req *RestoreRequest) error {
	if req == nil || strings.TrimSpace(req.BackupID) == "" {
		return Errorf(ErrorCodeInvalidArgument, "restore request backup_id is required")
	}
	if req.Mode == "" {
		req.Mode = RestoreModeInPlace
	}
	if req.RequestedAt.IsZero() {
		req.RequestedAt = time.Now().UTC()
	}
	dir := RestoreControlDir(dataRoot)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return backupFail("create restore directory", err, dir)
	}
	raw, err := json.MarshalIndent(req, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal restore request: %w", err)
	}
	raw = append(raw, '\n')
	if err := writeUniqueSynced(dir, restoreRequestFile, raw); err != nil {
		return backupFail("write restore request", err, dir)
	}
	return syncPath(dir)
}

func ReadRestoreRequest(dataRoot string) (*RestoreRequest, error) {
	if strings.TrimSpace(dataRoot) == "" {
		return nil, os.ErrNotExist
	}
	dir := RestoreControlDir(dataRoot)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(restoreRequestFile)
	if err != nil {
		return nil, err
	}
	var req RestoreRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("parse restore request: %w", err)
	}
	return &req, nil
}

func RemoveRestoreRequest(dataRoot string) error {
	if strings.TrimSpace(dataRoot) == "" {
		return nil
	}
	dir := RestoreControlDir(dataRoot)
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(restoreRequestFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncPath(dir)
}

func WriteRestoreState(dataRoot string, st *RestoreState) error {
	if st == nil {
		return errNilArgument("restore state")
	}
	dir := RestoreControlDir(dataRoot)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return backupFail("create restore directory", err, dir)
	}
	st.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal restore state: %w", err)
	}
	raw = append(raw, '\n')
	if err := writeUniqueSynced(dir, restoreStateFile, raw); err != nil {
		return backupFail("write restore state", err, dir)
	}
	return syncPath(dir)
}

func ReadRestoreState(dataRoot string) (*RestoreState, error) {
	if strings.TrimSpace(dataRoot) == "" {
		return nil, os.ErrNotExist
	}
	dir := RestoreControlDir(dataRoot)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(restoreStateFile)
	if err != nil {
		return nil, err
	}
	var st RestoreState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("parse restore state: %w", err)
	}
	return &st, nil
}

func HasActiveRestore(dataRoot string) bool {
	if strings.TrimSpace(dataRoot) == "" {
		return false
	}
	if _, err := ReadRestoreRequest(dataRoot); err == nil {
		return true
	}
	st, err := ReadRestoreState(dataRoot)
	if err != nil {
		return false
	}
	return st.Phase.IsActive()
}
