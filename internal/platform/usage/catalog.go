package usage

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "usage"

	operationStatus    = "usage.status"
	operationSummary   = "usage.summary"
	operationEntries   = "usage.entries"
	operationPrices    = "usage.prices"
	operationReconcile = "usage.reconcile"

	usageGroupPersona   = "persona"
	usageUnattributedID = "(unattributed)"
)

func int64Ptr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect model spend, entries, prices, and reconcile reservations",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationStatus,
				Summary:     "Report current day and month spend against budget caps",
				Description: "Reports UTC day and month spend against configured caps, plus optional per-persona breakdown.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "by",
						Kind:    operation.KindEnum,
						Summary: "group spend breakdown by persona",
						Enum: []operation.EnumValue{
							{Value: usageGroupPersona},
						},
					},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Header: []operation.OutputField{
						{Name: "day"},
						{Name: "month"},
						{Name: "day_used_micros"},
						{Name: "day_reserved_micros"},
						{Name: "day_settled_micros"},
						{Name: "daily_cap_micros"},
						{Name: "day_remaining_micros"},
						{Name: "month_used_micros"},
						{Name: "month_reserved_micros"},
						{Name: "month_settled_micros"},
						{Name: "monthly_cap_micros"},
						{Name: "month_remaining_micros"},
						{Name: "active_reservations"},
					},
					Fields: []operation.OutputField{
						{Name: "persona"},
						{Name: "day_used_micros"},
						{Name: "month_used_micros"},
					},
				},
			},
			{
				ID:          operationSummary,
				Summary:     "Report monthly spending grouped by category",
				Description: "Reports current day and month settled spend partitioned across chats, automations, team work, upkeep, bots, and calls, with reserved spend reported separately.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "month",
						Kind:      operation.KindString,
						MinLength: 7,
						MaxLength: 7,
						Summary:   "month to summarize in YYYY-MM format (defaults to current month)",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Header: []operation.OutputField{
						{Name: "day"},
						{Name: "month"},
						{Name: "currency"},
						{Name: "day_settled_micros"},
						{Name: "day_reserved_micros"},
						{Name: "month_settled_micros"},
						{Name: "month_reserved_micros"},
						{Name: "daily_budget_micros"},
						{Name: "monthly_budget_micros"},
						{Name: "has_unpriced_external_calls"},
					},
					Fields: []operation.OutputField{
						{Name: "group"},
						{Name: "label"},
						{Name: "settled_micros"},
						{Name: "call_count"},
					},
				},
			},
			{
				ID:          operationEntries,
				Summary:     "List settled usage entries, newest first",
				Description: "Lists settled model usage ledger entries with reservation id, model definition, token counts, cost micros, accounting kind, and price version.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: int64Ptr(1),
						Maximum: int64Ptr(500),
						Default: json.RawMessage(`50`),
						Summary: "maximum entries to list",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "recorded_at", "reservation_id", "model", "input", "output", "cost_micros", "accounting", "price_version"),
			},
			{
				ID:          operationPrices,
				Summary:     "List versioned price records",
				Description: "Lists loaded model price records sorted by model definition and effective start date.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:     "prices",
						Kind:     operation.KindPath,
						Surfaces: []operation.Surface{operation.SurfaceCLI},
						Summary:  "path to the operator price file (default: prices.yaml beside config)",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "model", "currency", "in", "out", "cache", "reasoning", "effective_from", "effective_to", "rate", "source"),
			},
			{
				ID:          operationReconcile,
				Summary:     "Expire stale reservations and release expired ones",
				Description: "Expires active usage reservations past their TTL and marks expired reservations reconciled without deleting ledger rows.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Output:      fieldsOutput(operation.OutputRecord, "expired", "reconciled"),
			},
		},
	}
}
