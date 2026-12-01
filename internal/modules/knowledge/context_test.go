package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const contextTestText = "REFUND-WINDOW-IS-THIRTY-DAYS"

type contextTestIndex struct {
	mu      sync.Mutex
	hits    []Hit
	err     error
	wait    bool
	calls   int
	scopes  [][]string
	queries [][]string
}

func (i *contextTestIndex) ScopeChunks(context.Context, []string) (int, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.err != nil {
		return 0, i.err
	}
	return max(len(i.hits), 1), nil
}

func (i *contextTestIndex) TermFrequency(context.Context, []string, string, int) (int, error) {
	return 1, nil
}

func (i *contextTestIndex) Search(ctx context.Context, scope, terms []string, _ int) ([]Hit, error) {
	i.mu.Lock()
	i.calls++
	i.scopes = append(i.scopes, slices.Clone(scope))
	i.queries = append(i.queries, slices.Clone(terms))
	hits, err, wait := slices.Clone(i.hits), i.err, i.wait
	i.mu.Unlock()
	if wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return hits, err
}

func (i *contextTestIndex) ReadNeighbors(ctx context.Context, scope []string, _ string, _, _ int) ([]Hit, error) {
	i.mu.Lock()
	i.calls++
	i.scopes = append(i.scopes, slices.Clone(scope))
	hits, err, wait := slices.Clone(i.hits), i.err, i.wait
	i.mu.Unlock()
	if wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return hits, err
}

type contextJournalInvocation struct {
	mu      sync.Mutex
	journal map[string][]byte
}

func (j *contextJournalInvocation) Run() durable.RunRef { return durable.RunRef{} }
func (j *contextJournalInvocation) Payload() []byte     { return nil }
func (j *contextJournalInvocation) Signal(context.Context, string) ([]byte, bool) {
	return nil, false
}
func (j *contextJournalInvocation) Sleep(time.Duration) error            { return nil }
func (j *contextJournalInvocation) Timer(time.Duration) <-chan time.Time { return nil }
func (j *contextJournalInvocation) Wait(context.Context, string, time.Duration) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}
func (j *contextJournalInvocation) WaitUntil(context.Context, string, time.Time) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}

func (j *contextJournalInvocation) RunAction(ctx context.Context, key string, fn func(ctx context.Context) ([]byte, error)) ([]byte, error) {
	j.mu.Lock()
	if out, ok := j.journal[key]; ok {
		j.mu.Unlock()
		return out, nil
	}
	j.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.journal == nil {
		j.journal = map[string][]byte{}
	}
	j.journal[key] = out
	return out, nil
}

func newTestContextProvider(t *testing.T, index Index, opts ...RetrieverOption) *ContextProvider {
	t.Helper()
	retriever, err := NewRetriever(index, &fakeSecrets{}, opts...)
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	provider, err := NewContextProvider(retriever, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewContextProvider: %v", err)
	}
	return provider
}

func contextTurnRequest(collections ...string) *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    "user-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "What is the refund window?"}},
		Knowledge:      collections,
	}
}

func sampleContextHits() []Hit {
	return []Hit{
		{ChunkID: "kbc_1", Collection: "support", Label: "faq.md", Heading: "Refunds", Ordinal: 2, Content: contextTestText},
		{ChunkID: "kbc_2", Collection: "support", Label: "faq.md", Heading: "Refunds", Ordinal: 3, Content: "Contact support for refund window exceptions."},
	}
}

func decodeContextRetrieved(t *testing.T, event *turn.Event) knowledgeRetrievedPayload {
	t.Helper()
	var payload knowledgeRetrievedPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatalf("decode %s: %v", event.Payload, err)
	}
	return payload
}

func TestContextProviderRejectsNilInputs(t *testing.T) {
	if _, err := NewContextProvider(nil, nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("NewContextProvider(nil) = %v, want %q", err, ErrorCodeInvalidArgument)
	}
	provider := newTestContextProvider(t, &contextTestIndex{})
	if provider.Required(contextTurnRequest("support")) {
		t.Fatal("Required() = true, want false")
	}
	if _, err := provider.TurnContext(t.Context(), nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("TurnContext(nil) = %v, want %q", err, ErrorCodeInvalidArgument)
	}
}

