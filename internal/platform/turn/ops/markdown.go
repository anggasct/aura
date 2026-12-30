package turnops

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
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
	page, err := turnstore.NewTurnStore(db).ListEventsPage(ctx, turnstore.ListEventsFilter{SessionID: sessionID, Tail: true, Limit: DefaultMaxEvents})
	if err != nil {
		return MarkdownResult{}, err
	}
	result := MarkdownResult{Title: RedactSummary(sess.Title, vault, 0), Truncated: page.HasMoreBefore}
	title := result.Title
	if title == "" {
		title = "Chat"
	}
	blocks, cut := newestBlocks(page.Events, vault, int(DefaultMaxTranscriptBytes))
	result.Truncated = result.Truncated || cut
	var out strings.Builder
	out.WriteString("# " + title + "\n")
	if result.Truncated {
		out.WriteString("\n_Older messages of this chat are not in this file._\n")
	}
	for _, block := range blocks {
		out.WriteString(block)
	}
	result.Markdown = out.String()
	return result, nil
}

// newestBlocks renders the messages of events, oldest first, keeping the newest
// ones that fit in limit bytes. cut reports that older ones did not fit.
func newestBlocks(events []turn.Event, vault *secret.Vault, limit int) (blocks []string, cut bool) {
	size := 0
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != turnstore.EventKindMessage {
			continue
		}
		role, text := turnstore.SaidMessage(events[i].Payload)
		if text == "" {
			continue
		}
		speaker := "Aura"
		if role == "user" {
			speaker = "You"
		}
		block := "\n**" + speaker + "** · " + events[i].CreatedAt.UTC().Format("2006-01-02 15:04 MST") + "\n\n" + RedactText(text, vault) + "\n"
		if size += len(block); size > limit {
			cut = true
			break
		}
		blocks = append(blocks, block)
	}
	slices.Reverse(blocks)
	return blocks, cut
}
