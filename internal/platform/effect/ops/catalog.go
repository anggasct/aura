package effectops

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "effects"

	operationApprove   = "effects.approve"
	operationList      = "effects.list"
	operationMark      = "effects.mark"
	operationPrune     = "effects.prune"
	operationReconcile = "effects.reconcile"
	operationRetry     = "effects.retry"

	maxIntentIDBytes      = 128
	maxReasonBytes        = 1024
	maxBeforeBytes        = 64
	maxApprovalTokenBytes = 64 << 10
)

func int64Ptr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func intentIDParam() operation.Param {
	return operation.Param{
		Name:      "id",
		Kind:      operation.KindString,
		Summary:   "effect intent id",
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxIntentIDBytes,
	}
}

func approvalTokenParam() operation.Param {
	return operation.Param{
		Name:      "approval_token",
		Kind:      operation.KindString,
		Secret:    true,
		MinLength: 1,
		MaxLength: maxApprovalTokenBytes,
		Summary:   "one-shot approval token",
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect and resolve durable external effects",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationApprove,
				Summary:     "Issue a one-shot owner approval token",
				Description: "Issues a short-lived one-shot owner approval token bound to one unknown effect intent, action, and reason.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					intentIDParam(),
					{
						Name:     "action",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "approval action",
						Enum: []operation.EnumValue{
							{Value: "mark-succeeded"},
							{Value: "mark-failed"},
							{Value: "retry"},
						},
					},
					{
						Name:      "reason",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxReasonBytes,
						Summary:   "operator reason for the approval",
					},
					{
						Name:    "expires",
						Kind:    operation.KindDuration,
						Default: json.RawMessage(`"5m"`),
						Summary: "approval lifetime, up to 24h",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "token", Secret: true},
						{Name: "expires_at"},
					},
				},
			},
			{
				ID:          operationList,
				Summary:     "List safe metadata for effect intents",
				Description: "Lists durable effect intents filtered by state, showing safe metadata without request or receipt payloads.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "state",
						Kind:    operation.KindEnum,
						Default: json.RawMessage(`"` + string(effect.StateUnknown) + `"`),
						Summary: "state to list",
						Enum: []operation.EnumValue{
							{Value: string(effect.StatePrepared)},
							{Value: string(effect.StateStarted)},
							{Value: string(effect.StateSucceeded)},
							{Value: string(effect.StateUnknown)},
							{Value: string(effect.StateFailed)},
						},
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: int64Ptr(1),
						Maximum: int64Ptr(500),
						Default: json.RawMessage(`100`),
						Summary: "maximum intents to list",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "state", "provider", "operation", "classification", "updated_at", "age"),
			},
			{
				ID:          operationMark,
				Summary:     "Resolve an unknown effect with an approval token",
				Description: "Marks an unknown effect intent as succeeded or failed after consuming a matching one-shot owner approval token from --approval-token-file or standard input.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					intentIDParam(),
					{
						Name:    "succeeded",
						Kind:    operation.KindBoolean,
						Summary: "resolve the effect as succeeded",
					},
					{
						Name:    "failed",
						Kind:    operation.KindBoolean,
						Summary: "resolve the effect as failed",
					},
					{
						Name:      "reason",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxReasonBytes,
						Summary:   "operator reason matching the approval token",
					},
					approvalTokenParam(),
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "state"),
			},
			{
				ID:          operationPrune,
				Summary:     "Prune old terminal effect intents",
				Description: "Deletes succeeded and failed effect intents older than the cutoff while preserving intents referenced by owner approval audits.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "before",
						Kind:      operation.KindString,
						MinLength: 1,
						MaxLength: maxBeforeBytes,
						Summary:   "delete terminal intents older than this RFC3339Nano time (default: 30d ago)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "deleted", "deleted_audits", "preserved_audits"),
			},
			{
				ID:             operationReconcile,
				Summary:        "Reconcile an unknown or abandoned effect intent",
				Description:    "Claims an expired started effect intent if needed and resolves it when a registered provider reconciler reports definitive evidence.",
				Exposure:       operation.ExposureHost,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: false,
				Params: []operation.Param{
					intentIDParam(),
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "state", "resolved"),
			},
			{
				ID:          operationRetry,
				Summary:     "Create an approved linked retry intent",
				Description: "Creates a new prepared retry intent linked to an unknown effect after consuming a matching one-shot owner approval token from --approval-token-file or standard input.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternal,
				Params: []operation.Param{
					intentIDParam(),
					approvalTokenParam(),
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "retry_of", "state"),
			},
		},
	}
}
