package memory

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Episode struct {
	ID           string
	OwnerID      string
	AgentID      string
	SessionID    string
	Kind         string
	FromSequence int64
	ToSequence   int64
	Content      string
	Tainted      bool
	CreatedAt    time.Time
}

func (s *SQLiteStore) ListEpisodeScopes(ctx context.Context, ownerID string) ([]string, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "db must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" || owner != principal.OwnerID {
		return []string{}, nil
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT DISTINCT d.agent_id
		 FROM memory_document d
		 JOIN session s ON s.id = d.session_id
		 WHERE d.owner_id = ? AND s.owner_id = ? AND s.learn = 1
		 ORDER BY d.agent_id ASC`,
		owner, owner,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list memory episode scopes: %w", err))
	}
	defer func() { _ = rows.Close() }()
	scopes := make([]string, 0)
	for rows.Next() {
		var agentID string
		if err := rows.Scan(&agentID); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan memory episode scope: %w", err))
		}
		trimmed := strings.TrimSpace(agentID)
		if trimmed != "" {
			scopes = append(scopes, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list memory episode scopes: %w", err))
	}
	return scopes, nil
}

func (s *SQLiteStore) ListEpisodesSince(ctx context.Context, ownerID, agentID string, afterCreatedAt time.Time, afterID string, limit int, now time.Time) ([]Episode, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "db must not be nil")
	}
	if limit <= 0 || limit > 500 {
		return nil, fault.New(ErrorCodeInvalidArgument, "episode limit must be between 1 and 500")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" || owner != principal.OwnerID {
		return []Episode{}, nil
	}
	agent := strings.TrimSpace(agentID)
	if agent == "" {
		agent = "main"
	}
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	sqlQuery := `SELECT d.id, d.owner_id, d.agent_id, d.session_id, d.kind,
		d.source_from_sequence, d.source_to_sequence, d.content, d.tainted, d.created_at, d.expires_at
		FROM memory_document d
		JOIN session s ON s.id = d.session_id
		WHERE d.owner_id = ? AND s.owner_id = ? AND s.learn = 1 AND d.agent_id = ?
		  AND (d.expires_at IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', d.expires_at) >= strftime('%Y-%m-%dT%H:%M:%fZ', ?))`
	args := []any{owner, owner, agent, sqlite.FormatTime(nowUTC)}
	if !afterCreatedAt.IsZero() {
		sqlQuery += ` AND strftime('%Y-%m-%dT%H:%M:%fZ', d.created_at) >= strftime('%Y-%m-%dT%H:%M:%fZ', ?)`
		args = append(args, sqlite.FormatTime(afterCreatedAt.UTC()))
	}
	sqlQuery += ` ORDER BY strftime('%Y-%m-%dT%H:%M:%fZ', d.created_at) ASC, d.id ASC`

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list memory episodes: %w", err))
	}
	defer func() { _ = rows.Close() }()

	out := make([]Episode, 0, min(limit, 32))
	var maxRowMs time.Time
	var cutoffMs time.Time
	hasCutoff := false
	for rows.Next() {
		var ep Episode
		var tainted sql.NullInt64
		var createdRaw string
		var expiresRaw sql.NullString
		if err := rows.Scan(
			&ep.ID, &ep.OwnerID, &ep.AgentID, &ep.SessionID, &ep.Kind,
			&ep.FromSequence, &ep.ToSequence, &ep.Content, &tainted, &createdRaw, &expiresRaw,
		); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan memory episode: %w", err))
		}
		createdAt, err := sqlite.ParseTime(createdRaw)
		if err != nil {
			return nil, fmt.Errorf("parse memory episode created_at: %w", err)
		}
		createdUTC := createdAt.UTC()
		rowMs := createdUTC.Truncate(time.Millisecond)
		if hasCutoff && rowMs.After(cutoffMs) {
			break
		}
		if expiresRaw.Valid && strings.TrimSpace(expiresRaw.String) != "" {
			expAt, err := sqlite.ParseTime(expiresRaw.String)
			if err != nil {
				return nil, fmt.Errorf("parse memory episode expires_at: %w", err)
			}
			if !expAt.After(nowUTC) {
				continue
			}
		}
		if !afterCreatedAt.IsZero() {
			if createdUTC.Before(afterCreatedAt) || (createdUTC.Equal(afterCreatedAt) && ep.ID <= afterID) {
				continue
			}
		}
		ep.CreatedAt = createdUTC
		ep.Tainted = !tainted.Valid || tainted.Int64 != 0
		out = append(out, ep)
		if rowMs.After(maxRowMs) {
			maxRowMs = rowMs
		}
		if !hasCutoff && len(out) >= limit {
			cutoffMs = maxRowMs.Add(time.Millisecond)
			hasCutoff = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list memory episodes: %w", err))
	}
	slices.SortFunc(out, func(a, b Episode) int {
		if !a.CreatedAt.Equal(b.CreatedAt) {
			if a.CreatedAt.Before(b.CreatedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Module) ListEpisodeScopes(ctx context.Context, ownerID string) ([]string, error) {
	if m == nil || m.store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory module must not be nil")
	}
	return m.store.ListEpisodeScopes(ctx, ownerID)
}

func (m *Module) ListEpisodesSince(ctx context.Context, ownerID, agentID string, afterCreatedAt time.Time, afterID string, limit int) ([]Episode, error) {
	if m == nil || m.store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory module must not be nil")
	}
	return m.store.ListEpisodesSince(ctx, ownerID, agentID, afterCreatedAt, afterID, limit, time.Now().UTC())
}
