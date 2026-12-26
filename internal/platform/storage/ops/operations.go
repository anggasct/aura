package storageops

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
)

const (
	GroupName       = "storage"
	BackupGroupName = "backup"
)

type OperationDeps struct {
	Logger              *slog.Logger
	Config              *storage.Config
	ConfigPath          string
	AuraVersion         string
	ServerID            string
	KnownOrigins        []string
	KEKSource           string
	KEKFingerprint      string
	ExternalKEKResolver func() ([]byte, error)
	DB                  *sql.DB
	Migrations          []sqlite.Migration
	VaultVerifier       storage.VaultVerifier
	SkipDiskPreflight   bool
}

type Operations struct {
	logger              *slog.Logger
	cfg                 *storage.Config
	configPath          string
	auraVersion         string
	serverID            string
	knownOrigins        []string
	kekSource           string
	kekFingerprint      string
	externalKEKResolver func() ([]byte, error)
	db                  *sql.DB
	migrations          []sqlite.Migration
	vaultVerifier       storage.VaultVerifier
	skipDiskPreflight   bool
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "SQLite storage, backup, and reconciliation operations",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          "storage.backup",
				Summary:     "Create and verify a complete backup set",
				Description: "Create an online SQLite, config, keys, and artifact-manifest backup set, verify it, and prune snapshots beyond retention.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Params: []operation.Param{
					{
						Name:     "output",
						Kind:     operation.KindString,
						Surfaces: []operation.Surface{operation.SurfaceCLI},
						Summary:  "backup destination directory (default: timestamped subdirectory under storage.backup_directory)",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "path", Surfaces: []operation.Surface{operation.SurfaceCLI}},
						{Name: "blobs"},
						{Name: "verified_blobs"},
						{Name: "sessions"},
						{Name: "events"},
						{Name: "pruned"},
					},
				},
			},
			{
				ID:          "storage.checkpoint",
				Summary:     "Run SQLite WAL checkpoint and PRAGMA optimize",
				Description: "Execute a non-blocking SQLite WAL checkpoint (truncate with passive fallback, or passive) and PRAGMA optimize.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "mode",
						Kind:    operation.KindEnum,
						Summary: "WAL checkpoint mode (passive or truncate, default: truncate)",
						Enum: []operation.EnumValue{
							{Value: string(sqlite.CheckpointModePassive)},
							{Value: string(sqlite.CheckpointModeTruncate)},
						},
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "mode"},
						{Name: "busy"},
						{Name: "log_frames"},
						{Name: "checkpointed_frames"},
						{Name: "wal_bytes_before"},
						{Name: "wal_bytes_after"},
						{Name: "fallback_to_passive"},
						{Name: "optimized"},
					},
				},
			},
			{
				ID:            "storage.drill",
				Summary:       "Run a backup verification drill covering integrity, blobs, and vault decryption",
				Description:   "Verify the newest backup set (or an isolated snapshot if none exists) for SQLite integrity, foreign keys, blob checksums, and vault decryption, then record the verified timestamp.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskRead,
				Commit:        operation.CommitNone,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "restore drill operates on local host backup directories",
				Params: []operation.Param{
					{Name: "backup_dir", Kind: operation.KindString, Summary: "backup directory for the restore drill (default: storage.backup_directory)"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "verified_at"},
						{Name: "schema_version"},
						{Name: "blob_count"},
						{Name: "vault_secrets_verified"},
						{Name: "integrity_ok"},
						{Name: "foreign_keys_ok"},
						{Name: "duration_ms"},
					},
				},
			},
			{
				ID:          "storage.gc",
				Summary:     "Delete only unreferenced blobs older than the grace period",
				Description: "Collect unreferenced blobs not pinned by kept backups created before the cutoff timestamp.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "before", Kind: operation.KindString, Summary: "delete unreferenced blobs created before this RFC3339 time (default: 24h ago)"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "deleted_blobs"},
						{Name: "freed_bytes"},
					},
				},
			},
			{
				ID:          "storage.reconcile",
				Summary:     "Report missing or orphaned blobs; never deletes data",
				Description: "Inspect the blob store and database for missing, corrupted, or orphaned blobs without deleting anything.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "missing_blobs"},
						{Name: "corrupted_blobs"},
						{Name: "orphan_files"},
					},
				},
			},
			{
				ID:          "storage.restore",
				Summary:     "Offline restore of a verified backup; requires the daemon to be stopped",
				Description: "Restore a verified backup directory into the configured live database path. Use --exact for full empty-server recovery.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Summary: "backup directory to restore"},
					{Name: "exact", Kind: operation.KindBoolean, Summary: "replace existing database, keys, and matrix state verbatim"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "sessions"},
						{Name: "events"},
						{Name: "verified_blobs"},
					},
				},
			},
			{
				ID:          "storage.upgrade",
				Summary:     "Back up and verify the database, then apply pending migrations",
				Description: "Take a verified pre-update backup and apply any pending SQLite migrations.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "status"},
					},
				},
			},
			{
				ID:          "storage.verify",
				Summary:     "Verify a backup manifest, SQLite integrity, migrations, vault, and referenced blobs",
				Description: "Verify a backup directory's manifest, SQLite integrity, migrations, vault secrets, and referenced blobs.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Summary: "backup directory to verify"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "sessions"},
						{Name: "events"},
						{Name: "dedupe_keys"},
						{Name: "artifact_refs"},
						{Name: "verified_blobs"},
						{Name: "checksum_mismatches"},
						{Name: "missing_blobs"},
					},
				},
			},
		},
	}
}

func BackupCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    BackupGroupName,
			Summary: "Create, list, verify, and restore Aura backups",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          "backup.create",
				Summary:     "Create and verify a complete backup set",
				Description: "Create a complete verified backup set under storage.backup_directory (alias for storage.backup).",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "output", Kind: operation.KindString, Summary: "backup destination directory (default: timestamped subdirectory under storage.backup_directory)"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "path"},
						{Name: "blobs"},
						{Name: "verified_blobs"},
						{Name: "sessions"},
						{Name: "events"},
						{Name: "pruned"},
					},
				},
			},
			{
				ID:          "backup.list",
				Summary:     "List local backup sets and their verification status",
				Description: "List local backup sets stored under storage.backup_directory.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "kind"},
						{Name: "status"},
						{Name: "schema_version"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:          "backup.verify",
				Summary:     "Verify a backup set",
				Description: "Verify a backup set's manifest, SQLite integrity, vault rows, and blobs (alias for storage.verify).",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Position: 1, Summary: "backup directory to verify"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "sessions"},
						{Name: "events"},
						{Name: "dedupe_keys"},
						{Name: "artifact_refs"},
						{Name: "verified_blobs"},
						{Name: "checksum_mismatches"},
						{Name: "missing_blobs"},
					},
				},
			},
			{
				ID:          "backup.restore",
				Summary:     "Restore a verified backup set",
				Description: "Restore a verified backup set into the configured live data directory (alias for storage.restore).",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Position: 1, Summary: "backup directory to restore"},
					{Name: "exact", Kind: operation.KindBoolean, Summary: "replace existing database, keys, and matrix state verbatim"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "sessions"},
						{Name: "events"},
						{Name: "verified_blobs"},
					},
				},
			},
		},
	}
}

func NewOperations(deps *OperationDeps) *Operations {
	var ops Operations
	if deps != nil {
		ops.logger = deps.Logger
		ops.cfg = deps.Config
		ops.configPath = deps.ConfigPath
		ops.auraVersion = deps.AuraVersion
		ops.serverID = deps.ServerID
		ops.knownOrigins = deps.KnownOrigins
		ops.kekSource = deps.KEKSource
		ops.kekFingerprint = deps.KEKFingerprint
		ops.externalKEKResolver = deps.ExternalKEKResolver
		ops.db = deps.DB
		ops.migrations = deps.Migrations
		ops.vaultVerifier = deps.VaultVerifier
		ops.skipDiskPreflight = deps.SkipDiskPreflight
	}
	if ops.logger == nil {
		ops.logger = slog.New(slog.DiscardHandler)
	}
	return &ops
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: "storage.backup", Handle: o.handleBackup},
		{ID: "storage.checkpoint", Handle: o.handleCheckpoint},
		{ID: "storage.drill", Handle: o.handleDrill},
		{ID: "storage.gc", Handle: o.handleGC},
		{ID: "storage.reconcile", Handle: o.handleReconcile},
		{ID: "storage.restore", Handle: o.handleRestore},
		{ID: "storage.upgrade", Handle: o.handleUpgrade},
		{ID: "storage.verify", Handle: o.handleVerify},
	}
}

