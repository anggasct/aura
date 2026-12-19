package canvas

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type InteractionRecord struct {
	ID             string
	PanelID        string
	OwnerID        string
	PanelVersion   int64
	ActionID       string
	IdempotencyKey string
	RequestDigest  string
	PayloadJSON    string
	ResultJSON     string
	Tainted        bool
	TaintSource    turn.TaintSource
	CreatedAt      time.Time
}

func (s *SQLiteStore) GetInteractionByIdempotencyKey(ctx context.Context, ownerID, idempotencyKey string) (InteractionRecord, bool, error) {
	if s == nil || s.db == nil {
		return InteractionRecord{}, false, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	owner := strings.TrimSpace(ownerID)
	key := strings.TrimSpace(idempotencyKey)
	if owner == "" || key == "" {
		return InteractionRecord{}, false, nil
	}
	var (
		rec         InteractionRecord
		taintedInt  int
		taintSource string
		createdRaw  string
	)
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, panel_id, owner_id, panel_version, action_id, idempotency_key,
		       request_digest, payload_json, result_json, tainted, taint_source, created_at
		FROM canvas_interaction
		WHERE owner_id = ? AND idempotency_key = ?`, owner, key).Scan(
		&rec.ID, &rec.PanelID, &rec.OwnerID, &rec.PanelVersion, &rec.ActionID,
		&rec.IdempotencyKey, &rec.RequestDigest, &rec.PayloadJSON, &rec.ResultJSON,
		&taintedInt, &taintSource, &createdRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return InteractionRecord{}, false, nil
	}
	if err != nil {
		return InteractionRecord{}, false, storageErr("lookup canvas interaction by idempotency key", err)
	}
	rec.Tainted = taintedInt != 0
	rec.TaintSource = turn.TaintSource(taintSource)
	ts, parseErr := parseTime(createdRaw)
	if parseErr != nil {
		return InteractionRecord{}, false, storageErr("parse canvas interaction created_at", parseErr)
	}
	rec.CreatedAt = ts
	return rec, true, nil
}

func (s *SQLiteStore) RecordInteraction(ctx context.Context, rec *InteractionRecord) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if rec == nil {
		return errorf(ErrorCodeInvalidArgument, "interaction record must not be nil")
	}
	payloadJSON := strings.TrimSpace(rec.PayloadJSON)
	if payloadJSON == "" {
		payloadJSON = "{}"
	}
	resultJSON := strings.TrimSpace(rec.ResultJSON)
	if resultJSON == "" {
		resultJSON = "{}"
	}
	ts := rec.CreatedAt.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO canvas_interaction (
			id, panel_id, owner_id, panel_version, action_id, idempotency_key,
			request_digest, payload_json, result_json, tainted, taint_source, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.PanelID, rec.OwnerID, rec.PanelVersion, rec.ActionID,
		rec.IdempotencyKey, rec.RequestDigest, payloadJSON, resultJSON,
		boolToInt(rec.Tainted), string(rec.TaintSource), formatTime(ts),
	)
	if err != nil {
		return storageErr("insert canvas interaction", err)
	}
	return nil
}

func (s *SQLiteStore) ListInteractions(ctx context.Context, ownerID, panelID string, limit int) ([]InteractionRecord, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, panel_id, owner_id, panel_version, action_id, idempotency_key,
		       request_digest, payload_json, result_json, tainted, taint_source, created_at
		FROM canvas_interaction
		WHERE owner_id = ? AND panel_id = ?
		ORDER BY created_at DESC, id ASC
		LIMIT ?`, strings.TrimSpace(ownerID), strings.TrimSpace(panelID), limit)
	if err != nil {
		return nil, storageErr("list canvas interactions", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]InteractionRecord, 0)
	for rows.Next() {
		var (
			rec         InteractionRecord
			taintedInt  int
			taintSource string
			createdRaw  string
		)
		if scanErr := rows.Scan(
			&rec.ID, &rec.PanelID, &rec.OwnerID, &rec.PanelVersion, &rec.ActionID,
			&rec.IdempotencyKey, &rec.RequestDigest, &rec.PayloadJSON, &rec.ResultJSON,
			&taintedInt, &taintSource, &createdRaw,
		); scanErr != nil {
			return nil, storageErr("scan canvas interaction row", scanErr)
		}
		rec.Tainted = taintedInt != 0
		rec.TaintSource = turn.TaintSource(taintSource)
		ts, parseErr := parseTime(createdRaw)
		if parseErr != nil {
			return nil, storageErr("parse canvas interaction created_at", parseErr)
		}
		rec.CreatedAt = ts
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate canvas interaction rows", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeleteBySessionIDsTx(ctx context.Context, ownerID string, sessionIDs []string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" || len(sessionIDs) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(filtered)), ",")
	args := make([]any, 0, len(filtered)+1)
	args = append(args, owner)
	for _, id := range filtered {
		args = append(args, id)
	}
	query := `DELETE FROM canvas_panel WHERE owner_id = ? AND session_id IN (` + placeholders + `)`
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, query, args...); err != nil {
		return storageErr("delete session canvas panels", err)
	}
	return nil
}
