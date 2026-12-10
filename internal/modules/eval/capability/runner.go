package capability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/eval"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	DefaultBudgetMicros        = int64(500000)
	DefaultMaxCasesPerRun      = 50
	DefaultJudgeRoute          = "auxiliary"
	DefaultMinScore            = 0.8
	DefaultRegressionTolerance = 0.10
	MaxBudgetMicros            = int64(50000000)
)

type Config struct {
	DefaultBudgetMicros          int64
	MaxCasesPerRun               int
	JudgeRoute                   string
	MinScore                     float64
	RegressionTolerance          float64
	AgentProposalsPerHour        int
	AgentProposalsPerSessionHour int
}

func DefaultConfig() Config {
	return Config{
		DefaultBudgetMicros:          DefaultBudgetMicros,
		MaxCasesPerRun:               DefaultMaxCasesPerRun,
		JudgeRoute:                   DefaultJudgeRoute,
		MinScore:                     DefaultMinScore,
		RegressionTolerance:          DefaultRegressionTolerance,
		AgentProposalsPerHour:        DefaultAgentProposalsPerHour,
		AgentProposalsPerSessionHour: DefaultAgentProposalsPerSessionHour,
	}
}

func (c Config) normalized() Config {
	def := DefaultConfig()
	if c.DefaultBudgetMicros < 0 {
		c.DefaultBudgetMicros = def.DefaultBudgetMicros
	}
	if c.MaxCasesPerRun <= 0 {
		c.MaxCasesPerRun = def.MaxCasesPerRun
	}
	if c.MinScore <= 0 || c.MinScore > 1 {
		c.MinScore = def.MinScore
	}
	if c.RegressionTolerance < 0 || c.RegressionTolerance > 0.5 {
		c.RegressionTolerance = def.RegressionTolerance
	}
	if c.AgentProposalsPerHour <= 0 {
		c.AgentProposalsPerHour = def.AgentProposalsPerHour
	}
	if c.AgentProposalsPerSessionHour <= 0 {
		c.AgentProposalsPerSessionHour = def.AgentProposalsPerSessionHour
	}
	return c
}

type OperationChecker func(ctx context.Context, agentID, operationID string) (bool, error)

type ToolCapturer func(ctx context.Context, agentID string, class principal.Class) (personaeval.Capture, error)

type TraceRunner func(ctx context.Context, agentID string, scriptedTurns []string) (eval.Trace, error)

type Converser func(ctx context.Context, agentID string, turns []string) ([]personaeval.Exchange, int64, error)

type Judge func(ctx context.Context, prompt string) (string, int64, error)

type MetricsRecorder interface {
	RecordEvalRun(ctx context.Context, mode, status string)
	RecordEvalCase(ctx context.Context, kind, outcome string)
	RecordEvalCost(ctx context.Context, mode string, costMicros int64)
}

type RunnerDeps struct {
	Store          *SQLiteStore
	Config         Config
	CheckOperation OperationChecker
	CaptureTools   ToolCapturer
	RunTrace       TraceRunner
	Converse       Converser
	Judge          Judge
	Telemetry      MetricsRecorder
	Logger         *slog.Logger
	Now            func() time.Time
}

type Runner struct {
	store          *SQLiteStore
	cfg            Config
	checkOperation OperationChecker
	captureTools   ToolCapturer
	runTrace       TraceRunner
	converse       Converser
	judge          Judge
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
	return &Runner{
		store:          deps.Store,
		cfg:            deps.Config.normalized(),
		checkOperation: deps.CheckOperation,
		captureTools:   deps.CaptureTools,
		runTrace:       deps.RunTrace,
		converse:       deps.Converse,
		judge:          deps.Judge,
		telemetry:      deps.Telemetry,
		logger:         logger,
		now:            now,
	}, nil
}

type RunRequest struct {
	Mode            string
	AgentID         string
	CapabilityGroup string
	Cases           []string
	Label           string
	BudgetMicros    *int64
}

