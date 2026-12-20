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
	DB            *sql.DB
	ArtifactRoot  string
	BackupDir     string
	VaultVerifier VaultVerifier
	Now           func() time.Time
}

type RestoreDrillRecord struct {
	VerifiedAt           time.Time `json:"verified_at"`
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

	tmpDir, err := os.MkdirTemp(opts.BackupDir, ".restore-drill-*")
	if err != nil {
		return RestoreDrillRecord{}, backupFail("create restore drill temp directory", err, opts.BackupDir)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	backupSubdir := filepath.Join(tmpDir, "backup")
	restoreSubdir := filepath.Join(tmpDir, "restore")
	if err := os.MkdirAll(restoreSubdir, 0o700); err != nil {
		return RestoreDrillRecord{}, backupFail("create restore drill target directory", err, restoreSubdir)
	}

	liveIntegrity, err := sqlite.VerifyIntegrity(ctx, opts.DB)
	if err != nil {
		return RestoreDrillRecord{}, fmt.Errorf("inspect live database schema version: %w", err)
	}

	if _, err := Backup(ctx, opts.DB, backupSubdir); err != nil {
		return RestoreDrillRecord{}, err
	}

	restoredDBPath := filepath.Join(restoreSubdir, backupDatabaseFilename)
	report, err := Restore(ctx, backupSubdir, opts.ArtifactRoot, restoredDBPath, RestoreOptions{Force: false})
	if err != nil {
		return RestoreDrillRecord{}, err
	}

	restoredDB, err := sqlite.OpenReadOnly(ctx, restoredDBPath)
	if err != nil {
		return RestoreDrillRecord{}, backupFail("open restored drill database", err, restoredDBPath)
	}
	defer func() { _ = restoredDB.Close() }()

	integrity, err := sqlite.VerifyIntegrity(ctx, restoredDB)
	if err != nil {
		return RestoreDrillRecord{}, fmt.Errorf("verify restored drill database integrity: %w", err)
	}
	if !integrity.IntegrityOK {
		return RestoreDrillRecord{}, Errorf(ErrorCodeBackupInvalid, "restored database failed integrity check")
	}
	if !integrity.ForeignKeysOK {
		return RestoreDrillRecord{}, Errorf(ErrorCodeBackupInvalid, "restored database failed foreign key check (%d violations)", integrity.ForeignKeyRows)
	}
	if integrity.SchemaVersion != liveIntegrity.SchemaVersion {
		return RestoreDrillRecord{}, Errorf(ErrorCodeBackupInvalid, "restored schema version %d does not match live schema version %d", integrity.SchemaVersion, liveIntegrity.SchemaVersion)
	}

	vaultVerified := 0
	if opts.VaultVerifier != nil {
		vaultVerified, err = opts.VaultVerifier(ctx, restoredDB)
		if err != nil {
			return RestoreDrillRecord{}, fault.Wrap(ErrorCodeBackupInvalid, "restored vault decryption check failed", err)
		}
	}

	record := RestoreDrillRecord{
		VerifiedAt:           nowFunc().UTC(),
		SchemaVersion:        integrity.SchemaVersion,
		BlobCount:            report.VerifiedBlobs,
		VaultSecretsVerified: vaultVerified,
		IntegrityOK:          integrity.IntegrityOK,
		ForeignKeysOK:        integrity.ForeignKeysOK,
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
