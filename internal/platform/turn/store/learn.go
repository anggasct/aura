package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type EventKeepProvenance struct {
	EventID             string
	SessionID           string
	TurnID              string
	SessionOrigin       string
	SessionExists       bool
	SessionTitle        string
	SessionProjectID    string
	Sequence            uint64
	CreatedAt           time.Time
	TurnInputTainted    bool
	HasAttachments      bool
	HasForwardedMessage bool
	Excerpt             string
}

func (s *TurnStore) SetSessionLearn(ctx context.Context, ownerID, sessionID string, learn bool) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	ownerID = strings.TrimSpace(ownerID)
	sessionID = strings.TrimSpace(sessionID)
	if ownerID == "" || sessionID == "" {
		return errorf(ErrorCodeInvalidArgument, "owner_id and session_id are required")
	}
	learnInt := 0
	learnJSON := "false"
	if learn {
		learnInt = 1
		learnJSON = "true"
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE session SET learn = ?, options_json = json_set(COALESCE(NULLIF(trim(options_json), ''), '{}'), '$.learn', json(?)), updated_at = ? WHERE id = ? AND owner_id = ?`,
		learnInt, learnJSON, sqlite.FormatTime(time.Now().UTC()), sessionID, ownerID,
	)
	if err != nil {
		return classify(fmt.Errorf("update session learn %s: %w", sessionID, err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return classify(fmt.Errorf("update session learn rows %s: %w", sessionID, err))
	}
	if affected == 0 {
		var exists int
		checkErr := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT 1 FROM session WHERE id = ?`, sessionID).Scan(&exists)
		if checkErr == nil {
			return errorf(ErrorCodePolicyDenied, "session access denied")
		}
		if errors.Is(checkErr, sql.ErrNoRows) {
			return errorf(ErrorCodeSessionNotFound, "session not found")
		}
		return classify(fmt.Errorf("check session %s: %w", sessionID, checkErr))
	}
	return nil
}

