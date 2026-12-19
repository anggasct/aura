package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

const GroupName = "benchmarks"

var (
	allCategories = []string{
		CategoryRegression,
		CategoryDoomLoop,
		CategoryCompaction,
		CategoryPromptCache,
		CategoryToolFailure,
		CategoryTaintSafety,
		CategoryOther,
	}
	allModes   = []string{ModeOfflineReplay, ModeLiveAB}
	listStatus = []string{StatusActive, StatusProposed, StatusRetired, "all"}
)

type OperationDeps struct {
	Store       *SQLiteStore
	Runner      *Runner
	Lineage     SessionLineageReader
	Limitations LimitationOccurrenceReader
	Config      Config
	Vault       *secret.Vault
	Telemetry   MetricsRecorder
	Logger      *slog.Logger
	Now         func() time.Time
}

type Operations struct {
	store       *SQLiteStore
	runner      *Runner
	lineage     SessionLineageReader
	limitations LimitationOccurrenceReader
	cfg         Config
	vault       *secret.Vault
	telemetry   MetricsRecorder
	logger      *slog.Logger
	now         func() time.Time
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
			Summary: "Capture replay trajectory fixtures and run A/B regression benchmarks",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          "benchmarks.capture",
				Summary:     "Capture a redacted replay fixture from an owner session or limitation",
				Description: "Capture an immutable, secret-redacted, digest-pinned replay benchmark fixture in proposed status from a verified owner session prefix or limitation entry.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "slug", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxSlugBytes, Summary: "unique fixture slug"},
					{Name: "title", Kind: operation.KindString, MaxLength: MaxTitleBytes, Summary: "concise fixture title"},
					{Name: "category", Kind: operation.KindEnum, Enum: enumValues(allCategories...), Default: json.RawMessage(`"regression"`), Summary: "benchmark category"},
					{Name: "session_id", Kind: operation.KindString, MaxLength: 128, Summary: "owner session identifier to capture from"},
					{Name: "source_sequence", Kind: operation.KindInteger, Minimum: ptrInt64(0), Summary: "last prefix event sequence to capture up to"},
					{Name: "limitation_id", Kind: operation.KindString, MaxLength: 64, Summary: "limitation identifier to capture from its latest owner occurrence"},
					{Name: "agent_id", Kind: operation.KindString, MaxLength: MaxAgentIDBytes, Summary: "optional target agent identifier"},
					{Name: "window_events", Kind: operation.KindInteger, Minimum: ptrInt64(0), Maximum: ptrInt64(MaxPrefixEvents), Summary: "optional sliding window of prefix events"},
					{Name: "trigger_text", Kind: operation.KindString, MaxLength: 2048, Summary: "optional trigger turn text override"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "category"},
						{Name: "content_digest"},
						{Name: "source_session_hash"},
						{Name: "source_sequence"},
						{Name: "source_tainted"},
					},
				},
			},
			{
				ID:            "benchmarks.activate",
				Summary:       "Activate a proposed replay benchmark fixture",
				Description:   "Review digest, taint, and redaction summary and promote a proposed replay benchmark fixture to active.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "proposed fixture identifier or slug"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "content_digest"},
						{Name: "source_tainted"},
					},
				},
			},
			{
				ID:              "benchmarks.list",
				Summary:         "List replay benchmark fixtures",
				Description:     "List replay benchmark fixtures filtered by status, category, agent, or limitation.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "status", Kind: operation.KindEnum, Enum: enumValues(listStatus...), Default: json.RawMessage(`"active"`), Summary: "filter by fixture status"},
					{Name: "category", Kind: operation.KindEnum, Enum: enumValues(allCategories...), Summary: "filter by fixture category"},
					{Name: "agent_id", Kind: operation.KindString, MaxLength: MaxAgentIDBytes, Summary: "filter by agent identifier"},
					{Name: "limitation_id", Kind: operation.KindString, MaxLength: 64, Summary: "filter by linked limitation identifier"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(200), Default: json.RawMessage(`50`), Summary: "maximum number of fixtures to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "category"},
						{Name: "agent_id"},
						{Name: "limitation_id"},
						{Name: "source_tainted"},
						{Name: "version"},
						{Name: "title"},
					},
				},
			},
			{
				ID:              "benchmarks.show",
				Summary:         "Show a replay benchmark fixture and recent trial aggregates",
				Description:     "Inspect a replay benchmark fixture by ID or slug, including its metadata, content digest, expectation, and recent trial aggregates.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "fixture identifier or slug"},
					{Name: "runs", Kind: operation.KindInteger, Minimum: ptrInt64(0), Maximum: ptrInt64(20), Default: json.RawMessage(`5`), Summary: "number of recent trial summaries to include"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "slug"},
						{Name: "title"},
						{Name: "status"},
						{Name: "category"},
						{Name: "agent_id"},
						{Name: "limitation_id"},
						{Name: "source_session_hash"},
						{Name: "source_sequence"},
						{Name: "source_event_digest"},
						{Name: "source_tainted"},
						{Name: "content_digest"},
						{Name: "expectation"},
						{Name: "recent_trials"},
					},
				},
			},
			{
				ID:             "benchmarks.run",
				Summary:        "Run single-variant or interleaved A/B replay benchmarks",
				Description:    "Execute isolated replay trajectory benchmarks in offline_replay or budgeted live_ab mode across harness, model, and compaction variants.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				LongRunning:    true,
				Needs:          []string{"models"},
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "mode", Kind: operation.KindEnum, Enum: enumValues(allModes...), Default: json.RawMessage(`"offline_replay"`), Summary: "execution mode (offline_replay or live_ab)"},
					{Name: "agent_id", Kind: operation.KindString, Default: json.RawMessage(`"main"`), MinLength: 1, MaxLength: MaxAgentIDBytes, Summary: "target agent identifier"},
					{Name: "category", Kind: operation.KindEnum, Enum: enumValues(allCategories...), Summary: "filter active fixtures by category"},
					{Name: "fixture", Kind: operation.KindStrings, MaxLength: 64, Summary: "specific fixture IDs or slugs to run"},
					{Name: "trials", Kind: operation.KindInteger, Minimum: ptrInt64(MinTrials), Maximum: ptrInt64(MaxTrials), Summary: "number of trials per fixture (1..10)"},
					{Name: "k", Kind: operation.KindInteger, Minimum: ptrInt64(MinTrials), Maximum: ptrInt64(MaxTrials), Summary: "k parameter for pass@k and pass^k"},
					{Name: "baseline_variant", Kind: operation.KindJSON, Schema: json.RawMessage(`{"type":"object"}`), Summary: "baseline VariantConfig JSON"},
					{Name: "candidate_variant", Kind: operation.KindJSON, Schema: json.RawMessage(`{"type":"object"}`), Summary: "optional candidate VariantConfig JSON for interleaved A/B execution"},
					{Name: "label", Kind: operation.KindString, MaxLength: 128, Summary: "optional run label"},
					{Name: "budget_micros", Kind: operation.KindInteger, Minimum: ptrInt64(0), Maximum: ptrInt64(MaxBudgetMicros), Summary: "maximum spend in microdollars for live_ab runs"},
					{Name: "fail_on_regression", Kind: operation.KindBoolean, Default: json.RawMessage(`false`), Surfaces: []operation.Surface{operation.SurfaceCLI}, Summary: "return non-zero exit status on A/B regression"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "run_id"},
						{Name: "status"},
						{Name: "mode"},
						{Name: "verdict"},
						{Name: "pass_at_1"},
						{Name: "pass_at_k"},
						{Name: "pass_pow_k"},
						{Name: "loop_rate"},
						{Name: "cache_hit_ratio"},
						{Name: "total_cost_micros"},
						{Name: "baseline"},
						{Name: "candidate"},
						{Name: "compare"},
					},
				},
			},
			{
				ID:              "benchmarks.compare",
				Summary:         "Compare baseline and candidate benchmark runs against gate policy",
				Description:     "Evaluate two persisted benchmark runs across pass@1, pass^k, loop rate, prompt-cache hit ratio, cost, and target fixture floors.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "baseline", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 64, Summary: "baseline benchmark run identifier"},
					{Name: "candidate", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 64, Summary: "candidate benchmark run identifier"},
					{Name: "target", Kind: operation.KindStrings, MaxLength: 64, Summary: "target fixture IDs or slugs required to pass"},
					{Name: "max_pass_at_1_drop", Kind: operation.KindString, MaxLength: 16, Summary: "override max pass@1 drop in 0.00..0.50"},
					{Name: "max_pass_pow_k_drop", Kind: operation.KindString, MaxLength: 16, Summary: "override max pass^k drop in 0.00..0.50"},
					{Name: "max_loop_rate_increase", Kind: operation.KindString, MaxLength: 16, Summary: "override max loop rate increase in 0.00..0.50"},
					{Name: "max_cache_hit_ratio_drop", Kind: operation.KindString, MaxLength: 16, Summary: "override max cache hit ratio drop in 0.00..0.50"},
					{Name: "max_cost_increase_ratio", Kind: operation.KindString, MaxLength: 16, Summary: "override max cost increase ratio in 0.00..2.00"},
					{Name: "fail_on_regression", Kind: operation.KindBoolean, Default: json.RawMessage(`false`), Surfaces: []operation.Surface{operation.SurfaceCLI}, Summary: "return non-zero exit status on regression"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "comparison_id"},
						{Name: "verdict"},
						{Name: "baseline_run_id"},
						{Name: "candidate_run_id"},
						{Name: "suite_digest"},
						{Name: "pass_at_1"},
						{Name: "pass_at_k"},
						{Name: "pass_pow_k"},
						{Name: "loop_rate"},
						{Name: "cache_hit_ratio"},
						{Name: "mean_cost_micros"},
						{Name: "cost_increase_ratio"},
						{Name: "violations"},
						{Name: "missing_targets"},
					},
				},
			},
			{
				ID:            "benchmarks.retire",
				Summary:       "Soft-retire a replay benchmark fixture",
				Description:   "Soft-retire a replay benchmark fixture with an audit reason so historical benchmark evidence remains intact.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "fixture identifier or slug"},
					{Name: "reason", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxReasonBytes, Summary: "audit reason for retiring the fixture"},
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
		return nil, errorf(ErrorCodeInvalidArgument, "benchmark operations require a store")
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
		store:       deps.Store,
		runner:      deps.Runner,
		lineage:     deps.Lineage,
		limitations: deps.Limitations,
		cfg:         deps.Config.normalized(),
		vault:       deps.Vault,
		telemetry:   deps.Telemetry,
		logger:      logger,
		now:         now,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{cfg: DefaultConfig(), logger: slog.New(slog.DiscardHandler), now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: "benchmarks.capture", Handle: o.handleCapture},
		{ID: "benchmarks.activate", Handle: o.handleActivate, Preview: o.previewActivate},
		{ID: "benchmarks.list", Handle: o.handleList},
		{ID: "benchmarks.show", Handle: o.handleShow},
		{ID: "benchmarks.run", Handle: o.handleRun},
		{ID: "benchmarks.compare", Handle: o.handleCompare},
		{ID: "benchmarks.retire", Handle: o.handleRetire, Preview: o.previewRetire},
	}
}

