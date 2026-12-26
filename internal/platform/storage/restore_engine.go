package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

var ErrNoRestorePending = errors.New("no restore pending")

type RestoreDiffCounts struct {
	Sessions          int `json:"sessions"`
	Messages          int `json:"messages"`
	Facts             int `json:"facts"`
	Notes             int `json:"notes"`
	Documents         int `json:"documents"`
	AutomationResults int `json:"automation_results"`
	SettingsRevisions int `json:"settings_revisions"`
}

type RestorePreview struct {
	BackupID              string               `json:"backup_id"`
	ManifestSHA256        string               `json:"manifest_sha256"`
	Usable                bool                 `json:"usable"`
	UnusableReason        string               `json:"unusable_reason,omitempty"`
	Missing               RestoreDiffCounts    `json:"missing"`
	ComesBack             RestoreDiffCounts    `json:"comes_back"`
	NotTaken              []ClampedSettingNote `json:"not_taken"`
	MissingKeys           []string             `json:"missing_keys"`
	AutomationsMayHaveRun []AutomationRunNote  `json:"automations_may_have_run"`
}

type ClampConfigFunc func(liveSnapshotJSON, backupSnapshotJSON string) (clampedSnapshotJSON string, notTaken []ClampedSettingNote, err error)

type RestoreEngineOptions struct {
	DataRoot            string
	BackupDir           string
	ArtifactRoot        string
	ConfigPath          string
	Migrations          []sqlite.Migration
	LiveKEKResolver     func() ([]byte, error)
	ExternalKEKResolver func() ([]byte, error)
	ClampConfig         ClampConfigFunc
	Now                 func() time.Time
	StopAfterPhase      RestorePhase
}

var vaultRefPattern = regexp.MustCompile(`vault://([A-Za-z0-9._-]+)`)

func PreviewBackupRestore(ctx context.Context, liveDB *sql.DB, backupDir, artifactRoot string, opts *RestoreEngineOptions) (RestorePreview, error) {
	if liveDB == nil {
		return RestorePreview{}, errNilArgument("live database handle")
	}
	if opts == nil {
		opts = &RestoreEngineOptions{}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	backupID := filepath.Base(backupDir)
	manifestSHA, _ := ManifestSHA256(backupDir)
	preview := RestorePreview{
		BackupID:              backupID,
		ManifestSHA256:        manifestSHA,
		NotTaken:              []ClampedSettingNote{},
		MissingKeys:           []string{},
		AutomationsMayHaveRun: []AutomationRunNote{},
	}

	report, vErr := VerifyBackupSet(ctx, backupDir, artifactRoot, VerifyBackupOptions{
		LiveDB:              liveDB,
		ExternalKEKResolver: opts.ExternalKEKResolver,
		AllowOfflineExtKEK:  opts.ExternalKEKResolver == nil,
		Now:                 nowFn,
	})
	if vErr != nil || report.Status != BackupVerificationOK {
		preview.Usable = false
		if report.FailureReason != "" {
			preview.UnusableReason = report.FailureReason
		} else if vErr != nil {
			preview.UnusableReason = vErr.Error()
		}
		return preview, nil
	}

	manifest, err := ReadBackupManifest(backupDir)
	if err != nil {
		preview.Usable = false
		preview.UnusableReason = err.Error()
		return preview, nil
	}
	liveIntegrity, err := sqlite.VerifyIntegrity(ctx, liveDB)
	if err == nil && report.SchemaVersion > liveIntegrity.SchemaVersion && len(opts.Migrations) == 0 {
		preview.Usable = false
		preview.UnusableReason = "Update Aura first"
		return preview, nil
	}
	if len(opts.Migrations) > 0 {
		latest := opts.Migrations[len(opts.Migrations)-1].Version
		if report.SchemaVersion > latest {
			preview.Usable = false
			preview.UnusableReason = "Update Aura first"
			return preview, nil
		}
	}

	backupDBPath := filepath.Join(backupDir, backupDatabaseFilename)
	backupDB, err := sqlite.OpenReadOnly(ctx, backupDBPath)
	if err != nil {
		return RestorePreview{}, backupFail("open backup database for preview", err, backupDBPath)
	}
	defer func() { _ = backupDB.Close() }()

	preview.Usable = true
	preview.Missing, preview.ComesBack, err = diffLiveAndBackup(ctx, liveDB, backupDB)
	if err != nil {
		return RestorePreview{}, err
	}

	liveSnap := activeConfigSnapshotJSON(ctx, liveDB)
	backupSnap := activeConfigSnapshotJSON(ctx, backupDB)
	clampedSnap := backupSnap
	if opts.ClampConfig != nil && backupSnap != "" {
		cs, notes, clampErr := opts.ClampConfig(liveSnap, backupSnap)
		if clampErr == nil {
			clampedSnap = cs
			if notes != nil {
				preview.NotTaken = notes
			}
		}
	}

	missingKeys, err := computeMissingKeys(ctx, liveDB, backupDB, backupDir, &manifest, clampedSnap, opts.LiveKEKResolver, opts.ExternalKEKResolver)
	if err != nil {
		return RestorePreview{}, err
	}
	if missingKeys != nil {
		preview.MissingKeys = missingKeys
	}

	automations, err := findAutomationsBetween(ctx, backupDB, liveDB, manifest.CreatedAt, nowFn().UTC())
	if err != nil {
		return RestorePreview{}, err
	}
	if automations != nil {
		preview.AutomationsMayHaveRun = automations
	}
	return preview, nil
}

func ExecuteOrResumeRestore(ctx context.Context, opts *RestoreEngineOptions) (*RestoreState, error) {
	if opts == nil {
		return nil, errNilArgument("restore engine options")
	}
	if strings.TrimSpace(opts.DataRoot) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "data root is required")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	backupRoot := opts.BackupDir
	if strings.TrimSpace(backupRoot) == "" {
		backupRoot = filepath.Join(opts.DataRoot, DefaultBackupDirName)
	}
	artifactRoot := opts.ArtifactRoot
	if strings.TrimSpace(artifactRoot) == "" {
		artifactRoot = opts.DataRoot
	}

	state, stateErr := ReadRestoreState(opts.DataRoot)
	req, reqErr := ReadRestoreRequest(opts.DataRoot)

	if errors.Is(stateErr, os.ErrNotExist) && errors.Is(reqErr, os.ErrNotExist) {
		return nil, ErrNoRestorePending
	}
	if stateErr != nil && !errors.Is(stateErr, os.ErrNotExist) {
		return nil, stateErr
	}

	switch {
	case state != nil && state.Phase.IsActive():
		switch state.Phase {
		case PhaseStaged:
			_ = os.Remove(filepath.Join(opts.DataRoot, backupDatabaseFilename+".next"))
			_ = removeWALSidecars(filepath.Join(opts.DataRoot, backupDatabaseFilename+".next"))
			if req == nil {
				state.Phase = PhaseFailed
				state.Error = "interrupted during staging before merge"
				_ = WriteRestoreState(opts.DataRoot, state)
				return state, nil
			}
		case PhaseMergedVerified:
			nextPath := filepath.Join(opts.DataRoot, backupDatabaseFilename+".next")
			if _, err := os.Stat(nextPath); err != nil {
				if req == nil {
					state.Phase = PhaseFailed
					state.Error = "staged database missing on resume"
					_ = WriteRestoreState(opts.DataRoot, state)
					return state, nil
				}
				state = nil
			}
		case PhaseSwappingDB, PhaseSwappingFiles:
		case PhaseBootVerifying:
			state.BootAttempts++
			if state.BootAttempts > 2 {
				return RevertRestoreInProcess(ctx, opts, state, "restored server failed to become ready twice")
			}
			if err := WriteRestoreState(opts.DataRoot, state); err != nil {
				return nil, err
			}
			return state, nil
		case PhaseRevertingToBefore:
			return RevertRestoreInProcess(ctx, opts, state, state.Error)
		case PhaseDone, PhaseReverted, PhaseFailed:
		}
	case req != nil:
		state = nil
	default:
		return state, nil
	}

	if state == nil {
		if req == nil {
			return nil, ErrNoRestorePending
		}
		state = &RestoreState{
			Phase:          PhaseStaged,
			BackupID:       req.BackupID,
			ManifestSHA256: req.ManifestSHA256,
			BeforeBackupID: req.BeforeBackupID,
			Mode:           req.Mode,
			BootAttempts:   0,
		}
		if state.Mode == "" {
			state.Mode = RestoreModeInPlace
		}
		if err := WriteRestoreState(opts.DataRoot, state); err != nil {
			return nil, err
		}
	}

	targetBackupDir := resolveBackupTargetDir(backupRoot, state.BackupID)
	liveDBPath := filepath.Join(opts.DataRoot, backupDatabaseFilename)
	nextDBPath := liveDBPath + ".next"
	prevDBPath := liveDBPath + ".prev"

	if state.Phase == PhaseStaged {
		if err := stageAndMergeRestore(ctx, opts, state, targetBackupDir, backupRoot, artifactRoot, liveDBPath, nextDBPath, nowFn); err != nil {
			_ = os.Remove(nextDBPath)
			_ = removeWALSidecars(nextDBPath)
			state.Phase = PhaseFailed
			state.Error = err.Error()
			_ = WriteRestoreState(opts.DataRoot, state)
			_ = RemoveRestoreRequest(opts.DataRoot)
			return state, err
		}
		if opts.StopAfterPhase == PhaseStaged {
			return state, nil
		}
		state.Phase = PhaseMergedVerified
		if err := WriteRestoreState(opts.DataRoot, state); err != nil {
			return nil, err
		}
		if opts.StopAfterPhase == PhaseMergedVerified {
			return state, nil
		}
	}

	if state.Phase == PhaseMergedVerified {
		state.Phase = PhaseSwappingDB
		if err := WriteRestoreState(opts.DataRoot, state); err != nil {
			return nil, err
		}
		if opts.StopAfterPhase == PhaseSwappingDB {
			return state, nil
		}
	}

	if state.Phase == PhaseSwappingDB {
		if err := performAtomicDBSwap(ctx, liveDBPath, prevDBPath, nextDBPath); err != nil {
			return state, err
		}
		state.Phase = PhaseSwappingFiles
		if err := WriteRestoreState(opts.DataRoot, state); err != nil {
			return nil, err
		}
		if opts.StopAfterPhase == PhaseSwappingFiles {
			return state, nil
		}
	}

	if state.Phase == PhaseSwappingFiles {
		if err := swapRestoreSidecarFiles(ctx, opts, state, targetBackupDir, liveDBPath); err != nil {
			return state, err
		}
		state.Phase = PhaseBootVerifying
		state.BootAttempts = 1
		if err := WriteRestoreState(opts.DataRoot, state); err != nil {
			return nil, err
		}
		if opts.StopAfterPhase == PhaseBootVerifying {
			return state, nil
		}
	}

	return state, nil
}