func (s *TurnStore) IsSessionLearnEnabled(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errNilArgument("db")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	var learn int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT learn FROM session WHERE id = ?`, sessionID,
	).Scan(&learn)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, classify(fmt.Errorf("read session learn %s: %w", sessionID, err))
	}
	return learn != 0, nil
}

func (s *TurnStore) GetTurnContextUsed(ctx context.Context, ownerID, sessionID, turnID string) (turn.ContextUsed, bool, error) {
	if s == nil || s.db == nil {
		return turn.ContextUsed{}, false, errNilArgument("db")
	}
	ownerID = strings.TrimSpace(ownerID)
	sessionID = strings.TrimSpace(sessionID)
	turnID = strings.TrimSpace(turnID)
	if ownerID == "" || sessionID == "" || turnID == "" {
		return turn.ContextUsed{}, false, errorf(ErrorCodeInvalidArgument, "owner_id, session_id, and turn_id are required")
	}
	conn := sqlite.Conn(ctx, s.db)
	var sessOwner string
	if err := conn.QueryRowContext(ctx, `SELECT owner_id FROM session WHERE id = ?`, sessionID).Scan(&sessOwner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return turn.ContextUsed{}, false, errorf(ErrorCodeSessionNotFound, "session not found")
		}
		return turn.ContextUsed{}, false, classify(fmt.Errorf("check session owner %s: %w", sessionID, err))
	}
	if sessOwner != ownerID {
		return turn.ContextUsed{}, false, errorf(ErrorCodePolicyDenied, "session access denied")
	}
	var payloadJSON string
	err := conn.QueryRowContext(ctx, `
		SELECT payload_json
		FROM runtime_event
		WHERE session_id = ? AND turn_id = ? AND kind = ?
		ORDER BY sequence DESC
		LIMIT 1
	`, sessionID, turnID, turn.EventKindContextUsed).Scan(&payloadJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return turn.ContextUsed{}, false, nil
	}
	if err != nil {
		return turn.ContextUsed{}, false, classify(fmt.Errorf("read context used for turn %s: %w", turnID, err))
	}
	var used turn.ContextUsed
	if err := json.Unmarshal([]byte(payloadJSON), &used); err != nil {
		return turn.ContextUsed{}, false, fault.Wrap(ErrorCodeInvalidArgument, "decode turn context used payload", err)
	}
	return used, true, nil
}

func (s *TurnStore) GetEventKeepProvenance(ctx context.Context, eventIDs []string) (map[string]EventKeepProvenance, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("db")
	}
	out := make(map[string]EventKeepProvenance, len(eventIDs))
	if len(eventIDs) == 0 {
		return out, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	for _, rawID := range eventIDs {
		eventID := strings.TrimSpace(rawID)
		if eventID == "" {
			continue
		}
		if _, seen := out[eventID]; seen {
			continue
		}
		var prov EventKeepProvenance
		prov.EventID = eventID
		var seqDB int64
		var payloadJSON, createdRaw string
		var sessOrigin, sessTitle sql.NullString
		var sessProject sql.NullString
		var sessID sql.NullString
		err := conn.QueryRowContext(ctx, `
			SELECT e.session_id, e.turn_id, e.sequence, e.payload_json, e.created_at,
			       s.id, s.origin, s.title, s.project_id
			FROM runtime_event e
			LEFT JOIN session s ON s.id = e.session_id
			WHERE e.id = ?
			LIMIT 1
		`, eventID).Scan(
			&prov.SessionID, &prov.TurnID, &seqDB, &payloadJSON, &createdRaw,
			&sessID, &sessOrigin, &sessTitle, &sessProject,
		)
		if errors.Is(err, sql.ErrNoRows) {
			out[eventID] = prov
			continue
		}
		if err != nil {
			return nil, classify(fmt.Errorf("read event provenance %s: %w", eventID, err))
		}
		if seqDB > 0 {
			seq, sErr := sequenceFromDB(seqDB)
			if sErr != nil {
				return nil, sErr
			}
			prov.Sequence = seq
		}
		if ts, pErr := sqlite.ParseTime(createdRaw); pErr == nil {
			prov.CreatedAt = ts.UTC()
		}
		if sessID.Valid {
			prov.SessionExists = true
		}
		if sessOrigin.Valid {
			prov.SessionOrigin = strings.TrimSpace(sessOrigin.String)
		}
		if sessTitle.Valid {
			prov.SessionTitle = strings.TrimSpace(sessTitle.String)
		}
		if sessProject.Valid {
			prov.SessionProjectID = strings.TrimSpace(sessProject.String)
		}

		hasAttach, hasFwd, excerpt := inspectMessagePayloadForKeep([]byte(payloadJSON))
		prov.HasAttachments = hasAttach
		prov.HasForwardedMessage = hasFwd
		prov.Excerpt = excerpt

		if prov.SessionID != "" && prov.TurnID != "" {
			tainted, turnAttach, turnFwd, tErr := inspectTurnTaintAndParts(ctx, conn, prov.SessionID, prov.TurnID, seqDB)
			if tErr != nil {
				return nil, tErr
			}
			prov.TurnInputTainted = tainted
			if turnAttach {
				prov.HasAttachments = true
			}
			if turnFwd {
				prov.HasForwardedMessage = true
			}
		}
		out[eventID] = prov
	}
	return out, nil
}

func inspectTurnTaintAndParts(ctx context.Context, conn sqlite.Querier, sessionID, turnID string, seqDB int64) (tainted, hasAttach, hasFwd bool, err error) {
	var taintCount int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM runtime_event
		WHERE session_id = ? AND kind = ? AND (turn_id = ? OR sequence <= ?)
	`, sessionID, turn.EventKindSessionTainted, turnID, seqDB).Scan(&taintCount); err != nil {
		return true, false, false, classify(fmt.Errorf("check turn taint marks: %w", err))
	}
	if taintCount > 0 {
		tainted = true
	}

	rows, err := conn.QueryContext(ctx, `
		SELECT kind, payload_json
		FROM runtime_event
		WHERE session_id = ? AND turn_id = ? AND kind IN (?, ?)
	`, sessionID, turnID, EventKindMessage, turn.EventKindTurnAccepted)
	if err != nil {
		return true, false, false, classify(fmt.Errorf("inspect turn events for keep: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, payload string
		if sErr := rows.Scan(&kind, &payload); sErr != nil {
			return true, false, false, classify(fmt.Errorf("scan turn event for keep: %w", sErr))
		}
		switch kind {
		case turn.EventKindTurnAccepted:
			t, a, f := inspectTurnAcceptedForKeep([]byte(payload))
			if t {
				tainted = true
			}
			if a {
				hasAttach = true
			}
			if f {
				hasFwd = true
			}
		case EventKindMessage:
			a, f, _ := inspectMessagePayloadForKeep([]byte(payload))
			if a {
				hasAttach = true
			}
			if f {
				hasFwd = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return true, false, false, classify(fmt.Errorf("iterate turn events for keep: %w", err))
	}

	var artifactCount int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM artifact_ref ar
		WHERE ar.session_id = ?
		  AND (
			ar.event_id IN (SELECT id FROM runtime_event WHERE session_id = ? AND turn_id = ?)
			OR (ar.event_id IS NULL AND ar.session_id = ?)
		  )
	`, sessionID, sessionID, turnID, sessionID).Scan(&artifactCount); err != nil {
		return true, false, false, classify(fmt.Errorf("check turn artifacts for keep: %w", err))
	}
	if artifactCount > 0 {
		hasAttach = true
	}
	return tainted, hasAttach, hasFwd, nil
}

func inspectTurnAcceptedForKeep(payload []byte) (tainted, hasAttach, hasFwd bool) {
	var acc struct {
		InputTainted     bool   `json:"input_tainted"`
		InputTaintSource string `json:"input_taint_source"`
		Forwarded        bool   `json:"forwarded"`
		Relayed          bool   `json:"relayed"`
		Parts            []struct {
			Text       string          `json:"text"`
			Source     string          `json:"source"`
			Image      json.RawMessage `json:"image"`
			Audio      json.RawMessage `json:"audio"`
			InlineData json.RawMessage `json:"inlineData"`
			FileData   json.RawMessage `json:"fileData"`
		} `json:"parts"`
	}
	if json.Unmarshal(payload, &acc) != nil {
		return false, false, false
	}
	if acc.InputTainted || strings.TrimSpace(acc.InputTaintSource) != "" {
		tainted = true
	}
	if acc.Forwarded || acc.Relayed {
		hasFwd = true
	}
	for i := range acc.Parts {
		p := &acc.Parts[i]
		if hasJSONAttachment(p.Image) || hasJSONAttachment(p.Audio) || hasJSONAttachment(p.InlineData) || hasJSONAttachment(p.FileData) {
			hasAttach = true
		}
		a, f := classifyPartSourceAndText(p.Source, p.Text)
		if a {
			hasAttach = true
		}
		if f {
			hasFwd = true
		}
	}
	return tainted, hasAttach, hasFwd
}

func hasJSONAttachment(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null" && trimmed != `""` && trimmed != "{}" && trimmed != "[]"
}

func classifyPartSourceAndText(source, text string) (hasAttach, hasFwd bool) {
	src := strings.ToLower(strings.TrimSpace(source))
	switch src {
	case string(turn.PartSourceAttachment), string(turn.PartSourceVoiceTranscript):
		hasAttach = true
	case string(turn.PartSourceRelayed), "relayed_input", "forwarded":
		hasFwd = true
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower != "" {
		if strings.Contains(lower, "[untrusted_input "+string(turn.PartSourceRelayed)) ||
			strings.Contains(lower, "[forwarded") {
			hasFwd = true
		}
		if strings.Contains(lower, "[untrusted_input "+string(turn.PartSourceAttachment)) ||
			strings.Contains(lower, "[untrusted_input "+string(turn.PartSourceVoiceTranscript)) ||
			strings.Contains(lower, "[attachment") {
			hasAttach = true
		}
		if !hasAttach && !hasFwd && strings.Contains(lower, "[untrusted_input ") {
			hasAttach = true
		}
	}
	return hasAttach, hasFwd
}

func inspectMessagePayloadForKeep(payload []byte) (hasAttach, hasFwd bool, excerpt string) {
	var parsed struct {
		Content *struct {
			Parts []struct {
				Text       string          `json:"text"`
				Image      json.RawMessage `json:"image"`
				Audio      json.RawMessage `json:"audio"`
				InlineData json.RawMessage `json:"inlineData"`
				FileData   json.RawMessage `json:"fileData"`
				Source     string          `json:"source"`
			} `json:"parts"`
		} `json:"content"`
		Forwarded   bool `json:"forwarded"`
		Relayed     bool `json:"relayed"`
		Attachments int  `json:"attachments"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return false, false, ""
	}
	if parsed.Forwarded || parsed.Relayed {
		hasFwd = true
	}
	if parsed.Attachments > 0 {
		hasAttach = true
	}
	if parsed.Content == nil {
		return hasAttach, hasFwd, ""
	}
	var texts []string
	for i := range parsed.Content.Parts {
		p := &parsed.Content.Parts[i]
		if hasJSONAttachment(p.Image) || hasJSONAttachment(p.Audio) || hasJSONAttachment(p.InlineData) || hasJSONAttachment(p.FileData) {
			hasAttach = true
		}
		a, f := classifyPartSourceAndText(p.Source, p.Text)
		if a {
			hasAttach = true
		}
		if f {
			hasFwd = true
		}
		trimmed := strings.TrimSpace(p.Text)
		if trimmed != "" {
			if !strings.HasPrefix(trimmed, turn.RecallEvidenceStart) && !strings.HasPrefix(trimmed, turn.ProfileEvidenceStart) {
				texts = append(texts, trimmed)
			}
		}
	}
	excerpt = strings.Join(texts, " ")
	if len(excerpt) > 240 {
		excerpt = excerpt[:240]
	}
	return hasAttach, hasFwd, excerpt
}