func TestKnowledgeContextIsAnEphemeralUntrustedPartAndNeverPersists(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	provider := newTestContextProvider(t, index)
	blocks, err := provider.TurnContext(t.Context(), contextTurnRequest("support"))
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1", len(blocks))
	}
	block := blocks[0]
	if block.Order != turn.ContextOrderKnowledge {
		t.Errorf("Order = %d, want %d", block.Order, turn.ContextOrderKnowledge)
	}
	if !strings.HasPrefix(block.Content, ContextStart) || !strings.HasSuffix(block.Content, ContextEnd) || !strings.Contains(block.Content, contextTestText) {
		t.Fatalf("unexpected content block:\n%s", block.Content)
	}
	if block.Caveat != Caveat {
		t.Errorf("Caveat = %q, want %q", block.Caveat, Caveat)
	}
	for i := range block.Events {
		if strings.Contains(string(block.Events[i].Payload), contextTestText) {
			t.Fatalf("knowledge text persisted in event %s: %s", block.Events[i].Kind, block.Events[i].Payload)
		}
	}
	if index.calls != 1 || !slices.Equal(index.scopes[0], []string{"support"}) {
		t.Errorf("index calls = %d scopes = %v", index.calls, index.scopes)
	}
}

func TestKnowledgeRetrievedEventCarriesMetadataOnly(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	provider := newTestContextProvider(t, index)
	blocks, err := provider.TurnContext(t.Context(), contextTurnRequest("support"))
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 1 || len(blocks[0].Events) != 1 {
		t.Fatalf("blocks = %+v", blocks)
	}
	ev := blocks[0].Events[0]
	if ev.Kind != EventKindRetrieved || ev.Author != turn.AuthorSystem {
		t.Fatalf("event = %+v", ev)
	}
	payload := decodeContextRetrieved(t, &ev)
	if payload.Outcome != knowledgeOutcomeOK || !slices.Equal(payload.ChunkIDs, []string{"kbc_1", "kbc_2"}) || payload.Counts.Retrieved != 2 || payload.Counts.Rendered != 2 || payload.DurationMS < 0 || payload.Mode != ModeLexical {
		t.Errorf("payload = %+v", payload)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &raw); err != nil || len(raw) != 5 {
		t.Errorf("payload keys = %v, want chunk_ids, counts, duration_ms, mode and outcome only", raw)
	}
	for _, text := range []string{contextTestText, "passage", "Refunds"} {
		if strings.Contains(string(ev.Payload), text) {
			t.Errorf("event payload carries text %q: %s", text, ev.Payload)
		}
	}
}

func TestKnowledgeContextIsSkippedWithoutAStampedList(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	provider := newTestContextProvider(t, index)
	blocks, err := provider.TurnContext(t.Context(), contextTurnRequest())
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if index.calls != 0 || len(blocks) != 0 {
		t.Fatalf("calls = %d blocks = %d, want none for a turn without a list", index.calls, len(blocks))
	}
}

func TestKnowledgeFailureLeavesTheTurnRunning(t *testing.T) {
	tests := map[string]struct {
		index       *contextTestIndex
		wantOutcome string
	}{
		"error":   {index: &contextTestIndex{err: errors.New("store busy")}, wantOutcome: knowledgeOutcomeError},
		"empty":   {index: &contextTestIndex{}, wantOutcome: knowledgeOutcomeEmpty},
		"timeout": {index: &contextTestIndex{wait: true}, wantOutcome: knowledgeOutcomeTimeout},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			provider := newTestContextProvider(t, test.index)
			blocks, err := provider.TurnContext(t.Context(), contextTurnRequest("support"))
			if err != nil {
				t.Fatalf("TurnContext returned error: %v", err)
			}
			if len(blocks) != 1 || blocks[0].Content != "" {
				t.Fatalf("blocks = %+v, want caveat-only block without content", blocks)
			}
			if blocks[0].Caveat != Caveat {
				t.Error("the caveat must stay on a turn that can still call kb_search")
			}
			if len(blocks[0].Events) != 1 {
				t.Fatalf("retrieved events = %d, want 1", len(blocks[0].Events))
			}
			payload := decodeContextRetrieved(t, &blocks[0].Events[0])
			if payload.Outcome != test.wantOutcome || len(payload.ChunkIDs) != 0 || payload.Counts.Rendered != 0 {
				t.Errorf("payload = %+v, want outcome %s with no chunks", payload, test.wantOutcome)
			}
		})
	}
}

