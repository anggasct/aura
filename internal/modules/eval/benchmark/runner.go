package benchmark

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/eval"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const replaySessionID = "benchmark-replay-session"

type TrialExecutionInput struct {
	Mode       string
	AgentID    string
	Fixture    *Fixture
	Spec       *FixtureSpec
	Variant    *VariantConfig
	TrialIndex int
	DB         *sql.DB
	SessionID  string
	ToolExec   *RecordedToolExecutor
}

type TrialExecutionResult struct {
	Outcome           string
	Events            []turn.Event
	AssistantReply    string
	LoopInterventions int
	CostMicros        int64
	ModelDefinitionID string
}

type VariantExecutorFactory interface {
	ExecuteTrial(ctx context.Context, in *TrialExecutionInput) (TrialExecutionResult, error)
}

type RubricJudge func(ctx context.Context, prompt string) (string, int64, error)

type MetricsRecorder interface {
	RecordBenchmarkRun(ctx context.Context, mode, status string)
	RecordBenchmarkTrial(ctx context.Context, mode, outcome string, loopTriggered bool)
	RecordBenchmarkABVerdict(ctx context.Context, verdict, surface string)
	RecordBenchmarkCost(ctx context.Context, mode string, costMicros int64)
	RecordBenchmarkCacheHitRatio(ctx context.Context, mode string, ratio float64)
}

type RunnerDeps struct {
	Store          *SQLiteStore
	Config         Config
	VariantFactory VariantExecutorFactory
	Prices         CostPricer
	Judge          RubricJudge
	LoopExtractor  LoopSignalExtractor
	Telemetry      MetricsRecorder
	Logger         *slog.Logger
	Now            func() time.Time
}

type Runner struct {
	store          *SQLiteStore
	cfg            Config
	variantFactory VariantExecutorFactory
	prices         CostPricer
	judge          RubricJudge
	loopExtractor  LoopSignalExtractor
	telemetry      MetricsRecorder
	logger         *slog.Logger
	now            func() time.Time
}

func NewRunner(deps *RunnerDeps) (*Runner, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "runner requires a store")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	loopExtractor := deps.LoopExtractor
	if loopExtractor == nil {
		loopExtractor = DefaultLoopSignalExtractor
	}
	return &Runner{
		store:          deps.Store,
		cfg:            deps.Config.normalized(),
		variantFactory: deps.VariantFactory,
		prices:         deps.Prices,
		judge:          deps.Judge,
		loopExtractor:  loopExtractor,
		telemetry:      deps.Telemetry,
		logger:         logger,
		now:            now,
	}, nil
}

type RunRequest struct {
	Mode         string
	AgentID      string
	Category     string
	Fixtures     []string
	Label        string
	Variant      *VariantConfig
	Trials       int
	K            int
	BudgetMicros *int64
}

type RunReport struct {
	RunID                 string  `json:"run_id"`
	Status                string  `json:"status"`
	Mode                  string  `json:"mode"`
	SuiteDigest           string  `json:"suite_digest"`
	VariantName           string  `json:"variant_name"`
	VariantDigest         string  `json:"variant_digest"`
	FixturesTotal         int     `json:"fixtures_total"`
	TrialsPerFixture      int     `json:"trials_per_fixture"`
	KValue                int     `json:"k_value"`
	TrialsCompleted       int     `json:"trials_completed"`
	TrialsPassed          int     `json:"trials_passed"`
	TrialsSkipped         int     `json:"trials_skipped"`
	PassAt1               float64 `json:"pass_at_1"`
	PassAtK               float64 `json:"pass_at_k"`
	PassPowK              float64 `json:"pass_pow_k"`
	LoopRate              float64 `json:"loop_rate"`
	MeanLoopInterventions float64 `json:"mean_loop_interventions"`
	CacheHitRatio         float64 `json:"cache_hit_ratio"`
	PromptTokensTotal     int64   `json:"prompt_tokens_total"`
	CachedTokensTotal     int64   `json:"cached_tokens_total"`
	OutputTokensTotal     int64   `json:"output_tokens_total"`
	ThinkingTokensTotal   int64   `json:"thinking_tokens_total"`
	MeanCostMicros        int64   `json:"mean_cost_micros"`
	TotalCostMicros       int64   `json:"total_cost_micros"`
	BudgetMicros          int64   `json:"budget_micros"`
	P50DurationMS         int64   `json:"p50_duration_ms"`
	P95DurationMS         int64   `json:"p95_duration_ms"`
}

