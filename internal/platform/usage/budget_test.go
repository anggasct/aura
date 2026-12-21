package usage

import (
	"context"
	"database/sql"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/vision"
)

type fakeLLM struct {
	name  string
	usage *llm.UsageMetadata
	err   error
	calls int
	mu    sync.Mutex
}

func (f *fakeLLM) Name() string { return f.name }

func (f *fakeLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return func(yield func(*llm.LLMResponse, error) bool) {
		if f.err != nil {
			yield(nil, f.err)
			return
		}
		yield(&llm.LLMResponse{UsageMetadata: f.usage, TurnComplete: true}, nil)
	}
}

func (f *fakeLLM) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func budgetedLedger(t *testing.T, dailyCap int64) (*Ledger, *fakeLLM) {
	t.Helper()
	l := newTestLedger(t, dailyCap, 10000000)
	inner := &fakeLLM{
		name: "fake",
		usage: &llm.UsageMetadata{
			PromptTokenCount:     50,
			CandidatesTokenCount: 100,
		},
	}
	return l, inner
}

func TestBudgetedReservesAndSettles(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello world"}}}},
	}
	var got *llm.LLMResponse
	for resp, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
		got = resp
	}
	if got == nil || !got.TurnComplete {
		t.Fatal("expected a complete response")
	}

	entries, err := l.Entries(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	en := entries[0]
	if en.InputTokens != 50 || en.OutputTokens != 100 {
		t.Errorf("usage = %d/%d, want 50/100", en.InputTokens, en.OutputTokens)
	}
	if en.Accounting != accountingReported {
		t.Errorf("accounting = %q, want reported", en.Accounting)
	}
	want := testPrice("primary").CostMicros(&Usage{InputTokens: 50, OutputTokens: 100})
	if en.CostMicros != want {
		t.Errorf("cost = %d, want %d", en.CostMicros, want)
	}
}

func TestBudgetedBlocksOnBudgetExhaustion(t *testing.T) {
	l, inner := budgetedLedger(t, 100) // too small for any reservation
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	var sawErr error
	for _, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			sawErr = err
		}
	}
	if !fault.HasCode(sawErr, ErrorCodeBudgetExceeded) {
		t.Errorf("error = %v, want code %s", sawErr, ErrorCodeBudgetExceeded)
	}
	if inner.callCount() != 0 {
		t.Errorf("inner called %d times, want 0 (budget must block before dispatch)", inner.callCount())
	}
}

func TestBudgetedSettlesEstimatedOnError(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	inner.err = errors.New("provider down")
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	var sawErr error
	for _, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			sawErr = err
		}
	}
	if sawErr == nil {
		t.Fatal("expected the provider error to pass through")
	}
	entries, err := l.Entries(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0].Accounting != accountingEstimated {
		t.Errorf("accounting = %q, want estimated on error", entries[0].Accounting)
	}
	if entries[0].CostMicros < 1 {
		t.Errorf("cost = %d, want >= 1 (conservative, never zero)", entries[0].CostMicros)
	}
}

func TestBudgetedNilLedgerPassthrough(t *testing.T) {
	inner := &fakeLLM{name: "fake"}
	got, err := NewBudgeted(inner, nil, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != llm.LLM(inner) {
		t.Errorf("nil ledger must return inner unchanged")
	}
}

func TestBudgetedNilInnerRejected(t *testing.T) {
	l := newTestLedger(t, 1000000, 10000000)
	if _, err := NewBudgeted(nil, l, "primary", &Attribution{}, nil); err == nil {
		t.Error("expected error for nil inner")
	}
}

func TestBudgetedConcurrentDispatch(t *testing.T) {
	l, inner := budgetedLedger(t, 10000000)
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, err := range b.GenerateContent(context.Background(), req, false) {
				if err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent dispatch error: %v", err)
	}
	if inner.callCount() != 20 {
		t.Errorf("inner calls = %d, want 20", inner.callCount())
	}
	entries, err := l.Entries(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 20 {
		t.Errorf("entries = %d, want 20 (each dispatch settled exactly once)", len(entries))
	}
}

type dbClosingLLM struct {
	db    *sql.DB
	usage *llm.UsageMetadata
	fail  error
}

func (f *dbClosingLLM) Name() string { return "saboteur" }

func (f *dbClosingLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		_ = f.db.Close()
		if f.fail != nil {
			yield(nil, f.fail)
			return
		}
		yield(&llm.LLMResponse{UsageMetadata: f.usage, TurnComplete: true}, nil)
	}
}

func TestBudgetedPropagatesSettlementFailure(t *testing.T) {
	l, db := newTestLedgerWithDB(t, 1000000, 10000000)
	inner := &dbClosingLLM{
		db: db,
		usage: &llm.UsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 20,
		},
	}
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}

	var sawErr error
	for _, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			sawErr = err
		}
	}
	if sawErr == nil {
		t.Fatal("expected the settlement failure to be surfaced, got nil")
	}
}

