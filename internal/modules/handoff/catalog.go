package handoff

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "handoff"

	operationList    = "handoff.list"
	operationRelease = "handoff.release"
	operationReply   = "handoff.reply"

	maxSessionIDBytes = 512
	maxReplyTextBytes = 16384
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func sessionParam() operation.Param {
	return operation.Param{Name: "session", Kind: operation.KindString, Summary: "session id", Required: true, Position: 1, MinLength: 1, MaxLength: maxSessionIDBytes}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Inspect, reply to, and release handed-off sessions"},
		Descriptors: []operation.Descriptor{
			{
				ID:              operationList,
				Summary:         "List open handoffs",
				Description:     "Lists sessions currently handed off to the owner with principal, persona, opened time and reason. Reasons may include text from third-party conversations.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Output:          fieldsOutput(operation.OutputTable, "session", "principal", "persona", "opened", "reason"),
			},
			{
				ID:          operationRelease,
				Summary:     "Hand a conversation back to the persona",
				Description: "Closes an open handoff so the persona resumes answering the session, and notifies the recorded channel target. Only the owner releases a handoff.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params:      []operation.Param{sessionParam()},
				Output:      fieldsOutput(operation.OutputRecord, "released"),
			},
			{
				ID:          operationReply,
				Summary:     "Reply as the persona in a handed-off session",
				Description: "Delivers the owner's reply as the session's persona to the recorded channel target, journals it into the session history and records the owner action. Only the owner replies to a handed-off session.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternal,
				Params: []operation.Param{
					sessionParam(),
					{Name: "text", Kind: operation.KindString, Summary: "reply text", Required: true, Position: 2, Rest: true, MinLength: 1, MaxLength: maxReplyTextBytes},
				},
				Output: fieldsOutput(operation.OutputRecord, "replied"),
			},
		},
	}
}
