package turnstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const maxSessionProjectIDLen = 64

func (s *TurnStore) SetSessionProject(ctx context.Context, ownerID, sessionID, projectID string) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" || turn.IsReservedSessionID(id) {
		return fault.New(ErrorCodeInvalidArgument, "invalid session id for project update")
	}
	projID := strings.TrimSpace(projectID)
	if len(projID) > maxSessionProjectIDLen {
		return fault.New(ErrorCodeInvalidArgument, "project_id exceeds 64 characters")
	}

	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var sessionOwner string
		if err := conn.QueryRowContext(txCtx, `SELECT owner_id FROM session WHERE id = ?`, id).Scan(&sessionOwner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fault.New(ErrorCodeSessionNotFound, "session not found")
			}
			return classify(fmt.Errorf("load session %s: %w", id, err))
		}
		if sessionOwner != owner {
			return fault.New(ErrorCodePolicyDenied, "session access denied")
		}

		var projectArg any
		if projID != "" {
			var projOwner string
			var archived int
			if err := conn.QueryRowContext(txCtx, `SELECT owner_id, archived FROM project WHERE id = ?`, projID).Scan(&projOwner, &archived); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return fault.New(ErrorCodeProjectNotFound, "project not found")
				}
				return classify(fmt.Errorf("load project %s: %w", projID, err))
			}
			if projOwner != owner {
				return fault.New(ErrorCodeProjectNotFound, "project not found")
			}
			if archived != 0 {
				return fault.New(ErrorCodeProjectArchived, "project is archived")
			}
			projectArg = projID
		}

		now := sqlite.FormatTime(time.Now().UTC())
		res, err := conn.ExecContext(
			txCtx,
			`UPDATE session SET project_id = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			projectArg, now, id, owner,
		)
		if err != nil {
			return classify(fmt.Errorf("update session project %s: %w", id, err))
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return classify(err)
		}
		if rows == 0 {
			return fault.New(ErrorCodeSessionNotFound, "session not found")
		}
		return nil
	})
}
