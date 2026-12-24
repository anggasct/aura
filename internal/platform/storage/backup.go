package storage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	backupDatabaseFilename = "aura.db"
	backupManifestFilename = "manifest.json"
	backupDirPrefix        = "backup-"
)

func BackupSnapshotDirName(now time.Time) string {
	return backupDirPrefix + now.UTC().Format("20060102T150405.000000000Z")
}

func LastBackupTime(backupDir string) (time.Time, error) {
	if strings.TrimSpace(backupDir) == "" {
		return time.Time{}, fs.ErrNotExist
	}
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return time.Time{}, err
	}
	var newest time.Time
	for _, entry := range entries {
		if !entry.IsDir() || !hasCompleteBackupFiles(root, entry.Name()) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	if newest.IsZero() {
		return time.Time{}, fs.ErrNotExist
	}
	return newest, nil
}

func hasCompleteBackupFiles(root *os.Root, dirName string) bool {
	sub, err := root.OpenRoot(dirName)
	if err != nil {
		return false
	}
	defer func() { _ = sub.Close() }()
	if _, err := sub.Stat(backupDatabaseFilename); err != nil {
		return false
	}
	if _, err := sub.Stat(backupManifestFilename); err != nil {
		return false
	}
	return true
}

func PruneBackups(backupDir string, retention int) (int, error) {
	if strings.TrimSpace(backupDir) == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "backup directory is required")
	}
	if retention < 1 {
		return 0, fault.New(ErrorCodeInvalidArgument, "backup retention must be at least 1")
	}
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, backupFail("list backup directory", err, backupDir)
	}
	type backupEntry struct {
		name    string
		modTime time.Time
	}
	var backups []backupEntry
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, backupDirPrefix) || strings.ContainsAny(name, `/\`) {
			continue
		}
		if !hasBackupSnapshotFiles(root, name) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		backups = append(backups, backupEntry{name: name, modTime: info.ModTime()})
	}
	if len(backups) <= retention {
		return 0, nil
	}
	slices.SortFunc(backups, func(a, b backupEntry) int {
		if c := b.modTime.Compare(a.modTime); c != 0 {
			return c
		}
		return cmp.Compare(b.name, a.name)
	})
	pruned := 0
	for _, old := range backups[retention:] {
		target := filepath.Join(backupDir, old.name)
		if rmErr := os.RemoveAll(target); rmErr != nil {
			return pruned, backupFail("prune old backup", rmErr, target)
		}
		pruned++
	}
	if pruned > 0 {
		if syncErr := syncPath(backupDir); syncErr != nil {
			return pruned, backupFail("fsync backup directory", syncErr, backupDir)
		}
	}
	return pruned, nil
}

func hasBackupSnapshotFiles(root *os.Root, dirName string) bool {
	sub, err := root.OpenRoot(dirName)
	if err != nil {
		return false
	}
	defer func() { _ = sub.Close() }()
	if _, err := sub.Stat(backupDatabaseFilename); err == nil {
		return true
	}
	if _, err := sub.Stat(backupManifestFilename); err == nil {
		return true
	}
	return false
}

type BackupBlobEntry struct {
	Digest       string `json:"Digest"`
	SizeBytes    int64  `json:"SizeBytes"`
	RelativePath string `json:"RelativePath"`
}

type BackupManifest struct {
	CreatedAt time.Time         `json:"CreatedAt"`
	Blobs     []BackupBlobEntry `json:"Blobs"`
}

func Backup(ctx context.Context, db *sql.DB, destDir string) (BackupManifest, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return BackupManifest{}, fmt.Errorf("create backup directory: %w", err)
	}

	dbDest := filepath.Join(destDir, backupDatabaseFilename)
	if _, err := os.Stat(dbDest); err == nil {
		return BackupManifest{}, errBackupDestinationConflict()
	}

	tmp, err := os.CreateTemp(destDir, backupDatabaseFilename+".tmp-*")
	if err != nil {
		return BackupManifest{}, backupFail("create backup temp file", err, destDir)
	}
	tmpDest := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpDest)
		return BackupManifest{}, backupFail("close backup temp file", err, tmpDest)
	}
	if err := os.Remove(tmpDest); err != nil {
		return BackupManifest{}, backupFail("prepare backup temp file", err, tmpDest)
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, tmpDest); err != nil {
		_ = os.Remove(tmpDest)
		return BackupManifest{}, classify(backupFail("create backup snapshot", err, tmpDest))
	}
	if err := syncPath(tmpDest); err != nil {
		_ = os.Remove(tmpDest)
		return BackupManifest{}, backupFail("fsync backup snapshot", err, tmpDest)
	}
	if _, err := os.Stat(dbDest); err == nil {
		_ = os.Remove(tmpDest)
		return BackupManifest{}, errBackupDestinationConflict()
	}
	if err := os.Rename(tmpDest, dbDest); err != nil {
		_ = os.Remove(tmpDest)
		return BackupManifest{}, backupFail("move backup snapshot into place", err, tmpDest, dbDest)
	}
	if err := os.Chmod(dbDest, 0o600); err != nil {
		return BackupManifest{}, backupFail("secure backup snapshot", err, dbDest)
	}
	if err := syncPath(destDir); err != nil {
		return BackupManifest{}, backupFail("fsync backup directory", err, destDir)
	}

	snap, err := sqlite.OpenReadOnly(ctx, dbDest)
	if err != nil {
		return BackupManifest{}, backupFail("open backup snapshot", err, dbDest)
	}
	defer func() { _ = snap.Close() }()

	rows, err := snap.QueryContext(ctx, `SELECT digest, size_bytes, relative_path FROM blob ORDER BY digest`)
	if err != nil {
		return BackupManifest{}, classify(fmt.Errorf("list blobs for manifest: %w", err))
	}
	defer func() { _ = rows.Close() }()

	manifest := BackupManifest{CreatedAt: time.Now().UTC()}
	for rows.Next() {
		var e BackupBlobEntry
		if err := rows.Scan(&e.Digest, &e.SizeBytes, &e.RelativePath); err != nil {
			return BackupManifest{}, classify(fmt.Errorf("scan blob for manifest: %w", err))
		}
		manifest.Blobs = append(manifest.Blobs, e)
	}
	if err := rows.Err(); err != nil {
		return BackupManifest{}, classify(fmt.Errorf("list blobs for manifest: %w", err))
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupManifest{}, fmt.Errorf("marshal backup manifest: %w", err)
	}
	if err := writeSynced(filepath.Join(destDir, backupManifestFilename+".tmp"), filepath.Join(destDir, backupManifestFilename), data); err != nil {
		return BackupManifest{}, backupFail("write backup manifest", err, filepath.Join(destDir, backupManifestFilename), filepath.Join(destDir, backupManifestFilename+".tmp"))
	}
	if err := syncPath(destDir); err != nil {
		return BackupManifest{}, backupFail("fsync backup directory", err, destDir)
	}
	return manifest, nil
}

type RestoreReport struct {
	Sessions           int
	Events             int
	DedupeKeys         int
	ArtifactRefs       int
	VerifiedBlobs      int
	ChecksumMismatches []string
	MissingBlobFiles   []string
}

func ReadBackupManifest(backupDir string) (BackupManifest, error) {
	path := filepath.Join(backupDir, backupManifestFilename)
	data, err := os.ReadFile(path)
	if err != nil {
		return BackupManifest{}, backupFail("read backup manifest", err, path)
	}
	var manifest BackupManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return BackupManifest{}, fmt.Errorf("parse backup manifest: %w", err)
	}
	return manifest, nil
}

func VerifyRestore(ctx context.Context, backupDir, artifactRoot string) (RestoreReport, error) {
	manifest, err := ReadBackupManifest(backupDir)
	if err != nil {
		return RestoreReport{}, err
	}

	dbPath := filepath.Join(backupDir, backupDatabaseFilename)
	if err := sqlite.CheckCompatibility(ctx, dbPath); err != nil {
		return RestoreReport{}, backupFail("check restored database compatibility", err, dbPath)
	}
	db, err := sqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return RestoreReport{}, backupFail("open restored database", err, dbPath)
	}
	defer func() { _ = db.Close() }()

	counts, err := turnstore.CountRows(ctx, db)
	if err != nil {
		return RestoreReport{}, err
	}
	report := RestoreReport{
		Sessions:   counts.Sessions,
		Events:     counts.Events,
		DedupeKeys: counts.DedupeKeys,
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_ref`).Scan(&report.ArtifactRefs); err != nil {
		return RestoreReport{}, classify(fmt.Errorf("count artifact refs: %w", err))
	}

	for _, blob := range manifest.Blobs {
		absPath, err := resolveRootedPath(artifactRoot, blob.RelativePath)
		if err != nil {
			return RestoreReport{}, err
		}
		digest, err := checksumFile(absPath)
		if err != nil {
			if os.IsNotExist(err) {
				report.MissingBlobFiles = append(report.MissingBlobFiles, blob.Digest)
				continue
			}
			return RestoreReport{}, backupFail("checksum blob", err, absPath)
		}
		if digest != blob.Digest {
			report.ChecksumMismatches = append(report.ChecksumMismatches, blob.Digest)
			continue
		}
		report.VerifiedBlobs++
	}
	return report, nil
}

func checksumFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func errBackupDestinationConflict() error {
	return fault.New(ErrorCodeBackupDestinationConflict, "backup database already exists")
}

func backupFail(prefix string, cause error, paths ...string) error {
	return &redactedError{prefix: prefix, cause: cause, paths: paths}
}

type redactedError struct {
	prefix string
	cause  error
	paths  []string
}

func (e *redactedError) Error() string {
	msg := e.prefix + ": " + e.cause.Error()
	for _, p := range e.paths {
		msg = strings.ReplaceAll(msg, p, filepath.Base(p))
	}
	return msg
}

func (e *redactedError) Unwrap() error { return e.cause }

func syncPath(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}

func writeSynced(tmpPath, finalPath string, data []byte) error {
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, finalPath)
}
