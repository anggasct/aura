package usage_test

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/usage"
)

func openUsageDB(t *testing.T) *usage.Ledger {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "usage.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	history, err := sqlite.History(usage.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:  "image_gen:img-cloud:high:1024x1024",
		Currency:           "USD",
		MicrosPerImage:     80000,
		MaxReservationRate: 100,
		EffectiveFrom:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Put high price: %v", err)
	}
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:  "img-cloud",
		Currency:           "USD",
		MicrosPerImage:     40000,
		MaxReservationRate: 100,
		EffectiveFrom:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Put base price: %v", err)
	}
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:  "img-expensive",
		Currency:           "USD",
		MicrosPerImage:     300000,
		MaxReservationRate: 100,
		EffectiveFrom:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Put expensive price: %v", err)
	}
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:  "img-local",
		Currency:           "USD",
		MicrosPerImage:     0,
		Source:             "operator_local",
		MaxReservationRate: 100,
		EffectiveFrom:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Put local price: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:           prices,
		Currency:         "USD",
		DailyCapMicros:   1000000,
		MonthlyCapMicros: 5000000,
		Pools: &usage.PoolCaps{
			ImageGenDailyMicros:       200000,
			ImageGenMonthlyMicros:     1000000,
			ImageGenDailyCount:        6,
			ImageGenMaxMicrosPerImage: 250000,
			ImageGenMaxPerRequest:     4,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	return ledger
}

func TestImageGenPoolBudgetCapsAndPricing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ledger := openUsageDB(t)

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-unknown",
		Attempt:           1,
		ModelDefinitionID: "img-unpriced",
		BudgetPool:        usage.PoolImageGen,
		EstimatedImages:   1,
	}); !fault.HasCode(err, usage.ErrorCodePriceNotFound) {
		t.Fatalf("unpriced model err = %v, want %s", err, usage.ErrorCodePriceNotFound)
	}

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-too-many",
		Attempt:           1,
		ModelDefinitionID: "img-cloud",
		BudgetPool:        usage.PoolImageGen,
		EstimatedImages:   5,
	}); !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("per-request cap err = %v, want %s", err, usage.ErrorCodePoolBudgetExceeded)
	}

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-too-expensive",
		Attempt:           1,
		ModelDefinitionID: "img-expensive",
		BudgetPool:        usage.PoolImageGen,
		EstimatedImages:   1,
	}); !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("per-image cap err = %v, want %s", err, usage.ErrorCodePoolBudgetExceeded)
	}

	resHigh, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-high",
		Attempt:           1,
		ModelDefinitionID: "img-cloud",
		BudgetPool:        usage.PoolImageGen,
		EstimatedImages:   2,
		ImageQuality:      "high",
		ImageSize:         "1024x1024",
	})
	if err != nil {
		t.Fatalf("Reserve high: %v", err)
	}
	if resHigh.ReservedCostMicros != 160000 || resHigh.ReservedImages != 2 {
		t.Fatalf("reserved = (%d micros, %d images), want (160000, 2)", resHigh.ReservedCostMicros, resHigh.ReservedImages)
	}

	settle1, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID:   resHigh.ID,
		ProviderUsageID: "prov-1",
		ImageQuality:    "high",
		ImageSize:       "1024x1024",
		Usage:           usage.Usage{GeneratedImages: 1},
	})
	if err != nil {
		t.Fatalf("Settle partial: %v", err)
	}
	if settle1.CostMicros != 80000 {
		t.Fatalf("partial settle cost = %d, want 80000", settle1.CostMicros)
	}
	settle2, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID:   resHigh.ID,
		ProviderUsageID: "prov-1",
		ImageQuality:    "high",
		ImageSize:       "1024x1024",
		Usage:           usage.Usage{GeneratedImages: 1},
	})
	if err != nil || settle2.ID != settle1.ID {
		t.Fatalf("idempotent settle = (%+v, %v), want same ID %q", settle2, err, settle1.ID)
	}

	resLocal, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-local",
		Attempt:           1,
		ModelDefinitionID: "img-local",
		BudgetPool:        usage.PoolImageGen,
		EstimatedImages:   2,
	})
	if err != nil {
		t.Fatalf("Reserve local: %v", err)
	}
	if resLocal.ReservedCostMicros != 0 {
		t.Fatalf("local reserved cost = %d, want 0", resLocal.ReservedCostMicros)
	}
	if err := ledger.Release(ctx, resLocal.ID); err != nil {
		t.Fatalf("Release local: %v", err)
	}
}

func TestImageGenPoolConcurrentReserveCannotExceedCaps(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ledger := openUsageDB(t)

	const workers = 12
	var succeeded atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			_, err := ledger.Reserve(ctx, &usage.ReserveRequest{
				InvocationID:      fmt.Sprintf("conc-%d", idx),
				Attempt:           1,
				ModelDefinitionID: "img-cloud",
				BudgetPool:        usage.PoolImageGen,
				EstimatedImages:   1,
			})
			if err == nil {
				succeeded.Add(1)
			}
		}(i)
	}
	wg.Wait()

	if got := succeeded.Load(); got != 5 {
		t.Fatalf("concurrent reservations succeeded = %d, want 5 (daily cap 200000 / 40000 per image)", got)
	}
}

func TestImageGenPoolWorstCaseCandidateReserveAndUsageJSONMerge(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ledger := openUsageDB(t)

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:                "inv-fallback-unpriced",
		Attempt:                     1,
		ModelDefinitionID:           "img-local",
		CandidateModelDefinitionIDs: []string{"img-local", "img-unpriced"},
		BudgetPool:                  usage.PoolImageGen,
		EstimatedImages:             1,
	}); !fault.HasCode(err, usage.ErrorCodePriceNotFound) {
		t.Fatalf("unpriced fallback candidate err = %v, want %s", err, usage.ErrorCodePriceNotFound)
	}

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:                "inv-fallback-expensive",
		Attempt:                     1,
		ModelDefinitionID:           "img-local",
		CandidateModelDefinitionIDs: []string{"img-local", "img-expensive"},
		BudgetPool:                  usage.PoolImageGen,
		EstimatedImages:             1,
	}); !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("over-cap fallback candidate err = %v, want %s", err, usage.ErrorCodePoolBudgetExceeded)
	}

	res, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:                "inv-fallback-worst-case",
		Attempt:                     1,
		ModelDefinitionID:           "img-local",
		CandidateModelDefinitionIDs: []string{"img-local", "img-cloud"},
		BudgetPool:                  usage.PoolImageGen,
		EstimatedImages:             2,
	})
	if err != nil {
		t.Fatalf("Reserve worst-case: %v", err)
	}
	if res.ReservedCostMicros != 80000 {
		t.Fatalf("worst-case reserved = %d, want 80000", res.ReservedCostMicros)
	}

	if _, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID:           res.ID,
		ProviderUsageID:         "prov-json-1",
		ActualModelDefinitionID: "img-local",
		Usage:                   usage.Usage{GeneratedImages: 1},
		UsageJSON:               []byte(`{"total_tokens":42}`),
	}); err != nil {
		t.Fatalf("Settle with provider UsageJSON: %v", err)
	}

	res2, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:      "inv-count-check",
		Attempt:           1,
		ModelDefinitionID: "img-local",
		BudgetPool:        usage.PoolImageGen,
		EstimatedImages:   4,
	})
	if err != nil {
		t.Fatalf("Reserve after partial settle should see 1 used image (not 2): %v", err)
	}
	if err := ledger.Release(ctx, res2.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
}
