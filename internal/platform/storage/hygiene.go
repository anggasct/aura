package storage

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	DefaultWALCheckpointInterval = 6 * time.Hour
	MinWALCheckpointInterval     = 15 * time.Minute
	MaxWALCheckpointInterval     = 24 * time.Hour
	DefaultRestoreDrillInterval  = 7 * 24 * time.Hour
	missedWindowThreshold        = 10 * time.Minute
	missedWindowCatchUpDelay     = 10 * time.Minute
)

type HygieneOptions struct {
	DB                   *sql.DB
	DBPath               string
	DataRoot             string
	ConfigPath           string
	ArtifactRoot         string
	BackupDir            string
	AuraVersion          string
	ServerID             string
	KnownOrigins         []string
	KEKSource            string
	KEKFingerprint       string
	ExternalKEKResolver  func() ([]byte, error)
	VaultVerifier        VaultVerifier
	Logger               *slog.Logger
	CheckpointInterval   time.Duration
	RestoreDrillInterval time.Duration
	BackupAt             string
	BackupEvery          string
	BackupTimezone       *time.Location
	BackupRetention      int
	ScheduleProvider     func() (backupAt, backupEvery string, loc *time.Location, retention int)
	SkipDiskPreflight    bool
	Clock                func() time.Time
}

type HygieneRunner struct {
	db                   *sql.DB
	dbPath               string
	dataRoot             string
	configPath           string
	artifactRoot         string
	backupDir            string
	auraVersion          string
	serverID             string
	knownOrigins         []string
	kekSource            string
	kekFingerprint       string
	externalKEKResolver  func() ([]byte, error)
	vaultVerifier        VaultVerifier
	logger               *slog.Logger
	checkpointInterval   time.Duration
	restoreDrillInterval time.Duration
	backupAt             string
	backupEvery          string
	backupLocation       *time.Location
	backupRetention      int
	scheduleProvider     func() (backupAt, backupEvery string, loc *time.Location, retention int)
	scheduleNotify       chan struct{}
	skipDiskPreflight    bool
	clock                func() time.Time
	backupInProgress     atomic.Bool
}

func NewHygieneRunner(opts *HygieneOptions) (*HygieneRunner, error) {
	if opts == nil {
		return nil, errNilArgument("hygiene options")
	}
	if opts.DB == nil {
		return nil, errNilArgument("database handle")
	}
	interval := opts.CheckpointInterval
	if interval == 0 {
		interval = DefaultWALCheckpointInterval
	}
	if interval < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "wal checkpoint interval must be positive")
	}
	if opts.RestoreDrillInterval < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "restore drill interval must not be negative")
	}
	if opts.BackupRetention < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "backup retention must not be negative")
	}
	backupAt := strings.TrimSpace(opts.BackupAt)
	if backupAt != "" {
		if _, _, err := ParseBackupAt(backupAt); err != nil {
			return nil, fault.New(ErrorCodeInvalidArgument, "invalid backup_at: "+err.Error())
		}
	}
	backupEvery := strings.TrimSpace(opts.BackupEvery)
	if backupAt != "" && backupEvery == "" {
		backupEvery = BackupEveryDaily
	}
	if backupEvery != "" && backupEvery != BackupEveryDaily && backupEvery != BackupEveryWeekly {
		return nil, fault.New(ErrorCodeInvalidArgument, "backup_every must be daily or weekly")
	}
	backupRetention := opts.BackupRetention
	if backupAt != "" && backupRetention == 0 {
		backupRetention = DefaultBackupRetention
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	loc := opts.BackupTimezone
	if loc == nil {
		loc = time.UTC
	}
	dataRoot := opts.DataRoot
	if dataRoot == "" && opts.DBPath != "" {
		dataRoot = filepath.Dir(opts.DBPath)
	}
	return &HygieneRunner{
		db:                   opts.DB,
		dbPath:               opts.DBPath,
		dataRoot:             dataRoot,
		configPath:           opts.ConfigPath,
		artifactRoot:         opts.ArtifactRoot,
		backupDir:            opts.BackupDir,
		auraVersion:          opts.AuraVersion,
		serverID:             opts.ServerID,
		knownOrigins:         opts.KnownOrigins,
		kekSource:            opts.KEKSource,
		kekFingerprint:       opts.KEKFingerprint,
		externalKEKResolver:  opts.ExternalKEKResolver,
		vaultVerifier:        opts.VaultVerifier,
		logger:               logger,
		checkpointInterval:   interval,
		restoreDrillInterval: opts.RestoreDrillInterval,
		backupAt:             backupAt,
		backupEvery:          backupEvery,
		backupLocation:       loc,
		backupRetention:      backupRetention,
		scheduleProvider:     opts.ScheduleProvider,
		scheduleNotify:       make(chan struct{}, 1),
		skipDiskPreflight:    opts.SkipDiskPreflight,
		clock:                clock,
	}, nil
}

