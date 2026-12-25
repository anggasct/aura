package usage_test

import (
	"context"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type stubLLM struct {
	reply string
}

func (s stubLLM) Name() string { return "stub" }

func (s stubLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: "model", Parts: []*llm.Part{{Text: s.reply}}},
			TurnComplete: true,
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     100,
				CandidatesTokenCount: 50,
			},
		}, nil)
	}
}

func TestLedgerGroupCapParallelBudgetedScopeAndUnpriced(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "priced-model",
		Currency:                     "USD",
		EffectiveFrom:                now.Add(-24 * time.Hour),
		MicrosPerMillionInputTokens:  100_000_000,
		MicrosPerMillionOutputTokens: 100_000_000,
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices: prices,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	groupKey := "staff-group:sg_parallel"
	if err := ledger.SetGroupCap(ctx, groupKey, 1_500_000); err != nil {
		t.Fatalf("SetGroupCap: %v", err)
	}
	scopeKey := "goal:g-1"
	if err := ledger.SetScopeCap(ctx, scopeKey, 5_000_000); err != nil {
		t.Fatalf("SetScopeCap: %v", err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var okCount, groupRefused int
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, rErr := ledger.Reserve(ctx, &usage.ReserveRequest{
				InvocationID:             "inv-par-" + string(rune('a'+idx)),
				Attempt:                  0,
				ModelDefinitionID:        "priced-model",
				ScopeKey:                 scopeKey,
				GroupKey:                 groupKey,
				KnownInputTokens:         1000,
				RequestedMaxOutputTokens: 4000,
			})
			mu.Lock()
			defer mu.Unlock()
			if rErr == nil {
				okCount++
				return
			}
			if fault.HasCode(rErr, usage.ErrorCodeGroupBudgetExceeded) {
				if fault.HasCode(rErr, usage.ErrorCodeBudgetExceeded) || fault.HasCode(rErr, usage.ErrorCodeScopeBudgetExceeded) {
					t.Errorf("group refusal must stay distinct from daily/scope budget errors: %v", rErr)
				}
				refusal, has := usage.BudgetRefusalOf(rErr)
				if !has || refusal.Reason != usage.RefusalReasonGroup {
					t.Errorf("BudgetRefusalOf = (%+v, %v), want reason=group", refusal, has)
				}
				groupRefused++
				return
			}
			t.Errorf("unexpected reserve error: %v", rErr)
		}(i)
	}
	wg.Wait()
	if okCount != 3 || groupRefused != 1 {
		t.Fatalf("parallel group cap = (%d ok, %d refused), want (3, 1)", okCount, groupRefused)
	}

	unpricedBudgeted, err := usage.NewBudgeted(stubLLM{reply: "local ok"}, ledger, "local-unpriced", nil, nil)
	if err != nil {
		t.Fatalf("NewBudgeted unpriced: %v", err)
	}
	unpricedCtx := usage.WithAttribution(ctx, &usage.Attribution{GroupKey: groupKey})
	gotUnpriced := false
	for resp, gErr := range unpricedBudgeted.GenerateContent(unpricedCtx, &llm.LLMRequest{
		Contents: []*llm.Content{{
			Role: "user",
			Parts: []*llm.Part{
				{Text: "check file"},
				{FileData: &llm.FileData{FileURI: "https://example.test/doc.pdf", MIMEType: "application/pdf"}},
			},
		}},
	}, false) {
		if gErr != nil {
			t.Fatalf("unpriced model under group-only cap failed: %v", gErr)
		}
		if resp != nil && resp.TurnComplete {
			gotUnpriced = true
		}
	}
	if !gotUnpriced {
		t.Fatal("expected unpriced model response to complete under group-only cap")
	}

	scopedUnpricedCtx := usage.WithAttribution(ctx, &usage.Attribution{ScopeKey: scopeKey, GroupKey: groupKey})
	for _, gErr := range unpricedBudgeted.GenerateContent(scopedUnpricedCtx, &llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "scoped"}}}},
	}, false) {
		if !fault.HasCode(gErr, usage.ErrorCodePriceNotFound) {
			t.Fatalf("unpriced model under scope+group cap = %v, want %s", gErr, usage.ErrorCodePriceNotFound)
		}
	}

	pricedBudgeted, err := usage.NewBudgeted(stubLLM{reply: "ok"}, ledger, "priced-model", nil, nil)
	if err != nil {
		t.Fatalf("NewBudgeted priced: %v", err)
	}
	fileLinkGroup := "staff-group:sg_filelink"
	if err := ledger.SetGroupCap(ctx, fileLinkGroup, 10_000_000); err != nil {
		t.Fatalf("SetGroupCap filelink: %v", err)
	}
	fileCtx := usage.WithAttribution(ctx, &usage.Attribution{GroupKey: fileLinkGroup})
	for _, gErr := range pricedBudgeted.GenerateContent(fileCtx, &llm.LLMRequest{
		Contents: []*llm.Content{{
			Role: "user",
			Parts: []*llm.Part{
				{Text: "read link"},
				{FileData: &llm.FileData{FileURI: "https://example.test/file.bin", MIMEType: "application/octet-stream"}},
			},
		}},
	}, false) {
		if gErr != nil {
			t.Fatalf("group cap alone must not trigger strict file_data estimate: %v", gErr)
		}
	}

	keys, err := ledger.ListGroupCapKeys(ctx, "staff-group:")
	if err != nil || len(keys) != 2 {
		t.Fatalf("ListGroupCapKeys = (%v, %v), want 2 keys", keys, err)
	}
	deleted, err := ledger.DeleteGroupCaps(ctx, []string{fileLinkGroup})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteGroupCaps = (%d, %v), want 1", deleted, err)
	}
}
