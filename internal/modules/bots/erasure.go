package bots

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Eraser struct {
	db *sql.DB
}

func NewEraser(db *sql.DB) *Eraser {
	return &Eraser{db: db}
}

func (e *Eraser) ErasePrincipal(ctx context.Context, state *principal.ErasureState) error {
	if e == nil || e.db == nil {
		return errorf(ErrorCodeUnavailable, "bots erasure database is unavailable")
	}
	if state == nil {
		return errorf(ErrorCodeInvalidArgument, "erasure state must not be nil")
	}
	scope := state.Scope()
	principalID := strings.TrimSpace(scope.PrincipalID)
	if principalID == "" {
		return errorf(ErrorCodeInvalidArgument, "erasure principal id must not be empty")
	}
	q := sqlite.Conn(ctx, e.db)
	var peopleCount, dayCount int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_person WHERE principal_id = ?`, principalID).Scan(&peopleCount); err != nil {
		return fmt.Errorf("count bot_person rows: %w", sqlite.Classify(err))
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_day WHERE principal_id = ?`, principalID).Scan(&dayCount); err != nil {
		return fmt.Errorf("count bot_day rows: %w", sqlite.Classify(err))
	}
	if err := state.Record(principal.ErasureLineBotPeople, peopleCount); err != nil {
		return err
	}
	if err := state.Record(principal.ErasureLineBotDay, dayCount); err != nil {
		return err
	}
	if scope.Apply {
		if peopleCount > 0 {
			if _, err := q.ExecContext(ctx, `DELETE FROM bot_person WHERE principal_id = ?`, principalID); err != nil {
				return fmt.Errorf("erase bot_person rows: %w", sqlite.Classify(err))
			}
		}
		if dayCount > 0 {
			if _, err := q.ExecContext(ctx, `DELETE FROM bot_day WHERE principal_id = ?`, principalID); err != nil {
				return fmt.Errorf("erase bot_day rows: %w", sqlite.Classify(err))
			}
		}
	}
	return nil
}
