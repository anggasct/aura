package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
)

const GroupName = "evals"

var (
	allKinds   = []string{KindDeterministic, KindRubric}
	allModes   = []string{ModeDeterministic, ModeLive, ModeAll}
	listStatus = []string{StatusActive, StatusProposed, StatusRetired, "all"}
)

type OperationDeps struct {
	Store  *SQLiteStore
	Runner *Runner
	Config Config
	Vault  *secret.Vault
	Logger *slog.Logger
	Now    func() time.Time
}

type Operations struct {
	store  *SQLiteStore
	runner *Runner
	cfg    Config
	vault  *secret.Vault
	logger *slog.Logger
	now    func() time.Time
}

func enumValues(values ...string) []operation.EnumValue {
	out := make([]operation.EnumValue, len(values))
	for i, v := range values {
		out[i] = operation.EnumValue{Value: v}
	}
	return out
}

func ptrInt64(v int64) *int64 { return &v }

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage and run Aura capability evaluation cases",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              "evals.list",
				Summary:         "List capability evaluation cases",
				Description:     "List capability evaluation cases filtered by status, capability group, agent, or kind.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "status", Kind: operation.KindEnum, Enum: enumValues(listStatus...), Default: json.RawMessage(`"active"`), Summary: "filter by case status"},
					{Name: "capability_group", Kind: operation.KindString, MaxLength: MaxGroupBytes, Summary: "filter by capability group"},
					{Name: "agent_id", Kind: operation.KindString, MaxLength: MaxAgentIDBytes, Summary: "filter by agent identifier"},
					{Name: "kind", Kind: operation.KindEnum, Enum: enumValues(allKinds...), Summary: "filter by case kind"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(100), Default: json.RawMessage(`50`), Summary: "maximum number of cases to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "kind"},
						{Name: "capability_group"},
						{Name: "agent_id"},
						{Name: "limitation_id"},
						{Name: "version"},
						{Name: "tainted"},
						{Name: "title"},
					},
				},
			},
			{
				ID:              "evals.show",
				Summary:         "Show a capability evaluation case and recent results",
				Description:     "Inspect a capability evaluation case by ID or slug, including its spec, content digest, and recent run results.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "case identifier or slug"},
					{Name: "runs", Kind: operation.KindInteger, Minimum: ptrInt64(0), Maximum: ptrInt64(20), Default: json.RawMessage(`5`), Summary: "number of recent run results to include"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "title"},
						{Name: "status"},
						{Name: "kind"},
						{Name: "capability_group"},
						{Name: "agent_id"},
						{Name: "limitation_id"},
						{Name: "version"},
						{Name: "spec"},
						{Name: "content_digest"},
						{Name: "tainted"},
						{Name: "retired_reason"},
						{Name: "recent_results"},
					},
				},
			},
			{
				ID:              "evals.results",
				Summary:         "List persisted capability evaluation runs",
				Description:     "List historical capability evaluation runs filtered by agent or label.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "agent_id", Kind: operation.KindString, MaxLength: MaxAgentIDBytes, Summary: "filter by agent identifier"},
					{Name: "label", Kind: operation.KindString, MaxLength: 128, Summary: "filter by run label"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(50), Default: json.RawMessage(`20`), Summary: "maximum number of runs to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "label"},
						{Name: "agent_id"},
						{Name: "mode"},
						{Name: "status"},
						{Name: "cases_total"},
						{Name: "cases_passed"},
						{Name: "cases_failed"},
						{Name: "cases_skipped"},
						{Name: "mean_score"},
						{Name: "cost_micros"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:              "evals.compare",
				Summary:         "Compare baseline and candidate evaluation runs",
				Description:     "Compare a baseline and candidate evaluation run for improvements and regressions.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "baseline", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 64, Summary: "baseline run identifier"},
					{Name: "candidate", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 64, Summary: "candidate run identifier"},
					{Name: "target", Kind: operation.KindStrings, MaxLength: 64, Summary: "case IDs or slugs expected to pass"},
					{Name: "tolerance", Kind: operation.KindString, MaxLength: 16, Summary: "allowed score drop tolerance in 0.00..0.50"},
					{Name: "fail_on_regression", Kind: operation.KindBoolean, Default: json.RawMessage(`false`), Surfaces: []operation.Surface{operation.SurfaceCLI}, Summary: "return non-zero exit status on regression"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "verdict"},
						{Name: "baseline_id"},
						{Name: "candidate_id"},
						{Name: "candidate_status"},
						{Name: "improved"},
						{Name: "regressed"},
						{Name: "unchanged"},
						{Name: "missing_targets"},
						{Name: "mean_score_delta"},
					},
				},
			},
			{
				ID:             "evals.run",
				Summary:        "Run active capability evaluation cases",
				Description:    "Execute active deterministic or budgeted live capability evaluation cases and persist immutable run results.",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				Needs:          []string{"models"},
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "mode", Kind: operation.KindEnum, Enum: enumValues(allModes...), Default: json.RawMessage(`"deterministic"`), Summary: "execution mode (deterministic, live, or all)"},
					{Name: "agent_id", Kind: operation.KindString, Default: json.RawMessage(`"main"`), MinLength: 1, MaxLength: MaxAgentIDBytes, Summary: "target agent identifier"},
					{Name: "capability_group", Kind: operation.KindString, MaxLength: MaxGroupBytes, Summary: "filter cases by capability group"},
					{Name: "case", Kind: operation.KindStrings, MaxLength: 64, Summary: "specific active case IDs or slugs to run"},
					{Name: "label", Kind: operation.KindString, MaxLength: 128, Summary: "optional run label"},
					{Name: "budget_micros", Kind: operation.KindInteger, Minimum: ptrInt64(0), Maximum: ptrInt64(MaxBudgetMicros), Summary: "maximum spend in microdollars for live cases"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "run_id"},
						{Name: "status"},
						{Name: "mode"},
						{Name: "cases_total"},
						{Name: "cases_passed"},
						{Name: "cases_failed"},
						{Name: "cases_skipped"},
						{Name: "mean_score"},
						{Name: "cost_micros"},
						{Name: "budget_micros"},
						{Name: "failed_cases"},
					},
				},
			},
			{
				ID:          "evals.propose",
				Summary:     "Propose a new capability evaluation case",
				Description: "Create a proposed capability evaluation case awaiting owner activation; never modifies the active suite directly.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "slug", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxSlugBytes, Summary: "unique case slug"},
					{Name: "title", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxTitleBytes, Summary: "concise case title"},
					{Name: "capability_group", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxGroupBytes, Summary: "capability group identifier"},
					{Name: "agent_id", Kind: operation.KindString, Default: json.RawMessage(`"main"`), MinLength: 1, MaxLength: MaxAgentIDBytes, Summary: "target agent identifier"},
					{Name: "limitation_id", Kind: operation.KindString, MaxLength: 64, Summary: "optional linked limitation entry identifier"},
					{Name: "kind", Kind: operation.KindEnum, Required: true, Enum: enumValues(allKinds...), Summary: "case kind (deterministic or rubric)"},
					{Name: "spec", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "case specification JSON"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "content_digest"},
						{Name: "tainted"},
					},
				},
			},
			{
				ID:            "evals.activate",
				Summary:       "Activate a proposed capability evaluation case",
				Description:   "Promote a proposed capability evaluation case to active and clear any taint flag after owner confirmation.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "proposed case identifier or slug"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "content_digest"},
						{Name: "tainted_cleared"},
					},
				},
			},
			{
				ID:            "evals.update",
				Summary:       "Update a capability evaluation case spec or title",
				Description:   "Update a capability evaluation case specification and bump its version after fresh owner confirmation.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "case identifier or slug"},
					{Name: "title", Kind: operation.KindString, MaxLength: MaxTitleBytes, Summary: "optional updated title"},
					{Name: "spec", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "updated case specification JSON"},
					{Name: "reason", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxReasonBytes, Summary: "audit reason for updating the case"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "version"},
						{Name: "from_digest"},
						{Name: "to_digest"},
					},
				},
			},
			{
				ID:            "evals.retire",
				Summary:       "Soft-retire a capability evaluation case",
				Description:   "Soft-retire a capability evaluation case with a recorded reason so historical run evidence remains intact.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "case identifier or slug"},
					{Name: "reason", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxReasonBytes, Summary: "reason for retiring the case"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "retired_reason"},
					},
				},
			},
		},
	}
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "capability eval operations require a store")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{
		store:  deps.Store,
		runner: deps.Runner,
		cfg:    deps.Config.normalized(),
		vault:  deps.Vault,
		logger: logger,
		now:    now,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{cfg: DefaultConfig(), logger: slog.New(slog.DiscardHandler), now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: "evals.list", Handle: o.handleList},
		{ID: "evals.show", Handle: o.handleShow},
		{ID: "evals.results", Handle: o.handleResults},
		{ID: "evals.compare", Handle: o.handleCompare},
		{ID: "evals.run", Handle: o.handleRun},
		{ID: "evals.propose", Handle: o.handlePropose, RateLimit: o.checkProposalRateLimit},
		{ID: "evals.activate", Handle: o.handleActivate, Preview: o.previewActivate},
		{ID: "evals.update", Handle: o.handleUpdate, Preview: o.previewUpdate},
		{ID: "evals.retire", Handle: o.handleRetire, Preview: o.previewRetire},
	}
}

