package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestDurableCardAssessmentMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db, err := dbsqlite.Open(ctx, filepath.Join(t.TempDir(), "durable-v87.db"), dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := dbsqlite.History(turnstore.Schema(), durablesqlite.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre91 []dbsqlite.Migration
	for _, m := range history {
		if m.Version < 91 {
			pre91 = append(pre91, m)
		}
	}
	if err := dbsqlite.Migrate(ctx, db, pre91); err != nil {
		t.Fatalf("Migrate pre-91: %v", err)
	}

	digest := strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO durable_approval_card (
			token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
			tool_name, tool_version, arguments_digest, preview_digest,
			requester_principal, requester_class, persona_id,
			channel, card_text, state, created_at, expires_at
		) VALUES (
			'tok-pre', 'app-pre', 'pairing', 'read', 0, NULL, 'sig-pre', 'sess-1', 'turn-1',
			'tool_x', 'v1', ?, '', 'owner-1', 'owner', 'default',
			'app', 'approve?', 'pending', '2026-06-15T12:00:00Z', '2026-06-15T12:30:00Z'
		)`, digest); err != nil {
		t.Fatalf("seed durable_approval_card: %v", err)
	}

	if err := dbsqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through 87: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	pre, found, err := store.GetCardByToken(ctx, "tok-pre")
	if err != nil || !found {
		t.Fatalf("GetCardByToken(tok-pre) = (%v, %v, %v), want found", pre, found, err)
	}
	if pre.ReviewerAssessmentJSON != "" {
		t.Fatalf("pre-existing card ReviewerAssessmentJSON = %q, want empty", pre.ReviewerAssessmentJSON)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO durable_approval_card (
			token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
			tool_name, tool_version, arguments_digest, preview_digest,
			requester_principal, requester_class, persona_id,
			channel, card_text, state, reviewer_assessment_json, created_at, expires_at
		) VALUES (
			'tok-bad', 'app-bad', 'pairing', 'read', 0, NULL, 'sig-bad', 'sess-1', 'turn-1',
			'tool_x', 'v1', ?, '', 'owner-1', 'owner', 'default',
			'app', 'approve?', 'pending', '{not-json', '2026-06-15T12:00:00Z', '2026-06-15T12:30:00Z'
		)`, digest); err == nil {
		t.Fatalf("expected CHECK constraint failure for invalid reviewer_assessment_json")
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	assessment := `{"signal":"caution","summary":"new recipient, not seen before","matched_rule_ids":["rule-1"]}`
	if err := store.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:                "tok-new",
		ApprovalID:             "app-new",
		Kind:                   durable.ApprovalKindPairing,
		RiskClass:              durable.ApprovalRiskChange,
		SignalName:             "sig-new",
		SessionID:              "sess-1",
		TurnID:                 "turn-2",
		ToolName:               "email_send",
		ToolVersion:            "v1",
		ArgumentsDigest:        digest,
		Requester:              "owner-1",
		RequesterClass:         "owner",
		PersonaID:              "default",
		Channel:                durable.ApprovalChannelApp,
		CardText:               "send email?",
		State:                  durable.ApprovalCardStateOpening,
		ReviewerAssessmentJSON: assessment,
		CreatedAt:              now,
		ExpiresAt:              now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}
	loaded, found, err := store.GetCardByToken(ctx, "tok-new")
	if err != nil || !found {
		t.Fatalf("GetCardByToken(tok-new) = (%v, %v, %v), want found", loaded, found, err)
	}
	if loaded.ReviewerAssessmentJSON != assessment {
		t.Fatalf("ReviewerAssessmentJSON = %q, want %q", loaded.ReviewerAssessmentJSON, assessment)
	}
}
