package turnstore

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestTurnMessageEventRoundTripPreservesRequiredFields(t *testing.T) {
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

	re, err := RuntimeEventFromLLM("session-1", "turn-1", original)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
	}
	re.Sequence = 1

	roundTripped, err := RuntimeEventToLLM(&re)
	if err != nil {
		t.Fatalf("RuntimeEventToLLM: %v", err)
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
		re, err := RuntimeEventFromLLM("session-1", "turn-1", ev)
		if err != nil {
			t.Fatalf("RuntimeEventFromLLM: %v", err)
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

	re, err := RuntimeEventFromLLM("session-1", "turn-1", thinking)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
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

func TestTurnMessageEventKindMigration(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "migrate.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	preSchema := sqlite.StaticSchema{
		Name: "turn",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: sessionKindIndexStepVersion, SQL: sessionKindIndexStepSQL},
			{Version: forkSchemaStepVersion, SQL: forkSchemaStepSQL},
			{Version: sessionOriginStepVersion, SQL: sessionOriginStepSQL},
			{Version: sessionDeliveryModeStepVersion, SQL: sessionDeliveryModeStepSQL},
		},
	}
	preMigrations, err := sqlite.History(preSchema)
	if err != nil {
		t.Fatalf("pre History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, preMigrations); err != nil {
		t.Fatalf("pre Migrate: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, origin, delivery_mode, metadata_json, created_at, updated_at)
		 VALUES ('session-mig', 'owner-1', 'main', 'app', '', '{}', '2026-12-17T00:00:00Z', '2026-12-17T00:00:00Z')`); err != nil {
		t.Fatalf("seed legacy session: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, branch, author, kind, schema_version, payload_json, created_at)
		 VALUES ('ev-1', 'session-mig', 1, 'turn-1', '', '', 'local-owner', 'turn.accepted', 1, '{}', '2026-12-17T00:00:00Z'),
		        ('ev-2', 'session-mig', 2, 'turn-1', 'inv-1', '', 'Aura', 'adk_event', 1, '{"content":{"role":"model","parts":[{"text":"hi"}]}}', '2026-12-17T00:00:01Z')`); err != nil {
		t.Fatalf("seed legacy events: %v", err)
	}

	fullMigrations, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("full History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, fullMigrations); err != nil {
		t.Fatalf("full Migrate: %v", err)
	}

	got, err := NewSessionService(db).ListEvents(ctx, "session-mig", 0, 10)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("events len = %d, want 2", len(got))
	}
	if got[0].Kind != "turn.accepted" {
		t.Errorf("got[0].Kind = %q, want turn.accepted", got[0].Kind)
	}
	if got[1].Kind != EventKindMessage {
		t.Errorf("got[1].Kind = %q, want %q", got[1].Kind, EventKindMessage)
	}
	decoded, err := RuntimeEventToLLM(&got[1])
	if err != nil {
		t.Fatalf("RuntimeEventToLLM: %v", err)
	}
	if decoded.Content == nil || len(decoded.Content.Parts) != 1 || decoded.Content.Parts[0].Text != "hi" {
		t.Errorf("decoded content = %+v, want text hi", decoded.Content)
	}
}

func TestModelTextExcludesThoughtParts(t *testing.T) {
	payload := json.RawMessage(`{"content":{"role":"model","parts":[{"text":"internal reasoning","thought":true},{"text":"visible reply"}]}}`)
	if got := ModelText(payload, false); got != "visible reply" {
		t.Fatalf("ModelText = %q, want %q", got, "visible reply")
	}
}
