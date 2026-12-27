package workspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type CheckpointKind string

const (
	CheckpointKindPreTurn    CheckpointKind = "pre_turn"
	CheckpointKindPreRewind  CheckpointKind = "pre_rewind"
	CheckpointKindPreHarvest CheckpointKind = "pre_harvest"

	DefaultCheckpointMaxPerSession    = 50
	MinCheckpointMaxPerSession        = 1
	MaxCheckpointMaxPerSession        = 500
	DefaultCheckpointRetention        = 14 * 24 * time.Hour
	MinCheckpointRetention            = time.Hour
	DefaultCheckpointMaxFileBytes     = 10 << 20
	MinCheckpointMaxFileBytes         = 64 << 10
	MaxCheckpointMaxFileBytes         = 100 << 20
	DefaultCheckpointMaxSnapshotBytes = 256 << 20
	MinCheckpointMaxSnapshotBytes     = 1 << 20
	MaxCheckpointMaxSnapshotBytes     = 2 << 30
	DefaultCheckpointMaxFiles         = 50000
	MinCheckpointMaxFiles             = 100
	MaxCheckpointMaxFiles             = 500000

	checkpointRefPrefix     = "refs/aura-chk/"
	checkpointTempRefPrefix = "refs/aura-tmp/"
	maxCheckpointLabelLen   = 256
	maxCheckpointDiffFiles  = 500
	maxCheckpointDiffStat   = 8192
	defaultCheckpointLimit  = 50
)

type CheckpointConfig struct {
	Enabled          bool               `json:"enabled"`
	MaxPerSession    int                `json:"max_per_session"`
	Retention        configkit.Duration `json:"retention"`
	MaxFileBytes     int64              `json:"max_file_bytes"`
	MaxSnapshotBytes int64              `json:"max_snapshot_bytes"`
	MaxFiles         int                `json:"max_files"`
}

func DefaultCheckpointConfig() CheckpointConfig {
	return CheckpointConfig{
		Enabled:          true,
		MaxPerSession:    DefaultCheckpointMaxPerSession,
		Retention:        configkit.Duration(DefaultCheckpointRetention),
		MaxFileBytes:     DefaultCheckpointMaxFileBytes,
		MaxSnapshotBytes: DefaultCheckpointMaxSnapshotBytes,
		MaxFiles:         DefaultCheckpointMaxFiles,
	}
}

func (c CheckpointConfig) Validate() error {
	var errs []error
	if c.MaxPerSession < MinCheckpointMaxPerSession || c.MaxPerSession > MaxCheckpointMaxPerSession {
		errs = append(errs, configkit.Invalid("max_per_session", "must be between 1 and 500"))
	}
	if time.Duration(c.Retention) < MinCheckpointRetention {
		errs = append(errs, configkit.Invalid("retention", "must be at least 1h"))
	}
	if c.MaxFileBytes < MinCheckpointMaxFileBytes || c.MaxFileBytes > MaxCheckpointMaxFileBytes {
		errs = append(errs, configkit.Invalid("max_file_bytes", "must be between 65536 and 104857600"))
	}
	if c.MaxSnapshotBytes < MinCheckpointMaxSnapshotBytes || c.MaxSnapshotBytes > MaxCheckpointMaxSnapshotBytes {
		errs = append(errs, configkit.Invalid("max_snapshot_bytes", "must be between 1048576 and 2147483648"))
	}
	if c.MaxFiles < MinCheckpointMaxFiles || c.MaxFiles > MaxCheckpointMaxFiles {
		errs = append(errs, configkit.Invalid("max_files", "must be between 100 and 500000"))
	}
	return errors.Join(errs...)
}

