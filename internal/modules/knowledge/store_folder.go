package knowledge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const selectFolderColumns = `f.id, f.collection, f.root_path, f.sync_interval_seconds, f.max_files, f.created_at, f.last_synced_at, coalesce(f.last_error, '')`

func scanFolder(row rowScanner) (FolderRecord, error) {
	var folder FolderRecord
	var created string
	var lastSynced sql.NullString
	if err := row.Scan(
		&folder.ID,
		&folder.Collection,
		&folder.RootPath,
		&folder.SyncIntervalSeconds,
		&folder.MaxFiles,
		&created,
		&lastSynced,
		&folder.LastError,
	); err != nil {
		return FolderRecord{}, err
	}
	parsedCreated, err := sqlite.ParseTime(created)
	if err != nil {
		return FolderRecord{}, fmt.Errorf("parse knowledge folder time: %w", err)
	}
	folder.CreatedAt = parsedCreated
	if parsed, ok, err := parseOptionalTime(lastSynced); err != nil {
		return FolderRecord{}, fmt.Errorf("parse knowledge folder sync time: %w", err)
	} else if ok {
		folder.LastSyncedAt = &parsed
	}
	return folder, nil
}

func pathsOverlap(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	return isSubPath(ca, cb) || isSubPath(cb, ca)
}

func isSubPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func listFolderPaths(ctx context.Context, conn sqlite.Querier, collection string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT root_path FROM kb_folder WHERE collection = ?`, collection)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list knowledge folders: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan knowledge folder path: %w", err))
		}
		out = append(out, existing)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list knowledge folders: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) AddFolder(ctx context.Context, write *FolderWrite) (FolderRecord, error) {
	if s == nil || s.db == nil {
		return FolderRecord{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if write == nil || write.Collection == "" || write.RootPath == "" || write.CreatedAt.IsZero() {
		return FolderRecord{}, Errorf(ErrorCodeInvalidArgument, "folder write fields are required")
	}
	if write.SyncIntervalSeconds < 0 || write.MaxFiles < 1 || write.MaxFiles > maxFolderFiles {
		return FolderRecord{}, Errorf(ErrorCodeInvalidArgument, "folder limits are out of range")
	}
	var created FolderRecord
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		stamp := sqlite.FormatTime(write.CreatedAt.UTC())
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO kb_collection (id, generation, created_at) VALUES (?, 0, ?) ON CONFLICT(id) DO NOTHING`,
			write.Collection, stamp); err != nil {
			return sqlite.Classify(fmt.Errorf("ensure knowledge collection: %w", err))
		}
		existingPaths, err := listFolderPaths(txCtx, conn, write.Collection)
		if err != nil {
			return err
		}
		for _, existing := range existingPaths {
			if pathsOverlap(existing, write.RootPath) {
				return Errorf(ErrorCodeFolderExists, "folder overlaps an existing folder in collection")
			}
		}
		id := newKBID("kbf_")
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO kb_folder (id, collection, root_path, sync_interval_seconds, max_files, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			id, write.Collection, write.RootPath, write.SyncIntervalSeconds, write.MaxFiles, stamp); err != nil {
			classified := sqlite.Classify(fmt.Errorf("insert knowledge folder: %w", err))
			if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) {
				return Errorf(ErrorCodeFolderExists, "folder is already registered in collection")
			}
			return classified
		}
		created = FolderRecord{
			ID:                  id,
			Collection:          write.Collection,
			RootPath:            write.RootPath,
			SyncIntervalSeconds: write.SyncIntervalSeconds,
			MaxFiles:            write.MaxFiles,
			CreatedAt:           write.CreatedAt.UTC(),
		}
		return nil
	})
	if err != nil {
		return FolderRecord{}, err
	}
	return created, nil
}

func (s *SQLiteStore) ListFolders(ctx context.Context, collection string) ([]FolderRecord, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	var rows *sql.Rows
	var err error
	if collection != "" {
		rows, err = conn.QueryContext(ctx,
			`SELECT `+selectFolderColumns+` FROM kb_folder f WHERE f.collection = ? ORDER BY f.collection, f.id`, collection)
	} else {
		rows, err = conn.QueryContext(ctx,
			`SELECT `+selectFolderColumns+` FROM kb_folder f ORDER BY f.collection, f.id`)
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list knowledge folders: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []FolderRecord
	for rows.Next() {
		folder, err := scanFolder(rows)
		if err != nil {
			return nil, fmt.Errorf("scan knowledge folder: %w", err)
		}
		out = append(out, folder)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list knowledge folders: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) GetFolder(ctx context.Context, collection, folderID string) (FolderRecord, bool, error) {
	if s == nil || s.db == nil {
		return FolderRecord{}, false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	folder, err := scanFolder(sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+selectFolderColumns+` FROM kb_folder f WHERE f.collection = ? AND f.id = ?`, collection, folderID))
	if errors.Is(err, sql.ErrNoRows) {
		return FolderRecord{}, false, nil
	}
	if err != nil {
		return FolderRecord{}, false, sqlite.Classify(fmt.Errorf("get knowledge folder: %w", err))
	}
	return folder, true, nil
}

func (s *SQLiteStore) ListDueFolders(ctx context.Context, now time.Time) ([]FolderRecord, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectFolderColumns+` FROM kb_folder f WHERE f.sync_interval_seconds > 0 ORDER BY f.id`)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list due knowledge folders: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var due []FolderRecord
	nowUTC := now.UTC()
	for rows.Next() {
		folder, err := scanFolder(rows)
		if err != nil {
			return nil, fmt.Errorf("scan knowledge folder: %w", err)
		}
		if folder.LastSyncedAt == nil || !nowUTC.Before(folder.LastSyncedAt.Add(time.Duration(folder.SyncIntervalSeconds)*time.Second)) {
			due = append(due, folder)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list due knowledge folders: %w", err))
	}
	return due, nil
}

func (s *SQLiteStore) RecordFolderSync(ctx context.Context, folderID string, syncedAt time.Time, lastError string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if folderID == "" || syncedAt.IsZero() {
		return Errorf(ErrorCodeInvalidArgument, "folder id and sync time are required")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx,
			`UPDATE kb_folder SET last_synced_at = ?, last_error = ? WHERE id = ?`,
			sqlite.FormatTime(syncedAt.UTC()), nullText(lastError), folderID); err != nil {
			return sqlite.Classify(fmt.Errorf("record knowledge folder sync: %w", err))
		}
		return nil
	})
}

