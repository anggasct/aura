package sqlite

import (
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestApprovalCardAskJSONPersistenceAndConstraints(t *testing.T) {
	t.Parallel()

	clock := durabletest.NewManualClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	rt, db := newApprovalTestRuntime(t, clock)
	seedApprovalTestRun(t, db, rt, "turn-ask")
	store := NewApprovalCardStore(db)

	card := sampleApprovalCard("turn-ask", "asktok00000000000000000001", "appr-ask-1", clock.Now())
	card.AskJSON = `{"title":"Run a command on this computer?","detail":"command: ls"}`
	if err := store.CreateCard(t.Context(), card); err != nil {
		t.Fatalf("CreateCard valid ask_json: %v", err)
	}
	loaded, found, err := store.GetCardByToken(t.Context(), card.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
	}
	if loaded.AskJSON != card.AskJSON {
		t.Fatalf("loaded AskJSON = %q, want %q", loaded.AskJSON, card.AskJSON)
	}

	invalidCard := sampleApprovalCard("turn-ask", "asktok00000000000000000002", "appr-ask-2", clock.Now())
	invalidCard.AskJSON = "{not-json"
	if err := store.CreateCard(t.Context(), invalidCard); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("CreateCard invalid ask_json err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	oversizedCard := sampleApprovalCard("turn-ask", "asktok00000000000000000003", "appr-ask-3", clock.Now())
	oversizedCard.AskJSON = `{"title":"` + strings.Repeat("x", durable.MaxApprovalAskJSONBytes) + `"}`
	if err := store.CreateCard(t.Context(), oversizedCard); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("CreateCard oversized ask_json err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	if _, err := db.ExecContext(t.Context(),
		`UPDATE durable_approval_card SET ask_json = '{bad' WHERE token_id = ?`, card.TokenID,
	); err == nil {
		t.Fatal("expected SQLite CHECK constraint to reject invalid ask_json")
	}

	hugeJSON := `{"title":"` + strings.Repeat("a", durable.MaxApprovalAskJSONBytes) + `"}`
	if _, err := db.ExecContext(t.Context(),
		`UPDATE durable_approval_card SET ask_json = ? WHERE token_id = ?`, hugeJSON, card.TokenID,
	); err == nil {
		t.Fatal("expected SQLite CHECK constraint to reject oversized ask_json")
	}

	ownerStanding := sampleApprovalCard("turn-ask", "asktok00000000000000000004", "appr-ask-4", clock.Now())
	ownerStanding.RequesterClass = "owner"
	ownerStanding.StandingAllowed = true
	ownerStanding.StandingTTL = 7 * 24 * time.Hour
	ownerStanding.ScopedGrantKey = ""
	ownerStanding.ScopedGrantLabel = ""
	if err := store.CreateCard(t.Context(), ownerStanding); err != nil {
		t.Fatalf("CreateCard ownerStanding: %v", err)
	}
	standing := &fakeStandingRecorder{db: db}
	resolver := NewApprovalResolver(db, rt, clock, standing, nil, nil)
	_, resolveErr := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         ownerStanding.TokenID,
		Action:          durable.ApprovalActionAllowStanding,
		ArgumentsDigest: ownerStanding.ArgumentsDigest,
		CheckDigest:     true,
	})
	if !fault.HasCode(resolveErr, ErrorCodeApprovalDenied) {
		t.Fatalf("owner standing resolve err = %v, want %s", resolveErr, ErrorCodeApprovalDenied)
	}
}
