package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type UpgradeBackupOptions struct {
	ConfigPath          string
	AuraVersion         string
	ServerID            string
	KnownOrigins        []string
	KEKSource           string
	KEKFingerprint      string
	ExternalKEKResolver func() ([]byte, error)
	MaxOpenConnections  int
	SkipDiskPreflight   bool
	Now                 func() time.Time
}

func OpenAndMigrate(ctx context.Context, cfg *Config, migrations []sqlite.Migration) (*sql.DB, error) {
	db, _, err := OpenAndMigrateWithBackup(ctx, cfg, migrations, nil)
	return db, err
}

func OpenAndMigrateWithBackup(ctx context.Context, cfg *Config, migrations []sqlite.Migration, opts *UpgradeBackupOptions) (*sql.DB, UpgradeResult, error) {
	if cfg == nil {
		return nil, UpgradeResult{}, errNilArgument("storage config")
	}
	dbPath, artifactRoot, backupDir, err := ResolvePaths(cfg)
	if err != nil {
		return nil, UpgradeResult{}, err
	}
	maxOpen := cfg.MaxOpenConnections
	if opts != nil && opts.MaxOpenConnections > 0 {
		maxOpen = opts.MaxOpenConnections
	}
	sqlOpts := sqlite.Options{
		BusyTimeout:        time.Duration(cfg.BusyTimeout),
		MaxOpenConnections: maxOpen,
	}
	if dbPath != ":memory:" {
		if _, statErr := os.Lstat(dbPath); statErr == nil {
			if compatErr := sqlite.CheckCompatibility(ctx, dbPath); compatErr != nil {
				return nil, UpgradeResult{}, compatErr
			}
		}
	}
	db, err := sqlite.Open(ctx, dbPath, sqlOpts)
	if err != nil {
		return nil, UpgradeResult{}, err
	}
	nowFn := func() time.Time { return time.Now().UTC() }
	if opts != nil && opts.Now != nil {
		nowFn = opts.Now
	}

	var applied, latest int
	if !hasTable(ctx, db, "schema_migration") {
		if len(migrations) == 0 {
			_ = db.Close()
			return nil, UpgradeResult{}, fault.New(sqlite.ErrorCodeInvalidArgument, "migration history must not be empty")
		}
		applied = 0
		latest = migrations[len(migrations)-1].Version
	} else {
		applied, latest, err = sqlite.SchemaVersions(ctx, db, migrations)
		if err != nil {
			_ = db.Close()
			return nil, UpgradeResult{}, err
		}
	}
	result := UpgradeResult{Applied: applied, Latest: latest}
	if applied > latest {
		_ = db.Close()
		return nil, result, fault.New(sqlite.ErrorCodeMigrationSequenceInvalid, fmt.Sprintf("database schema version %d is newer than this binary supports (%d)", applied, latest))
	}
	if applied == 0 {
		if err := sqlite.Migrate(ctx, db, migrations); err != nil {
			_ = db.Close()
			return nil, result, err
		}
		return db, result, nil
	}
	if applied == latest {
		return db, result, nil
	}

	dataRoot := filepath.Dir(dbPath)
	if dbPath == ":memory:" {
		if err := sqlite.Migrate(ctx, db, migrations); err != nil {
			_ = db.Close()
			return nil, result, err
		}
		return db, result, nil
	}

	skipPreflight := opts != nil && opts.SkipDiskPreflight
	if !skipPreflight {
		if _, _, preErr := CheckBackupDiskPreflight(dataRoot, backupDir); preErr != nil {
			_ = db.Close()
			return nil, result, preErr
		}
	}

	backupName := BackupSnapshotDirNameForKind(nowFn().UTC(), BackupKindBeforeUpdate)
	dest := filepath.Join(backupDir, backupName)
	backupOpts := BackupOptions{
		Kind:              BackupKindBeforeUpdate,
		DataRoot:          dataRoot,
		SkipDiskPreflight: true,
		Now:               nowFn,
	}
	if opts != nil {
		backupOpts.ConfigPath = opts.ConfigPath
		backupOpts.AuraVersion = opts.AuraVersion
		backupOpts.ServerID = opts.ServerID
		backupOpts.KnownOrigins = opts.KnownOrigins
		backupOpts.KEKSource = opts.KEKSource
		backupOpts.KEKFingerprint = opts.KEKFingerprint
	}
	if _, err := BackupV2(ctx, db, dest, &backupOpts); err != nil {
		_ = db.Close()
		return nil, result, err
	}
	var extKEK func() ([]byte, error)
	if opts != nil {
		extKEK = opts.ExternalKEKResolver
	}
	report, err := VerifyBackupSet(ctx, dest, artifactRoot, VerifyBackupOptions{
		LiveDB:              db,
		ExternalKEKResolver: extKEK,
		UpdateManifest:      true,
		AllowOfflineExtKEK:  extKEK == nil,
		Now:                 nowFn,
	})
	if err != nil {
		_ = db.Close()
		return nil, result, err
	}
	result.Backup = backupName
	result.Report = report
	if report.Status != BackupVerificationOK || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		_ = db.Close()
		return nil, result, Errorf(ErrorCodeBackupInvalid, "pre-upgrade backup %s failed verification: %d checksum mismatches, %d missing blobs", result.Backup, len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}
	if err := sqlite.Migrate(ctx, db, migrations); err != nil {
		_ = db.Close()
		return nil, result, err
	}
	policy := DefaultRetentionPolicy(cfg.BackupRetention)
	policy.Now = nowFn
	var collectFn func(ctx context.Context) error
	if artifactRoot != "" {
		collectFn = func(cCtx context.Context) error {
			_, cErr := CollectWithBackupDir(cCtx, db, artifactRoot, backupDir, nowFn().UTC().Add(-CollectGracePeriod))
			return cErr
		}
	}
	_, _ = PruneBackupsByPolicy(ctx, backupDir, policy, collectFn)
	return db, result, nil
}