func (o *Operations) checkProposalRateLimit(ctx context.Context, call *operation.Call) error {
	if o == nil || o.store == nil {
		return operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	if call != nil && call.Caller.Surface != operation.SurfaceAgent {
		return nil
	}
	if call != nil && call.IdempotencyKey != "" {
		idempotencyKey := sanitizeMetaString(call.IdempotencyKey, 256)
		if idempotencyKey != "" {
			exists, err := o.store.HasProposalKey(ctx, idempotencyKey)
			if err != nil {
				return operation.ModuleFailure[ErrorCode](err)
			}
			if exists {
				return nil
			}
		}
	}
	sessionID := ""
	if call != nil {
		sessionID = sanitizeMetaString(call.Caller.SessionID, 128)
	}
	sessCount, globCount, err := o.store.CountProposalsSince(ctx, sessionID, o.now().UTC().Add(-time.Hour))
	if err != nil {
		return operation.ModuleFailure[ErrorCode](err)
	}
	if sessionID != "" && sessCount >= o.cfg.AgentProposalsPerSessionHour {
		return operation.NotPerformed(string(ErrorCodeRateLimited), errorf(ErrorCodeRateLimited, "session eval proposal rate limit reached"))
	}
	if globCount >= o.cfg.AgentProposalsPerHour {
		return operation.NotPerformed(string(ErrorCodeRateLimited), errorf(ErrorCodeRateLimited, "global eval proposal rate limit reached"))
	}
	return nil
}

func (o *Operations) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		Status          string `json:"status"`
		CapabilityGroup string `json:"capability_group"`
		AgentID         string `json:"agent_id"`
		Kind            string `json:"kind"`
		Limit           int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	entries, err := o.store.List(ctx, &ListFilter{
		Status:          in.Status,
		CapabilityGroup: in.CapabilityGroup,
		AgentID:         in.AgentID,
		Kind:            in.Kind,
		Limit:           in.Limit,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if entries == nil {
		entries = []EvalCase{}
	}
	return operation.JSONResult(map[string]any{"rows": entries})
}

func (o *Operations) handleShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID   string `json:"id"`
		Runs int    `json:"runs"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	detail, err := o.store.Show(ctx, in.ID, in.Runs)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return operation.JSONResult(detail)
}

func (o *Operations) handleResults(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		AgentID string `json:"agent_id"`
		Label   string `json:"label"`
		Limit   int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	runs, err := o.store.ListRuns(ctx, &RunListFilter{
		AgentID: in.AgentID,
		Label:   in.Label,
		Limit:   in.Limit,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if runs == nil {
		runs = []EvalRun{}
	}
	return operation.JSONResult(map[string]any{"rows": runs})
}

func (o *Operations) handleCompare(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		Baseline         string   `json:"baseline"`
		Candidate        string   `json:"candidate"`
		Target           []string `json:"target"`
		Tolerance        string   `json:"tolerance"`
		FailOnRegression bool     `json:"fail_on_regression"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var tolPtr *float64
	if rawTol := strings.TrimSpace(in.Tolerance); rawTol != "" {
		parsed, err := strconv.ParseFloat(rawTol, 64)
		if err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "tolerance must be a decimal number between 0.00 and 0.50")
		}
		tolPtr = &parsed
	}
	report, err := CompareRuns(ctx, o.store, o.cfg, &CompareRequest{
		BaselineID:  in.Baseline,
		CandidateID: in.Candidate,
		Targets:     in.Target,
		Tolerance:   tolPtr,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if in.FailOnRegression && report.Verdict == "fail" {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeRegressionDetected, "%s", FormatRegressionDetail(report)))
	}
	return operation.JSONResult(report)
}