func MarkRestoreBootVerified(dataRoot string) (*RestoreState, error) {
	st, err := ReadRestoreState(dataRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoRestorePending
		}
		return nil, err
	}
	if st.Phase != PhaseBootVerifying {
		return st, nil
	}
	prevDBPath := filepath.Join(dataRoot, backupDatabaseFilename+".prev")
	_ = os.Remove(prevDBPath)
	_ = removeWALSidecars(prevDBPath)
	_ = RemoveRestoreRequest(dataRoot)

	now := time.Now().UTC()
	st.Phase = PhaseDone
	st.CompletedAt = &now
	if err := WriteRestoreState(dataRoot, st); err != nil {
		return nil, err
	}
	return st, nil
}

func RevertRestoreInProcess(ctx context.Context, opts *RestoreEngineOptions, state *RestoreState, reason string) (*RestoreState, error) {
	if opts == nil || strings.TrimSpace(opts.DataRoot) == "" {
		return nil, errNilArgument("restore engine options")
	}
	if state == nil {
		var err error
		state, err = ReadRestoreState(opts.DataRoot)
		if err != nil {
			return nil, err
		}
	}
	state.Phase = PhaseRevertingToBefore
	state.Error = reason
	if err := WriteRestoreState(opts.DataRoot, state); err != nil {
		return nil, err
	}

	liveDBPath := filepath.Join(opts.DataRoot, backupDatabaseFilename)
	prevDBPath := liveDBPath + ".prev"
	backupRoot := opts.BackupDir
	if strings.TrimSpace(backupRoot) == "" {
		backupRoot = filepath.Join(opts.DataRoot, DefaultBackupDirName)
	}
	revertSrc := prevDBPath
	if _, err := os.Stat(revertSrc); err != nil {
		if state.BeforeBackupID != "" {
			candidate := filepath.Join(resolveBackupTargetDir(backupRoot, state.BeforeBackupID), backupDatabaseFilename)
			if _, cErr := os.Stat(candidate); cErr == nil {
				revertSrc = candidate
			}
		}
	}

	if _, err := os.Stat(revertSrc); err != nil {
		state.Phase = PhaseFailed
		state.Error = "revert source database not found: " + reason
		_ = WriteRestoreState(opts.DataRoot, state)
		_ = RemoveRestoreRequest(opts.DataRoot)
		return state, Errorf(ErrorCodeRestoreFailed, "%s", state.Error)
	}

	revertNext := liveDBPath + ".revert"
	if err := copyFileSynced(ctx, revertSrc, revertNext); err != nil {
		return state, err
	}
	db, openErr := sqlite.Open(ctx, revertNext, sqlite.Options{MaxOpenConnections: 1})
	if openErr != nil {
		_ = os.Remove(revertNext)
		return state, backupFail("open revert database", openErr, revertNext)
	}
	nextEpoch := max(state.DataEpochAfter+1, state.DataEpochBefore+1)
	if cur, gErr := GetDataEpoch(ctx, db); gErr == nil && cur >= nextEpoch {
		nextEpoch = cur + 1
	}
	if setErr := SetDataEpoch(ctx, db, nextEpoch); setErr != nil {
		_ = db.Close()
		_ = os.Remove(revertNext)
		return state, setErr
	}
	if _, cpErr := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); cpErr != nil {
		_ = db.Close()
		_ = os.Remove(revertNext)
		return state, classify(cpErr)
	}
	if closeErr := db.Close(); closeErr != nil {
		_ = os.Remove(revertNext)
		return state, closeErr
	}
	state.DataEpochAfter = nextEpoch
	if err := removeWALSidecars(revertNext); err != nil {
		return state, err
	}
	if err := syncPath(revertNext); err != nil {
		return state, backupFail("fsync revert database", err, revertNext)
	}

	if _, err := os.Stat(liveDBPath); err == nil {
		if liveDB, liveOpenErr := sqlite.Open(ctx, liveDBPath, sqlite.Options{MaxOpenConnections: 1}); liveOpenErr == nil {
			_, cpErr := liveDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
			closeErr := liveDB.Close()
			if cpErr != nil {
				return state, classify(cpErr)
			}
			if closeErr != nil {
				return state, closeErr
			}
		}
	}
	if err := removeWALSidecars(liveDBPath); err != nil {
		return state, err
	}
	if err := os.Rename(revertNext, liveDBPath); err != nil {
		return state, backupFail("rename revert database into place", err, revertNext, liveDBPath)
	}
	if err := removeWALSidecars(liveDBPath); err != nil {
		return state, err
	}
	_ = os.Remove(prevDBPath)
	_ = removeWALSidecars(prevDBPath)
	if state.BeforeBackupID != "" {
		beforeConfigDir := filepath.Join(resolveBackupTargetDir(backupRoot, state.BeforeBackupID), backupConfigSubdir)
		if err := restoreSidecarFilesFromBackupConfigDir(beforeConfigDir, opts.DataRoot); err != nil {
			return state, err
		}
	}
	if err := syncPath(opts.DataRoot); err != nil {
		return state, err
	}

	now := time.Now().UTC()
	state.Phase = PhaseReverted
	state.CompletedAt = &now
	_ = RemoveRestoreRequest(opts.DataRoot)
	if err := WriteRestoreState(opts.DataRoot, state); err != nil {
		return nil, err
	}
	return state, nil
}

func resolveBackupTargetDir(backupRoot, backupID string) string {
	if filepath.IsAbs(backupID) {
		return backupID
	}
	return filepath.Join(backupRoot, filepath.Base(backupID))
}

func stageAndMergeRestore(
	ctx context.Context,
	opts *RestoreEngineOptions,
	state *RestoreState,
	targetBackupDir, backupRoot, artifactRoot, liveDBPath, nextDBPath string,
	nowFn func() time.Time,
) error {
	var liveDB *sql.DB
	liveExists := false
	if _, err := os.Stat(liveDBPath); err == nil {
		liveExists = true
		var openErr error
		liveDB, openErr = sqlite.OpenReadOnly(ctx, liveDBPath)
		if openErr != nil {
			return backupFail("open live database for restore merge", openErr, liveDBPath)
		}
		defer func() { _ = liveDB.Close() }()
	}

	report, err := VerifyBackupSet(ctx, targetBackupDir, artifactRoot, VerifyBackupOptions{
		LiveDB:              liveDB,
		ExternalKEKResolver: opts.ExternalKEKResolver,
		AllowOfflineExtKEK:  opts.ExternalKEKResolver == nil,
		Now:                 nowFn,
	})
	if err != nil {
		return err
	}
	if report.Status != BackupVerificationOK {
		return Errorf(ErrorCodeBackupDamaged, "target backup is damaged: %s", report.FailureReason)
	}
	if state.ManifestSHA256 != "" {
		actualHash, hErr := ManifestSHA256(targetBackupDir)
		if hErr != nil || !strings.EqualFold(actualHash, state.ManifestSHA256) {
			return Errorf(ErrorCodeBackupDamaged, "target backup manifest digest changed before restore")
		}
	}

	if state.BeforeBackupID != "" {
		beforeDir := resolveBackupTargetDir(backupRoot, state.BeforeBackupID)
		bReport, bErr := VerifyBackupSet(ctx, beforeDir, artifactRoot, VerifyBackupOptions{
			LiveDB:              liveDB,
			ExternalKEKResolver: opts.ExternalKEKResolver,
			AllowOfflineExtKEK:  opts.ExternalKEKResolver == nil,
			Now:                 nowFn,
		})
		if bErr != nil || bReport.Status != BackupVerificationOK {
			return Errorf(ErrorCodeBackupDamaged, "safety backup before_going_back failed verification")
		}
	}

	if len(opts.Migrations) > 0 {
		latest := opts.Migrations[len(opts.Migrations)-1].Version
		if report.SchemaVersion > latest {
			return Errorf(ErrorCodeSchemaNewer, "Update Aura first: backup schema version %d is newer than supported %d", report.SchemaVersion, latest)
		}
	}

	_ = os.Remove(nextDBPath)
	_ = removeWALSidecars(nextDBPath)
	srcDB := filepath.Join(targetBackupDir, backupDatabaseFilename)
	if err := copyFileSynced(ctx, srcDB, nextDBPath); err != nil {
		return err
	}

	nextDB, err := sqlite.Open(ctx, nextDBPath, sqlite.Options{MaxOpenConnections: 1})
	if err != nil {
		return backupFail("open staged database", err, nextDBPath)
	}
	defer func() {
		if nextDB != nil {
			_ = nextDB.Close()
		}
	}()

	if len(opts.Migrations) > 0 {
		applied, latest, verErr := sqlite.SchemaVersions(ctx, nextDB, opts.Migrations)
		if verErr != nil {
			return verErr
		}
		if applied > latest {
			return Errorf(ErrorCodeSchemaNewer, "Update Aura first: backup schema version %d exceeds supported %d", applied, latest)
		}
		if applied < latest {
			if err := migrateStagedRestoreDB(ctx, nextDB, opts.Migrations); err != nil {
				return err
			}
		}
	}

	var curEpoch int64
	if liveDB != nil {
		curEpoch, _ = GetDataEpoch(ctx, liveDB)
	} else {
		curEpoch, _ = GetDataEpoch(ctx, nextDB)
	}
	if curEpoch < 1 {
		curEpoch = 1
	}
	state.DataEpochBefore = curEpoch

	manifest, _ := ReadBackupManifest(targetBackupDir)
	now := nowFn().UTC()

	if state.Mode != RestoreModeExact && liveExists && liveDB != nil {
		backupConfigSnap := activeConfigSnapshotJSON(ctx, nextDB)
		liveConfigSnap := activeConfigSnapshotJSON(ctx, liveDB)

		if err := mergeLiveGroupsIntoStaged(ctx, liveDB, nextDB); err != nil {
			return err
		}
		if err := clearAndFinalizeWaitingAndComputed(ctx, nextDB, now); err != nil {
			return err
		}
		if err := resolveCrossGroupForeignKeys(ctx, nextDB, now); err != nil {
			return err
		}
		if err := replayLiveTombstones(ctx, nextDB, now); err != nil {
			return err
		}
		if err := rebuildFTSTables(ctx, nextDB); err != nil {
			return err
		}
		if err := resetRestoredAutomationSchedules(ctx, nextDB, now); err != nil {
			return err
		}

		clampedSnap := backupConfigSnap
		if opts.ClampConfig != nil && backupConfigSnap != "" {
			cs, notes, cErr := opts.ClampConfig(liveConfigSnap, backupConfigSnap)
			if cErr != nil {
				return cErr
			}
			clampedSnap = cs
			state.NotTaken = notes
		}
		if clampedSnap != "" {
			if err := appendClampedConfigRevision(ctx, nextDB, clampedSnap, state.BackupID, now); err != nil {
				return err
			}
		}

		backupReadDB, bOpenErr := sqlite.OpenReadOnly(ctx, srcDB)
		if bOpenErr != nil {
			return bOpenErr
		}
		missingKeys, reErr := selectivelyReimportVaultSecrets(ctx, nextDB, backupReadDB, targetBackupDir, &manifest, clampedSnap, opts.LiveKEKResolver, opts.ExternalKEKResolver, now)
		if reErr != nil {
			_ = backupReadDB.Close()
			return reErr
		}
		automations, autoErr := findAutomationsBetween(ctx, backupReadDB, liveDB, manifest.CreatedAt, now)
		_ = backupReadDB.Close()
		if autoErr != nil {
			return autoErr
		}
		state.MissingKeys = missingKeys
		state.AutomationsMayHaveRun = automations
	}

	nextEpoch := curEpoch + 1
	if err := SetDataEpoch(ctx, nextDB, nextEpoch); err != nil {
		return err
	}
	state.DataEpochAfter = nextEpoch

	integrity, err := sqlite.VerifyIntegrity(ctx, nextDB)
	if err != nil {
		return err
	}
	if !integrity.IntegrityOK {
		return Errorf(ErrorCodeRestoreFailed, "staged restored database failed PRAGMA quick_check")
	}
	if !integrity.ForeignKeysOK {
		return Errorf(ErrorCodeRestoreFailed, "staged restored database failed PRAGMA foreign_key_check (%d violations)", integrity.ForeignKeyRows)
	}

	if _, err := nextDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return classify(err)
	}
	if err := nextDB.Close(); err != nil {
		return err
	}
	nextDB = nil
	if err := removeWALSidecars(nextDBPath); err != nil {
		return err
	}
	return syncPath(nextDBPath)
}

