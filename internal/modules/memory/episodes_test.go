package memory

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestEpisodeReaderOwnerOnlyAndOrdering(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	sessions := turnstore.NewSessionService(db)
	store, err := NewSQLiteStore(db, sessions)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	if err := sessions.Create(ctx, &turn.Session{ID: "sess-owner", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base, Metadata: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("create owner session: %v", err)
	}
	if err := sessions.Create(ctx, &turn.Session{ID: "sess-other", OwnerID: "discord:999", AgentID: "main", CreatedAt: base, UpdatedAt: base, Metadata: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("create other session: %v", err)
	}

	expPast := base.Add(-time.Minute)
	expFuture := base.Add(24 * time.Hour)
	docs := []*StoredDocument{
		{ID: "ep-b", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-owner", Kind: KindEventText, FromSequence: 1, ToSequence: 1, Content: "second at whole sec", TrustLabel: string(approval.TrustOwnerInput), Tainted: ptrBool(false), CreatedAt: base, ExpiresAt: &expFuture},
		{ID: "ep-a", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-owner", Kind: KindEventText, FromSequence: 2, ToSequence: 2, Content: "first at whole sec", TrustLabel: string(approval.TrustOwnerInput), Tainted: ptrBool(false), CreatedAt: base, ExpiresAt: &expFuture},
		{ID: "ep-clean-summary", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-owner", Kind: KindSummary, FromSequence: 1, ToSequence: 2, Content: "clean summary", TrustLabel: string(approval.TrustDerivedUntrusted), Tainted: ptrBool(false), CreatedAt: base.Add(250 * time.Millisecond), ExpiresAt: &expFuture},
		{ID: "ep-unlabelled", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-owner", Kind: KindEventText, FromSequence: 3, ToSequence: 3, Content: "legacy null taint row", TrustLabel: string(approval.TrustOwnerInput), Tainted: nil, CreatedAt: base.Add(400 * time.Millisecond), ExpiresAt: &expFuture},
		{ID: "ep-frac", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-owner", Kind: KindSummary, FromSequence: 5, ToSequence: 6, Content: "summary frac sec", TrustLabel: string(approval.TrustDerivedUntrusted), Tainted: ptrBool(true), CreatedAt: base.Add(500 * time.Millisecond), ExpiresAt: &expFuture},
		{ID: "ep-expired", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-owner", Kind: KindEventText, FromSequence: 4, ToSequence: 4, Content: "expired", TrustLabel: string(approval.TrustOwnerInput), Tainted: ptrBool(false), CreatedAt: base.Add(time.Second), ExpiresAt: &expPast},
		{ID: "ep-guest", OwnerID: "discord:999", AgentID: "main", SessionID: "sess-other", Kind: KindEventText, FromSequence: 1, ToSequence: 1, Content: "guest private", TrustLabel: string(approval.TrustOwnerInput), Tainted: ptrBool(false), CreatedAt: base, ExpiresAt: &expFuture},
	}
	for _, d := range docs {
		if _, err := store.UpsertDocument(ctx, d); err != nil {
			t.Fatalf("UpsertDocument(%s): %v", d.ID, err)
		}
	}

	nonOwnerScopes, err := store.ListEpisodeScopes(ctx, "discord:999")
	if err != nil || len(nonOwnerScopes) != 0 {
		t.Fatalf("non-owner scopes = %v (%v), want empty", nonOwnerScopes, err)
	}
	ownerScopes, err := store.ListEpisodeScopes(ctx, principal.OwnerID)
	if err != nil || len(ownerScopes) != 1 || ownerScopes[0] != "main" {
		t.Fatalf("owner scopes = %v (%v), want [main]", ownerScopes, err)
	}

	firstPage, err := store.ListEpisodesSince(ctx, principal.OwnerID, "main", time.Time{}, "", 2, base)
	if err != nil || len(firstPage) != 2 || firstPage[0].ID != "ep-a" || firstPage[1].ID != "ep-b" {
		t.Fatalf("first page = %+v (%v), want [ep-a, ep-b]", firstPage, err)
	}
	if firstPage[0].Tainted || firstPage[1].Tainted {
		t.Fatalf("explicitly clean owner_input episodes must have Tainted=false: %+v", firstPage)
	}
	secondPage, err := store.ListEpisodesSince(ctx, principal.OwnerID, "main", firstPage[1].CreatedAt, firstPage[1].ID, 10, base)
	if err != nil || len(secondPage) != 3 {
		t.Fatalf("second page = %+v (%v), want 3 episodes", secondPage, err)
	}
	if secondPage[0].ID != "ep-clean-summary" || secondPage[0].Tainted {
		t.Fatalf("clean derived_untrusted summary should have Tainted=false, got %+v", secondPage[0])
	}
	if secondPage[1].ID != "ep-unlabelled" || !secondPage[1].Tainted {
		t.Fatalf("legacy tainted IS NULL row must fail closed with Tainted=true, got %+v", secondPage[1])
	}
	if secondPage[2].ID != "ep-frac" || !secondPage[2].Tainted {
		t.Fatalf("explicitly tainted summary must have Tainted=true, got %+v", secondPage[2])
	}
}

func ptrBool(v bool) *bool { return &v }
