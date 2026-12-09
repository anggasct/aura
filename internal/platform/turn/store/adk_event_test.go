package turnstore

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"reflect"
	"testing"
	"time"
)

func TestADKEventRoundTripPreservesRequiredFields(t *testing.T) {
	original := &llm.Event{
		ID:           "event-1",
		Timestamp:    time.Now().UTC().Truncate(time.Millisecond),
		InvocationID: "invocation-1",
		Branch:       "agent_1.agent_2",
		Author:       "model",
		Actions: llm.EventActions{
			StateDelta:      map[string]any{"k": "v"},
			ArtifactDelta:   map[string]int64{"file.txt": 1},
			TransferToAgent: "sub-agent",
			Escalate:        true,
		},
		LongRunningToolIDs: []string{"tool-call-1", "tool-call-2"},
	}
	original.Content = llm.NewContentFromText("final answer", llm.RoleModel)
	original.FinishReason = llm.FinishReasonMaxTokens
	original.UsageMetadata = &llm.UsageMetadata{
		PromptTokenCount:     10,
		CandidatesTokenCount: 20,
		TotalTokenCount:      30,
	}

	re, err := RuntimeEventFromADK("session-1", "turn-1", original)
	if err != nil {
		t.Fatalf("RuntimeEventFromADK: %v", err)
	}
	re.Sequence = 1

	roundTripped, err := RuntimeEventToADK(&re)
	if err != nil {
		t.Fatalf("RuntimeEventToADK: %v", err)
	}

	if roundTripped.InvocationID != original.InvocationID {
		t.Errorf("InvocationID = %q, want %q", roundTripped.InvocationID, original.InvocationID)
	}
	if roundTripped.Branch != original.Branch {
		t.Errorf("Branch = %q, want %q", roundTripped.Branch, original.Branch)
	}
	if roundTripped.Author != original.Author {
		t.Errorf("Author = %q, want %q", roundTripped.Author, original.Author)
	}
	if !reflect.DeepEqual(roundTripped.Actions, original.Actions) {
		t.Errorf("Actions = %+v, want %+v", roundTripped.Actions, original.Actions)
	}
	if !reflect.DeepEqual(roundTripped.LongRunningToolIDs, original.LongRunningToolIDs) {
		t.Errorf("LongRunningToolIDs = %v, want %v", roundTripped.LongRunningToolIDs, original.LongRunningToolIDs)
	}
	if !reflect.DeepEqual(roundTripped.Content, original.Content) {
		t.Errorf("Content = %+v, want %+v", roundTripped.Content, original.Content)
	}
	if !reflect.DeepEqual(roundTripped.UsageMetadata, original.UsageMetadata) {
		t.Errorf("UsageMetadata = %+v, want %+v", roundTripped.UsageMetadata, original.UsageMetadata)
	}
	if roundTripped.FinishReason != original.FinishReason {
		t.Errorf("FinishReason = %q, want %q", roundTripped.FinishReason, original.FinishReason)
	}
}

func TestReplayTurnReturnsTerminalEvent(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	mustCreateSession(t, db, "session-1")
	events := NewEventStore(db)

	thinking := &llm.Event{
		ID:           "event-thinking",
		Timestamp:    time.Now().UTC(),
		InvocationID: "invocation-1",
		Author:       "model",
	}
	thinking.Content = llm.NewContentFromText("thinking...", llm.RoleModel)
	thinking.Partial = true

	final := &llm.Event{
		ID:           "event-final",
		Timestamp:    time.Now().UTC(),
		InvocationID: "invocation-1",
		Author:       "model",
	}
	final.Content = llm.NewContentFromText("final answer", llm.RoleModel)

	for i, ev := range []*llm.Event{thinking, final} {
		re, err := RuntimeEventFromADK("session-1", "turn-1", ev)
		if err != nil {
			t.Fatalf("RuntimeEventFromADK: %v", err)
		}
		re.Sequence = uint64(i + 1)
		if err := events.Append(ctx, &re); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}

	terminal, found, err := ReplayTurn(ctx, db, "session-1", "turn-1")
	if err != nil {
		t.Fatalf("ReplayTurn: %v", err)
	}
	if !found {
		t.Fatal("ReplayTurn found = false, want true")
	}
	if terminal.ID != "event-final" {
		t.Errorf("terminal.ID = %s, want event-final", terminal.ID)
	}
}

func TestReplayTurnNotYetFinal(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	mustCreateSession(t, db, "session-1")
	events := NewEventStore(db)

	thinking := &llm.Event{ID: "event-thinking", Timestamp: time.Now().UTC(), InvocationID: "invocation-1", Author: "model"}
	thinking.Content = llm.NewContentFromText("still thinking", llm.RoleModel)
	thinking.Partial = true

	re, err := RuntimeEventFromADK("session-1", "turn-1", thinking)
	if err != nil {
		t.Fatalf("RuntimeEventFromADK: %v", err)
	}
	re.Sequence = 1
	if err := events.Append(ctx, &re); err != nil {
		t.Fatalf("Append: %v", err)
	}

	_, found, err := ReplayTurn(ctx, db, "session-1", "turn-1")
	if err != nil {
		t.Fatalf("ReplayTurn: %v", err)
	}
	if found {
		t.Fatal("ReplayTurn found = true, want false (turn not yet final)")
	}
}
