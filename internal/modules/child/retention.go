package child

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	retentionSecondLayout = "2006-01-02T15:04:05"
	retentionBatchSize    = 500
)

func ProtectedSessions(ctx context.Context, db *sql.DB, sessionIDs []string, before time.Time) (protected map[string]bool, durableKeysBySession map[string][]string, err error) {
	if db == nil {
		return nil, nil, errNilArgument("db")
	}
	if before.IsZero() {
		return nil, nil, Errorf(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	protected = make(map[string]bool)
	durableKeysBySession = make(map[string][]string)
	if len(sessionIDs) == 0 {
		return protected, durableKeysBySession, nil
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	for start := 0; start < len(sessionIDs); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(sessionIDs))
		if err := queryProtectedSessionsBatch(ctx, db, sessionIDs[start:end], cutoffSecond, protected, durableKeysBySession); err != nil {
			return nil, nil, err
		}
	}
	return protected, durableKeysBySession, nil
}

func queryProtectedSessionsBatch(ctx context.Context, db *sql.DB, batch []string, cutoffSecond string, protected map[string]bool, durableKeysBySession map[string][]string) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("child: encode session ids: %w", err)
	}
	sessionSet := make(map[string]bool, len(batch))
	for _, id := range batch {
		sessionSet[id] = true
	}
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, `
		SELECT parent_session_id, child_session_id, state, substr(updated_at, 1, 19), durable_key
		FROM child_run
		WHERE parent_session_id IN (SELECT value FROM json_each(?))
		   OR child_session_id IN (SELECT value FROM json_each(?))`,
		string(encoded), string(encoded),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("child: query protected sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var parentSess, childSess, state, updatedSecond, durableKey string
		if err := rows.Scan(&parentSess, &childSess, &state, &updatedSecond, &durableKey); err != nil {
			return sqlite.Classify(fmt.Errorf("child: scan protected session: %w", err))
		}
		isProtected := state == StatusQueued || state == StatusRunning || updatedSecond >= cutoffSecond
		dk := strings.TrimSpace(durableKey)
		for _, sid := range []string{parentSess, childSess} {
			if !sessionSet[sid] {
				continue
			}
			if isProtected {
				protected[sid] = true
			} else if dk != "" {
				durableKeysBySession[sid] = append(durableKeysBySession[sid], dk)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return sqlite.Classify(fmt.Errorf("child: read protected sessions: %w", err))
	}
	return nil
}
