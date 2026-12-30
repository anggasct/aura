package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"strings"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const EventKindMessage = "turn.message"

const turnMessageSchemaVersion uint16 = 1

type turnMessagePayload struct {
	Content            *llm.Content     `json:"content,omitempty"`
	Actions            llm.EventActions `json:"actions"`
	LongRunningToolIDs []string         `json:"longRunningToolIds,omitempty"`
	Partial            bool             `json:"partial,omitempty"`
	FinishReason       llm.FinishReason `json:"finishReason,omitempty"`
	Wakeup             *turn.WakeupMeta `json:"wakeup,omitempty"`
	// Automatic marks a message the server wrote in the owner's place.
	Automatic bool `json:"automatic,omitempty"`
}

func eventWakeupMetadata(ev *llm.Event) *turn.WakeupMeta {
	if ev == nil || ev.CustomMetadata == nil {
		return nil
	}
	raw, ok := ev.CustomMetadata["wakeup"]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case *turn.WakeupMeta:
		return v.Clone()
	case turn.WakeupMeta:
		return v.Clone()
	default:
		return nil
	}
}

func EventModelMetadata(ev *llm.Event) (definitionID, modelVersion string) {
	if ev == nil {
		return "", ""
	}
	if raw, ok := ev.CustomMetadata["model_definition_id"]; ok {
		if s, ok := raw.(string); ok {
			definitionID = strings.TrimSpace(s)
		}
	}
	modelVersion = strings.TrimSpace(ev.ModelVersion)
	return definitionID, modelVersion
}

func RuntimeEventFromLLM(sessionID, turnID string, ev *llm.Event) (turn.Event, error) {
	if ev == nil {
		return turn.Event{}, errNilArgument("event")
	}
	payloadJSON, err := json.Marshal(turnMessagePayload{
		Content:            ev.Content,
		Actions:            ev.Actions,
		LongRunningToolIDs: ev.LongRunningToolIDs,
		Partial:            ev.Partial,
		FinishReason:       ev.FinishReason,
		Wakeup:             eventWakeupMetadata(ev),
		Automatic:          strings.HasPrefix(ev.ID, turn.StopFeedbackEventPrefix),
	})
	if err != nil {
		return turn.Event{}, fmt.Errorf("marshal turn message event %s payload: %w", ev.ID, err)
	}

	var usageJSON json.RawMessage
	if ev.UsageMetadata != nil {
		usageJSON, err = json.Marshal(ev.UsageMetadata)
		if err != nil {
			return turn.Event{}, fmt.Errorf("marshal turn message event %s usage: %w", ev.ID, err)
		}
	}

	modelDefID, modelVersion := EventModelMetadata(ev)
	return turn.Event{
		ID:                ev.ID,
		SessionID:         sessionID,
		TurnID:            turnID,
		InvocationID:      ev.InvocationID,
		Branch:            ev.Branch,
		Author:            ev.Author,
		Kind:              EventKindMessage,
		SchemaVersion:     turnMessageSchemaVersion,
		Payload:           payloadJSON,
		ProviderUsage:     usageJSON,
		ModelDefinitionID: modelDefID,
		ModelVersion:      modelVersion,
		CreatedAt:         ev.Timestamp,
	}, nil
}

func RuntimeEventToLLM(e *turn.Event) (*llm.Event, error) {
	if e == nil {
		return nil, errNilArgument("event")
	}
	if e.Kind != EventKindMessage {
		return nil, fmt.Errorf("event %s has kind %q, want %q", e.ID, e.Kind, EventKindMessage)
	}

	var payload turnMessagePayload
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal turn message event %s payload: %w", e.ID, err)
	}

	var usage *llm.UsageMetadata
	if len(e.ProviderUsage) > 0 {
		usage = &llm.UsageMetadata{}
		if err := json.Unmarshal(e.ProviderUsage, usage); err != nil {
			return nil, fmt.Errorf("unmarshal turn message event %s usage: %w", e.ID, err)
		}
	}

	var customMeta map[string]any
	if payload.Wakeup != nil {
		customMeta = map[string]any{
			"wakeup": payload.Wakeup.Clone(),
		}
	}

	return &llm.Event{
		LLMResponse: llm.LLMResponse{
			Content:        payload.Content,
			UsageMetadata:  usage,
			Partial:        payload.Partial,
			FinishReason:   payload.FinishReason,
			CustomMetadata: customMeta,
		},
		ID:                 e.ID,
		Timestamp:          e.CreatedAt,
		InvocationID:       e.InvocationID,
		Branch:             e.Branch,
		Author:             e.Author,
		Actions:            payload.Actions,
		LongRunningToolIDs: payload.LongRunningToolIDs,
	}, nil
}

func ReplayTurn(ctx context.Context, db *sql.DB, sessionID, turnID string) (event *llm.Event, found bool, err error) {
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx,
		`SELECT `+selectRuntimeEventColumns+`
		 FROM runtime_event
		 WHERE session_id = ? AND turn_id = ?
		 ORDER BY sequence ASC`,
		sessionID, turnID,
	)
	if err != nil {
		return nil, false, classify(fmt.Errorf("replay turn %s: %w", turnID, err))
	}
	defer func() { _ = rows.Close() }()

	var terminal *llm.Event
	for rows.Next() {
		e, err := scanRuntimeEvent(rows)
		if err != nil {
			return nil, false, fmt.Errorf("replay turn %s: %w", turnID, err)
		}
		ev, err := RuntimeEventToLLM(&e)
		if err != nil {
			return nil, false, fmt.Errorf("replay turn %s: %w", turnID, err)
		}
		if ev.IsFinalResponse() {
			terminal = ev
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, classify(fmt.Errorf("replay turn %s: %w", turnID, err))
	}
	return terminal, terminal != nil, nil
}

func ModelText(payload json.RawMessage, includePartial bool) string {
	if len(payload) == 0 {
		return ""
	}
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text    *string `json:"text"`
				Thought bool    `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return ""
	}
	if decoded.Content == nil {
		return ""
	}
	if decoded.Content.Role == "user" {
		return ""
	}
	if decoded.Partial && !includePartial {
		return ""
	}
	var out strings.Builder
	for _, part := range decoded.Content.Parts {
		if part.Thought || part.Text == nil {
			continue
		}
		out.WriteString(*part.Text)
	}
	return out.String()
}

func HasToolActivity(payload json.RawMessage) bool {
	if len(payload) == 0 {
		return false
	}
	var decoded struct {
		Content *struct {
			Parts []struct {
				FunctionCall     *struct{} `json:"functionCall"`
				FunctionResponse *struct{} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return false
	}
	if decoded.Content != nil {
		for _, part := range decoded.Content.Parts {
			if part.FunctionCall != nil || part.FunctionResponse != nil {
				return true
			}
		}
	}
	return false
}
