package inbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	fixedUTCFormat       = "2006-01-02T15:04:05.000000000Z"
	UpdateRetention      = 30 * 24 * time.Hour
	MaxUpdatesPerOwner   = 1000
	MaxSeenIDsPerRequest = 100
)

type UpdateRecord struct {
	ID        string
	OwnerID   string
	DedupeKey string
	Kind      string
	Producer  string
	Title     string
	Text      string
	Ref       string
	SessionID string
	Outside   bool
	Private   bool
	CreatedAt time.Time
	SeenAt    *time.Time
}

type UpdateStore struct {
	db    *sql.DB
	clock func() time.Time
}

func NewUpdateStore(db *sql.DB, clock func() time.Time) (*UpdateStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database is required")
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &UpdateStore{
		db:    db,
		clock: clock,
	}, nil
}

func formatUTCNano(t time.Time) string {
	return t.UTC().Format(fixedUTCFormat)
}

func parseUTCNano(raw string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, err
	}
	return parsed.UTC(), nil
}

func (s *UpdateStore) now(override time.Time) time.Time {
	if !override.IsZero() {
		return override.UTC()
	}
	if s != nil && s.clock != nil {
		return s.clock().UTC()
	}
	return time.Now().UTC()
}

func (s *UpdateStore) Record(ctx context.Context, rec *UpdateRecord) (UpdateRecord, bool, error) {
	if s == nil || s.db == nil {
		return UpdateRecord{}, false, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	if rec == nil {
		return UpdateRecord{}, false, errorf(ErrorCodeInvalidArgument, "update record is required")
	}
	ownerID := strings.TrimSpace(rec.OwnerID)
	dedupeKey := strings.TrimSpace(rec.DedupeKey)
	kind := strings.TrimSpace(rec.Kind)
	title := strings.TrimSpace(rec.Title)
	if ownerID == "" || dedupeKey == "" || kind == "" || title == "" {
		return UpdateRecord{}, false, errorf(ErrorCodeInvalidArgument, "owner_id, dedupe_key, kind, and title are required")
	}

	now := s.now(rec.CreatedAt)
	id := strings.TrimSpace(rec.ID)
	if id == "" {
		id = "upd_" + strings.ToLower(rand.Text())
	}
	sessionID := strings.TrimSpace(rec.SessionID)
	if turn.IsReservedSessionID(sessionID) {
		sessionID = ""
	}
	outsideInt := 0
	if rec.Outside {
		outsideInt = 1
	}
	privateInt := 0
	if rec.Private {
		privateInt = 1
	}
	createdStr := formatUTCNano(now)
	cutoffStr := formatUTCNano(now.Add(-UpdateRetention))

	var inserted bool
	saved := *rec
	saved.ID = id
	saved.OwnerID = ownerID
	saved.DedupeKey = dedupeKey
	saved.Kind = kind
	saved.Producer = strings.TrimSpace(rec.Producer)
	saved.Title = title
	saved.Ref = strings.TrimSpace(rec.Ref)
	saved.CreatedAt = now
	saved.SeenAt = nil

	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var resolvedSession sql.NullString
		if sessionID != "" {
			var exists bool
			if qErr := conn.QueryRowContext(txCtx, `SELECT EXISTS (SELECT 1 FROM session WHERE id = ? AND owner_id = ?)`, sessionID, saved.OwnerID).Scan(&exists); qErr != nil {
				return fmt.Errorf("check update session existence: %w", qErr)
			}
			if exists {
				resolvedSession = sql.NullString{String: sessionID, Valid: true}
				saved.SessionID = sessionID
			} else {
				saved.SessionID = ""
			}
		} else {
			saved.SessionID = ""
		}

		res, execErr := conn.ExecContext(txCtx, `
			INSERT OR IGNORE INTO inbox_update (
				id, owner_id, dedupe_key, kind, producer, title, text, ref,
				session_id, outside, private, created_at, seen_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
			saved.ID, saved.OwnerID, saved.DedupeKey, saved.Kind, saved.Producer,
			saved.Title, saved.Text, saved.Ref, resolvedSession,
			outsideInt, privateInt, createdStr,
		)
		if execErr != nil {
			return fmt.Errorf("insert inbox update: %w", execErr)
		}
		affected, raErr := res.RowsAffected()
		if raErr != nil {
			return fmt.Errorf("check inbox update rows affected: %w", raErr)
		}
		if affected == 0 {
			return nil
		}
		inserted = true

		if _, pErr := conn.ExecContext(txCtx, `
			DELETE FROM inbox_update
			WHERE owner_id = ? AND created_at < ?`,
			saved.OwnerID, cutoffStr,
		); pErr != nil {
			return fmt.Errorf("prune expired inbox updates: %w", pErr)
		}
		if _, capErr := conn.ExecContext(txCtx, `
			DELETE FROM inbox_update
			WHERE owner_id = ?
			  AND id NOT IN (
				  SELECT id FROM inbox_update
				  WHERE owner_id = ?
				  ORDER BY created_at DESC, id DESC
				  LIMIT ?
			  )`,
			saved.OwnerID, saved.OwnerID, MaxUpdatesPerOwner,
		); capErr != nil {
			return fmt.Errorf("enforce inbox update cap: %w", capErr)
		}
		return nil
	})
	if err != nil {
		return UpdateRecord{}, false, err
	}
	return saved, inserted, nil
}

func (s *UpdateStore) Get(ctx context.Context, ownerID, id string, now time.Time) (UpdateRecord, error) {
	if s == nil || s.db == nil {
		return UpdateRecord{}, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	id = strings.TrimSpace(id)
	if ownerID == "" || id == "" {
		return UpdateRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id and id are required")
	}
	cutoffStr := formatUTCNano(s.now(now).Add(-UpdateRetention))
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, owner_id, dedupe_key, kind, producer, title, text, ref,
		       session_id, outside, private, created_at, seen_at
		FROM inbox_update
		WHERE owner_id = ? AND id = ? AND created_at >= ?`,
		ownerID, id, cutoffStr,
	)
	rec, err := scanUpdateRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateRecord{}, errorf(ErrorCodeNotFound, "inbox update not found")
	}
	if err != nil {
		return UpdateRecord{}, fmt.Errorf("get inbox update: %w", err)
	}
	return rec, nil
}

