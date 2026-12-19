package effect_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestEffectReviewerColumnsMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "effect-v86.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := sqlite.History(turnstore.Schema(), effect.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre90 []sqlite.Migration
	for _, m := range history {
		if m.Version < 90 {
			pre90 = append(pre90, m)
		}
	}
	if err := sqlite.Migrate(ctx, db, pre90); err != nil {
		t.Fatalf("Migrate pre-90: %v", err)
	}
	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID:        "sess-1",
		OwnerID:   "owner-1",
		CreatedAt: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, request_redacted, prepared_at, updated_at)
		VALUES ('intent-pre', 'sess-1', 'turn-1', 'call-1', 'idem-pre', 'tool', 'cal_create', 'effectful', 'succeeded', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', '{}', 0, '2026-06-15T12:00:00Z', '2026-06-15T12:00:00Z')
	`); err != nil {
		t.Fatalf("seed effect_intent: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through 86: %v", err)
	}

	var idxName string
	if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'effect_intent_reviewer_idx'`).Scan(&idxName); err != nil {
		t.Fatalf("effect_intent_reviewer_idx missing: %v", err)
	}

	turns := turnstore.NewTurnStore(db)
	journal, err := effect.NewJournal(db, effect.Options{Turns: turns})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}

	preIntent, err := journal.Get(ctx, "intent-pre")
	if err != nil {
		t.Fatalf("Get(intent-pre): %v", err)
	}
	if preIntent.ReviewerDecisionID != "" || preIntent.ReviewerRuleID != "" {
		t.Fatalf("pre-existing intent reviewer fields = (%q, %q), want empty", preIntent.ReviewerDecisionID, preIntent.ReviewerRuleID)
	}

	prepared, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:          "sess-1",
		TurnID:             "turn-2",
		ToolCallID:         "call-2",
		IdempotencyKey:     "idem-rev-" + time.Now().UTC().Format("150405"),
		Provider:           "tool",
		Operation:          "cal_create",
		Classification:     effect.ClassificationEffectful,
		Request:            json.RawMessage(`{"title":"standup"}`),
		AllocateSequence:   true,
		EventAuthor:        "default",
		ReviewerDecisionID: "dec-123",
		ReviewerRuleID:     "rule-456",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prepared.ReviewerDecisionID != "dec-123" || prepared.ReviewerRuleID != "rule-456" {
		t.Fatalf("Prepare reviewer fields = (%q, %q), want (dec-123, rule-456)", prepared.ReviewerDecisionID, prepared.ReviewerRuleID)
	}
	loaded, err := journal.Get(ctx, prepared.ID)
	if err != nil {
		t.Fatalf("Get(prepared): %v", err)
	}
	if loaded.ReviewerDecisionID != "dec-123" || loaded.ReviewerRuleID != "rule-456" {
		t.Fatalf("Get reviewer fields = (%q, %q), want (dec-123, rule-456)", loaded.ReviewerDecisionID, loaded.ReviewerRuleID)
	}
}
