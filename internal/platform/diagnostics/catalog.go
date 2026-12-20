package diagnostics

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName        = "diagnostics"
	OperationErrors  = "diagnostics.errors"
	OperationResolve = "diagnostics.resolve"
	OperationPrune   = "diagnostics.prune"
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func enumValues(values ...string) []operation.EnumValue {
	out := make([]operation.EnumValue, 0, len(values))
	for _, v := range values {
		out = append(out, operation.EnumValue{Value: v})
	}
	return out
}

func int64Ptr(v int64) *int64 { return &v }

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect, triage, and prune self-hosted client error diagnostics",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:            OperationErrors,
				Summary:       "List deduplicated scrubbed client error groups",
				Description:   "Lists deduplicated scrubbed client error groups and 24-hour diagnostic summary from SQLite.",
				Exposure:      operation.ExposureOwner,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "client diagnostics listing is restricted to the host CLI and app diagnostics API",
				Risk:          operation.RiskRead,
				Commit:        operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "status",
						Kind:    operation.KindEnum,
						Enum:    enumValues("open", "resolved", "ignored", "all"),
						Summary: "filter by status (open, resolved, ignored, all)",
					},
					{
						Name:    "platform",
						Kind:    operation.KindEnum,
						Enum:    enumValues(PlatformWeb, PlatformDesktop, PlatformAndroid, PlatformIOS),
						Summary: "filter by client platform (web, desktop, android, ios)",
					},
					{
						Name:    "severity",
						Kind:    operation.KindEnum,
						Enum:    enumValues(SeverityWarn, SeverityError, SeverityFatal),
						Summary: "filter by severity (warn, error, fatal)",
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: int64Ptr(1),
						Maximum: int64Ptr(MaxListLimit),
						Summary: "maximum number of error groups to return (default 50, max 200)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "summary", "groups", "next_cursor"),
			},
			{
				ID:            OperationResolve,
				Summary:       "Update triage status of a client error group",
				Description:   "Marks a client error group as resolved, ignored, or open.",
				Exposure:      operation.ExposureOwner,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "client diagnostics triage is restricted to the host CLI and app diagnostics API",
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "group_id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: 64,
						Summary:   "client error group identifier",
					},
					{
						Name:    "status",
						Kind:    operation.KindEnum,
						Enum:    enumValues(StatusResolved, StatusIgnored, StatusOpen),
						Summary: "target status (resolved, ignored, open; default resolved)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "group"),
			},
			{
				ID:            OperationPrune,
				Summary:       "Prune expired or excess client error diagnostics records",
				Description:   "Runs bounded retention cleanup on client_error_group and client_error_event tables.",
				Exposure:      operation.ExposureHost,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "client diagnostics retention pruning is restricted to the host CLI",
				Risk:          operation.RiskChange,
				Commit:        operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "older_than",
						Kind:      operation.KindString,
						MaxLength: 32,
						Summary:   "delete records older than duration (e.g. 30d, 24h; defaults to configured retention_days)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "deleted_groups", "deleted_events"),
			},
		},
	}
}
