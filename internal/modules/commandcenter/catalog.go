package commandcenter

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "center"

	operationStatus = "center.status"
	operationLog    = "center.log"
	operationCancel = "center.cancel"
	operationSteer  = "center.steer"

	maxRunIDBytes = 64
	maxSteerBytes = 4096
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Inspect, steer, and cancel Command Center orchestration runs"},
		Descriptors: []operation.Descriptor{
			{
				ID:              operationStatus,
				Summary:         "Show Command Center run status",
				Description:     "Shows one Command Center run snapshot (steps, workers, verification) or lists active/recent runs.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "run_id", Kind: operation.KindString, Summary: "command run id", Position: 1, MinLength: 1, MaxLength: maxRunIDBytes},
				},
				Output: fieldsOutput(operation.OutputRecord, "run_id", "title", "focus", "state", "tainted", "workers", "steps"),
			},
			{
				ID:              operationLog,
				Summary:         "Read Command Center coordination log",
				Description:     "Reads bounded coordination board messages for a Command Center run.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "run_id", Kind: operation.KindString, Summary: "command run id", Required: true, Position: 1, MinLength: 1, MaxLength: maxRunIDBytes},
					{Name: "since", Kind: operation.KindInteger, Summary: "sequence cursor"},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum messages"},
				},
				Output: fieldsOutput(operation.OutputTable, "seq", "sender_role", "sender_name", "body", "tainted"),
			},
			{
				ID:          operationCancel,
				Summary:     "Cancel a Command Center run or worker",
				Description: "Cancels an active Command Center run and cascade-cancels its workers and pending clarification, or stops one named worker without halting the rest of the run.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "run_id", Kind: operation.KindString, Summary: "command run id", Required: true, Position: 1, MinLength: 1, MaxLength: maxRunIDBytes},
					{Name: "worker", Kind: operation.KindString, Summary: "optional worker name to stop without cancelling the run", MinLength: 1, MaxLength: 24},
				},
				Output: fieldsOutput(operation.OutputRecord, "run_id", "state", "worker"),
			},
			{
				ID:          operationSteer,
				Summary:     "Send an operator steering message",
				Description: "Posts an owner steering message to a Command Center run board and wakes the target.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "run_id", Kind: operation.KindString, Summary: "command run id", Required: true, Position: 1, MinLength: 1, MaxLength: maxRunIDBytes},
					{Name: "message", Kind: operation.KindString, Summary: "steering message", Required: true, Position: 2, MinLength: 1, MaxLength: maxSteerBytes},
					{Name: "target", Kind: operation.KindString, Summary: "target name or @mention", MaxLength: 32},
				},
				Output: fieldsOutput(operation.OutputRecord, "run_id", "seq"),
			},
		},
	}
}
