package turnops

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const maxTranscriptSummaryRunes = 160

type TranscriptRequest struct {
	SessionID          string
	CallerOwnerID      string
	FromSequence       uint64
	ToSequence         uint64
	MaxEvents          int
	MaxTranscriptBytes int64
}

type TranscriptRow struct {
	Sequence uint64 `json:"sequence"`
	TurnID   string `json:"turn_id"`
	Author   string `json:"author"`
	Kind     string `json:"kind"`
	Summary  string `json:"summary"`
}

type TranscriptResult struct {
	Rows         []TranscriptRow
	SourceDigest string
}

func TranscriptTable(ctx context.Context, db *sql.DB, vault *secret.Vault, req *TranscriptRequest) (*TranscriptResult, error) {
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "transcript request must not be nil")
	}
	_, events, err := loadAuthorizedRangeEvents(ctx, db, req.SessionID, req.CallerOwnerID, req.FromSequence, req.ToSequence, req.MaxEvents)
	if err != nil {
		return nil, err
	}
	sourceDigest, err := turnstore.ComputeEventRangeDigest(events)
	if err != nil {
		return nil, err
	}
	maxBytes := req.MaxTranscriptBytes
	if maxBytes <= 0 {
		maxBytes = int64(DefaultMaxTranscriptBytes)
	}

	rows := make([]TranscriptRow, 0, len(events))
	var totalBytes int64 = 12
	for i := range events {
		ev := &events[i]
		row := TranscriptRow{
			Sequence: ev.Sequence,
			TurnID:   RedactText(ev.TurnID, vault),
			Author:   RedactText(ev.Author, vault),
			Kind:     RedactText(ev.Kind, vault),
			Summary:  summarizeEvent(ev, vault),
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, fmt.Errorf("encode transcript row: %w", err)
		}
		totalBytes += int64(len(encoded)) + 1
		if totalBytes > maxBytes {
			return nil, errorf(ErrorCodeTranscriptTooLarge, "transcript output exceeds max_transcript_bytes")
		}
		rows = append(rows, row)
	}
	return &TranscriptResult{
		Rows:         rows,
		SourceDigest: sourceDigest,
	}, nil
}

func summarizeEvent(ev *turn.Event, vault *secret.Vault) string {
	if !isKnownReplayKind(ev.Kind) {
		return "unrecognized event"
	}
	if ev.Kind == turnstore.EventKindADK || ev.Kind == "adk.event.v1" {
		if text := extractADKText(ev.Payload); text != "" {
			return RedactSummary(text, vault, maxTranscriptSummaryRunes)
		}
	}
	decoded, err := decodeJSONWithNumbers(ev.Payload)
	if err != nil {
		return RedactSummary(string(ev.Payload), vault, maxTranscriptSummaryRunes)
	}
	redactedVal := redactJSONValue(decoded, vault)
	encoded, err := json.Marshal(redactedVal)
	if err != nil {
		return RedactSummary(string(ev.Payload), vault, maxTranscriptSummaryRunes)
	}
	return RedactSummary(string(encoded), vault, maxTranscriptSummaryRunes)
}

func extractADKText(payload json.RawMessage) string {
	var envelope struct {
		Content struct {
			Parts []struct {
				Text         string `json:"text"`
				FunctionCall *struct {
					Name string `json:"name"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					Name string `json:"name"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"content"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return ""
	}
	var pieces []string
	for _, p := range envelope.Content.Parts {
		if strings.TrimSpace(p.Text) != "" {
			pieces = append(pieces, strings.TrimSpace(p.Text))
		}
		if p.FunctionCall != nil && p.FunctionCall.Name != "" {
			pieces = append(pieces, "tool_call:"+p.FunctionCall.Name)
		}
		if p.FunctionResponse != nil && p.FunctionResponse.Name != "" {
			pieces = append(pieces, "tool_result:"+p.FunctionResponse.Name)
		}
	}
	return strings.Join(pieces, " ")
}