type Checkpoint struct {
	ID                string         `json:"id"`
	SessionID         string         `json:"session_id"`
	TurnID            string         `json:"turn_id,omitempty"`
	EventSequence     uint64         `json:"event_sequence"`
	Kind              CheckpointKind `json:"kind"`
	WorkspaceRoot     string         `json:"workspace_root"`
	ProjectID         string         `json:"project_id,omitempty"`
	FolderID          string         `json:"folder_id,omitempty"`
	ShadowRepo        string         `json:"shadow_repo,omitempty"`
	TreeOID           string         `json:"tree_oid"`
	GitHeadOID        string         `json:"git_head_oid,omitempty"`
	FileCount         int            `json:"file_count"`
	ByteSize          int64          `json:"byte_size"`
	SkippedLargeFiles int            `json:"skipped_large_files,omitempty"`
	SkippedSymlinks   int            `json:"skipped_symlinks,omitempty"`
	Tainted           bool           `json:"tainted"`
	Label             string         `json:"label,omitempty"`
	PinnedUntil       time.Time      `json:"pinned_until,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
}

type CaptureCheckpointRequest struct {
	SessionID     string
	TurnID        string
	EventSequence uint64
	Kind          CheckpointKind
	WorkspaceRoot string
	ProjectID     string
	FolderID      string
	Label         string
	PinnedUntil   time.Time
}

type CheckpointDiff struct {
	Added          []string `json:"added"`
	Modified       []string `json:"modified"`
	Deleted        []string `json:"deleted"`
	TotalChanges   int      `json:"total_changes"`
	DiffStat       string   `json:"diff_stat"`
	CurrentTreeOID string   `json:"-"`
}

type RestoreResult struct {
	RestoredFiles      []string `json:"restored_files"`
	DeletedFiles       []string `json:"deleted_files"`
	SafetyCheckpointID string   `json:"safety_checkpoint_id"`
	WorkspaceRoot      string   `json:"workspace_root"`
	Tainted            bool     `json:"tainted"`
}

type CheckpointManagerDeps struct {
	DB                  *sql.DB
	DataRoot            string
	Config              CheckpointConfig
	Tracker             *Tracker
	LatestEventSequence func(ctx context.Context, sessionID string) (uint64, error)
	Logger              *slog.Logger
	Clock               func() time.Time
}

type CheckpointManager struct {
	db                  *sql.DB
	dataRoot            string
	cfg                 CheckpointConfig
	tracker             *Tracker
	latestEventSequence func(ctx context.Context, sessionID string) (uint64, error)
	logger              *slog.Logger
	clock               func() time.Time
}

type pathLockEntry struct {
	mu   sync.Mutex
	refs int
}

type pathLockTable struct {
	mu      sync.Mutex
	entries map[string]*pathLockEntry
}

var sharedPathLocks = &pathLockTable{
	entries: make(map[string]*pathLockEntry),
}

func acquirePathLock(canonicalPath string) func() {
	sharedPathLocks.mu.Lock()
	entry, ok := sharedPathLocks.entries[canonicalPath]
	if !ok {
		entry = &pathLockEntry{}
		sharedPathLocks.entries[canonicalPath] = entry
	}
	entry.refs++
	sharedPathLocks.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		sharedPathLocks.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(sharedPathLocks.entries, canonicalPath)
		}
		sharedPathLocks.mu.Unlock()
	}
}

func NewCheckpointManager(deps *CheckpointManagerDeps) (*CheckpointManager, error) {
	if deps == nil || deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "checkpoint manager requires a database")
	}
	dataRoot := strings.TrimSpace(deps.DataRoot)
	if dataRoot == "" || !filepath.IsAbs(dataRoot) {
		return nil, fault.New(ErrorCodeInvalidArgument, "checkpoint manager requires an absolute data root")
	}
	cfg := deps.Config
	if cfg == (CheckpointConfig{}) {
		cfg = DefaultCheckpointConfig()
	}
	if err := cfg.Validate(); err != nil {
		return nil, fault.Wrap(ErrorCodeInvalidArgument, "invalid checkpoint configuration", err)
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clock := deps.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &CheckpointManager{
		db:                  deps.DB,
		dataRoot:            filepath.Clean(dataRoot),
		cfg:                 cfg,
		tracker:             deps.Tracker,
		latestEventSequence: deps.LatestEventSequence,
		logger:              logger,
		clock:               clock,
	}, nil
}

func (m *CheckpointManager) Enabled() bool {
	return m != nil && m.cfg.Enabled
}

func (m *CheckpointManager) Capture(ctx context.Context, req *CaptureCheckpointRequest) (Checkpoint, error) {
	if m == nil || !m.cfg.Enabled {
		return Checkpoint{}, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	if req == nil {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "capture request must not be nil")
	}
	canonicalRoot, err := canonicalWorkspaceDir(req.WorkspaceRoot)
	if err != nil {
		return Checkpoint{}, err
	}
	unlock := acquirePathLock(canonicalRoot)
	defer unlock()
	return m.captureLocked(ctx, req, canonicalRoot, false)
}

func (m *CheckpointManager) captureLocked(ctx context.Context, req *CaptureCheckpointRequest, canonicalRoot string, skipRetention bool) (Checkpoint, error) {
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if !isValidCheckpointKind(req.Kind) {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "invalid checkpoint kind")
	}
	if req.EventSequence > math.MaxInt64 {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "event_sequence out of range")
	}
	turnID := strings.TrimSpace(req.TurnID)
	if len(turnID) > 64 {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "turn_id exceeds maximum length")
	}
	projectID := strings.TrimSpace(req.ProjectID)
	if len(projectID) > 64 {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "project_id exceeds maximum length")
	}
	folderID := strings.TrimSpace(req.FolderID)
	if len(folderID) > 64 {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "folder_id exceeds maximum length")
	}
	label := truncateUTF8(strings.TrimSpace(req.Label), maxCheckpointLabelLen)

	if req.Kind == CheckpointKindPreTurn && turnID != "" {
		existing, found, err := m.getPreTurn(ctx, sessionID, turnID, folderID)
		if err != nil {
			return Checkpoint{}, err
		}
		if found {
			return existing, nil
		}
	}

	shadowRepo, err := m.ensureShadowRepo(ctx, canonicalRoot)
	if err != nil {
		return Checkpoint{}, err
	}
	id, err := newCheckpointID()
	if err != nil {
		return Checkpoint{}, err
	}
	refName := checkpointRefPrefix + id
	snap, err := m.snapshotToShadow(ctx, canonicalRoot, shadowRepo, refName)
	if err != nil {
		return Checkpoint{}, err
	}
	gitHeadOID := readWorkspaceGitHead(ctx, canonicalRoot)
	tainted := false
	if m.tracker != nil {
		if has, tErr := m.tracker.HasRecords(ctx); tErr == nil && has {
			tainted = true
		}
	}
	now := m.clock().UTC()
	taintedInt := 0
	if tainted {
		taintedInt = 1
	}
	pinnedUntilStr := ""
	var pinnedUntil time.Time
	if !req.PinnedUntil.IsZero() {
		pinnedUntil = req.PinnedUntil.UTC()
		pinnedUntilStr = pinnedUntil.Format(time.RFC3339Nano)
	}

	res, err := sqlite.Conn(ctx, m.db).ExecContext(ctx,
		`INSERT INTO workspace_checkpoint (
			id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`,
		id,
		sessionID,
		turnID,
		int64(req.EventSequence),
		string(req.Kind),
		canonicalRoot,
		projectID,
		folderID,
		shadowRepo,
		snap.treeOID,
		gitHeadOID,
		snap.fileCount,
		snap.byteSize,
		snap.skippedLargeFiles,
		snap.skippedSymlinks,
		taintedInt,
		label,
		pinnedUntilStr,
		now.Format(time.RFC3339Nano),
	)
	if err != nil {
		_, _ = runGitDirHelper(ctx, shadowRepo, defaultInspectTimeout, "update-ref", "-d", refName)
		return Checkpoint{}, fmt.Errorf("workspace: insert checkpoint: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Checkpoint{}, fmt.Errorf("workspace: check checkpoint insert rows: %w", err)
	}
	if affected == 0 && req.Kind == CheckpointKindPreTurn && turnID != "" {
		_, _ = runGitDirHelper(ctx, shadowRepo, defaultInspectTimeout, "update-ref", "-d", refName)
		existing, found, err := m.getPreTurn(ctx, sessionID, turnID, folderID)
		if err != nil {
			return Checkpoint{}, err
		}
		if found {
			return existing, nil
		}
		return Checkpoint{}, fault.New(ErrorCodeCheckpointNotFound, "pre-turn checkpoint conflict without existing row")
	}

	if !skipRetention {
		m.enforceRetention(ctx, sessionID, now)
	}

	return Checkpoint{
		ID:                id,
		SessionID:         sessionID,
		TurnID:            turnID,
		EventSequence:     req.EventSequence,
		Kind:              req.Kind,
		WorkspaceRoot:     canonicalRoot,
		ProjectID:         projectID,
		FolderID:          folderID,
		ShadowRepo:        shadowRepo,
		TreeOID:           snap.treeOID,
		GitHeadOID:        gitHeadOID,
		FileCount:         snap.fileCount,
		ByteSize:          snap.byteSize,
		SkippedLargeFiles: snap.skippedLargeFiles,
		SkippedSymlinks:   snap.skippedSymlinks,
		Tainted:           tainted,
		Label:             label,
		PinnedUntil:       pinnedUntil,
		CreatedAt:         now,
	}, nil
}

func (m *CheckpointManager) Get(ctx context.Context, id string) (Checkpoint, bool, error) {
	if m == nil || m.db == nil {
		return Checkpoint{}, false, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return Checkpoint{}, false, fault.New(ErrorCodeInvalidArgument, "checkpoint id must not be empty")
	}
	row := sqlite.Conn(ctx, m.db).QueryRowContext(ctx,
		`SELECT id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		FROM workspace_checkpoint WHERE id = ?`,
		trimmed,
	)
	chk, err := scanCheckpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, false, nil
	}
	if err != nil {
		return Checkpoint{}, false, err
	}
	return chk, true, nil
}

func (m *CheckpointManager) GetForSessionTurn(ctx context.Context, sessionID, turnID string) (Checkpoint, bool, error) {
	if m == nil || m.db == nil {
		return Checkpoint{}, false, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	sess := strings.TrimSpace(sessionID)
	turn := strings.TrimSpace(turnID)
	if sess == "" || turn == "" {
		return Checkpoint{}, false, nil
	}
	row := sqlite.Conn(ctx, m.db).QueryRowContext(ctx,
		`SELECT id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		FROM workspace_checkpoint
		WHERE session_id = ? AND turn_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT 1`,
		sess,
		turn,
	)
	chk, err := scanCheckpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, false, nil
	}
	if err != nil {
		return Checkpoint{}, false, err
	}
	return chk, true, nil
}

func (m *CheckpointManager) List(ctx context.Context, sessionID string, limit int) ([]Checkpoint, error) {
	if m == nil || m.db == nil {
		return nil, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if limit < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = defaultCheckpointLimit
	}
	if limit > MaxCheckpointMaxPerSession {
		limit = MaxCheckpointMaxPerSession
	}
	rows, err := sqlite.Conn(ctx, m.db).QueryContext(ctx,
		`SELECT id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		FROM workspace_checkpoint
		WHERE session_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`,
		trimmed,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("workspace: list checkpoints: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Checkpoint, 0)
	for rows.Next() {
		chk, scanErr := scanCheckpoint(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, chk)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: iterate checkpoints: %w", err)
	}
	return out, nil
}

func (m *CheckpointManager) ListByProjectFolder(ctx context.Context, projectID, folderID string, limit int) ([]Checkpoint, error) {
	if m == nil || m.db == nil {
		return nil, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	trimmedProject := strings.TrimSpace(projectID)
	if trimmedProject == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "project_id must not be empty")
	}
	trimmedFolder := strings.TrimSpace(folderID)
	if limit < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = defaultCheckpointLimit
	}
	if limit > MaxCheckpointMaxPerSession {
		limit = MaxCheckpointMaxPerSession
	}
	query := `SELECT id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		FROM workspace_checkpoint
		WHERE project_id = ?`
	args := []any{trimmedProject}
	if trimmedFolder != "" {
		query += ` AND folder_id = ?`
		args = append(args, trimmedFolder)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := sqlite.Conn(ctx, m.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("workspace: list project checkpoints: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Checkpoint, 0)
	for rows.Next() {
		chk, scanErr := scanCheckpoint(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, chk)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: iterate project checkpoints: %w", err)
	}
	return out, nil
}

func (m *CheckpointManager) ResolveTarget(ctx context.Context, sessionID, target string) (Checkpoint, error) {
	if m == nil || m.db == nil {
		return Checkpoint{}, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	trimmedSession := strings.TrimSpace(sessionID)
	trimmedTarget := strings.TrimSpace(target)
	if trimmedSession == "" || trimmedTarget == "" {
		return Checkpoint{}, fault.New(ErrorCodeInvalidArgument, "session_id and target are required")
	}
	if chk, found, err := m.Get(ctx, trimmedTarget); err != nil {
		return Checkpoint{}, err
	} else if found {
		if chk.SessionID != trimmedSession {
			return Checkpoint{}, fault.New(ErrorCodeCheckpointNotFound, "checkpoint not found in session")
		}
		return chk, nil
	}
	if idx, err := strconv.Atoi(trimmedTarget); err == nil && idx >= 1 {
		list, listErr := m.List(ctx, trimmedSession, idx)
		if listErr != nil {
			return Checkpoint{}, listErr
		}
		if idx <= len(list) {
			return list[idx-1], nil
		}
		return Checkpoint{}, fault.New(ErrorCodeCheckpointNotFound, "checkpoint index out of range")
	}
	row := sqlite.Conn(ctx, m.db).QueryRowContext(ctx,
		`SELECT id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		FROM workspace_checkpoint
		WHERE session_id = ? AND turn_id = ?
		ORDER BY CASE WHEN kind = 'pre_turn' THEN 0 ELSE 1 END, created_at DESC, id DESC
		LIMIT 1`,
		trimmedSession,
		trimmedTarget,
	)
	chk, err := scanCheckpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, fault.New(ErrorCodeCheckpointNotFound, "checkpoint not found")
	}
	if err != nil {
		return Checkpoint{}, err
	}
	return chk, nil
}

func (m *CheckpointManager) Diff(ctx context.Context, checkpointID string) (CheckpointDiff, error) {
	if m == nil || !m.cfg.Enabled {
		return CheckpointDiff{}, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	chk, found, err := m.Get(ctx, checkpointID)
	if err != nil {
		return CheckpointDiff{}, err
	}
	if !found {
		return CheckpointDiff{}, fault.New(ErrorCodeCheckpointNotFound, "checkpoint not found")
	}
	canonicalRoot, err := canonicalWorkspaceDir(chk.WorkspaceRoot)
	if err != nil {
		return CheckpointDiff{}, err
	}
	unlock := acquirePathLock(canonicalRoot)
	defer unlock()

	if err := m.validateCheckpointStorage(chk.ShadowRepo, chk.TreeOID); err != nil {
		return CheckpointDiff{}, err
	}
	if err := verifyShadowTree(ctx, chk.ShadowRepo, chk.TreeOID); err != nil {
		return CheckpointDiff{}, err
	}
	tmpID, err := newCheckpointID()
	if err != nil {
		return CheckpointDiff{}, err
	}
	tmpRef := checkpointTempRefPrefix + tmpID
	defer func() {
		_, _ = runGitDirHelper(context.WithoutCancel(ctx), chk.ShadowRepo, defaultInspectTimeout, "update-ref", "-d", tmpRef)
	}()

	currentSnap, err := m.snapshotToShadow(ctx, canonicalRoot, chk.ShadowRepo, tmpRef)
	if err != nil {
		return CheckpointDiff{}, err
	}
	entries, err := diffTrees(ctx, chk.ShadowRepo, chk.TreeOID, currentSnap.treeOID)
	if err != nil {
		return CheckpointDiff{}, err
	}
	diff := CheckpointDiff{
		Added:          []string{},
		Modified:       []string{},
		Deleted:        []string{},
		CurrentTreeOID: currentSnap.treeOID,
	}
	for i := range entries {
		e := &entries[i]
		diff.TotalChanges++
		switch e.status {
		case "A":
			if len(diff.Added) < maxCheckpointDiffFiles {
				diff.Added = append(diff.Added, e.path)
			}
		case "M", "T":
			if len(diff.Modified) < maxCheckpointDiffFiles {
				diff.Modified = append(diff.Modified, e.path)
			}
		case "D":
			if len(diff.Deleted) < maxCheckpointDiffFiles {
				diff.Deleted = append(diff.Deleted, e.path)
			}
		}
	}
	statRaw, statErr := runGitDirHelper(ctx, chk.ShadowRepo, defaultInspectTimeout, "diff-tree", "--no-commit-id", "-r", "--stat", chk.TreeOID, currentSnap.treeOID)
	if statErr == nil {
		diff.DiffStat = truncateUTF8(strings.TrimSpace(statRaw), maxCheckpointDiffStat)
	}
	return diff, nil
}

func (m *CheckpointManager) Restore(ctx context.Context, checkpointID string) (RestoreResult, error) {
	if m == nil || !m.cfg.Enabled {
		return RestoreResult{}, fault.New(ErrorCodeCheckpointDisabled, "workspace checkpoints are disabled")
	}
	chk, found, err := m.Get(ctx, checkpointID)
	if err != nil {
		return RestoreResult{}, err
	}
	if !found {
		return RestoreResult{}, fault.New(ErrorCodeCheckpointNotFound, "checkpoint not found")
	}
	canonicalRoot, err := canonicalWorkspaceDir(chk.WorkspaceRoot)
	if err != nil {
		return RestoreResult{}, err
	}
	unlock := acquirePathLock(canonicalRoot)
	defer unlock()

	if err := m.validateCheckpointStorage(chk.ShadowRepo, chk.TreeOID); err != nil {
		return RestoreResult{}, err
	}
	if err := verifyShadowTree(ctx, chk.ShadowRepo, chk.TreeOID); err != nil {
		return RestoreResult{}, err
	}
	safetySeq := chk.EventSequence
	if m.latestEventSequence != nil {
		if latest, lErr := m.latestEventSequence(ctx, chk.SessionID); lErr == nil && latest > 0 {
			safetySeq = latest
		}
	}
	safety, err := m.captureLocked(ctx, &CaptureCheckpointRequest{
		SessionID:     chk.SessionID,
		EventSequence: safetySeq,
		Kind:          CheckpointKindPreRewind,
		WorkspaceRoot: canonicalRoot,
		ProjectID:     chk.ProjectID,
		FolderID:      chk.FolderID,
		Label:         "pre-rewind before " + chk.ID,
	}, canonicalRoot, true)
	if err != nil {
		return RestoreResult{}, err
	}

	entries, err := diffTrees(ctx, chk.ShadowRepo, safety.TreeOID, chk.TreeOID)
	if err != nil {
		return RestoreResult{}, err
	}
	root, err := os.OpenRoot(canonicalRoot)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("workspace: open root for restore: %w", err)
	}
	defer func() { _ = root.Close() }()

	restoredFiles, deletedFiles, applyErr := applyTreeDelta(ctx, root, chk.ShadowRepo, entries)
	if applyErr != nil {
		m.rollbackRestore(ctx, root, canonicalRoot, chk.ShadowRepo, safety.TreeOID)
		return RestoreResult{}, applyErr
	}

	m.enforceRetention(ctx, chk.SessionID, m.clock().UTC())
	m.reconcileTaintAfterRestore(ctx, &chk, restoredFiles, deletedFiles)

	return RestoreResult{
		RestoredFiles:      restoredFiles,
		DeletedFiles:       deletedFiles,
		SafetyCheckpointID: safety.ID,
		WorkspaceRoot:      canonicalRoot,
		Tainted:            chk.Tainted,
	}, nil
}

func applyTreeDelta(ctx context.Context, root *os.Root, shadowRepo string, entries []treeDiffEntry) (restoredFiles, deletedFiles []string, err error) {
	restoredFiles = make([]string, 0)
	deletedFiles = make([]string, 0)

	for i := range entries {
		e := &entries[i]
		if e.status != "D" || isGitInternalPath(e.path) {
			continue
		}
		if err := ValidateRelative(e.path); err != nil {
			return nil, nil, err
		}
		if err := root.Remove(e.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("workspace: remove post-checkpoint file %q: %w", filepath.Base(e.path), err)
		}
		pruneEmptyDirsInRoot(root, filepath.ToSlash(filepath.Dir(e.path)))
		deletedFiles = append(deletedFiles, e.path)
	}

	for i := range entries {
		e := &entries[i]
		if e.status == "D" || isGitInternalPath(e.path) {
			continue
		}
		if err := ValidateRelative(e.path); err != nil {
			return nil, nil, err
		}
		switch e.status {
		case "A", "M", "T":
			if !isHex40(e.dstOID) {
				return nil, nil, fault.New(ErrorCodeCheckpointCorrupt, "invalid checkpoint blob oid")
			}
			blob, blobErr := runGitDirBytes(ctx, shadowRepo, defaultWorktreeTimeout, "cat-file", "blob", e.dstOID)
			if blobErr != nil {
				return nil, nil, fmt.Errorf("workspace: read checkpoint blob: %w", blobErr)
			}
			perm := os.FileMode(0o600)
			if e.dstMode == "100755" {
				perm = 0o700
			}
			if err := writeFileAtomicInRoot(root, e.path, blob, perm); err != nil {
				return nil, nil, fmt.Errorf("workspace: restore file %q: %w", filepath.Base(e.path), err)
			}
			restoredFiles = append(restoredFiles, e.path)
		}
	}
	return restoredFiles, deletedFiles, nil
}

func (m *CheckpointManager) rollbackRestore(ctx context.Context, root *os.Root, canonicalRoot, shadowRepo, safetyTreeOID string) {
	cleanCtx := context.WithoutCancel(ctx)
	tmpID, err := newCheckpointID()
	if err != nil {
		return
	}
	tmpRef := checkpointTempRefPrefix + tmpID
	defer func() {
		_, _ = runGitDirHelper(cleanCtx, shadowRepo, defaultInspectTimeout, "update-ref", "-d", tmpRef)
	}()
	partialSnap, err := m.snapshotToShadow(cleanCtx, canonicalRoot, shadowRepo, tmpRef)
	if err != nil {
		return
	}
	rbEntries, err := diffTrees(cleanCtx, shadowRepo, partialSnap.treeOID, safetyTreeOID)
	if err != nil {
		return
	}
	_, _, _ = applyTreeDelta(cleanCtx, root, shadowRepo, rbEntries)
}

func (m *CheckpointManager) validateCheckpointStorage(shadowRepo, treeOID string) error {
	if !isHex40(treeOID) {
		return fault.New(ErrorCodeCheckpointCorrupt, "checkpoint tree oid is not a valid 40-hex hash")
	}
	trimmedRepo := strings.TrimSpace(shadowRepo)
	if trimmedRepo == "" || !filepath.IsAbs(trimmedRepo) {
		return fault.New(ErrorCodeCheckpointCorrupt, "checkpoint shadow repo path is invalid")
	}
	checkpointsBase := filepath.Join(m.dataRoot, "checkpoints")
	canonicalBase, err := filepath.EvalSymlinks(checkpointsBase)
	if err != nil {
		canonicalBase = filepath.Clean(checkpointsBase)
	}
	canonicalRepo, err := filepath.EvalSymlinks(filepath.Clean(trimmedRepo))
	if err != nil {
		return fault.Wrap(ErrorCodeCheckpointCorrupt, "checkpoint shadow repo could not be resolved", err)
	}
	rel, err := filepath.Rel(canonicalBase, canonicalRepo)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fault.New(ErrorCodeCheckpointCorrupt, "checkpoint shadow repo escapes data root")
	}
	return nil
}

func isHex40(v string) bool {
	if len(v) != 40 {
		return false
	}
	for i := range len(v) {
		c := v[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (m *CheckpointManager) reconcileTaintAfterRestore(ctx context.Context, chk *Checkpoint, restoredFiles, deletedFiles []string) {
	if m.tracker == nil {
		return
	}
	if chk.Tainted {
		if store := m.tracker.Store(); store != nil {
			_, _ = store.RecordWorkspaceWide(ctx, "checkpoint_restore", chk.SessionID)
		}
		return
	}
	has, err := m.tracker.HasRecords(ctx)
	if err != nil || !has {
		return
	}
	store := m.tracker.Store()
	if store == nil {
		return
	}
	for _, rel := range deletedFiles {
		_, _ = store.ClearPath(ctx, rel)
	}
	for _, rel := range restoredFiles {
		_ = m.tracker.OnWriteFile(ctx, rel, false, "", chk.SessionID, false)
	}
}

func (m *CheckpointManager) getPreTurn(ctx context.Context, sessionID, turnID, folderID string) (Checkpoint, bool, error) {
	row := sqlite.Conn(ctx, m.db).QueryRowContext(ctx,
		`SELECT id, session_id, turn_id, event_sequence, kind, workspace_root, project_id, folder_id, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, skipped_symlinks, tainted, label, pinned_until, created_at
		FROM workspace_checkpoint
		WHERE session_id = ? AND turn_id = ? AND folder_id = ? AND kind = 'pre_turn'`,
		sessionID,
		turnID,
		folderID,
	)
	chk, err := scanCheckpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, false, nil
	}
	if err != nil {
		return Checkpoint{}, false, err
	}
	return chk, true, nil
}

type retentionCandidateRow struct {
	id          string
	shadowRepo  string
	createdAt   time.Time
	pinnedUntil time.Time
}

func (m *CheckpointManager) loadRetentionCandidates(ctx context.Context, sessionID string) []retentionCandidateRow {
	rows, err := sqlite.Conn(ctx, m.db).QueryContext(ctx,
		`SELECT id, shadow_repo, created_at, pinned_until FROM workspace_checkpoint
		WHERE session_id = ?
		ORDER BY created_at DESC, id DESC`,
		sessionID,
	)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var candidates []retentionCandidateRow
	for rows.Next() {
		var id, shadowRepo, createdRaw, pinnedRaw string
		if scanErr := rows.Scan(&id, &shadowRepo, &createdRaw, &pinnedRaw); scanErr != nil {
			continue
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			continue
		}
		var pinnedUntil time.Time
		if strings.TrimSpace(pinnedRaw) != "" {
			if parsedPin, pinErr := time.Parse(time.RFC3339Nano, pinnedRaw); pinErr == nil {
				pinnedUntil = parsedPin.UTC()
			}
		}
		candidates = append(candidates, retentionCandidateRow{
			id:          id,
			shadowRepo:  shadowRepo,
			createdAt:   createdAt.UTC(),
			pinnedUntil: pinnedUntil,
		})
	}
	_ = rows.Err()
	return candidates
}

func (m *CheckpointManager) enforceRetention(ctx context.Context, sessionID string, now time.Time) {
	cutoff := now.Add(-time.Duration(m.cfg.Retention)).UTC()
	candidates := m.loadRetentionCandidates(ctx, sessionID)

	var toDelete []retentionCandidateRow
	unpinnedSeen := 0
	for _, c := range candidates {
		if !c.pinnedUntil.IsZero() && c.pinnedUntil.After(now.UTC()) {
			continue
		}
		unpinnedSeen++
		if unpinnedSeen > m.cfg.MaxPerSession || c.createdAt.Before(cutoff) {
			toDelete = append(toDelete, c)
		}
	}

	for _, p := range toDelete {
		_, _ = sqlite.Conn(ctx, m.db).ExecContext(ctx, `DELETE FROM workspace_checkpoint WHERE id = ?`, p.id)
		if m.validateCheckpointStorage(p.shadowRepo, strings.Repeat("0", 40)) == nil {
			_, _ = runGitDirHelper(ctx, p.shadowRepo, defaultInspectTimeout, "update-ref", "-d", checkpointRefPrefix+p.id)
		}
	}
}

func (m *CheckpointManager) ensureShadowRepo(ctx context.Context, canonicalRoot string) (string, error) {
	sum := sha256.Sum256([]byte(canonicalRoot))
	repoName := hex.EncodeToString(sum[:8]) + ".git"
	checkpointsDir := filepath.Join(m.dataRoot, "checkpoints")
	if err := os.MkdirAll(checkpointsDir, 0o700); err != nil {
		return "", fmt.Errorf("workspace: create checkpoints dir: %w", err)
	}
	shadowRepo := filepath.Join(checkpointsDir, repoName)
	headPath := filepath.Join(shadowRepo, "HEAD")
	if _, err := os.Stat(headPath); err == nil {
		return shadowRepo, nil
	}
	if err := os.MkdirAll(shadowRepo, 0o700); err != nil {
		return "", fmt.Errorf("workspace: create shadow repo dir: %w", err)
	}
	if _, err := runGitDirHelper(ctx, shadowRepo, defaultWorktreeTimeout, "init", "--bare"); err != nil {
		return "", fmt.Errorf("workspace: init shadow repo: %w", err)
	}
	return shadowRepo, nil
}

type snapshotStats struct {
	treeOID           string
	fileCount         int
	byteSize          int64
	skippedLargeFiles int
	skippedSymlinks   int
}

func (m *CheckpointManager) snapshotToShadow(ctx context.Context, canonicalRoot, shadowRepo, refName string) (snapshotStats, error) {
	root, err := os.OpenRoot(canonicalRoot)
	if err != nil {
		return snapshotStats{}, fmt.Errorf("workspace: open root: %w", err)
	}
	defer func() { _ = root.Close() }()

	runCtx, cancel := context.WithTimeout(ctx, defaultWorktreeTimeout)
	defer cancel()

	cmd := newGitFastImportCmd(runCtx, shadowRepo)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return snapshotStats{}, fmt.Errorf("workspace: fast-import stdin: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return snapshotStats{}, fmt.Errorf("workspace: start fast-import: %w", err)
	}

	bw := bufio.NewWriterSize(stdin, 64<<10)
	nowUnix := m.clock().UTC().Unix()
	var writeErr error
	if _, err := fmt.Fprintf(bw, "commit %s\ncommitter Aura Checkpoint <checkpoint@aura.local> %d +0000\ndata 0\n\ndeleteall\n", refName, nowUnix); err != nil {
		writeErr = err
	}

	var stats snapshotStats
	if writeErr == nil {
		writeErr = m.walkAndEmit(ctx, root, ".", NewIgnoreStack(), bw, &stats)
	}
	if writeErr == nil {
		if _, err := bw.WriteString("done\n"); err != nil {
			writeErr = err
		}
	}
	if writeErr == nil {
		writeErr = bw.Flush()
	}
	closeErr := stdin.Close()
	waitErr := cmd.Wait()
	if writeErr != nil {
		return snapshotStats{}, writeErr
	}
	if closeErr != nil {
		return snapshotStats{}, closeErr
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return snapshotStats{}, fmt.Errorf("workspace: fast-import failed: %w: %s", waitErr, truncateUTF8(msg, 256))
		}
		return snapshotStats{}, fmt.Errorf("workspace: fast-import failed: %w", waitErr)
	}

	treeRaw, err := runGitDirHelper(ctx, shadowRepo, defaultInspectTimeout, "rev-parse", "--verify", refName+"^{tree}")
	if err != nil {
		return snapshotStats{}, fmt.Errorf("workspace: resolve snapshot tree: %w", err)
	}
	treeOID := strings.TrimSpace(treeRaw)
	if len(treeOID) != 40 {
		return snapshotStats{}, fault.New(ErrorCodeCheckpointCorrupt, "invalid snapshot tree oid")
	}
	stats.treeOID = treeOID
	return stats, nil
}

func (m *CheckpointManager) walkAndEmit(
	ctx context.Context,
	root *os.Root,
	relDir string,
	ig *IgnoreStack,
	bw *bufio.Writer,
	stats *snapshotStats,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), relDir)
	if err != nil {
		return fmt.Errorf("workspace: read directory: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	ig = pushRootGitignore(root, relDir, ig)

	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" {
			continue
		}
		relPath := name
		if relDir != "." {
			relPath = relDir + "/" + name
		}
		if entry.Type()&os.ModeSymlink != 0 {
			stats.skippedSymlinks++
			continue
		}
		if entry.IsDir() {
			if ig.IsIgnored(relPath, true) {
				continue
			}
			if err := m.walkAndEmit(ctx, root, relPath, ig, bw, stats); err != nil {
				return err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if ig.IsIgnored(relPath, false) {
			continue
		}
		if stats.fileCount >= m.cfg.MaxFiles {
			stats.skippedLargeFiles++
			continue
		}
		if err := m.emitFile(root, relPath, bw, stats); err != nil {
			return err
		}
	}
	return nil
}

func readRegularFileForCheckpoint(root *os.Root, relPath string, maxFileBytes, remainingBytes int64) (data []byte, mode string, skippedLarge, ok bool) {
	f, err := root.Open(relPath)
	if err != nil {
		return nil, "", false, false
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, "", false, false
	}
	if info.Size() > maxFileBytes || remainingBytes < info.Size() {
		_ = f.Close()
		return nil, "", true, false
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	_ = f.Close()
	if readErr != nil {
		return nil, "", false, false
	}
	if int64(len(raw)) > maxFileBytes || remainingBytes < int64(len(raw)) {
		return nil, "", true, false
	}
	fileMode := "100644"
	if info.Mode()&0o111 != 0 {
		fileMode = "100755"
	}
	return raw, fileMode, false, true
}

func (m *CheckpointManager) emitFile(root *os.Root, relPath string, bw *bufio.Writer, stats *snapshotStats) error {
	data, mode, skippedLarge, ok := readRegularFileForCheckpoint(root, relPath, m.cfg.MaxFileBytes, m.cfg.MaxSnapshotBytes-stats.byteSize)
	if skippedLarge {
		stats.skippedLargeFiles++
		return nil
	}
	if !ok {
		return nil
	}
	if _, err := fmt.Fprintf(bw, "M %s inline %s\ndata %d\n", mode, quoteFastImportPath(relPath), len(data)); err != nil {
		return err
	}
	if _, err := bw.Write(data); err != nil {
		return err
	}
	if err := bw.WriteByte('\n'); err != nil {
		return err
	}
	stats.fileCount++
	stats.byteSize += int64(len(data))
	return nil
}

func pushRootGitignore(root *os.Root, relDir string, ig *IgnoreStack) *IgnoreStack {
	giRel := ".gitignore"
	if relDir != "." {
		giRel = relDir + "/.gitignore"
	}
	info, err := root.Lstat(giRel)
	if err != nil || !info.Mode().IsRegular() {
		return ig
	}
	f, err := root.Open(giRel)
	if err != nil {
		return ig
	}
	data, readErr := io.ReadAll(io.LimitReader(f, IgnoreMaxBytes))
	_ = f.Close()
	if readErr != nil || len(data) == 0 {
		return ig
	}
	return ig.Push(relDir, data)
}

func quoteFastImportPath(relPath string) string {
	needsQuote := strings.HasPrefix(relPath, `"`)
	if !needsQuote {
		for i := range len(relPath) {
			c := relPath[i]
			if c == '\n' || c == '\r' || c == '"' || c == '\\' {
				needsQuote = true
				break
			}
		}
	}
	if !needsQuote {
		return relPath
	}
	var b strings.Builder
	b.Grow(len(relPath) + 4)
	b.WriteByte('"')
	for i := range len(relPath) {
		switch relPath[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(relPath[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

type treeDiffEntry struct {
	srcMode string
	dstMode string
	srcOID  string
	dstOID  string
	status  string
	path    string
}

func diffTrees(ctx context.Context, shadowRepo, fromTree, toTree string) ([]treeDiffEntry, error) {
	raw, err := runGitDirBytes(ctx, shadowRepo, defaultWorktreeTimeout,
		"diff-tree", "-r", "--no-renames", "--raw", "-z", fromTree, toTree,
	)
	if err != nil {
		return nil, fmt.Errorf("workspace: diff checkpoint trees: %w", err)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	parts := bytes.Split(raw, []byte{0})
	out := make([]treeDiffEntry, 0, len(parts)/2)
	for i := 0; i+1 < len(parts); i += 2 {
		meta := strings.TrimPrefix(string(parts[i]), ":")
		if meta == "" {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			continue
		}
		out = append(out, treeDiffEntry{
			srcMode: fields[0],
			dstMode: fields[1],
			srcOID:  fields[2],
			dstOID:  fields[3],
			status:  fields[4],
			path:    string(parts[i+1]),
		})
	}
	return out, nil
}

func verifyShadowTree(ctx context.Context, shadowRepo, treeOID string) error {
	out, err := runGitDirHelper(ctx, shadowRepo, defaultInspectTimeout, "cat-file", "-t", treeOID)
	if err != nil || strings.TrimSpace(out) != "tree" {
		return fault.New(ErrorCodeCheckpointCorrupt, "checkpoint tree object is missing or corrupt")
	}
	return nil
}

func writeFileAtomicInRoot(root *os.Root, relPath string, data []byte, perm os.FileMode) error {
	dir := filepath.ToSlash(filepath.Dir(relPath))
	if dir != "." && dir != "" {
		if err := mkdirAllInRoot(root, dir); err != nil {
			return err
		}
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmpName := ".aura-restore-" + hex.EncodeToString(rnd[:])
	tmpPath := tmpName
	if dir != "." && dir != "" {
		tmpPath = dir + "/" + tmpName
	}
	f, err := root.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpPath)
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpPath)
		return err
	}
	if err := root.Rename(tmpPath, relPath); err != nil {
		_ = root.Remove(tmpPath)
		return err
	}
	syncDirInRoot(root, dir)
	return nil
}

func mkdirAllInRoot(root *os.Root, relDir string) error {
	clean := filepath.ToSlash(filepath.Clean(relDir))
	if clean == "." || clean == "" {
		return nil
	}
	parts := strings.Split(clean, "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		if err := root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func pruneEmptyDirsInRoot(root *os.Root, relDir string) {
	cur := filepath.ToSlash(filepath.Clean(relDir))
	for cur != "." && cur != "" && cur != "/" {
		if err := root.Remove(cur); err != nil {
			return
		}
		next := filepath.ToSlash(filepath.Dir(cur))
		if next == cur {
			return
		}
		cur = next
	}
}

func syncDirInRoot(root *os.Root, relDir string) {
	target := relDir
	if target == "" {
		target = "."
	}
	d, err := root.Open(target)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

func isGitInternalPath(relPath string) bool {
	clean := filepath.ToSlash(filepath.Clean(relPath))
	return clean == ".git" || strings.HasPrefix(clean, ".git/")
}

func canonicalWorkspaceDir(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return "", fault.New(ErrorCodeInvalidArgument, "workspace_root must be an absolute path")
	}
	clean := filepath.Clean(trimmed)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fault.Wrap(ErrorCodeInvalidArgument, "workspace_root could not be resolved", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fault.New(ErrorCodeInvalidArgument, "workspace_root must name an existing directory")
	}
	return resolved, nil
}

func readWorkspaceGitHead(ctx context.Context, canonicalRoot string) string {
	if _, err := os.Stat(filepath.Join(canonicalRoot, ".git")); err != nil {
		return ""
	}
	out, err := runGitHelper(ctx, canonicalRoot, defaultInspectTimeout, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(out)
	if len(head) != 40 {
		return ""
	}
	return head
}

func isValidCheckpointKind(kind CheckpointKind) bool {
	switch kind {
	case CheckpointKindPreTurn, CheckpointKindPreRewind, CheckpointKindPreHarvest:
		return true
	default:
		return false
	}
}

func newCheckpointID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("workspace: generate checkpoint id: %w", err)
	}
	return "chk_" + hex.EncodeToString(raw[:]), nil
}

func scanCheckpoint(s rowScanner) (Checkpoint, error) {
	var chk Checkpoint
	var seq int64
	var kind string
	var taintedInt int
	var pinnedRaw string
	var createdRaw string
	if err := s.Scan(
		&chk.ID,
		&chk.SessionID,
		&chk.TurnID,
		&seq,
		&kind,
		&chk.WorkspaceRoot,
		&chk.ProjectID,
		&chk.FolderID,
		&chk.ShadowRepo,
		&chk.TreeOID,
		&chk.GitHeadOID,
		&chk.FileCount,
		&chk.ByteSize,
		&chk.SkippedLargeFiles,
		&chk.SkippedSymlinks,
		&taintedInt,
		&chk.Label,
		&pinnedRaw,
		&createdRaw,
	); err != nil {
		return Checkpoint{}, err
	}
	if seq < 0 {
		return Checkpoint{}, fault.New(ErrorCodeCheckpointCorrupt, "negative checkpoint event_sequence")
	}
	chk.EventSequence = uint64(seq)
	chk.Kind = CheckpointKind(kind)
	chk.Tainted = taintedInt != 0
	if strings.TrimSpace(pinnedRaw) != "" {
		pinnedTS, pinErr := time.Parse(time.RFC3339Nano, pinnedRaw)
		if pinErr != nil {
			return Checkpoint{}, fault.Wrap(ErrorCodeCheckpointCorrupt, "invalid checkpoint pinned_until timestamp", pinErr)
		}
		chk.PinnedUntil = pinnedTS.UTC()
	}
	ts, err := time.Parse(time.RFC3339Nano, createdRaw)
	if err != nil {
		return Checkpoint{}, fault.Wrap(ErrorCodeCheckpointCorrupt, "invalid checkpoint timestamp", err)
	}
	chk.CreatedAt = ts.UTC()
	return chk, nil
}
