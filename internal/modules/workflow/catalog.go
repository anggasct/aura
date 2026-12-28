package workflow

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "workflow"

	operationApprove         = "workflow.approve"
	operationCancel          = "workflow.cancel"
	operationDefinitions     = "workflow.definitions"
	operationInspect         = "workflow.inspect"
	operationProposalApprove = "workflow.proposal.approve"
	operationProposalReject  = "workflow.proposal.reject"
	operationProposalShow    = "workflow.proposal.show"
	operationProposals       = "workflow.proposals"
	operationPropose         = "workflow.propose"
	operationRuns            = "workflow.runs"
	operationSaveProposal    = "workflow.save-proposal"
	operationSaveRoutine     = "workflow.save-routine"
	operationSignal          = "workflow.signal"
	operationStart           = "workflow.start"
	operationValidate        = "workflow.validate"

	maxRunIDBytes      = 128
	maxProposalIDBytes = 128
	maxStepIDBytes     = 64
	maxRoutineNameLen  = 64

	startResourcesSchema = `{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string"},"uri":{"type":"string"}},"required":["kind","uri"],"additionalProperties":false}}`
	startArtifactsSchema = `{"type":"array","items":{"type":"object","properties":{"digest":{"type":"string"},"uri":{"type":"string"}},"required":["digest","uri"],"additionalProperties":false}}`
	startMetadataSchema  = `{"type":"object","additionalProperties":{"type":"string"}}`
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func runIDParam(bounded bool) operation.Param {
	param := operation.Param{
		Name:      "run_id",
		Kind:      operation.KindString,
		Summary:   "workflow run id",
		Required:  true,
		Position:  1,
		MinLength: 1,
	}
	if bounded {
		param.MaxLength = maxRunIDBytes
	}
	return param
}

func proposalIDParam() operation.Param {
	return operation.Param{
		Name:      "id",
		Kind:      operation.KindString,
		Summary:   "proposal id",
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxProposalIDBytes,
	}
}

