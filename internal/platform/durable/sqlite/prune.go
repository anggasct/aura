package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const pruneSecondLayout = "2006-01-02T15:04:05"

const pruneEndedSQL = `DELETE FROM durable_run WHERE key IN (
    SELECT key FROM durable_run
    WHERE state <> 'running'
      AND handler IN (SELECT value FROM json_each(?))
      AND substr(updated_at, 1, 19) < ?
      AND key NOT IN (SELECT turn_id FROM durable_session_turn)
    ORDER BY substr(updated_at, 1, 19), rowid
    LIMIT ?)`

type PruneRequest struct {
	Handlers []string
	Before   time.Time
	Limit    int
}

func (r *Runtime) PruneEnded(ctx context.Context, req PruneRequest) (int, error) {
	if err := validatePrune(&req); err != nil {
		return 0, err
	}
	names, err := json.Marshal(req.Handlers)
	if err != nil {
		return 0, fmt.Errorf("durable prune: encode handler names: %w", err)
	}
	res, err := dbsqlite.Conn(ctx, r.db).ExecContext(ctx, pruneEndedSQL, string(names), req.Before.UTC().Format(pruneSecondLayout), req.Limit)
	if err != nil {
		return 0, fmt.Errorf("durable prune: %w", err)
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("durable prune: %w", err)
	}
	return int(deleted), nil
}

func validatePrune(req *PruneRequest) error {
	var problems []error
	if len(req.Handlers) == 0 {
		problems = append(problems, invalidArgument("durable prune requires at least one handler"))
	}
	if req.Before.IsZero() {
		problems = append(problems, invalidArgument("durable prune requires a cutoff"))
	}
	if req.Limit <= 0 {
		problems = append(problems, invalidArgument("durable prune limit must be positive"))
	}
	return errors.Join(problems...)
}

