package selfimprove

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	OpStatus  = "improve.status"
	OpList    = "improve.list"
	OpShow    = "improve.show"
	OpRuns    = "improve.runs"
	OpZone    = "improve.zone"
	OpControl = "improve.control"
	OpRun     = "improve.run"
	OpDecide  = "improve.decide"
	OpUndo    = "improve.undo"
)

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "when enabled, Aura proposes, proves, reviews, and reports reversible runtime improvements from the limitation journal",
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

func ptrInt64(v int64) *int64 {
	return &v
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect and control Aura's measured runtime self-improvement loop",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              OpStatus,
				Summary:         "Inspect self-improvement loop state, zones, counts, and budget",
				Description:     "Reports whether the self-improvement loop is enabled or paused, current freedom levels per zone, active proposal counts, last cycle times, and self_improvement budget pool status.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "enabled"},
						{Name: "paused"},
						{Name: "pause_reason"},
						{Name: "zones"},
						{Name: "cycle_interval"},
						{Name: "curation_interval"},
						{Name: "last_cycle_at"},
						{Name: "last_curation_at"},
						{Name: "active_proposals"},
						{Name: "awaiting_approval"},
						{Name: "deferred_pin"},
						{Name: "promoted_total"},
						{Name: "budget_pool_status"},
					},
				},
			},
			{
				ID:              OpList,
				Summary:         "List self-improvement proposals by status, zone, or limitation",
				Description:     "Lists recorded self-improvement proposals ordered by most recently updated.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{
						Name: "status", Kind: operation.KindEnum, Summary: "proposal status filter",
						Enum:    enumValues("all", "active", StatusProposed, StatusAwaitingApproval, StatusDeferredPin, StatusPromoted, StatusRejected, StatusFailed, StatusExpired, StatusRolledBack),
						Default: json.RawMessage(`"active"`),
					},
					{
						Name: "zone", Kind: operation.KindEnum, Summary: "improvement zone filter",
						Enum: enumValues(ZoneSkills, ZoneRoutines, ZoneInstructions, ZoneCuration, ZoneConfiguration, ZoneUpstream),
					},
					{Name: "limitation_id", Kind: operation.KindString, MaxLength: 64, Summary: "filter by linked limitation ID"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(100), Default: json.RawMessage(`20`), Summary: "maximum proposals to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "zone"},
						{Name: "kind"},
						{Name: "target_key"},
						{Name: "limitation_id"},
						{Name: "reviewer_verdict"},
						{Name: "requires_owner_approval"},
						{Name: "cost_micros"},
						{Name: "title"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:              OpShow,
				Summary:         "Show full details, evidence, and audit events for a proposal",
				Description:     "Shows full proposal metadata, candidate artifact payload, evaluation comparison, reviewer verdict, approval token, and transition history.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "proposal ID"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "pending_pin_action"},
						{Name: "zone"},
						{Name: "kind"},
						{Name: "target_key"},
						{Name: "title"},
						{Name: "rationale"},
						{Name: "artifact"},
						{Name: "eval_compare"},
						{Name: "reviewer_verdict"},
						{Name: "reviewer_rationale"},
						{Name: "approval_token_id"},
						{Name: "proposed_eval_case_id"},
						{Name: "events"},
					},
				},
			},
			{
				ID:              OpRuns,
				Summary:         "List recent self-improvement cycle execution logs",
				Description:     "Lists recent scheduled and manual self-improvement propose, curate, and deferred retry cycles.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "limit", Kind: operation.KindInteger, Minimum: ptrInt64(1), Maximum: ptrInt64(50), Default: json.RawMessage(`20`), Summary: "maximum cycle logs to return"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "kind"},
						{Name: "outcome"},
						{Name: "limitations_inspected"},
						{Name: "proposals_created"},
						{Name: "proposals_promoted"},
						{Name: "cost_micros"},
						{Name: "reason"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:           OpZone,
				Summary:      "Change freedom level for a self-improvement zone",
				Description:  "Updates the permitted autonomy level for one self-improvement zone after preview confirmation. Configuration is capped at propose_only.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{
						Name: "zone", Kind: operation.KindEnum, Required: true, Position: 1, Summary: "target zone",
						Enum: enumValues(ZoneSkills, ZoneRoutines, ZoneInstructions, ZoneCuration, ZoneConfiguration),
					},
					{
						Name: "level", Kind: operation.KindEnum, Required: true, Position: 2, Summary: "new freedom level",
						Enum: enumValues(LevelOff, LevelProposeOnly, LevelBuildAndApprove, LevelAutoIfProven),
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "zone"},
						{Name: "from_level"},
						{Name: "to_level"},
					},
				},
			},
			{
				ID:          OpControl,
				Summary:     "Enable, disable, pause, resume, configure, or budget the loop",
				Description: "Applies owner lifecycle and scheduling controls to the self-improvement loop and its dedicated budget pool.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name: "action", Kind: operation.KindEnum, Required: true, Position: 1, Summary: "control action",
						Enum: enumValues("enable", "disable", "pause", "resume", "configure", "budget"),
					},
					{Name: "reason", Kind: operation.KindString, MaxLength: 256, Summary: "optional pause or audit reason"},
					{Name: "cycle_interval", Kind: operation.KindDuration, Summary: "new propose cycle interval"},
					{Name: "curation_interval", Kind: operation.KindDuration, Summary: "new curation cycle interval"},
					{Name: "daily_budget_micros", Kind: operation.KindInteger, Minimum: ptrInt64(0), Summary: "self_improvement daily budget cap in micros"},
					{Name: "monthly_budget_micros", Kind: operation.KindInteger, Minimum: ptrInt64(0), Summary: "self_improvement monthly budget cap in micros"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "enabled"},
						{Name: "paused"},
						{Name: "pause_reason"},
						{Name: "cycle_interval"},
						{Name: "curation_interval"},
						{Name: "budget_pool_status"},
					},
				},
			},
			{
				ID:             OpRun,
				Summary:        "Trigger an on-demand self-improvement cycle or proof pass",
				Description:    "Triggers a manual propose, curate, prove, or redacted upstream issue draft run using the self_improvement budget pool.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				Needs:          []string{"models"},
				ReachesNetwork: true,
				Params: []operation.Param{
					{
						Name: "mode", Kind: operation.KindEnum, Summary: "execution mode",
						Enum: enumValues("propose", "curate", "prove", "upstream"), Default: json.RawMessage(`"propose"`),
					},
					{Name: "id", Kind: operation.KindString, MaxLength: 64, Summary: "proposal ID for prove mode"},
					{Name: "limitation_id", Kind: operation.KindString, MaxLength: 64, Summary: "target limitation ID for propose or upstream mode"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "cycle_id"},
						{Name: "mode"},
						{Name: "outcome"},
						{Name: "proposals_created"},
						{Name: "proposals_promoted"},
						{Name: "proposal_ids"},
						{Name: "cost_micros"},
						{Name: "reason"},
					},
				},
			},
			{
				ID:           OpDecide,
				Summary:      "Approve or reject a proposal awaiting owner approval",
				Description:  "Approves or rejects a proven self-improvement proposal awaiting owner decision and synchronizes linked approval cards.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "proposal ID"},
					{Name: "decision", Kind: operation.KindEnum, Required: true, Position: 2, Enum: enumValues("approve", "reject"), Summary: "owner decision"},
					{Name: "note", Kind: operation.KindString, MaxLength: 512, Summary: "optional decision note"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "from_status"},
						{Name: "to_status"},
						{Name: "promoted"},
						{Name: "deferred_pin"},
						{Name: "outcome_note"},
					},
				},
			},
			{
				ID:           OpUndo,
				Summary:      "Roll back a promoted proposal and propose a regression eval",
				Description:  "Restores the exact prior skill, routine, or persona overlay state from the rollback snapshot and drafts a proposed regression eval case.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskChange,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: 64, Summary: "promoted proposal ID"},
					{Name: "reason", Kind: operation.KindString, Required: true, MinLength: 1, MaxLength: 512, Summary: "reason for rolling back"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "restored_target"},
						{Name: "deferred_pin"},
						{Name: "proposed_eval_case_id"},
					},
				},
			},
		},
	}
}