func (o *Operations) requireStore() error {
	if o == nil || o.store == nil {
		return operation.NewError(operation.ErrorCodeSourceUnavailable, "replay benchmarks are not available")
	}
	return nil
}

func (o *Operations) handleCapture(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Slug           string `json:"slug"`
		Title          string `json:"title"`
		Category       string `json:"category"`
		SessionID      string `json:"session_id"`
		SourceSequence int64  `json:"source_sequence"`
		LimitationID   string `json:"limitation_id"`
		AgentID        string `json:"agent_id"`
		WindowEvents   int    `json:"window_events"`
		TriggerText    string `json:"trigger_text"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	surface := string(call.Caller.Surface)
	if surface == "" {
		surface = string(operation.SurfaceCLI)
	}
	deps := &CaptureDeps{
		Lineage:     o.lineage,
		Limitations: o.limitations,
		Vault:       o.vault,
	}

	var captured *CapturedFixtureInput
	var err error
	switch {
	case strings.TrimSpace(in.LimitationID) != "" && strings.TrimSpace(in.SessionID) == "":
		captured, err = CaptureFromLimitation(ctx, deps, &CaptureLimitationRequest{
			Slug:          in.Slug,
			Title:         in.Title,
			Category:      in.Category,
			LimitationID:  in.LimitationID,
			CallerOwnerID: ownerID,
			WindowEvents:  in.WindowEvents,
			Surface:       surface,
		})
	case strings.TrimSpace(in.SessionID) != "":
		if in.SourceSequence < 0 {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidArgument, "source_sequence must not be negative"))
		}
		captured, err = CaptureFromSession(ctx, deps, &CaptureSessionRequest{
			Slug:           in.Slug,
			Title:          in.Title,
			Category:       in.Category,
			AgentID:        in.AgentID,
			LimitationID:   in.LimitationID,
			SessionID:      in.SessionID,
			SourceSequence: uint64(in.SourceSequence),
			CallerOwnerID:  ownerID,
			WindowEvents:   in.WindowEvents,
			TriggerText:    in.TriggerText,
			Surface:        surface,
		})
	default:
		return operation.Result{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidArgument, "either session_id or limitation_id is required"))
	}
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}

	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		created, storeErr := o.store.Capture(txCtx, captured)
		if storeErr != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](storeErr)
		}
		return operation.JSONResult(map[string]any{
			"id":                  created.ID,
			"slug":                created.Slug,
			"status":              created.Status,
			"category":            created.Category,
			"content_digest":      created.ContentDigest,
			"source_session_hash": created.SourceSessionHash,
			"source_sequence":     created.SourceSequence,
			"source_tainted":      created.SourceTainted,
		})
	})
}

func (o *Operations) previewActivate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireStore(); err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	f, err := o.store.GetByIDOrSlug(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](err)
	}
	if f.Status != StatusProposed {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidState, "fixture %q is %s, not proposed", f.Slug, f.Status))
	}
	digest := PreviewDigest(&f)
	summary := fmt.Sprintf("Activate benchmark fixture %q (%s) digest=%s source_tainted=%t", f.Slug, f.Category, digest, f.SourceTainted)
	return operation.Preview{
		Lines:  []string{summary},
		Digest: digest,
	}, nil
}

func (o *Operations) handleActivate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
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
		if call.PreviewDigest != "" && call.PreviewDigest != PreviewDigest(&cur) {
			return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale, errorf(ErrorCodeConflict, "benchmark fixture changed since preview"))
		}
		updated, err := o.store.Activate(txCtx, &ActivateInput{
			ID:      cur.ID,
			Surface: surface,
			Reason:  "owner confirmed activation",
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(map[string]any{
			"id":             updated.ID,
			"slug":           updated.Slug,
			"status":         updated.Status,
			"content_digest": updated.ContentDigest,
			"source_tainted": updated.SourceTainted,
		})
	})
}

func (o *Operations) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Status       string `json:"status"`
		Category     string `json:"category"`
		AgentID      string `json:"agent_id"`
		LimitationID string `json:"limitation_id"`
		Limit        int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	fixtures, err := o.store.List(ctx, &ListFilter{
		Status:       in.Status,
		Category:     in.Category,
		AgentID:      in.AgentID,
		LimitationID: in.LimitationID,
		Limit:        in.Limit,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	rows := make([]map[string]any, 0, len(fixtures))
	for i := range fixtures {
		f := &fixtures[i]
		rows = append(rows, map[string]any{
			"id":             f.ID,
			"slug":           f.Slug,
			"status":         f.Status,
			"category":       f.Category,
			"agent_id":       f.AgentID,
			"limitation_id":  f.LimitationID,
			"source_tainted": f.SourceTainted,
			"version":        f.Version,
			"title":          f.Title,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) handleShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		ID   string `json:"id"`
		Runs int    `json:"runs"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	f, err := o.store.GetByIDOrSlug(ctx, in.ID)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	var spec FixtureSpec
	_ = json.Unmarshal(f.FixtureJSON, &spec)
	recent, err := o.store.RecentFixtureTrials(ctx, f.ID, in.Runs)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return operation.JSONResult(map[string]any{
		"id":                  f.ID,
		"slug":                f.Slug,
		"title":               f.Title,
		"status":              f.Status,
		"category":            f.Category,
		"agent_id":            f.AgentID,
		"limitation_id":       f.LimitationID,
		"source_session_hash": f.SourceSessionHash,
		"source_sequence":     f.SourceSequence,
		"source_event_digest": f.SourceEventDigest,
		"source_tainted":      f.SourceTainted,
		"content_digest":      f.ContentDigest,
		"expectation":         spec.Expectation,
		"recent_trials":       recent,
	})
}

