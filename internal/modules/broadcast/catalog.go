package broadcast

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "broadcast"

	operationNotify    = "broadcast.notify"
	operationReconcile = "broadcast.reconcile"
	operationStatus    = "broadcast.status"

	maxBroadcastIDBytes   = 128
	maxMessageBytes       = 4000
	maxStateFilterBytes   = 128
	maxStatusLimit        = 1000
	defaultStatusLimitRaw = "100"
)

func ptr(value int64) *int64 {
	return &value
}

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Inspect and send proactive owner notifications"},
		Descriptors: []operation.Descriptor{
			{
				ID:            operationNotify,
				Summary:       "Send a proactive notification to the owner",
				Description:   "Queues a notification for delivery to the configured owner destination. Quiet hours hold non-urgent notices for digest delivery.",
				Texts:         []operation.SurfaceText{{Surface: operation.SurfaceAgent, Text: "Queues a notification to the owner's configured destination. No approval card is needed, including on scheduled turns. Priority may be info or warning (urgent is CLI-only). Quiet hours hold notices for digest delivery. Agent notices are rate-limited per session and globally per hour, and tainted turns carry a provenance line."}},
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitExternalIdempotent,
				OwnerNotice:   true,
				Surfaces:      []operation.Surface{operation.SurfaceCLI, operation.SurfaceAgent},
				SurfaceReason: "owners notify themselves from the CLI or through the agent, not from a chat command",
				Needs:         []string{"durable"},
				Params: []operation.Param{
					{Name: "message", Kind: operation.KindString, Summary: "notification message text", Required: true, Position: 1, Rest: true, MinLength: 1, MaxLength: maxMessageBytes},
					{
						Name:    "priority",
						Kind:    operation.KindEnum,
						Summary: "notification priority",
						Texts:   []operation.SurfaceText{{Surface: operation.SurfaceAgent, Text: "notification priority (info or warning)"}},
						Default: json.RawMessage(`"` + PriorityInfo + `"`),
						Enum: []operation.EnumValue{
							{Value: PriorityInfo},
							{Value: PriorityWarning},
							{Value: PriorityUrgent, Surfaces: []operation.Surface{operation.SurfaceCLI}},
						},
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "priority", "destination", "state", "not_before"),
			},
			{
				ID:          operationReconcile,
				Summary:     "Settle an unknown broadcast or restart a stalled run",
				Description: "Reconciles a broadcast item in unknown state against its linked effect provider or applies an explicit audited operator resolution (mark_sent, resend, abandon), or restarts a stalled held or scheduled run that is already due.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternal,
				Needs:       []string{"durable"},
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "broadcast item id", Required: true, Position: 1, MinLength: 1, MaxLength: maxBroadcastIDBytes},
					{
						Name:    "action",
						Kind:    operation.KindEnum,
						Summary: "resolution action (probe, mark_sent, resend, or abandon)",
						Default: json.RawMessage(`"` + ReconcileActionProbe + `"`),
						Enum: []operation.EnumValue{
							{Value: ReconcileActionProbe},
							{Value: ReconcileActionMarkSent},
							{Value: ReconcileActionResend},
							{Value: ReconcileActionAbandon},
						},
					},
					{Name: "reason", Kind: operation.KindString, Summary: "operator audit reason (required for mark_sent, resend, abandon)", MinLength: 1, MaxLength: maxReconcileReasonBytes},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "result", "state", "effect_id", "resend_id"),
			},
			{
				ID:              operationStatus,
				Summary:         "List broadcast notifications",
				Description:     "Lists proactive broadcast notifications without content unless show-content is set. Notification content may carry text from untrusted conversations.",
				Texts:           []operation.SurfaceText{{Surface: operation.SurfaceAgent, Text: "Lists proactive broadcast notifications without content unless show_content is true. Notification content may carry text from untrusted conversations."}},
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "state", Kind: operation.KindString, Summary: "comma-separated lifecycle states to show", MinLength: 1, MaxLength: maxStateFilterBytes},
					{Name: "show_content", Kind: operation.KindBoolean, Summary: "include notification content in the output", Default: json.RawMessage("false")},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows to show", Minimum: ptr(1), Maximum: ptr(maxStatusLimit), Default: json.RawMessage(defaultStatusLimitRaw)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "producer", "priority", "destination", "state", "not_before", "attempts", "effect", "age", "content"),
			},
		},
	}
}