func mergeLiveGroupsIntoStaged(ctx context.Context, liveDB, nextDB *sql.DB) error {
	if _, err := nextDB.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return classify(err)
	}
	defer func() {
		_, _ = nextDB.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
	}()

	for _, rule := range restoreTableRegistry {
		if !rule.Group.LiveWins() || rule.Table == "schema_migration" {
			continue
		}
		if !hasTable(ctx, liveDB, rule.Table) || !hasTable(ctx, nextDB, rule.Table) {
			continue
		}
		if err := copyTableRowsFromLiveToStaged(ctx, liveDB, nextDB, rule.Table); err != nil {
			return fmt.Errorf("merge live table %s: %w", rule.Table, err)
		}
	}
	return nil
}

func buildQuotedSQL(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p)
	}
	return b.String()
}

func copyTableRowsFromLiveToStaged(ctx context.Context, liveDB, nextDB *sql.DB, table string) error {
	liveCols, err := tableColumns(ctx, liveDB, table)
	if err != nil {
		return err
	}
	nextCols, err := tableColumns(ctx, nextDB, table)
	if err != nil {
		return err
	}
	nextColSet := make(map[string]struct{}, len(nextCols))
	for _, c := range nextCols {
		nextColSet[c] = struct{}{}
	}
	common := make([]string, 0, len(liveCols))
	for _, c := range liveCols {
		if _, ok := nextColSet[c]; ok {
			common = append(common, c)
		}
	}
	if len(common) == 0 {
		return nil
	}

	quotedCols := make([]string, len(common))
	placeholders := make([]string, len(common))
	for i, c := range common {
		quotedCols[i] = `"` + c + `"`
		placeholders[i] = "?"
	}
	colList := strings.Join(quotedCols, ", ")
	selectSQL := buildQuotedSQL("SELECT ", colList, ` FROM "`, table, `"`)
	insertSQL := buildQuotedSQL(`INSERT INTO "`, table, `" (`, colList, ") VALUES (", strings.Join(placeholders, ", "), ")")
	deleteSQL := buildQuotedSQL(`DELETE FROM "`, table, `"`)

	buffered, err := readTableRows(ctx, liveDB, selectSQL, len(common))
	if err != nil {
		return err
	}

	return sqlite.RunInTx(ctx, nextDB, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, nextDB)
		if _, err := conn.ExecContext(txCtx, deleteSQL); err != nil {
			return classify(err)
		}
		if len(buffered) == 0 {
			return nil
		}
		stmt, err := conn.PrepareContext(txCtx, insertSQL)
		if err != nil {
			return classify(err)
		}
		defer func() { _ = stmt.Close() }()
		for _, vals := range buffered {
			if _, err := stmt.ExecContext(txCtx, vals...); err != nil {
				return classify(err)
			}
		}
		return nil
	})
}

func readTableRows(ctx context.Context, db *sql.DB, query string, colCount int) ([][]any, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()

	var buffered [][]any
	for rows.Next() {
		vals := make([]any, colCount)
		ptrs := make([]any, colCount)
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, classify(err)
		}
		buffered = append(buffered, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return buffered, nil
}

func tableColumns(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, buildQuotedSQL(`PRAGMA table_info("`, table, `")`))
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return nil, classify(err)
		}
		cols = append(cols, name)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return cols, nil
}

func clearAndFinalizeWaitingAndComputed(ctx context.Context, db *sql.DB, now time.Time) error {
	nowStr := sqlite.FormatTime(now)
	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return classify(err)
	}
	defer func() {
		_, _ = db.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
	}()

	for _, rule := range restoreTableRegistry {
		if rule.Group != GroupWaitingClear && rule.Group != GroupComputed {
			continue
		}
		if isExternalContentFTSTable(rule.Table) {
			continue
		}
		if !hasTable(ctx, db, rule.Table) {
			continue
		}
		if _, err := db.ExecContext(ctx, buildQuotedSQL(`DELETE FROM "`, rule.Table, `"`)); err != nil {
			return fmt.Errorf("clear table %s: %w", rule.Table, classify(err))
		}
	}

	updates := []struct {
		table string
		query string
		args  []any
	}{
		{table: "durable_run", query: `UPDATE durable_run SET state = 'cancelled', cancel_requested = 1, detail = 'restored_from_backup', updated_at = ? WHERE state = 'running'`, args: []any{nowStr}},
		{table: "durable_wait", query: `DELETE FROM durable_wait`},
		{table: "durable_timer", query: `DELETE FROM durable_timer`},
		{table: "durable_signal", query: `DELETE FROM durable_signal`},
		{table: "durable_approval_card", query: `UPDATE durable_approval_card SET state = 'cancelled', resolved_at = ? WHERE state IN ('opening', 'pending')`, args: []any{nowStr}},
		{table: "pending_clarification", query: `UPDATE pending_clarification SET state = 'cancelled', resolved_at = ? WHERE state IN ('opening', 'pending')`, args: []any{nowStr}},
		{table: "child_run", query: `UPDATE child_run SET state = 'cancelled', completed_at = ?, updated_at = ? WHERE state IN ('queued', 'running')`, args: []any{nowStr, nowStr}},
		{table: "child_completion_outbox", query: `DELETE FROM child_completion_outbox WHERE delivered_at IS NULL`},
		{table: "exec_job", query: `UPDATE exec_job SET state = 'stopped', finished_at = ?, updated_at = ? WHERE state = 'running'`, args: []any{nowStr, nowStr}},
		{table: "exec_completion_outbox", query: `DELETE FROM exec_completion_outbox WHERE delivered_at IS NULL`},
		{table: "command_run", query: `UPDATE command_run SET state = 'cancelled', completed_at = ?, updated_at = ? WHERE state IN ('running', 'awaiting_clarification', 'awaiting_approval', 'verifying')`, args: []any{nowStr, nowStr}},
		{table: "command_run_step", query: `UPDATE command_run_step SET status = 'skipped', updated_at = ? WHERE status IN ('pending', 'in_progress')`, args: []any{nowStr}},
		{table: "command_run_worker", query: `UPDATE command_run_worker SET state = 'cancelled', completed_at = ?, updated_at = ? WHERE state NOT IN ('succeeded', 'failed', 'cancelled', 'interrupted')`, args: []any{nowStr, nowStr}},
		{table: "command_run_outbox", query: `DELETE FROM command_run_outbox WHERE delivered_at IS NULL`},
		{table: "workflow_run", query: `UPDATE workflow_run SET status = 'cancelled', updated_at = ? WHERE status IN ('queued', 'running', 'suspended')`, args: []any{nowStr}},
		{table: "workflow_step_run", query: `UPDATE workflow_step_run SET status = 'skipped', updated_at = ? WHERE status IN ('pending', 'ready', 'running')`, args: []any{nowStr}},
		{table: "workflow_correlation", query: `DELETE FROM workflow_correlation`},
		{table: "goal_run", query: `UPDATE goal_run SET status = 'cancelled', updated_at = ? WHERE status IN ('pending', 'running')`, args: []any{nowStr}},
		{table: "staff_clarification", query: `UPDATE staff_clarification SET state = 'cancelled', answer = NULL, answered_by = NULL, resolved_at = ? WHERE state = 'pending'`, args: []any{nowStr}},
		{table: "staff_group", query: `UPDATE staff_group SET state = 'cancelled', check_state = 'skipped', completed_at = ?, updated_at = ? WHERE state IN ('working', 'checking', 'paused_limit')`, args: []any{nowStr, nowStr}},
		{table: "staff_group_task", query: `UPDATE staff_group_task SET state = 'cancelled', updated_at = ? WHERE state IN ('waiting', 'starting', 'running', 'paused')`, args: []any{nowStr}},
		{table: "scheduled_occurrence", query: `UPDATE scheduled_occurrence SET state = 'cancelled', updated_at = ? WHERE state = 'fired'`, args: []any{nowStr}},
		{table: "proactive_trigger_handoff", query: `UPDATE proactive_trigger_handoff SET acked_at = ? WHERE acked_at = ''`, args: []any{nowStr}},
	}
	for _, u := range updates {
		if !hasTable(ctx, db, u.table) {
			continue
		}
		if _, err := db.ExecContext(ctx, u.query, u.args...); err != nil {
			return fmt.Errorf("finalize waiting table %s: %w", u.table, classify(err))
		}
	}
	return nil
}