type RunABRequest struct {
	Mode             string
	AgentID          string
	Category         string
	Fixtures         []string
	Targets          []string
	Label            string
	BaselineVariant  *VariantConfig
	CandidateVariant *VariantConfig
	Trials           int
	K                int
	BudgetMicros     *int64
	Policy           *GatePolicy
	Surface          string
}

type ABRunReport struct {
	Baseline  RunReport     `json:"baseline"`
	Candidate RunReport     `json:"candidate"`
	Compare   CompareReport `json:"compare"`
}

func (r *Runner) Run(ctx context.Context, req *RunRequest) (*RunReport, error) {
	if req == nil {
		req = &RunRequest{}
	}
	params, err := r.normalizeRunParams(req.Mode, req.Trials, req.K, req.AgentID, req.BudgetMicros)
	if err != nil {
		return nil, err
	}
	mode, trialsN, kVal, agentID, budgetMicros := params.mode, params.trials, params.k, params.agentID, params.budgetMicros
	variantIn := req.Variant
	if variantIn == nil {
		variantIn = &VariantConfig{Name: "default"}
	}
	variant, variantJSON, variantDigest, err := CanonicalizeVariant(variantIn)
	if err != nil {
		return nil, err
	}
	fixtures, specs, err := r.selectFixtures(ctx, req.Category, req.Fixtures)
	if err != nil {
		return nil, err
	}
	suiteDigest := SuiteDigest(fixtures)

	totalPlanned := len(fixtures) * trialsN
	trials := make([]BenchmarkTrial, 0, totalPlanned)
	var spentMicros int64
	budgetExhausted := false
	completedSteps := 0

	for trialIdx := 1; trialIdx <= trialsN; trialIdx++ {
		if budgetExhausted {
			break
		}
		for fIdx := range fixtures {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if mode == ModeLiveAB && spentMicros >= budgetMicros {
				budgetExhausted = true
				break
			}
			tr, trialErr := r.executeOneTrial(ctx, mode, agentID, &fixtures[fIdx], &specs[fIdx], &variant, trialIdx)
			if trialErr != nil {
				return nil, trialErr
			}
			trials = append(trials, tr)
			spentMicros += tr.CostMicros
			completedSteps++
			operation.ReportProgress(ctx, operation.ProgressUpdate{
				Done:    completedSteps,
				Total:   totalPlanned,
				Message: fmt.Sprintf("benchmark %s trial %d/%d", variant.Name, completedSteps, totalPlanned),
			})
			if r.telemetry != nil {
				outcome := "fail"
				if tr.Passed {
					outcome = "pass"
				}
				r.telemetry.RecordBenchmarkTrial(ctx, mode, outcome, tr.LoopTriggered)
			}
		}
	}

	run := buildBenchmarkRun(req.Label, agentID, mode, suiteDigest, &variant, variantJSON, variantDigest, len(fixtures), trialsN, kVal, budgetMicros, totalPlanned, budgetExhausted, trials, r.now().UTC())
	if err := r.store.SaveRun(ctx, &run, trials); err != nil {
		return nil, err
	}
	r.recordRunTelemetry(ctx, &run)
	report := runReportFromRun(&run)
	return &report, nil
}

