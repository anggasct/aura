package turnstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	retentionSecondLayout = "2006-01-02T15:04:05"
	retentionBatchSize    = 500
)

type SessionCursor struct {
	ID        string
	UpdatedAt string
}

func (s *TurnStore) WorkflowRunSessionIDs(ctx context.Context, runIDs []string) (map[string][]string, error) {
	out := make(map[string][]string)
	if len(runIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(runIDs); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(runIDs))
		if err := s.workflowRunSessionIDsBatch(ctx, runIDs[start:end], out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *TurnStore) workflowRunSessionIDsBatch(ctx context.Context, batch []string, out map[string][]string) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("encode workflow run ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT j.value, s.id
		FROM json_each(?) j
		JOIN session s
		  ON s.id = ('wf-' || j.value)
		  OR (s.id >= ('wf-' || j.value || '-') AND s.id < ('wf-' || j.value || '.'))
		WHERE s.id = ('wf-' || j.value) OR substr(s.id, 1, length('wf-' || j.value || '-')) = ('wf-' || j.value || '-')`,
		string(encoded),
	)
	if err != nil {
		return classify(fmt.Errorf("read workflow run sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var runID, sessionID string
		if err := rows.Scan(&runID, &sessionID); err != nil {
			return classify(fmt.Errorf("scan workflow run session: %w", err))
		}
		out[runID] = append(out[runID], sessionID)
	}
	if err := rows.Err(); err != nil {
		return classify(fmt.Errorf("read workflow run sessions: %w", err))
	}
	return nil
}

func (s *TurnStore) SessionsWithRecentEvents(ctx context.Context, sessionIDs []string, before time.Time) (map[string]bool, error) {
	if before.IsZero() {
		return nil, fault.New(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	recent := make(map[string]bool)
	if len(sessionIDs) == 0 {
		return recent, nil
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	for start := 0; start < len(sessionIDs); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(sessionIDs))
		if err := s.sessionsWithRecentEventsBatch(ctx, sessionIDs[start:end], cutoffSecond, recent); err != nil {
			return nil, err
		}
	}
	return recent, nil
}

func (s *TurnStore) sessionsWithRecentEventsBatch(ctx context.Context, batch []string, cutoffSecond string, out map[string]bool) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("encode session ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT DISTINCT session_id
		FROM runtime_event
		WHERE session_id IN (SELECT value FROM json_each(?))
		  AND substr(created_at, 1, 19) >= ?`,
		string(encoded), cutoffSecond,
	)
	if err != nil {
		return classify(fmt.Errorf("read recent session events: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return classify(fmt.Errorf("scan recent session event: %w", err))
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return classify(fmt.Errorf("read recent session events: %w", err))
	}
	return nil
}

func (s *TurnStore) ExpiredCronSessions(ctx context.Context, before time.Time, afterAt, afterID string, limit int) ([]SessionCursor, error) {
	return s.expiredSessionsByGlob(ctx, "cron:*", before, afterAt, afterID, limit)
}

func (s *TurnStore) ExpiredCronTestSessions(ctx context.Context, before time.Time, afterAt, afterID string, limit int) ([]SessionCursor, error) {
	return s.expiredSessionsByGlob(ctx, "cron:test:*", before, afterAt, afterID, limit)
}

func (s *TurnStore) expiredSessionsByGlob(ctx context.Context, glob string, before time.Time, afterAt, afterID string, limit int) ([]SessionCursor, error) {
	if before.IsZero() {
		return nil, fault.New(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "limit must be positive")
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	query := `
		SELECT id, substr(updated_at, 1, 19)
		FROM session
		WHERE id GLOB ?
		  AND substr(updated_at, 1, 19) < ?
		  AND NOT EXISTS (
			SELECT 1 FROM runtime_event e
			WHERE e.session_id = session.id AND substr(e.created_at, 1, 19) >= ?
		  )`
	args := []any{glob, cutoffSecond, cutoffSecond}
	if afterAt != "" || afterID != "" {
		query += ` AND (substr(updated_at, 1, 19) > ? OR (substr(updated_at, 1, 19) = ? AND id > ?))`
		args = append(args, afterAt, afterAt, afterID)
	}
	query += ` ORDER BY substr(updated_at, 1, 19) ASC, id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(fmt.Errorf("list expired cron sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []SessionCursor
	for rows.Next() {
		var item SessionCursor
		if err := rows.Scan(&item.ID, &item.UpdatedAt); err != nil {
			return nil, classify(fmt.Errorf("scan expired cron session: %w", err))
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list expired cron sessions: %w", err))
	}
	return out, nil
}

func (s *TurnStore) SessionTurnIDs(ctx context.Context, sessionIDs []string) (map[string][]string, error) {
	out := make(map[string][]string)
	if len(sessionIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(sessionIDs); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(sessionIDs))
		if err := s.sessionTurnIDsBatch(ctx, sessionIDs[start:end], out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *TurnStore) sessionTurnIDsBatch(ctx context.Context, batch []string, out map[string][]string) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("encode session ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT DISTINCT session_id, turn_id
		FROM runtime_event
		WHERE session_id IN (SELECT value FROM json_each(?))
		  AND turn_id <> ''`,
		string(encoded),
	)
	if err != nil {
		return classify(fmt.Errorf("read session turn ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sessionID, turnID string
		if err := rows.Scan(&sessionID, &turnID); err != nil {
			return classify(fmt.Errorf("scan session turn id: %w", err))
		}
		if trimmed := strings.TrimSpace(turnID); trimmed != "" {
			out[sessionID] = append(out[sessionID], trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return classify(fmt.Errorf("read session turn ids: %w", err))
	}
	return nil
}

func (s *TurnStore) DeleteSessionsByIDs(ctx context.Context, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	total := 0
	for start := 0; start < len(ids); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(ids))
		batch := ids[start:end]
		encoded, err := json.Marshal(batch)
		if err != nil {
			return total, fmt.Errorf("encode session ids: %w", err)
		}
		var batchDeleted int
		err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
			conn := sqlite.Conn(txCtx, s.db)
			res, execErr := conn.ExecContext(txCtx,
				`DELETE FROM session WHERE id IN (SELECT value FROM json_each(?))`,
				string(encoded),
			)
			if execErr != nil {
				return classify(fmt.Errorf("delete sessions: %w", execErr))
			}
			affected, affErr := res.RowsAffected()
			if affErr != nil {
				return classify(fmt.Errorf("delete sessions: %w", affErr))
			}
			batchDeleted = int(affected)
			for _, hook := range s.snapshotSessionDeleteHooks() {
				if hookErr := hook(txCtx, "", batch); hookErr != nil {
					return hookErr
				}
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		total += batchDeleted
	}
	return total, nil
}
