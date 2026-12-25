package usage_test

import (
	"context"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type scopeFakeLLM struct {
	calls atomic.Int64
}

func (f *scopeFakeLLM) Name() string { return "scope-fake" }

func (f *scopeFakeLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		f.calls.Add(1)
		yield(&llm.LLMResponse{
			Content: llm.NewContentFromText("ok", llm.RoleModel),
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     10,
				CandidatesTokenCount: 10,
				TotalTokenCount:      20,
			},
			TurnComplete: true,
		}, nil)
	}
}

func openScopeLedger(t *testing.T, now time.Time) *usage.Ledger {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1000000000,
		MicrosPerMillionOutputTokens: 1000000000,
		MaxReservationRate:           100,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("put price: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:         prices,
		Currency:       "USD",
		ReservationTTL: time.Minute,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	return ledger
}

func TestScopeCapAtomicConcurrencyExpiredAndDisable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ledger := openScopeLedger(t, now)

	if err := ledger.SetScopeCap(ctx, "", 1000); !fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
		t.Fatalf("empty scope key err = %v, want invalid_argument", err)
	}
	if err := ledger.SetScopeCap(ctx, "goal:zero", 0); !fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
		t.Fatalf("zero scope cap err = %v, want invalid_argument", err)
	}
	if err := ledger.SetScopeCap(ctx, "goal:neg", -10); !fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
		t.Fatalf("negative scope cap err = %v, want invalid_argument", err)
	}

	const capMicros = int64(60_000)
	if err := ledger.SetScopeCap(ctx, "goal:g1", capMicros); err != nil {
		t.Fatalf("SetScopeCap: %v", err)
	}

	var succeeded atomic.Int64
	var exceeded atomic.Int64
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := ledger.Reserve(ctx, &usage.ReserveRequest{
				InvocationID:             fmt.Sprintf("inv-%d", idx),
				Attempt:                  1,
				ModelDefinitionID:        "primary",
				BudgetPool:               usage.PoolProactive,
				ScopeKey:                 "goal:g1",
				KnownInputTokens:         10,
				RequestedMaxOutputTokens: 10,
			})
			if err == nil {
				succeeded.Add(1)
				return
			}
			if fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
				exceeded.Add(1)
				return
			}
			t.Errorf("unexpected error on goroutine %d: %v", idx, err)
		}(i)
	}
	wg.Wait()

	if succeeded.Load() != 3 || exceeded.Load() != 5 {
		t.Fatalf("concurrent reservations: succeeded=%d exceeded=%d, want 3 and 5", succeeded.Load(), exceeded.Load())
	}
	st, err := ledger.ScopeStatus(ctx, "goal:g1")
	if err != nil {
		t.Fatalf("ScopeStatus: %v", err)
	}
	if !st.HasCap || !st.Enabled || st.UsedMicros() != 60_000 || *st.RemainingMicros() != 0 {
		t.Fatalf("ScopeStatus = %+v, want used=60000 rem=0", st)
	}

	db := sqlitetest.OpenMigrated(t, usage.Schema())
	clock := now
	prices := usage.NewPriceRegistry()
	_ = prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1000000000,
		MicrosPerMillionOutputTokens: 1000000000,
		MaxReservationRate:           100,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	expLedger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:         prices,
		Currency:       "USD",
		ReservationTTL: time.Minute,
		Now:            func() time.Time { return clock },
	})
	if err != nil {
		t.Fatalf("NewLedger exp: %v", err)
	}
	if err := expLedger.SetScopeCap(ctx, "goal:exp", 25_000); err != nil {
		t.Fatalf("SetScopeCap exp: %v", err)
	}
	if _, err := expLedger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "exp-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		ScopeKey:                 "goal:exp",
		KnownInputTokens:         10,
		RequestedMaxOutputTokens: 10,
	}); err != nil {
		t.Fatalf("Reserve exp-1: %v", err)
	}
	clock = clock.Add(2 * time.Minute)
	if n, err := expLedger.ExpireStale(ctx); err != nil || n != 1 {
		t.Fatalf("ExpireStale = %d (%v), want 1", n, err)
	}
	if _, err := expLedger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "exp-2",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		ScopeKey:                 "goal:exp",
		KnownInputTokens:         10,
		RequestedMaxOutputTokens: 10,
	}); !fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
		t.Fatalf("expired reservation must still count against scope cap; got err=%v", err)
	}

	if err := ledger.DisableScopeCap(ctx, "goal:g1"); err != nil {
		t.Fatalf("DisableScopeCap: %v", err)
	}
	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "after-disable",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		ScopeKey:                 "goal:g1",
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 1,
	}); !fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
		t.Fatalf("disabled scope must reject reserve; got err=%v", err)
	}
}

func TestBudgetedContextAttributionOverrideAndStrictScopeEstimation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ledger := openScopeLedger(t, now)

	if err := ledger.SetScopeCap(ctx, "goal:ctx1", 50_000); err != nil {
		t.Fatalf("SetScopeCap: %v", err)
	}
	inner := &scopeFakeLLM{}
	budgeted, err := usage.NewBudgeted(inner, ledger, "primary", &usage.Attribution{
		BudgetPool: usage.PoolChat,
	}, nil)
	if err != nil {
		t.Fatalf("NewBudgeted: %v", err)
	}

	scopedCtx := usage.WithAttribution(ctx, &usage.Attribution{
		BudgetPool: usage.PoolProactive,
		ScopeKey:   "goal:ctx1",
	})
	req := &llm.LLMRequest{
		Config:   &llm.GenerateContentConfig{MaxOutputTokens: 10},
		Contents: []*llm.Content{llm.NewContentFromText("hello world", llm.RoleUser)},
	}
	for _, genErr := range budgeted.GenerateContent(scopedCtx, req, false) {
		if genErr != nil {
			t.Fatalf("GenerateContent: %v", genErr)
		}
	}
	st, err := ledger.ScopeStatus(ctx, "goal:ctx1")
	if err != nil {
		t.Fatalf("ScopeStatus: %v", err)
	}
	if st.SettledMicros != 20_000 {
		t.Fatalf("SettledMicros = %d, want 20000", st.SettledMicros)
	}
	proSt, err := ledger.PoolStatus(ctx, usage.PoolProactive)
	if err != nil || proSt.DaySettledMicros != 20_000 {
		t.Fatalf("PoolProactive not charged via context attribution: %+v (%v)", proSt, err)
	}

	uncountableReq := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{MaxOutputTokens: 10},
		Contents: []*llm.Content{{
			Role:  llm.RoleUser,
			Parts: []*llm.Part{{FileData: &llm.FileData{FileURI: "gs://bucket/blob", MIMEType: "application/pdf"}}},
		}},
	}
	var gotErr error
	for _, genErr := range budgeted.GenerateContent(scopedCtx, uncountableReq, false) {
		if genErr != nil {
			gotErr = genErr
		}
	}
	if gotErr == nil {
		t.Fatal("expected strict token estimation failure when only scope cap is active")
	}
}