func (r *Runner) RunAB(ctx context.Context, req *RunABRequest) (*ABRunReport, error) {
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "ab run request must not be nil")
	}
	params, err := r.normalizeRunParams(req.Mode, req.Trials, req.K, req.AgentID, req.BudgetMicros)
	if err != nil {
		return nil, err
	}
	mode, trialsN, kVal, agentID, budgetMicros := params.mode, params.trials, params.k, params.agentID, params.budgetMicros
	baseIn := req.BaselineVariant
	if baseIn == nil {
		baseIn = &VariantConfig{Name: "baseline"}
	}
	candIn := req.CandidateVariant
	if candIn == nil {
		candIn = &VariantConfig{Name: "candidate"}
	}
	baseVariant, baseJSON, baseDigest, err := CanonicalizeVariant(baseIn)
	if err != nil {
		return nil, err
	}
	candVariant, candJSON, candDigest, err := CanonicalizeVariant(candIn)
	if err != nil {
		return nil, err
	}
	fixtures, specs, err := r.selectFixtures(ctx, req.Category, req.Fixtures)
	if err != nil {
		return nil, err
	}
	suiteDigest := SuiteDigest(fixtures)

	perArmPlanned := len(fixtures) * trialsN
	totalPlanned := perArmPlanned * 2
	baseTrials := make([]BenchmarkTrial, 0, perArmPlanned)
	candTrials := make([]BenchmarkTrial, 0, perArmPlanned)
	var spentMicros int64
	budgetExhausted := false
	completedSteps := 0

	for trialIdx := 1; trialIdx <= trialsN; trialIdx++ {
		if budgetExhausted {
			break
		}
		for fIdx := range fixtures {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if mode == ModeLiveAB && spentMicros >= budgetMicros {
				budgetExhausted = true
				break
			}
			baseTr, err := r.executeOneTrial(ctx, mode, agentID, &fixtures[fIdx], &specs[fIdx], &baseVariant, trialIdx)
			if err != nil {
				return nil, err
			}
			baseTrials = append(baseTrials, baseTr)
			spentMicros += baseTr.CostMicros
			completedSteps++
			operation.ReportProgress(ctx, operation.ProgressUpdate{
				Done:    completedSteps,
				Total:   totalPlanned,
				Message: fmt.Sprintf("benchmark A/B baseline %d/%d", completedSteps, totalPlanned),
			})
			if r.telemetry != nil {
				outcome := "fail"
				if baseTr.Passed {
					outcome = "pass"
				}
				r.telemetry.RecordBenchmarkTrial(ctx, mode, outcome, baseTr.LoopTriggered)
			}

			if mode == ModeLiveAB && spentMicros >= budgetMicros {
				budgetExhausted = true
				break
			}
			candTr, err := r.executeOneTrial(ctx, mode, agentID, &fixtures[fIdx], &specs[fIdx], &candVariant, trialIdx)
			if err != nil {
				return nil, err
			}
			candTrials = append(candTrials, candTr)
			spentMicros += candTr.CostMicros
			completedSteps++
			operation.ReportProgress(ctx, operation.ProgressUpdate{
				Done:    completedSteps,
				Total:   totalPlanned,
				Message: fmt.Sprintf("benchmark A/B candidate %d/%d", completedSteps, totalPlanned),
			})
			if r.telemetry != nil {
				outcome := "fail"
				if candTr.Passed {
					outcome = "pass"
				}
				r.telemetry.RecordBenchmarkTrial(ctx, mode, outcome, candTr.LoopTriggered)
			}
		}
	}

	now := r.now().UTC()
	baseLabel := req.Label
	if baseLabel != "" {
		baseLabel += ":baseline"
	}
	candLabel := req.Label
	if candLabel != "" {
		candLabel += ":candidate"
	}
	baseRun := buildBenchmarkRun(baseLabel, agentID, mode, suiteDigest, &baseVariant, baseJSON, baseDigest, len(fixtures), trialsN, kVal, budgetMicros, perArmPlanned, budgetExhausted && len(baseTrials) < perArmPlanned, baseTrials, now)
	candRun := buildBenchmarkRun(candLabel, agentID, mode, suiteDigest, &candVariant, candJSON, candDigest, len(fixtures), trialsN, kVal, budgetMicros, perArmPlanned, budgetExhausted && len(candTrials) < perArmPlanned, candTrials, now)

	if err := r.store.SaveRun(ctx, &baseRun, baseTrials); err != nil {
		return nil, err
	}
	if err := r.store.SaveRun(ctx, &candRun, candTrials); err != nil {
		return nil, err
	}
	r.recordRunTelemetry(ctx, &baseRun)
	r.recordRunTelemetry(ctx, &candRun)

	policy := r.cfg.Gate
	if req.Policy != nil {
		policy = *req.Policy
	}
	cmpReport, err := CompareRuns(ctx, r.store, policy, &CompareRequest{
		BaselineRunID:  baseRun.ID,
		CandidateRunID: candRun.ID,
		Targets:        req.Targets,
	})
	if err != nil {
		return nil, err
	}
	if r.telemetry != nil {
		surface := req.Surface
		if surface == "" {
			surface = "cli"
		}
		r.telemetry.RecordBenchmarkABVerdict(ctx, cmpReport.Verdict, surface)
	}
	return &ABRunReport{
		Baseline:  runReportFromRun(&baseRun),
		Candidate: runReportFromRun(&candRun),
		Compare:   *cmpReport,
	}, nil
}