func TestBudgetedJoinsProviderAndSettlementErrors(t *testing.T) {
	l, db := newTestLedgerWithDB(t, 1000000, 10000000)
	providerErr := errors.New("provider exploded")
	inner := &dbClosingLLM{db: db, fail: providerErr}
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}

	var sawErr error
	for _, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			sawErr = err
		}
	}
	if sawErr == nil {
		t.Fatal("expected an error, got nil")
	}
	if !errors.Is(sawErr, providerErr) {
		t.Errorf("provider error must be preserved, got %v", sawErr)
	}
}

type errAfterResponseLLM struct {
	providerErr error
}

func (f *errAfterResponseLLM) Name() string { return "err-after-response" }

func (f *errAfterResponseLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{UsageMetadata: &llm.UsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 20,
		}, TurnComplete: true}, nil)
		yield(nil, f.providerErr)
	}
}

func TestBudgetedErrorPathYieldsFinalResponse(t *testing.T) {
	l, _ := budgetedLedger(t, 1000000)
	providerErr := errors.New("provider exploded mid-stream")

	b, err := NewBudgeted(&errAfterResponseLLM{providerErr: providerErr}, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}

	var sawErr error
	var errResp *llm.LLMResponse
	for resp, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			sawErr = err
			errResp = resp
		}
	}
	if sawErr == nil || !errors.Is(sawErr, providerErr) {
		t.Fatalf("provider error must be surfaced, got %v", sawErr)
	}
	if errResp == nil {
		t.Fatal("the response attached to the provider error must be yielded, got nil")
	}
	if errResp.UsageMetadata == nil || errResp.UsageMetadata.PromptTokenCount != 10 {
		t.Errorf("error-attached response usage = %+v, want prompt_token_count 10", errResp.UsageMetadata)
	}
}

type streamStopsLLM struct{}

func (f *streamStopsLLM) Name() string { return "stream-stops" }

func (f *streamStopsLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{UsageMetadata: &llm.UsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 20,
		}, TurnComplete: false}, nil)
	}
}

type noCompleteLLM struct{}

func (f *noCompleteLLM) Name() string { return "no-complete" }

func (f *noCompleteLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{UsageMetadata: &llm.UsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 20,
		}, TurnComplete: false}, nil)
	}
}