func (o *Operations) handleRun(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil || o.runner == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluation runner is not available")
	}
	var in struct {
		Mode            string   `json:"mode"`
		AgentID         string   `json:"agent_id"`
		CapabilityGroup string   `json:"capability_group"`
		Case            []string `json:"case"`
		Label           string   `json:"label"`
		BudgetMicros    *int64   `json:"budget_micros"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	agentID := in.AgentID
	if agentID == "" {
		agentID = "main"
	}
	if !agentPattern.MatchString(agentID) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "agent_id must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	if in.CapabilityGroup != "" && !groupPattern.MatchString(in.CapabilityGroup) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "capability_group must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	label, err := ValidateExplicitText("label", in.Label, 128, false, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	budgetPtr := in.BudgetMicros
	if call.Caller.Surface == operation.SurfaceAgent {
		capVal := o.cfg.DefaultBudgetMicros
		if budgetPtr == nil || *budgetPtr > capVal {
			budgetPtr = &capVal
		}
	}
	report, err := o.runner.Run(ctx, &RunRequest{
		Mode:            in.Mode,
		AgentID:         agentID,
		CapabilityGroup: in.CapabilityGroup,
		Cases:           in.Case,
		Label:           label,
		BudgetMicros:    budgetPtr,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return operation.JSONResult(report)
}

func (o *Operations) handlePropose(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		Slug            string          `json:"slug"`
		Title           string          `json:"title"`
		CapabilityGroup string          `json:"capability_group"`
		AgentID         string          `json:"agent_id"`
		LimitationID    string          `json:"limitation_id"`
		Kind            string          `json:"kind"`
		Spec            json.RawMessage `json:"spec"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if !slugPattern.MatchString(in.Slug) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "slug must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	if !groupPattern.MatchString(in.CapabilityGroup) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "capability_group must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	agentID := in.AgentID
	if agentID == "" {
		agentID = "main"
	}
	if !agentPattern.MatchString(agentID) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "agent_id must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	title, err := ValidateExplicitText("title", in.Title, MaxTitleBytes, true, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	canonicalSpec, err := ValidateAndCanonicalizeSpec(in.Kind, in.Spec, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	digest := ContentDigest(in.Kind, agentID, in.CapabilityGroup, canonicalSpec)

	origin := OriginOwner
	surface := string(call.Caller.Surface)
	if call.Caller.Surface == operation.SurfaceAgent {
		origin = OriginAgent
	}
	if surface == "" {
		surface = string(operation.SurfaceCLI)
	}
	tainted := call.Caller.Tainted
	taintSource := ""
	if tainted {
		taintSource = sanitizeMetaString(call.Caller.TaintSource, MaxTaintBytes)
	}

	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		c, _, err := o.store.Propose(txCtx, &ProposeInput{
			Slug:                  in.Slug,
			Title:                 title,
			CapabilityGroup:       in.CapabilityGroup,
			AgentID:               agentID,
			LimitationID:          sanitizeMetaString(in.LimitationID, 64),
			Kind:                  in.Kind,
			Origin:                origin,
			Surface:               surface,
			CanonicalSpec:         canonicalSpec,
			ContentDigest:         digest,
			Tainted:               tainted,
			TaintSource:           taintSource,
			SessionID:             sanitizeMetaString(call.Caller.SessionID, 128),
			IdempotencyKey:        sanitizeMetaString(call.IdempotencyKey, 256),
			MaxPerHour:            o.cfg.AgentProposalsPerHour,
			MaxPerSessionPerHour:  o.cfg.AgentProposalsPerSessionHour,
			EnforceAgentRateLimit: origin == OriginAgent,
		})
		if err != nil {
			if fault.HasCode(err, ErrorCodeRateLimited) {
				return operation.Result{}, operation.NotPerformed(string(ErrorCodeRateLimited), err)
			}
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(map[string]any{
			"id":             c.ID,
			"slug":           c.Slug,
			"status":         c.Status,
			"content_digest": c.ContentDigest,
			"tainted":        c.Tainted,
		})
	})
	if err != nil {
		return operation.Result{}, err
	}
	return result, nil
}