func (m *Module) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OpStatus, Handle: m.handleStatus},
		{ID: OpList, Handle: m.handleList},
		{ID: OpShow, Handle: m.handleShow},
		{ID: OpRuns, Handle: m.handleRuns},
		{ID: OpZone, Handle: m.handleZone, Preview: m.previewZone},
		{ID: OpControl, Handle: m.handleControl},
		{ID: OpRun, Handle: m.handleRun},
		{ID: OpDecide, Handle: m.handleDecide, Preview: m.previewDecide},
		{ID: OpUndo, Handle: m.handleUndo, Preview: m.previewUndo},
	}
}

func (m *Module) rejectTaintedChatSession(ctx context.Context, call *operation.Call) error {
	if call == nil || call.Caller.Surface != operation.SurfaceChat {
		return nil
	}
	if call.Caller.Tainted {
		return errf(ErrorCodeTaintedForbidden, "tainted chat session cannot perform sensitive self-improvement changes")
	}
	if m.sessionTaint != nil && strings.TrimSpace(call.Caller.SessionID) != "" {
		tainted, err := m.sessionTaint.SessionTainted(ctx, call.Caller.SessionID)
		if err != nil {
			return wrapErr(ErrorCodeTaintedForbidden, "verify session taint status", err)
		}
		if tainted {
			return errf(ErrorCodeTaintedForbidden, "tainted chat session cannot perform sensitive self-improvement changes")
		}
	}
	return nil
}

