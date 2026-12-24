package storage

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	DefaultWALCheckpointInterval = 6 * time.Hour
	MinWALCheckpointInterval     = 15 * time.Minute
	MaxWALCheckpointInterval     = 24 * time.Hour
	DefaultRestoreDrillInterval  = 7 * 24 * time.Hour
	DefaultBackupInterval        = 24 * time.Hour
	DefaultBackupRetention       = 7
)

type HygieneOptions struct {
	DB                   *sql.DB
	DBPath               string
	ArtifactRoot         string
	BackupDir            string
	VaultVerifier        VaultVerifier
	Logger               *slog.Logger
	CheckpointInterval   time.Duration
	RestoreDrillInterval time.Duration
	BackupInterval       time.Duration
	BackupRetention      int
	Clock                func() time.Time
}

type HygieneRunner struct {
	db                   *sql.DB
	dbPath               string
	artifactRoot         string
	backupDir            string
	vaultVerifier        VaultVerifier
	logger               *slog.Logger
	checkpointInterval   time.Duration
	restoreDrillInterval time.Duration
	backupInterval       time.Duration
	backupRetention      int
	clock                func() time.Time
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
	if opts.BackupInterval < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "backup interval must not be negative")
	}
	if opts.BackupRetention < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "backup retention must not be negative")
	}
	backupRetention := opts.BackupRetention
	if opts.BackupInterval > 0 && backupRetention == 0 {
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
	return &HygieneRunner{
		db:                   opts.DB,
		dbPath:               opts.DBPath,
		artifactRoot:         opts.ArtifactRoot,
		backupDir:            opts.BackupDir,
		vaultVerifier:        opts.VaultVerifier,
		logger:               logger,
		checkpointInterval:   interval,
		restoreDrillInterval: opts.RestoreDrillInterval,
		backupInterval:       opts.BackupInterval,
		backupRetention:      backupRetention,
		clock:                clock,
	}, nil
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
	if r == nil || r.db == nil {
		return "", 0, errNilArgument("hygiene runner")
	}
	if r.backupDir == "" {
		return "", 0, fault.New(ErrorCodeInvalidArgument, "backup directory is required")
	}
	destDir := filepath.Join(r.backupDir, BackupSnapshotDirName(r.clock()))
	if _, err := Backup(ctx, r.db, destDir); err != nil {
		return "", 0, err
	}
	if r.artifactRoot != "" {
		if _, err := VerifyRestore(ctx, destDir, r.artifactRoot); err != nil {
			return destDir, 0, err
		}
	}
	retention := r.backupRetention
	if retention < 1 {
		retention = DefaultBackupRetention
	}
	pruned, err := PruneBackups(r.backupDir, retention)
	if err != nil {
		return destDir, pruned, err
	}
	return destDir, pruned, nil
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

	var backupTicker *time.Ticker
	var backupC <-chan time.Time
	if r.backupInterval > 0 && r.backupDir != "" {
		lastBackup, lastErr := LastBackupTime(r.backupDir)
		if lastErr != nil || r.clock().Sub(lastBackup) >= r.backupInterval {
			r.runScheduledBackup(ctx)
		}
		backupTicker = time.NewTicker(r.backupInterval)
		defer backupTicker.Stop()
		backupC = backupTicker.C
	}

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
