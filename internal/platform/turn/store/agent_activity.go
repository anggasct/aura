package turnstore

import (
	"context"
	"database/sql"
)

// LastActivityByAgent returns, per persona, when one of its sessions last changed.
// Sessions of workers count, so a persona that only does tasks has a time too.
func LastActivityByAgent(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT agent_id, MAX(updated_at) FROM session GROUP BY agent_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var agentID, updatedAt string
		if err := rows.Scan(&agentID, &updatedAt); err != nil {
			return nil, err
		}
		out[agentID] = updatedAt
	}
	return out, rows.Err()
}
