package child

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	GroupName = "children"

	operationCancel  = "children.cancel"
	operationList    = "children.list"
	operationShow    = "children.show"
	operationDiff    = "children.diff"
	operationMerge   = "children.merge"
	operationDiscard = "children.discard"

	maxChildIDBytes = 128
	listedChildCap  = 1000
)

func int64Ptr(v int64) *int64 {
	return &v
}

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func childIDParam() operation.Param {
	return operation.Param{Name: "id", Kind: operation.KindString, Summary: "child run id", Required: true, Position: 1, MinLength: 1, MaxLength: maxChildIDBytes}
}

func stateEnum() []operation.EnumValue {
	states := []string{StatusQueued, StatusRunning, StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted}
	values := make([]operation.EnumValue, 0, len(states))
	for _, state := range states {
		values = append(values, operation.EnumValue{Value: state})
	}
	return values
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Inspect and manage durable child agent runs"},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationCancel,
				Summary:     "Cancel a nonterminal child run",
				Description: "Cancels a nonterminal child run and its durable execution, or returns its existing terminal state.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params:      []operation.Param{childIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "id", "state"),
			},
			{
				ID:          operationList,
				Summary:     "List child runs",
				Description: "Lists durable child agent runs with session, state, durable key, deadline and parent invocation.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "state", Kind: operation.KindEnum, Summary: "filter by state", Enum: stateEnum()},
				},
				Output: fieldsOutput(operation.OutputTable,
					"id", "session", "state", "durable", "deadline", "parent",
					"agent_id", "task_summary", "background", "tokens_used", "cost_micros",
					"error_code", "error_message", "failed_tool",
				),
			},
			{
				ID:              operationShow,
				Summary:         "Show one child run with lineage",
				Description:     "Shows one child run's lineage, attenuated grants, budget, usage and result provenance without task content or tool payloads. Result fields may reflect untrusted child execution.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params:          []operation.Param{childIDParam()},
				Output: fieldsOutput(operation.OutputRecord,
					"id", "child_session", "state", "durable_key", "deadline",
					"parent_session", "parent_turn", "parent_invocation", "agent_id", "task_summary", "background",
					"context_digest", "grants", "budget", "tokens_used", "cost_micros",
					"result_status", "result_completed_at", "result_provenance", "result_model", "result_trust",
					"error_code", "error_message", "failed_tool",
					"workspace_root", "worktree_branch", "harvest_state", "harvest_commit",
				),
			},
			{
				ID:              operationDiff,
				Summary:         "Inspect the bounded git diff of a child worktree",
				Description:     "Returns commits ahead, dirty status, changed files, diff stat, and UTF-8-bounded redacted unified patch for a child run isolated in a git worktree.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					childIDParam(),
					{Name: "stat_only", Kind: operation.KindBoolean, Default: json.RawMessage("false"), Summary: "return only diff summary without unified patch"},
					{Name: "max_bytes", Kind: operation.KindInteger, Minimum: int64Ptr(workspace.MinDiffMaxBytes), Maximum: int64Ptr(workspace.MaxDiffMaxBytes), Default: json.RawMessage("32768"), Summary: "maximum patch bytes to return"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"id", "branch", "base_commit", "commits_ahead", "dirty",
					"changed_files", "diff_stat", "patch", "truncated", "harvest_state",
				),
			},
			{
				ID:          operationMerge,
				Summary:     "Integrate a completed child worktree into its base repository",
				Description: "Captures a pre-harvest workspace checkpoint, integrates a terminal child worktree branch using the selected strategy with atomic conflict rollback, records harvest state, and cleans up the worktree.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitTransactional,
				Preview:     true,
				Params: []operation.Param{
					childIDParam(),
					{
						Name: "strategy",
						Kind: operation.KindEnum,
						Enum: []operation.EnumValue{
							{Value: workspace.HarvestStrategyFF},
							{Value: workspace.HarvestStrategySquash},
							{Value: workspace.HarvestStrategyMerge},
							{Value: workspace.HarvestStrategyCherryPick},
						},
						Default: json.RawMessage(`"squash"`),
						Summary: "git integration strategy (ff, squash, merge, or cherry-pick)",
					},
					{Name: "commit_message", Kind: operation.KindString, MaxLength: 512, Summary: "optional commit message for squash or merge"},
					{Name: "cleanup", Kind: operation.KindBoolean, Default: json.RawMessage("true"), Summary: "remove worktree and branch after successful merge"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"id", "branch", "strategy", "commit_oid", "safety_checkpoint_id", "cleaned_up", "harvest_state",
				),
			},
			{
				ID:          operationDiscard,
				Summary:     "Discard a completed child worktree and its branch",
				Description: "Safely removes a terminal child run's worktree directory and branch, requiring force=true when dirty or commits ahead exist, and marks harvest_state as discarded.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitTransactional,
				Preview:     true,
				Params: []operation.Param{
					childIDParam(),
					{Name: "force", Kind: operation.KindBoolean, Default: json.RawMessage("false"), Summary: "required when worktree is dirty or has commits ahead"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"id", "branch", "removed_worktree", "deleted_branch", "harvest_state",
				),
			},
		},
	}
}
