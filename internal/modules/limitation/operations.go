package limitation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/telemetry"
)

const GroupName = "limitations"

var (
	allCategories = []string{
		CategoryMissingCapability,
		CategoryToolFailure,
		CategoryUnsupportedSource,
		CategoryPolicyBlock,
		CategoryBudgetLimit,
		CategoryApprovalFriction,
		CategoryOwnerCorrection,
		CategoryOther,
	}
	reportCategories = []string{
		CategoryMissingCapability,
		CategoryToolFailure,
		CategoryUnsupportedSource,
		CategoryBudgetLimit,
		CategoryOther,
	}
	allStatuses = []string{
		StatusOpen,
		StatusWanted,
		StatusByDesign,
		StatusResolved,
		StatusNotAProblem,
		StatusDoNotPursue,
	}
	listStatuses = []string{
		StatusOpen,
		StatusWanted,
		StatusByDesign,
		StatusResolved,
		StatusNotAProblem,
		StatusDoNotPursue,
		"all",
	}
	allSeverities    = []string{SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical}
	reportSeverities = []string{SeverityLow, SeverityMedium, SeverityHigh}
	listSources      = []string{OriginObserved, OriginSelfReport, OriginOwner, "all"}
	listSorts        = []string{"rank", "frequency", "recent", "severity"}
	addStatuses      = []string{StatusWanted, StatusOpen}
)

type PromoteEvalRequest struct {
	Slug            string
	Title           string
	CapabilityGroup string
	AgentID         string
	LimitationID    string
	Kind            string
	Spec            json.RawMessage
	Surface         string
}

type PromoteEvalPreview struct {
	ContentDigest string
}

type PromotedEvalCase struct {
	ID            string
	Slug          string
	Status        string
	ContentDigest string
}

type EvalPromoter interface {
	ValidatePromoteSpec(ctx context.Context, req *PromoteEvalRequest) (PromoteEvalPreview, error)
	CreateActiveFromLimitation(ctx context.Context, req *PromoteEvalRequest) (PromotedEvalCase, error)
	IsCaseRetired(ctx context.Context, caseID string) (bool, error)
}

type OperationDeps struct {
	Store     *SQLiteStore
	Config    *Config
	Vault     *secret.Vault
	Logger    *slog.Logger
	Telemetry *telemetry.LimitationRecorder
	Promoter  EvalPromoter
	Now       func() time.Time
}

type Operations struct {
	store     *SQLiteStore
	cfg       *Config
	vault     *secret.Vault
	logger    *slog.Logger
	telemetry *telemetry.LimitationRecorder
	promoter  EvalPromoter
	now       func() time.Time
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "failed tools, missing capabilities, and turn errors are recorded automatically in the limitation journal",
		},
	}
}