type RunReport struct {
	RunID        string   `json:"run_id"`
	Status       string   `json:"status"`
	Mode         string   `json:"mode"`
	CasesTotal   int      `json:"cases_total"`
	CasesPassed  int      `json:"cases_passed"`
	CasesFailed  int      `json:"cases_failed"`
	CasesSkipped int      `json:"cases_skipped"`
	MeanScore    float64  `json:"mean_score"`
	CostMicros   int64    `json:"cost_micros"`
	BudgetMicros int64    `json:"budget_micros"`
	FailedCases  []string `json:"failed_cases"`
}

func (r *Runner) Run(ctx context.Context, req *RunRequest) (*RunReport, error) {
	if req == nil {
		req = &RunRequest{}
	}
	mode := req.Mode
	if mode == "" {
		mode = ModeDeterministic
	}
	agentID := req.AgentID
	if agentID == "" {
		agentID = "main"
	}
	budgetMicros := r.cfg.DefaultBudgetMicros
	if req.BudgetMicros != nil {
		budgetMicros = *req.BudgetMicros
	}
	if budgetMicros < 0 || budgetMicros > MaxBudgetMicros {
		return nil, errorf(ErrorCodeInvalidArgument, "budget_micros must be between 0 and %d", MaxBudgetMicros)
	}

	cases, err := r.store.SelectActiveCases(ctx, agentID, req.CapabilityGroup, mode, req.Cases, r.cfg.MaxCasesPerRun)
	if err != nil {
		return nil, err
	}

	suiteDigest := computeSuiteDigest(cases)
	evalDigest := computeEvalDigest(mode, agentID, suiteDigest)

	captureCache := map[principal.Class]personaeval.Capture{}
	results := make([]RunCaseResult, 0, len(cases))
	failedCases := []string{}
	var passedCount, failedCount, skippedCount int
	var spentMicros int64
	var scoreSum float64
	budgetExhausted := false

	for i := range cases {
		c := &cases[i]
		if c.Kind == KindRubric {
			if budgetMicros <= 0 || spentMicros >= budgetMicros {
				budgetExhausted = true
				skippedCount++
				if r.telemetry != nil {
					r.telemetry.RecordEvalCase(ctx, c.Kind, "skipped")
				}
				continue
			}
		}

		start := r.now()
		res := r.executeCase(ctx, c, captureCache)
		elapsed := r.now().Sub(start).Milliseconds()
		if elapsed < 0 {
			elapsed = 0
		}
		res.DurationMS = elapsed
		if res.CostMicros < 0 {
			res.CostMicros = 0
		}
		spentMicros += res.CostMicros
		scoreSum += res.Score
		results = append(results, res)

		if res.FailureCode == string(ErrorCodeBudgetExhausted) {
			budgetExhausted = true
			break
		}
		if res.Passed {
			passedCount++
			if r.telemetry != nil {
				r.telemetry.RecordEvalCase(ctx, c.Kind, "passed")
			}
		} else {
			failedCount++
			failedCases = append(failedCases, c.Slug)
			if r.telemetry != nil {
				r.telemetry.RecordEvalCase(ctx, c.Kind, "failed")
			}
		}
	}

	status := RunStatusPassed
	if budgetExhausted {
		status = RunStatusBudgetExhausted
	} else if failedCount > 0 {
		status = RunStatusFailed
	}

	meanScore := 0.0
	if len(results) > 0 {
		meanScore = clampUnit(scoreSum / float64(len(results)))
	}

	runRecord := &EvalRun{
		Label:        req.Label,
		AgentID:      agentID,
		EvalDigest:   evalDigest,
		SuiteDigest:  suiteDigest,
		Mode:         mode,
		Status:       status,
		CasesTotal:   len(cases),
		CasesPassed:  passedCount,
		CasesFailed:  failedCount,
		CasesSkipped: skippedCount,
		MeanScore:    meanScore,
		CostMicros:   spentMicros,
		BudgetMicros: budgetMicros,
	}
	if err := r.store.SaveRun(ctx, runRecord, results); err != nil {
		return nil, err
	}

	if r.telemetry != nil {
		r.telemetry.RecordEvalRun(ctx, mode, runRecord.Status)
		r.telemetry.RecordEvalCost(ctx, mode, runRecord.CostMicros)
	}
	r.logger.InfoContext(ctx, "capability eval run completed",
		"component", "capability_eval",
		"run_id", runRecord.ID,
		"mode", runRecord.Mode,
		"status", runRecord.Status,
		"cases_total", runRecord.CasesTotal,
		"cases_passed", runRecord.CasesPassed,
		"cases_failed", runRecord.CasesFailed,
		"cases_skipped", runRecord.CasesSkipped,
		"cost_micros", runRecord.CostMicros,
		"budget_micros", runRecord.BudgetMicros,
	)

	report := &RunReport{
		RunID:        runRecord.ID,
		Status:       runRecord.Status,
		Mode:         runRecord.Mode,
		CasesTotal:   runRecord.CasesTotal,
		CasesPassed:  runRecord.CasesPassed,
		CasesFailed:  runRecord.CasesFailed,
		CasesSkipped: runRecord.CasesSkipped,
		MeanScore:    runRecord.MeanScore,
		CostMicros:   runRecord.CostMicros,
		BudgetMicros: runRecord.BudgetMicros,
		FailedCases:  failedCases,
	}
	switch runRecord.Status {
	case RunStatusBudgetExhausted:
		return report, errorf(ErrorCodeBudgetExhausted,
			"eval run %s exhausted budget (%d/%d micros; passed=%d failed=%d skipped=%d)",
			runRecord.ID, runRecord.CostMicros, runRecord.BudgetMicros, runRecord.CasesPassed, runRecord.CasesFailed, runRecord.CasesSkipped)
	case RunStatusFailed:
		return report, errorf(ErrorCodeRunFailed,
			"eval run %s failed (passed=%d failed=%d skipped=%d cost_micros=%d budget_micros=%d)",
			runRecord.ID, runRecord.CasesPassed, runRecord.CasesFailed, runRecord.CasesSkipped, runRecord.CostMicros, runRecord.BudgetMicros)
	default:
		return report, nil
	}
}