func callerActor(call *operation.Call) (actor, surface string) {
	if call == nil {
		return "owner", "cli"
	}
	actor = strings.TrimSpace(call.Caller.PrincipalID)
	if actor == "" {
		actor = "owner"
	}
	surface = string(call.Caller.Surface)
	if surface == "" {
		surface = "cli"
	}
	return actor, surface
}

func (m *Module) handleStatus(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	st, err := m.store.GetState(ctx)
	if err != nil {
		return operation.Result{}, err
	}
	counts, err := m.store.CountProposalsByStatus(ctx)
	if err != nil {
		return operation.Result{}, err
	}
	activeTotal := counts[StatusProposed] + counts[StatusBuilding] + counts[StatusProving] + counts[StatusReviewing] + counts[StatusAwaitingApproval] + counts[StatusDeferredPin]
	var poolStatus *usage.Status
	if m.budget != nil {
		poolStatus, _ = m.budget.PoolStatus(ctx, usage.PoolSelfImprovement)
	}
	return operation.JSONResult(map[string]any{
		"enabled":            st.Enabled,
		"paused":             st.Paused,
		"pause_reason":       st.PauseReason,
		"zones":              st.ZoneLevels,
		"cycle_interval":     (time.Duration(st.CycleIntervalSeconds) * time.Second).String(),
		"curation_interval":  (time.Duration(st.CurationIntervalSeconds) * time.Second).String(),
		"last_cycle_at":      formatOptionalTime(st.LastCycleAt),
		"last_curation_at":   formatOptionalTime(st.LastCurationAt),
		"active_proposals":   activeTotal,
		"awaiting_approval":  counts[StatusAwaitingApproval],
		"deferred_pin":       counts[StatusDeferredPin],
		"promoted_total":     counts[StatusPromoted],
		"budget_pool_status": poolStatus,
	})
}