func TestBudgetedConsumerStopSettlesConservative(t *testing.T) {
	l := newTestLedger(t, 10000000, 10000000)
	b, err := NewBudgeted(&streamStopsLLM{}, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	for resp := range b.GenerateContent(context.Background(), req, false) {
		_ = resp
		break
	}

	entries, err := l.Entries(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0].Accounting != accountingEstimated {
		t.Errorf("consumer-stop accounting = %q, want estimated (conservative)", entries[0].Accounting)
	}
	if entries[0].CostMicros < 100 {
		t.Errorf("consumer-stop cost = %d, want >= reserved cost (conservative, not partial)", entries[0].CostMicros)
	}
}

func TestBudgetedCleanExhaustionWithoutCompleteSettlesConservative(t *testing.T) {
	l := newTestLedger(t, 10000000, 10000000)
	b, err := NewBudgeted(&noCompleteLLM{}, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	for range b.GenerateContent(context.Background(), req, false) {
	}

	entries, err := l.Entries(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0].Accounting != accountingEstimated {
		t.Errorf("no-complete accounting = %q, want estimated (conservative)", entries[0].Accounting)
	}
	if entries[0].CostMicros < 100 {
		t.Errorf("no-complete cost = %d, want >= reserved cost (conservative, not partial)", entries[0].CostMicros)
	}
}

func TestBudgetedSettlesCacheAndReasoningTokens(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	inner.usage = &llm.UsageMetadata{
		PromptTokenCount:        50,
		CandidatesTokenCount:    100,
		CachedContentTokenCount: 30,
		ThoughtsTokenCount:      7,
	}
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	for range b.GenerateContent(context.Background(), req, false) {
	}

	entries, err := l.Entries(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	want := testPrice("primary").CostMicros(&Usage{InputTokens: 50, OutputTokens: 100, CacheTokens: 30, ReasoningTokens: 7})
	if entries[0].CostMicros != want {
		t.Errorf("cost = %d, want %d (cache/reasoning must be priced, not dropped)", entries[0].CostMicros, want)
	}
	if entries[0].CostMicros <= testPrice("primary").CostMicros(&Usage{InputTokens: 50, OutputTokens: 100}) {
		t.Errorf("cost = %d, want strictly more than input+output-only cost (cache/reasoning ignored)", entries[0].CostMicros)
	}
}

func TestBudgetedSettlesCacheWriteTokens(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	inner.usage = &llm.UsageMetadata{
		PromptTokenCount:        50,
		CandidatesTokenCount:    100,
		CachedContentTokenCount: 30,
		CacheCreationTokenCount: 20,
		ThoughtsTokenCount:      7,
	}
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	for range b.GenerateContent(t.Context(), req, false) {
	}

	entries, err := l.Entries(t.Context(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	want := testPrice("primary").CostMicros(&Usage{
		InputTokens:      50,
		OutputTokens:     100,
		CacheTokens:      30,
		CacheWriteTokens: 20,
		ReasoningTokens:  7,
	})
	if entries[0].CostMicros != want {
		t.Errorf("cost = %d, want %d", entries[0].CostMicros, want)
	}
}

func TestBudgetedCancelledContextBlocksDispatch(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}

	var sawErr error
	for _, err := range b.GenerateContent(ctx, req, false) {
		if err != nil {
			sawErr = err
		}
	}
	if sawErr == nil {
		t.Fatal("expected a cancellation error before dispatch")
	}
	if inner.callCount() != 0 {
		t.Errorf("inner called %d times, want 0 (cancelled before dispatch)", inner.callCount())
	}
}

func TestBudgetedIdempotentReplay(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	ctx := WithInvocation(context.Background(), "inv-replay", 0)

	for range 2 {
		for _, err := range b.GenerateContent(ctx, req, false) {
			if err != nil {
				t.Fatalf("replay dispatch: %v", err)
			}
		}
	}

	entries, err := l.Entries(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("entries = %d, want 1 (replay must not duplicate settlement)", len(entries))
	}
	var reservations int
	if err := l.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM usage_reservation").Scan(&reservations); err != nil {
		t.Fatal(err)
	}
	if reservations != 1 {
		t.Errorf("reservations = %d, want 1 (replay must not duplicate the reservation)", reservations)
	}
}

func TestEstimateInputTokensAccountsAllParts(t *testing.T) {
	textOnly, err := estimateInputTokens(&llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	withInline, err := estimateInputTokens(&llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{
			{Text: "hello"},
			{InlineData: &llm.Blob{Data: make([]byte, 4000), MIMEType: "image/png"}},
		}}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if withInline <= textOnly {
		t.Errorf("inline data must raise the estimate: inline=%d text=%d", withInline, textOnly)
	}
	if withInline-textOnly < 900 {
		t.Errorf("inline data delta = %d, want ~1000 tokens for 4000 bytes", withInline-textOnly)
	}
}

func TestEstimateInputTokensRejectsFileDataUnderCap(t *testing.T) {
	req := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{
			{FileData: &llm.FileData{FileURI: "gs://bucket/big.mp4", MIMEType: "video/mp4"}},
		}}},
	}
	if _, err := estimateInputTokens(req, true); err == nil {
		t.Error("strict estimate must reject file_data whose size is unknown")
	}
	if _, err := estimateInputTokens(req, false); err != nil {
		t.Errorf("non-strict estimate rejected file_data: %v", err)
	}
}

func TestBudgetedRejectsFileDataUnderCap(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{
		{FileData: &llm.FileData{FileURI: "gs://bucket/media.png", MIMEType: "image/png"}},
	}}}}
	var sawErr error
	for _, err := range b.GenerateContent(context.Background(), req, false) {
		if err != nil {
			sawErr = err
		}
	}
	if sawErr == nil {
		t.Fatal("expected file_data under a cap to be rejected before dispatch")
	}
	if !fault.HasCode(sawErr, ErrorCodeInvalidArgument) {
		t.Errorf("error = %v, want code %s", sawErr, ErrorCodeInvalidArgument)
	}
	if inner.callCount() != 0 {
		t.Errorf("inner called %d times, want 0 (rejected before dispatch)", inner.callCount())
	}
}