func (r *HygieneRunner) NotifyScheduleChanged() {
	if r == nil || r.scheduleNotify == nil {
		return
	}
	select {
	case r.scheduleNotify <- struct{}{}:
	default:
	}
}

func (r *HygieneRunner) currentSchedule() (backupAt, backupEvery string, loc *time.Location, retention int) {
	backupAt, backupEvery, loc, retention = r.backupAt, r.backupEvery, r.backupLocation, r.backupRetention
	if r.scheduleProvider != nil {
		if pAt, pEvery, pLoc, pRet := r.scheduleProvider(); strings.TrimSpace(pAt) != "" || pEvery != "" || pLoc != nil || pRet > 0 {
			if strings.TrimSpace(pAt) != "" {
				backupAt = strings.TrimSpace(pAt)
			}
			if strings.TrimSpace(pEvery) != "" {
				backupEvery = strings.TrimSpace(pEvery)
			}
			if pLoc != nil {
				loc = pLoc
			}
			if pRet > 0 {
				retention = pRet
			}
		}
	}
	if loc == nil {
		loc = time.UTC
	}
	if backupEvery == "" {
		backupEvery = BackupEveryDaily
	}
	if retention < 1 {
		retention = DefaultBackupRetention
	}
	return backupAt, backupEvery, loc, retention
}

func (r *HygieneRunner) BackupInProgress() bool {
	if r == nil {
		return false
	}
	return r.backupInProgress.Load()
}

func (r *HygieneRunner) RunOnce(ctx context.Context) (sqlite.WALCheckpointResult, error) {
	if r == nil || r.db == nil {
		return sqlite.WALCheckpointResult{}, errNilArgument("hygiene runner")
	}
	start := time.Now()
	res, err := sqlite.CheckpointWAL(ctx, r.db, r.dbPath, sqlite.CheckpointModeTruncate)
	if err != nil {
		r.logger.WarnContext(ctx, "sqlite wal checkpoint failed",
			"component", "storage",
			"latency_ms", time.Since(start).Milliseconds(),
			"error", err.Error(),
		)
		return sqlite.WALCheckpointResult{}, err
	}
	r.logger.InfoContext(ctx, "sqlite wal hygiene pass complete",
		"component", "storage",
		"mode", string(res.Mode),
		"fallback_to_passive", res.FallbackToPassive,
		"busy", res.Busy,
		"log_frames", res.LogFrames,
		"checkpointed_frames", res.CheckpointedFrames,
		"wal_bytes_before", res.WALBytesBefore,
		"wal_bytes_after", res.WALBytesAfter,
		"latency_ms", time.Since(start).Milliseconds(),
	)
	return res, nil
}

func (r *HygieneRunner) RunBackupOnce(ctx context.Context) (backupPath string, prunedCount int, err error) {
	return r.RunBackupKindOnce(ctx, BackupKindNightly)
}

