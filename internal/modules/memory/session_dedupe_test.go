package memory

import (
	"context"
	"fmt"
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

func TestProviderEmptyTurnIDSkipsSessionDedupe(t *testing.T) {
	service, store := newSQLiteMemoryService(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)

	seedMemorySession(t, store.db, "sess-prev", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-active", principal.OwnerID)

	doc := testMemoryDocument("mem-empty-turn", "sess-prev", KindEventText)
	doc.OwnerID = principal.OwnerID
	doc.Content = "terraform state locking runbook"
	doc.CreatedAt = now.Add(-time.Hour)
	if _, err := store.UpsertDocument(ctx, doc); err != nil {
		t.Fatalf("UpsertDocument: %v", err)
	}

	provider, err := NewProvider(service, &ProviderConfig{
		Scopes: testScopes,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}

	first, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "", "terraform state"))
	if err != nil {
		t.Fatalf("first RecallTurn(empty turnID): %v", err)
	}
	if first == nil || len(first.Documents) != 1 {
		t.Fatalf("first evidence = %+v, want 1 document", first)
	}

	second, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "", "terraform state"))
	if err != nil {
		t.Fatalf("second RecallTurn(empty turnID): %v", err)
	}
	if second == nil || len(second.Documents) != 1 {
		t.Fatalf("second evidence = %+v, want 1 document when turnID is empty", second)
	}
}

func TestSessionRecallTrackerBoundsPerSessionEntries(t *testing.T) {
	tracker := newSessionRecallTracker()
	now := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	total := maxTrackedDocsPerSession + 64

	for i := range total {
		turnID := fmt.Sprintf("turn-%d", i+1)
		doc := RecallDocument{
			ID:      fmt.Sprintf("doc-%d", i),
			Content: fmt.Sprintf("unique recall document payload %d", i),
		}
		tracker.record("sess-long", turnID, 0, now.Add(time.Duration(i)*time.Second), &RecallContext{
			Documents: []RecallDocument{doc},
		})
	}

	tracker.mu.Lock()
	state := tracker.sessions["sess-long"]
	orderLen := len(state.order)
	docIDLen := len(state.docIDs)
	hashLen := len(state.hashes)
	tracker.mu.Unlock()

	if orderLen > maxTrackedDocsPerSession || docIDLen > maxTrackedDocsPerSession || hashLen > maxTrackedDocsPerSession {
		t.Fatalf("bounded state exceeded cap %d: order=%d docIDs=%d hashes=%d", maxTrackedDocsPerSession, orderLen, docIDLen, hashLen)
	}

	oldest := &RecallContext{
		Documents: []RecallDocument{{ID: "doc-0", Content: "unique recall document payload 0"}},
	}
	tracker.filter("sess-long", "turn-next", 0, now.Add(time.Hour), oldest)
	if len(oldest.Documents) != 1 {
		t.Fatalf("evicted oldest doc was still suppressed: %+v", oldest.Documents)
	}

	newestIdx := total - 1
	newest := &RecallContext{
		Documents: []RecallDocument{{
			ID:      fmt.Sprintf("doc-%d", newestIdx),
			Content: fmt.Sprintf("unique recall document payload %d", newestIdx),
		}},
	}
	tracker.filter("sess-long", "turn-next", 0, now.Add(time.Hour), newest)
	if len(newest.Documents) != 0 {
		t.Fatalf("most recent doc was not suppressed: %+v", newest.Documents)
	}
}

type countingRecallSummarizer struct {
	calls atomic.Int32
}

func (c *countingRecallSummarizer) Summarize(_ context.Context, prompt *SummaryPrompt) (string, error) {
	c.calls.Add(1)
	if prompt == nil || len(prompt.Documents) == 0 {
		return "", nil
	}
	return "summary:" + prompt.Documents[0].ID, nil
}

func TestProviderPreSummaryCrossTurnDedupe(t *testing.T) {
	_, store := newSQLiteMemoryService(t)
	service, err := NewService(store, nil, &ServiceOptions{MaxDocuments: 1, TokenBudget: 500})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := t.Context()
	now := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)

	seedMemorySession(t, store.db, "sess-prev-a", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-prev-b", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-active", principal.OwnerID)

	docA := testMemoryDocument("mem-a", "sess-prev-a", KindEventText)
	docA.OwnerID = principal.OwnerID
	docA.Content = "billing pipeline runs nightly reconciliation against invoice ledger"
	docA.CreatedAt = now.Add(-2 * time.Hour)
	if _, err := store.UpsertDocument(ctx, docA); err != nil {
		t.Fatalf("UpsertDocument(docA): %v", err)
	}

	docB := testMemoryDocument("mem-b", "sess-prev-b", KindEventText)
	docB.OwnerID = principal.OwnerID
	docB.Content = "billing pipeline exports weekly settlement journal for finance review"
	docB.CreatedAt = now.Add(-time.Hour)
	if _, err := store.UpsertDocument(ctx, docB); err != nil {
		t.Fatalf("UpsertDocument(docB): %v", err)
	}

	summarizer := &countingRecallSummarizer{}
	provider, err := NewProvider(service, &ProviderConfig{
		Scopes:     testScopes,
		Model:      &SummaryModel{Protocol: "openai", Name: "gpt-4o-mini", ContextTokens: 8192, StructuredOutput: true},
		Summarizer: summarizer,
		LiveWindow: &mutableLiveWindow{},
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}

	first, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-1", "billing pipeline"))
	if err != nil {
		t.Fatalf("turn-1: %v", err)
	}
	if first == nil || len(first.Documents) != 1 {
		t.Fatalf("turn-1 = %+v, want 1 doc", first)
	}
	firstID := first.Documents[0].ID
	if got := summarizer.calls.Load(); got != 1 {
		t.Fatalf("summarizer calls after turn-1 = %d, want 1", got)
	}

	second, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-2", "billing pipeline"))
	if err != nil {
		t.Fatalf("turn-2: %v", err)
	}
	if second == nil || len(second.Documents) != 1 {
		t.Fatalf("turn-2 = %+v, want 1 unseen doc filling budget", second)
	}
	if second.Documents[0].ID == firstID {
		t.Fatalf("turn-2 returned already-served doc %q", firstID)
	}
	if got := summarizer.calls.Load(); got != 2 {
		t.Fatalf("summarizer calls after turn-2 = %d, want 2", got)
	}

	retry, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-2", "billing pipeline"))
	if err != nil {
		t.Fatalf("turn-2 retry: %v", err)
	}
	if retry == nil || len(retry.Documents) != 1 || retry.Documents[0].ID != second.Documents[0].ID {
		t.Fatalf("turn-2 retry = %+v, want same doc %q", retry, second.Documents[0].ID)
	}
	callsBeforeTurn3 := summarizer.calls.Load()

	third, err := provider.RecallTurn(ctx, sessionTurnRequest("sess-active", "turn-3", "billing pipeline"))
	if err != nil {
		t.Fatalf("turn-3: %v", err)
	}
	if third != nil {
		t.Fatalf("turn-3 = %+v, want nil when all docs already served", third)
	}
	if got := summarizer.calls.Load(); got != callsBeforeTurn3 {
		t.Fatalf("turn-3 invoked summarizer (%d -> %d), want 0 extra calls", callsBeforeTurn3, got)
	}
}
