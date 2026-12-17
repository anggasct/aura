package harness

import (
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn/store"
)

func loadGoldenMessageEvent(t *testing.T) *llm.Event {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "runtime", "turn_message_golden.json"))
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var ev llm.Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatalf("unmarshal golden fixture: %v", err)
	}
	return &ev
}

func TestGoldenMessageEventSurvivesFullRoundTrip(t *testing.T) {
	ctx := context.Background()
	_, sessions, events := newSessionTestDB(t)
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	if _, err := svc.Create(ctx, &CreateSessionRequest{UserID: "user-1", SessionID: "session-golden"}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	original := loadGoldenMessageEvent(t)

	re, err := turnstore.RuntimeEventFromLLM("session-golden", "turn-golden", original)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
	}
	re.Sequence = 1
	if err := events.Append(ctx, &re); err != nil {
		t.Fatalf("Append: %v", err)
	}

	reloaded, err := svc.Get(ctx, "session-golden")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if reloaded.Events().Len() != 1 {
		t.Fatalf("events = %d, want 1", reloaded.Events().Len())
	}
	got := reloaded.Events().At(0)

	if got.ID != original.ID {
		t.Errorf("ID = %q, want %q", got.ID, original.ID)
	}
	if got.InvocationID != original.InvocationID {
		t.Errorf("InvocationID = %q, want %q", got.InvocationID, original.InvocationID)
	}
	if got.Branch != original.Branch {
		t.Errorf("Branch = %q, want %q", got.Branch, original.Branch)
	}
	if got.Author != original.Author {
		t.Errorf("Author = %q, want %q", got.Author, original.Author)
	}
	if got.Content == nil || len(got.Content.Parts) == 0 || got.Content.Parts[0].Text != "golden answer" {
		t.Errorf("Content = %+v, want the golden answer text", got.Content)
	}
	if got.Actions.TransferToAgent != "researcher" || !got.Actions.Escalate {
		t.Errorf("Actions = %+v, want transfer+escalate preserved", got.Actions)
	}
	if len(got.LongRunningToolIDs) != 2 || got.LongRunningToolIDs[0] != "tool-1" {
		t.Errorf("LongRunningToolIDs = %v, want [tool-1 tool-2]", got.LongRunningToolIDs)
	}
	if got.UsageMetadata == nil || got.UsageMetadata.TotalTokenCount != 30 {
		t.Errorf("UsageMetadata = %+v, want total 30", got.UsageMetadata)
	}

	persisted, err := sessions.ListEvents(ctx, "session-golden", 0, 1)
	if err != nil || len(persisted) != 1 {
		t.Fatalf("ListEvents = %d, %v; want 1", len(persisted), err)
	}
	var payload struct {
		Content            json.RawMessage  `json:"content,omitempty"`
		Actions            llm.EventActions `json:"actions"`
		LongRunningToolIDs []string         `json:"longRunningToolIds,omitempty"`
		Usage              json.RawMessage  `json:"usage,omitempty"`
	}
	if err := json.Unmarshal(persisted[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal stored payload: %v", err)
	}
	if len(payload.LongRunningToolIDs) != 2 {
		t.Errorf("stored LongRunningToolIDs = %v, want 2", payload.LongRunningToolIDs)
	}
}

func TestGoldenMessageEventStoredBytesStable(t *testing.T) {
	original := loadGoldenMessageEvent(t)
	re, err := turnstore.RuntimeEventFromLLM("session-golden", "turn-1", original)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
	}

	roundTripped, err := turnstore.RuntimeEventToLLM(&re)
	if err != nil {
		t.Fatalf("RuntimeEventToLLM: %v", err)
	}
	if roundTripped.ID != original.ID || roundTripped.Branch != original.Branch {
		t.Errorf("round trip lost identity: %+v vs %+v", roundTripped, original)
	}
}