type normalizedRunParams struct {
	mode         string
	trials       int
	k            int
	agentID      string
	budgetMicros int64
}

func (r *Runner) normalizeRunParams(mode string, trials, k int, agentID string, budget *int64) (normalizedRunParams, error) {
	normMode := strings.TrimSpace(mode)
	if normMode == "" {
		normMode = ModeOfflineReplay
	}
	if !IsValidMode(normMode) {
		return normalizedRunParams{}, errorf(ErrorCodeInvalidArgument, "unsupported mode %q", normMode)
	}
	normTrials := trials
	if normTrials == 0 {
		normTrials = r.cfg.DefaultTrials
	}
	if normTrials < MinTrials || normTrials > MaxTrials {
		return normalizedRunParams{}, errorf(ErrorCodeInvalidArgument, "trials must be between %d and %d", MinTrials, MaxTrials)
	}
	normK := k
	if normK == 0 {
		normK = 1
	}
	if normK < 1 || normK > normTrials {
		return normalizedRunParams{}, errorf(ErrorCodeInvalidArgument, "k must be between 1 and trials (%d)", normTrials)
	}
	normAgent := strings.TrimSpace(agentID)
	if normAgent == "" {
		normAgent = "main"
	}
	normBudget := r.cfg.DefaultBudgetMicros
	if budget != nil {
		if *budget < 0 || *budget > MaxBudgetMicros {
			return normalizedRunParams{}, errorf(ErrorCodeInvalidArgument, "budget_micros must be between 0 and %d", MaxBudgetMicros)
		}
		normBudget = *budget
	}
	return normalizedRunParams{
		mode:         normMode,
		trials:       normTrials,
		k:            normK,
		agentID:      normAgent,
		budgetMicros: normBudget,
	}, nil
}

func (r *Runner) selectFixtures(ctx context.Context, category string, requested []string) ([]Fixture, []FixtureSpec, error) {
	var selected []Fixture
	if len(requested) > 0 {
		seen := make(map[string]bool, len(requested))
		for _, idOrSlug := range requested {
			f, err := r.store.GetByIDOrSlug(ctx, idOrSlug)
			if err != nil {
				return nil, nil, err
			}
			if seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			selected = append(selected, f)
		}
	} else {
		list, err := r.store.List(ctx, &ListFilter{
			Status:   StatusActive,
			Category: category,
			Limit:    r.cfg.MaxFixturesPerRun,
		})
		if err != nil {
			return nil, nil, err
		}
		selected = list
	}
	if len(selected) == 0 {
		return nil, nil, errorf(ErrorCodeNotFound, "no benchmark fixtures selected")
	}
	if len(selected) > r.cfg.MaxFixturesPerRun {
		return nil, nil, errorf(ErrorCodeInvalidArgument, "selected %d fixtures, exceeding max_fixtures_per_run (%d)", len(selected), r.cfg.MaxFixturesPerRun)
	}

	specs := make([]FixtureSpec, len(selected))
	for i := range selected {
		var spec FixtureSpec
		if err := json.Unmarshal(selected[i].FixtureJSON, &spec); err != nil {
			return nil, nil, wrapError(ErrorCodeStorageFailed, "decode stored fixture_json", err)
		}
		specs[i] = spec
	}
	return selected, specs, nil
}

