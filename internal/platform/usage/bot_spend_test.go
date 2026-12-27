package usage_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestBotDailySpendEnforcedAtomicallyAcross20ConcurrentChats(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "gpt-bot",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  200_000_000,
		MicrosPerMillionOutputTokens: 200_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Source:                       "config",
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:        prices,
		Currency:      "USD",
		Location:      jakarta,
		PrincipalCaps: map[string]int64{"public": 10},
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	scopeKey := usage.BotScopeKey("sales", now, jakarta)
	const capMicros = int64(2_000_000)

	var (
		wg         sync.WaitGroup
		succeeded  atomic.Int64
		refused    atomic.Int64
		unexpected atomic.Int64
	)
	start := make(chan struct{})
	for i := range 20 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			res, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
				InvocationID:             fmt.Sprintf("bot-chat-%02d", idx),
				Attempt:                  0,
				ModelDefinitionID:        "gpt-bot",
				AgentID:                  "sales",
				PrincipalID:              fmt.Sprintf("telegram:%d", 1000+idx),
				PrincipalClass:           "public",
				BudgetPool:               usage.PoolChat,
				ScopeKey:                 scopeKey,
				ScopeCapMicros:           capMicros,
				KnownInputTokens:         1000,
				RequestedMaxOutputTokens: 1000,
			})
			if err == nil && res != nil {
				succeeded.Add(1)
				return
			}
			if fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
				refused.Add(1)
				return
			}
			unexpected.Add(1)
			t.Errorf("chat %d unexpected err: %v", idx, err)
		}(i)
	}
	close(start)
	wg.Wait()

	if unexpected.Load() != 0 {
		t.Fatalf("unexpected errors: %d", unexpected.Load())
	}
	if succeeded.Load() != 5 {
		t.Fatalf("succeeded reservations = %d, want 5 (5 * 400k = 2_000_000 micros)", succeeded.Load())
	}
	if refused.Load() != 15 {
		t.Fatalf("refused reservations = %d, want 15", refused.Load())
	}

	st, err := ledger.ScopeStatus(t.Context(), scopeKey)
	if err != nil {
		t.Fatalf("ScopeStatus: %v", err)
	}
	if st.UsedMicros() > capMicros {
		t.Fatalf("scope used %d micros exceeded cap %d", st.UsedMicros(), capMicros)
	}
}

func TestBotUnpricedModelFallbackEnforcesAnswerCap(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   usage.NewPriceRegistry(),
		Currency: "USD",
		Location: time.UTC,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	scopeKey := usage.BotScopeKey("localbot", now, time.UTC)
	for i := range 5 {
		res, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
			InvocationID:         fmt.Sprintf("local-%d", i),
			ModelDefinitionID:    "ollama-unpriced",
			AgentID:              "localbot",
			PrincipalID:          "telegram:55",
			PrincipalClass:       "public",
			ScopeKey:             scopeKey,
			ScopeCapMicros:       2_000_000,
			ScopeUnpricedMaxRuns: 5,
			KnownInputTokens:     100,
		})
		if err != nil || res == nil {
			t.Fatalf("unpriced call %d = (%+v, %v), want success", i+1, res, err)
		}
	}

	_, err = ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:         "local-6",
		ModelDefinitionID:    "ollama-unpriced",
		AgentID:              "localbot",
		PrincipalID:          "telegram:55",
		PrincipalClass:       "public",
		ScopeKey:             scopeKey,
		ScopeCapMicros:       2_000_000,
		ScopeUnpricedMaxRuns: 5,
		KnownInputTokens:     100,
	})
	if !fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
		t.Fatalf("6th unpriced call err = %v, want %s", err, usage.ErrorCodeScopeBudgetExceeded)
	}
}

func TestAccountDailyCapRemainsAboveBotCap(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "gpt-bot",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000_000,
		MicrosPerMillionOutputTokens: 1_000_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Source:                       "config",
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:         prices,
		Currency:       "USD",
		DailyCapMicros: 500_000,
		Location:       time.UTC,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	_, err = ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "acct-limit-1",
		ModelDefinitionID:        "gpt-bot",
		AgentID:                  "sales",
		PrincipalID:              "telegram:77",
		PrincipalClass:           "public",
		ScopeKey:                 usage.BotScopeKey("sales", now, time.UTC),
		ScopeCapMicros:           2_000_000,
		KnownInputTokens:         600,
		RequestedMaxOutputTokens: 0,
	})
	if !fault.HasCode(err, usage.ErrorCodeBudgetExceeded) {
		t.Fatalf("err = %v, want account %s", err, usage.ErrorCodeBudgetExceeded)
	}
}
