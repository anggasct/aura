package memory

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type mutableLiveWindow struct {
	compactedUpTo atomic.Uint64
}

func (m *mutableLiveWindow) CompactedUpTo(_ context.Context, _ string) (endSequence uint64, compacted bool, err error) {
	v := m.compactedUpTo.Load()
	return v, v > 0, nil
}

func sessionTurnRequest(sessionID, turnID, text string) *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID:      turnID,
		SessionID:   sessionID,
		PrincipalID: principal.OwnerID,
		AgentID:     "main",
		Parts:       []runtimeingress.InputPart{{Text: text}},
	}
}

func TestProviderDeduplicatesAcrossTurnsAndResetsAfterCompaction(t *testing.T) {
	service, store := newSQLiteMemoryService(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)

	seedMemorySession(t, store.db, "sess-prev", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-other", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-active", principal.OwnerID)

	doc1 := testMemoryDocument("mem-prev-1", "sess-prev", KindEventText)
	doc1.OwnerID = principal.OwnerID
	doc1.Content = "deployment runbook uses blue green canary rollout"
	doc1.CreatedAt = now.Add(-2 * time.Hour)
	if _, err := store.UpsertDocument(ctx, doc1); err != nil {
		t.Fatalf("UpsertDocument(doc1): %v", err)
	}

	docDupContent := testMemoryDocument("mem-other-1", "sess-other", KindEventText)
	docDupContent.OwnerID = principal.OwnerID
	docDupContent.Content = "Deployment   Runbook uses blue green canary rollout"
	docDupContent.CreatedAt = now.Add(-time.Hour)
	if _, err := store.UpsertDocument(ctx, docDupContent); err != nil {
		t.Fatalf("UpsertDocument(docDupContent): %v", err)
	}

	liveWindow := &mutableLiveWindow{}
	provider, err := NewProvider(service, &ProviderConfig{
		Scopes:     testScopes,
		LiveWindow: liveWindow,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}

	first, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-1", "deployment runbook"))
	if err != nil {
		t.Fatalf("RecallTurn(turn-1): %v", err)
	}
	if first == nil || len(first.Documents) != 1 {
		t.Fatalf("turn-1 evidence = %+v, want 1 document", first)
	}

	retry, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-1", "deployment runbook"))
	if err != nil {
		t.Fatalf("RecallTurn(turn-1 retry): %v", err)
	}
	if retry == nil || len(retry.Documents) != 1 {
		t.Fatalf("turn-1 retry evidence = %+v, want 1 document preserved for same turn", retry)
	}

	second, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-2", "deployment runbook"))
	if err != nil {
		t.Fatalf("RecallTurn(turn-2): %v", err)
	}
	if second != nil {
		t.Fatalf("turn-2 evidence = %+v, want nil (already served in turn-1)", second)
	}

	otherSession, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-fresh", "turn-1", "deployment runbook"))
	if err != nil {
		t.Fatalf("RecallTurn(sess-fresh): %v", err)
	}
	if otherSession == nil || len(otherSession.Documents) != 1 {
		t.Fatalf("sess-fresh evidence = %+v, want 1 document in separate session", otherSession)
	}

	liveWindow.compactedUpTo.Store(10)
	afterCompaction, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-3", "deployment runbook"))
	if err != nil {
		t.Fatalf("RecallTurn(turn-3 after compaction): %v", err)
	}
	if afterCompaction == nil || len(afterCompaction.Documents) != 1 {
		t.Fatalf("turn-3 after compaction evidence = %+v, want 1 document after compaction boundary reset", afterCompaction)
	}
}

func TestMemoryFallbackORRequiresMultiTermCoverageForLongQueries(t *testing.T) {
	_, store := newSQLiteMemoryService(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)

	seedScoredDoc(t, store, "mem-weak-single", "weekend groceries laundry checklist only mentions deployment once", 1, now)
	seedScoredDoc(t, store, "mem-strong-two", "deployment canary pipeline rollback notes", 2, now)

	hits, err := store.Search(ctx, &StoredQuery{
		OwnerID:   "owner-1",
		AgentIDs:  mainPersona,
		SessionID: "sess-1",
		Terms:     "deployment canary kubernetes",
		Mode:      MatchFallbackOR,
		Now:       now,
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("store.Search: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "mem-strong-two" {
		t.Fatalf("hits = %+v, want only mem-strong-two (2-of-3 terms matched, dropping 1-of-3 weak hit)", hits)
	}
}
