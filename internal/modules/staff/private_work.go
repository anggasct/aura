package staff

import (
	"context"
	"fmt"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

// HasPrivateWork reports whether a team task or check of the session is private.
func (s *SQLiteStore) HasPrivateWork(ctx context.Context, sessionID string) (bool, error) {
	var found bool
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM staff_group g WHERE g.session_id = ? AND (
			g.check_private = 1
			OR EXISTS (SELECT 1 FROM staff_group_task t WHERE t.group_id = g.id AND t.private = 1)))`, sessionID,
	).Scan(&found); err != nil {
		return false, fmt.Errorf("read private team work of session %s: %w", sessionID, err)
	}
	return found, nil
}