func enumValues(values ...string) []operation.EnumValue {
	out := make([]operation.EnumValue, len(values))
	for i, v := range values {
		out[i] = operation.EnumValue{Value: v}
	}
	return out
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect, report, and triage recorded Aura limitations",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              "limitations.list",
				Summary:         "List recorded limitations ranked by owner impact",
				Description:     "List limitation entries filtered by status, category, capability group, or source, ranked deterministically by impact.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "status", Kind: operation.KindEnum, Enum: enumValues(listStatuses...), Default: json.RawMessage(`"open"`), Summary: "filter by limitation status"},
					{Name: "category", Kind: operation.KindEnum, Enum: enumValues(allCategories...), Summary: "filter by limitation category"},
					{Name: "capability_group", Kind: operation.KindString, MaxLength: MaxGroupBytes, Summary: "filter by capability group"},
					{Name: "source", Kind: operation.KindEnum, Enum: enumValues(listSources...), Default: json.RawMessage(`"all"`), Summary: "filter by limitation origin"},
					{Name: "include_tainted", Kind: operation.KindBoolean, Default: json.RawMessage(`false`), Summary: "include quarantined tainted self-reports"},
					{Name: "sort", Kind: operation.KindEnum, Enum: enumValues(listSorts...), Default: json.RawMessage(`"rank"`), Summary: "ordering for listed limitations"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(100), Default: json.RawMessage(`20`), Summary: "maximum number of entries to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "category"},
						{Name: "capability_group"},
						{Name: "severity"},
						{Name: "count"},
						{Name: "rank_score"},
						{Name: "origin"},
						{Name: "tainted"},
						{Name: "summary"},
						{Name: "eval_case_id"},
						{Name: "last_seen_at"},
					},
				},
			},
			{
				ID:              "limitations.show",
				Summary:         "Show full details and recent occurrences for a limitation",
				Description:     "Inspect a single limitation entry, its triage state, and recent occurrences.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "limitation entry identifier"},
					{Name: "occurrences", Kind: operation.KindInteger, Minimum: ptrInt64(0), Maximum: ptrInt64(20), Default: json.RawMessage(`5`), Summary: "number of recent occurrences to include"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "category"},
						{Name: "capability_group"},
						{Name: "severity"},
						{Name: "count"},
						{Name: "rank_score"},
						{Name: "origin"},
						{Name: "tainted"},
						{Name: "summary"},
						{Name: "detail"},
						{Name: "triage_note"},
						{Name: "eval_case_id"},
						{Name: "recent_occurrences"},
					},
				},
			},
			{
				ID:              "limitations.summary",
				Summary:         "Summarize limitation counts and top open items over a time window",
				Description:     "Summarize status/category counts, quarantined tainted count, top open items, and recently resolved limitations.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "since", Kind: operation.KindDuration, Default: json.RawMessage(`"168h"`), Summary: "lookback window duration"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(20), Default: json.RawMessage(`5`), Summary: "maximum items in top_open and recently_resolved"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "window"},
						{Name: "counts_by_status"},
						{Name: "counts_by_category"},
						{Name: "quarantined_tainted_count"},
						{Name: "top_open"},
						{Name: "recently_resolved"},
					},
				},
			},
			{
				ID:            "limitations.report",
				Summary:       "Record an agent self-reported limitation",
				Description:   "Record a structured limitation noticed during an owner turn; rate-limited and taint-quarantined when invoked on tainted turns.",
				Exposure:      operation.ExposureAgent,
				Surfaces:      []operation.Surface{operation.SurfaceAgent},
				SurfaceReason: "agent self-report; owners use limitations.add",
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "capability_group", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxGroupBytes, Summary: "capability group identifier"},
					{Name: "category", Kind: operation.KindEnum, Required: true, Enum: enumValues(reportCategories...), Summary: "limitation category"},
					{Name: "topic", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 64, Summary: "stable topic key for clustering"},
					{Name: "summary", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: MaxSummaryBytes, Summary: "concise summary of the limitation"},
					{Name: "detail", Kind: operation.KindString, MaxLength: MaxDetailBytes, Summary: "optional additional detail"},
					{Name: "severity", Kind: operation.KindEnum, Enum: enumValues(reportSeverities...), Default: json.RawMessage(`"medium"`), Summary: "estimated severity"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "created"},
						{Name: "occurrence_count"},
						{Name: "tainted"},
					},
				},
			},
			{
				ID:          "limitations.add",
				Summary:     "Record an owner-authored limitation entry",
				Description: "Create or increment a limitation entry directly from the owner via CLI or direct chat.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "summary", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: MaxSummaryBytes, Summary: "concise summary of the limitation"},
					{Name: "capability_group", Kind: operation.KindString, Default: json.RawMessage(`"general"`), MinLength: 1, MaxLength: MaxGroupBytes, Summary: "capability group identifier"},
					{Name: "category", Kind: operation.KindEnum, Enum: enumValues(allCategories...), Default: json.RawMessage(`"missing_capability"`), Summary: "limitation category"},
					{Name: "severity", Kind: operation.KindEnum, Enum: enumValues(allSeverities...), Default: json.RawMessage(`"medium"`), Summary: "limitation severity"},
					{Name: "status", Kind: operation.KindEnum, Enum: enumValues(addStatuses...), Default: json.RawMessage(`"wanted"`), Summary: "initial triage status"},
					{Name: "detail", Kind: operation.KindString, MaxLength: MaxDetailBytes, Summary: "optional additional detail"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "severity"},
						{Name: "capability_group"},
					},
				},
			},
			{
				ID:          "limitations.triage",
				Summary:     "Update a limitation's triage status, severity, or note",
				Description: "Transition a limitation entry's status/severity, record an immutable triage event, and clear any taint quarantine.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "limitation entry identifier"},
					{Name: "status", Kind: operation.KindEnum, Required: true, Position: 2, Enum: enumValues(allStatuses...), Summary: "target triage status"},
					{Name: "severity", Kind: operation.KindEnum, Enum: enumValues(allSeverities...), Summary: "optional updated severity"},
					{Name: "capability_group", Kind: operation.KindString, MaxLength: MaxGroupBytes, Summary: "optional updated capability group"},
					{Name: "note", Kind: operation.KindString, MaxLength: MaxTriageNoteBytes, Summary: "optional triage note"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "from_status"},
						{Name: "to_status"},
						{Name: "severity"},
						{Name: "tainted_cleared"},
					},
				},
			},
			{
				ID:           "limitations.promote-eval",
				Summary:      "Promote a limitation into an active capability evaluation case",
				Description:  "Atomically create an active capability evaluation case and link it to a limitation entry after owner confirmation.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "limitation entry identifier"},
					{Name: "slug", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 64, Summary: "unique evaluation case slug"},
					{Name: "title", Kind: operation.KindString, MaxLength: 160, Summary: "optional evaluation case title (defaults to limitation summary)"},
					{Name: "agent_id", Kind: operation.KindString, Default: json.RawMessage(`"main"`), MinLength: 1, MaxLength: 64, Summary: "target agent identifier"},
					{Name: "kind", Kind: operation.KindEnum, Required: true, Enum: enumValues("deterministic", "rubric"), Summary: "evaluation case kind"},
					{Name: "spec", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "evaluation case specification JSON"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "limitation_id"},
						{Name: "eval_case_id"},
						{Name: "slug"},
						{Name: "status"},
						{Name: "content_digest"},
					},
				},
			},
		},
	}
}

