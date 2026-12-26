package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const CollectGracePeriod = 24 * time.Hour

type ReconciliationReport = ReconcileReport

type CollectionReport struct {
	DeletedBlobs int
	FreedBytes   int64
	PinnedBlobs  int
}

type Reconciler interface {
	Inspect(ctx context.Context) (ReconciliationReport, error)
	Collect(ctx context.Context, before time.Time) (CollectionReport, error)
}

type sqliteReconciler struct {
	db        *sql.DB
	root      string
	backupDir string
}

func NewReconciler(db *sql.DB, root string) Reconciler {
	return &sqliteReconciler{db: db, root: root}
}

func NewReconcilerWithBackups(db *sql.DB, root, backupDir string) Reconciler {
	return &sqliteReconciler{db: db, root: root, backupDir: backupDir}
}

func (r *sqliteReconciler) Inspect(ctx context.Context) (ReconciliationReport, error) {
	return Reconcile(ctx, r.db, r.root)
}

func (r *sqliteReconciler) Collect(ctx context.Context, before time.Time) (CollectionReport, error) {
	return CollectWithBackupDir(ctx, r.db, r.root, r.backupDir, before)
}

func Collect(ctx context.Context, db *sql.DB, root string, before time.Time) (CollectionReport, error) {
	backupDir := ""
	if strings.TrimSpace(root) != "" {
		candidate := filepath.Join(root, DefaultBackupDirName)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			backupDir = candidate
		}
	}
	return CollectWithBackupDir(ctx, db, root, backupDir, before)
}

func CollectWithBackupDir(ctx context.Context, db *sql.DB, root, backupDir string, before time.Time) (CollectionReport, error) {
	pinned, err := collectPinnedBackupBlobs(backupDir)
	if err != nil {
		return CollectionReport{}, err
	}
	erased, err := ListErasedBlobs(ctx, db)
	if err != nil {
		return CollectionReport{}, err
	}

	candidates, err := collectionCandidates(ctx, db, before)
	if err != nil {
		return CollectionReport{}, err
	}

	var report CollectionReport
	if len(candidates) == 0 {
		return report, nil
	}
	if err := sqlite.RunInTx(ctx, db, func(ctx context.Context) error {
		stmt, err := sqlite.Conn(ctx, db).PrepareContext(ctx, `DELETE FROM blob WHERE digest = ? AND NOT EXISTS
			(SELECT 1 FROM artifact_ref r WHERE r.blob_digest = ?)`)
		if err != nil {
			return classify(err)
		}
		defer func() { _ = stmt.Close() }()

		for _, c := range candidates {
			normDigest := strings.ToLower(strings.TrimSpace(c.digest))
			_, isErased := erased[normDigest]
			if !isErased {
				if _, isPinned := pinned[normDigest]; isPinned {
					report.PinnedBlobs++
					continue
				}
			}
			res, err := stmt.ExecContext(ctx, c.digest, c.digest)
			if err != nil {
				return classify(err)
			}
			matched, err := res.RowsAffected()
			if err != nil {
				return classify(fmt.Errorf("rows affected for blob %s: %w", c.digest, err))
			}
			if matched == 0 {
				continue
			}
			absPath, err := resolveRootedPath(root, c.relativePath)
			if err != nil {
				return err
			}
			if err := os.Remove(absPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove unreferenced blob %s: %w", c.digest, err)
			}
			report.DeletedBlobs++
			report.FreedBytes += c.size
		}
		return nil
	}); err != nil {
		return CollectionReport{}, err
	}
	return report, nil
}

func collectPinnedBackupBlobs(backupDir string) (map[string]struct{}, error) {
	pinned := map[string]struct{}{}
	if strings.TrimSpace(backupDir) == "" {
		return pinned, nil
	}
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return pinned, nil
		}
		return nil, backupFail("open backup directory for retention pins", err, backupDir)
	}
	defer func() { _ = root.Close() }()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, backupFail("list backup directory for retention pins", err, backupDir)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !isManagedBackupDirName(name) {
			continue
		}
		sub, openErr := root.OpenRoot(name)
		if openErr != nil {
			return nil, Errorf(ErrorCodeBackupInvalid, "cannot open kept backup %s while collecting blobs", name)
		}
		manifest, mErr := readBackupManifestFromRoot(sub)
		if mErr != nil {
			_ = sub.Close()
			return nil, Errorf(ErrorCodeBackupInvalid, "cannot read manifest of kept backup %s while collecting blobs", name)
		}
		if manifest.Version >= BackupManifestVersion2 {
			files, fErr := readBackupFilesFromRoot(sub)
			_ = sub.Close()
			if fErr != nil {
				return nil, Errorf(ErrorCodeBackupInvalid, "cannot read files.json of kept backup %s while collecting blobs", name)
			}
			for _, f := range files {
				if d := strings.ToLower(strings.TrimSpace(f.Digest)); d != "" {
					pinned[d] = struct{}{}
				}
			}
			continue
		}
		_ = sub.Close()
		for _, b := range manifest.Blobs {
			if d := strings.ToLower(strings.TrimSpace(b.Digest)); d != "" {
				pinned[d] = struct{}{}
			}
		}
	}
	return pinned, nil
}

type collectionCandidate struct {
	digest       string
	size         int64
	relativePath string
}

func collectionCandidates(ctx context.Context, db *sql.DB, before time.Time) ([]collectionCandidate, error) {
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, `SELECT digest, size_bytes, relative_path FROM blob b
		WHERE NOT EXISTS (SELECT 1 FROM artifact_ref r WHERE r.blob_digest = b.digest)
		AND b.created_at < ?`, sqlite.FormatTime(before))
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()

	var candidates []collectionCandidate
	for rows.Next() {
		var c collectionCandidate
		if err := rows.Scan(&c.digest, &c.size, &c.relativePath); err != nil {
			return nil, classify(fmt.Errorf("scan collectible blob: %w", err))
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("scan collectible blobs: %w", err))
	}
	return candidates, nil
}