func (o *Operations) previewActivate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	c, err := o.store.GetByIDOrSlug(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](err)
	}
	if c.Status != StatusProposed {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidState, "eval case %q is %s; only proposed cases can be activated", c.Slug, c.Status))
	}
	lines := []string{
		fmt.Sprintf("activate eval case %s (%s)", c.ID, c.Slug),
		fmt.Sprintf("kind=%s agent=%s group=%s version=%d", c.Kind, c.AgentID, c.CapabilityGroup, c.Version),
		"digest=" + c.ContentDigest,
	}
	if c.Tainted {
		lines = append(lines, fmt.Sprintf("tainted=true taint_source=%q (will clear taint on activation)", c.TaintSource))
	} else {
		lines = append(lines, "tainted=false")
	}
	return operation.Preview{
		Lines:  lines,
		Digest: PreviewDigest(c.ID, c.Status, c.Version, c.ContentDigest, "", "", ""),
	}, nil
}

func (o *Operations) handleActivate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	surface := string(call.Caller.Surface)
	if surface == "" {
		surface = string(operation.SurfaceCLI)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		cur, err := o.store.GetByIDOrSlug(txCtx, in.ID)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		curDigest := PreviewDigest(cur.ID, cur.Status, cur.Version, cur.ContentDigest, "", "", "")
		if call.PreviewDigest != "" && call.PreviewDigest != curDigest {
			return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale, errorf(ErrorCodeConflict, "eval case changed since preview"))
		}
		res, err := o.store.Activate(txCtx, &ActivateInput{ID: cur.ID, Surface: surface})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(res)
	})
}

