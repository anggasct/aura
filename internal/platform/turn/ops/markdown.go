package turnops

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

// MarkdownResult is a chat as a file the owner can keep.
type MarkdownResult struct {
	Title     string
	Markdown  string
	Truncated bool
}

// MarkdownTranscript renders what was said in the owner's chat, redacted like
// the terminal transcript. Tool calls, thoughts and partial text are left out.
func MarkdownTranscript(ctx context.Context, db *sql.DB, vault *secret.Vault, sessionID, ownerID string) (MarkdownResult, error) {
	if db == nil {
		return MarkdownResult{}, errorf(ErrorCodeInvalidArgument, "db must not be nil")
	}
	svc := turnstore.NewSessionService(db)
	sess, err := svc.Get(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return MarkdownResult{}, fault.New(turnstore.ErrorCodeSessionNotFound, "session not found")
	}
	if err != nil {
		return MarkdownResult{}, err
	}
	if ownerID == "" || sess.OwnerID != ownerID {
		return MarkdownResult{}, fault.New(turnstore.ErrorCodePolicyDenied, "session access denied")
	}
	events, err := svc.ListEvents(ctx, sessionID, 0, DefaultMaxEvents+1)
	if err != nil {
		return MarkdownResult{}, err
	}
	result := MarkdownResult{Title: RedactSummary(sess.Title, vault, 0)}
	if len(events) > DefaultMaxEvents {
		events, result.Truncated = events[:DefaultMaxEvents], true
	}
	title := result.Title
	if title == "" {
		title = "Chat"
	}
	var out strings.Builder
	out.WriteString("# " + title + "\n")
	for i := range events {
		if events[i].Kind != turnstore.EventKindMessage {
			continue
		}
		speaker, text := saidText(events[i].Payload)
		if text == "" {
			continue
		}
		block := "\n**" + speaker + "** · " + events[i].CreatedAt.UTC().Format("2006-01-02 15:04 MST") + "\n\n" + RedactText(text, vault) + "\n"
		if int64(out.Len()+len(block)) > int64(DefaultMaxTranscriptBytes) {
			result.Truncated = true
			break
		}
		out.WriteString(block)
	}
	result.Markdown = out.String()
	return result, nil
}

func saidText(payload json.RawMessage) (speaker, text string) {
	var envelope struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool            `json:"partial"`
		Wakeup  json.RawMessage `json:"wakeup"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return "", ""
	}
	if envelope.Content == nil || envelope.Partial || len(envelope.Wakeup) > 0 && string(envelope.Wakeup) != "null" {
		return "", ""
	}
	switch envelope.Content.Role {
	case "user":
		speaker = "You"
	case "model":
		speaker = "Aura"
	default:
		return "", ""
	}
	var said strings.Builder
	for _, part := range envelope.Content.Parts {
		if !part.Thought {
			said.WriteString(part.Text)
		}
	}
	return speaker, strings.TrimSpace(said.String())
}
