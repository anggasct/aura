package staff

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	retentionSecondLayout = "2006-01-02T15:04:05"
	retentionBatchSize    = 500
)

func ProtectedSessions(ctx context.Context, db *sql.DB, sessionIDs []string, before time.Time) (map[string]bool, error) {
	if db == nil {
		return nil, errNilArgument("db")
	}
	if before.IsZero() {
		return nil, Errorf(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	protected := make(map[string]bool)
	if len(sessionIDs) == 0 {
		return protected, nil
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	for start := 0; start < len(sessionIDs); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(sessionIDs))
		if err := queryProtectedGroupSessionsBatch(ctx, db, sessionIDs[start:end], cutoffSecond, protected); err != nil {
			return nil, err
		}
	}
	return protected, nil
}

func queryProtectedGroupSessionsBatch(ctx context.Context, db *sql.DB, batch []string, cutoffSecond string, protected map[string]bool) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("staff: encode session ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, `
		SELECT session_id, state, round, delivered_round, substr(updated_at, 1, 19)
		FROM staff_group
		WHERE session_id IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("staff: query protected sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sessionID, state, updatedSecond string
		var round, deliveredRound int
		if err := rows.Scan(&sessionID, &state, &round, &deliveredRound, &updatedSecond); err != nil {
			return sqlite.Classify(fmt.Errorf("staff: scan protected session: %w", err))
		}
		isOpen := !IsSettledGroupState(state)
		hasPendingReport := IsReportableGroupState(state) && deliveredRound < round
		if isOpen || hasPendingReport || updatedSecond >= cutoffSecond {
			protected[sessionID] = true
		}
	}
	if err := rows.Err(); err != nil {
		return sqlite.Classify(fmt.Errorf("staff: read protected sessions: %w", err))
	}
	return nil
}
