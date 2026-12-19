package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const floatEpsilon = 1e-12

type CompareRequest struct {
	BaselineRunID      string
	CandidateRunID     string
	Targets            []string
	AllowSuiteMismatch bool
}

type MetricDelta struct {
	Baseline  float64 `json:"baseline"`
	Candidate float64 `json:"candidate"`
	Delta     float64 `json:"delta"`
}

type FixtureDiff struct {
	FixtureID      string  `json:"fixture_id"`
	BaselinePass1  float64 `json:"baseline_pass_at_1"`
	CandidatePass1 float64 `json:"candidate_pass_at_1"`
	DeltaPass1     float64 `json:"delta_pass_at_1"`
	Status         string  `json:"status"`
}

type GateViolation struct {
	Code      string  `json:"code"`
	FixtureID string  `json:"fixture_id,omitempty"`
	Detail    string  `json:"detail"`
	Observed  float64 `json:"observed,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
}

type CompareReport struct {
	ComparisonID      string          `json:"comparison_id"`
	BaselineRunID     string          `json:"baseline_run_id"`
	CandidateRunID    string          `json:"candidate_run_id"`
	SuiteDigest       string          `json:"suite_digest"`
	Verdict           string          `json:"verdict"`
	PassAt1           MetricDelta     `json:"pass_at_1"`
	PassAtK           MetricDelta     `json:"pass_at_k"`
	PassPowK          MetricDelta     `json:"pass_pow_k"`
	LoopRate          MetricDelta     `json:"loop_rate"`
	CacheHitRatio     MetricDelta     `json:"cache_hit_ratio"`
	MeanCostMicros    MetricDelta     `json:"mean_cost_micros"`
	CostIncreaseRatio float64         `json:"cost_increase_ratio"`
	FixtureDiffs      []FixtureDiff   `json:"fixture_diffs,omitempty"`
	Violations        []GateViolation `json:"violations,omitempty"`
	MissingTargets    []string        `json:"missing_targets,omitempty"`
}

func CompareRuns(ctx context.Context, store *SQLiteStore, policy GatePolicy, req *CompareRequest) (*CompareReport, error) {
	if store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "compare request must not be nil")
	}
	if err := policy.Validate(); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid gate policy", err)
	}

	baseRun, baseTrials, err := store.GetRun(ctx, req.BaselineRunID)
	if err != nil {
		return nil, err
	}
	candRun, candTrials, err := store.GetRun(ctx, req.CandidateRunID)
	if err != nil {
		return nil, err
	}
	if !req.AllowSuiteMismatch && baseRun.SuiteDigest != candRun.SuiteDigest {
		return nil, errorf(ErrorCodeInvalidArgument, "baseline and candidate runs have mismatched suite_digest")
	}

	var candVariant VariantConfig
	_ = json.Unmarshal(candRun.VariantJSON, &candVariant)
	cachingExplicitlyDisabled := candVariant.PromptCachingEnabled != nil && !*candVariant.PromptCachingEnabled

	costDelta := candRun.MeanCostMicros - baseRun.MeanCostMicros
	costIncreaseRatio := 0.0
	if baseRun.MeanCostMicros > 0 && costDelta > 0 {
		costIncreaseRatio = float64(costDelta) / float64(baseRun.MeanCostMicros)
	}

	report := CompareReport{
		BaselineRunID:  baseRun.ID,
		CandidateRunID: candRun.ID,
		SuiteDigest:    candRun.SuiteDigest,
		PassAt1: MetricDelta{
			Baseline:  baseRun.PassAt1,
			Candidate: candRun.PassAt1,
			Delta:     candRun.PassAt1 - baseRun.PassAt1,
		},
		PassAtK: MetricDelta{
			Baseline:  baseRun.PassAtK,
			Candidate: candRun.PassAtK,
			Delta:     candRun.PassAtK - baseRun.PassAtK,
		},
		PassPowK: MetricDelta{
			Baseline:  baseRun.PassPowK,
			Candidate: candRun.PassPowK,
			Delta:     candRun.PassPowK - baseRun.PassPowK,
		},
		LoopRate: MetricDelta{
			Baseline:  baseRun.LoopRate,
			Candidate: candRun.LoopRate,
			Delta:     candRun.LoopRate - baseRun.LoopRate,
		},
		CacheHitRatio: MetricDelta{
			Baseline:  baseRun.CacheHitRatio,
			Candidate: candRun.CacheHitRatio,
			Delta:     candRun.CacheHitRatio - baseRun.CacheHitRatio,
		},
		MeanCostMicros: MetricDelta{
			Baseline:  float64(baseRun.MeanCostMicros),
			Candidate: float64(candRun.MeanCostMicros),
			Delta:     float64(costDelta),
		},
		CostIncreaseRatio: costIncreaseRatio,
	}

	if candRun.Status == RunStatusBudgetExhausted || candRun.TrialsSkipped > 0 {
		report.Verdict = VerdictInconclusiveBudget
		report.Violations = append(report.Violations, GateViolation{
			Code:   "budget_exhausted",
			Detail: fmt.Sprintf("candidate run status=%s trials_skipped=%d", candRun.Status, candRun.TrialsSkipped),
		})
	} else {
		baseByFixture := fixturePassAt1Map(baseTrials)
		candByFixture := fixturePassAt1Map(candTrials)

		baseFixtureIDs := make([]string, 0, len(baseByFixture))
		for fid := range baseByFixture {
			baseFixtureIDs = append(baseFixtureIDs, fid)
		}
		slices.Sort(baseFixtureIDs)

		for _, fid := range baseFixtureIDs {
			bPass := baseByFixture[fid]
			cPass, ok := candByFixture[fid]
			if !ok {
				report.Violations = append(report.Violations, GateViolation{
					Code:      "missing_in_candidate",
					FixtureID: fid,
					Detail:    fmt.Sprintf("fixture %s present in baseline but missing in candidate", fid),
				})
				report.FixtureDiffs = append(report.FixtureDiffs, FixtureDiff{
					FixtureID:      fid,
					BaselinePass1:  bPass,
					CandidatePass1: 0,
					DeltaPass1:     -bPass,
					Status:         "missing",
				})
				continue
			}
			drop := bPass - cPass
			status := "unchanged"
			if drop > policy.MaxPassAt1Drop+floatEpsilon {
				status = "regressed"
				report.Violations = append(report.Violations, GateViolation{
					Code:      "pass_at_1_regressed",
					FixtureID: fid,
					Detail:    fmt.Sprintf("fixture %s pass@1 dropped by %.3f (max %.3f)", fid, drop, policy.MaxPassAt1Drop),
					Observed:  drop,
					Threshold: policy.MaxPassAt1Drop,
				})
			} else if cPass-bPass > floatEpsilon {
				status = "improved"
			}
			report.FixtureDiffs = append(report.FixtureDiffs, FixtureDiff{
				FixtureID:      fid,
				BaselinePass1:  bPass,
				CandidatePass1: cPass,
				DeltaPass1:     cPass - bPass,
				Status:         status,
			})
		}

		if drop := baseRun.PassAt1 - candRun.PassAt1; drop > policy.MaxPassAt1Drop+floatEpsilon {
			report.Violations = append(report.Violations, GateViolation{
				Code:      "run_pass_at_1_regressed",
				Detail:    fmt.Sprintf("run pass@1 dropped by %.3f (max %.3f)", drop, policy.MaxPassAt1Drop),
				Observed:  drop,
				Threshold: policy.MaxPassAt1Drop,
			})
		}
		if drop := baseRun.PassPowK - candRun.PassPowK; drop > policy.MaxPassPowKDrop+floatEpsilon {
			report.Violations = append(report.Violations, GateViolation{
				Code:      "run_pass_pow_k_regressed",
				Detail:    fmt.Sprintf("run pass^k dropped by %.3f (max %.3f)", drop, policy.MaxPassPowKDrop),
				Observed:  drop,
				Threshold: policy.MaxPassPowKDrop,
			})
		}
		if inc := candRun.LoopRate - baseRun.LoopRate; inc > policy.MaxLoopRateIncrease+floatEpsilon {
			report.Violations = append(report.Violations, GateViolation{
				Code:      "loop_rate_regressed",
				Detail:    fmt.Sprintf("loop rate increased by %.3f (max %.3f)", inc, policy.MaxLoopRateIncrease),
				Observed:  inc,
				Threshold: policy.MaxLoopRateIncrease,
			})
		}
		if baseRun.PromptTokensTotal > 0 && !cachingExplicitlyDisabled {
			if drop := baseRun.CacheHitRatio - candRun.CacheHitRatio; drop > policy.MaxCacheHitRatioDrop+floatEpsilon {
				report.Violations = append(report.Violations, GateViolation{
					Code:      "cache_hit_ratio_regressed",
					Detail:    fmt.Sprintf("cache hit ratio dropped by %.3f (max %.3f)", drop, policy.MaxCacheHitRatioDrop),
					Observed:  drop,
					Threshold: policy.MaxCacheHitRatioDrop,
				})
			}
		}
		if baseRun.MeanCostMicros > 0 && costDelta >= policy.MinCostDeltaMicros && costIncreaseRatio > policy.MaxCostIncreaseRatio+floatEpsilon {
			report.Violations = append(report.Violations, GateViolation{
				Code:      "cost_regressed",
				Detail:    fmt.Sprintf("mean cost increased by %.1f%% (max %.1f%%)", costIncreaseRatio*100, policy.MaxCostIncreaseRatio*100),
				Observed:  costIncreaseRatio,
				Threshold: policy.MaxCostIncreaseRatio,
			})
		}

		minTargetPass := policy.EffectiveMinTargetPassAt1(candRun.Mode)
		for _, targetRef := range req.Targets {
			targetRef = strings.TrimSpace(targetRef)
			if targetRef == "" {
				continue
			}
			targetID := targetRef
			if f, lookupErr := store.GetByIDOrSlug(ctx, targetRef); lookupErr == nil {
				targetID = f.ID
			}
			cPass, ok := candByFixture[targetID]
			if !ok || cPass+floatEpsilon < minTargetPass {
				report.MissingTargets = append(report.MissingTargets, targetRef)
				report.Violations = append(report.Violations, GateViolation{
					Code:      "missing_target",
					FixtureID: targetID,
					Detail:    fmt.Sprintf("target fixture %s pass@1 %.3f below required %.3f", targetRef, cPass, minTargetPass),
					Observed:  cPass,
					Threshold: minTargetPass,
				})
			}
		}

		if len(report.Violations) == 0 && len(report.MissingTargets) == 0 {
			report.Verdict = VerdictPass
		} else {
			report.Verdict = VerdictFail
		}
	}

	policyJSON, err := json.Marshal(policy)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "marshal gate policy", err)
	}
	summaryJSON, err := json.Marshal(report)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "marshal compare report", err)
	}
	rec := ABComparisonRecord{
		BaselineRunID:  baseRun.ID,
		CandidateRunID: candRun.ID,
		SuiteDigest:    report.SuiteDigest,
		GatePolicyJSON: policyJSON,
		Verdict:        report.Verdict,
		SummaryJSON:    summaryJSON,
	}
	if err := store.SaveComparison(ctx, &rec); err != nil {
		return nil, err
	}
	report.ComparisonID = rec.ID
	return &report, nil
}

func FormatRegressionDetail(report *CompareReport) string {
	if report == nil {
		return "benchmark regression detected"
	}
	codes := make([]string, 0, len(report.Violations))
	for i := range report.Violations {
		codes = append(codes, report.Violations[i].Code)
	}
	return fmt.Sprintf("benchmark gate verdict=%s violations=[%s]", report.Verdict, strings.Join(codes, ","))
}

func fixturePassAt1Map(trials []BenchmarkTrial) map[string]float64 {
	type count struct {
		n int
		c int
	}
	counts := make(map[string]*count)
	for i := range trials {
		fc, ok := counts[trials[i].FixtureID]
		if !ok {
			fc = &count{}
			counts[trials[i].FixtureID] = fc
		}
		fc.n++
		if trials[i].Passed {
			fc.c++
		}
	}
	out := make(map[string]float64, len(counts))
	for fid, fc := range counts {
		out[fid] = PassAtK(fc.n, fc.c, 1)
	}
	return out
}