func ptrInt64(v int64) *int64 { return &v }

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "limitation operations require a store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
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
		store:     deps.Store,
		cfg:       cfg,
		vault:     deps.Vault,
		logger:    logger,
		telemetry: deps.Telemetry,
		promoter:  deps.Promoter,
		now:       now,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{cfg: Default(), logger: slog.New(slog.DiscardHandler), now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: "limitations.list", Handle: o.handleList},
		{ID: "limitations.show", Handle: o.handleShow},
		{ID: "limitations.summary", Handle: o.handleSummary},
		{ID: "limitations.report", Handle: o.handleReport, RateLimit: o.checkReportRateLimit},
		{ID: "limitations.add", Handle: o.handleAdd},
		{ID: "limitations.triage", Handle: o.handleTriage},
		{ID: "limitations.promote-eval", Handle: o.handlePromoteEval, Preview: o.previewPromoteEval},
	}
}

func (o *Operations) checkReportRateLimit(ctx context.Context, call *operation.Call) error {
	if o == nil || o.store == nil {
		return operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	if call != nil && call.IdempotencyKey != "" {
		exists, err := o.store.HasSelfReportKey(ctx, call.IdempotencyKey)
		if err != nil {
			return operation.ModuleFailure[ErrorCode](err)
		}
		if exists {
			return nil
		}
	}
	sessionID := ""
	if call != nil {
		sessionID = call.Caller.SessionID
	}
	since := o.now().UTC().Add(-time.Hour)
	sessionCount, globalCount, err := o.store.CountSelfReportsSince(ctx, sessionID, since)
	if err != nil {
		return operation.ModuleFailure[ErrorCode](err)
	}
	if sessionID != "" && sessionCount >= o.cfg.AgentReportsPerSessionHour {
		o.telemetry.RecordRateLimited(ctx, "session")
		return operation.NotPerformed(string(ErrorCodeRateLimited), errorf(ErrorCodeRateLimited, "session self-report rate limit reached"))
	}
	if globalCount >= o.cfg.AgentReportsPerHour {
		o.telemetry.RecordRateLimited(ctx, "global")
		return operation.NotPerformed(string(ErrorCodeRateLimited), errorf(ErrorCodeRateLimited, "global self-report rate limit reached"))
	}
	return nil
}

func (o *Operations) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	var in struct {
		Status          string `json:"status"`
		Category        string `json:"category"`
		CapabilityGroup string `json:"capability_group"`
		Source          string `json:"source"`
		IncludeTainted  bool   `json:"include_tainted"`
		Sort            string `json:"sort"`
		Limit           int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	entries, err := o.store.List(ctx, &ListFilter{
		Status:          in.Status,
		Category:        in.Category,
		CapabilityGroup: in.CapabilityGroup,
		Source:          in.Source,
		IncludeTainted:  in.IncludeTainted,
		Sort:            in.Sort,
		Limit:           in.Limit,
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if entries == nil {
		entries = []Entry{}
	}
	return operation.JSONResult(map[string]any{"rows": entries})
}

func (o *Operations) handleShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	var in struct {
		ID          string `json:"id"`
		Occurrences int    `json:"occurrences"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	detail, err := o.store.Show(ctx, in.ID, in.Occurrences)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return operation.JSONResult(detail)
}

func (o *Operations) handleSummary(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	var in struct {
		Since string `json:"since"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	since := 168 * time.Hour
	if in.Since != "" {
		parsed, err := time.ParseDuration(in.Since)
		if err != nil || parsed < time.Hour || parsed > 8760*time.Hour {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "since must be a duration between 1h and 8760h")
		}
		since = parsed
	}
	report, err := o.store.Summary(ctx, since, in.Limit)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return operation.JSONResult(report)
}

func (o *Operations) handleReport(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	var in struct {
		CapabilityGroup string `json:"capability_group"`
		Category        string `json:"category"`
		Topic           string `json:"topic"`
		Summary         string `json:"summary"`
		Detail          string `json:"detail"`
		Severity        string `json:"severity"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if !groupPattern.MatchString(in.CapabilityGroup) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "capability_group must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	if !topicPattern.MatchString(in.Topic) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "topic must match ^[a-z0-9][a-z0-9_-]{0,63}$")
	}
	summary, err := ValidateExplicitText("summary", in.Summary, MaxSummaryBytes, true, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	detail, err := ValidateExplicitText("detail", in.Detail, MaxDetailBytes, false, true, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	severity := in.Severity
	if severity == "" {
		severity = SeverityMedium
	}

	signalKind := SignalAgentSelfReport
	tainted := call.Caller.Tainted
	taintSource := ""
	if tainted {
		signalKind = SignalAgentSelfReportTainted
		taintSource = sanitizeMetaString(call.Caller.TaintSource, MaxTaintBytes)
	}

	var rec RecordResult
	committed := false
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if err := o.checkReportRateLimit(txCtx, call); err != nil {
			return operation.Result{}, err
		}
		res, err := o.store.Record(txCtx, &RecordInput{
			Category:          in.Category,
			CapabilityGroup:   in.CapabilityGroup,
			SignalKind:        signalKind,
			SubjectKey:        in.Topic,
			Origin:            OriginSelfReport,
			Status:            StatusOpen,
			Severity:          severity,
			Summary:           summary,
			Detail:            detail,
			EntryTainted:      tainted,
			EntryTaintSource:  taintSource,
			OccurrenceTainted: tainted,
			OccurrenceTaint:   taintSource,
			PrincipalClass:    principal.ClassOwner,
			AgentID:           sanitizeMetaString(call.Caller.AgentID, 64),
			TurnOrigin:        sanitizeMetaString(call.Caller.Origin, 64),
			SessionID:         call.Caller.SessionID,
			TurnID:            call.Caller.TurnID,
			IdempotencyKey:    sanitizeMetaString(call.IdempotencyKey, 256),
			MaxOccurrences:    o.cfg.MaxOccurrencesPerEntry,
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		rec = res
		committed = true
		return operation.JSONResult(map[string]any{
			"id":               res.ID,
			"created":          res.Created,
			"occurrence_count": res.OccurrenceCount,
			"tainted":          res.Tainted,
		})
	})
	if err != nil {
		return operation.Result{}, err
	}
	if committed && !rec.Deduplicated {
		o.telemetry.RecordLimitation(ctx, OriginSelfReport, in.Category, rec.Status, rec.Tainted)
	}
	return result, nil
}

func (o *Operations) handleAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	var in struct {
		Summary         string `json:"summary"`
		CapabilityGroup string `json:"capability_group"`
		Category        string `json:"category"`
		Severity        string `json:"severity"`
		Status          string `json:"status"`
		Detail          string `json:"detail"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if !groupPattern.MatchString(in.CapabilityGroup) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "capability_group must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	summary, err := ValidateExplicitText("summary", in.Summary, MaxSummaryBytes, true, false, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	detail, err := ValidateExplicitText("detail", in.Detail, MaxDetailBytes, false, true, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	subject := sanitizeMetaString(strings.ToLower(summary), MaxSubjectKeyBytes)

	var rec RecordResult
	committed := false
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, err := o.store.Record(txCtx, &RecordInput{
			Category:        in.Category,
			CapabilityGroup: in.CapabilityGroup,
			SignalKind:      SignalOwnerManual,
			SubjectKey:      subject,
			Origin:          OriginOwner,
			Status:          in.Status,
			Severity:        in.Severity,
			Summary:         summary,
			Detail:          detail,
			PrincipalClass:  principal.ClassOwner,
			AgentID:         sanitizeMetaString(call.Caller.AgentID, 64),
			TurnOrigin:      sanitizeMetaString(call.Caller.Origin, 64),
			SessionID:       call.Caller.SessionID,
			TurnID:          call.Caller.TurnID,
			IdempotencyKey:  sanitizeMetaString(call.IdempotencyKey, 256),
			MaxOccurrences:  o.cfg.MaxOccurrencesPerEntry,
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		rec = res
		committed = true
		return operation.JSONResult(map[string]any{
			"id":               res.ID,
			"status":           res.Status,
			"severity":         res.Severity,
			"capability_group": in.CapabilityGroup,
		})
	})
	if err != nil {
		return operation.Result{}, err
	}
	if committed && !rec.Deduplicated {
		o.telemetry.RecordLimitation(ctx, OriginOwner, in.Category, rec.Status, false)
	}
	return result, nil
}

func (o *Operations) handleTriage(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "limitation journal is not available")
	}
	var in struct {
		ID              string `json:"id"`
		Status          string `json:"status"`
		Severity        string `json:"severity"`
		CapabilityGroup string `json:"capability_group"`
		Note            string `json:"note"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if in.CapabilityGroup != "" && !groupPattern.MatchString(in.CapabilityGroup) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "capability_group must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	note, err := ValidateExplicitText("note", in.Note, MaxTriageNoteBytes, false, true, o.vault)
	if err != nil {
		return operation.Result{}, wrapExplicitValidationErr(err)
	}
	surface := string(call.Caller.Surface)
	if surface != string(operation.SurfaceCLI) && surface != string(operation.SurfaceChat) {
		surface = string(operation.SurfaceCLI)
	}

	var triageRes *TriageResult
	committed := false
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, err := o.store.Triage(txCtx, &TriageInput{
			ID:              in.ID,
			Surface:         surface,
			Status:          in.Status,
			Severity:        in.Severity,
			CapabilityGroup: in.CapabilityGroup,
			Note:            note,
		})
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		triageRes = res
		committed = true
		return operation.JSONResult(res)
	})
	if err != nil {
		return operation.Result{}, err
	}
	if committed && triageRes != nil {
		o.telemetry.RecordTriage(ctx, triageRes.ToStatus)
	}
	return result, nil
}

type promoteEvalInput struct {
	ID      string          `json:"id"`
	Slug    string          `json:"slug"`
	Title   string          `json:"title"`
	AgentID string          `json:"agent_id"`
	Kind    string          `json:"kind"`
	Spec    json.RawMessage `json:"spec"`
}

func promotePreviewDigest(entry *Entry, req *PromoteEvalRequest, contentDigest string) string {
	h := sha256.New()
	for _, part := range []string{
		entry.ID,
		entry.Status,
		entry.EvalCaseID,
		strconv.FormatBool(entry.Tainted),
		entry.TaintSource,
		entry.Summary,
		req.Slug,
		req.Title,
		req.AgentID,
		req.Kind,
		contentDigest,
	} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (o *Operations) preparePromote(ctx context.Context, call *operation.Call) (*Entry, *PromoteEvalRequest, string, error) {
	if o == nil || o.store == nil || o.promoter == nil {
		return nil, nil, "", operation.NewError(operation.ErrorCodeSourceUnavailable, "capability evaluation promotion is not available")
	}
	var in promoteEvalInput
	if err := call.Decode(&in); err != nil {
		return nil, nil, "", err
	}
	if !groupPattern.MatchString(in.Slug) {
		return nil, nil, "", operation.NewError(operation.ErrorCodeInputInvalid, "slug must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	agentID := in.AgentID
	if agentID == "" {
		agentID = "main"
	}
	if !groupPattern.MatchString(agentID) {
		return nil, nil, "", operation.NewError(operation.ErrorCodeInputInvalid, "agent_id must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	detail, err := o.store.Show(ctx, in.ID, 0)
	if err != nil {
		return nil, nil, "", operation.ModuleFailure[ErrorCode](err)
	}
	entry := &detail.Entry
	if entry.EvalCaseID != "" {
		retired, err := o.promoter.IsCaseRetired(ctx, entry.EvalCaseID)
		if err != nil {
			return nil, nil, "", operation.ModuleFailure[ErrorCode](err)
		}
		if !retired {
			return nil, nil, "", operation.NotPerformed(string(ErrorCodeAlreadyLinked), errorf(ErrorCodeAlreadyLinked, "limitation %q is already linked to active eval case %q", entry.ID, entry.EvalCaseID))
		}
	}
	title := in.Title
	if strings.TrimSpace(title) == "" {
		title = truncateUTF8(entry.Summary, 160)
	}
	validatedTitle, err := ValidateExplicitText("title", title, 160, true, false, o.vault)
	if err != nil {
		return nil, nil, "", wrapExplicitValidationErr(err)
	}
	surface := string(call.Caller.Surface)
	if surface != string(operation.SurfaceCLI) && surface != string(operation.SurfaceChat) {
		surface = string(operation.SurfaceCLI)
	}
	req := &PromoteEvalRequest{
		Slug:            in.Slug,
		Title:           validatedTitle,
		CapabilityGroup: entry.CapabilityGroup,
		AgentID:         agentID,
		LimitationID:    entry.ID,
		Kind:            in.Kind,
		Spec:            in.Spec,
		Surface:         surface,
	}
	preview, err := o.promoter.ValidatePromoteSpec(ctx, req)
	if err != nil {
		return nil, nil, "", err
	}
	return entry, req, preview.ContentDigest, nil
}

func (o *Operations) previewPromoteEval(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	entry, req, contentDigest, err := o.preparePromote(ctx, call)
	if err != nil {
		return operation.Preview{}, err
	}
	taintLine := fmt.Sprintf("tainted=false kind=%s agent=%s", req.Kind, req.AgentID)
	if entry.Tainted {
		taintLine = fmt.Sprintf("tainted=true taint_source=%q kind=%s agent=%s", entry.TaintSource, req.Kind, req.AgentID)
	}
	lines := []string{
		fmt.Sprintf("promote limitation %s -> eval case %s", entry.ID, req.Slug),
		fmt.Sprintf("summary=%q", entry.Summary),
		taintLine,
		"content_digest=" + contentDigest,
	}
	return operation.Preview{
		Lines:  lines,
		Digest: promotePreviewDigest(entry, req, contentDigest),
	}, nil
}

func (o *Operations) handlePromoteEval(ctx context.Context, call *operation.Call) (operation.Result, error) {
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		entry, req, contentDigest, err := o.preparePromote(txCtx, call)
		if err != nil {
			return operation.Result{}, err
		}
		curDigest := promotePreviewDigest(entry, req, contentDigest)
		if call.PreviewDigest != "" && call.PreviewDigest != curDigest {
			return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale, errorf(ErrorCodeInvalidArgument, "limitation changed since preview"))
		}
		promoted, err := o.promoter.CreateActiveFromLimitation(txCtx, req)
		if err != nil {
			return operation.Result{}, err
		}
		if err := o.store.LinkEvalCase(txCtx, entry.ID, promoted.ID, req.Surface); err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		return operation.JSONResult(map[string]any{
			"limitation_id":  entry.ID,
			"eval_case_id":   promoted.ID,
			"slug":           promoted.Slug,
			"status":         promoted.Status,
			"content_digest": promoted.ContentDigest,
		})
	})
}

func wrapExplicitValidationErr(err error) error {
	if err == nil {
		return nil
	}
	if fault.HasCode(err, ErrorCodeSecretDetected) {
		return operation.NotPerformed(string(ErrorCodeSecretDetected), err)
	}
	return fault.Wrap(operation.ErrorCodeInputInvalid, err.Error(), err)
}
