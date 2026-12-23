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
	operationCancel      = "staff.cancel"
	operationAnswer      = "staff.answer"

	maxCoordinatorIDBytes = 64
	maxSessionIDBytes     = 256
	maxChildIDBytes       = 128
	maxTokenIDBytes       = 64
	maxDelegateTasksJSON  = 32 * 1024
	maxRepoPathBytes      = 512
	maxBaseRefBytes       = 256
	maxAdditionalTokens   = 500000
)

const delegateTasksParamSchema = `{"type":"array","minItems":1,"maxItems":8,"items":{"type":"object","properties":{"agent_id":{"type":"string","maxLength":64},"routing_tags":{"type":"array","items":{"type":"string","minLength":1,"maxLength":64}},"task":{"type":"string","minLength":1,"maxLength":16000},"tools":{"type":"array","items":{"type":"string","minLength":1,"maxLength":64}},"budget_tokens":{"type":"integer","minimum":4000},"timeout_seconds":{"type":"integer","minimum":10,"maximum":3600},"idempotency_key":{"type":"string","maxLength":128},"workspace_mode":{"type":"string","enum":["shared","worktree"]},"repo_path":{"type":"string","minLength":1,"maxLength":512},"base_ref":{"type":"string","minLength":1,"maxLength":256}},"required":["task"],"additionalProperties":false}}`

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

func delegationStateEnum() []operation.EnumValue {
	states := []string{"queued", "running", "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted"}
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
				},
				Output: fieldsOutput(operation.OutputTable, "id", "name", "description", "routing_tags", "memory_scope", "tools"),
			},
			{
				ID:              operationDelegate,
				Summary:         "Delegate tasks to specialists",
				Description:     "Delegates one or more parallel tasks to specialist personas and collects attributed results or pending clarifications.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternalIdempotent,
				Sink:            true,
				UntrustedOutput: true,
				Surfaces:        []operation.Surface{operation.SurfaceAgent, operation.SurfaceChat},
				SurfaceReason:   "delegation requires an active owner conversation session",
				Needs:           []string{"durable"},
				Display:         []string{"agent_id", "routing_tags", "background", "workspace_mode", "repo_path", "base_ref", "timeout_seconds", "task", "tasks"},
				Params: []operation.Param{
					{Name: "tasks", Kind: operation.KindJSON, Summary: "parallel persona tasks JSON array", Schema: json.RawMessage(delegateTasksParamSchema)},
					{Name: "task", Kind: operation.KindString, Summary: "single task prompt", MinLength: 1, MaxLength: maxTaskRunes},
					{Name: "agent_id", Kind: operation.KindString, Summary: "target persona id", MaxLength: maxCoordinatorIDBytes},
					{Name: "routing_tags", Kind: operation.KindStrings, Summary: "required persona routing tags"},
					{Name: "tools", Kind: operation.KindStrings, Summary: "optional narrowed tool subset"},
					{Name: "budget_tokens", Kind: operation.KindInteger, Summary: "token budget cap", Minimum: int64Ptr(4000)},
					{Name: "background", Kind: operation.KindBoolean, Summary: "run asynchronously", Default: json.RawMessage("true")},
					{Name: "timeout_seconds", Kind: operation.KindInteger, Summary: "timeout in seconds", Minimum: int64Ptr(10), Maximum: int64Ptr(3600)},
					{Name: "workspace_mode", Kind: operation.KindEnum, Summary: "shared or isolated git worktree", Enum: workspaceModeEnum()},
					{Name: "repo_path", Kind: operation.KindString, Summary: "git repository path for worktree mode", MinLength: 1, MaxLength: maxRepoPathBytes},
					{Name: "base_ref", Kind: operation.KindString, Summary: "git base ref for worktree mode", MinLength: 1, MaxLength: maxBaseRefBytes},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"delegations", "pending_clarifications", "awaiting_clarification",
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
				Surfaces:        []operation.Surface{operation.SurfaceAgent, operation.SurfaceChat},
				SurfaceReason:   "steering a delegated run requires an active owner conversation session",
				Needs:           []string{"durable"},
				Display:         []string{"child_id", "interrupt", "background", "additional_tokens", "message"},
				Params: []operation.Param{
					{Name: "child_id", Kind: operation.KindString, Summary: "delegation child id", Required: true, Position: 1, MinLength: 1, MaxLength: maxChildIDBytes},
					{Name: "message", Kind: operation.KindString, Summary: "follow-up or steering guidance", Required: true, Position: 2, MinLength: 1, MaxLength: maxTaskRunes},
					{Name: "interrupt", Kind: operation.KindBoolean, Summary: "interrupt active turn and steer immediately", Default: json.RawMessage("false")},
					{Name: "background", Kind: operation.KindBoolean, Summary: "return immediately without waiting", Default: json.RawMessage("true")},
					{Name: "additional_tokens", Kind: operation.KindInteger, Summary: "optional additional token budget", Minimum: int64Ptr(0), Maximum: int64Ptr(maxAdditionalTokens)},
					{Name: "timeout_seconds", Kind: operation.KindInteger, Summary: "timeout in seconds", Minimum: int64Ptr(10), Maximum: int64Ptr(3600)},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"child_id", "child_session_id", "generation", "state", "delivered_mode",
					"status", "output", "tokens_used", "cost_micros", "timed_out", "tainted",
				),
			},
			{
				ID:          operationList,
				Summary:     "List specialist delegations",
				Description: "Lists live and recent specialist delegations with state, usage, and pending clarification token.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "state", Kind: operation.KindEnum, Summary: "filter by state", Enum: delegationStateEnum()},
					{Name: "session_id", Kind: operation.KindString, Summary: "filter by parent session id", MaxLength: maxSessionIDBytes},
				},
				Output: fieldsOutput(operation.OutputTable,
					"child_id", "child_session_id", "specialist_id", "specialist_name", "task_summary",
					"state", "background", "budget_tokens", "tokens_used", "cost_micros", "tainted",
					"pending_clarification", "error_code", "error_message", "failed_tool",
					"workspace_root", "worktree_branch", "changed_files", "commits_ahead", "dirty", "diff_stat",
				),
			},
			{
				ID:          operationCancel,
				Summary:     "Cancel specialist delegations",
				Description: "Cancels one specialist delegation by child_id or all active delegations in the current session.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "child_id", Kind: operation.KindString, Summary: "delegation child id", Position: 1, MinLength: 1, MaxLength: maxChildIDBytes},
					{Name: "all", Kind: operation.KindBoolean, Summary: "cancel all active delegations in session", Default: json.RawMessage("false")},
					{Name: "session_id", Kind: operation.KindString, Summary: "parent session id for --all on CLI", MaxLength: maxSessionIDBytes, Surfaces: []operation.Surface{operation.SurfaceCLI}},
				},
				Output: fieldsOutput(operation.OutputRecord, "cancelled_ids", "state"),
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