func (m *Module) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Status       string `json:"status"`
		Zone         string `json:"zone"`
		LimitationID string `json:"limitation_id"`
		Limit        int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	list, err := m.store.ListProposals(ctx, ListProposalsFilter{
		Status:       in.Status,
		Zone:         in.Zone,
		LimitationID: in.LimitationID,
		Limit:        in.Limit,
	})
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(list))
	for _, p := range list {
		rows = append(rows, map[string]any{
			"id":                      p.ID,
			"status":                  p.Status,
			"zone":                    p.Zone,
			"kind":                    p.Kind,
			"target_key":              p.TargetKey,
			"limitation_id":           p.LimitationID,
			"reviewer_verdict":        p.ReviewerVerdict,
			"requires_owner_approval": p.RequiresOwnerApproval,
			"cost_micros":             p.CostMicros,
			"title":                   p.Title,
			"updated_at":              p.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (m *Module) handleShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	p, err := m.store.GetProposal(ctx, in.ID)
	if err != nil {
		return operation.Result{}, err
	}
	events, err := m.store.ListProposalEvents(ctx, p.ID, 50)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(map[string]any{
		"id":                    p.ID,
		"status":                p.Status,
		"pending_pin_action":    p.PendingPinAction,
		"zone":                  p.Zone,
		"kind":                  p.Kind,
		"target_key":            p.TargetKey,
		"title":                 p.Title,
		"rationale":             p.Rationale,
		"artifact":              p.ArtifactJSON,
		"eval_compare":          p.EvalCompareJSON,
		"reviewer_verdict":      p.ReviewerVerdict,
		"reviewer_rationale":    p.ReviewerRationale,
		"approval_token_id":     p.ApprovalTokenID,
		"proposed_eval_case_id": p.ProposedEvalCaseID,
		"events":                events,
	})
}

func (m *Module) handleRuns(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	logs, err := m.store.ListCycleLogs(ctx, in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(logs))
	for _, entry := range logs {
		rows = append(rows, map[string]any{
			"id":                    entry.ID,
			"kind":                  entry.Kind,
			"outcome":               entry.Outcome,
			"limitations_inspected": entry.LimitationsInspected,
			"proposals_created":     entry.ProposalsCreated,
			"proposals_promoted":    entry.ProposalsPromoted,
			"cost_micros":           entry.CostMicros,
			"reason":                entry.Reason,
			"created_at":            entry.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (m *Module) previewZone(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := m.rejectTaintedChatSession(ctx, call); err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		Zone  string `json:"zone"`
		Level string `json:"level"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	if err := ValidateZoneLevelChange(in.Zone, in.Level); err != nil {
		return operation.Preview{}, err
	}
	st, err := m.store.GetState(ctx)
	if err != nil {
		return operation.Preview{}, err
	}
	from := st.ZoneLevels[in.Zone]
	digest := SHA256Hex([]byte(fmt.Sprintf("zone|%s|%s|%s", in.Zone, from, in.Level)))
	return operation.Preview{
		Digest: digest,
		Lines: []string{
			"Zone: " + in.Zone,
			"Current level: " + from,
			"New level: " + in.Level,
		},
	}, nil
}

func (m *Module) handleZone(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := m.rejectTaintedChatSession(ctx, call); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Zone  string `json:"zone"`
		Level string `json:"level"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	from, _, err := m.store.SetZoneLevel(ctx, in.Zone, in.Level)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(map[string]any{
		"zone":       in.Zone,
		"from_level": from,
		"to_level":   in.Level,
	})
}

func (m *Module) handleControl(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Action              string `json:"action"`
		Reason              string `json:"reason"`
		CycleInterval       string `json:"cycle_interval"`
		CurationInterval    string `json:"curation_interval"`
		DailyBudgetMicros   *int64 `json:"daily_budget_micros"`
		MonthlyBudgetMicros *int64 `json:"monthly_budget_micros"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var st State
	var err error
	switch in.Action {
	case "enable":
		st, err = m.store.UpdateState(ctx, func(cur *State) error {
			cur.Enabled = true
			return nil
		})
	case "disable":
		st, err = m.store.UpdateState(ctx, func(cur *State) error {
			cur.Enabled = false
			return nil
		})
	case "pause":
		st, err = m.store.UpdateState(ctx, func(cur *State) error {
			cur.Paused = true
			cur.PauseReason = strings.TrimSpace(in.Reason)
			return nil
		})
	case "resume":
		st, err = m.store.UpdateState(ctx, func(cur *State) error {
			cur.Paused = false
			cur.PauseReason = ""
			cur.BudgetPausedWindow = ""
			return nil
		})
	case "configure":
		var cycleDur, curationDur time.Duration
		if strings.TrimSpace(in.CycleInterval) != "" {
			d, derr := time.ParseDuration(in.CycleInterval)
			if derr != nil || d < minCycleInterval || d > maxCycleInterval {
				return operation.Result{}, errf(ErrorCodeInvalidArgument, "cycle_interval must be between %s and %s", minCycleInterval, maxCycleInterval)
			}
			cycleDur = d
		}
		if strings.TrimSpace(in.CurationInterval) != "" {
			d, derr := time.ParseDuration(in.CurationInterval)
			if derr != nil || d < minCurationInterval || d > maxCurationInterval {
				return operation.Result{}, errf(ErrorCodeInvalidArgument, "curation_interval must be between %s and %s", minCurationInterval, maxCurationInterval)
			}
			curationDur = d
		}
		st, err = m.store.UpdateState(ctx, func(cur *State) error {
			if cycleDur > 0 {
				cur.CycleIntervalSeconds = int64(cycleDur.Seconds())
			}
			if curationDur > 0 {
				cur.CurationIntervalSeconds = int64(curationDur.Seconds())
			}
			return nil
		})
	case "budget":
		if m.budget == nil {
			return operation.Result{}, errf(ErrorCodeInvalidArgument, "budget port is unavailable")
		}
		if in.DailyBudgetMicros == nil || in.MonthlyBudgetMicros == nil {
			return operation.Result{}, errf(ErrorCodeInvalidArgument, "budget action requires daily_budget_micros and monthly_budget_micros")
		}
		if err := m.budget.SetPoolCap(ctx, usage.PoolSelfImprovement, *in.DailyBudgetMicros, *in.MonthlyBudgetMicros); err != nil {
			return operation.Result{}, err
		}
		st, err = m.store.GetState(ctx)
	default:
		return operation.Result{}, errf(ErrorCodeInvalidArgument, "unsupported control action %q", in.Action)
	}
	if err != nil {
		return operation.Result{}, err
	}
	var poolStatus *usage.Status
	if m.budget != nil {
		poolStatus, _ = m.budget.PoolStatus(ctx, usage.PoolSelfImprovement)
	}
	return operation.JSONResult(map[string]any{
		"enabled":            st.Enabled,
		"paused":             st.Paused,
		"pause_reason":       st.PauseReason,
		"cycle_interval":     (time.Duration(st.CycleIntervalSeconds) * time.Second).String(),
		"curation_interval":  (time.Duration(st.CurationIntervalSeconds) * time.Second).String(),
		"budget_pool_status": poolStatus,
	})
}

func (m *Module) handleRun(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Mode         string `json:"mode"`
		ID           string `json:"id"`
		LimitationID string `json:"limitation_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if in.Mode == "" {
		in.Mode = "propose"
	}
	actor, surface := callerActor(call)
	var res *CycleRunResult
	var err error
	switch in.Mode {
	case "propose":
		res, err = m.RunProposeCycle(ctx, in.LimitationID, false, OriginOwner, actor, surface)
	case "upstream":
		res, err = m.RunProposeCycle(ctx, in.LimitationID, true, OriginOwner, actor, surface)
	case "curate":
		res, err = m.RunCurationCycle(ctx, OriginOwner, actor, surface)
	case "prove":
		if strings.TrimSpace(in.ID) == "" {
			return operation.Result{}, errf(ErrorCodeInvalidArgument, "prove mode requires proposal id")
		}
		res, err = m.RunProveProposal(ctx, in.ID, actor, surface)
	default:
		return operation.Result{}, errf(ErrorCodeInvalidArgument, "unsupported run mode %q", in.Mode)
	}
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(res)
}

func (m *Module) previewDecide(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := m.rejectTaintedChatSession(ctx, call); err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		ID       string `json:"id"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	p, err := m.store.GetProposal(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, err
	}
	if p.Status != StatusAwaitingApproval {
		return operation.Preview{}, errf(ErrorCodeConflict, "proposal %q is in status %q, not awaiting_approval", p.ID, p.Status)
	}
	digest := SHA256Hex([]byte(fmt.Sprintf("decide|%s|%s|%s", p.ID, in.Decision, p.ArtifactDigest)))
	return operation.Preview{
		Digest: digest,
		Lines: []string{
			fmt.Sprintf("Proposal: %s (%s/%s)", p.ID, p.Zone, p.Kind),
			"Target: " + p.TargetKey,
			"Decision: " + in.Decision,
			"Artifact digest: " + p.ArtifactDigest,
		},
	}, nil
}

func (m *Module) handleDecide(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := m.rejectTaintedChatSession(ctx, call); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		ID       string `json:"id"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	actor, surface := callerActor(call)
	updated, err := m.DecideProposal(ctx, in.ID, in.Decision, in.Note, actor, surface)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(map[string]any{
		"id":           updated.ID,
		"from_status":  StatusAwaitingApproval,
		"to_status":    updated.Status,
		"promoted":     updated.Status == StatusPromoted,
		"deferred_pin": updated.Status == StatusDeferredPin,
		"outcome_note": updated.OutcomeNote,
	})
}

func (m *Module) previewUndo(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	p, err := m.store.GetProposal(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, err
	}
	if p.Status != StatusPromoted && (p.Status != StatusDeferredPin || p.PendingPinAction != PinActionRollback) {
		return operation.Preview{}, errf(ErrorCodeConflict, "proposal %q is in status %q, not promoted", p.ID, p.Status)
	}
	digest := SHA256Hex([]byte(fmt.Sprintf("undo|%s|%s|%s", p.ID, p.TargetKey, p.ArtifactDigest)))
	return operation.Preview{
		Digest: digest,
		Lines: []string{
			fmt.Sprintf("Undo proposal: %s (%s/%s)", p.ID, p.Zone, p.Kind),
			"Target: " + p.TargetKey,
			"Reason: " + in.Reason,
		},
	}, nil
}

func (m *Module) handleUndo(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	actor, surface := callerActor(call)
	updated, err := m.UndoProposal(ctx, in.ID, in.Reason, actor, surface)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(map[string]any{
		"id":                    updated.ID,
		"status":                updated.Status,
		"restored_target":       updated.TargetKey,
		"deferred_pin":          updated.Status == StatusDeferredPin,
		"proposed_eval_case_id": updated.ProposedEvalCaseID,
	})
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
