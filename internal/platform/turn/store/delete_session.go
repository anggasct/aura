package turnstore

import (
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type DeleteSessionRequest struct {
	OwnerID       string
	SessionID     string
	CascadeForks  bool
	HasActiveTurn func(ctx context.Context, sessionID string) (bool, error)
}

type DeleteSessionResult struct {
	DeletedSessionIDs []string
}

func (s *TurnStore) DeleteOwnerSession(ctx context.Context, req *DeleteSessionRequest) (DeleteSessionResult, error) {
	if s == nil || s.db == nil {
		return DeleteSessionResult{}, errNilArgument("db")
	}
	if req == nil {
		return DeleteSessionResult{}, errNilArgument("request")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		return DeleteSessionResult{}, errorf(ErrorCodePolicyDenied, "owner_id is required")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return DeleteSessionResult{}, errorf(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if isRunSessionID(sessionID) || turn.IsReservedSessionID(sessionID) {
		return DeleteSessionResult{}, errorf(ErrorCodeInvalidArgument, "internal run sessions cannot be deleted")
	}

	conn := sqlite.Conn(ctx, s.db)
	sess, err := loadSessionInTx(ctx, conn, sessionID)
	if err != nil {
		return DeleteSessionResult{}, err
	}
	if sess.OwnerID != ownerID {
		return DeleteSessionResult{}, errorf(ErrorCodePolicyDenied, "session access denied")
	}

	if req.HasActiveTurn != nil {
		busy, bErr := req.HasActiveTurn(ctx, sessionID)
		if bErr != nil {
			return DeleteSessionResult{}, fmt.Errorf("check active turn for session %s: %w", sessionID, bErr)
		}
		if busy {
			return DeleteSessionResult{}, errorf(ErrorCodeSessionBusy, "cancel the active turn before deleting this session")
		}
	}

	descendants, err := listDescendantForkIDs(ctx, conn, sessionID)
	if err != nil {
		return DeleteSessionResult{}, err
	}
	if len(descendants) > 0 && !req.CascadeForks {
		return DeleteSessionResult{}, errorf(
			ErrorCodeSessionHasForks,
			"session has forked child sessions; pass cascade_forks=true to delete descendants",
		)
	}
	if req.HasActiveTurn != nil {
		for _, childID := range descendants {
			busy, bErr := req.HasActiveTurn(ctx, childID)
			if bErr != nil {
				return DeleteSessionResult{}, fmt.Errorf("check active turn for forked session %s: %w", childID, bErr)
			}
			if busy {
				return DeleteSessionResult{}, errorf(ErrorCodeSessionBusy, "cancel the active turn before deleting this session")
			}
		}
	}

	var deleted []string
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		txConn := sqlite.Conn(txCtx, s.db)
		current, lErr := loadSessionInTx(txCtx, txConn, sessionID)
		if lErr != nil {
			return lErr
		}
		if current.OwnerID != ownerID {
			return errorf(ErrorCodePolicyDenied, "session access denied")
		}

		txDescendants, dErr := listDescendantForkIDs(txCtx, txConn, sessionID)
		if dErr != nil {
			return dErr
		}
		if len(txDescendants) > 0 && !req.CascadeForks {
			return errorf(
				ErrorCodeSessionHasForks,
				"session has forked child sessions; pass cascade_forks=true to delete descendants",
			)
		}

		ordered := make([]string, 0, len(txDescendants)+1)
		ordered = append(ordered, txDescendants...)
		ordered = append(ordered, sessionID)
		for _, hook := range s.snapshotPreSessionDeleteHooks() {
			if hookErr := hook(txCtx, ownerID, ordered); hookErr != nil {
				return hookErr
			}
		}

		for _, childID := range txDescendants {
			res, execErr := txConn.ExecContext(txCtx, `DELETE FROM session WHERE id = ? AND owner_id = ?`, childID, ownerID)
			if execErr != nil {
				return classify(fmt.Errorf("delete forked session %s: %w", childID, execErr))
			}
			affected, affErr := res.RowsAffected()
			if affErr != nil {
				return classify(fmt.Errorf("rows affected for forked session %s: %w", childID, affErr))
			}
			if affected == 0 {
				return errorf(ErrorCodePolicyDenied, "forked session access denied")
			}
		}

		res, execErr := txConn.ExecContext(txCtx, `DELETE FROM session WHERE id = ? AND owner_id = ?`, sessionID, ownerID)
		if execErr != nil {
			return classify(fmt.Errorf("delete session %s: %w", sessionID, execErr))
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return classify(fmt.Errorf("rows affected for session %s: %w", sessionID, affErr))
		}
		if affected == 0 {
			return errorf(ErrorCodeSessionNotFound, "session not found")
		}
		for _, hook := range s.snapshotSessionDeleteHooks() {
			if hookErr := hook(txCtx, ownerID, ordered); hookErr != nil {
				return hookErr
			}
		}
		deleted = ordered
		return nil
	})
	if err != nil {
		return DeleteSessionResult{}, err
	}
	return DeleteSessionResult{DeletedSessionIDs: deleted}, nil
}

func listDescendantForkIDs(ctx context.Context, conn sqlite.Querier, rootSessionID string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `
		WITH RECURSIVE fork_tree(id, depth) AS (
			SELECT f.child_session_id, 1
			FROM session_fork f
			WHERE f.source_session_id = ?
			UNION ALL
			SELECT f.child_session_id, ft.depth + 1
			FROM session_fork f
			JOIN fork_tree ft ON ft.id = f.source_session_id
			WHERE ft.depth < 64
		)
		SELECT id
		FROM fork_tree
		GROUP BY id
		ORDER BY MAX(depth) DESC, id ASC`,
		rootSessionID,
	)
	if err != nil {
		return nil, classify(fmt.Errorf("list descendant fork sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, classify(fmt.Errorf("scan descendant fork session: %w", err))
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("iterate descendant fork sessions: %w", err))
	}
	return ids, nil
}
