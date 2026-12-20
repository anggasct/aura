package turnstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

func GetSessionExecutionTarget(sess *turn.Session) *turn.ExecutionTarget {
	if sess == nil || len(sess.Metadata) == 0 {
		return nil
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(sess.Metadata, &meta); err != nil {
		return nil
	}
	raw, ok := meta["execution_target"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var target turn.ExecutionTarget
	if err := json.Unmarshal(raw, &target); err != nil {
		return nil
	}
	normalized, err := turn.ValidateExecutionTarget(&target)
	if err != nil {
		return nil
	}
	return normalized
}

func (s *TurnStore) SetSessionExecutionTarget(ctx context.Context, sessionID string, target *turn.ExecutionTarget) (*turn.ExecutionTarget, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" || turn.IsReservedSessionID(id) {
		return nil, fault.New(ErrorCodeInvalidArgument, "invalid session id for execution_target update")
	}
	normalized, err := turn.ValidateExecutionTarget(target)
	if err != nil {
		return nil, err
	}
	if normalized == nil {
		normalized = &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeStation}
	}
	err = sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		conn := sqlite.Conn(ctx, s.db)
		var rawMeta string
		if qErr := conn.QueryRowContext(ctx, `SELECT metadata_json FROM session WHERE id = ?`, id).Scan(&rawMeta); qErr != nil {
			return classify(fmt.Errorf("load session metadata %s: %w", id, qErr))
		}
		meta := map[string]any{}
		if trimmed := strings.TrimSpace(rawMeta); trimmed != "" && trimmed != "null" {
			_ = json.Unmarshal([]byte(trimmed), &meta)
		}
		if normalized.Mode == turn.ExecutionTargetModeStation {
			delete(meta, "execution_target")
		} else {
			meta["execution_target"] = normalized
		}
		encoded, mErr := json.Marshal(meta)
		if mErr != nil {
			return mErr
		}
		now := sqlite.FormatTime(time.Now().UTC())
		res, uErr := conn.ExecContext(ctx, `UPDATE session SET metadata_json = ?, updated_at = ? WHERE id = ?`, string(encoded), now, id)
		if uErr != nil {
			return classify(fmt.Errorf("update session execution_target %s: %w", id, uErr))
		}
		rows, rErr := res.RowsAffected()
		if rErr != nil {
			return classify(rErr)
		}
		if rows == 0 {
			return fault.New(ErrorCodeSessionNotFound, fmt.Sprintf("session %s not found", id))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return normalized, nil
}