func resolveCrossGroupForeignKeys(ctx context.Context, db *sql.DB, now time.Time) error {
	nowStr := sqlite.FormatTime(now)
	if hasTable(ctx, db, "effect_intent") && hasTable(ctx, db, "session") {
		var orphanCount int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM effect_intent WHERE session_id NOT IN (SELECT id FROM session)`).Scan(&orphanCount); err != nil {
			return classify(err)
		}
		if orphanCount > 0 {
			if _, err := db.ExecContext(ctx, `
				INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at, agent_id, origin)
				VALUES (?, 'system', '{"restored_orphan":true}', ?, ?, 'main', 'system')`,
				RestoredEffectsSessID, nowStr, nowStr,
			); err != nil {
				return classify(err)
			}
			if _, err := db.ExecContext(ctx, `
				UPDATE effect_intent
				SET session_id = ?
				WHERE session_id NOT IN (SELECT id FROM session)`,
				RestoredEffectsSessID,
			); err != nil {
				return classify(err)
			}
		}
	}
	if hasTable(ctx, db, "webhook_execution") && hasTable(ctx, db, "runtime_event") {
		if _, err := db.ExecContext(ctx, `
			UPDATE webhook_execution
			SET result_event_id = NULL
			WHERE result_event_id IS NOT NULL
			  AND result_event_id NOT IN (SELECT id FROM runtime_event)`,
		); err != nil {
			return classify(err)
		}
	}
	return nil
}

func querySingleStringColumn(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if scanErr := rows.Scan(&s); scanErr != nil {
			return nil, classify(scanErr)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return out, nil
}

type stringPair struct {
	a string
	b string
}

func queryStringPairColumn(ctx context.Context, db *sql.DB, query string, args ...any) ([]stringPair, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()
	var out []stringPair
	for rows.Next() {
		var p stringPair
		if scanErr := rows.Scan(&p.a, &p.b); scanErr != nil {
			return nil, classify(scanErr)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return out, nil
}

func replayLiveTombstones(ctx context.Context, db *sql.DB, now time.Time) error {
	if hasTable(ctx, db, "erased_blob") {
		digests, err := querySingleStringColumn(ctx, db, `SELECT digest FROM erased_blob`)
		if err != nil {
			return err
		}
		for _, d := range digests {
			if err := deleteBlobDependentRowsTx(ctx, db, d); err != nil {
				return err
			}
			if hasTable(ctx, db, "blob") {
				if _, err := db.ExecContext(ctx, `DELETE FROM blob WHERE digest = ?`, d); err != nil {
					return classify(err)
				}
			}
		}
	}

	if hasTable(ctx, db, "archive_tombstone") {
		tombs, err := queryStringPairColumn(ctx, db, `SELECT target_kind, target_id FROM archive_tombstone`)
		if err != nil {
			return err
		}
		for _, t := range tombs {
			switch t.a {
			case "session":
				if err := deleteSessionTopological(ctx, db, t.b, now); err != nil {
					return err
				}
			case "profile_fact":
				if err := deleteProfileFactTopological(ctx, db, t.b); err != nil {
					return err
				}
			case "memory_document":
				if err := deleteMemoryDocumentTopological(ctx, db, t.b); err != nil {
					return err
				}
			case "artifact":
				if err := deleteArtifactTopological(ctx, db, t.b, now); err != nil {
					return err
				}
			case "entity":
				if err := deleteEntityTopological(ctx, db, t.b); err != nil {
					return err
				}
			case "playbook":
				if hasTable(ctx, db, "memory_playbook") {
					if _, err := db.ExecContext(ctx, `DELETE FROM memory_playbook WHERE id = ?`, t.b); err != nil {
						return classify(err)
					}
				}
			case "kb_source":
				if err := deleteKBSourceTopological(ctx, db, t.b); err != nil {
					return err
				}
			case "kb_collection":
				if err := deleteKBCollectionTopological(ctx, db, t.b); err != nil {
					return err
				}
			case "blob":
				if err := deleteBlobDependentRowsTx(ctx, db, t.b); err != nil {
					return err
				}
				if _, err := db.ExecContext(ctx, `DELETE FROM blob WHERE digest = ?`, t.b); err != nil {
					return classify(err)
				}
			}
		}
	}

	if hasTable(ctx, db, "profile_forget_tombstone") {
		if err := replayProfileForgetTombstones(ctx, db); err != nil {
			return err
		}
	}

	return resolveCrossGroupForeignKeys(ctx, db, now)
}

func deleteMemoryDocumentTopological(ctx context.Context, db *sql.DB, docID string) error {
	if hasTable(ctx, db, "memory_relation_source") {
		if _, err := db.ExecContext(ctx, `DELETE FROM memory_relation_source WHERE source_doc_id = ?`, docID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "memory_embedding") {
		if _, err := db.ExecContext(ctx, `DELETE FROM memory_embedding WHERE document_id = ?`, docID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "memory_document") {
		if _, err := db.ExecContext(ctx, `DELETE FROM memory_document WHERE id = ?`, docID); err != nil {
			return classify(err)
		}
	}
	return nil
}

func deleteArtifactTopological(ctx context.Context, db *sql.DB, artifactID string, now time.Time) error {
	if !hasTable(ctx, db, "artifact_ref") {
		return nil
	}
	var blobDigest string
	err := db.QueryRowContext(ctx, `SELECT blob_digest FROM artifact_ref WHERE id = ?`, artifactID).Scan(&blobDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return classify(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM artifact_ref WHERE id = ?`, artifactID); err != nil {
		return classify(err)
	}
	if blobDigest == "" {
		return nil
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_ref WHERE blob_digest = ?`, blobDigest).Scan(&remaining); err != nil {
		return classify(err)
	}
	if remaining > 0 {
		return nil
	}
	if err := deleteBlobDependentRowsTx(ctx, db, blobDigest); err != nil {
		return err
	}
	if hasTable(ctx, db, "blob") {
		if _, err := db.ExecContext(ctx, `DELETE FROM blob WHERE digest = ?`, blobDigest); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "erased_blob") {
		if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO erased_blob (digest, reason, erased_at) VALUES (?, ?, ?)`, blobDigest, string(EraseReasonArchiveForget), sqlite.FormatTime(now)); err != nil {
			return classify(err)
		}
	}
	return nil
}

