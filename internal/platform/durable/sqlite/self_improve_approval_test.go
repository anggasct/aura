package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

func TestStep75PreservesDeliveryRowsAndAllowsSelfImproveApprovalCards(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db, err := dbsqlite.Open(ctx, filepath.Join(t.TempDir(), "durable-v75.db"), dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := dbsqlite.History(durablesqlite.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre75 []dbsqlite.Migration
	for _, m := range history {
		if m.Version < 75 {
			pre75 = append(pre75, m)
		}
	}
	if err := dbsqlite.Migrate(ctx, db, pre75); err != nil {
		t.Fatalf("Migrate pre-75: %v", err)
	}

	digest := strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO durable_approval_card (
			token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name,
			session_id, turn_id, tool_name, tool_version, arguments_digest,
			requester_principal, requester_class, persona_id, channel, card_text,
			state, created_at, expires_at
		) VALUES (
			'tok-live-1', 'appr-live-1', 'pairing', 'trust_grant', 1, NULL, '',
			'sess-1', 'turn-1', 'app.pair', 'v1', ?,
			'owner', 'owner', 'main', 'app', 'Pair device',
			'pending', '2026-06-15T12:00:00Z', '2026-06-16T12:00:00Z'
		)
	`, digest); err != nil {
		t.Fatalf("seed durable_approval_card: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO durable_approval_delivery (
			id, token_id, surface, account_name, owner_actor, scope_a, scope_b, message_id, closed, created_at
		) VALUES (
			'del-live-1', 'tok-live-1', 'app', '', 'owner', 'device-1', '', 'msg-1', 0, '2026-06-15T12:00:00Z'
		)
	`); err != nil {
		t.Fatalf("seed durable_approval_delivery: %v", err)
	}

	if err := dbsqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through 75: %v", err)
	}

	var deliveryCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM durable_approval_delivery WHERE token_id = 'tok-live-1'`).Scan(&deliveryCount); err != nil || deliveryCount != 1 {
		t.Fatalf("durable_approval_delivery count after v75 = %d (%v), want 1", deliveryCount, err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	card := &durable.ApprovalCard{
		TokenID:         "tok-si-1",
		ApprovalID:      "appr-si-1",
		Kind:            durable.ApprovalKindSelfImprove,
		RiskClass:       durable.ApprovalRiskTrustGrant,
		FreshApproval:   true,
		SessionID:       "self_improve:prop-1",
		TurnID:          "prop-1",
		ToolName:        "improve.decide",
		ToolVersion:     "v1",
		ArgumentsDigest: digest,
		Requester:       "owner",
		RequesterClass:  "owner",
		PersonaID:       "main",
		Channel:         durable.ApprovalChannelApp,
		CardText:        "Approve self-improvement proposal prop-1",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(7 * 24 * time.Hour),
	}
	if !card.RequiresAppUnlock() {
		t.Fatal("self_improve card with FreshApproval=true must require app unlock")
	}
	if err := store.CreateCard(ctx, card); err != nil {
		t.Fatalf("CreateCard(self_improve): %v", err)
	}
	got, found, err := store.GetCardByToken(ctx, "tok-si-1")
	if err != nil || !found || got.EffectiveKind() != durable.ApprovalKindSelfImprove {
		t.Fatalf("GetCard = (%+v, %v, %v), want kind=self_improve", got, found, err)
	}
}
