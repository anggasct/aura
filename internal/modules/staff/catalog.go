package staff

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "staff"

	operationSpecialists = "staff.specialists"
	operationDelegate    = "staff.delegate"
	operationMessage     = "staff.message"
	operationList        = "staff.list"
	operationShow        = "staff.show"
	operationCancel      = "staff.cancel"
	operationRetry       = "staff.retry"
	operationFinish      = "staff.finish"
	operationExtend      = "staff.extend"
	operationAnswer      = "staff.answer"

	specialistPageSize    = 20
	maxCoordinatorIDBytes = 64
	maxSessionIDBytes     = 256
	maxChildIDBytes       = 128
	maxGroupIDBytes       = 128
	maxTokenIDBytes       = 64
	maxDelegateTasksJSON  = 32 * 1024
	maxRepoPathBytes      = 512
	maxBaseRefBytes       = 256
	maxDoneWhenRunes      = 500
	maxAdditionalTokens   = 500000
	maxTimeoutSeconds     = 86400
)

const delegateTasksParamSchema = `{"type":"array","minItems":1,"maxItems":8,"items":{"type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":80},"agent_id":{"type":"string","maxLength":64},"routing_tags":{"type":"array","items":{"type":"string","minLength":1,"maxLength":64}},"task":{"type":"string","description":"Task goal, what the worker cannot see from this conversation, and any limits or constraints.","minLength":1,"maxLength":16000},"access":{"type":"string","enum":["read","write"]},"done_when":{"type":"string","minLength":1,"maxLength":500},"after":{"type":"array","items":{"type":"integer","minimum":1,"maximum":8},"maxItems":8},"tools":{"type":"array","items":{"type":"string","minLength":1,"maxLength":64}},"budget_tokens":{"type":"integer","minimum":4000},"timeout_seconds":{"type":"integer","minimum":10,"maximum":86400},"idempotency_key":{"type":"string","maxLength":128},"workspace_mode":{"type":"string","enum":["shared","worktree"]},"repo_path":{"type":"string","minLength":1,"maxLength":512},"base_ref":{"type":"string","minLength":1,"maxLength":256}},"required":["task"],"additionalProperties":false}}`

const retryPositionsParamSchema = `{"type":"array","items":{"type":"integer","minimum":1,"maximum":8},"maxItems":8}`

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func int64Ptr(v int64) *int64 {
	return &v
}

func groupStateEnum() []operation.EnumValue {
	states := []string{
		GroupStateWorking,
		GroupStateChecking,
		GroupStatePausedLimit,
		GroupStateDone,
		GroupStatePartial,
		GroupStateFailed,
		GroupStateCancelled,
	}
	values := make([]operation.EnumValue, 0, len(states))
	for _, st := range states {
		values = append(values, operation.EnumValue{Value: st})
	}
	return values
}

func workspaceModeEnum() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: "shared"},
		{Value: "worktree"},
	}
}