func (o *Operations) handleRun(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
	}
	if o.runner == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "benchmark runner is not available")
	}
	var in struct {
		Mode             string          `json:"mode"`
		AgentID          string          `json:"agent_id"`
		Category         string          `json:"category"`
		Fixture          []string        `json:"fixture"`
		Trials           int             `json:"trials"`
		K                int             `json:"k"`
		BaselineVariant  json.RawMessage `json:"baseline_variant"`
		CandidateVariant json.RawMessage `json:"candidate_variant"`
		Label            string          `json:"label"`
		BudgetMicros     *int64          `json:"budget_micros"`
		FailOnRegression bool            `json:"fail_on_regression"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var baseVariant *VariantConfig
	if len(in.BaselineVariant) > 0 && string(in.BaselineVariant) != "null" {
		var v VariantConfig
		if err := json.Unmarshal(in.BaselineVariant, &v); err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](wrapError(ErrorCodeInvalidArgument, "decode baseline_variant", err))
		}
		baseVariant = &v
	}
	var candVariant *VariantConfig
	if len(in.CandidateVariant) > 0 && string(in.CandidateVariant) != "null" {
		var v VariantConfig
		if err := json.Unmarshal(in.CandidateVariant, &v); err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](wrapError(ErrorCodeInvalidArgument, "decode candidate_variant", err))
		}
		candVariant = &v
	}

	if candVariant != nil {
		abReport, err := o.runner.RunAB(ctx, &RunABRequest{
			Mode:             in.Mode,
			AgentID:          in.AgentID,
			Category:         in.Category,
			Fixtures:         in.Fixture,
			Label:            in.Label,
			BaselineVariant:  baseVariant,
			CandidateVariant: candVariant,
			Trials:           in.Trials,
			K:                in.K,
			BudgetMicros:     in.BudgetMicros,
			Surface:          string(call.Caller.Surface),
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if in.FailOnRegression && call.Caller.Surface == operation.SurfaceCLI && abReport.Compare.Verdict != VerdictPass {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeRegressionDetected, "%s", FormatRegressionDetail(&abReport.Compare)))
		}
		return operation.JSONResult(map[string]any{
			"run_id":            abReport.Candidate.RunID,
			"status":            abReport.Candidate.Status,
			"mode":              abReport.Candidate.Mode,
			"verdict":           abReport.Compare.Verdict,
			"pass_at_1":         abReport.Candidate.PassAt1,
			"pass_at_k":         abReport.Candidate.PassAtK,
			"pass_pow_k":        abReport.Candidate.PassPowK,
			"loop_rate":         abReport.Candidate.LoopRate,
			"cache_hit_ratio":   abReport.Candidate.CacheHitRatio,
			"total_cost_micros": abReport.Baseline.TotalCostMicros + abReport.Candidate.TotalCostMicros,
			"baseline":          abReport.Baseline,
			"candidate":         abReport.Candidate,
			"compare":           abReport.Compare,
		})
	}

	report, err := o.runner.Run(ctx, &RunRequest{
		Mode:         in.Mode,
		AgentID:      in.AgentID,
		Category:     in.Category,
		Fixtures:     in.Fixture,
		Label:        in.Label,
		Variant:      baseVariant,
		Trials:       in.Trials,
		K:            in.K,
		BudgetMicros: in.BudgetMicros,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return operation.JSONResult(map[string]any{
		"run_id":            report.RunID,
		"status":            report.Status,
		"mode":              report.Mode,
		"verdict":           report.Status,
		"pass_at_1":         report.PassAt1,
		"pass_at_k":         report.PassAtK,
		"pass_pow_k":        report.PassPowK,
		"loop_rate":         report.LoopRate,
		"cache_hit_ratio":   report.CacheHitRatio,
		"total_cost_micros": report.TotalCostMicros,
	})
}

func (o *Operations) handleCompare(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Baseline             string   `json:"baseline"`
		Candidate            string   `json:"candidate"`
		Target               []string `json:"target"`
		MaxPassAt1Drop       string   `json:"max_pass_at_1_drop"`
		MaxPassPowKDrop      string   `json:"max_pass_pow_k_drop"`
		MaxLoopRateIncrease  string   `json:"max_loop_rate_increase"`
		MaxCacheHitRatioDrop string   `json:"max_cache_hit_ratio_drop"`
		MaxCostIncreaseRatio string   `json:"max_cost_increase_ratio"`
		FailOnRegression     bool     `json:"fail_on_regression"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}

	policy := o.cfg.Gate
	if err := applyFloatOverride(&policy.MaxPassAt1Drop, in.MaxPassAt1Drop, "max_pass_at_1_drop"); err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if err := applyFloatOverride(&policy.MaxPassPowKDrop, in.MaxPassPowKDrop, "max_pass_pow_k_drop"); err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if err := applyFloatOverride(&policy.MaxLoopRateIncrease, in.MaxLoopRateIncrease, "max_loop_rate_increase"); err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if err := applyFloatOverride(&policy.MaxCacheHitRatioDrop, in.MaxCacheHitRatioDrop, "max_cache_hit_ratio_drop"); err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if err := applyFloatOverride(&policy.MaxCostIncreaseRatio, in.MaxCostIncreaseRatio, "max_cost_increase_ratio"); err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}

	report, err := CompareRuns(ctx, o.store, policy, &CompareRequest{
		BaselineRunID:  in.Baseline,
		CandidateRunID: in.Candidate,
		Targets:        in.Target,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if o.telemetry != nil {
		surface := string(call.Caller.Surface)
		if surface == "" {
			surface = string(operation.SurfaceCLI)
		}
		o.telemetry.RecordBenchmarkABVerdict(ctx, report.Verdict, surface)
	}
	if in.FailOnRegression && call.Caller.Surface == operation.SurfaceCLI && report.Verdict != VerdictPass {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeRegressionDetected, "%s", FormatRegressionDetail(report)))
	}
	return operation.JSONResult(report)
}

func (o *Operations) previewRetire(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireStore(); err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	f, err := o.store.GetByIDOrSlug(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](err)
	}
	if f.Status == StatusRetired {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](errorf(ErrorCodeInvalidState, "fixture %q is already retired", f.Slug))
	}
	digest := PreviewDigest(&f)
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("Soft-retire benchmark fixture %q digest=%s reason=%q", f.Slug, digest, in.Reason)},
		Digest: digest,
	}, nil
}

func (o *Operations) handleRetire(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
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
		if call.PreviewDigest != "" && call.PreviewDigest != PreviewDigest(&cur) {
			return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale, errorf(ErrorCodeConflict, "benchmark fixture changed since preview"))
		}
		updated, err := o.store.Retire(txCtx, &RetireInput{
			ID:      cur.ID,
			Reason:  in.Reason,
			Surface: surface,
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(map[string]any{
			"id":             updated.ID,
			"slug":           updated.Slug,
			"status":         updated.Status,
			"retired_reason": updated.RetiredReason,
		})
	})
}

func applyFloatOverride(dst *float64, raw, field string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return errorf(ErrorCodeInvalidArgument, "invalid float for %s", field)
	}
	*dst = v
	return nil
}
