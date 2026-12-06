package turnstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type RowCounts struct {
	Sessions   int
	Events     int
	DedupeKeys int
}

func SessionExists(ctx context.Context, q sqlite.Querier, id string) bool {
	if q == nil {
		return false
	}
	return rowExists(ctx, q, `SELECT 1 FROM session WHERE id = ?`, id)
}

func EventExists(ctx context.Context, q sqlite.Querier, id string) bool {
	if q == nil {
		return false
	}
	return rowExists(ctx, q, `SELECT 1 FROM runtime_event WHERE id = ?`, id)
}

func CountRows(ctx context.Context, q sqlite.Querier) (RowCounts, error) {
	if q == nil {
		return RowCounts{}, errNilArgument("querier")
	}
	var counts RowCounts
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM session`).Scan(&counts.Sessions); err != nil {
		return RowCounts{}, classify(fmt.Errorf("count sessions: %w", err))
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM runtime_event`).Scan(&counts.Events); err != nil {
		return RowCounts{}, classify(fmt.Errorf("count events: %w", err))
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM ingress_dedupe`).Scan(&counts.DedupeKeys); err != nil {
		return RowCounts{}, classify(fmt.Errorf("count dedupe keys: %w", err))
	}
	return counts, nil
}

type AcceptedTurnSummary struct {
	SessionID string
	TurnID    string
	Origin    string
	Principal string
	CreatedAt time.Time
}

const maxRecentAcceptedLimit = 500

func escapeLikePrefix(prefix string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(prefix) + "%"
}

func RecentAcceptedByOriginPrefix(ctx context.Context, q sqlite.Querier, prefix string, since time.Time, limit int) ([]AcceptedTurnSummary, error) {
	if q == nil {
		return nil, errNilArgument("querier")
	}
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 50
	}
	if limit > maxRecentAcceptedLimit {
		limit = maxRecentAcceptedLimit
	}
	query := `
		SELECT session_id, turn_id, payload_json, created_at
		FROM runtime_event
		WHERE kind = ? AND created_at >= ?`
	args := []any{string(turn.EventKindTurnAccepted), since.UTC().Format(time.RFC3339Nano)}
	if prefix != "" {
		query += ` AND json_extract(payload_json, '$.origin') LIKE ? ESCAPE '\'`
		args = append(args, escapeLikePrefix(prefix))
	}
	query += ` ORDER BY created_at DESC, sequence DESC LIMIT ?`
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(fmt.Errorf("query recent accepted turns: %w", err))
	}
	defer func() { _ = rows.Close() }()

	var out []AcceptedTurnSummary
	for rows.Next() {
		var (
			sessionID  string
			turnID     string
			payloadRaw string
			createdRaw string
		)
		if err := rows.Scan(&sessionID, &turnID, &payloadRaw, &createdRaw); err != nil {
			return nil, classify(fmt.Errorf("scan accepted turn: %w", err))
		}
		var payload struct {
			Origin    string `json:"origin"`
			Principal string `json:"principal"`
		}
		if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
			continue
		}
		if prefix != "" && !strings.HasPrefix(payload.Origin, prefix) {
			continue
		}
		createdAt, err := time.Parse(time.RFC3339Nano, createdRaw)
		if err != nil {
			continue
		}
		out = append(out, AcceptedTurnSummary{
			SessionID: sessionID,
			TurnID:    turnID,
			Origin:    payload.Origin,
			Principal: payload.Principal,
			CreatedAt: createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("iterate accepted turns: %w", err))
	}
	return out, nil
}
