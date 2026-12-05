package plan

import "github.com/anggasct/aura/internal/platform/operation"

const (
	PlanGroupName = "plan"
	TodoGroupName = "todo"

	operationPlanStart   = "plan.start"
	operationPlanShow    = "plan.show"
	operationPlanApprove = "plan.approve"
	operationPlanReject  = "plan.reject"
	operationPlanExecute = "plan.execute"
	operationPlanCancel  = "plan.cancel"

	operationTodoShow  = "todo.show"
	operationTodoClear = "todo.clear"
)

func planOutputFields() []operation.OutputField {
	return []operation.OutputField{
		{Name: "plan_id"},
		{Name: "session_id"},
		{Name: "state"},
		{Name: "revision"},
		{Name: "digest"},
		{Name: "goal"},
		{Name: "steps"},
		{Name: "rendered"},
	}
}

func todoOutputFields() []operation.OutputField {
	return []operation.OutputField{
		{Name: "session_id"},
		{Name: "focus"},
		{Name: "count"},
		{Name: "rendered"},
	}
}

func sessionParam() operation.Param {
	return operation.Param{
		Name:    "session",
		Kind:    operation.KindString,
		Summary: "session id (defaults to current chat session)",
	}
}

func PlanCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    PlanGroupName,
			Summary: "Plan-then-approve-then-execute mode",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationPlanStart,
				Summary:     "Start a read-only planning session for a goal",
				Description: "Starts a durable draft plan in the current session and enables the read-only planning gate until the submitted plan is approved, rejected, or cancelled.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "goal",
						Kind:     operation.KindString,
						Required: true,
						Position: 1,
						Summary:  "goal to plan before executing",
					},
					sessionParam(),
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: planOutputFields(),
				},
			},
			{
				ID:          operationPlanShow,
				Summary:     "Show the active session plan and step statuses",
				Description: "Shows the current session's durable plan state, revision, digest, and ordered step checklist.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params:      []operation.Param{sessionParam()},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: planOutputFields(),
				},
			},
			{
				ID:          operationPlanApprove,
				Summary:     "Approve the submitted plan digest for execution",
				Description: "Approves the current awaiting_approval plan revision bound to its exact canonical digest and lifts the read-only planning gate.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "digest",
						Kind:     operation.KindString,
						Position: 1,
						Summary:  "expected canonical plan digest (optional when approving the active session plan)",
					},
					sessionParam(),
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: planOutputFields(),
				},
			},
			{
				ID:          operationPlanReject,
				Summary:     "Reject the active session plan",
				Description: "Marks the current plan rejected and lifts the read-only planning gate.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "reason",
						Kind:     operation.KindString,
						Position: 1,
						Summary:  "optional rejection note",
					},
					sessionParam(),
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: planOutputFields(),
				},
			},
			{
				ID:          operationPlanExecute,
				Summary:     "Begin execution of an approved session plan",
				Description: "Revalidates the approved plan digest, expiry, policy, and capabilities, then transitions the plan to executing.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params:      []operation.Param{sessionParam()},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: planOutputFields(),
				},
			},
			{
				ID:          operationPlanCancel,
				Summary:     "Cancel the active session plan",
				Description: "Cancels the current session plan and lifts the read-only planning gate.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "reason",
						Kind:     operation.KindString,
						Position: 1,
						Summary:  "optional cancellation note",
					},
					sessionParam(),
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: planOutputFields(),
				},
			},
		},
	}
}

func TodoCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    TodoGroupName,
			Summary: "Inspect or clear the session todo checklist",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationTodoShow,
				Summary:     "Show the current session todo checklist",
				Description: "Displays the active todo checklist and focus summary for the current session.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params:      []operation.Param{sessionParam()},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: todoOutputFields(),
				},
			},
			{
				ID:          operationTodoClear,
				Summary:     "Clear the current session todo checklist",
				Description: "Clears all active todo items in the current session.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params:      []operation.Param{sessionParam()},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: todoOutputFields(),
				},
			},
		},
	}
}