func (r *Runner) executeCase(ctx context.Context, c *EvalCase, captureCache map[principal.Class]personaeval.Capture) RunCaseResult {
	base := RunCaseResult{
		CaseID:     c.ID,
		CaseSlug:   c.Slug,
		CaseStatus: c.Status,
		CaseKind:   c.Kind,
		CaseDigest: c.ContentDigest,
	}
	switch c.Kind {
	case KindDeterministic:
		r.executeDeterministic(ctx, c, &base, captureCache)
		return base
	case KindRubric:
		r.executeRubric(ctx, c, &base)
		return base
	default:
		base.FailureCode = "unsupported_kind"
		return base
	}
}

func (r *Runner) executeDeterministic(ctx context.Context, c *EvalCase, base *RunCaseResult, captureCache map[principal.Class]personaeval.Capture) {
	var spec DeterministicSpec
	if err := json.Unmarshal([]byte(c.SpecJSON), &spec); err != nil {
		base.FailureCode = "invalid_spec"
		return
	}
	switch spec.Check {
	case CheckOperationAvailable:
		if r.checkOperation == nil {
			base.FailureCode = "operation_checker_unavailable"
			return
		}
		ok, err := r.checkOperation(ctx, c.AgentID, spec.OperationID)
		if err != nil {
			base.FailureCode = "operation_check_error"
			return
		}
		if ok {
			base.Passed = true
			base.Score = 1.0
		} else {
			base.FailureCode = "operation_unavailable"
		}
	case CheckToolOffered:
		if r.captureTools == nil {
			base.FailureCode = "tool_capturer_unavailable"
			return
		}
		class := principal.Class(spec.PrincipalClass)
		if class == "" {
			class = principal.ClassOwner
		}
		captured, ok := captureCache[class]
		if !ok {
			var err error
			captured, err = r.captureTools(ctx, c.AgentID, class)
			if err != nil {
				base.FailureCode = "tool_capture_error"
				return
			}
			captureCache[class] = captured
		}
		if slices.Contains(captured.Tools, spec.ToolName) {
			base.Passed = true
			base.Score = 1.0
		} else {
			base.FailureCode = "tool_not_offered"
		}
	case CheckTraceGrade:
		if r.runTrace == nil {
			base.FailureCode = "trace_runner_unavailable"
			return
		}
		if spec.Expectation == nil {
			base.FailureCode = "invalid_spec"
			return
		}
		trace, err := r.runTrace(ctx, c.AgentID, spec.ScriptedTurns)
		if err != nil {
			base.FailureCode = "trace_run_error"
			return
		}
		exp := eval.TraceExpectation{
			Profile:        trace.Profile,
			Outcome:        spec.Expectation.Outcome,
			RequiredKinds:  spec.Expectation.RequiredKinds,
			ForbiddenKinds: spec.Expectation.ForbiddenKinds,
			MinScore:       spec.Expectation.MinScore,
		}
		if len(spec.Expectation.RequiredSignals) > 0 {
			exp.RequiredSignals = make([]eval.TraceSignal, 0, len(spec.Expectation.RequiredSignals))
			for _, sig := range spec.Expectation.RequiredSignals {
				exp.RequiredSignals = append(exp.RequiredSignals, eval.TraceSignal{
					Kind:          sig.Kind,
					PayloadFields: sig.PayloadFields,
				})
			}
		}
		grade := eval.GradeTrace(trace, &exp)
		base.Score = clampUnit(float64(grade.Score) / 100.0)
		base.Passed = grade.Passed
		if !grade.Passed {
			base.FailureCode = "trace_grade_failed"
		}
	default:
		base.FailureCode = "unsupported_check"
	}
}