func (o *Operations) BackupBindings() []operation.Binding {
	return []operation.Binding{
		{ID: "backup.create", Handle: o.handleBackup},
		{ID: "backup.list", Handle: o.handleBackupList},
		{ID: "backup.verify", Handle: o.handleVerify},
		{ID: "backup.restore", Handle: o.handleRestore},
	}
}

func (o *Operations) handleBackupList(_ context.Context, _ *operation.Call) (operation.Result, error) {
	if o.cfg == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "backup list requires a configuration")
	}
	_, _, backupDir, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	sets, err := storage.ListBackups(backupDir)
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(sets))
	for i := range sets {
		s := &sets[i]
		rows = append(rows, map[string]any{
			"id":             s.ID,
			"kind":           string(s.Kind),
			"status":         s.Verification.Status,
			"schema_version": s.SchemaVersion,
			"created_at":     s.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return marshalRecord(map[string]any{"rows": rows})
}

func (o *Operations) handleBackup(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.cfg == nil || o.db == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage backup requires an open database and configuration")
	}
	var in struct {
		Output string `json:"output"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid backup input")
		}
	}
	dbPath, artifactRoot, backupDir, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	destDir := in.Output
	managedDir := destDir == ""
	if managedDir {
		destDir = filepath.Join(backupDir, storage.BackupSnapshotDirNameForKind(time.Now().UTC(), storage.BackupKindManual))
	}
	start := time.Now()
	manifest, err := storage.BackupV2(ctx, o.db, destDir, &storage.BackupOptions{
		Kind:              storage.BackupKindManual,
		DataRoot:          filepath.Dir(dbPath),
		ConfigPath:        o.configPath,
		AuraVersion:       o.auraVersion,
		ServerID:          o.serverID,
		KnownOrigins:      o.knownOrigins,
		KEKSource:         o.kekSource,
		KEKFingerprint:    o.kekFingerprint,
		SkipDiskPreflight: o.skipDiskPreflight,
	})
	if err != nil {
		return operation.Result{}, err
	}
	report, err := storage.VerifyBackupSet(ctx, destDir, artifactRoot, storage.VerifyBackupOptions{
		LiveDB:              o.db,
		ExternalKEKResolver: o.externalKEKResolver,
		UpdateManifest:      true,
		AllowOfflineExtKEK:  o.externalKEKResolver == nil,
	})
	if err != nil {
		return operation.Result{}, err
	}
	if report.Status != storage.BackupVerificationOK || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return operation.Result{}, storage.Errorf(storage.ErrorCodeBackupDamaged, "backup verification failed: %d checksum mismatches, %d missing blobs", len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}
	pruned := 0
	if managedDir {
		retention := o.cfg.BackupRetention
		if retention < 1 {
			retention = storage.DefaultBackupRetention
		}
		policy := storage.DefaultRetentionPolicy(retention)
		collectFn := func(cCtx context.Context) error {
			_, cErr := storage.CollectWithBackupDir(cCtx, o.db, artifactRoot, backupDir, time.Now().UTC().Add(-storage.CollectGracePeriod))
			return cErr
		}
		if n, pruneErr := storage.PruneBackupsByPolicy(ctx, backupDir, policy, collectFn); pruneErr == nil {
			pruned = n
		} else {
			o.logger.WarnContext(ctx, "storage backup retention prune failed", "component", "storage", "error", pruneErr.Error())
		}
	}
	o.logger.InfoContext(ctx, "storage backup complete",
		"component", "storage",
		"operation", "backup",
		"duration_ms", time.Since(start).Milliseconds(),
		"blobs", len(manifest.Blobs),
		"verified_blobs", report.VerifiedBlobs,
		"sessions", report.Sessions,
		"events", report.Events,
		"pruned_backups", pruned,
	)
	reportedPath := destDir
	if call.Caller.Surface != "" && call.Caller.Surface != operation.SurfaceCLI {
		reportedPath = filepath.Base(destDir)
	}
	return marshalRecord(map[string]any{
		"path":           reportedPath,
		"blobs":          len(manifest.Blobs),
		"verified_blobs": report.VerifiedBlobs,
		"sessions":       report.Sessions,
		"events":         report.Events,
		"pruned":         pruned,
	})
}

func (o *Operations) handleCheckpoint(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.cfg == nil || o.db == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage checkpoint requires an open database and configuration")
	}
	var in struct {
		Mode string `json:"mode"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid checkpoint input")
		}
	}
	dbPath, _, _, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	mode := sqlite.CheckpointMode(in.Mode)
	if mode == "" {
		mode = sqlite.CheckpointModeTruncate
	}
	start := time.Now()
	res, err := sqlite.CheckpointWAL(ctx, o.db, dbPath, mode)
	if err != nil {
		return operation.Result{}, err
	}
	o.logger.InfoContext(ctx, "storage checkpoint complete",
		"component", "storage",
		"operation", "checkpoint",
		"mode", string(res.Mode),
		"fallback_to_passive", res.FallbackToPassive,
		"wal_bytes_before", res.WALBytesBefore,
		"wal_bytes_after", res.WALBytesAfter,
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return marshalRecord(map[string]any{
		"mode":                string(res.Mode),
		"busy":                res.Busy,
		"log_frames":          res.LogFrames,
		"checkpointed_frames": res.CheckpointedFrames,
		"wal_bytes_before":    res.WALBytesBefore,
		"wal_bytes_after":     res.WALBytesAfter,
		"fallback_to_passive": res.FallbackToPassive,
		"optimized":           res.Optimized,
	})
}

func (o *Operations) handleDrill(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.cfg == nil || o.db == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage drill requires an open database and configuration")
	}
	var in struct {
		BackupDir string `json:"backup_dir"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid drill input")
		}
	}
	_, artifactRoot, defaultBackupDir, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	backupDir := in.BackupDir
	if backupDir == "" {
		backupDir = defaultBackupDir
	}
	rec, err := storage.RunRestoreDrill(ctx, &storage.RestoreDrillOptions{
		DB:                  o.db,
		ArtifactRoot:        artifactRoot,
		BackupDir:           backupDir,
		VaultVerifier:       o.vaultVerifier,
		ExternalKEKResolver: o.externalKEKResolver,
	})
	if err != nil {
		return operation.Result{}, err
	}
	o.logger.InfoContext(ctx, "storage restore drill complete",
		"component", "storage",
		"operation", "drill",
		"schema_version", rec.SchemaVersion,
		"blob_count", rec.BlobCount,
		"vault_secrets_verified", rec.VaultSecretsVerified,
		"duration_ms", rec.DurationMS,
	)
	return marshalRecord(map[string]any{
		"verified_at":            rec.VerifiedAt.Format(time.RFC3339Nano),
		"schema_version":         rec.SchemaVersion,
		"blob_count":             rec.BlobCount,
		"vault_secrets_verified": rec.VaultSecretsVerified,
		"integrity_ok":           rec.IntegrityOK,
		"foreign_keys_ok":        rec.ForeignKeysOK,
		"duration_ms":            rec.DurationMS,
	})
}

func (o *Operations) handleGC(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.cfg == nil || o.db == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage gc requires an open database and configuration")
	}
	var in struct {
		Before string `json:"before"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid gc input")
	}
	_, artifactRoot, backupDir, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	cutoff, err := collectCutoff(in.Before)
	if err != nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
	}
	start := time.Now()
	report, err := storage.CollectWithBackupDir(ctx, o.db, artifactRoot, backupDir, cutoff)
	if err != nil {
		return operation.Result{}, err
	}
	o.logger.InfoContext(ctx, "storage gc complete",
		"component", "storage",
		"operation", "gc",
		"duration_ms", time.Since(start).Milliseconds(),
		"deleted_blobs", report.DeletedBlobs,
		"freed_bytes", report.FreedBytes,
	)
	return marshalRecord(map[string]any{
		"deleted_blobs": report.DeletedBlobs,
		"freed_bytes":   report.FreedBytes,
	})
}

