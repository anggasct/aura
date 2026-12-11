package compaction

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/turn"
)

type countingEventLister struct {
	*memoryEventLister
	listCalls atomic.Int32
}

func (c *countingEventLister) ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	c.listCalls.Add(1)
	return c.memoryEventLister.ListEvents(ctx, sessionID, afterSequence, limit)
}

func TestAutoCompactOutcomeHookFilteringDedupeAndEarlyExitWhenNoService(t *testing.T) {
	lister := &countingEventLister{memoryEventLister: &memoryEventLister{
		events: map[string][]turn.Event{
			"sess-chat": makeMultiTurnEvents("sess-chat", 6, 20),
		},
	}}
	cfg := Default()
	cfg.AutoCompact.Enabled = true
	cfg.AutoCompact.QueueCapacity = 4

	mod, err := New(t.Context(), &ModuleDeps{
		Config:  cfg,
		Store:   newFakeSummaryStore(),
		Events:  lister,
		Counter: exactCounter{},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := mod.CompactSessionIfDue(t.Context(), "sess-chat")
	if err != nil {
		t.Fatalf("CompactSessionIfDue without summarizer: %v", err)
	}
	if res.Reason != "summarizer_unavailable" || lister.listCalls.Load() != 0 {
		t.Fatalf("expected early exit with 0 ListEvents calls, got res=%+v calls=%d", res, lister.listCalls.Load())
	}

	for _, reserved := range []string{"wf-123", "cron:daily", "child/abc", "broadcast:owner"} {
		if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{SessionID: reserved}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, nil); err != nil {
			t.Fatalf("AfterTurnOutcome(%s): %v", reserved, err)
		}
	}
	if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{SessionID: "sess-failed"}, turn.Outcome{TerminalKind: turn.EventKindTurnFailed}, nil); err != nil {
		t.Fatalf("AfterTurnOutcome failed turn: %v", err)
	}
	if _, ok := mod.popAutoQueue(); ok {
		t.Fatalf("expected reserved and failed sessions to be skipped")
	}

	for range 3 {
		if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{SessionID: "sess-chat"}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, nil); err != nil {
			t.Fatalf("AfterTurnOutcome chat: %v", err)
		}
	}
	first, ok := mod.popAutoQueue()
	if !ok || first != "sess-chat" {
		t.Fatalf("first popped = %q (%v), want sess-chat", first, ok)
	}
	if second, ok := mod.popAutoQueue(); ok {
		t.Fatalf("expected deduplication, got second item %q", second)
	}
}

func TestAutoCompactWorkerFullChunkGatingCooldownAndShutdown(t *testing.T) {
	var (
		clockMu sync.Mutex
		now     = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var failNext atomic.Bool
	compactedSignal := make(chan struct{}, 8)
	summarizer := &scriptedSummarizer{
		fn: func(_ context.Context, _ int, _ *SummarizeRequest) (*SummarizeResult, error) {
			if failNext.Load() {
				return nil, errors.New("provider error")
			}
			select {
			case compactedSignal <- struct{}{}:
			default:
			}
			return &SummarizeResult{Text: validSummaryJSON(), Producer: testProducer()}, nil
		},
	}

	initial := makeMultiTurnEvents("sess-bg", 4, 25)
	smallProtected := makeMultiTurnEvents("sess-bg", 1, 5)
	for i := range smallProtected {
		smallProtected[i].Sequence = initial[len(initial)-1].Sequence + uint64(i+1)
		smallProtected[i].TurnID = "turn-05-small"
	}
	lister := &memoryEventLister{events: map[string][]turn.Event{
		"sess-bg": append(initial, smallProtected...),
	}}
	cfg := Default()
	cfg.RecentCompleteTurns = 1
	cfg.Summary.MaxSourceTokens = 100
	cfg.Summary.MaxRetries = 0
	cfg.AutoCompact.Enabled = true
	cfg.AutoCompact.MinUncompactedTokens = 0
	cfg.AutoCompact.Workers = 1
	cfg.AutoCompact.FailureCooldown = configkit.Duration(5 * time.Minute)

	mod, err := New(t.Context(), &ModuleDeps{
		Config:     cfg,
		Store:      newFakeSummaryStore(),
		Events:     lister,
		Summarizer: summarizer,
		Counter:    exactCounter{},
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runCtx, cancel := context.WithCancel(t.Context())
	runDone := make(chan error, 1)
	go func() {
		runDone <- mod.Run(runCtx)
	}()

	if err := mod.AfterTurnOutcome(t.Context(), &turn.TurnRequest{SessionID: "sess-bg"}, turn.Outcome{TerminalKind: turn.EventKindTurnCompleted}, nil); err != nil {
		t.Fatalf("AfterTurnOutcome: %v", err)
	}

	select {
	case <-compactedSignal:
	case <-time.After(3 * time.Second):
		t.Fatal("background worker did not compact eligible session")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		res, err := mod.CompactSessionIfDue(t.Context(), "sess-bg")
		if err != nil {
			t.Fatalf("CompactSessionIfDue verify: %v", err)
		}
		if res.Reason == "already_compacted" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	callsBeforePartial := summarizer.calls
	lister.mu.Lock()
	existing := lister.events["sess-bg"]
	extra := makeMultiTurnEvents("sess-bg", 1, 5)
	for i := range extra {
		extra[i].Sequence = existing[len(existing)-1].Sequence + uint64(i+1)
		extra[i].TurnID = "turn-small-tail"
	}
	lister.events["sess-bg"] = append(existing, extra...)
	lister.mu.Unlock()

	partialRes, err := mod.CompactSessionIfDue(t.Context(), "sess-bg")
	if err != nil {
		t.Fatalf("CompactSessionIfDue partial tail: %v", err)
	}
	if partialRes.SummariesWritten != 0 || summarizer.calls != callsBeforePartial {
		t.Fatalf("partial tail triggered new LLM call: res=%+v calls=%d vs %d", partialRes, summarizer.calls, callsBeforePartial)
	}

	failNext.Store(true)
	lister.mu.Lock()
	lister.events["sess-fail"] = makeMultiTurnEvents("sess-fail", 5, 25)
	lister.mu.Unlock()
	failRes, err := mod.CompactSessionIfDue(t.Context(), "sess-fail")
	if err != nil {
		t.Fatalf("CompactSessionIfDue degraded unexpected err: %v", err)
	}
	if !failRes.Degraded {
		t.Fatalf("expected degraded result on provider failure, got %+v", failRes)
	}

	cooldownRes, err := mod.CompactSessionIfDue(t.Context(), "sess-fail")
	if err != nil {
		t.Fatalf("CompactSessionIfDue cooldown: %v", err)
	}
	if cooldownRes.Reason != "cooldown" {
		t.Fatalf("expected cooldown after degraded pass, got %+v", cooldownRes)
	}
	if mod.EnqueueAutoCompact(t.Context(), "sess-fail") {
		t.Fatalf("expected EnqueueAutoCompact to skip session in cooldown")
	}

	advance(6 * time.Minute)
	failNext.Store(false)
	recoveredRes, err := mod.CompactSessionIfDue(t.Context(), "sess-fail")
	if err != nil {
		t.Fatalf("CompactSessionIfDue after cooldown: %v", err)
	}
	if !recoveredRes.Compacted || recoveredRes.Degraded {
		t.Fatalf("expected recovery after cooldown elapsed, got %+v", recoveredRes)
	}

	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit on ctx cancellation")
	}
}