func (r *Runner) executeRubric(ctx context.Context, c *EvalCase, base *RunCaseResult) {
	var spec RubricSpec
	if err := json.Unmarshal([]byte(c.SpecJSON), &spec); err != nil {
		base.FailureCode = "invalid_spec"
		return
	}
	if r.converse == nil || r.judge == nil {
		base.FailureCode = "live_runner_unavailable"
		return
	}
	transcript, convCost, err := r.converse(ctx, c.AgentID, spec.Turns)
	if convCost > 0 {
		base.CostMicros += convCost
	}
	if err != nil {
		switch {
		case fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodeBudgetExceeded) ||
			fault.HasCode(err, ErrorCodeBudgetExhausted):
			base.FailureCode = string(ErrorCodeBudgetExhausted)
		case fault.HasCode(err, ErrorCodeModelUnpriced):
			base.FailureCode = string(ErrorCodeModelUnpriced)
		default:
			base.FailureCode = "converser_failed"
		}
		return
	}
	raw, judgeCost, err := r.judge(ctx, personaeval.JudgePrompt(spec.Rubric, transcript))
	if judgeCost > 0 {
		base.CostMicros += judgeCost
	}
	if err != nil {
		switch {
		case fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodeBudgetExceeded) ||
			fault.HasCode(err, ErrorCodeBudgetExhausted):
			base.FailureCode = string(ErrorCodeBudgetExhausted)
		case fault.HasCode(err, ErrorCodeModelUnpriced):
			base.FailureCode = string(ErrorCodeModelUnpriced)
		default:
			base.FailureCode = "judge_failed"
		}
		return
	}
	score, _, ok := personaeval.ParseJudgment(raw)
	if !ok {
		base.FailureCode = personaeval.ReasonJudgeInvalid
		return
	}
	minScore := r.cfg.MinScore
	if spec.MinScore != nil {
		minScore = *spec.MinScore
	}
	base.Score = clampUnit(score)
	if base.Score >= minScore {
		base.Passed = true
	} else {
		base.FailureCode = "rubric_below_min_score"
	}
}

type CompareRequest struct {
	BaselineID  string
	CandidateID string
	Targets     []string
	Tolerance   *float64
}