func RunUpgrade(ctx context.Context, logger *slog.Logger, cfg *Config, migrations []sqlite.Migration, now time.Time) error {
	if cfg == nil {
		return errNilArgument("storage config")
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	dbPath, _, _, err := ResolvePaths(cfg)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dbPath); errors.Is(err, os.ErrNotExist) {
		db, _, openErr := OpenAndMigrateWithBackup(ctx, cfg, migrations, &UpgradeBackupOptions{
			Now: func() time.Time { return now },
		})
		if openErr != nil {
			return openErr
		}
		logger.InfoContext(ctx, "storage initialized", "component", "storage", "operation", "upgrade")
		return db.Close()
	} else if err != nil {
		return fmt.Errorf("stat live database: %w", err)
	}
	start := time.Now()
	db, result, err := OpenAndMigrateWithBackup(ctx, cfg, migrations, &UpgradeBackupOptions{
		Now: func() time.Time { return now },
	})
	if err != nil {
		if result.Backup != "" {
			return fmt.Errorf("storage upgrade from schema %d to %d failed; restore the pre-upgrade backup %s with aura storage restore: %w", result.Applied, result.Latest, result.Backup, err)
		}
		return err
	}
	closeErr := db.Close()
	logger.InfoContext(ctx, "storage upgrade complete",
		"component", "storage",
		"operation", "upgrade",
		"duration_ms", time.Since(start).Milliseconds(),
		"from_schema", result.Applied,
		"to_schema", result.Latest,
		"backup", result.Backup,
		"sessions", result.Report.Sessions,
		"verified_blobs", result.Report.VerifiedBlobs,
	)
	return closeErr
}

type UpgradeResult struct {
	Applied int
	Latest  int
	Backup  string
	Report  RestoreReport
}

func UpgradePath(ctx context.Context, dbPath string, opts sqlite.Options, migrations []sqlite.Migration, backupRoot, artifactRoot string, now time.Time) (result UpgradeResult, retErr error) {
	if err := sqlite.CheckCompatibility(ctx, dbPath); err != nil {
		return UpgradeResult{}, err
	}
	db, err := sqlite.Open(ctx, dbPath, opts)
	if err != nil {
		return UpgradeResult{}, err
	}
	defer func() { retErr = errors.Join(retErr, db.Close()) }()
	return UpgradeWithBackup(ctx, db, migrations, backupRoot, artifactRoot, now)
}

func migrateStagedRestoreDB(ctx context.Context, db *sql.DB, migrations []sqlite.Migration) error {
	return sqlite.Migrate(ctx, db, migrations)
}

func UpgradeWithBackup(ctx context.Context, db *sql.DB, migrations []sqlite.Migration, backupRoot, artifactRoot string, now time.Time) (UpgradeResult, error) {
	var applied, latest int
	var err error
	if !hasTable(ctx, db, "schema_migration") {
		if len(migrations) == 0 {
			return UpgradeResult{}, fault.New(sqlite.ErrorCodeInvalidArgument, "migration history must not be empty")
		}
		applied = 0
		latest = migrations[len(migrations)-1].Version
	} else {
		applied, latest, err = sqlite.SchemaVersions(ctx, db, migrations)
		if err != nil {
			return UpgradeResult{}, err
		}
	}
	result := UpgradeResult{Applied: applied, Latest: latest}
	if applied > latest {
		return result, fault.New(sqlite.ErrorCodeMigrationSequenceInvalid, fmt.Sprintf("database schema version %d is newer than this binary supports (%d)", applied, latest))
	}
	if applied == latest {
		return result, nil
	}
	if applied == 0 {
		if err := sqlite.Migrate(ctx, db, migrations); err != nil {
			return result, err
		}
		return result, nil
	}
	result.Backup = BackupSnapshotDirNameForKind(now.UTC(), BackupKindBeforeUpdate)
	dest := filepath.Join(backupRoot, result.Backup)
	if _, err := BackupV2(ctx, db, dest, &BackupOptions{
		Kind:              BackupKindBeforeUpdate,
		DataRoot:          artifactRoot,
		SkipDiskPreflight: false,
		Now:               func() time.Time { return now },
	}); err != nil {
		return result, err
	}
	report, err := VerifyBackupSet(ctx, dest, artifactRoot, VerifyBackupOptions{
		LiveDB:             db,
		UpdateManifest:     true,
		AllowOfflineExtKEK: true,
		Now:                func() time.Time { return now },
	})
	if err != nil {
		return result, err
	}
	result.Report = report
	if report.Status != BackupVerificationOK || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return result, Errorf(ErrorCodeBackupInvalid, "pre-upgrade backup %s failed verification: %d checksum mismatches, %d missing blobs", result.Backup, len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}
	if err := sqlite.Migrate(ctx, db, migrations); err != nil {
		return result, err
	}
	return result, nil
}