func (r *Runner) executeOneTrial(ctx context.Context, mode, agentID string, f *Fixture, spec *FixtureSpec, variant *VariantConfig, trialIndex int) (BenchmarkTrial, error) {
	start := time.Now()
	extraTools := collectModelToolNames(spec.RecordedModel)
	toolExec := NewRecordedToolExecutor(spec.RecordedTools, spec.ToolReplayPolicy, extraTools)

	var execRes TrialExecutionResult
	err := withIsolatedReplayDB(ctx, agentID, f, spec, func(db *sql.DB) error {
		in := &TrialExecutionInput{
			Mode:       mode,
			AgentID:    agentID,
			Fixture:    f,
			Spec:       spec,
			Variant:    variant,
			TrialIndex: trialIndex,
			DB:         db,
			SessionID:  replaySessionID,
			ToolExec:   toolExec,
		}
		if r.variantFactory != nil {
			res, runErr := r.variantFactory.ExecuteTrial(ctx, in)
			if runErr != nil {
				return runErr
			}
			execRes = res
			return nil
		}
		if mode == ModeLiveAB {
			return errorf(ErrorCodeRunFailed, "live_ab mode requires a configured variant executor factory")
		}
		res, runErr := executeDefaultOfflineReplay(ctx, in)
		if runErr != nil {
			return runErr
		}
		execRes = res
		return nil
	})
	if err != nil {
		return BenchmarkTrial{}, err
	}

	durationMS := time.Since(start).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}

	var pricer CostPricer
	if mode == ModeLiveAB {
		pricer = r.prices
	}
	modelDefID := execRes.ModelDefinitionID
	if modelDefID == "" && variant != nil {
		modelDefID = variant.ModelDefinitionID
	}
	metrics, err := ExtractTrialMetrics(execRes.Events, modelDefID, pricer, r.loopExtractor, r.now().UTC())
	if err != nil {
		return BenchmarkTrial{}, err
	}
	if execRes.LoopInterventions > metrics.LoopInterventions {
		metrics.LoopInterventions = execRes.LoopInterventions
		metrics.LoopTriggered = metrics.LoopInterventions > 0
	}
	if execRes.CostMicros > 0 && metrics.CostMicros == 0 {
		metrics.CostMicros = execRes.CostMicros
	}

	exp := spec.Expectation
	trace := eval.NewTrace(variant.Name, execRes.Outcome, execRes.Events)
	grade := eval.GradeTrace(trace, &eval.TraceExpectation{
		Profile:          variant.Name,
		Outcome:          exp.Outcome,
		RequiredKinds:    exp.RequiredKinds,
		ForbiddenKinds:   exp.ForbiddenKinds,
		RequiredSignals:  toEvalSignals(exp.RequiredSignals),
		ForbiddenSignals: toEvalSignals(exp.ForbiddenSignals),
		MinScore:         exp.MinScore,
	})

	passed := grade.Passed
	score := float64(grade.Score) / 100.0
	failureCode := ""
	if !passed {
		failureCode = "trace_grade_failed"
	}
	if exp.MaxLoopInterventions != nil && metrics.LoopInterventions > *exp.MaxLoopInterventions {
		passed = false
		failureCode = "max_loop_interventions_exceeded"
	}
	if exp.MaxToolCalls != nil && metrics.ToolCalls > *exp.MaxToolCalls {
		passed = false
		failureCode = "max_tool_calls_exceeded"
	}

	if passed && exp.Rubric != "" && mode == ModeLiveAB {
		if r.judge == nil {
			return BenchmarkTrial{}, errorf(ErrorCodeRunFailed, "rubric evaluation requires a judge in live_ab mode")
		}
		rubricMin := DefaultRubricMinScore
		if exp.RubricMinScore != nil {
			rubricMin = *exp.RubricMinScore
		}
		exchanges := []personaeval.Exchange{{
			User:      spec.TriggerTurn.Text,
			Assistant: execRes.AssistantReply,
		}}
		judgePrompt := personaeval.JudgePrompt(exp.Rubric, exchanges)
		rawJudgment, judgeCost, judgeErr := r.judge(ctx, judgePrompt)
		if judgeErr != nil {
			return BenchmarkTrial{}, judgeErr
		}
		metrics.CostMicros += judgeCost
		jScore, _, jOK := personaeval.ParseJudgment(rawJudgment)
		if !jOK {
			passed = false
			failureCode = "rubric_parse_failed"
			score = 0.0
		} else {
			score = jScore
			if jScore < rubricMin {
				passed = false
				failureCode = "rubric_failed"
			}
		}
	}

	traceDigest := computeTraceDigest(execRes.Events)

	return BenchmarkTrial{
		FixtureID:         f.ID,
		TrialIndex:        trialIndex,
		FixtureDigest:     f.ContentDigest,
		Passed:            passed,
		Score:             score,
		LoopTriggered:     metrics.LoopTriggered,
		LoopInterventions: metrics.LoopInterventions,
		PromptTokens:      metrics.PromptTokens,
		CachedTokens:      metrics.CachedTokens,
		OutputTokens:      metrics.OutputTokens,
		ThinkingTokens:    metrics.ThinkingTokens,
		ToolCalls:         metrics.ToolCalls,
		CostMicros:        metrics.CostMicros,
		DurationMS:        durationMS,
		FailureCode:       failureCode,
		TraceDigest:       traceDigest,
	}, nil
}