func TestBudgetedAttributesSpendToPersona(t *testing.T) {
	l, inner := budgetedLedger(t, 1000000)
	req := &llm.LLMRequest{Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}}}
	for _, agentID := range []string{"kuma", "kuma", "main", ""} {
		b, err := NewBudgeted(inner, l, "primary", &Attribution{AgentID: agentID}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, err := range b.GenerateContent(context.Background(), req, false) {
			if err != nil {
				t.Fatalf("GenerateContent(%q): %v", agentID, err)
			}
		}
	}
	var attributed int
	if err := l.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM usage_reservation WHERE agent_id = 'kuma'`).Scan(&attributed); err != nil {
		t.Fatal(err)
	}
	if attributed != 2 {
		t.Fatalf("kuma reservations = %d, want 2", attributed)
	}
	spends, err := l.StatusByAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	perCall := testPrice("primary").CostMicros(&Usage{InputTokens: 50, OutputTokens: 100})
	want := map[string]int64{"": perCall, "kuma": 2 * perCall, "main": perCall}
	if len(spends) != len(want) {
		t.Fatalf("spends = %+v, want %d personas", spends, len(want))
	}
	for i := range spends {
		if spends[i].MonthUsedMicros() != want[spends[i].AgentID] || spends[i].DayUsedMicros() != want[spends[i].AgentID] {
			t.Errorf("persona %q spend = day %d month %d, want %d", spends[i].AgentID, spends[i].DayUsedMicros(), spends[i].MonthUsedMicros(), want[spends[i].AgentID])
		}
	}
}

type partialThenFinalLLM struct {
	partials int
}

func (f *partialThenFinalLLM) Name() string { return "partial-then-final" }

func (f *partialThenFinalLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		if stream {
			for range f.partials {
				partial := &llm.LLMResponse{
					Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "x"}}},
					Partial: true,
					UsageMetadata: &llm.UsageMetadata{
						PromptTokenCount:     50,
						CandidatesTokenCount: 100,
					},
				}
				if !yield(partial, nil) {
					return
				}
			}
		}
		yield(&llm.LLMResponse{
			Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "x"}}},
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     50,
				CandidatesTokenCount: 100,
			},
			TurnComplete: true,
		}, nil)
	}
}

func TestBudgetedSettlesStreamedResponseOnce(t *testing.T) {
	tests := []struct {
		name   string
		stream bool
	}{
		{name: "streaming", stream: true},
		{name: "not streaming", stream: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := newTestLedger(t, 1000000, 10000000)
			b, err := NewBudgeted(&partialThenFinalLLM{partials: 3}, l, "primary", &Attribution{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			req := &llm.LLMRequest{
				Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello world"}}}},
			}

			for _, err := range b.GenerateContent(context.Background(), req, tc.stream) {
				if err != nil {
					t.Fatalf("GenerateContent: %v", err)
				}
			}

			entries, err := l.Entries(context.Background(), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("entries = %d, want 1", len(entries))
			}
			if entries[0].InputTokens != 50 || entries[0].OutputTokens != 100 {
				t.Errorf("usage = %d/%d, want 50/100", entries[0].InputTokens, entries[0].OutputTokens)
			}
		})
	}
}

func TestBudgetedAllowsArtifactVisionPartsUnderCap(t *testing.T) {
	t.Run("artifact vision part with metadata reserves conservatively and succeeds under cap", func(t *testing.T) {
		l, inner := budgetedLedger(t, 10000000)
		b, err := NewBudgeted(inner, l, "primary", &Attribution{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		meta := `{"kind":"image_ref.v1","artifact_id":"art-vision-1","mime":"image/png","width":1024,"height":1024,"encoded_bytes":24576}`
		req := &llm.LLMRequest{
			Contents: []*llm.Content{{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{Text: "describe this image"},
					{
						FileData:     &llm.FileData{FileURI: "artifact://art-vision-1", MIMEType: "image/png"},
						PartMetadata: map[string]any{vision.PartMetadataKey: meta},
					},
				},
			}},
		}
		est, err := estimateInputTokens(req, true)
		if err != nil {
			t.Fatalf("estimateInputTokens: %v", err)
		}
		if est < 1399 || est > 2000 {
			t.Fatalf("estimated tokens = %d, want bounded pixel-based estimate in [1399, 2000]", est)
		}

		for _, genErr := range b.GenerateContent(t.Context(), req, false) {
			if genErr != nil {
				t.Fatalf("GenerateContent: %v", genErr)
			}
		}
		if inner.callCount() != 1 {
			t.Fatalf("inner calls = %d, want 1", inner.callCount())
		}
	})

	t.Run("artifact vision part without metadata uses conservative default ceiling", func(t *testing.T) {
		req := &llm.LLMRequest{
			Contents: []*llm.Content{{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{FileData: &llm.FileData{FileURI: "artifact://art-no-meta", MIMEType: "image/jpeg"}},
				},
			}},
		}
		est, err := estimateInputTokens(req, true)
		if err != nil {
			t.Fatalf("estimateInputTokens: %v", err)
		}
		if est != defaultVisionImageTokens {
			t.Fatalf("estimated tokens = %d, want %d", est, defaultVisionImageTokens)
		}
	})

	t.Run("artifact vision part clamps huge dimensions without overflow", func(t *testing.T) {
		meta := `{"width":1000000000,"height":1000000000}`
		req := &llm.LLMRequest{
			Contents: []*llm.Content{{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{
						FileData:     &llm.FileData{FileURI: "artifact://art-huge", MIMEType: "image/png"},
						PartMetadata: map[string]any{vision.PartMetadataKey: meta},
					},
				},
			}},
		}
		est, err := estimateInputTokens(req, true)
		if err != nil {
			t.Fatalf("estimateInputTokens: %v", err)
		}
		if est < maxVisionImageTokens || est > maxVisionImageTokens+100 {
			t.Fatalf("estimated tokens = %d, want clamped around %d", est, maxVisionImageTokens)
		}
	})

	t.Run("bare artifact scheme without id still fails closed under cap", func(t *testing.T) {
		req := &llm.LLMRequest{
			Contents: []*llm.Content{{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{FileData: &llm.FileData{FileURI: "artifact://", MIMEType: "image/png"}},
				},
			}},
		}
		_, err := estimateInputTokens(req, true)
		if !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
	})
}

func TestEstimateInputTokensIncludesSystemAndTools(t *testing.T) {
	baseReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hello"}}}},
	}
	baseTokens, err := estimateInputTokens(baseReq, true)
	if err != nil {
		t.Fatalf("base estimate: %v", err)
	}

	withSysAndTools := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("You are an assistant with detailed instructions spanning many tokens.", llm.RoleUser),
			Tools: []*llm.Tool{{
				FunctionDeclarations: []*llm.FunctionDeclaration{
					{
						Name:        "search_documents",
						Description: "Search workspace documents by query string and return matching snippets",
						Parameters: &llm.Schema{
							Type: llm.TypeObject,
							Properties: map[string]*llm.Schema{
								"query": {Type: llm.TypeString, Description: "search expression"},
							},
							Required: []string{"query"},
						},
					},
				},
			}},
		},
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hello"}}}},
	}
	fullTokens, err := estimateInputTokens(withSysAndTools, true)
	if err != nil {
		t.Fatalf("full estimate: %v", err)
	}
	if fullTokens <= baseTokens+40 {
		t.Fatalf("fullTokens = %d, baseTokens = %d, want system and tool schemas included", fullTokens, baseTokens)
	}
}