func (s *UpdateStore) ListPage(ctx context.Context, ownerID string, since time.Time, after *updateCursorPayload, limit int) ([]UpdateRecord, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" || limit <= 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id and positive limit are required")
	}
	sinceStr := formatUTCNano(since)

	var (
		rows *sql.Rows
		err  error
	)
	if after != nil {
		afterTimeStr := formatUTCNano(time.Unix(0, after.C).UTC())
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT id, owner_id, dedupe_key, kind, producer, title, text, ref,
			       session_id, outside, private, created_at, seen_at
			FROM inbox_update
			WHERE owner_id = ?
			  AND created_at >= ?
			  AND (created_at < ? OR (created_at = ? AND id < ?))
			ORDER BY created_at DESC, id DESC
			LIMIT ?`,
			ownerID, sinceStr, afterTimeStr, afterTimeStr, after.I, limit,
		)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT id, owner_id, dedupe_key, kind, producer, title, text, ref,
			       session_id, outside, private, created_at, seen_at
			FROM inbox_update
			WHERE owner_id = ?
			  AND created_at >= ?
			ORDER BY created_at DESC, id DESC
			LIMIT ?`,
			ownerID, sinceStr, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("list inbox updates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]UpdateRecord, 0, min(limit, DefaultPageLimit))
	for rows.Next() {
		rec, scanErr := scanUpdateRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan inbox update: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate inbox updates: %w", err)
	}
	return out, nil
}

func (s *UpdateStore) CountUnseen(ctx context.Context, ownerID string, since time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	var count int
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM inbox_update
		WHERE owner_id = ? AND seen_at IS NULL AND created_at >= ?`,
		ownerID, formatUTCNano(since),
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count unseen inbox updates: %w", err)
	}
	return count, nil
}

func (s *UpdateStore) MarkSeenByIDs(ctx context.Context, ownerID string, ids []string, seenAt time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	if len(ids) == 0 || len(ids) > MaxSeenIDsPerRequest {
		return 0, errorf(ErrorCodeInvalidArgument, "ids must contain between 1 and 100 items")
	}
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			return 0, errorf(ErrorCodeInvalidArgument, "ids must not contain empty values")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	nowStr := formatUTCNano(s.now(seenAt))
	placeholders := strings.Repeat("?,", len(unique))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, 2+len(unique))
	args = append(args, nowStr, ownerID)
	for _, id := range unique {
		args = append(args, id)
	}

	var totalChanged int64
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		res, execErr := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE inbox_update
			SET seen_at = COALESCE(seen_at, ?)
			WHERE owner_id = ? AND seen_at IS NULL AND id IN (`+placeholders+`)`,
			args...,
		)
		if execErr != nil {
			return fmt.Errorf("mark inbox updates seen by ids: %w", execErr)
		}
		n, raErr := res.RowsAffected()
		if raErr != nil {
			return fmt.Errorf("rows affected marking seen: %w", raErr)
		}
		totalChanged = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return totalChanged, nil
}