func toEvalSignals(in []TraceSignalSpec) []eval.TraceSignal {
	if len(in) == 0 {
		return nil
	}
	out := make([]eval.TraceSignal, len(in))
	for i := range in {
		out[i] = eval.TraceSignal{
			Kind:          in[i].Kind,
			PayloadFields: in[i].PayloadFields,
		}
	}
	return out
}

func executeDefaultOfflineReplay(ctx context.Context, in *TrialExecutionInput) (TrialExecutionResult, error) {
	sessions := turnstore.NewSessionService(in.DB)
	eventStore := turnstore.NewEventStore(in.DB)
	model := NewRecordedModel(in.Variant.Name, in.Spec.RecordedModel)
	turnID := fmt.Sprintf("bench-%s-t%d", in.Fixture.Slug, in.TrialIndex)

	var seq uint64
	if existing, listErr := sessions.ListEvents(ctx, in.SessionID, 0, 1000); listErr == nil && len(existing) > 0 {
		seq = existing[len(existing)-1].Sequence
	}

	collected := make([]turn.Event, 0, len(in.Spec.RecordedModel)*2+1)
	maxSteps := max(len(in.Spec.RecordedModel), 1)
	now := time.Now().UTC()

	replayCtx := auramodel.EnsureSessionID(ctx, cmp.Or(in.SessionID, "bg:benchmark:"+turnID))
	for step := range maxSteps {
		var resp *llm.LLMResponse
		for r, err := range model.GenerateContent(replayCtx, &llm.LLMRequest{}, false) {
			if err != nil {
				return TrialExecutionResult{}, wrapError(ErrorCodeRunFailed, "offline replay model step", err)
			}
			resp = r
		}
		if resp == nil {
			break
		}
		seq++
		ev, err := turnstore.RuntimeEventFromLLM(in.SessionID, turnID, &llm.Event{
			ID:          fmt.Sprintf("replay-m-%d", step+1),
			Author:      "assistant",
			Timestamp:   now,
			LLMResponse: *resp,
		})
		if err != nil {
			return TrialExecutionResult{}, wrapError(ErrorCodeRunFailed, "encode offline replay event", err)
		}
		ev.Sequence = seq
		if err := eventStore.Append(ctx, &ev); err != nil {
			return TrialExecutionResult{}, wrapError(ErrorCodeRunFailed, "persist offline replay event", err)
		}
		collected = append(collected, ev)

		var toolParts []*llm.Part
		if resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part == nil || part.FunctionCall == nil {
					continue
				}
				argsRaw, err := json.Marshal(part.FunctionCall.Args)
				if err != nil {
					return TrialExecutionResult{}, wrapError(ErrorCodeRunFailed, "marshal replay tool args", err)
				}
				outRaw, err := in.ToolExec.Execute(ctx, &ToolReplayRequest{
					ToolName:  part.FunctionCall.Name,
					Arguments: argsRaw,
				})
				if err != nil {
					return TrialExecutionResult{}, err
				}
				var outMap map[string]any
				if err := json.Unmarshal(outRaw, &outMap); err != nil {
					outMap = map[string]any{"output": string(outRaw)}
				}
				toolParts = append(toolParts, &llm.Part{
					FunctionResponse: &llm.FunctionResponse{
						ID:       part.FunctionCall.ID,
						Name:     part.FunctionCall.Name,
						Response: outMap,
					},
				})
			}
		}
		if len(toolParts) == 0 {
			break
		}
		seq++
		toolEv, err := turnstore.RuntimeEventFromLLM(in.SessionID, turnID, &llm.Event{
			ID:        fmt.Sprintf("replay-t-%d", step+1),
			Author:    "tool",
			Timestamp: now,
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role:  "user",
					Parts: toolParts,
				},
			},
		})
		if err != nil {
			return TrialExecutionResult{}, wrapError(ErrorCodeRunFailed, "encode offline replay tool event", err)
		}
		toolEv.Sequence = seq
		if err := eventStore.Append(ctx, &toolEv); err != nil {
			return TrialExecutionResult{}, wrapError(ErrorCodeRunFailed, "persist offline replay tool event", err)
		}
		collected = append(collected, toolEv)
	}

	return TrialExecutionResult{
		Outcome:        "completed",
		Events:         collected,
		AssistantReply: ExtractReplyFromEvents(collected),
	}, nil
}