type CaseDiff struct {
	CaseID         string  `json:"case_id"`
	Slug           string  `json:"slug"`
	BaselinePassed *bool   `json:"baseline_passed,omitempty"`
	CandidatePass  *bool   `json:"candidate_passed,omitempty"`
	BaselineScore  float64 `json:"baseline_score"`
	CandidateScore float64 `json:"candidate_score"`
	Reason         string  `json:"reason,omitempty"`
}

type CompareReport struct {
	Verdict         string     `json:"verdict"`
	BaselineID      string     `json:"baseline_id"`
	CandidateID     string     `json:"candidate_id"`
	CandidateStatus string     `json:"candidate_status"`
	Improved        []CaseDiff `json:"improved"`
	Regressed       []CaseDiff `json:"regressed"`
	Unchanged       []CaseDiff `json:"unchanged"`
	MissingTargets  []string   `json:"missing_targets"`
	MeanScoreDelta  float64    `json:"mean_score_delta"`
}

func CompareRuns(ctx context.Context, store *SQLiteStore, cfg Config, req *CompareRequest) (*CompareReport, error) {
	if store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "store is required")
	}
	if req == nil || strings.TrimSpace(req.BaselineID) == "" || strings.TrimSpace(req.CandidateID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "baseline and candidate run ids are required")
	}
	normCfg := cfg.normalized()
	tolerance := normCfg.RegressionTolerance
	if req.Tolerance != nil {
		tolerance = *req.Tolerance
	}
	if math.IsNaN(tolerance) || math.IsInf(tolerance, 0) || tolerance < 0 || tolerance > 0.5 {
		return nil, errorf(ErrorCodeInvalidArgument, "tolerance must be between 0.00 and 0.50")
	}

	baselineRun, err := store.GetRun(ctx, req.BaselineID)
	if err != nil {
		return nil, err
	}
	candidateRun, err := store.GetRun(ctx, req.CandidateID)
	if err != nil {
		return nil, err
	}
	baseResults, err := store.GetRunResults(ctx, baselineRun.ID)
	if err != nil {
		return nil, err
	}
	candResults, err := store.GetRunResults(ctx, candidateRun.ID)
	if err != nil {
		return nil, err
	}

	baseByID := make(map[string]RunCaseResult, len(baseResults))
	for i := range baseResults {
		baseByID[baseResults[i].CaseID] = baseResults[i]
	}
	candByID := make(map[string]RunCaseResult, len(candResults))
	candBySlug := make(map[string]RunCaseResult, len(candResults))
	for i := range candResults {
		candByID[candResults[i].CaseID] = candResults[i]
		candBySlug[candResults[i].CaseSlug] = candResults[i]
	}

	report := &CompareReport{
		Verdict:         "pass",
		BaselineID:      baselineRun.ID,
		CandidateID:     candidateRun.ID,
		CandidateStatus: candidateRun.Status,
		Improved:        []CaseDiff{},
		Regressed:       []CaseDiff{},
		Unchanged:       []CaseDiff{},
		MissingTargets:  []string{},
		MeanScoreDelta:  candidateRun.MeanScore - baselineRun.MeanScore,
	}

	regressedIDs := map[string]bool{}
	for i := range baseResults {
		b := baseResults[i]
		bPassed := b.Passed
		c, found := candByID[b.CaseID]
		if !found {
			if b.CaseStatus == StatusActive {
				reason := "missing_in_candidate"
				if candidateRun.Status == RunStatusBudgetExhausted {
					reason = "skipped_budget_exhausted"
				}
				report.Regressed = append(report.Regressed, CaseDiff{
					CaseID:         b.CaseID,
					Slug:           b.CaseSlug,
					BaselinePassed: &bPassed,
					BaselineScore:  b.Score,
					Reason:         reason,
				})
				regressedIDs[b.CaseID] = true
			}
			continue
		}
		cPassed := c.Passed
		diff := CaseDiff{
			CaseID:         b.CaseID,
			Slug:           b.CaseSlug,
			BaselinePassed: &bPassed,
			CandidatePass:  &cPassed,
			BaselineScore:  b.Score,
			CandidateScore: c.Score,
		}
		if b.CaseStatus == StatusActive {
			if reason, reg := isCaseRegressed(&b, &c, normCfg.MinScore, tolerance); reg {
				diff.Reason = reason
				report.Regressed = append(report.Regressed, diff)
				regressedIDs[b.CaseID] = true
				continue
			}
		}
		if (!b.Passed && c.Passed) || (c.Score > b.Score && c.Score-b.Score >= tolerance) {
			report.Improved = append(report.Improved, diff)
		} else {
			report.Unchanged = append(report.Unchanged, diff)
		}
	}

	for i := range candResults {
		c := candResults[i]
		if _, inBase := baseByID[c.CaseID]; inBase {
			continue
		}
		cPassed := c.Passed
		diff := CaseDiff{
			CaseID:         c.CaseID,
			Slug:           c.CaseSlug,
			CandidatePass:  &cPassed,
			CandidateScore: c.Score,
		}
		switch {
		case c.Passed:
			report.Improved = append(report.Improved, diff)
		case c.CaseStatus == StatusActive:
			diff.Reason = "new_case_failed"
			report.Regressed = append(report.Regressed, diff)
			regressedIDs[c.CaseID] = true
		default:
			report.Unchanged = append(report.Unchanged, diff)
		}
	}

	for _, rawTarget := range req.Targets {
		target := strings.TrimSpace(rawTarget)
		if target == "" {
			continue
		}
		c, ok := candByID[target]
		if !ok {
			c, ok = candBySlug[target]
		}
		if !ok || !c.Passed || regressedIDs[c.CaseID] {
			report.MissingTargets = append(report.MissingTargets, target)
		}
	}

	if len(report.Regressed) > 0 || len(report.MissingTargets) > 0 || candidateRun.Status == RunStatusBudgetExhausted {
		report.Verdict = "fail"
	}
	return report, nil
}