func Catalog() operation.Catalog {
	needsWorkflows := []string{"workflows"}
	ownerSurfaces := []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat}
	cliOnly := []operation.Surface{operation.SurfaceCLI}
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Validate and run declarative workflows",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationApprove,
				Summary:     "Resolve a suspended approval step",
				Description: "Delivers a continue, redo, or stop decision (with optional owner comment) to a suspended approval step of a workflow run.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitTransactional,
				Needs:       needsWorkflows,
				Params: []operation.Param{
					runIDParam(true),
					{
						Name:      "step",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxStepIDBytes,
						Summary:   "approval step id to resolve",
					},
					{
						Name:    "decision",
						Kind:    operation.KindEnum,
						Summary: "approval decision: continue, redo, or stop",
						Enum: []operation.EnumValue{
							{Value: "continue"},
							{Value: "redo"},
							{Value: "stop"},
						},
					},
					{
						Name:      "comment",
						Kind:      operation.KindString,
						MaxLength: maxApprovalCommentSize,
						Summary:   "optional owner comment (used when asking to redo)",
					},
					{
						Name:    "reject",
						Kind:    operation.KindBoolean,
						Summary: "legacy flag equivalent to decision=stop",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "run_id", "signal", "decision"),
			},
			{
				ID:          operationCancel,
				Summary:     "Cancel a workflow run cooperatively",
				Description: cancelDescription,
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				ModuleTool:  CancelToolName,
				Needs:       needsWorkflows,
				Params:      []operation.Param{runIDParam(false)},
				Output:      fieldsOutput(operation.OutputRecord, "run_id", "workflow_id", "status"),
			},
			{
				ID:          operationDefinitions,
				Summary:     "List loaded workflow definitions",
				Description: listDescription,
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				ModuleTool:  ListToolName,
				Needs:       needsWorkflows,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "version"},
						{Name: "goal"},
						{Name: "steps", Surfaces: ownerSurfaces},
					},
				},
			},
			{
				ID:              operationInspect,
				Summary:         "Show one workflow run and its steps",
				Description:     statusDescription,
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				ModuleTool:      StatusToolName,
				Params:          []operation.Param{runIDParam(false)},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "run_id"},
						{Name: "workflow_id"},
						{Name: "definition_version", Surfaces: ownerSurfaces},
						{Name: "status"},
						{Name: "goal", Surfaces: ownerSurfaces},
						{Name: "awaiting_step_id", Surfaces: ownerSurfaces},
						{Name: "awaiting_step_kind", Surfaces: ownerSurfaces},
						{Name: "steps"},
						{Name: "correlations", Surfaces: ownerSurfaces},
					},
				},
			},
			{
				ID:          operationProposalApprove,
				Summary:     "Approve a proposal and start exactly the approved spec",
				Description: "Verifies a proposed workflow's digest and stored plan, approves it, and starts one run of that exact spec.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitTransactional,
				Needs:       needsWorkflows,
				Params:      []operation.Param{proposalIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "approved", "run_id"),
			},
			{
				ID:          operationProposalReject,
				Summary:     "Reject a proposal so nothing runs",
				Description: "Marks a proposed workflow as rejected without loading or running it.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params:      []operation.Param{proposalIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "rejected"),
			},
			{
				ID:              operationProposalShow,
				Summary:         "Show a workflow proposal and its plan",
				Description:     "Shows one agent-proposed workflow with its status, digest, taint flag, and rendered plan.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params:          []operation.Param{proposalIDParam()},
				Output:          fieldsOutput(operation.OutputRecord, "proposal_id", "status", "persona", "session", "digest", "tainted", "notice", "run_id", "plan"),
			},
			{
				ID:              operationProposals,
				Summary:         "List agent-proposed workflows",
				Description:     "Lists agent-proposed workflows with their status, proposing persona, creation time, and goal.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{
						Name:    "status",
						Kind:    operation.KindEnum,
						Summary: "filter by proposal status",
						Enum: []operation.EnumValue{
							{Value: ProposalProposed},
							{Value: ProposalApproved},
							{Value: ProposalRejected},
							{Value: ProposalExpired},
						},
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "status", "persona", "created", "goal"),
			},
			{
				ID:            operationPropose,
				Summary:       "Propose a workflow for the owner to approve",
				Description:   proposeDescription,
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				Sink:          true,
				Surfaces:      []operation.Surface{operation.SurfaceAgent},
				SurfaceReason: "a workflow proposal is the agent's request for the owner's approval",
				Needs:         needsWorkflows,
				Params: []operation.Param{
					{
						Name:     "spec",
						Kind:     operation.KindJSON,
						Required: true,
						Schema:   json.RawMessage(proposeSpecSchema),
						Summary:  "workflow specification with goal and steps",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "proposal_id", "digest", "plan", "untrusted_input", "approve_with"),
			},
			{
				ID:              operationRuns,
				Summary:         "List workflow runs",
				Description:     "Lists workflow runs with their status, definition version, and goal.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{
						Name:    "status",
						Kind:    operation.KindEnum,
						Summary: "filter by run status",
						Enum: []operation.EnumValue{
							{Value: RunQueued},
							{Value: RunRunning},
							{Value: RunSuspended},
							{Value: RunSucceeded},
							{Value: RunFailed},
							{Value: RunCancelled},
						},
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "status", "definition", "goal"),
			},
			{
				ID:           operationSaveProposal,
				Summary:      "Save an untainted workflow proposal directly as a routine",
				Description:  "Verifies a pending untainted workflow proposal digest and saves it as a versioned routine without running it first.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskChange,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Needs:        needsWorkflows,
				Params: []operation.Param{
					{
						Name:      "proposal_id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxProposalIDBytes,
						Summary:   "pending proposal id",
					},
					{
						Name:      "name",
						Kind:      operation.KindString,
						Required:  true,
						Position:  2,
						MinLength: 1,
						MaxLength: maxRoutineNameLen,
						Summary:   "routine name",
					},
					{
						Name:      "digest",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 12,
						MaxLength: 64,
						Summary:   "proposal SHA-256 digest",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "version", "name", "digest"),
			},
			{
				ID:          operationSaveRoutine,
				Summary:     "Save a succeeded generated workflow run as a named routine",
				Description: saveRoutineDescription,
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       needsWorkflows,
				Params: []operation.Param{
					{
						Name:      "run_id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxRunIDBytes,
						Summary:   "succeeded workflow run id",
					},
					{
						Name:      "name",
						Kind:      operation.KindString,
						Required:  true,
						Position:  2,
						MinLength: 1,
						MaxLength: maxRoutineNameLen,
						Summary:   "routine name",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "version"),
			},
			{
				ID:          operationSignal,
				Summary:     "Deliver a payload to a suspended wait step",
				Description: "Delivers a JSON payload signal to a suspended wait step of a workflow run.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       needsWorkflows,
				Params: []operation.Param{
					runIDParam(true),
					{
						Name:      "step",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxStepIDBytes,
						Summary:   "wait step id to signal",
					},
					{
						Name:     "payload",
						Kind:     operation.KindJSON,
						Required: true,
						Schema:   json.RawMessage(`{}`),
						Summary:  "signal payload as JSON",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "run_id", "signal"),
			},
			{
				ID:          operationStart,
				Summary:     "Start one workflow run",
				Description: startDescription,
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Sink:        true,
				ModuleTool:  StartToolName,
				Needs:       needsWorkflows,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						Summary:   "workflow definition id",
					},
					{
						Name:      "objective",
						Kind:      operation.KindString,
						MaxLength: MaxObjectiveRunes,
						Summary:   "goal or objective for this run",
					},
					{
						Name:     "resources",
						Kind:     operation.KindJSON,
						Surfaces: cliOnly,
						Schema:   json.RawMessage(startResourcesSchema),
						Summary:  "resource references as a JSON array",
					},
					{
						Name:     "artifacts",
						Kind:     operation.KindJSON,
						Surfaces: cliOnly,
						Schema:   json.RawMessage(startArtifactsSchema),
						Summary:  "artifact references as a JSON array",
					},
					{
						Name:     "permissions",
						Kind:     operation.KindStrings,
						Surfaces: cliOnly,
						Summary:  "run permissions",
					},
					{
						Name:     "metadata",
						Kind:     operation.KindJSON,
						Surfaces: cliOnly,
						Schema:   json.RawMessage(startMetadataSchema),
						Summary:  "run metadata as a JSON object",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "run_id", "workflow_id", "status"),
			},
			{
				ID:          operationValidate,
				Summary:     "Validate a workflow definition file",
				Description: "Validates a workflow definition YAML file against configured tools, personas, and sibling workflow definitions.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceCLI, Text: "Validates a workflow definition YAML file on this host against configured tools, personas, and sibling workflow definitions."},
					{Surface: operation.SurfaceAgent, Text: "Validates a workflow definition YAML file inside the workspace against configured tools, personas, and sibling workflow definitions."},
				},
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskRead,
				Commit:        operation.CommitNone,
				Surfaces:      []operation.Surface{operation.SurfaceCLI, operation.SurfaceAgent},
				SurfaceReason: "workflow definition files are opened from the host CLI or agent workspace, not from chat",
				Params: []operation.Param{
					{
						Name:     "file",
						Kind:     operation.KindPath,
						Required: true,
						Position: 1,
						Summary:  "workflow definition YAML file",
						Texts: []operation.SurfaceText{
							{Surface: operation.SurfaceCLI, Text: "workflow definition YAML file path on this host"},
							{Surface: operation.SurfaceAgent, Text: "workflow definition YAML file path inside the workspace"},
						},
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "valid"),
			},
		},
	}
}
