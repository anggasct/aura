package memory

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type gatedRangeSummarizer struct {
	mu      sync.Mutex
	calls   int
	started chan int
	release chan struct{}
	text    string
}

func (g *gatedRangeSummarizer) Summarize(ctx context.Context, _ *SummaryPrompt) (string, error) {
	g.mu.Lock()
	g.calls++
	callNum := g.calls
	g.mu.Unlock()

	if g.started != nil {
		select {
		case g.started <- callNum:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if g.release != nil {
		select {
		case <-g.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return g.text, nil
}

func (g *gatedRangeSummarizer) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

func TestSummaryWorkerAsyncAfterTurnNonBlockingAndLifecycle(t *testing.T) {
	t.Parallel()

	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	summarizer := &gatedRangeSummarizer{
		started: make(chan int, 4),
		release: make(chan struct{}),
		text:    "async range digest",
	}
	worker, err := NewSummaryWorker(service, capableModel(), summarizer, nil)
	if err != nil {
		t.Fatalf("NewSummaryWorker: %v", err)
	}

	hook := NewAsyncTurnHook(service, worker, nil)
	ctx, cancel := context.WithCancel(t.Context())
	workerDone := make(chan error, 1)
	go func() {
		workerDone <- worker.Run(ctx)
	}()

	req := &turn.TurnRequest{
		TurnID:         "turn-async-1",
		SessionID:      "sess-async",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
	}
	events := make([]turn.Event, 0, 6)
	for i := 1; i <= 6; i++ {
		ev := batchEvent(t, "sess-async", uint64(i), "user", "turn.message", fmt.Sprintf("async note %d", i))
		events = append(events, turn.Event{
			ID:        ev.ID,
			SessionID: ev.SessionID,
			Sequence:  ev.Sequence,
			TurnID:    req.TurnID,
			Author:    ev.Author,
			Kind:      ev.Kind,
			Payload:   ev.Payload,
			CreatedAt: time.Now().UTC(),
		})
	}

	afterTurnDone := make(chan error, 1)
	go func() {
		afterTurnDone <- hook.AfterTurn(t.Context(), req, events)
	}()

	select {
	case err := <-afterTurnDone:
		if err != nil {
			t.Fatalf("AfterTurn: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("AfterTurn blocked waiting on gated summarizer")
	}

	select {
	case callNum := <-summarizer.started:
		if callNum != 1 {
			t.Fatalf("started call = %d, want 1", callNum)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("summary worker did not invoke summarizer")
	}

	close(summarizer.release)

	deadline := time.After(2 * time.Second)
	for {
		summaries, err := store.ListSessionDocumentsByKind(t.Context(), principal.OwnerID, "sess-async", KindSummary, 10)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind: %v", err)
		}
		if len(summaries) == 1 {
			if summaries[0].Content != "async range digest" {
				t.Fatalf("summary content = %q, want %q", summaries[0].Content, "async range digest")
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for async summary persistence, got %d summaries", len(summaries))
		case <-time.After(10 * time.Millisecond):
		}
	}

	cancel()
	select {
	case err := <-workerDone:
		if err != nil {
			t.Fatalf("worker.Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker.Run did not exit cleanly after context cancel")
	}
}

func TestSummaryWorkerCoalescesPendingAndRequeuesInFlight(t *testing.T) {
	t.Parallel()

	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	seedRangeSession(t, service, "sess-coalesce", 6)

	summarizer := &gatedRangeSummarizer{
		started: make(chan int, 4),
		release: make(chan struct{}),
		text:    "coalesced digest",
	}
	worker, err := NewSummaryWorker(service, capableModel(), summarizer, nil)
	if err != nil {
		t.Fatalf("NewSummaryWorker: %v", err)
	}

	for range 5 {
		if !worker.Enqueue("owner-1", "sess-coalesce") {
			t.Fatal("Enqueue returned false for duplicate pending job")
		}
	}
	worker.mu.Lock()
	queued := len(worker.queue)
	worker.mu.Unlock()
	if queued != 1 {
		t.Fatalf("queued len after 5 duplicate enqueues = %d, want 1", queued)
	}

	ctx, cancel := context.WithCancel(t.Context())
	workerDone := make(chan error, 1)
	go func() {
		workerDone <- worker.Run(ctx)
	}()

	select {
	case callNum := <-summarizer.started:
		if callNum != 1 {
			t.Fatalf("first started call = %d, want 1", callNum)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start first summary job")
	}

	if !worker.Enqueue("owner-1", "sess-coalesce") {
		t.Fatal("in-flight Enqueue returned false")
	}
	if !worker.Enqueue("owner-1", "sess-coalesce") {
		t.Fatal("second in-flight Enqueue returned false")
	}

	seedRangeSessionFrom(t, service, "sess-coalesce", 7, 12)
	close(summarizer.release)

	select {
	case callNum := <-summarizer.started:
		if callNum != 2 {
			t.Fatalf("requeued started call = %d, want 2", callNum)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not run requeued in-flight job")
	}

	deadline := time.After(2 * time.Second)
	for {
		summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-coalesce", KindSummary, 10)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind: %v", err)
		}
		if len(summaries) == 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for 2 summaries, got %d (calls=%d)", len(summaries), summarizer.callCount())
		case <-time.After(10 * time.Millisecond):
		}
	}

	cancel()
	select {
	case err := <-workerDone:
		if err != nil {
			t.Fatalf("worker.Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker.Run did not exit after cancel")
	}
	if got := summarizer.callCount(); got != 2 {
		t.Fatalf("summarizer calls = %d, want 2", got)
	}
}

func seedRangeSessionFrom(t *testing.T, service *Service, sessionID string, fromSeq, toSeq int) {
	t.Helper()
	now := time.Now().UTC()
	for seq := fromSeq; seq <= toSeq; seq++ {
		event := batchEvent(t, sessionID, uint64(seq), "user", "turn.message", fmt.Sprintf("archive range event %d", seq))
		event.CreatedAt = now
		if _, _, err := service.ProjectEvent(t.Context(), "owner-1", event); err != nil {
			t.Fatalf("ProjectEvent(%d): %v", seq, err)
		}
	}
}

func TestSummaryWorkerValidationAndCapacity(t *testing.T) {
	t.Parallel()

	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	summarizer := &gatedRangeSummarizer{text: "ok"}

	if _, err := NewSummaryWorker(nil, capableModel(), summarizer, nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil service err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if _, err := NewSummaryWorker(service, nil, summarizer, nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil model err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if _, err := NewSummaryWorker(service, capableModel(), nil, nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil summarizer err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	var nilWorker *SummaryWorker
	if nilWorker.Enqueue("owner-1", "sess-1") {
		t.Fatal("nil worker Enqueue = true, want false")
	}
	if err := nilWorker.Run(t.Context()); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil worker Run err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	worker, err := NewSummaryWorker(service, capableModel(), summarizer, nil)
	if err != nil {
		t.Fatalf("NewSummaryWorker: %v", err)
	}
	var nilCtx context.Context
	if err := worker.Run(nilCtx); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil ctx Run err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if worker.Enqueue("", "sess-1") || worker.Enqueue("owner-1", "") {
		t.Fatal("empty principal or session Enqueue = true, want false")
	}
	for i := range summaryWorkerQueueCapacity {
		if !worker.Enqueue("owner-1", fmt.Sprintf("sess-%d", i)) {
			t.Fatalf("Enqueue(%d) = false within capacity", i)
		}
	}
	if worker.Enqueue("owner-1", "sess-overflow") {
		t.Fatal("Enqueue past capacity = true, want false")
	}
}

type recordingEnqueuer struct {
	calls []string
}

func (r *recordingEnqueuer) Enqueue(ownerID, sessionID string) bool {
	r.calls = append(r.calls, ownerID+"|"+sessionID)
	return true
}

func TestAfterTurnSummaryGuardsRequireOwnerClassAndOwnerPrincipal(t *testing.T) {
	store := newFakeDocumentStore()
	service := rangeServiceWithStore(store)
	enq := &recordingEnqueuer{}
	summarizer := &fakeSummarizer{text: "should not summarize"}
	events := []turn.Event{
		{ID: "e1", SessionID: "s1", Sequence: 1, TurnID: "t1", Author: "user", Kind: "turn.message", CreatedAt: time.Now().UTC()},
	}

	nonOwnerReqs := []*turn.TurnRequest{
		{TurnID: "t-empty", SessionID: "s-empty", PrincipalID: principal.OwnerID, PrincipalClass: "", AgentID: "main"},
		{TurnID: "t-visitor", SessionID: "s-visitor", PrincipalID: "telegram:123", PrincipalClass: principal.ClassPublic, AgentID: "sales"},
		{TurnID: "t-spoofed-class", SessionID: "s-spoof", PrincipalID: "telegram:123", PrincipalClass: principal.ClassOwner, AgentID: "sales"},
		{TurnID: "t-preview", SessionID: "s-preview", PrincipalID: principal.BotOwnerPreviewID("sales"), PrincipalClass: principal.ClassPublic, AgentID: "sales"},
	}
	for _, req := range nonOwnerReqs {
		if err := runAfterTurnAsync(t.Context(), service, enq, nil, req, events); err != nil {
			t.Fatalf("runAfterTurnAsync(%s): %v", req.TurnID, err)
		}
		if err := runAfterTurn(t.Context(), service, capableModel(), summarizer, nil, req, events); err != nil {
			t.Fatalf("runAfterTurn(%s): %v", req.TurnID, err)
		}
	}
	if len(enq.calls) != 0 {
		t.Fatalf("non-owner turns enqueued summaries: %v", enq.calls)
	}
	if summarizer.calls != 0 {
		t.Fatalf("non-owner turns invoked synchronous summarizer %d times", summarizer.calls)
	}
}