func (r *HygieneRunner) RunBackupKindOnce(ctx context.Context, kind BackupKind) (backupPath string, prunedCount int, err error) {
	if r == nil || r.db == nil {
		return "", 0, errNilArgument("hygiene runner")
	}
	if r.backupDir == "" {
		return "", 0, fault.New(ErrorCodeInvalidArgument, "backup directory is required")
	}
	if HasActiveRestore(r.dataRoot) {
		return "", 0, fault.New(ErrorCodeRestoreBusy, "cannot start backup while restore is active")
	}
	if !r.backupInProgress.CompareAndSwap(false, true) {
		return "", 0, fault.New(ErrorCodeRestoreBusy, "backup is already in progress")
	}
	defer r.backupInProgress.Store(false)

	now := r.clock().UTC()
	destDir := filepath.Join(r.backupDir, BackupSnapshotDirNameForKind(now, kind))
	if _, err := BackupV2(ctx, r.db, destDir, &BackupOptions{
		Kind:              kind,
		DataRoot:          r.dataRoot,
		ConfigPath:        r.configPath,
		AuraVersion:       r.auraVersion,
		ServerID:          r.serverID,
		KnownOrigins:      r.knownOrigins,
		KEKSource:         r.kekSource,
		KEKFingerprint:    r.kekFingerprint,
		SkipDiskPreflight: r.skipDiskPreflight,
		Now:               func() time.Time { return now },
	}); err != nil {
		return "", 0, err
	}
	report, err := VerifyBackupSet(ctx, destDir, r.artifactRoot, VerifyBackupOptions{
		LiveDB:              r.db,
		ExternalKEKResolver: r.externalKEKResolver,
		UpdateManifest:      true,
		Now:                 r.clock,
	})
	if err != nil {
		return destDir, 0, err
	}
	if report.Status != BackupVerificationOK || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return destDir, 0, Errorf(ErrorCodeBackupDamaged, "backup verification failed: status=%s mismatches=%d missing=%d", report.Status, len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}

	_, _, _, retention := r.currentSchedule()
	policy := DefaultRetentionPolicy(retention)
	policy.Now = r.clock
	var collectFn func(ctx context.Context) error
	if r.artifactRoot != "" {
		collectFn = func(cCtx context.Context) error {
			_, cErr := CollectWithBackupDir(cCtx, r.db, r.artifactRoot, r.backupDir, r.clock().UTC().Add(-CollectGracePeriod))
			return cErr
		}
	}
	pruned, err := PruneBackupsByPolicy(ctx, r.backupDir, policy, collectFn)
	if err != nil {
		return destDir, pruned, err
	}
	return destDir, pruned, nil
}

func NextBackupWindow(now time.Time, loc *time.Location, backupAt, backupEvery string) (time.Time, error) {
	hour, minute, err := ParseBackupAt(backupAt)
	if err != nil {
		return time.Time{}, err
	}
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	candidate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, minute, 0, 0, loc)
	if backupEvery == BackupEveryWeekly {
		daysUntilSunday := (7 - int(localNow.Weekday())) % 7
		candidate = time.Date(localNow.Year(), localNow.Month(), localNow.Day()+daysUntilSunday, hour, minute, 0, 0, loc)
		if !candidate.After(localNow) {
			candidate = time.Date(candidate.Year(), candidate.Month(), candidate.Day()+7, hour, minute, 0, 0, loc)
		}
		return candidate.UTC(), nil
	}
	if !candidate.After(localNow) {
		candidate = time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, hour, minute, 0, 0, loc)
	}
	return candidate.UTC(), nil
}

func LastScheduledBackupWindow(now time.Time, loc *time.Location, backupAt, backupEvery string) (time.Time, error) {
	hour, minute, err := ParseBackupAt(backupAt)
	if err != nil {
		return time.Time{}, err
	}
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	if backupEvery == BackupEveryWeekly {
		daysSinceSunday := int(localNow.Weekday())
		candidate := time.Date(localNow.Year(), localNow.Month(), localNow.Day()-daysSinceSunday, hour, minute, 0, 0, loc)
		if candidate.After(localNow) {
			candidate = time.Date(candidate.Year(), candidate.Month(), candidate.Day()-7, hour, minute, 0, 0, loc)
		}
		return candidate.UTC(), nil
	}
	candidate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, minute, 0, 0, loc)
	if candidate.After(localNow) {
		candidate = time.Date(localNow.Year(), localNow.Month(), localNow.Day()-1, hour, minute, 0, 0, loc)
	}
	return candidate.UTC(), nil
}