func TestKnowledgeContextIsIndependentOfRecall(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	provider := newTestContextProvider(t, index)
	req := contextTurnRequest("support")
	req.UntrustedContext = &turn.UntrustedRecall{Query: "refund", Summary: "prior note"}
	blocks, err := provider.TurnContext(t.Context(), req)
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if index.calls != 1 || len(blocks) != 1 || blocks[0].Content == "" || len(blocks[0].Events) != 1 {
		t.Fatalf("calls = %d blocks = %+v: knowledge must not depend on the recall branch", index.calls, blocks)
	}
}

func TestDurableKnowledgeContextReplaysTheJournaledBlock(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	provider := newTestContextProvider(t, index)
	inv := &contextJournalInvocation{}
	req := contextTurnRequest("support")
	firstBlocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
	if err != nil {
		t.Fatalf("first TurnContext: %v", err)
	}
	index.mu.Lock()
	index.hits = []Hit{{ChunkID: "kbc_9", Collection: "support", Label: "faq.md", Heading: "Changed", Ordinal: 1, Content: "CHANGED-AFTER-RESTART"}}
	index.mu.Unlock()
	replayedBlocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
	if err != nil {
		t.Fatalf("replayed TurnContext: %v", err)
	}
	if len(firstBlocks) != 1 || len(replayedBlocks) != 1 {
		t.Fatalf("first = %d replayed = %d", len(firstBlocks), len(replayedBlocks))
	}
	if firstBlocks[0].Content == "" || replayedBlocks[0].Content != firstBlocks[0].Content {
		t.Errorf("replayed content = %q, want %q", replayedBlocks[0].Content, firstBlocks[0].Content)
	}
	firstEv := decodeContextRetrieved(t, &firstBlocks[0].Events[0])
	replayedEv := decodeContextRetrieved(t, &replayedBlocks[0].Events[0])
	if !slices.Equal(replayedEv.ChunkIDs, firstEv.ChunkIDs) || replayedEv.Counts != firstEv.Counts || replayedEv.DurationMS != firstEv.DurationMS || replayedEv.Outcome != firstEv.Outcome {
		t.Errorf("replayed = %+v, want %+v", replayedEv, firstEv)
	}
	if index.calls != 1 {
		t.Errorf("index calls = %d, want the replay served from the journal", index.calls)
	}
}

func TestDurableKnowledgeFailureIsJournaledAsAnEmptyBlock(t *testing.T) {
	index := &contextTestIndex{err: errors.New("store busy")}
	provider := newTestContextProvider(t, index)
	inv := &contextJournalInvocation{}
	req := contextTurnRequest("support")
	firstBlocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
	if err != nil {
		t.Fatalf("first TurnContext: %v", err)
	}
	index.mu.Lock()
	index.err, index.hits = nil, sampleContextHits()
	index.mu.Unlock()
	replayedBlocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
	if err != nil {
		t.Fatalf("replayed TurnContext: %v", err)
	}
	firstEv := decodeContextRetrieved(t, &firstBlocks[0].Events[0])
	replayedEv := decodeContextRetrieved(t, &replayedBlocks[0].Events[0])
	if firstBlocks[0].Content != "" || firstEv.Outcome != knowledgeOutcomeError || replayedBlocks[0].Content != "" || replayedEv.Outcome != knowledgeOutcomeError {
		t.Fatalf("first = %+v replayed = %+v, want failure journaled and never re-queried", firstEv, replayedEv)
	}
	if index.calls != 0 {
		t.Errorf("index search calls = %d, want 0 (failed in ScopeChunks)", index.calls)
	}
	if _, journaled := inv.journal[knowledgeAction]; !journaled {
		t.Error("the failure was not journaled")
	}
}

func TestDurableKnowledgeSkipsTheActionForDescriptorsWithoutAList(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	provider := newTestContextProvider(t, index)
	inv := &contextJournalInvocation{}
	blocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), contextTurnRequest())
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 0 || len(inv.journal) != 0 || index.calls != 0 {
		t.Fatalf("blocks = %d journal = %v calls = %d, want the action skipped so in-flight turns replay unchanged", len(blocks), inv.journal, index.calls)
	}
}

