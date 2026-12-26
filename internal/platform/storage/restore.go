package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
)

func jsonHashNew() hash.Hash {
	return sha256.New()
}

type RestoreOptions struct {
	Force      bool
	Exact      bool
	ConfigPath string
}

func Restore(ctx context.Context, backupDir, artifactRoot, liveDBPath string, opts RestoreOptions) (RestoreReport, error) {
	report, err := VerifyRestore(ctx, backupDir, artifactRoot)
	if err != nil {
		return RestoreReport{}, err
	}
	if report.Status == BackupVerificationDamaged || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return RestoreReport{}, Errorf(ErrorCodeBackupInvalid, "backup verification found %d checksum mismatches and %d missing blobs", len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}
	allowOverwrite := opts.Force || opts.Exact
	if !allowOverwrite {
		if _, err := os.Stat(liveDBPath); err == nil {
			return RestoreReport{}, Errorf(ErrorCodeRestoreLocked, "live database exists; restore requires --exact")
		} else if !errors.Is(err, os.ErrNotExist) {
			return RestoreReport{}, fmt.Errorf("inspect live database path: %w", err)
		}
	}
	src := filepath.Join(backupDir, backupDatabaseFilename)
	if err := removeWALSidecars(liveDBPath); err != nil {
		return RestoreReport{}, fmt.Errorf("remove stale WAL sidecars: %w", err)
	}
	if err := copyFileSynced(ctx, src, liveDBPath); err != nil {
		return RestoreReport{}, fmt.Errorf("restore live database: %w", err)
	}
	if err := removeWALSidecars(liveDBPath); err != nil {
		return RestoreReport{}, fmt.Errorf("clean WAL sidecars after restore: %w", err)
	}
	if opts.Exact {
		dataRoot := filepath.Dir(liveDBPath)
		srcMatrix := filepath.Join(backupDir, backupMatrixE2EEFilename)
		if info, statErr := os.Lstat(srcMatrix); statErr == nil && info.Mode().IsRegular() {
			dstMatrix := filepath.Join(dataRoot, backupMatrixE2EEFilename)
			_ = removeWALSidecars(dstMatrix)
			if err := copyFileSynced(ctx, srcMatrix, dstMatrix); err != nil {
				return RestoreReport{}, fmt.Errorf("restore matrix_e2ee.db: %w", err)
			}
			_ = removeWALSidecars(dstMatrix)
		}
		srcKeys := filepath.Join(backupDir, backupKeysSubdir)
		if info, statErr := os.Lstat(srcKeys); statErr == nil && info.IsDir() {
			if err := restoreKeysDirExact(srcKeys, dataRoot); err != nil {
				return RestoreReport{}, fmt.Errorf("restore keys: %w", err)
			}
		}
		srcConfigDir := filepath.Join(backupDir, backupConfigSubdir)
		for _, subName := range []string{"skills", "personas"} {
			srcSub := filepath.Join(srcConfigDir, subName)
			if info, statErr := os.Lstat(srcSub); statErr == nil && info.IsDir() {
				dstSub := filepath.Join(dataRoot, subName)
				_ = os.RemoveAll(dstSub)
				if err := copyDirTreeStrict(srcSub, dstSub, subName, 0o600, nil); err != nil {
					return RestoreReport{}, fmt.Errorf("restore %s: %w", subName, err)
				}
			}
		}
		for _, regName := range []string{"plugins.json", "plugin-registry.json", "prices.yaml"} {
			srcFile := filepath.Join(srcConfigDir, regName)
			if info, statErr := os.Lstat(srcFile); statErr == nil && info.Mode().IsRegular() {
				if err := copyRegularFileSynced(srcFile, filepath.Join(dataRoot, regName), 0o600); err != nil {
					return RestoreReport{}, fmt.Errorf("restore %s: %w", regName, err)
				}
			}
		}
		if cfgDst := opts.ConfigPath; cfgDst != "" {
			srcCfg := filepath.Join(srcConfigDir, "config.yaml")
			if info, statErr := os.Lstat(srcCfg); statErr == nil && info.Mode().IsRegular() {
				if err := os.MkdirAll(filepath.Dir(cfgDst), 0o700); err != nil {
					return RestoreReport{}, fmt.Errorf("create config directory for restore: %w", err)
				}
				if err := copyRegularFileSynced(srcCfg, cfgDst, 0o600); err != nil {
					return RestoreReport{}, fmt.Errorf("restore config.yaml: %w", err)
				}
				if err := syncPath(filepath.Dir(cfgDst)); err != nil {
					return RestoreReport{}, fmt.Errorf("fsync config directory after restore: %w", err)
				}
			}
		}
	}
	if err := syncPath(filepath.Dir(liveDBPath)); err != nil {
		return RestoreReport{}, fmt.Errorf("fsync live database directory: %w", err)
	}
	return report, nil
}

func removeWALSidecars(liveDBPath string) error {
	dir := filepath.Dir(liveDBPath)
	base := filepath.Base(liveDBPath)
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = root.Close() }()
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := root.Remove(base + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func copyFileSynced(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := copyWithContext(ctx, tmp, in); err != nil {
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
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	removeTmp = false
	return syncPath(dir)
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return written, err
			}
			written += int64(n)
		}
		if readErr == io.EOF {
			return written, nil
		}
		if readErr != nil {
			return written, readErr
		}
	}
}

type BackupStore interface {
	CreateBackup(ctx context.Context, destDir string) (BackupManifest, error)
	VerifyBackup(ctx context.Context, backupDir string) (BackupManifest, error)
	RestoreBackup(ctx context.Context, backupDir string, opts RestoreOptions) error
}

type sqliteBackupStore struct {
	db           *sql.DB
	artifactRoot string
	liveDBPath   string
}

func NewBackupStore(db *sql.DB, artifactRoot, liveDBPath string) BackupStore {
	return &sqliteBackupStore{db: db, artifactRoot: artifactRoot, liveDBPath: liveDBPath}
}

func (s *sqliteBackupStore) CreateBackup(ctx context.Context, destDir string) (BackupManifest, error) {
	return Backup(ctx, s.db, destDir)
}

func (s *sqliteBackupStore) VerifyBackup(ctx context.Context, backupDir string) (BackupManifest, error) {
	report, err := VerifyRestore(ctx, backupDir, s.artifactRoot)
	if err != nil {
		return BackupManifest{}, err
	}
	if report.Status == BackupVerificationDamaged || len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		return BackupManifest{}, Errorf(ErrorCodeBackupInvalid, "backup verification found %d checksum mismatches and %d missing blobs", len(report.ChecksumMismatches), len(report.MissingBlobFiles))
	}
	data, err := os.ReadFile(filepath.Join(backupDir, backupManifestFilename))
	if err != nil {
		return BackupManifest{}, backupFail("read backup manifest", err, filepath.Join(backupDir, backupManifestFilename))
	}
	var manifest BackupManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return BackupManifest{}, fmt.Errorf("parse backup manifest: %w", err)
	}
	return manifest, nil
}

func (s *sqliteBackupStore) RestoreBackup(ctx context.Context, backupDir string, opts RestoreOptions) error {
	_, err := Restore(ctx, backupDir, s.artifactRoot, s.liveDBPath, opts)
	return err
}