func (r *Runtime) RunsOf(ctx context.Context, handler string) ([]durable.HandlerRun, error) {
	rows, err := dbsqlite.Conn(ctx, r.db).QueryContext(ctx,
		`SELECT key, payload FROM durable_run WHERE handler = ? ORDER BY key`, handler,
	)
	if err != nil {
		return nil, dbsqlite.Classify(fmt.Errorf("durable list runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var runs []durable.HandlerRun
	for rows.Next() {
		var run durable.HandlerRun
		if err := rows.Scan(&run.Key, &run.Payload); err != nil {
			return nil, dbsqlite.Classify(fmt.Errorf("durable list runs: %w", err))
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, dbsqlite.Classify(fmt.Errorf("durable list runs: %w", err))
	}
	return runs, nil
}

func (r *Runtime) DeleteRuns(ctx context.Context, keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return 0, fmt.Errorf("durable delete runs: %w", err)
	}
	res, err := dbsqlite.Conn(ctx, r.db).ExecContext(ctx,
		`DELETE FROM durable_run WHERE key IN (SELECT value FROM json_each(?))`, string(encoded),
	)
	if err != nil {
		return 0, dbsqlite.Classify(fmt.Errorf("durable delete runs: %w", err))
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, dbsqlite.Classify(fmt.Errorf("durable delete runs: %w", err))
	}
	return int(deleted), nil
}

func RunningKeys(ctx context.Context, db *sql.DB, keys []string) (map[string]bool, error) {
	running := make(map[string]bool, len(keys))
	if len(keys) == 0 {
		return running, nil
	}
	if db == nil {
		return nil, invalidArgument("durable running keys requires a database")
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return nil, fmt.Errorf("durable running keys: encode keys: %w", err)
	}
	rows, err := dbsqlite.Conn(ctx, db).QueryContext(ctx,
		`SELECT key FROM durable_run WHERE state = 'running' AND key IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return nil, dbsqlite.Classify(fmt.Errorf("durable running keys: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, dbsqlite.Classify(fmt.Errorf("durable running keys: %w", err))
		}
		running[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, dbsqlite.Classify(fmt.Errorf("durable running keys: %w", err))
	}
	return running, nil
}

func (r *Runtime) RunStatesByKeys(ctx context.Context, handler string, keys []string) (map[string]string, error) {
	states := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return states, nil
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return nil, fmt.Errorf("durable run states: encode keys: %w", err)
	}
	rows, err := dbsqlite.Conn(ctx, r.db).QueryContext(ctx,
		`SELECT key, state FROM durable_run WHERE handler = ? AND key IN (SELECT value FROM json_each(?))`,
		handler, string(encoded),
	)
	if err != nil {
		return nil, dbsqlite.Classify(fmt.Errorf("durable run states: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, state string
		if err := rows.Scan(&key, &state); err != nil {
			return nil, dbsqlite.Classify(fmt.Errorf("durable run states: %w", err))
		}
		states[key] = state
	}
	if err := rows.Err(); err != nil {
		return nil, dbsqlite.Classify(fmt.Errorf("durable run states: %w", err))
	}
	return states, nil
}

func (r *Runtime) DeleteHandlerRuns(ctx context.Context, handler string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return fmt.Errorf("durable delete handler runs: encode keys: %w", err)
	}
	if _, err := dbsqlite.Conn(ctx, r.db).ExecContext(ctx,
		`DELETE FROM durable_run WHERE handler = ? AND key IN (SELECT value FROM json_each(?))`,
		handler, string(encoded),
	); err != nil {
		return dbsqlite.Classify(fmt.Errorf("durable delete handler runs: %w", err))
	}
	return nil
}

const retainedKeyBatchSize = 500

type RetainedRunCheck struct {
	db *sql.DB
}

func NewRetainedRunCheck(db *sql.DB) (*RetainedRunCheck, error) {
	if db == nil {
		return nil, invalidArgument("durable retained run check requires a database")
	}
	return &RetainedRunCheck{db: db}, nil
}

func (c *RetainedRunCheck) RetainedKeys(ctx context.Context, runKeys, turnIDs []string) (retainedRuns, retainedTurns map[string]bool, err error) {
	if c == nil || c.db == nil {
		return nil, nil, invalidArgument("durable retained run check requires a database")
	}
	retainedRuns, err = c.ExistingRunKeys(ctx, runKeys)
	if err != nil {
		return nil, nil, err
	}
	retainedTurns, err = c.queryExistingKeys(ctx, `SELECT turn_id FROM durable_session_turn WHERE turn_id IN (SELECT value FROM json_each(?))`, turnIDs)
	if err != nil {
		return nil, nil, err
	}
	return retainedRuns, retainedTurns, nil
}

func (c *RetainedRunCheck) ExistingRunKeys(ctx context.Context, keys []string) (map[string]bool, error) {
	if c == nil || c.db == nil {
		return nil, invalidArgument("durable retained run check requires a database")
	}
	return c.queryExistingKeys(ctx, `SELECT key FROM durable_run WHERE key IN (SELECT value FROM json_each(?))`, keys)
}

func (c *RetainedRunCheck) ActiveTurnSessions(ctx context.Context, sessionIDs []string) (map[string]bool, error) {
	if c == nil || c.db == nil {
		return nil, invalidArgument("durable retained run check requires a database")
	}
	return c.queryExistingKeys(ctx, `SELECT DISTINCT session_id FROM durable_session_turn WHERE session_id IN (SELECT value FROM json_each(?))`, sessionIDs)
}

func (r *Runtime) ExistingRunKeys(ctx context.Context, keys []string) (map[string]bool, error) {
	check, err := NewRetainedRunCheck(r.db)
	if err != nil {
		return nil, err
	}
	return check.ExistingRunKeys(ctx, keys)
}

func (r *Runtime) ActiveTurnSessions(ctx context.Context, sessionIDs []string) (map[string]bool, error) {
	check, err := NewRetainedRunCheck(r.db)
	if err != nil {
		return nil, err
	}
	return check.ActiveTurnSessions(ctx, sessionIDs)
}

func (c *RetainedRunCheck) queryExistingKeys(ctx context.Context, query string, keys []string) (map[string]bool, error) {
	found := make(map[string]bool)
	if len(keys) == 0 {
		return found, nil
	}
	for start := 0; start < len(keys); start += retainedKeyBatchSize {
		end := min(start+retainedKeyBatchSize, len(keys))
		if err := c.queryExistingKeyBatch(ctx, query, keys[start:end], found); err != nil {
			return nil, err
		}
	}
	return found, nil
}

func (c *RetainedRunCheck) queryExistingKeyBatch(ctx context.Context, query string, batch []string, found map[string]bool) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("durable retained keys: encode batch: %w", err)
	}
	rows, err := dbsqlite.Conn(ctx, c.db).QueryContext(ctx, query, string(encoded))
	if err != nil {
		return dbsqlite.Classify(fmt.Errorf("durable retained keys: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return dbsqlite.Classify(fmt.Errorf("durable retained keys: %w", err))
		}
		found[key] = true
	}
	if err := rows.Err(); err != nil {
		return dbsqlite.Classify(fmt.Errorf("durable retained keys: %w", err))
	}
	return nil
}