func ShouldCatchUpMissedBackup(now, lastBackup time.Time, hasLastBackup bool, loc *time.Location, backupAt, backupEvery string) bool {
	lastWindow, err := LastScheduledBackupWindow(now, loc, backupAt, backupEvery)
	if err != nil {
		return false
	}
	if now.Sub(lastWindow) <= missedWindowThreshold {
		return false
	}
	if !hasLastBackup {
		return true
	}
	return lastBackup.Before(lastWindow)
}

func (r *HygieneRunner) Run(ctx context.Context) error {
	if r == nil || r.db == nil {
		return errNilArgument("hygiene runner")
	}
	checkpointTicker := time.NewTicker(r.checkpointInterval)
	defer checkpointTicker.Stop()

	var drillTicker *time.Ticker
	var drillC <-chan time.Time
	if r.restoreDrillInterval > 0 && r.backupDir != "" {
		drillTicker = time.NewTicker(r.restoreDrillInterval)
		defer drillTicker.Stop()
		drillC = drillTicker.C
	}

	var backupTimer *time.Timer
	var backupC <-chan time.Time
	resetBackupTimer := func(delay time.Duration) {
		if delay < time.Second {
			delay = time.Second
		}
		if backupTimer == nil {
			backupTimer = time.NewTimer(delay)
		} else {
			if !backupTimer.Stop() {
				select {
				case <-backupTimer.C:
				default:
				}
			}
			backupTimer.Reset(delay)
		}
		backupC = backupTimer.C
	}
	scheduleNextBackup := func() {
		backupAt, backupEvery, loc, _ := r.currentSchedule()
		if backupAt == "" || r.backupDir == "" {
			return
		}
		next, err := NextBackupWindow(r.clock(), loc, backupAt, backupEvery)
		if err != nil {
			return
		}
		resetBackupTimer(next.Sub(r.clock()))
	}

	if backupAt, backupEvery, loc, _ := r.currentSchedule(); backupAt != "" && r.backupDir != "" {
		now := r.clock()
		lastBackup, lastErr := LastBackupTime(r.backupDir)
		if ShouldCatchUpMissedBackup(now, lastBackup, lastErr == nil, loc, backupAt, backupEvery) {
			resetBackupTimer(missedWindowCatchUpDelay)
		} else {
			scheduleNextBackup()
		}
	}
	defer func() {
		if backupTimer != nil {
			backupTimer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-checkpointTicker.C:
			_, _ = r.RunOnce(ctx)
		case <-drillC:
			r.runScheduledDrill(ctx)
		case <-backupC:
			r.runScheduledBackup(ctx)
			scheduleNextBackup()
		case <-r.scheduleNotify:
			scheduleNextBackup()
		}
	}
}

func (r *HygieneRunner) runScheduledBackup(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	start := time.Now()
	_, pruned, err := r.RunBackupOnce(ctx)
	if err != nil {
		r.logger.WarnContext(ctx, "scheduled storage backup failed",
			"component", "storage",
			"latency_ms", time.Since(start).Milliseconds(),
			"error", err.Error(),
		)
		return
	}
	r.logger.InfoContext(ctx, "scheduled storage backup complete",
		"component", "storage",
		"pruned_backups", pruned,
		"latency_ms", time.Since(start).Milliseconds(),
	)
}

func (r *HygieneRunner) runScheduledDrill(ctx context.Context) {
	start := time.Now()
	rec, err := RunRestoreDrill(ctx, &RestoreDrillOptions{
		DB:            r.db,
		ArtifactRoot:  r.artifactRoot,
		BackupDir:     r.backupDir,
		VaultVerifier: r.vaultVerifier,
		Now:           r.clock,
	})
	if err != nil {
		r.logger.WarnContext(ctx, "scheduled restore drill failed",
			"component", "storage",
			"latency_ms", time.Since(start).Milliseconds(),
			"error", err.Error(),
		)
		return
	}
	r.logger.InfoContext(ctx, "scheduled restore drill complete",
		"component", "storage",
		"schema_version", rec.SchemaVersion,
		"blob_count", rec.BlobCount,
		"vault_secrets_verified", rec.VaultSecretsVerified,
		"latency_ms", rec.DurationMS,
	)
}
