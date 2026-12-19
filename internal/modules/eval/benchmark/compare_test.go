package benchmark

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func seedRun(t *testing.T, store *SQLiteStore, run BenchmarkRun, trials []BenchmarkTrial) BenchmarkRun {
	t.Helper()
	if err := store.SaveRun(t.Context(), &run, trials); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	return run
}

func TestCompareRunsAllGateDimensions(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
	store, err := NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	canon := sampleCanonicalFixture(t, "test compare")
	fix, err := store.CreateActive(t.Context(), &CapturedFixtureInput{
		Slug:          "cmp-fixture",
		Title:         "Compare fixture",
		Category:      CategoryRegression,
		AgentID:       "main",
		Origin:        OriginOwner,
		FixtureJSON:   canon,
		ContentDigest: ContentDigest(CategoryRegression, "main", canon),
		Surface:       "cli",
	})
	if err != nil {
		t.Fatalf("CreateActive: %v", err)
	}
	suiteDigest := SuiteDigest([]Fixture{fix})
	_, baseJSON, baseDigest, _ := CanonicalizeVariant(&VariantConfig{Name: "base"})
	_, candJSON, candDigest, _ := CanonicalizeVariant(&VariantConfig{Name: "cand"})

	makeBase := func() BenchmarkRun {
		return seedRun(t, store, BenchmarkRun{
			AgentID:           "main",
			Mode:              ModeLiveAB,
			Status:            RunStatusPassed,
			SuiteDigest:       suiteDigest,
			VariantName:       "base",
			VariantJSON:       baseJSON,
			VariantDigest:     baseDigest,
			FixturesTotal:     1,
			TrialsPerFixture:  3,
			KValue:            3,
			TrialsCompleted:   3,
			TrialsPassed:      3,
			PassAt1:           1.0,
			PassAtK:           1.0,
			PassPowK:          1.0,
			LoopRate:          0.0,
			CacheHitRatio:     0.80,
			PromptTokensTotal: 3000,
			CachedTokensTotal: 2400,
			MeanCostMicros:    2000,
			TotalCostMicros:   6000,
		}, []BenchmarkTrial{
			{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 2000},
			{FixtureID: fix.ID, TrialIndex: 2, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 2000},
			{FixtureID: fix.ID, TrialIndex: 3, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 2000},
		})
	}

	base := makeBase()

	t.Run("rejects_suite_mismatch", func(t *testing.T) {
		other := seedRun(t, store, BenchmarkRun{
			AgentID:          "main",
			Mode:             ModeLiveAB,
			Status:           RunStatusPassed,
			SuiteDigest:      "0000000000000000000000000000000000000000000000000000000000000000",
			VariantName:      "cand",
			VariantJSON:      candJSON,
			VariantDigest:    candDigest,
			FixturesTotal:    1,
			TrialsPerFixture: 1,
			KValue:           1,
			TrialsCompleted:  1,
			TrialsPassed:     1,
			PassAt1:          1.0,
			PassAtK:          1.0,
			PassPowK:         1.0,
		}, []BenchmarkTrial{
			{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0},
		})
		if _, err := CompareRuns(t.Context(), store, DefaultGatePolicy(), &CompareRequest{
			BaselineRunID:  base.ID,
			CandidateRunID: other.ID,
		}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("suite mismatch err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
	})

	t.Run("detects_loop_cache_cost_and_pass_regressions", func(t *testing.T) {
		cand := seedRun(t, store, BenchmarkRun{
			AgentID:           "main",
			Mode:              ModeLiveAB,
			Status:            RunStatusFailed,
			SuiteDigest:       suiteDigest,
			VariantName:       "cand",
			VariantJSON:       candJSON,
			VariantDigest:     candDigest,
			FixturesTotal:     1,
			TrialsPerFixture:  3,
			KValue:            3,
			TrialsCompleted:   3,
			TrialsPassed:      2,
			PassAt1:           2.0 / 3.0,
			PassAtK:           1.0,
			PassPowK:          8.0 / 27.0,
			LoopRate:          0.33,
			CacheHitRatio:     0.50,
			PromptTokensTotal: 3000,
			CachedTokensTotal: 1500,
			MeanCostMicros:    3000,
			TotalCostMicros:   9000,
		}, []BenchmarkTrial{
			{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 3000},
			{FixtureID: fix.ID, TrialIndex: 2, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 3000},
			{FixtureID: fix.ID, TrialIndex: 3, FixtureDigest: fix.ContentDigest, Passed: false, Score: 0.0, LoopTriggered: true, LoopInterventions: 1, CostMicros: 3000},
		})

		rep, err := CompareRuns(t.Context(), store, DefaultGatePolicy(), &CompareRequest{
			BaselineRunID:  base.ID,
			CandidateRunID: cand.ID,
			Targets:        []string{fix.Slug},
		})
		if err != nil {
			t.Fatalf("CompareRuns: %v", err)
		}
		if rep.Verdict != VerdictFail {
			t.Fatalf("verdict = %s, want fail", rep.Verdict)
		}
		if rep.ComparisonID == "" {
			t.Fatal("expected persisted comparison_id")
		}
		gotCodes := map[string]bool{}
		for _, v := range rep.Violations {
			gotCodes[v.Code] = true
		}
		for _, want := range []string{"pass_at_1_regressed", "run_pass_at_1_regressed", "run_pass_pow_k_regressed", "loop_rate_regressed", "cache_hit_ratio_regressed", "cost_regressed"} {
			if !gotCodes[want] {
				t.Errorf("missing expected violation %q (got=%v)", want, gotCodes)
			}
		}
	})

	t.Run("ignores_cost_increase_below_min_delta_floor", func(t *testing.T) {
		lowBase := seedRun(t, store, BenchmarkRun{
			AgentID:          "main",
			Mode:             ModeLiveAB,
			Status:           RunStatusPassed,
			SuiteDigest:      suiteDigest,
			VariantName:      "base",
			VariantJSON:      baseJSON,
			VariantDigest:    baseDigest,
			FixturesTotal:    1,
			TrialsPerFixture: 1,
			KValue:           1,
			TrialsCompleted:  1,
			TrialsPassed:     1,
			PassAt1:          1.0,
			PassAtK:          1.0,
			PassPowK:         1.0,
			MeanCostMicros:   100,
			TotalCostMicros:  100,
		}, []BenchmarkTrial{{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 100}})

		lowCand := seedRun(t, store, BenchmarkRun{
			AgentID:          "main",
			Mode:             ModeLiveAB,
			Status:           RunStatusPassed,
			SuiteDigest:      suiteDigest,
			VariantName:      "cand",
			VariantJSON:      candJSON,
			VariantDigest:    candDigest,
			FixturesTotal:    1,
			TrialsPerFixture: 1,
			KValue:           1,
			TrialsCompleted:  1,
			TrialsPassed:     1,
			PassAt1:          1.0,
			PassAtK:          1.0,
			PassPowK:         1.0,
			MeanCostMicros:   300,
			TotalCostMicros:  300,
		}, []BenchmarkTrial{{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0, CostMicros: 300}})

		rep, err := CompareRuns(t.Context(), store, DefaultGatePolicy(), &CompareRequest{
			BaselineRunID:  lowBase.ID,
			CandidateRunID: lowCand.ID,
		})
		if err != nil {
			t.Fatalf("CompareRuns: %v", err)
		}
		if rep.Verdict != VerdictPass {
			t.Fatalf("verdict = %s, want pass when cost delta 200 < MinCostDeltaMicros 500 (violations=%+v)", rep.Verdict, rep.Violations)
		}
	})
}