func TestKnowledgeJournalRejectsUnknownFieldsAndFailsClosed(t *testing.T) {
	fallback := knowledgeJournal{ChunkIDs: []string{}, Outcome: knowledgeOutcomeError}
	for name, raw := range map[string]string{
		"unknown field": `{"block":"x","outcome":"ok","extra":1}`,
		"not json":      `block`,
		"trailing":      `{"outcome":"ok"} {"outcome":"ok"}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := decodeKnowledgeJournal([]byte(raw), &fallback)
			if got.Block != "" || got.Outcome != knowledgeOutcomeError {
				if name != "trailing" {
					t.Errorf("decoded = %+v, want the fail-closed fallback", got)
				}
			}
		})
	}
	good := decodeKnowledgeJournal([]byte(`{"block":"b","outcome":"ok"}`), &fallback)
	if good.Block != "b" || good.ChunkIDs == nil {
		t.Errorf("good = %+v", good)
	}
}

func TestKnowledgeModeIsReportedInTheEventAndSurvivesAReplay(t *testing.T) {
	embedder := &countingEmbedder{vector: []float32{1, 0, 0, 0}}
	view := &fakeView{size: 1, hits: []Hit{{ChunkID: "kbc_sem", Collection: "support", Label: "faq.md", Heading: "Refunds", Ordinal: 1, Content: contextTestText}}}
	settings := &EmbeddingSettings{Fingerprint: "fp", Destination: "api.example.com", Model: "m", Dimensions: 4, BatchSize: 96, MaxMemory: 1 << 20}

	cases := map[string]struct {
		opts     []RetrieverOption
		wantMode string
	}{
		ModeLexical: {wantMode: ModeLexical},
		ModeHybrid: {
			opts: []RetrieverOption{WithVectors(&VectorConfig{
				Index:    &fakeVectorIndex{view: view},
				Embedder: embedder,
				Settings: settings,
			})},
			wantMode: ModeHybrid,
		},
		ModeLexicalFallback: {
			opts: []RetrieverOption{WithVectors(&VectorConfig{
				Index:    &fakeVectorIndex{view: view},
				Embedder: &countingEmbedder{err: errors.New("provider down")},
				Settings: settings,
			})},
			wantMode: ModeLexicalFallback,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			index := &contextTestIndex{hits: sampleContextHits()}
			provider := newTestContextProvider(t, index, tc.opts...)
			inv := &contextJournalInvocation{}
			req := contextTurnRequest("support")
			firstBlocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
			if err != nil {
				t.Fatalf("first TurnContext: %v", err)
			}
			firstEv := decodeContextRetrieved(t, &firstBlocks[0].Events[0])
			if firstEv.Mode != tc.wantMode || firstEv.Outcome != knowledgeOutcomeOK {
				t.Errorf("event mode %q outcome %q, want %q and ok", firstEv.Mode, firstEv.Outcome, tc.wantMode)
			}
			index.mu.Lock()
			index.err = errors.New("changed")
			index.mu.Unlock()
			replayedBlocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
			if err != nil {
				t.Fatalf("replayed TurnContext: %v", err)
			}
			replayedEv := decodeContextRetrieved(t, &replayedBlocks[0].Events[0])
			if replayedEv.Mode != tc.wantMode {
				t.Errorf("replayed mode %q, want %q", replayedEv.Mode, tc.wantMode)
			}
		})
	}
}

func TestKnowledgeModeIsOmittedWhenRetrievalFailed(t *testing.T) {
	index := &contextTestIndex{err: errors.New("store busy")}
	provider := newTestContextProvider(t, index)
	blocks, err := provider.TurnContext(t.Context(), contextTurnRequest("support"))
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 1 || len(blocks[0].Events) != 1 {
		t.Fatalf("blocks = %+v", blocks)
	}
	if got := decodeContextRetrieved(t, &blocks[0].Events[0]); got.Mode != "" || got.Outcome != knowledgeOutcomeError {
		t.Errorf("payload = %+v, want no mode on a failed retrieval", got)
	}
}

func TestKnowledgeJournalWrittenBeforeModeExistedStillDecodes(t *testing.T) {
	fallback := knowledgeJournal{ChunkIDs: []string{}, Outcome: knowledgeOutcomeError}
	got := decodeKnowledgeJournal([]byte(`{"block":"b","chunk_ids":["c"],"counts":{"retrieved":1,"rendered":1},"duration_ms":3,"outcome":"ok"}`), &fallback)
	if got.Block != "b" || got.Outcome != knowledgeOutcomeOK || got.Mode != "" {
		t.Errorf("decoded = %+v", got)
	}
}

func TestContextProviderOmittedUntrustedChunkDoesNotTaintTurn(t *testing.T) {
	index := &contextTestIndex{
		hits: []Hit{
			{
				ChunkID:    "trusted-1",
				SourceID:   "src-t1",
				Collection: "owner-notes",
				Label:      "notes-a.md",
				Heading:    "Policy Alpha",
				Ordinal:    0,
				Content:    "alpha policy " + strings.Repeat("日", 580),
				Trusted:    true,
			},
			{
				ChunkID:    "trusted-2",
				SourceID:   "src-t2",
				Collection: "owner-notes",
				Label:      "notes-b.md",
				Heading:    "Policy Beta",
				Ordinal:    0,
				Content:    "beta runbook " + strings.Repeat("本", 580),
				Trusted:    true,
			},
			{
				ChunkID:    "untrusted-omitted",
				SourceID:   "src-u1",
				Collection: "external-docs",
				Label:      "ext.md",
				Heading:    "External",
				Ordinal:    0,
				Content:    "omega external " + strings.Repeat("語", 580),
				Trusted:    false,
			},
		},
	}
	provider := newTestContextProvider(t, index)
	req := contextTurnRequest("owner-notes", "external-docs")
	req.Parts = []runtimeingress.InputPart{{Text: "alpha beta omega"}}
	blocks, err := provider.TurnContext(t.Context(), req)
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1", len(blocks))
	}
	if blocks[0].Taint != nil {
		t.Fatalf("omitted untrusted chunk tainted owner turn: %+v", blocks[0].Taint)
	}
	ev := decodeContextRetrieved(t, &blocks[0].Events[0])
	if !slices.Equal(ev.ChunkIDs, []string{"trusted-1", "trusted-2"}) {
		t.Fatalf("rendered chunk_ids = %v, want [trusted-1 trusted-2]", ev.ChunkIDs)
	}
	if len(blocks[0].Content) > MaxContextRenderBytes {
		t.Fatalf("block bytes = %d, want <= %d", len(blocks[0].Content), MaxContextRenderBytes)
	}
}

func TestContextProviderOnDemandSkipsSearchAndProtectsNonOwnerCaveat(t *testing.T) {
	index := &contextTestIndex{hits: sampleContextHits()}
	retriever, err := NewRetriever(index, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	provider, err := NewContextProvider(retriever, slog.New(slog.DiscardHandler), WithContextMode(ContextModeOnDemand))
	if err != nil {
		t.Fatalf("NewContextProvider: %v", err)
	}

	inv := &contextJournalInvocation{}
	ownerReq := contextTurnRequest("zebra-notes", "alpha-docs")
	ownerReq.PrincipalClass = principal.ClassOwner
	blocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), ownerReq)
	if err != nil {
		t.Fatalf("TurnContext(owner): %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1", len(blocks))
	}
	if blocks[0].Content != "" || blocks[0].Taint != nil {
		t.Fatalf("owner on_demand block = %+v, want empty content and nil taint", blocks[0])
	}
	if index.calls != 0 || len(inv.journal) != 0 {
		t.Fatalf("index calls = %d journal = %v, want 0", index.calls, inv.journal)
	}
	ev := decodeContextRetrieved(t, &blocks[0].Events[0])
	if ev.Outcome != knowledgeOutcomeSkippedOnDemand || ev.DurationMS != 0 || ev.Counts.Retrieved != 0 || ev.Counts.Rendered != 0 || len(ev.ChunkIDs) != 0 {
		t.Fatalf("owner event = %+v, want skipped_on_demand with zero counts", ev)
	}
	if !strings.Contains(blocks[0].Caveat, "Attached collections: alpha-docs, zebra-notes.") || !strings.Contains(blocks[0].Caveat, "kb_search") {
		t.Fatalf("owner caveat = %q, want sorted attached collections and kb_search guidance", blocks[0].Caveat)
	}

	for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
		nonOwnerReq := contextTurnRequest("secret-ops", "alpha-docs")
		nonOwnerReq.PrincipalClass = class
		nonOwnerBlocks, err := provider.TurnContext(t.Context(), nonOwnerReq)
		if err != nil {
			t.Fatalf("TurnContext(%s): %v", class, err)
		}
		if len(nonOwnerBlocks) != 1 {
			t.Fatalf("%s blocks = %d, want 1", class, len(nonOwnerBlocks))
		}
		if nonOwnerBlocks[0].Caveat != Caveat {
			t.Fatalf("%s caveat = %q, want standard Caveat without collection names", class, nonOwnerBlocks[0].Caveat)
		}
		if strings.Contains(nonOwnerBlocks[0].Caveat, "secret-ops") || strings.Contains(nonOwnerBlocks[0].Caveat, "alpha-docs") {
			t.Fatalf("%s caveat leaked collection names: %q", class, nonOwnerBlocks[0].Caveat)
		}
	}

	autoOverrideReq := contextTurnRequest("support")
	autoOverrideReq.KnowledgeContextMode = ContextModeAuto
	autoBlocks, err := provider.TurnContext(t.Context(), autoOverrideReq)
	if err != nil {
		t.Fatalf("TurnContext(auto override): %v", err)
	}
	if index.calls != 1 || decodeContextRetrieved(t, &autoBlocks[0].Events[0]).Outcome != knowledgeOutcomeOK {
		t.Fatalf("auto override calls = %d event = %+v, want normal search", index.calls, decodeContextRetrieved(t, &autoBlocks[0].Events[0]))
	}
}

func TestContextProviderAutoModeNoiseGate(t *testing.T) {
	for _, noise := range []string{"ok", "halo", "thanks", "ok thanks", "kok lama", "coba lu kasih saran"} {
		t.Run("noise/"+noise, func(t *testing.T) {
			index := &contextTestIndex{hits: sampleContextHits()}
			provider := newTestContextProvider(t, index)
			inv := &contextJournalInvocation{}
			req := contextTurnRequest("support")
			req.Parts = []runtimeingress.InputPart{{Text: noise}}
			blocks, err := provider.TurnContext(durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv)), req)
			if err != nil {
				t.Fatalf("TurnContext(%q): %v", noise, err)
			}
			if len(blocks) != 1 || blocks[0].Content != "" || blocks[0].Taint != nil || blocks[0].Caveat != Caveat {
				t.Fatalf("noise block = %+v, want empty untainted block with standard caveat", blocks)
			}
			if index.calls != 0 || len(inv.journal) != 0 {
				t.Fatalf("noise query %q called index %d times (journal=%v), want 0", noise, index.calls, inv.journal)
			}
			ev := decodeContextRetrieved(t, &blocks[0].Events[0])
			if ev.Outcome != knowledgeOutcomeSkippedNoise || ev.DurationMS != 0 {
				t.Fatalf("noise event = %+v, want skipped_noise", ev)
			}
		})
	}

	t.Run("empty query preserves outcome empty", func(t *testing.T) {
		index := &contextTestIndex{hits: sampleContextHits()}
		provider := newTestContextProvider(t, index)
		req := contextTurnRequest("support")
		req.Parts = []runtimeingress.InputPart{{Text: "   "}}
		blocks, err := provider.TurnContext(t.Context(), req)
		if err != nil {
			t.Fatalf("TurnContext(empty): %v", err)
		}
		ev := decodeContextRetrieved(t, &blocks[0].Events[0])
		if ev.Outcome != knowledgeOutcomeEmpty {
			t.Fatalf("empty query outcome = %q, want %q", ev.Outcome, knowledgeOutcomeEmpty)
		}
	})

	for _, query := range []string{"refund policy", "PR #426", "AI", "v2.1"} {
		t.Run("real/"+query, func(t *testing.T) {
			index := &contextTestIndex{hits: sampleContextHits()}
			provider := newTestContextProvider(t, index)
			req := contextTurnRequest("support")
			req.Parts = []runtimeingress.InputPart{{Text: query}}
			blocks, err := provider.TurnContext(t.Context(), req)
			if err != nil {
				t.Fatalf("TurnContext(%q): %v", query, err)
			}
			if index.calls != 1 {
				t.Fatalf("real query %q index calls = %d, want 1", query, index.calls)
			}
			ev := decodeContextRetrieved(t, &blocks[0].Events[0])
			if ev.Outcome != knowledgeOutcomeOK {
				t.Fatalf("real query %q outcome = %q, want %q", query, ev.Outcome, knowledgeOutcomeOK)
			}
		})
	}
}

func TestKnowledgeContextFiltersWeakSingleTermLexicalHits(t *testing.T) {
	hits := []Hit{
		{
			ChunkID:    "kbc_weak",
			Collection: "support",
			Label:      "random.md",
			Heading:    "Notes",
			Ordinal:    0,
			Score:      -0.4,
			Content:    "This unrelated diary note only mentions deployment once.",
		},
		{
			ChunkID:    "kbc_strong",
			Collection: "support",
			Label:      "runbook.md",
			Heading:    "Deployment Rollback",
			Ordinal:    1,
			Score:      -3.2,
			Content:    "Follow the deployment rollback procedure before scaling replicas.",
		},
	}
	index := &contextTestIndex{hits: hits}
	provider := newTestContextProvider(t, index)
	req := contextTurnRequest("support")
	req.Parts = []runtimeingress.InputPart{{Text: "deployment rollback kubernetes"}}
	blocks, err := provider.TurnContext(t.Context(), req)
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1", len(blocks))
	}
	ev := decodeContextRetrieved(t, &blocks[0].Events[0])
	if ev.Outcome != knowledgeOutcomeOK || !slices.Equal(ev.ChunkIDs, []string{"kbc_strong"}) {
		t.Fatalf("payload = %+v, want only kbc_strong rendered", ev)
	}

	weakOnlyIndex := &contextTestIndex{hits: hits[:1]}
	weakProvider := newTestContextProvider(t, weakOnlyIndex)
	weakBlocks, err := weakProvider.TurnContext(t.Context(), req)
	if err != nil {
		t.Fatalf("TurnContext(weak only): %v", err)
	}
	weakEv := decodeContextRetrieved(t, &weakBlocks[0].Events[0])
	if weakEv.Outcome != knowledgeOutcomeEmpty || weakBlocks[0].Content != "" {
		t.Fatalf("weak only outcome = %q content = %q, want empty", weakEv.Outcome, weakBlocks[0].Content)
	}

	highIDFHit := Hit{
		ChunkID:    "kbc_high_idf",
		Collection: "support",
		Label:      "infra.md",
		Heading:    "Cluster",
		Ordinal:    0,
		Score:      -2.8,
		Content:    "Kubernetes pod disruption budgets protect live traffic.",
	}
	highIDFProvider := newTestContextProvider(t, &contextTestIndex{hits: []Hit{highIDFHit}})
	highIDFBlocks, err := highIDFProvider.TurnContext(t.Context(), req)
	if err != nil {
		t.Fatalf("TurnContext(high IDF): %v", err)
	}
	highIDFEv := decodeContextRetrieved(t, &highIDFBlocks[0].Events[0])
	if highIDFEv.Outcome != knowledgeOutcomeOK || !slices.Equal(highIDFEv.ChunkIDs, []string{"kbc_high_idf"}) {
		t.Fatalf("high IDF payload = %+v, want kbc_high_idf kept", highIDFEv)
	}
}

func TestContextProviderDropsConversationalFillersAndAppliesFloorsOnFallback(t *testing.T) {
	index := &contextTestIndex{
		hits: []Hit{
			{
				ChunkID:    "kbc_compaction",
				Collection: "support",
				Label:      "context.md",
				Heading:    "Compaction",
				Ordinal:    0,
				Score:      -0.4,
				Content:    "Context compaction summarizes older turns automatically.",
			},
			{
				ChunkID:    "kbc_unrelated",
				Collection: "support",
				Label:      "chat.md",
				Heading:    "Notes",
				Ordinal:    0,
				Score:      -0.3,
				Content:    "Emang kemarin hujan deras di selatan.",
			},
		},
	}
	provider := newTestContextProvider(t, index)
	req := contextTurnRequest("support")
	req.Parts = []runtimeingress.InputPart{{Text: "emang ada compaction?"}}
	blocks, err := provider.TurnContext(t.Context(), req)
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(index.queries) != 1 || !slices.Equal(index.queries[0], []string{"compaction"}) {
		t.Fatalf("automatic KB query terms = %v, want [[compaction]]", index.queries)
	}
	ev := decodeContextRetrieved(t, &blocks[0].Events[0])
	if ev.Outcome != knowledgeOutcomeOK || !slices.Equal(ev.ChunkIDs, []string{"kbc_compaction"}) {
		t.Fatalf("payload = %+v, want only kbc_compaction", ev)
	}

	explicitRetriever, err := NewRetriever(index, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	if _, err := explicitRetriever.Search(t.Context(), &SearchRequest{
		Scope: []string{"support"},
		Query: "emang ada compaction?",
		Depth: SearchDepth,
		Class: principal.ClassOwner,
	}); err != nil {
		t.Fatalf("explicit Search: %v", err)
	}
	if len(index.queries) != 2 || !slices.Equal(index.queries[1], []string{"compaction", "emang"}) {
		t.Fatalf("explicit KB query terms = %v, want [[compaction] [compaction emang]]", index.queries)
	}

	twoTermHits := []Hit{
		{ChunkID: "kbc_weak", Collection: "support", Label: "a.md", Heading: "Other", Score: -0.6, Content: "compaction overview only"},
		{ChunkID: "kbc_both", Collection: "support", Label: "b.md", Heading: "Compaction", Score: -0.9, Content: "compaction budget threshold"},
	}
	strongSingleHit := []Hit{
		{ChunkID: "kbc_strong_single", Collection: "support", Label: "c.md", Heading: "Compaction", Score: -2.0, Content: "compaction overview only"},
	}
	for _, mode := range []string{ModeLexical, ModeLexicalFallback} {
		got := filterContextHits(twoTermHits, "compaction budget", mode)
		if len(got) != 1 || got[0].ChunkID != "kbc_both" {
			t.Errorf("filterContextHits(%s, 2-term) = %+v, want only kbc_both", mode, got)
		}
		weakOnly := filterContextHits(twoTermHits[:1], "compaction budget", mode)
		if len(weakOnly) != 0 {
			t.Errorf("filterContextHits(%s, weak single-term on 2-term query) = %+v, want empty", mode, weakOnly)
		}
		strongOnly := filterContextHits(strongSingleHit, "compaction budget", mode)
		if len(strongOnly) != 1 || strongOnly[0].ChunkID != "kbc_strong_single" {
			t.Errorf("filterContextHits(%s, strong single-term on 2-term query) = %+v, want kbc_strong_single", mode, strongOnly)
		}
	}
}

func TestFilterContextHitsForCorpusBoundary(t *testing.T) {
	weakSingle := Hit{
		ChunkID:    "kbc_weak_single",
		Collection: "support",
		Label:      "a.md",
		Heading:    "Other",
		Score:      -0.6,
		Content:    "compaction overview only",
	}
	strongSingle := Hit{
		ChunkID:    "kbc_strong_single",
		Collection: "support",
		Label:      "b.md",
		Heading:    "Compaction",
		Score:      -2.0,
		Content:    "compaction overview only",
	}
	twoTermMatch := Hit{
		ChunkID:    "kbc_both",
		Collection: "support",
		Label:      "c.md",
		Heading:    "Compaction",
		Score:      -0.4,
		Content:    "compaction budget threshold",
	}

	for _, mode := range []string{ModeLexical, ModeLexicalFallback} {
		gotPreferred := filterContextHitsForCorpus([]Hit{weakSingle, twoTermMatch}, "compaction budget", mode, minBM25FloorChunks-1)
		if len(gotPreferred) != 1 || gotPreferred[0].ChunkID != "kbc_both" {
			t.Errorf("scopeChunks=%d (%s) with 2-of-2 + weak 1-of-2 = %+v, want only kbc_both", minBM25FloorChunks-1, mode, gotPreferred)
		}

		gotSmallCorpus := filterContextHitsForCorpus([]Hit{weakSingle}, "compaction budget", mode, minBM25FloorChunks-1)
		if len(gotSmallCorpus) != 1 || gotSmallCorpus[0].ChunkID != "kbc_weak_single" {
			t.Errorf("scopeChunks=%d (%s) weak-only = %+v, want kbc_weak_single kept", minBM25FloorChunks-1, mode, gotSmallCorpus)
		}

		gotBoundary := filterContextHitsForCorpus([]Hit{weakSingle, strongSingle}, "compaction budget", mode, minBM25FloorChunks)
		if len(gotBoundary) != 1 || gotBoundary[0].ChunkID != "kbc_strong_single" {
			t.Errorf("scopeChunks=%d (%s) weak+strong = %+v, want only kbc_strong_single", minBM25FloorChunks, mode, gotBoundary)
		}
	}
}