func withIsolatedReplayDB(ctx context.Context, agentID string, f *Fixture, spec *FixtureSpec, fn func(db *sql.DB) error) error {
	dir, err := os.MkdirTemp("", "aura-benchmark-trial-")
	if err != nil {
		return wrapError(ErrorCodeStorageFailed, "create temp replay directory", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	db, err := sqlite.Open(ctx, filepath.Join(dir, "replay.db"), sqlite.Options{})
	if err != nil {
		return wrapError(ErrorCodeStorageFailed, "open temp replay db", err)
	}
	defer func() { _ = db.Close() }()

	migrations, err := sqlite.History(turnstore.Schema(), effect.Schema())
	if err != nil {
		return wrapError(ErrorCodeStorageFailed, "build temp replay migrations", err)
	}
	if err := sqlite.Migrate(ctx, db, migrations); err != nil {
		return wrapError(ErrorCodeStorageFailed, "migrate temp replay db", err)
	}
	now := time.Now().UTC()
	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        replaySessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   agentID,
		Origin:    spec.TriggerTurn.Origin,
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		return wrapError(ErrorCodeStorageFailed, "create replay session", err)
	}

	evStore := turnstore.NewEventStore(db)
	var lastSeq uint64
	for i := range spec.PrefixEvents {
		pe := &spec.PrefixEvents[i]
		ev := &turn.Event{
			ID:            fmt.Sprintf("seed-%d", i+1),
			SessionID:     replaySessionID,
			Sequence:      pe.Sequence,
			TurnID:        pe.TurnID,
			Author:        pe.Author,
			Kind:          pe.Kind,
			SchemaVersion: pe.SchemaVersion,
			Payload:       pe.Payload,
			ProviderUsage: pe.ProviderUsage,
			CreatedAt:     now,
		}
		if err := evStore.Append(ctx, ev); err != nil {
			return wrapError(ErrorCodeStorageFailed, "seed prefix event", err)
		}
		lastSeq = pe.Sequence
	}

	if f.SourceTainted || spec.TriggerTurn.Tainted {
		taintSource := turn.TaintSource(spec.TriggerTurn.TaintSource)
		if taintSource == "" {
			taintSource = turn.TaintSourceSession
		}
		type taintEventPayload struct {
			Source     turn.TaintSource `json:"source"`
			AtSequence int64            `json:"at_sequence"`
		}
		taintPayload, err := json.Marshal(taintEventPayload{
			Source:     taintSource,
			AtSequence: int64(lastSeq + 1),
		})
		if err != nil {
			return wrapError(ErrorCodeStorageFailed, "marshal taint event", err)
		}
		if err := evStore.Append(ctx, &turn.Event{
			ID:            "seed-taint",
			SessionID:     replaySessionID,
			Sequence:      lastSeq + 1,
			Author:        "system",
			Kind:          turn.EventKindSessionTainted,
			SchemaVersion: 1,
			Payload:       taintPayload,
			CreatedAt:     now,
		}); err != nil {
			return wrapError(ErrorCodeStorageFailed, "seed taint event", err)
		}
	}

	return fn(db)
}

func collectModelToolNames(steps []RecordedModelStep) []string {
	var names []string
	for i := range steps {
		for j := range steps[i].ToolCalls {
			names = append(names, steps[i].ToolCalls[j].Name)
		}
	}
	return names
}

func computeTraceDigest(events []turn.Event) string {
	h := sha256.New()
	for i := range events {
		_, _ = h.Write([]byte(events[i].Kind))
		_, _ = h.Write([]byte{'|'})
		_, _ = h.Write([]byte(events[i].Author))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func buildBenchmarkRun(
	label, agentID, mode, suiteDigest string,
	variant *VariantConfig,
	variantJSON json.RawMessage,
	variantDigest string,
	fixturesTotal, trialsPerFixture, kVal int,
	budgetMicros int64,
	totalPlanned int,
	budgetExhausted bool,
	trials []BenchmarkTrial,
	now time.Time,
) BenchmarkRun {
	agg := AggregateRunMetrics(trials, kVal)
	skipped := max(totalPlanned-agg.TrialsCompleted, 0)
	status := RunStatusPassed
	if budgetExhausted {
		status = RunStatusBudgetExhausted
	} else if agg.TrialsPassed < agg.TrialsCompleted || agg.TrialsCompleted == 0 {
		status = RunStatusFailed
	}
	return BenchmarkRun{
		Label:                 label,
		AgentID:               agentID,
		Mode:                  mode,
		Status:                status,
		SuiteDigest:           suiteDigest,
		VariantName:           variant.Name,
		VariantJSON:           variantJSON,
		VariantDigest:         variantDigest,
		FixturesTotal:         fixturesTotal,
		TrialsPerFixture:      trialsPerFixture,
		KValue:                kVal,
		TrialsCompleted:       agg.TrialsCompleted,
		TrialsPassed:          agg.TrialsPassed,
		TrialsSkipped:         skipped,
		PassAt1:               agg.PassAt1,
		PassAtK:               agg.PassAtK,
		PassPowK:              agg.PassPowK,
		LoopRate:              agg.LoopRate,
		MeanLoopInterventions: agg.MeanLoopInterventions,
		CacheHitRatio:         agg.CacheHitRatio,
		PromptTokensTotal:     agg.PromptTokensTotal,
		CachedTokensTotal:     agg.CachedTokensTotal,
		OutputTokensTotal:     agg.OutputTokensTotal,
		ThinkingTokensTotal:   agg.ThinkingTokensTotal,
		MeanCostMicros:        agg.MeanCostMicros,
		TotalCostMicros:       agg.TotalCostMicros,
		BudgetMicros:          budgetMicros,
		P50DurationMS:         agg.P50DurationMS,
		P95DurationMS:         agg.P95DurationMS,
		CreatedAt:             now,
	}
}

func (r *Runner) recordRunTelemetry(ctx context.Context, run *BenchmarkRun) {
	if r.telemetry == nil || run == nil {
		return
	}
	r.telemetry.RecordBenchmarkRun(ctx, run.Mode, run.Status)
	if run.TotalCostMicros > 0 {
		r.telemetry.RecordBenchmarkCost(ctx, run.Mode, run.TotalCostMicros)
	}
	if run.PromptTokensTotal > 0 {
		r.telemetry.RecordBenchmarkCacheHitRatio(ctx, run.Mode, run.CacheHitRatio)
	}
}

func runReportFromRun(r *BenchmarkRun) RunReport {
	return RunReport{
		RunID:                 r.ID,
		Status:                r.Status,
		Mode:                  r.Mode,
		SuiteDigest:           r.SuiteDigest,
		VariantName:           r.VariantName,
		VariantDigest:         r.VariantDigest,
		FixturesTotal:         r.FixturesTotal,
		TrialsPerFixture:      r.TrialsPerFixture,
		KValue:                r.KValue,
		TrialsCompleted:       r.TrialsCompleted,
		TrialsPassed:          r.TrialsPassed,
		TrialsSkipped:         r.TrialsSkipped,
		PassAt1:               r.PassAt1,
		PassAtK:               r.PassAtK,
		PassPowK:              r.PassPowK,
		LoopRate:              r.LoopRate,
		MeanLoopInterventions: r.MeanLoopInterventions,
		CacheHitRatio:         r.CacheHitRatio,
		PromptTokensTotal:     r.PromptTokensTotal,
		CachedTokensTotal:     r.CachedTokensTotal,
		OutputTokensTotal:     r.OutputTokensTotal,
		ThinkingTokensTotal:   r.ThinkingTokensTotal,
		MeanCostMicros:        r.MeanCostMicros,
		TotalCostMicros:       r.TotalCostMicros,
		BudgetMicros:          r.BudgetMicros,
		P50DurationMS:         r.P50DurationMS,
		P95DurationMS:         r.P95DurationMS,
	}
}

func ExtractReplyFromEvents(events []turn.Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != turnstore.EventKindMessage {
			continue
		}
		llmEv, err := turnstore.RuntimeEventToLLM(&events[i])
		if err != nil || llmEv == nil || llmEv.Content == nil {
			continue
		}
		if llmEv.Content.Role != "model" && events[i].Author != "assistant" {
			continue
		}
		var parts []string
		for _, p := range llmEv.Content.Parts {
			if p != nil && !p.Thought && strings.TrimSpace(p.Text) != "" {
				parts = append(parts, p.Text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func BuildReplayToolDefs(spec *FixtureSpec) []string {
	seen := make(map[string]bool)
	var names []string
	for i := range spec.RecordedTools {
		if !seen[spec.RecordedTools[i].ToolName] {
			seen[spec.RecordedTools[i].ToolName] = true
			names = append(names, spec.RecordedTools[i].ToolName)
		}
	}
	for _, n := range collectModelToolNames(spec.RecordedModel) {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names
}

var _ llm.LLM = (*RecordedModel)(nil)
