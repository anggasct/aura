package goals

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "goals"

	operationCreate  = "goals.create"
	operationList    = "goals.list"
	operationShow    = "goals.show"
	operationPlan    = "goals.plan"
	operationApprove = "goals.approve"
	operationEdit    = "goals.edit"
	operationPause   = "goals.pause"
	operationResume  = "goals.resume"
	operationCancel  = "goals.cancel"
	operationCheck   = "goals.check"
	operationAnswer  = "goals.answer"

	defaultListLimit = "50"
	maxListLimit     = 200
)

func intPtr(v int64) *int64 {
	return &v
}

func planStepsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","description":"Ordered plan steps.","items":{"type":"object","properties":{"id":{"type":"string","maxLength":64},"title":{"type":"string","minLength":1,"maxLength":256},"details":{"type":"string","maxLength":1024},"slot":{"type":"string","maxLength":64},"state":{"type":"string","enum":["waiting","active","done","skipped"]},"result":{"type":"string","maxLength":160}},"required":["title"],"additionalProperties":false}}`)
}

func planWorkflowsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","description":"Workflow specifications to run for this plan revision.","items":{"type":"object","properties":{"slot_name":{"type":"string","minLength":1,"maxLength":64},"objective":{"type":"string","maxLength":1024},"spec":{"type":"object"}},"required":["slot_name","spec"],"additionalProperties":false}}`)
}

func planWatchersSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","description":"Condition watchers armed as handoff triggers for this plan.","items":{"type":"object","properties":{"key":{"type":"string","minLength":1,"maxLength":64},"name":{"type":"string","maxLength":128},"kind":{"type":"string","enum":["conditional","one_off","recurring"]},"source":{"type":"string","maxLength":64},"condition":{"type":"object"},"priority":{"type":"string","enum":["info","warning","urgent"]},"schedule_expr":{"type":"string","maxLength":64},"when":{"type":"object"},"fire_at":{"type":"string","maxLength":64},"expires_at":{"type":"string","maxLength":64},"cooldown_seconds":{"type":"integer","minimum":0}},"required":["key","source"],"additionalProperties":false}}`)
}

func checkCadenceWhenSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["once","daily","weekly","monthly","interval"]},"date":{"type":"string","maxLength":10},"time":{"type":"string","maxLength":5},"fire_at_utc":{"type":"string","maxLength":40},"in_minutes":{"type":"integer","minimum":15,"maximum":525600},"times":{"type":"array","items":{"type":"string","maxLength":5},"minItems":1,"maxItems":12},"days":{"type":"array","items":{"type":"string","maxLength":16},"minItems":1,"maxItems":7},"day":{"type":"string","maxLength":8},"every_minutes":{"type":"integer","enum":[15,30,60,120,180,240,360,480,720,1440]},"from":{"type":"string","maxLength":5},"to":{"type":"string","maxLength":5}},"required":["kind"],"additionalProperties":false}`)
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "lasting owner goals plan, request envelope approval, run workflows, watch conditions, and report meaningful changes",
		},
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage lasting owner goals, plans, approval envelopes, and execution status",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationCreate,
				Summary:     "Create a new owner goal in draft state",
				Description: "Creates a lasting owner goal that waits for an external condition or outcome until finished. Decision rule (stop at first yes): (1) told once at a time -> reminder.add or cron.add with once; (2) repeats without end -> cron.add; (3) can be finished now, including code or project work -> do it now or plan_submit; (4) waits for something outside and has a point where it is finished -> goals.create. Never classify code or project work as a goal.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "short goal title", Required: true, Position: 1, MinLength: 1, MaxLength: maxTitleRunes},
					{Name: "intent", Kind: operation.KindString, Summary: "desired outcome and success criteria", Required: true, MinLength: 1, MaxLength: maxIntentRunes},
					{Name: "deadline", Kind: operation.KindString, Summary: "optional RFC3339 deadline", MaxLength: 64},
					{Name: "budget_usd", Kind: operation.KindString, Summary: "spending cap in USD (e.g. 5.00)", MaxLength: 32},
					{Name: "constraints", Kind: operation.KindStrings, Summary: "guardrail constraints for this goal"},
					{Name: "resource_keys", Kind: operation.KindStrings, Summary: "resource keys used for cross-goal conflict detection"},
					{Name: "dependencies", Kind: operation.KindStrings, Summary: "required dependencies (provider, channel:discord|telegram|email, mcp[:name], plugin[:id])"},
					{Name: "lead_time", Kind: operation.KindDuration, Summary: "minimum lead time needed before deadline"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "status"},
						{Name: "budget_micros"},
						{Name: "deadline_at"},
					},
				},
			},
			{
				ID:              operationList,
				Summary:         "List owner goals",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "status", Kind: operation.KindEnum, Summary: "optional status filter", Enum: []operation.EnumValue{
						{Value: StatusDraft}, {Value: StatusPendingApproval}, {Value: StatusActive}, {Value: StatusWatching}, {Value: StatusWaitingAnswer},
						{Value: StatusPaused}, {Value: StatusPausedBudget}, {Value: StatusPausedDependency},
						{Value: StatusCompleted}, {Value: StatusExpired}, {Value: StatusCancelled}, {Value: StatusFailed},
					}},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows", Minimum: intPtr(1), Maximum: intPtr(maxListLimit), Default: json.RawMessage(defaultListLimit)},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "status"},
						{Name: "budget_micros"},
						{Name: "active_plan_revision"},
						{Name: "deadline_at"},
					},
				},
			},
			{
				ID:              operationShow,
				Summary:         "Show full details, plan, envelope, runs, watchers, and budget for a goal",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "intent"},
						{Name: "status"},
						{Name: "budget_micros"},
						{Name: "budget_used_micros"},
						{Name: "active_plan_revision"},
						{Name: "pending_plan_digest"},
						{Name: "deadline_at"},
						{Name: "pause_reason"},
						{Name: "summary"},
						{Name: "tainted_external"},
						{Name: "active_envelope"},
						{Name: "latest_plan"},
						{Name: "pending_plan"},
						{Name: "runs"},
						{Name: "triggers"},
						{Name: "events"},
					},
				},
			},
			{
				ID:       operationPlan,
				Summary:  "Propose or auto-continue a versioned plan and envelope for a goal",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Needs:    []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "summary", Kind: operation.KindString, Summary: "concise plan summary", Required: true, MinLength: 1, MaxLength: maxSummaryRunes},
					{Name: "deadline", Kind: operation.KindString, Summary: "RFC3339 end date (mandatory if goal has none; at most 1 year ahead)", MaxLength: 64},
					{Name: "steps", Kind: operation.KindJSON, Summary: "ordered plan steps JSON", Schema: planStepsSchema()},
					{Name: "workflows", Kind: operation.KindJSON, Summary: "workflow specifications JSON", Schema: planWorkflowsSchema()},
					{Name: "watchers", Kind: operation.KindJSON, Summary: "watcher specifications JSON", Schema: planWatchersSchema()},
					{Name: "allowed_tools", Kind: operation.KindStrings, Summary: "tools permitted inside the goal envelope"},
					{Name: "allowed_recipients", Kind: operation.KindStrings, Summary: "email/message recipients permitted inside the envelope"},
					{Name: "allowed_domains", Kind: operation.KindStrings, Summary: "web domains permitted inside the envelope"},
					{Name: "max_budget_usd", Kind: operation.KindString, Summary: "envelope budget ceiling in USD", MaxLength: 32},
					{Name: "max_runs", Kind: operation.KindInteger, Summary: "maximum workflow runs permitted under envelope", Minimum: intPtr(1), Maximum: intPtr(maxEnvelopeRuns)},
					{Name: "max_steps_per_run", Kind: operation.KindInteger, Summary: "maximum steps per workflow run", Minimum: intPtr(1), Maximum: intPtr(maxEnvelopeSteps)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "goal_id"},
						{Name: "status"},
						{Name: "revision"},
						{Name: "plan_digest"},
						{Name: "auto_approved"},
						{Name: "needs_approval"},
						{Name: "expansion_reasons"},
						{Name: "launched_runs"},
						{Name: "armed_watchers"},
					},
				},
			},
			{
				ID:           operationApprove,
				Summary:      "Approve a goal plan revision and grant its execution envelope",
				Exposure:     operation.ExposureAgent,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				TaintedGrant: operation.TaintedGrantInert,
				Needs:        []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "revision", Kind: operation.KindInteger, Summary: "plan revision to approve (defaults to pending revision)", Minimum: intPtr(1)},
					{Name: "digest", Kind: operation.KindString, Summary: "plan SHA-256 digest (or >=12-char prefix)", Required: true, MinLength: 12, MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "goal_id"},
						{Name: "status"},
						{Name: "plan_revision"},
						{Name: "envelope_id"},
						{Name: "launched_runs"},
						{Name: "armed_watchers"},
					},
				},
			},
			{
				ID:       operationEdit,
				Summary:  "Update a goal's details, deadline, dependencies, or budget",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "title", Kind: operation.KindString, Summary: "updated title", MaxLength: maxTitleRunes},
					{Name: "intent", Kind: operation.KindString, Summary: "updated intent", MaxLength: maxIntentRunes},
					{Name: "deadline", Kind: operation.KindString, Summary: "updated RFC3339 deadline", MaxLength: 64},
					{Name: "clear_deadline", Kind: operation.KindBoolean, Summary: "clear existing deadline"},
					{Name: "budget_usd", Kind: operation.KindString, Summary: "updated spending cap in USD", MaxLength: 32},
					{Name: "constraints", Kind: operation.KindStrings, Summary: "replacement constraints list"},
					{Name: "resource_keys", Kind: operation.KindStrings, Summary: "replacement resource keys list"},
					{Name: "dependencies", Kind: operation.KindStrings, Summary: "replacement required dependencies list"},
					{Name: "lead_time", Kind: operation.KindDuration, Summary: "updated minimum lead time"},
					{Name: "when", Kind: operation.KindJSON, Summary: "updated check cadence timing object (>= 15m interval)", Schema: checkCadenceWhenSchema()},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "budget_micros"},
						{Name: "budget_narrowed"},
						{Name: "needs_approval"},
					},
				},
			},
			{
				ID:       operationPause,
				Summary:  "Pause an active or watching goal and its watchers",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Needs:    []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "reason", Kind: operation.KindString, Summary: "optional pause reason", MaxLength: 256},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "pause_reason"},
					},
				},
			},
			{
				ID:       operationResume,
				Summary:  "Resume a paused goal and its watchers",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Needs:    []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
					},
				},
			},
			{
				ID:       operationCancel,
				Summary:  "Cancel a goal, abort its runs, delete watchers, and revoke its envelope",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskDestructive,
				Commit:   operation.CommitTransactional,
				Preview:  true,
				Needs:    []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "reason", Kind: operation.KindString, Summary: "optional cancellation reason", MaxLength: 256},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
					},
				},
			},
			{
				ID:             operationCheck,
				Summary:        "Run an immediate reconciliation check for one or all goals",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Needs:          []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "optional goal id (checks all active goals if omitted)", Position: 1, MaxLength: 128},
					{Name: "deterministic_only", Kind: operation.KindBoolean, Summary: "skip model-backed re-planning during this check"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "checked_goals"},
						{Name: "evaluated_triggers"},
						{Name: "processed_handoffs"},
						{Name: "reconciled_runs"},
						{Name: "replanned_goals"},
						{Name: "transitions_applied"},
					},
				},
			},
			{
				ID:          operationAnswer,
				Summary:     "Answer an open question asked by a goal",
				Description: "Records the owner's answer to an open goal question and triggers a fresh check.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable", "workflows"},
				Params: []operation.Param{
					{Name: "goal_id", Kind: operation.KindString, Summary: "goal id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "question_id", Kind: operation.KindString, Summary: "open question id", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
					{Name: "answer", Kind: operation.KindString, Summary: "owner's answer", Required: true, Position: 3, MinLength: 1, MaxLength: 2000},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "goal_id"},
						{Name: "question_id"},
						{Name: "status"},
						{Name: "answered_at"},
					},
				},
			},
		},
	}
}
