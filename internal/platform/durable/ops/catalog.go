package durableops

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "approvals"

	operationList    = "approvals.list"
	operationShow    = "approvals.show"
	operationResolve = "approvals.resolve"

	tokenIDLength    = 26
	digestHexLength  = 64
	maxSessionLength = 256
)

func int64Ptr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func tokenIDParam() operation.Param {
	return operation.Param{
		Name:      "token_id",
		Kind:      operation.KindString,
		Summary:   "durable approval token id",
		Required:  true,
		Position:  1,
		MinLength: tokenIDLength,
		MaxLength: tokenIDLength,
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "List, inspect, and resolve pending durable approvals",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              operationList,
				Summary:         "List open durable approval cards",
				Description:     "Lists open durable approval cards with safe metadata and optional session filter.",
				Exposure:        operation.ExposureHost,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{
						Name:      "session",
						Kind:      operation.KindString,
						MaxLength: maxSessionLength,
						Summary:   "filter by session id",
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Default: json.RawMessage(`50`),
						Minimum: int64Ptr(1),
						Maximum: int64Ptr(100),
						Summary: "maximum number of approval cards to return",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "token_id", "session_id", "tool_name", "channel", "reason_code", "expires_at"),
			},
			{
				ID:              operationShow,
				Summary:         "Inspect one durable approval card",
				Description:     "Shows one durable approval card including its digest-bound arguments and full arguments while open.",
				Exposure:        operation.ExposureHost,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params:          []operation.Param{tokenIDParam()},
				Output: fieldsOutput(
					operation.OutputRecord,
					"token_id",
					"approval_id",
					"session_id",
					"turn_id",
					"tool_name",
					"arguments_digest",
					"preview_digest",
					"arguments",
					"full_arguments",
					"reason_code",
					"taint_source",
					"state",
					"expires_at",
				),
			},
			{
				ID:          operationResolve,
				Summary:     "Resolve one durable approval card",
				Description: "Resolves one pending durable approval card with digest verification and optional grant recording.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					tokenIDParam(),
					{
						Name:     "decision",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "approval decision",
						Enum: []operation.EnumValue{
							{Value: durable.ApprovalActionApprove},
							{Value: durable.ApprovalActionReject},
							{Value: durable.ApprovalActionAllowStanding},
							{Value: durable.ApprovalActionAllowScoped},
						},
					},
					{
						Name:      "digest",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: digestHexLength,
						MaxLength: digestHexLength,
						Summary:   "sha256 hex digest of the approved arguments",
					},
					{
						Name:      "preview_digest",
						Kind:      operation.KindString,
						MinLength: digestHexLength,
						MaxLength: digestHexLength,
						Summary:   "sha256 hex digest of the previewed arguments",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "token_id", "approval_id", "state", "decision", "resolved_at"),
			},
		},
	}
}