func taskAccessEnum() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: TaskAccessRead},
		{Value: TaskAccessWrite},
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Delegate tasks to personas, steer active runs, and manage clarifications"},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationSpecialists,
				Summary:     "List available specialist personas",
				Description: "Lists specialist personas eligible for delegation by a coordinator.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "coordinator", Kind: operation.KindString, Summary: "coordinator agent id", MaxLength: maxCoordinatorIDBytes},
					{Name: "limit", Kind: operation.KindInteger, Summary: "rows per page", Minimum: int64Ptr(1), Maximum: int64Ptr(specialistPageSize)},
					{Name: "cursor", Kind: operation.KindString, Summary: "next_cursor of the page before", MaxLength: maxCoordinatorIDBytes},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "name", "description", "use_when", "routing_tags", "memory_scope", "tools"),
			},
			{
				ID:              operationDelegate,
				Summary:         "Delegate tasks to specialists",
				Description:     "Delegates one or more tasks as a team group to specialist personas and reports once per round.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternalIdempotent,
				Sink:            true,
				UntrustedOutput: true,
				Surfaces:        []operation.Surface{operation.SurfaceAgent, operation.SurfaceChat},
				SurfaceReason:   "delegation requires an active owner conversation session",
				Needs:           []string{"durable"},
				Display:         []string{"title", "agent_id", "routing_tags", "access", "done_when", "check", "background", "workspace_mode", "repo_path", "base_ref", "timeout_seconds", "task", "tasks"},
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "group title for the owner", MinLength: 1, MaxLength: maxGroupTitleRunes},
					{Name: "check", Kind: operation.KindBoolean, Summary: "request an independent read-only check"},
					{Name: "tasks", Kind: operation.KindJSON, Summary: "parallel or dependent persona tasks JSON array", Schema: json.RawMessage(delegateTasksParamSchema)},
					{Name: "task", Kind: operation.KindString, Summary: "single task prompt including the goal, what the worker cannot see, and any limits", MinLength: 1, MaxLength: maxTaskRunes},
					{Name: "access", Kind: operation.KindEnum, Summary: "worker rights ceiling: read (default) or write", Enum: taskAccessEnum()},
					{Name: "done_when", Kind: operation.KindString, Summary: "what a finished result looks like", MinLength: 1, MaxLength: maxDoneWhenRunes},
					{Name: "agent_id", Kind: operation.KindString, Summary: "target persona id", MaxLength: maxCoordinatorIDBytes},
					{Name: "routing_tags", Kind: operation.KindStrings, Summary: "required persona routing tags"},
					{Name: "tools", Kind: operation.KindStrings, Summary: "optional narrowed tool subset"},
					{Name: "budget_tokens", Kind: operation.KindInteger, Summary: "token budget cap", Minimum: int64Ptr(4000)},
					{Name: "background", Kind: operation.KindBoolean, Summary: "run asynchronously", Default: json.RawMessage("true")},
					{Name: "timeout_seconds", Kind: operation.KindInteger, Summary: "timeout in seconds", Minimum: int64Ptr(10), Maximum: int64Ptr(maxTimeoutSeconds)},
					{Name: "workspace_mode", Kind: operation.KindEnum, Summary: "shared or isolated git worktree", Enum: workspaceModeEnum()},
					{Name: "repo_path", Kind: operation.KindString, Summary: "project subfolder or git repository path", MinLength: 1, MaxLength: maxRepoPathBytes},
					{Name: "base_ref", Kind: operation.KindString, Summary: "git base ref for worktree mode", MinLength: 1, MaxLength: maxBaseRefBytes},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"group_id", "delegations", "pending_clarifications", "awaiting_clarification",
					"completed_count", "failed_count", "timed_out_count",
					"tainted", "missing", "attribution",
				),
			},
			{
				ID:              operationMessage,
				Summary:         "Steer or follow up with a delegated persona",
				Description:     "Sends a follow-up note or interrupting steering instruction to an active or completed delegated persona run.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternalIdempotent,
				Sink:            true,
				UntrustedOutput: true,
				Needs:           []string{"durable"},
				Display:         []string{"child_id", "interrupt", "background", "additional_tokens", "message"},
				Params: []operation.Param{
					{Name: "child_id", Kind: operation.KindString, Summary: "delegation child id", Required: true, Position: 1, MinLength: 1, MaxLength: maxChildIDBytes},
					{Name: "message", Kind: operation.KindString, Summary: "follow-up or steering guidance", Required: true, Position: 2, MinLength: 1, MaxLength: maxTaskRunes},
					{Name: "session_id", Kind: operation.KindString, Summary: "owning parent session id", Required: true, MinLength: 1, MaxLength: maxSessionIDBytes, Surfaces: []operation.Surface{operation.SurfaceCLI}},
					{Name: "interrupt", Kind: operation.KindBoolean, Summary: "interrupt active turn and steer immediately", Default: json.RawMessage("false")},
					{Name: "background", Kind: operation.KindBoolean, Summary: "return immediately without waiting", Default: json.RawMessage("true")},
					{Name: "additional_tokens", Kind: operation.KindInteger, Summary: "optional additional token budget", Minimum: int64Ptr(0), Maximum: int64Ptr(maxAdditionalTokens)},
					{Name: "timeout_seconds", Kind: operation.KindInteger, Summary: "timeout in seconds", Minimum: int64Ptr(10), Maximum: int64Ptr(maxTimeoutSeconds)},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"group_id", "round", "child_id", "child_session_id", "generation", "state", "delivered_mode",
					"status", "output", "tokens_used", "cost_micros", "timed_out", "tainted",
				),
			},
			{
				ID:          operationList,
				Summary:     "List team work groups",
				Description: "Lists active and recent team work groups with state, progress, spending, and owner attention status.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "state", Kind: operation.KindEnum, Summary: "filter by group state", Enum: groupStateEnum()},
					{Name: "session_id", Kind: operation.KindString, Summary: "filter by parent session id", MaxLength: maxSessionIDBytes},
				},
				Output: fieldsOutput(operation.OutputTable,
					"group_id", "title", "state", "needs_you", "done", "total", "spent_micros", "updated_at",
				),
			},
			{
				ID:              operationShow,
				Summary:         "Show a team work group",
				Description:     "Shows one team work group with its tasks, outputs, and check verdict.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "group_id", Kind: operation.KindString, Summary: "team group id", Required: true, Position: 1, MinLength: 1, MaxLength: maxGroupIDBytes},
				},
				Output: fieldsOutput(operation.OutputRecord, "group"),
			},
			{
				ID:          operationCancel,
				Summary:     "Cancel team work or delegations",
				Description: "Cancels one task by child_id, one team group by group_id, or all active delegations.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "child_id", Kind: operation.KindString, Summary: "delegation child id", Position: 1, MinLength: 1, MaxLength: maxChildIDBytes},
					{Name: "group_id", Kind: operation.KindString, Summary: "team group id", MinLength: 1, MaxLength: maxGroupIDBytes},
					{Name: "all", Kind: operation.KindBoolean, Summary: "cancel all active delegations in session", Default: json.RawMessage("false")},
					{Name: "everywhere", Kind: operation.KindBoolean, Summary: "cancel across all sessions (with --all)", Default: json.RawMessage("false"), Surfaces: []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat}},
					{Name: "session_id", Kind: operation.KindString, Summary: "parent session id for --all on CLI", MaxLength: maxSessionIDBytes, Surfaces: []operation.Surface{operation.SurfaceCLI}},
				},
				Output: fieldsOutput(operation.OutputRecord, "cancelled_ids", "state"),
			},
			{
				ID:          operationRetry,
				Summary:     "Retry failed or cancelled tasks in a group",
				Description: "Retries failed, cancelled, or skipped tasks in a team work group in a new or open round.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "group_id", Kind: operation.KindString, Summary: "team group id", Required: true, Position: 1, MinLength: 1, MaxLength: maxGroupIDBytes},
					{Name: "positions", Kind: operation.KindJSON, Summary: "optional task positions to retry", Schema: json.RawMessage(retryPositionsParamSchema)},
				},
				Output: fieldsOutput(operation.OutputRecord, "group_id", "round", "positions"),
			},
			{
				ID:          operationFinish,
				Summary:     "Finish a team work group with completed results",
				Description: "Cancels unfinished tasks and settles a team work group now with a report of completed work.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "group_id", Kind: operation.KindString, Summary: "team group id", Required: true, Position: 1, MinLength: 1, MaxLength: maxGroupIDBytes},
				},
				Output: fieldsOutput(operation.OutputRecord, "group_id", "state"),
			},
			{
				ID:          operationExtend,
				Summary:     "Extend a team work group's spending limit",
				Description: "Adds budget to an open or paused team work group and resumes paused tasks.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "group_id", Kind: operation.KindString, Summary: "team group id", Required: true, Position: 1, MinLength: 1, MaxLength: maxGroupIDBytes},
					{Name: "amount_micros", Kind: operation.KindInteger, Summary: "additional budget in USD micros", Required: true, Position: 2, Minimum: int64Ptr(minExtendAmountMicros), Maximum: int64Ptr(maxExtendAmountMicros)},
				},
				Output: fieldsOutput(operation.OutputRecord, "group_id", "max_cost_micros"),
			},
			{
				ID:          operationAnswer,
				Summary:     "Answer a specialist clarification",
				Description: "Answers a paused specialist clarification question and resumes the waiting specialist run.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				OwnerNotice: true,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "token_id", Kind: operation.KindString, Summary: "clarification token id", Required: true, Position: 1, MinLength: 1, MaxLength: maxTokenIDBytes},
					{Name: "answer", Kind: operation.KindString, Summary: "clarification answer", Required: true, Position: 2, MinLength: 1, MaxLength: maxAnswerRunes},
				},
				Output: fieldsOutput(operation.OutputRecord, "token_id", "child_id", "state"),
			},
		},
	}
}
