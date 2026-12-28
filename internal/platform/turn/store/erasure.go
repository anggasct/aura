package turnstore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const runSessionPredicate = "(id GLOB 'wf-*' OR id GLOB 'cron:*')"

type SessionEraser struct {
	db          *sql.DB
	runSessions bool
}

func NewSessionEraser(db *sql.DB, runSessions bool) *SessionEraser {
	return &SessionEraser{db: db, runSessions: runSessions}
}

func (e *SessionEraser) ErasePrincipal(ctx context.Context, state *principal.ErasureState) error {
	if e == nil || e.db == nil {
		return errNilArgument("db")
	}
	if state == nil {
		return errNilArgument("state")
	}
	scope := state.Scope()
	line := principal.ErasureLineSessions
	countQuery := `SELECT COUNT(*) FROM session WHERE owner_id = ? AND NOT ` + runSessionPredicate
	deleteQuery := `DELETE FROM session WHERE owner_id = ? AND NOT ` + runSessionPredicate
	if e.runSessions {
		line = principal.ErasureLineRunSessions
		countQuery = `SELECT COUNT(*) FROM session WHERE owner_id = ? AND ` + runSessionPredicate
		deleteQuery = `DELETE FROM session WHERE owner_id = ? AND ` + runSessionPredicate
	}
	conn := sqlite.Conn(ctx, e.db)
	var count int
	if err := conn.QueryRowContext(ctx, countQuery, scope.PrincipalID).Scan(&count); err != nil {
		return classify(fmt.Errorf("count principal data: %w", err))
	}
	if err := state.Record(line, count); err != nil {
		return err
	}
	if !scope.Apply {
		return nil
	}
	if err := erasePrincipalPictures(ctx, conn, scope.PrincipalID, e.runSessions); err != nil {
		return err
	}
	if !e.runSessions {
		if count > 0 {
			if err := deleteOwnedSessionsBottomUp(ctx, conn, scope.PrincipalID); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM runtime_event WHERE kind = ? AND json_valid(payload_json) AND json_extract(payload_json, '$.principal_id') = ?`,
			principal.AccessOwnerActionEventKind, scope.PrincipalID,
		); err != nil {
			return classify(fmt.Errorf("erase principal owner actions: %w", err))
		}
		return nil
	}
	if count == 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, deleteQuery, scope.PrincipalID); err != nil {
		return classify(fmt.Errorf("erase principal data: %w", err))
	}
	return nil
}

func erasePrincipalPictures(ctx context.Context, conn sqlite.Querier, principalID string, runSessions bool) error {
	var tables int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'generated_image'`).Scan(&tables); err != nil {
		return classify(fmt.Errorf("look up pictures: %w", err))
	}
	if tables == 0 {
		return nil
	}
	predicate := `NOT ` + runSessionPredicate
	if runSessions {
		predicate = runSessionPredicate
	}
	if !runSessions {
		if _, err := conn.ExecContext(ctx, `DELETE FROM artifact_ref WHERE session_id IS NULL AND id IN (
			SELECT artifact_id FROM generated_image WHERE owner_id = ? AND artifact_id IS NOT NULL
			UNION SELECT retired_artifact_id FROM generated_image WHERE owner_id = ?)`, principalID, principalID); err != nil {
			return classify(fmt.Errorf("erase principal picture files: %w", err))
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM generated_image WHERE owner_id = ?`, principalID); err != nil {
			return classify(fmt.Errorf("erase principal pictures: %w", err))
		}
	}
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM generated_image WHERE session_id IN (SELECT id FROM session WHERE owner_id = ? AND `+predicate+`)`, principalID,
	); err != nil {
		return classify(fmt.Errorf("erase principal pictures: %w", err))
	}
	return nil
}

func listOwnedForkSessionIDs(ctx context.Context, conn sqlite.Querier, ownerID string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `
		WITH RECURSIVE fork_tree(id, depth) AS (
			SELECT s.id, 0
			FROM session s
			WHERE s.owner_id = ? AND NOT `+runSessionPredicate+`
			  AND NOT EXISTS (SELECT 1 FROM session_fork f WHERE f.child_session_id = s.id)
			UNION ALL
			SELECT f.child_session_id, ft.depth + 1
			FROM session_fork f
			JOIN fork_tree ft ON ft.id = f.source_session_id
			JOIN session cs ON cs.id = f.child_session_id
			WHERE cs.owner_id = ? AND ft.depth < 64
		)
		SELECT id FROM fork_tree ORDER BY depth DESC, id ASC`,
		ownerID, ownerID,
	)
	if err != nil {
		return nil, classify(fmt.Errorf("list owned fork sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()

	var orderedIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, classify(fmt.Errorf("scan owned fork session: %w", err))
		}
		orderedIDs = append(orderedIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("iterate owned fork sessions: %w", err))
	}
	return orderedIDs, nil
}

func deleteOwnedSessionsBottomUp(ctx context.Context, conn sqlite.Querier, ownerID string) error {
	orderedIDs, err := listOwnedForkSessionIDs(ctx, conn, ownerID)
	if err != nil {
		return err
	}
	for _, id := range orderedIDs {
		if _, err := conn.ExecContext(ctx, `DELETE FROM session WHERE id = ? AND owner_id = ?`, id, ownerID); err != nil {
			return classify(fmt.Errorf("erase principal session %s: %w", id, err))
		}
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM session WHERE owner_id = ? AND NOT `+runSessionPredicate, ownerID); err != nil {
		return classify(fmt.Errorf("erase principal data: %w", err))
	}
	return nil
}
