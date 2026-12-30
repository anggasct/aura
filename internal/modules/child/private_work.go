package child

import (
	"context"
	"fmt"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

// HasPrivateWork reports whether a worker of the session handled private data.
func (s *SQLiteStore) HasPrivateWork(ctx context.Context, sessionID string) (bool, error) {
	var found bool
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM child_run WHERE parent_session_id = ? AND private = 1)`, sessionID,
	).Scan(&found); err != nil {
		return false, fmt.Errorf("read private work of session %s: %w", sessionID, err)
	}
	return found, nil
}
