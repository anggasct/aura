package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	sessionPreviewRunes    = 512
	previewBackfillEvents  = 50
	previewBackfillSelects = `
		SELECT s.id FROM session s
		WHERE s.preview = ''
		  AND EXISTS (SELECT 1 FROM runtime_event e WHERE e.session_id = s.id AND e.kind = ?)`
)

// sessionPreview returns the text of a stored message as chat search sees it:
// what the owner or the assistant said, on one line, without credentials.
func sessionPreview(payload []byte) string {
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text    *string `json:"text"`
				Thought bool    `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool            `json:"partial"`
		Wakeup  json.RawMessage `json:"wakeup"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return ""
	}
	if decoded.Content == nil || decoded.Partial || len(decoded.Wakeup) > 0 && string(decoded.Wakeup) != "null" {
		return ""
	}
	if decoded.Content.Role != "user" && decoded.Content.Role != "model" {
		return ""
	}
	var text strings.Builder
	for _, part := range decoded.Content.Parts {
		if part.Thought || part.Text == nil {
			continue
		}
		text.WriteString(*part.Text)
		text.WriteByte(' ')
	}
	line := strings.Join(strings.Fields(secret.RedactSensitive(text.String(), nil)), " ")
	if utf8.RuneCountInString(line) > sessionPreviewRunes {
		line = string([]rune(line)[:sessionPreviewRunes])
	}
	return line
}

// touchSessionPreview records a new message on its session: the preview and the
// time of the last activity, which never moves backwards.
func touchSessionPreview(ctx context.Context, q sqlite.Querier, sessionID string, payload []byte, at time.Time) error {
	preview := sessionPreview(payload)
	if preview == "" {
		return nil
	}
	stamp := ""
	if !at.IsZero() {
		stamp = sqlite.FormatTime(at)
	}
	if _, err := q.ExecContext(ctx,
		`UPDATE session SET preview = ?, updated_at = CASE WHEN ? > updated_at THEN ? ELSE updated_at END WHERE id = ?`,
		preview, stamp, stamp, sessionID,
	); err != nil {
		return classify(fmt.Errorf("update session %s preview: %w", sessionID, err))
	}
	return nil
}

// BackfillSessionPreviews fills the preview and the last activity of sessions
// that have messages and no preview yet. It is safe to run at every start.
func BackfillSessionPreviews(ctx context.Context, db *sql.DB) (int, error) {
	if db == nil {
		return 0, errNilArgument("db")
	}
	ids, err := stringColumn(ctx, sqlite.Conn(ctx, db), previewBackfillSelects, EventKindMessage)
	if err != nil {
		return 0, classify(fmt.Errorf("list sessions without preview: %w", err))
	}
	filled := 0
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return filled, err
		}
		ok, err := backfillSessionPreview(ctx, sqlite.Conn(ctx, db), id)
		if err != nil {
			return filled, err
		}
		if ok {
			filled++
		}
	}
	return filled, nil
}

func backfillSessionPreview(ctx context.Context, q sqlite.Querier, sessionID string) (bool, error) {
	payload, at, err := latestSaidPayload(ctx, q, sessionID)
	if err != nil {
		return false, classify(fmt.Errorf("read messages of session %s: %w", sessionID, err))
	}
	if payload == nil {
		return false, nil
	}
	return true, touchSessionPreview(ctx, q, sessionID, payload, at)
}

// latestSaidPayload returns the newest message of the session that has a
// preview, or nil.
func latestSaidPayload(ctx context.Context, q sqlite.Querier, sessionID string) (payload []byte, at time.Time, err error) {
	rows, err := q.QueryContext(ctx,
		`SELECT payload_json, created_at FROM runtime_event
		 WHERE session_id = ? AND kind = ? ORDER BY sequence DESC LIMIT ?`,
		sessionID, EventKindMessage, previewBackfillEvents,
	)
	if err != nil {
		return nil, at, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw, created string
		if err := rows.Scan(&raw, &created); err != nil {
			return nil, at, err
		}
		if sessionPreview([]byte(raw)) == "" {
			continue
		}
		if parsed, parseErr := sqlite.ParseTime(created); parseErr == nil {
			at = parsed
		}
		return []byte(raw), at, nil
	}
	return nil, at, rows.Err()
}

func stringColumn(ctx context.Context, q sqlite.Querier, query string, args ...any) (values []string, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// OwnerHasChats reports whether the owner ever wrote in a chat of their own.
func OwnerHasChats(ctx context.Context, db *sql.DB, ownerID string) (bool, error) {
	var has bool
	err := sqlite.Conn(ctx, db).QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM session s WHERE s.owner_id = ? AND s.preview <> '' AND NOT (`+backgroundSessionPredicate+`))`,
		ownerID,
	).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("check for chats: %w", err)
	}
	return has, nil
}