func (s *SQLiteStore) ListFolderSources(ctx context.Context, folderID string) ([]SourceRecord, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectSourceColumns+` FROM kb_source s WHERE s.folder_id = ? ORDER BY s.uri`, folderID)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list folder sources: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []SourceRecord
	for rows.Next() {
		source, err := scanSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan folder source: %w", err)
		}
		out = append(out, source)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list folder sources: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) DeleteFolderSource(ctx context.Context, collection, folderID, uri string) (RemoveOutcome, bool, error) {
	if s == nil || s.db == nil {
		return RemoveOutcome{}, false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	var outcome RemoveOutcome
	var deleted bool
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		restore, err := enableSecureDelete(txCtx, conn)
		if err != nil {
			return err
		}
		defer restore()
		source, err := scanSource(conn.QueryRowContext(txCtx,
			`SELECT `+selectSourceColumns+` FROM kb_source s WHERE s.collection = ? AND s.folder_id = ? AND s.uri = ?`,
			collection, folderID, uri))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("get folder source: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM kb_source WHERE id = ? AND folder_id = ?`, source.ID, folderID); err != nil {
			return sqlite.Classify(fmt.Errorf("delete folder source: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `UPDATE kb_collection SET generation = generation + 1 WHERE id = ?`, collection); err != nil {
			return sqlite.Classify(fmt.Errorf("advance knowledge collection generation: %w", err))
		}
		outcome = RemoveOutcome{SourceID: source.ID, Chunks: source.Chunks}
		deleted = true
		return nil
	})
	if err != nil {
		return RemoveOutcome{}, false, err
	}
	return outcome, deleted, nil
}

func (s *SQLiteStore) PreviewRemoveFolder(ctx context.Context, collection, folderID string) (FolderRemovePreview, error) {
	if s == nil || s.db == nil {
		return FolderRemovePreview{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	folder, err := scanFolder(conn.QueryRowContext(ctx,
		`SELECT `+selectFolderColumns+` FROM kb_folder f WHERE f.collection = ? AND f.id = ?`, collection, folderID))
	if errors.Is(err, sql.ErrNoRows) {
		return FolderRemovePreview{}, Errorf(ErrorCodeFolderNotFound, "knowledge folder does not exist")
	}
	if err != nil {
		return FolderRemovePreview{}, sqlite.Classify(fmt.Errorf("get knowledge folder: %w", err))
	}
	var sources, chunks int
	if err := conn.QueryRowContext(ctx,
		`SELECT count(DISTINCT s.id), count(k.id)
		 FROM kb_source s
		 LEFT JOIN kb_chunk k ON k.source_id = s.id
		 WHERE s.folder_id = ? AND s.collection = ?`,
		folderID, collection).Scan(&sources, &chunks); err != nil {
		return FolderRemovePreview{}, sqlite.Classify(fmt.Errorf("count folder sources: %w", err))
	}
	return FolderRemovePreview{Folder: folder, Sources: sources, Chunks: chunks}, nil
}

func (s *SQLiteStore) DeleteFolder(ctx context.Context, collection, folderID string) (FolderRemoveOutcome, error) {
	if s == nil || s.db == nil {
		return FolderRemoveOutcome{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if !sqlite.InTx(ctx, s.db) {
		return FolderRemoveOutcome{}, Errorf(ErrorCodeInvalidArgument, "remove folder runs inside a transaction")
	}
	conn := sqlite.Conn(ctx, s.db)
	restore, err := enableSecureDelete(ctx, conn)
	if err != nil {
		return FolderRemoveOutcome{}, err
	}
	defer restore()

	preview, err := s.PreviewRemoveFolder(ctx, collection, folderID)
	if err != nil {
		return FolderRemoveOutcome{}, err
	}
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM kb_source WHERE folder_id = ? AND collection = ?`, folderID, collection); err != nil {
		return FolderRemoveOutcome{}, sqlite.Classify(fmt.Errorf("delete folder sources: %w", err))
	}
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM kb_folder WHERE id = ? AND collection = ?`, folderID, collection); err != nil {
		return FolderRemoveOutcome{}, sqlite.Classify(fmt.Errorf("delete knowledge folder: %w", err))
	}
	if preview.Sources > 0 {
		if _, err := conn.ExecContext(ctx,
			`UPDATE kb_collection SET generation = generation + 1 WHERE id = ?`, collection); err != nil {
			return FolderRemoveOutcome{}, sqlite.Classify(fmt.Errorf("advance knowledge collection generation: %w", err))
		}
	}
	return FolderRemoveOutcome{
		FolderID: folderID,
		Sources:  preview.Sources,
		Chunks:   preview.Chunks,
	}, nil
}