func deleteEntityTopological(ctx context.Context, db *sql.DB, entityID string) error {
	if hasTable(ctx, db, "profile_fact_entity") {
		if _, err := db.ExecContext(ctx, `DELETE FROM profile_fact_entity WHERE entity_id = ?`, entityID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "memory_relation_source") && hasTable(ctx, db, "memory_relation") {
		if _, err := db.ExecContext(ctx, `DELETE FROM memory_relation_source WHERE relation_id IN (SELECT id FROM memory_relation WHERE subject_entity_id = ? OR object_entity_id = ?)`, entityID, entityID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "memory_relation") {
		if _, err := db.ExecContext(ctx, `UPDATE memory_relation SET superseded_by = NULL WHERE superseded_by IN (SELECT id FROM memory_relation WHERE subject_entity_id = ? OR object_entity_id = ?)`, entityID, entityID); err != nil {
			return classify(err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM memory_relation WHERE subject_entity_id = ? OR object_entity_id = ?`, entityID, entityID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "profile_entity") {
		if _, err := db.ExecContext(ctx, `DELETE FROM profile_entity WHERE id = ?`, entityID); err != nil {
			return classify(err)
		}
	}
	return nil
}

type profileForgetTombstoneRow struct {
	ownerID      string
	agentID      string
	scopeKind    string
	category     string
	factKey      string
	valueDigest  string
	entityKey    string
	topicQuery   string
	sourceCutoff string
}

func loadProfileForgetTombstones(ctx context.Context, db *sql.DB) ([]profileForgetTombstoneRow, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT owner_id, agent_id, scope_kind, category, fact_key, value_digest, entity_key, topic_query, source_cutoff_at
		FROM profile_forget_tombstone`)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()
	var tombs []profileForgetTombstoneRow
	for rows.Next() {
		var r profileForgetTombstoneRow
		if scanErr := rows.Scan(&r.ownerID, &r.agentID, &r.scopeKind, &r.category, &r.factKey, &r.valueDigest, &r.entityKey, &r.topicQuery, &r.sourceCutoff); scanErr != nil {
			return nil, classify(scanErr)
		}
		tombs = append(tombs, r)
	}
	if iterErr := rows.Err(); iterErr != nil {
		return nil, classify(iterErr)
	}
	return tombs, nil
}

func replayProfileForgetTombstones(ctx context.Context, db *sql.DB) error {
	tombs, err := loadProfileForgetTombstones(ctx, db)
	if err != nil {
		return err
	}

	for i := range tombs {
		t := &tombs[i]
		switch t.scopeKind {
		case "fact":
			if !hasTable(ctx, db, "profile_fact") {
				continue
			}
			var ids []string
			var qErr error
			if strings.TrimSpace(t.valueDigest) != "" {
				ids, qErr = querySingleStringColumn(ctx, db, `
					SELECT id FROM profile_fact
					WHERE owner_id = ? AND agent_id = ? AND category = ? AND fact_key = ? AND value_digest = ? AND created_at <= ?`,
					t.ownerID, t.agentID, t.category, t.factKey, t.valueDigest, t.sourceCutoff,
				)
			} else {
				ids, qErr = querySingleStringColumn(ctx, db, `
					SELECT id FROM profile_fact
					WHERE owner_id = ? AND agent_id = ? AND category = ? AND fact_key = ? AND created_at <= ?`,
					t.ownerID, t.agentID, t.category, t.factKey, t.sourceCutoff,
				)
			}
			if qErr != nil {
				return qErr
			}
			for _, id := range ids {
				if err := deleteProfileFactTopological(ctx, db, id); err != nil {
					return err
				}
			}
		case "category":
			if !hasTable(ctx, db, "profile_fact") {
				continue
			}
			ids, qErr := querySingleStringColumn(ctx, db, `
				SELECT id FROM profile_fact
				WHERE owner_id = ? AND agent_id = ? AND category = ? AND created_at <= ?`,
				t.ownerID, t.agentID, t.category, t.sourceCutoff,
			)
			if qErr != nil {
				return qErr
			}
			for _, id := range ids {
				if err := deleteProfileFactTopological(ctx, db, id); err != nil {
					return err
				}
			}
		case "entity":
			if !hasTable(ctx, db, "profile_entity") {
				continue
			}
			entityIDs, qErr := querySingleStringColumn(ctx, db, `
				SELECT id FROM profile_entity
				WHERE owner_id = ? AND agent_id = ? AND canonical_key = ?`,
				t.ownerID, t.agentID, t.entityKey,
			)
			if qErr != nil {
				return qErr
			}
			for _, eid := range entityIDs {
				if hasTable(ctx, db, "profile_fact_entity") && hasTable(ctx, db, "profile_fact") {
					factIDs, fErr := querySingleStringColumn(ctx, db, `
						SELECT f.id FROM profile_fact f
						JOIN profile_fact_entity fe ON fe.fact_id = f.id
						WHERE fe.entity_id = ? AND f.created_at <= ?`,
						eid, t.sourceCutoff,
					)
					if fErr != nil {
						return fErr
					}
					for _, fid := range factIDs {
						if err := deleteProfileFactTopological(ctx, db, fid); err != nil {
							return err
						}
					}
				}
				if err := deleteEntityTopological(ctx, db, eid); err != nil {
					return err
				}
			}
		case "topic":
			if !hasTable(ctx, db, "profile_fact") || strings.TrimSpace(t.topicQuery) == "" {
				continue
			}
			pattern := "%" + strings.ToLower(strings.TrimSpace(t.topicQuery)) + "%"
			ids, qErr := querySingleStringColumn(ctx, db, `
				SELECT id FROM profile_fact
				WHERE owner_id = ? AND agent_id = ? AND created_at <= ?
				  AND (lower(category) LIKE ? OR lower(fact_key) LIKE ? OR lower(fact_value) LIKE ?)`,
				t.ownerID, t.agentID, t.sourceCutoff, pattern, pattern, pattern,
			)
			if qErr != nil {
				return qErr
			}
			for _, id := range ids {
				if err := deleteProfileFactTopological(ctx, db, id); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func deleteSessionTopological(ctx context.Context, db *sql.DB, sessionID string, now time.Time) error {
	nowStr := sqlite.FormatTime(now)
	if hasTable(ctx, db, "effect_intent") {
		var count int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM effect_intent WHERE session_id = ?`, sessionID).Scan(&count); err != nil {
			return classify(err)
		}
		if count > 0 {
			if _, err := db.ExecContext(ctx, `
				INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at, agent_id, origin)
				VALUES (?, 'system', '{"restored_orphan":true}', ?, ?, 'main', 'system')`,
				RestoredEffectsSessID, nowStr, nowStr,
			); err != nil {
				return classify(err)
			}
			if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET session_id = ? WHERE session_id = ?`, RestoredEffectsSessID, sessionID); err != nil {
				return classify(err)
			}
		}
	}
	if hasTable(ctx, db, "runtime_event") {
		if hasTable(ctx, db, "profile_evidence") {
			if _, err := db.ExecContext(ctx, `DELETE FROM profile_evidence WHERE source_event_id IN (SELECT id FROM runtime_event WHERE session_id = ?)`, sessionID); err != nil {
				return classify(err)
			}
		}
		if hasTable(ctx, db, "webhook_execution") {
			if _, err := db.ExecContext(ctx, `UPDATE webhook_execution SET result_event_id = NULL WHERE result_event_id IN (SELECT id FROM runtime_event WHERE session_id = ?)`, sessionID); err != nil {
				return classify(err)
			}
		}
		if hasTable(ctx, db, "scheduled_occurrence") {
			if _, err := db.ExecContext(ctx, `UPDATE scheduled_occurrence SET result_event_id = NULL WHERE result_event_id IN (SELECT id FROM runtime_event WHERE session_id = ?)`, sessionID); err != nil {
				return classify(err)
			}
		}
		if hasTable(ctx, db, "artifact_ref") {
			if _, err := db.ExecContext(ctx, `UPDATE artifact_ref SET event_id = NULL WHERE event_id IN (SELECT id FROM runtime_event WHERE session_id = ?)`, sessionID); err != nil {
				return classify(err)
			}
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM runtime_event WHERE session_id = ?`, sessionID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "memory_document") {
		docIDs, err := querySingleStringColumn(ctx, db, `SELECT id FROM memory_document WHERE session_id = ?`, sessionID)
		if err != nil {
			return err
		}
		for _, docID := range docIDs {
			if err := deleteMemoryDocumentTopological(ctx, db, docID); err != nil {
				return err
			}
		}
	}
	deletes := []struct {
		table string
		query string
		args  []any
	}{
		{table: "generated_image", query: `DELETE FROM generated_image WHERE session_id = ?`, args: []any{sessionID}},
		{table: "app_attachment_upload", query: `DELETE FROM app_attachment_upload WHERE session_id = ?`, args: []any{sessionID}},
		{table: "artifact_ref", query: `DELETE FROM artifact_ref WHERE session_id = ?`, args: []any{sessionID}},
		{table: "conversation_session", query: `DELETE FROM conversation_session WHERE session_id = ?`, args: []any{sessionID}},
		{table: "session_fork", query: `DELETE FROM session_fork WHERE source_session_id = ? OR child_session_id = ?`, args: []any{sessionID, sessionID}},
		{table: "session_handoff", query: `DELETE FROM session_handoff WHERE session_id = ?`, args: []any{sessionID}},
		{table: "workspace_checkpoint", query: `DELETE FROM workspace_checkpoint WHERE session_id = ?`, args: []any{sessionID}},
		{table: "workflow_proposal", query: `DELETE FROM workflow_proposal WHERE session_id = ?`, args: []any{sessionID}},
		{table: "staff_clarification", query: `DELETE FROM staff_clarification WHERE parent_session_id = ?`, args: []any{sessionID}},
		{table: "staff_group", query: `DELETE FROM staff_group WHERE session_id = ?`, args: []any{sessionID}},
		{table: "child_completion_outbox", query: `DELETE FROM child_completion_outbox WHERE parent_session_id = ?`, args: []any{sessionID}},
		{table: "child_run", query: `DELETE FROM child_run WHERE parent_session_id = ? OR child_session_id = ?`, args: []any{sessionID, sessionID}},
		{table: "exec_completion_outbox", query: `DELETE FROM exec_completion_outbox WHERE session_id = ?`, args: []any{sessionID}},
		{table: "exec_job", query: `DELETE FROM exec_job WHERE session_id = ?`, args: []any{sessionID}},
		{table: "command_run_outbox", query: `DELETE FROM command_run_outbox WHERE run_id IN (SELECT id FROM command_run WHERE session_id = ?)`, args: []any{sessionID}},
		{table: "command_run_step", query: `DELETE FROM command_run_step WHERE run_id IN (SELECT id FROM command_run WHERE session_id = ?)`, args: []any{sessionID}},
		{table: "command_run_worker", query: `DELETE FROM command_run_worker WHERE child_session_id = ?`, args: []any{sessionID}},
		{table: "command_run", query: `DELETE FROM command_run WHERE session_id = ?`, args: []any{sessionID}},
		{table: "session", query: `DELETE FROM session WHERE id = ?`, args: []any{sessionID}},
	}
	for _, d := range deletes {
		if !hasTable(ctx, db, d.table) {
			continue
		}
		if _, err := db.ExecContext(ctx, d.query, d.args...); err != nil {
			return classify(err)
		}
	}
	return nil
}

func deleteProfileFactTopological(ctx context.Context, db *sql.DB, factID string) error {
	if hasTable(ctx, db, "profile_fact_entity") {
		if _, err := db.ExecContext(ctx, `DELETE FROM profile_fact_entity WHERE fact_id = ?`, factID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "profile_embedding") {
		if _, err := db.ExecContext(ctx, `DELETE FROM profile_embedding WHERE fact_id = ?`, factID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "profile_evidence") {
		if _, err := db.ExecContext(ctx, `DELETE FROM profile_evidence WHERE fact_id = ?`, factID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "profile_fact") {
		if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET superseded_by_id = NULL WHERE superseded_by_id = ?`, factID); err != nil {
			return classify(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET conflicts_with_id = NULL WHERE conflicts_with_id = ?`, factID); err != nil {
			return classify(err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM profile_fact WHERE id = ?`, factID); err != nil {
			return classify(err)
		}
	}
	return nil
}

func deleteKBSourceTopological(ctx context.Context, db *sql.DB, sourceID string) error {
	if hasTable(ctx, db, "kb_embedding") && hasTable(ctx, db, "kb_chunk") {
		if _, err := db.ExecContext(ctx, `DELETE FROM kb_embedding WHERE chunk_rowid IN (SELECT rowid FROM kb_chunk WHERE source_id = ?)`, sourceID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "kb_chunk") {
		if _, err := db.ExecContext(ctx, `DELETE FROM kb_chunk WHERE source_id = ?`, sourceID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "kb_source") {
		if _, err := db.ExecContext(ctx, `DELETE FROM kb_source WHERE id = ?`, sourceID); err != nil {
			return classify(err)
		}
	}
	return nil
}

func deleteKBCollectionTopological(ctx context.Context, db *sql.DB, collectionID string) error {
	if hasTable(ctx, db, "kb_source") {
		ids, err := querySingleStringColumn(ctx, db, `SELECT id FROM kb_source WHERE collection = ?`, collectionID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := deleteKBSourceTopological(ctx, db, id); err != nil {
				return err
			}
		}
	}
	if hasTable(ctx, db, "kb_folder") {
		if _, err := db.ExecContext(ctx, `DELETE FROM kb_folder WHERE collection = ?`, collectionID); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "kb_collection") {
		if _, err := db.ExecContext(ctx, `DELETE FROM kb_collection WHERE id = ?`, collectionID); err != nil {
			return classify(err)
		}
	}
	return nil
}

func rebuildFTSTables(ctx context.Context, db *sql.DB) error {
	for _, rule := range restoreTableRegistry {
		if rule.Group != GroupComputed || !isExternalContentFTSTable(rule.Table) {
			continue
		}
		if !hasTable(ctx, db, rule.Table) {
			continue
		}
		stmt := buildQuotedSQL(`INSERT INTO "`, rule.Table, `"("`, rule.Table, `") VALUES('rebuild')`)
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("rebuild fts table %s: %w", rule.Table, classify(err))
		}
	}
	return nil
}

func resetRestoredAutomationSchedules(ctx context.Context, db *sql.DB, now time.Time) error {
	nowStr := sqlite.FormatTime(now)
	if hasTable(ctx, db, "scheduled_occurrence") {
		if _, err := db.ExecContext(ctx, `UPDATE scheduled_occurrence SET state = 'expired', updated_at = ? WHERE state = 'fired'`, nowStr); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "proactive_trigger") {
		if _, err := db.ExecContext(ctx, `
			UPDATE proactive_trigger
			SET state = 'expired', updated_at = ?
			WHERE state = 'active' AND kind = 'one_off' AND fire_at <> '' AND fire_at <= ?`,
			nowStr, nowStr,
		); err != nil {
			return classify(err)
		}
		if _, err := db.ExecContext(ctx, `
			UPDATE proactive_trigger
			SET last_evaluated_at = ?, last_fired_at = ?, updated_at = ?
			WHERE state = 'active' AND kind IN ('recurring', 'conditional')`,
			nowStr, nowStr, nowStr,
		); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, db, "goal_trigger") && hasTable(ctx, db, "proactive_trigger") {
		if _, err := db.ExecContext(ctx, `
			UPDATE goal_trigger
			SET state = 'deleted', updated_at = ?
			WHERE state = 'active'
			  AND proactive_trigger_id IN (SELECT id FROM proactive_trigger WHERE state IN ('expired', 'deleted'))`,
			nowStr,
		); err != nil {
			return classify(err)
		}
	}
	return nil
}

func activeConfigSnapshotJSON(ctx context.Context, db *sql.DB) string {
	if db == nil || !hasTable(ctx, db, "config_active") || !hasTable(ctx, db, "config_revision") {
		return ""
	}
	var snap string
	err := db.QueryRowContext(ctx, `
		SELECT r.snapshot_json
		FROM config_active a
		JOIN config_revision r ON r.revision = a.active_revision
		WHERE a.id = 1 AND a.active_revision > 0`).Scan(&snap)
	if err != nil {
		return ""
	}
	return snap
}

func appendClampedConfigRevision(ctx context.Context, db *sql.DB, clampedSnapshotJSON, backupID string, now time.Time) error {
	if !hasTable(ctx, db, "config_revision") || !hasTable(ctx, db, "config_active") {
		return nil
	}
	if strings.TrimSpace(clampedSnapshotJSON) == "" {
		return nil
	}
	nowStr := sqlite.FormatTime(now)
	var parentRev int64
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(active_revision, 0) FROM config_active WHERE id = 1`).Scan(&parentRev)

	sum := sha256Hex([]byte(clampedSnapshotJSON))
	res, err := db.ExecContext(ctx, `
		INSERT INTO config_revision (
			parent_revision, mesh_scope, patch_json, snapshot_json, snapshot_sha256,
			tier_applied, restart_required, biometric_verified, reason,
			actor_principal_id, actor_device_id, rollback_from_revision, created_at
		) VALUES (?, 'global', '{}', ?, ?, 2, 0, 1, ?, 'owner', '', 0, ?)`,
		parentRev, clampedSnapshotJSON, sum, "restore from backup "+backupID, nowStr,
	)
	if err != nil {
		return classify(err)
	}
	newRev, err := res.LastInsertId()
	if err != nil {
		return classify(err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO config_active (id, active_revision, global_revision, node_local_revision, pending_restart, pending_restart_fields_json, updated_at)
		VALUES (1, ?, ?, 0, 0, '[]', ?)
		ON CONFLICT(id) DO UPDATE SET
			active_revision = excluded.active_revision,
			global_revision = excluded.global_revision,
			pending_restart = 0,
			pending_restart_fields_json = '[]',
			updated_at = excluded.updated_at`,
		newRev, newRev, nowStr,
	)
	if err != nil {
		return classify(err)
	}
	return nil
}

func extractVaultRefs(snapshotJSON string) []string {
	matches := vaultRefPattern.FindAllStringSubmatch(snapshotJSON, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		name := m[1]
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func computeMissingKeys(
	ctx context.Context,
	liveDB, backupDB *sql.DB,
	backupDir string,
	manifest *BackupManifest,
	clampedSnapshotJSON string,
	liveKEKResolver, externalKEKResolver func() ([]byte, error),
) ([]string, error) {
	refs := extractVaultRefs(clampedSnapshotJSON)
	if len(refs) == 0 {
		return nil, nil
	}
	backupKEK := resolveBackupKEKBestEffort(backupDir, manifest, liveKEKResolver, externalKEKResolver)
	defer clear(backupKEK)

	var missing []string
	for _, name := range refs {
		if secretExistsInDB(ctx, liveDB, name) {
			continue
		}
		if len(backupKEK) == secret.VaultKeySize && canDecryptSecretFromDB(ctx, backupDB, name, backupKEK) {
			continue
		}
		missing = append(missing, name)
	}
	return missing, nil
}

func selectivelyReimportVaultSecrets(
	ctx context.Context,
	stagedDB, backupDB *sql.DB,
	backupDir string,
	manifest *BackupManifest,
	clampedSnapshotJSON string,
	liveKEKResolver, externalKEKResolver func() ([]byte, error),
	now time.Time,
) ([]string, error) {
	refs := extractVaultRefs(clampedSnapshotJSON)
	if len(refs) == 0 || !hasTable(ctx, stagedDB, "secret_vault") {
		return nil, nil
	}
	var liveKEK []byte
	if liveKEKResolver != nil {
		if k, err := liveKEKResolver(); err == nil && len(k) == secret.VaultKeySize {
			liveKEK = k
		}
	}
	defer clear(liveKEK)

	backupKEK := resolveBackupKEKBestEffort(backupDir, manifest, liveKEKResolver, externalKEKResolver)
	defer clear(backupKEK)

	liveKeyVersion := 1
	_ = stagedDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(key_version), 1) FROM secret_vault`).Scan(&liveKeyVersion)
	if liveKeyVersion < 1 {
		liveKeyVersion = 1
	}

	var missing []string
	nowStr := sqlite.FormatTime(now)
	for _, name := range refs {
		if secretExistsInDB(ctx, stagedDB, name) {
			continue
		}
		if len(backupKEK) != secret.VaultKeySize || len(liveKEK) != secret.VaultKeySize || !hasTable(ctx, backupDB, "secret_vault") {
			missing = append(missing, name)
			continue
		}
		var env secret.Envelope
		var meshScope, updatedBy string
		err := backupDB.QueryRowContext(ctx, `
			SELECT wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint, mesh_scope, updated_by
			FROM secret_vault WHERE name = ?`, name,
		).Scan(&env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint, &meshScope, &updatedBy)
		if err != nil {
			missing = append(missing, name)
			continue
		}
		plain, decErr := secret.EnvelopeDecrypt(backupKEK, name, &env)
		if decErr != nil {
			missing = append(missing, name)
			continue
		}
		reEnv, encErr := secret.EnvelopeEncrypt(liveKEK, name, liveKeyVersion, plain)
		clear(plain)
		if encErr != nil {
			missing = append(missing, name)
			continue
		}
		if _, err := stagedDB.ExecContext(ctx, `
			INSERT INTO secret_vault (name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint, mesh_scope, updated_at, updated_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			name, reEnv.WrappedDEK, reEnv.DEKNonce, reEnv.Ciphertext, reEnv.ValueNonce, reEnv.KeyVersion, reEnv.Fingerprint, meshScope, nowStr, updatedBy,
		); err != nil {
			return nil, classify(err)
		}
	}
	return missing, nil
}

func resolveBackupKEKBestEffort(backupDir string, manifest *BackupManifest, liveKEKResolver, externalKEKResolver func() ([]byte, error)) []byte {
	if liveKEKResolver != nil {
		if liveKEK, err := liveKEKResolver(); err == nil && len(liveKEK) == secret.VaultKeySize {
			if manifest == nil || manifest.KEKFingerprint == "" {
				return liveKEK
			}
			if fp, fpErr := secret.KEKFingerprint(liveKEK); fpErr == nil && strings.EqualFold(fp, manifest.KEKFingerprint) {
				return liveKEK
			}
			clear(liveKEK)
		}
	}
	if manifest == nil || manifest.KEKSource == "" || manifest.KEKSource == BackupKEKSourceIdentity {
		if k, err := deriveIdentityKEKFromKeysDir(filepath.Join(backupDir, backupKeysSubdir)); err == nil && len(k) == secret.VaultKeySize {
			return k
		}
	}
	if externalKEKResolver != nil {
		if k, err := externalKEKResolver(); err == nil && len(k) == secret.VaultKeySize {
			if manifest == nil || manifest.KEKFingerprint == "" {
				return k
			}
			if fp, fpErr := secret.KEKFingerprint(k); fpErr == nil && strings.EqualFold(fp, manifest.KEKFingerprint) {
				return k
			}
			clear(k)
		}
	}
	return nil
}

func secretExistsInDB(ctx context.Context, db *sql.DB, name string) bool {
	if db == nil || !hasTable(ctx, db, "secret_vault") {
		return false
	}
	var one int
	return db.QueryRowContext(ctx, `SELECT 1 FROM secret_vault WHERE name = ?`, name).Scan(&one) == nil
}

func canDecryptSecretFromDB(ctx context.Context, db *sql.DB, name string, kek []byte) bool {
	if db == nil || !hasTable(ctx, db, "secret_vault") {
		return false
	}
	var env secret.Envelope
	err := db.QueryRowContext(ctx, `
		SELECT wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint
		FROM secret_vault WHERE name = ?`, name,
	).Scan(&env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint)
	if err != nil {
		return false
	}
	plain, decErr := secret.EnvelopeDecrypt(kek, name, &env)
	if decErr != nil {
		return false
	}
	clear(plain)
	return true
}

func performAtomicDBSwap(ctx context.Context, liveDBPath, prevDBPath, nextDBPath string) error {
	dir := filepath.Dir(liveDBPath)
	_, liveErr := os.Stat(liveDBPath)
	_, nextErr := os.Stat(nextDBPath)
	_, prevErr := os.Stat(prevDBPath)

	if liveErr == nil && nextErr == nil {
		if liveDB, openErr := sqlite.Open(ctx, liveDBPath, sqlite.Options{MaxOpenConnections: 1}); openErr == nil {
			_, _ = liveDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
			_ = liveDB.Close()
		}
		if err := removeWALSidecars(liveDBPath); err != nil {
			return err
		}
		if err := os.Rename(liveDBPath, prevDBPath); err != nil {
			return backupFail("rename live database to prev", err, liveDBPath, prevDBPath)
		}
		if err := syncPath(dir); err != nil {
			return backupFail("fsync directory after rename 1", err, dir)
		}
		liveErr = os.ErrNotExist
		prevErr = nil
	}

	if errors.Is(liveErr, os.ErrNotExist) && nextErr == nil {
		if err := removeWALSidecars(liveDBPath); err != nil {
			return err
		}
		if err := os.Rename(nextDBPath, liveDBPath); err != nil {
			return backupFail("rename staged database to live", err, nextDBPath, liveDBPath)
		}
		if err := removeWALSidecars(liveDBPath); err != nil {
			return err
		}
		if err := syncPath(dir); err != nil {
			return backupFail("fsync directory after rename 2", err, dir)
		}
		return nil
	}

	if liveErr == nil && errors.Is(nextErr, os.ErrNotExist) {
		return nil
	}
	if prevErr == nil && errors.Is(liveErr, os.ErrNotExist) && errors.Is(nextErr, os.ErrNotExist) {
		return os.Rename(prevDBPath, liveDBPath)
	}
	return Errorf(ErrorCodeRestoreFailed, "unexpected database swap file state")
}

func restoreSidecarFilesFromBackupConfigDir(backupConfigDir, dataRoot string) error {
	for _, subName := range []string{"skills", "personas"} {
		srcSub := filepath.Join(backupConfigDir, subName)
		if info, err := os.Lstat(srcSub); err == nil && info.IsDir() {
			dstSub := filepath.Join(dataRoot, subName)
			tmpSub := dstSub + ".restore-tmp"
			_ = os.RemoveAll(tmpSub)
			if err := copyDirTreeStrict(srcSub, tmpSub, subName, 0o600, nil); err != nil {
				_ = os.RemoveAll(tmpSub)
				return err
			}
			_ = os.RemoveAll(dstSub)
			if err := os.Rename(tmpSub, dstSub); err != nil {
				return err
			}
		}
	}
	for _, regName := range []string{"plugins.json", "plugin-registry.json"} {
		srcReg := filepath.Join(backupConfigDir, regName)
		if info, err := os.Lstat(srcReg); err == nil && info.Mode().IsRegular() {
			if err := copyRegularFileSynced(srcReg, filepath.Join(dataRoot, regName), 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func swapRestoreSidecarFiles(ctx context.Context, opts *RestoreEngineOptions, state *RestoreState, targetBackupDir, liveDBPath string) error {
	backupConfigDir := filepath.Join(targetBackupDir, backupConfigSubdir)
	if err := restoreSidecarFilesFromBackupConfigDir(backupConfigDir, opts.DataRoot); err != nil {
		return err
	}

	if state.Mode == RestoreModeExact {
		if strings.TrimSpace(opts.ConfigPath) != "" {
			srcCfg := filepath.Join(backupConfigDir, "config.yaml")
			if info, err := os.Lstat(srcCfg); err == nil && info.Mode().IsRegular() {
				if err := copyRegularFileSynced(srcCfg, opts.ConfigPath, 0o600); err != nil {
					return err
				}
			}
		}
		srcMatrix := filepath.Join(targetBackupDir, backupMatrixE2EEFilename)
		if info, err := os.Lstat(srcMatrix); err == nil && info.Mode().IsRegular() {
			dstMatrix := filepath.Join(opts.DataRoot, backupMatrixE2EEFilename)
			_ = removeWALSidecars(dstMatrix)
			if err := copyFileSynced(ctx, srcMatrix, dstMatrix); err != nil {
				return err
			}
			_ = removeWALSidecars(dstMatrix)
		}
		srcKeys := filepath.Join(targetBackupDir, backupKeysSubdir)
		if info, err := os.Lstat(srcKeys); err == nil && info.IsDir() {
			if err := restoreKeysDirExact(srcKeys, opts.DataRoot); err != nil {
				return err
			}
		}
	} else {
		if err := pruneOrphanedMatrixMediaDedupe(ctx, opts.DataRoot, liveDBPath); err != nil {
			return err
		}
	}
	return syncPath(opts.DataRoot)
}

func restoreKeysDirExact(srcKeysDir, dataRoot string) error {
	entries, err := os.ReadDir(srcKeysDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		srcPath := filepath.Join(srcKeysDir, name)
		info, statErr := os.Lstat(srcPath)
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeBackupDamaged, "symlink forbidden in keys directory: %s", name)
		}
		dstPath := filepath.Join(dataRoot, name)
		if info.IsDir() {
			_ = os.RemoveAll(dstPath)
			if err := copyDirTreeStrict(srcPath, dstPath, name, 0o600, nil); err != nil {
				return err
			}
			continue
		}
		if err := copyRegularFileSynced(srcPath, dstPath, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func pruneOrphanedMatrixMediaDedupe(ctx context.Context, dataRoot, liveDBPath string) error {
	matrixPath := filepath.Join(dataRoot, backupMatrixE2EEFilename)
	if _, err := os.Stat(matrixPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	liveDB, err := sqlite.OpenReadOnly(ctx, liveDBPath)
	if err != nil {
		return nil
	}
	defer func() { _ = liveDB.Close() }()

	validRefs := map[string]struct{}{}
	if hasTable(ctx, liveDB, "artifact_ref") {
		if ids, qErr := querySingleStringColumn(ctx, liveDB, `SELECT id FROM artifact_ref`); qErr == nil {
			for _, id := range ids {
				validRefs[id] = struct{}{}
			}
		}
	}

	matrixDB, err := sqlite.Open(ctx, matrixPath, sqlite.Options{MaxOpenConnections: 1})
	if err != nil {
		return nil
	}
	defer func() { _ = matrixDB.Close() }()

	if !hasTable(ctx, matrixDB, "matrix_media_dedupe") {
		return nil
	}
	cols, _ := tableColumns(ctx, matrixDB, "matrix_media_dedupe")
	if !slices.Contains(cols, "artifact_ref_id") {
		return nil
	}
	refIDs, err := querySingleStringColumn(ctx, matrixDB, `SELECT DISTINCT artifact_ref_id FROM matrix_media_dedupe WHERE artifact_ref_id <> ''`)
	if err != nil {
		return nil
	}
	for _, id := range refIDs {
		if _, ok := validRefs[id]; !ok {
			_, _ = matrixDB.ExecContext(ctx, `DELETE FROM matrix_media_dedupe WHERE artifact_ref_id = ?`, id)
		}
	}
	return nil
}

func diffLiveAndBackup(ctx context.Context, liveDB, backupDB *sql.DB) (missing, comesBack RestoreDiffCounts, err error) {
	type tableSpec struct {
		table     string
		idCol     string
		setMiss   func(int)
		setReturn func(int)
	}
	specs := []tableSpec{
		{table: "session", idCol: "id", setMiss: func(n int) { missing.Sessions = n }, setReturn: func(n int) { comesBack.Sessions = n }},
		{table: "runtime_event", idCol: "id", setMiss: func(n int) { missing.Messages = n }, setReturn: func(n int) { comesBack.Messages = n }},
		{table: "profile_fact", idCol: "id", setMiss: func(n int) { missing.Facts = n }, setReturn: func(n int) { comesBack.Facts = n }},
		{table: "memory_document", idCol: "id", setMiss: func(n int) { missing.Notes = n }, setReturn: func(n int) { comesBack.Notes = n }},
		{table: "kb_source", idCol: "id", setMiss: func(n int) { missing.Documents = n }, setReturn: func(n int) { comesBack.Documents = n }},
		{table: "scheduled_occurrence", idCol: "id", setMiss: func(n int) { missing.AutomationResults = n }, setReturn: func(n int) { comesBack.AutomationResults = n }},
		{table: "config_revision", idCol: "revision", setMiss: func(n int) { missing.SettingsRevisions = n }, setReturn: func(n int) { comesBack.SettingsRevisions = n }},
	}

	tombstoned := loadTombstonedIDsByKind(ctx, liveDB)

	for _, sp := range specs {
		liveIDs, err := loadTableIDs(ctx, liveDB, sp.table, sp.idCol)
		if err != nil {
			return missing, comesBack, err
		}
		backupIDs, err := loadTableIDs(ctx, backupDB, sp.table, sp.idCol)
		if err != nil {
			return missing, comesBack, err
		}
		missCount := 0
		for id := range liveIDs {
			if _, inBackup := backupIDs[id]; !inBackup {
				missCount++
			}
		}
		returnCount := 0
		if sp.table != "config_revision" && sp.table != "scheduled_occurrence" {
			tombSet := tombstoned[sp.table]
			for id := range backupIDs {
				if _, inLive := liveIDs[id]; !inLive {
					if _, erased := tombSet[id]; !erased {
						returnCount++
					}
				}
			}
		}
		sp.setMiss(missCount)
		sp.setReturn(returnCount)
	}
	return missing, comesBack, nil
}

func loadTableIDs(ctx context.Context, db *sql.DB, table, idCol string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	if db == nil || !hasTable(ctx, db, table) {
		return out, nil
	}
	query := buildQuotedSQL(`SELECT CAST("`, idCol, `" AS TEXT) FROM "`, table, `"`)
	ids, err := querySingleStringColumn(ctx, db, query)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if table == "session" && id == RestoredEffectsSessID {
			continue
		}
		out[id] = struct{}{}
	}
	return out, nil
}

func loadTombstonedIDsByKind(ctx context.Context, liveDB *sql.DB) map[string]map[string]struct{} {
	out := map[string]map[string]struct{}{}
	if liveDB == nil || !hasTable(ctx, liveDB, "archive_tombstone") {
		return out
	}
	pairs, err := queryStringPairColumn(ctx, liveDB, `SELECT target_kind, target_id FROM archive_tombstone`)
	if err != nil {
		return out
	}
	for _, p := range pairs {
		if out[p.a] == nil {
			out[p.a] = map[string]struct{}{}
		}
		out[p.a][p.b] = struct{}{}
	}
	return out
}

func findAutomationsBetween(ctx context.Context, backupDB, liveDB *sql.DB, backupCreatedAt, now time.Time) ([]AutomationRunNote, error) {
	if now.Before(backupCreatedAt) {
		return nil, nil
	}
	byID := map[string]AutomationRunNote{}
	recordNote := func(id, name string, dueAt time.Time, count int) {
		if count <= 0 || id == "" {
			return
		}
		if existing, ok := byID[id]; ok {
			if dueAt.After(existing.LastDueAt) {
				existing.LastDueAt = dueAt.UTC()
			}
			if count > existing.MissedRuns {
				existing.MissedRuns = count
			}
			if existing.Name == "" {
				existing.Name = name
			}
			byID[id] = existing
			return
		}
		byID[id] = AutomationRunNote{
			ID:         id,
			Name:       name,
			LastDueAt:  dueAt.UTC(),
			MissedRuns: count,
		}
	}

	if liveDB != nil && hasTable(ctx, liveDB, "scheduled_occurrence") && hasTable(ctx, liveDB, "scheduled_job") {
		if err := func() error {
			rows, err := liveDB.QueryContext(ctx, `
				SELECT o.job_id, j.name, o.scheduled_for_utc
				FROM scheduled_occurrence o
				JOIN scheduled_job j ON j.id = o.job_id
				WHERE o.scheduled_for_utc >= ? AND o.scheduled_for_utc <= ?
				ORDER BY o.scheduled_for_utc ASC`,
				sqlite.FormatTime(backupCreatedAt), sqlite.FormatTime(now),
			)
			if err != nil {
				return classify(err)
			}
			defer func() { _ = rows.Close() }()
			occCounts := map[string]int{}
			occLast := map[string]time.Time{}
			occNames := map[string]string{}
			for rows.Next() {
				var jobID, name, rawAt string
				if scanErr := rows.Scan(&jobID, &name, &rawAt); scanErr != nil {
					return classify(scanErr)
				}
				parsed, pErr := parseTimestampBestEffort(rawAt)
				if pErr != nil {
					continue
				}
				occCounts[jobID]++
				occNames[jobID] = name
				if parsed.After(occLast[jobID]) {
					occLast[jobID] = parsed
				}
			}
			if iterErr := rows.Err(); iterErr != nil {
				return classify(iterErr)
			}
			for jobID, cnt := range occCounts {
				recordNote(jobID, occNames[jobID], occLast[jobID], cnt)
			}
			return nil
		}(); err != nil {
			return nil, err
		}
	}

	if backupDB != nil && hasTable(ctx, backupDB, "scheduled_job") {
		if err := func() error {
			rows, err := backupDB.QueryContext(ctx, `SELECT id, name, cron_expression, timezone FROM scheduled_job WHERE state = 'active'`)
			if err != nil {
				return classify(err)
			}
			defer func() { _ = rows.Close() }()
			type jobRow struct {
				id, name, expr, tz string
			}
			var jobs []jobRow
			for rows.Next() {
				var j jobRow
				if scanErr := rows.Scan(&j.id, &j.name, &j.expr, &j.tz); scanErr != nil {
					return classify(scanErr)
				}
				jobs = append(jobs, j)
			}
			if iterErr := rows.Err(); iterErr != nil {
				return classify(iterErr)
			}
			for _, j := range jobs {
				loc := time.UTC
				if strings.TrimSpace(j.tz) != "" {
					if loaded, lErr := time.LoadLocation(strings.TrimSpace(j.tz)); lErr == nil {
						loc = loaded
					}
				}
				cnt, lastDue := countCronFiresBetween(j.expr, loc, backupCreatedAt, now)
				if cnt > 0 {
					recordNote(j.id, j.name, lastDue, cnt)
				}
			}
			return nil
		}(); err != nil {
			return nil, err
		}
	}

	if backupDB != nil && hasTable(ctx, backupDB, "proactive_trigger") {
		if err := func() error {
			rows, err := backupDB.QueryContext(ctx, `SELECT id, name, kind, schedule_expr, fire_at FROM proactive_trigger WHERE state = 'active'`)
			if err != nil {
				return classify(err)
			}
			defer func() { _ = rows.Close() }()
			type trigRow struct {
				id, name, kind, expr, fireAt string
			}
			var trigs []trigRow
			for rows.Next() {
				var tr trigRow
				if scanErr := rows.Scan(&tr.id, &tr.name, &tr.kind, &tr.expr, &tr.fireAt); scanErr != nil {
					return classify(scanErr)
				}
				trigs = append(trigs, tr)
			}
			if iterErr := rows.Err(); iterErr != nil {
				return classify(iterErr)
			}
			for _, tr := range trigs {
				switch tr.kind {
				case "one_off":
					dueAt, pErr := parseTimestampBestEffort(tr.fireAt)
					if pErr == nil && !dueAt.Before(backupCreatedAt) && !dueAt.After(now) {
						recordNote(tr.id, tr.name, dueAt, 1)
					}
				case "recurring":
					if strings.TrimSpace(tr.expr) != "" {
						cnt, lastDue := countCronFiresBetween(tr.expr, time.UTC, backupCreatedAt, now)
						if cnt > 0 {
							recordNote(tr.id, tr.name, lastDue, cnt)
						}
					}
				}
			}
			return nil
		}(); err != nil {
			return nil, err
		}
	}

	if len(byID) == 0 {
		return nil, nil
	}
	out := make([]AutomationRunNote, 0, len(byID))
	for _, note := range byID {
		out = append(out, note)
	}
	slices.SortFunc(out, func(a, b AutomationRunNote) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func parseTimestampBestEffort(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

type simpleCronField struct {
	allowed [60]bool
	starred bool
}

type simpleCronSpec struct {
	minute simpleCronField
	hour   simpleCronField
	dom    simpleCronField
	month  simpleCronField
	dow    simpleCronField
}

func parseSimpleCronSpec(expr string) (simpleCronSpec, bool) {
	parts := strings.Fields(strings.TrimSpace(expr))
	if len(parts) != 5 {
		return simpleCronSpec{}, false
	}
	monthNames := map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}
	dowNames := map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}
	parseField := func(raw string, minVal, maxVal int, names map[string]int) (simpleCronField, bool) {
		var f simpleCronField
		if raw == "*" {
			f.starred = true
			for v := minVal; v <= maxVal; v++ {
				if v < len(f.allowed) {
					f.allowed[v] = true
				}
			}
			return f, true
		}
		parseNum := func(tok string) (int, bool) {
			low := strings.ToLower(strings.TrimSpace(tok))
			if names != nil {
				if n, ok := names[low]; ok {
					return n, true
				}
			}
			n, err := strconv.Atoi(low)
			if err != nil {
				return 0, false
			}
			return n, true
		}
		for seg := range strings.SplitSeq(raw, ",") {
			step := 1
			base := seg
			if head, tail, hasStep := strings.Cut(seg, "/"); hasStep {
				s, err := strconv.Atoi(tail)
				if err != nil || s <= 0 {
					return f, false
				}
				step = s
				base = head
			}
			start, end := minVal, maxVal
			if base != "*" {
				if loStr, hiStr, hasRange := strings.Cut(base, "-"); hasRange {
					lo, ok1 := parseNum(loStr)
					hi, ok2 := parseNum(hiStr)
					if !ok1 || !ok2 || lo > hi {
						return f, false
					}
					start, end = lo, hi
				} else {
					v, ok := parseNum(base)
					if !ok {
						return f, false
					}
					start, end = v, v
				}
			}
			if start < minVal || end > maxVal {
				return f, false
			}
			for v := start; v <= end; v += step {
				idx := v
				if maxVal == 7 && idx == 7 {
					idx = 0
				}
				if idx >= 0 && idx < len(f.allowed) {
					f.allowed[idx] = true
				}
			}
		}
		return f, true
	}
	m, ok1 := parseField(parts[0], 0, 59, nil)
	h, ok2 := parseField(parts[1], 0, 23, nil)
	dom, ok3 := parseField(parts[2], 1, 31, nil)
	mon, ok4 := parseField(parts[3], 1, 12, monthNames)
	dow, ok5 := parseField(parts[4], 0, 7, dowNames)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return simpleCronSpec{}, false
	}
	return simpleCronSpec{minute: m, hour: h, dom: dom, month: mon, dow: dow}, true
}

func (s *simpleCronSpec) matches(t time.Time) bool {
	if !s.minute.allowed[t.Minute()] || !s.hour.allowed[t.Hour()] || !s.month.allowed[int(t.Month())] {
		return false
	}
	domMatch := s.dom.allowed[t.Day()]
	dowMatch := s.dow.allowed[int(t.Weekday())]
	if !s.dom.starred && !s.dow.starred {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

func countCronFiresBetween(expr string, loc *time.Location, from, to time.Time) (int, time.Time) {
	spec, ok := parseSimpleCronSpec(expr)
	if !ok || !to.After(from) {
		return 0, time.Time{}
	}
	if loc == nil {
		loc = time.UTC
	}
	start := from.In(loc).Truncate(time.Minute).Add(time.Minute)
	end := to.In(loc)
	const maxHorizon = 31 * 24 * time.Hour
	if end.Sub(start) > maxHorizon {
		start = end.Add(-maxHorizon).Truncate(time.Minute)
	}
	count := 0
	var last time.Time
	for cur := start; !cur.After(end); cur = cur.Add(time.Minute) {
		if spec.matches(cur) {
			count++
			last = cur.UTC()
		}
	}
	return count, last
}

func sha256Hex(data []byte) string {
	h := jsonHashNew()
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