func (s *UpdateStore) MarkSeenBefore(ctx context.Context, ownerID string, before, seenAt time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" || before.IsZero() {
		return 0, errorf(ErrorCodeInvalidArgument, "owner_id and all_before are required")
	}
	nowStr := formatUTCNano(s.now(seenAt))
	beforeStr := formatUTCNano(before)
	var totalChanged int64
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		res, execErr := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE inbox_update
			SET seen_at = COALESCE(seen_at, ?)
			WHERE owner_id = ? AND seen_at IS NULL AND created_at <= ?`,
			nowStr, ownerID, beforeStr,
		)
		if execErr != nil {
			return fmt.Errorf("mark inbox updates seen before timestamp: %w", execErr)
		}
		n, raErr := res.RowsAffected()
		if raErr != nil {
			return fmt.Errorf("rows affected marking seen before: %w", raErr)
		}
		totalChanged = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return totalChanged, nil
}

func (s *UpdateStore) Prune(ctx context.Context, ownerID string, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "update store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	cutoffStr := formatUTCNano(s.now(now).Add(-UpdateRetention))
	var deleted int64
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res1, err1 := conn.ExecContext(txCtx, `
			DELETE FROM inbox_update
			WHERE owner_id = ? AND created_at < ?`,
			ownerID, cutoffStr,
		)
		if err1 != nil {
			return fmt.Errorf("prune expired inbox updates: %w", err1)
		}
		if n, err := res1.RowsAffected(); err == nil {
			deleted += n
		}
		res2, err2 := conn.ExecContext(txCtx, `
			DELETE FROM inbox_update
			WHERE owner_id = ?
			  AND id NOT IN (
				  SELECT id FROM inbox_update
				  WHERE owner_id = ?
				  ORDER BY created_at DESC, id DESC
				  LIMIT ?
			  )`,
			ownerID, ownerID, MaxUpdatesPerOwner,
		)
		if err2 != nil {
			return fmt.Errorf("prune excess inbox updates: %w", err2)
		}
		if n, err := res2.RowsAffected(); err == nil {
			deleted += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

type updateRowScanner interface {
	Scan(dest ...any) error
}

func scanUpdateRow(scanner updateRowScanner) (UpdateRecord, error) {
	var (
		rec        UpdateRecord
		sessionID  sql.NullString
		outsideInt int
		privateInt int
		createdRaw string
		seenRaw    sql.NullString
	)
	if err := scanner.Scan(
		&rec.ID, &rec.OwnerID, &rec.DedupeKey, &rec.Kind, &rec.Producer,
		&rec.Title, &rec.Text, &rec.Ref, &sessionID,
		&outsideInt, &privateInt, &createdRaw, &seenRaw,
	); err != nil {
		return UpdateRecord{}, err
	}
	if sessionID.Valid {
		rec.SessionID = sessionID.String
	}
	rec.Outside = outsideInt != 0
	rec.Private = privateInt != 0
	createdAt, err := parseUTCNano(createdRaw)
	if err != nil {
		return UpdateRecord{}, fmt.Errorf("parse inbox_update created_at: %w", err)
	}
	rec.CreatedAt = createdAt
	if seenRaw.Valid && strings.TrimSpace(seenRaw.String) != "" {
		seenAt, sErr := parseUTCNano(seenRaw.String)
		if sErr != nil {
			return UpdateRecord{}, fmt.Errorf("parse inbox_update seen_at: %w", sErr)
		}
		rec.SeenAt = &seenAt
	}
	return rec, nil
}