func (o *Operations) handleReconcile(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if o.cfg == nil || o.db == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage reconcile requires an open database and configuration")
	}
	_, artifactRoot, _, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	start := time.Now()
	report, err := storage.Reconcile(ctx, o.db, artifactRoot)
	if err != nil {
		return operation.Result{}, err
	}
	o.logger.InfoContext(ctx, "storage reconcile complete",
		"component", "storage",
		"operation", "reconcile",
		"duration_ms", time.Since(start).Milliseconds(),
		"missing_blobs", len(report.MissingBlobs),
		"corrupted_blobs", len(report.CorruptedBlobs),
		"orphan_files", len(report.OrphanFiles),
	)
	return marshalRecord(map[string]any{
		"missing_blobs":   len(report.MissingBlobs),
		"corrupted_blobs": len(report.CorruptedBlobs),
		"orphan_files":    len(report.OrphanFiles),
	})
}

func (o *Operations) handleRestore(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.cfg == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage restore requires a configuration")
	}
	var in struct {
		Input string `json:"input"`
		Exact bool   `json:"exact"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid restore input")
	}
	dbPath, artifactRoot, _, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	lock, err := storage.TryAcquireDBLock(filepath.Dir(dbPath))
	if err != nil {
		return operation.Result{}, err
	}
	defer func() { _ = lock.Release() }()

	start := time.Now()
	report, err := storage.Restore(ctx, in.Input, artifactRoot, dbPath, storage.RestoreOptions{
		Exact:      in.Exact,
		ConfigPath: o.configPath,
	})
	if err != nil {
		return operation.Result{}, err
	}
	o.logger.InfoContext(ctx, "storage restore complete",
		"component", "storage",
		"operation", "restore",
		"duration_ms", time.Since(start).Milliseconds(),
		"sessions", report.Sessions,
		"events", report.Events,
		"verified_blobs", report.VerifiedBlobs,
	)
	return marshalRecord(map[string]any{
		"sessions":       report.Sessions,
		"events":         report.Events,
		"verified_blobs": report.VerifiedBlobs,
	})
}

func (o *Operations) handleUpgrade(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if o.cfg == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage upgrade requires a configuration")
	}
	dbPath, _, _, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	lock, err := storage.TryAcquireDBLock(filepath.Dir(dbPath))
	if err != nil {
		return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
	}
	defer func() { _ = lock.Release() }()

	if err := storage.RunUpgrade(ctx, o.logger, o.cfg, o.migrations, time.Now()); err != nil {
		return operation.Result{}, fault.Wrap(operation.ErrorCodeFailed, err.Error(), err)
	}
	return marshalRecord(map[string]any{"status": "ok"})
}

func (o *Operations) handleVerify(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.cfg == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "storage verify requires a configuration")
	}
	var in struct {
		Input string `json:"input"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "invalid verify input")
	}
	_, artifactRoot, _, err := storage.ResolvePaths(o.cfg)
	if err != nil {
		return operation.Result{}, err
	}
	start := time.Now()
	report, err := storage.VerifyBackupSet(ctx, in.Input, artifactRoot, storage.VerifyBackupOptions{
		LiveDB:              o.db,
		ExternalKEKResolver: o.externalKEKResolver,
		AllowOfflineExtKEK:  o.externalKEKResolver == nil,
	})
	if err != nil {
		if _, ok := fault.CodeOf[storage.ErrorCode](err); ok {
			return operation.Result{}, err
		}
		if fault.HasCode(err, sqlite.ErrorCodeSchemaIncompatible) {
			return operation.Result{}, err
		}
		return operation.Result{}, fault.Wrap(storage.ErrorCodeBackupInvalid, "storage verification failed", err)
	}
	o.logger.InfoContext(ctx, "storage verification complete",
		"component", "storage",
		"operation", "verify",
		"duration_ms", time.Since(start).Milliseconds(),
		"sessions", report.Sessions,
		"events", report.Events,
		"dedupe_keys", report.DedupeKeys,
		"artifact_refs", report.ArtifactRefs,
		"verified_blobs", report.VerifiedBlobs,
		"checksum_mismatches", len(report.ChecksumMismatches),
		"missing_blobs", len(report.MissingBlobFiles),
	)
	if report.Status != storage.BackupVerificationOK || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return operation.Result{}, storage.Errorf(storage.ErrorCodeBackupInvalid, "storage verification failed: %d checksum mismatches, %d missing blobs", len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}
	return marshalRecord(map[string]any{
		"sessions":            report.Sessions,
		"events":              report.Events,
		"dedupe_keys":         report.DedupeKeys,
		"artifact_refs":       report.ArtifactRefs,
		"verified_blobs":      report.VerifiedBlobs,
		"checksum_mismatches": len(report.ChecksumMismatches),
		"missing_blobs":       len(report.MissingBlobFiles),
	})
}

func collectCutoff(before string) (time.Time, error) {
	if before == "" {
		return time.Now().Add(-storage.CollectGracePeriod), nil
	}
	cutoff, err := time.Parse(time.RFC3339, before)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --before %q: %w", before, err)
	}
	return cutoff, nil
}

func marshalRecord(data map[string]any) (operation.Result, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "failed to encode storage result")
	}
	return operation.Result{Data: raw}, nil
}
