package limitation

import (
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SessionLearnChecker interface {
	IsSessionLearnEnabled(ctx context.Context, sessionID string) (bool, error)
}

func (m *Module) isSessionLearnEnabled(ctx context.Context, sessionID string) bool {
	if m == nil || m.learnChecker == nil || strings.TrimSpace(sessionID) == "" {
		return true
	}
	enabled, err := m.learnChecker.IsSessionLearnEnabled(ctx, sessionID)
	if err != nil {
		if m.logger != nil {
			m.logger.WarnContext(ctx, "limitation session learn lookup failed", "component", "limitation", "error", err)
		}
		return false
	}
	return enabled
}

func (s *SQLiteStore) DeleteSessionOccurrences(ctx context.Context, sessionID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeInvalidArgument, "limitation store requires a database")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	deleted := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `DELETE FROM limitation_occurrence WHERE session_id = ?`, sessionID)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("delete session limitation occurrences: %w", err))
		}
		if n, nErr := res.RowsAffected(); nErr == nil {
			deleted = int(n)
		}
		if _, err := conn.ExecContext(txCtx, `
			DELETE FROM limitation_entry
			WHERE origin = 'observed'
			  AND NOT EXISTS (SELECT 1 FROM limitation_occurrence o WHERE o.entry_id = limitation_entry.id)
		`); err != nil {
			return sqlite.Classify(fmt.Errorf("prune orphan limitation entries: %w", err))
		}
		return nil
	})
	return deleted, err
}
