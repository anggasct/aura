package selfimprove

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type stubBenchmarkGatePort struct {
	hasActive  bool
	fixtureIDs []string
	result     BenchmarkGateResult
	calls      int
}

func (s *stubBenchmarkGatePort) HasActiveFixtures(_ context.Context, _ string) (hasActive bool, fixtureIDs []string, err error) {
	return s.hasActive, s.fixtureIDs, nil
}

func (s *stubBenchmarkGatePort) RunABGate(_ context.Context, _ *CandidateEvalRequest) (BenchmarkGateResult, error) {
	s.calls++
	return s.result, nil
}

func openBenchmarkGateTestModule(t *testing.T, gate BenchmarkGatePort) (*Module, *Proposal) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "selfimprove-bench.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	cfg := Default()
	cfg.Enabled = true
	cfg.BenchmarkGateEnabled = true
	mod, err := New(&Deps{
		DB:         db,
		Config:     &cfg,
		Now:        func() time.Time { return now },
		Benchmarks: gate,
	})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}

	artRaw := json.RawMessage(`{"name":"skill-a","instructions":"do x"}`)
	prop, err := mod.store.CreateProposal(t.Context(), &Proposal{
		Zone:            ZoneSkills,
		Kind:            KindSkillCreate,
		Origin:          OriginScheduled,
		TargetKey:       "skill-a",
		LimitationID:    "lim-42",
		Title:           "Test proposal",
		Rationale:       "Test benchmark gate",
		ArtifactJSON:    artRaw,
		ArtifactDigest:  SHA256Hex(artRaw),
		IdeaFingerprint: IdeaFingerprint(ZoneSkills, KindSkillCreate, "skill-a", "test"),
		Status:          StatusProving,
	}, "system", "loop", "seed proposal")
	if err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}
	return mod, prop
}

func TestRunCapabilityEvalGateBenchmarkRegressionAndBudget(t *testing.T) {
	t.Parallel()

	t.Run("blocks_promotion_on_benchmark_regression", func(t *testing.T) {
		gate := &stubBenchmarkGatePort{
			hasActive:  true,
			fixtureIDs: []string{"bmf_1"},
			result: BenchmarkGateResult{
				BaselineRunID:  "bmr_base",
				CandidateRunID: "bmr_cand",
				Verdict:        "fail",
				CostMicros:     1500,
				Summary: BenchmarkCompareSummary{
					ComparisonID:       "bmc_1",
					Verdict:            "fail",
					LoopRateDelta:      0.33,
					CacheHitRatioDelta: -0.25,
					Violations:         []string{"loop_rate_regressed", "cache_hit_ratio_regressed"},
				},
			},
		}
		mod, prop := openBenchmarkGateTestModule(t, gate)
		out := &proofOutcome{}
		err := mod.runCapabilityEvalGate(t.Context(), prop, &CandidateEvalRequest{ProposalID: prop.ID, Zone: prop.Zone}, prop.ArtifactJSON, out)
		if !fault.HasCode(err, ErrorCodeProofFailed) {
			t.Fatalf("regression err = %v, want %s", err, ErrorCodeProofFailed)
		}
		if gate.calls != 1 {
			t.Fatalf("gate.calls = %d, want 1", gate.calls)
		}
		stored, err := mod.store.GetProposal(t.Context(), prop.ID)
		if err != nil {
			t.Fatalf("GetProposal: %v", err)
		}
		var cmp EvalCompareSummary
		if err := json.Unmarshal(stored.EvalCompareJSON, &cmp); err != nil {
			t.Fatalf("unmarshal eval_compare_json: %v", err)
		}
		if cmp.Benchmark == nil || cmp.Benchmark.ComparisonID != "bmc_1" || len(cmp.Benchmark.Violations) != 2 {
			t.Fatalf("stored Benchmark summary = %+v", cmp.Benchmark)
		}
		if stored.CostMicros != 1500 {
			t.Fatalf("stored CostMicros = %d, want 1500", stored.CostMicros)
		}
	})

	t.Run("pauses_on_inconclusive_budget", func(t *testing.T) {
		gate := &stubBenchmarkGatePort{
			hasActive:  true,
			fixtureIDs: []string{"bmf_1"},
			result: BenchmarkGateResult{
				Verdict: "inconclusive_budget",
			},
		}
		mod, prop := openBenchmarkGateTestModule(t, gate)
		out := &proofOutcome{}
		err := mod.runCapabilityEvalGate(t.Context(), prop, &CandidateEvalRequest{ProposalID: prop.ID, Zone: prop.Zone}, prop.ArtifactJSON, out)
		if !fault.HasCode(err, ErrorCodeBudgetExceeded) {
			t.Fatalf("inconclusive_budget err = %v, want %s", err, ErrorCodeBudgetExceeded)
		}
	})

	t.Run("passes_and_records_benchmark_summary", func(t *testing.T) {
		gate := &stubBenchmarkGatePort{
			hasActive:  true,
			fixtureIDs: []string{"bmf_1"},
			result: BenchmarkGateResult{
				Verdict:    "pass",
				CostMicros: 900,
				Summary: BenchmarkCompareSummary{
					ComparisonID: "bmc_ok",
					Verdict:      "pass",
					PassAt1Delta: 0.25,
				},
			},
		}
		mod, prop := openBenchmarkGateTestModule(t, gate)
		out := &proofOutcome{}
		if err := mod.runCapabilityEvalGate(t.Context(), prop, &CandidateEvalRequest{ProposalID: prop.ID, Zone: prop.Zone}, prop.ArtifactJSON, out); err != nil {
			t.Fatalf("passing benchmark gate err = %v", err)
		}
		var cmp EvalCompareSummary
		if err := json.Unmarshal(out.Proposal.EvalCompareJSON, &cmp); err != nil {
			t.Fatalf("unmarshal eval_compare_json: %v", err)
		}
		if cmp.Benchmark == nil || cmp.Benchmark.Verdict != "pass" || cmp.Benchmark.ComparisonID != "bmc_ok" {
			t.Fatalf("unexpected Benchmark summary: %+v", cmp.Benchmark)
		}
	})
}