func (o *Operations) previewUpdate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID     string          `json:"id"`
		Title  string          `json:"title"`
		Spec   json.RawMessage `json:"spec"`
		Reason string          `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	reason, err := ValidateExplicitText("reason", in.Reason, MaxReasonBytes, true, false, o.vault)
	if err != nil {
		return operation.Preview{}, wrapExplicitValidationErr(err)
	}
	title, err := ValidateExplicitText("title", in.Title, MaxTitleBytes, false, false, o.vault)
	if err != nil {
		return operation.Preview{}, wrapExplicitValidationErr(err)
	}
	cur, err := o.store.GetByIDOrSlug(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](err)
	}
	if cur.Status == StatusRetired {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidState, "eval case %q is retired and cannot be updated", cur.Slug))
	}
	canonicalSpec, err := ValidateAndCanonicalizeSpec(cur.Kind, in.Spec, o.vault)
	if err != nil {
		return operation.Preview{}, wrapExplicitValidationErr(err)
	}
	nextDigest := ContentDigest(cur.Kind, cur.AgentID, cur.CapabilityGroup, canonicalSpec)
	lines := []string{
		fmt.Sprintf("update eval case %s (%s) v%d -> v%d", cur.ID, cur.Slug, cur.Version, cur.Version+1),
	}
	if title != "" {
		lines = append(lines, "title="+title)
	}
	lines = append(lines,
		"from_digest="+cur.ContentDigest,
		"to_digest="+nextDigest,
		"reason="+reason,
	)
	return operation.Preview{
		Lines:  lines,
		Digest: PreviewDigest(cur.ID, cur.Status, cur.Version, cur.ContentDigest, nextDigest, title, reason),
	}, nil
}

func (o *Operations) handleUpdate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID     string          `json:"id"`
		Title  string          `json:"title"`
		Spec   json.RawMessage `json:"spec"`
		Reason string          `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	title, err := ValidateExplicitText("title", in.Title, MaxTitleBytes, false, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	reason, err := ValidateExplicitText("reason", in.Reason, MaxReasonBytes, true, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	surface := string(call.Caller.Surface)
	if surface == "" {
		surface = string(operation.SurfaceCLI)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		cur, err := o.store.GetByIDOrSlug(txCtx, in.ID)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		canonicalSpec, err := ValidateAndCanonicalizeSpec(cur.Kind, in.Spec, o.vault)
		if err != nil {
			return operation.Result{}, wrapExplicitValidationErr(err)
		}
		nextDigest := ContentDigest(cur.Kind, cur.AgentID, cur.CapabilityGroup, canonicalSpec)
		curDigest := PreviewDigest(cur.ID, cur.Status, cur.Version, cur.ContentDigest, nextDigest, title, reason)
		if call.PreviewDigest != "" && call.PreviewDigest != curDigest {
			return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale, errorf(ErrorCodeConflict, "eval case changed since preview"))
		}
		res, err := o.store.Update(txCtx, &UpdateInput{
			ID:            cur.ID,
			Title:         title,
			CanonicalSpec: canonicalSpec,
			ContentDigest: nextDigest,
			Reason:        reason,
			Surface:       surface,
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(res)
	})
}

func (o *Operations) previewRetire(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	reason, err := ValidateExplicitText("reason", in.Reason, MaxReasonBytes, true, false, o.vault)
	if err != nil {
		return operation.Preview{}, wrapExplicitValidationErr(err)
	}
	cur, err := o.store.GetByIDOrSlug(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](err)
	}
	if cur.Status == StatusRetired {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidState, "eval case %q is already retired", cur.Slug))
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("retire eval case %s (%s) status=%s version=%d", cur.ID, cur.Slug, cur.Status, cur.Version),
			"digest=" + cur.ContentDigest,
			"reason=" + reason,
		},
		Digest: PreviewDigest(cur.ID, cur.Status, cur.Version, cur.ContentDigest, "", "", reason),
	}, nil
}

func (o *Operations) handleRetire(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluations are not available")
	}
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	reason, err := ValidateExplicitText("reason", in.Reason, MaxReasonBytes, true, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	surface := string(call.Caller.Surface)
	if surface == "" {
		surface = string(operation.SurfaceCLI)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		cur, err := o.store.GetByIDOrSlug(txCtx, in.ID)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		curDigest := PreviewDigest(cur.ID, cur.Status, cur.Version, cur.ContentDigest, "", "", reason)
		if call.PreviewDigest != "" && call.PreviewDigest != curDigest {
			return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale, errorf(ErrorCodeConflict, "eval case changed since preview"))
		}
		res, err := o.store.Retire(txCtx, &RetireInput{
			ID:      cur.ID,
			Reason:  reason,
			Surface: surface,
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(res)
	})
}

func wrapExplicitValidationErr(err error) error {
	if err == nil {
		return nil
	}
	if fault.HasCode(err, ErrorCodeSecretDetected) {
		return operation.NotPerformed(string(ErrorCodeSecretDetected), err)
	}
	return operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("%v", err))
}
