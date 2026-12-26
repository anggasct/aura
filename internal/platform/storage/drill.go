package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const LastRestoreDrillFilename = "last-restore-drill.json"

type VaultVerifier func(ctx context.Context, restoredDB *sql.DB) (int, error)

type RestoreDrillOptions struct {
	DB                  *sql.DB
	ArtifactRoot        string
	BackupDir           string
	VaultVerifier       VaultVerifier
	ExternalKEKResolver func() ([]byte, error)
	Now                 func() time.Time
}

type RestoreDrillRecord struct {
	VerifiedAt           time.Time `json:"verified_at"`
	BackupID             string    `json:"backup_id,omitempty"`
	SchemaVersion        int       `json:"schema_version"`
	BlobCount            int       `json:"blob_count"`
	VaultSecretsVerified int       `json:"vault_secrets_verified"`
	IntegrityOK          bool      `json:"integrity_ok"`
	ForeignKeysOK        bool      `json:"foreign_keys_ok"`
	DurationMS           int64     `json:"duration_ms"`
}

func RunRestoreDrill(ctx context.Context, opts *RestoreDrillOptions) (RestoreDrillRecord, error) {
	if opts == nil {
		return RestoreDrillRecord{}, errNilArgument("restore drill options")
	}
	if opts.DB == nil {
		return RestoreDrillRecord{}, errNilArgument("database handle")
	}
	if opts.BackupDir == "" {
		return RestoreDrillRecord{}, fault.New(ErrorCodeInvalidArgument, "backup directory must not be empty")
	}

	nowFunc := opts.Now
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	start := time.Now()

	if err := os.MkdirAll(opts.BackupDir, 0o700); err != nil {
		return RestoreDrillRecord{}, backupFail("create backup directory", err, opts.BackupDir)
	}

	liveIntegrity, err := sqlite.VerifyIntegrity(ctx, opts.DB)
	if err != nil {
		return RestoreDrillRecord{}, fmt.Errorf("inspect live database schema version: %w", err)
	}

	existingSets, _ := ListBackups(opts.BackupDir)
	var targetDir string
	var backupID string
	var cleanupTmp func()
	if len(existingSets) > 0 {
		targetDir = existingSets[0].Path
		backupID = existingSets[0].ID
		cleanupTmp = func() {}
	} else {
		tmpDir, tmpErr := os.MkdirTemp(opts.BackupDir, ".restore-drill-*")
		if tmpErr != nil {
			return RestoreDrillRecord{}, backupFail("create restore drill temp directory", tmpErr, opts.BackupDir)
		}
		cleanupTmp = func() { _ = os.RemoveAll(tmpDir) }
		targetDir = filepath.Join(tmpDir, "backup")
		if _, bErr := Backup(ctx, opts.DB, targetDir); bErr != nil {
			cleanupTmp()
			return RestoreDrillRecord{}, bErr
		}
	}
	defer cleanupTmp()

	var vaultFn func(ctx context.Context, db *sql.DB, resolveKEK func() ([]byte, error)) (int, error)
	if opts.VaultVerifier != nil {
		vaultFn = func(vCtx context.Context, vDB *sql.DB, _ func() ([]byte, error)) (int, error) {
			return opts.VaultVerifier(vCtx, vDB)
		}
	}
	report, err := VerifyBackupSet(ctx, targetDir, opts.ArtifactRoot, VerifyBackupOptions{
		LiveDB:              opts.DB,
		ExternalKEKResolver: opts.ExternalKEKResolver,
		VaultVerifier:       vaultFn,
		UpdateManifest:      backupID != "",
		Now:                 nowFunc,
	})
	if err != nil {
		return RestoreDrillRecord{}, err
	}
	if report.Status != BackupVerificationOK || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return RestoreDrillRecord{}, Errorf(ErrorCodeBackupInvalid, "backup drill verification failed: %s", report.FailureReason)
	}
	if backupID == "" && report.SchemaVersion != liveIntegrity.SchemaVersion {
		return RestoreDrillRecord{}, Errorf(ErrorCodeBackupInvalid, "restored schema version %d does not match live schema version %d", report.SchemaVersion, liveIntegrity.SchemaVersion)
	}

	record := RestoreDrillRecord{
		VerifiedAt:           nowFunc().UTC(),
		BackupID:             backupID,
		SchemaVersion:        report.SchemaVersion,
		BlobCount:            report.VerifiedBlobs,
		VaultSecretsVerified: report.VerifiedVaultRows,
		IntegrityOK:          true,
		ForeignKeysOK:        true,
		DurationMS:           time.Since(start).Milliseconds(),
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return RestoreDrillRecord{}, fmt.Errorf("marshal restore drill record: %w", err)
	}
	encoded = append(encoded, '\n')

	recordPath := filepath.Join(opts.BackupDir, LastRestoreDrillFilename)
	if err := writeUniqueSynced(opts.BackupDir, LastRestoreDrillFilename, encoded); err != nil {
		return RestoreDrillRecord{}, backupFail("write restore drill record", err, recordPath, opts.BackupDir)
	}
	if err := syncPath(opts.BackupDir); err != nil {
		return RestoreDrillRecord{}, backupFail("fsync backup directory after restore drill", err, opts.BackupDir)
	}
	return record, nil
}

func writeUniqueSynced(dir, filename string, data []byte) error {
	tmp, err := os.CreateTemp(dir, filename+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, filename)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func ReadLastRestoreDrill(backupDir string) (RestoreDrillRecord, error) {
	if backupDir == "" {
		return RestoreDrillRecord{}, fault.New(ErrorCodeInvalidArgument, "backup directory must not be empty")
	}
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		return RestoreDrillRecord{}, backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(LastRestoreDrillFilename)
	if err != nil {
		return RestoreDrillRecord{}, backupFail("read restore drill record", err, LastRestoreDrillFilename)
	}
	var record RestoreDrillRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return RestoreDrillRecord{}, fmt.Errorf("parse restore drill record: %w", err)
	}
	return record, nil
}
