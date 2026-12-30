package turnstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	sessionPreviewRunes    = 512
	previewBackfillEvents  = 50
	previewBackfillBatch   = 200
	previewBackfillPause   = 50 * time.Millisecond
	previewBackfillSelects = `
		SELECT s.id FROM session s
		WHERE s.preview = ''
		  AND EXISTS (SELECT 1 FROM runtime_event e WHERE e.session_id = s.id AND e.kind = ?)`
)

// sessionPreview returns the text of a stored message as chat search sees it:
// what was said, on one line, without credentials.
func sessionPreview(payload []byte) string {
	_, text := SaidMessage(payload)
	line := strings.Join(strings.Fields(secret.RedactSensitive(text, nil)), " ")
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
// that have messages and no preview yet. It is safe to run at every start and
// while new messages arrive: messages are read outside a transaction, and each
// short write is followed by a pause so that turns get the write lock.
func BackfillSessionPreviews(ctx context.Context, db *sql.DB) (int, error) {
	if db == nil {
		return 0, errNilArgument("db")
	}
	ids, err := stringColumn(ctx, sqlite.Conn(ctx, db), previewBackfillSelects, EventKindMessage)
	if err != nil {
		return 0, classify(fmt.Errorf("list sessions without preview: %w", err))
	}
	filled := 0
	for batch := range slices.Chunk(ids, previewBackfillBatch) {
		previews, err := readSessionPreviews(ctx, sqlite.Conn(ctx, db), batch)
		if err != nil {
			return filled, classify(err)
		}
		written, err := writeSessionPreviews(ctx, db, previews)
		if err != nil {
			return filled, classify(fmt.Errorf("fill session previews: %w", err))
		}
		filled += written
		select {
		case <-ctx.Done():
			return filled, classify(ctx.Err())
		case <-time.After(previewBackfillPause):
		}
	}
	return filled, nil
}

type backfilledPreview struct {
	sessionID, preview, stamp string
}

func readSessionPreviews(ctx context.Context, q sqlite.Querier, ids []string) ([]backfilledPreview, error) {
	previews := make([]backfilledPreview, 0, len(ids))
	for _, id := range ids {
		preview, stamp, err := newestPreview(ctx, q, id)
		if err != nil {
			return nil, fmt.Errorf("read messages of session %s: %w", id, err)
		}
		if preview != "" {
			previews = append(previews, backfilledPreview{sessionID: id, preview: preview, stamp: stamp})
		}
	}
	return previews, nil
}

// writeSessionPreviews stores previews in one transaction. A preview written
// meanwhile by a new message is kept.
func writeSessionPreviews(ctx context.Context, db *sql.DB, previews []backfilledPreview) (int, error) {
	written := 0
	err := sqlite.RunInImmediateTx(ctx, db, func(txCtx context.Context) error {
		written = 0
		for i := range previews {
			p := &previews[i]
			res, err := sqlite.Conn(txCtx, db).ExecContext(txCtx,
				`UPDATE session SET preview = ?, updated_at = CASE WHEN ? > updated_at THEN ? ELSE updated_at END
				 WHERE id = ? AND preview = ''`,
				p.preview, p.stamp, p.stamp, p.sessionID,
			)
			if err != nil {
				return fmt.Errorf("update session %s preview: %w", p.sessionID, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			written += int(n)
		}
		return nil
	})
	return written, err
}

// newestPreview returns the preview of the session's newest message that has
// one, and when it was written.
func newestPreview(ctx context.Context, q sqlite.Querier, sessionID string) (preview, stamp string, err error) {
	rows, err := q.QueryContext(ctx,
		`SELECT payload_json, created_at FROM runtime_event
		 WHERE session_id = ? AND kind = ? ORDER BY sequence DESC LIMIT ?`,
		sessionID, EventKindMessage, previewBackfillEvents,
	)
	if err != nil {
		return "", "", err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw, created string
		if err := rows.Scan(&raw, &created); err != nil {
			return "", "", err
		}
		if text := sessionPreview([]byte(raw)); text != "" {
			return text, created, nil
		}
	}
	return "", "", rows.Err()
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
		`SELECT EXISTS(SELECT 1 FROM session s WHERE s.owner_id = ?
			AND (s.preview <> '' OR EXISTS (SELECT 1 FROM runtime_event e WHERE e.session_id = s.id AND e.kind = ? AND e.author = 'user'))
			AND NOT (`+backgroundSessionPredicate+`))`,
		ownerID, EventKindMessage,
	).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("check for chats: %w", err)
	}
	return has, nil
}