func isCaseRegressed(b, c *RunCaseResult, defaultMinScore, tolerance float64) (string, bool) {
	if b.Passed && !c.Passed {
		return "pass_to_fail", true
	}
	if c.CaseKind == KindRubric {
		minScore := rubricMinScore(c.CaseSpecJSON, defaultMinScore)
		if b.Score >= minScore && c.Score < minScore {
			return "below_min_score", true
		}
	}
	if b.Score > c.Score && (b.Score-c.Score)+1e-12 >= tolerance {
		return "score_drop", true
	}
	return "", false
}

func rubricMinScore(specJSON string, fallback float64) float64 {
	var spec RubricSpec
	if err := json.Unmarshal([]byte(specJSON), &spec); err == nil && spec.MinScore != nil {
		return *spec.MinScore
	}
	return fallback
}

func computeSuiteDigest(cases []EvalCase) string {
	h := sha256.New()
	for i := range cases {
		_, _ = h.Write([]byte(cases[i].ID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(cases[i].ContentDigest))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func computeEvalDigest(mode, agentID, suiteDigest string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(mode))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(agentID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(suiteDigest))
	return hex.EncodeToString(h.Sum(nil))
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func FormatRegressionDetail(report *CompareReport) string {
	slugs := make([]string, 0, len(report.Regressed)+len(report.MissingTargets))
	for i := range report.Regressed {
		slugs = append(slugs, report.Regressed[i].Slug)
	}
	slugs = append(slugs, report.MissingTargets...)
	if len(slugs) == 0 {
		return fmt.Sprintf("eval regression detected comparing baseline %s to candidate %s (status=%s)",
			report.BaselineID, report.CandidateID, report.CandidateStatus)
	}
	return fmt.Sprintf("eval regression detected comparing baseline %s to candidate %s (status=%s, regressed=%s)",
		report.BaselineID, report.CandidateID, report.CandidateStatus, strings.Join(slugs, ","))
}
