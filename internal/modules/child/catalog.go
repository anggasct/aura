package child

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "children"

	operationCancel = "children.cancel"
	operationList   = "children.list"
	operationShow   = "children.show"

	maxChildIDBytes = 128
	listedChildCap  = 1000
)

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
				),
			},
		},
	}
}
