package privacy

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "privacy"

	operationStatus    = "privacy.status"
	operationTestScrub = "privacy.test-scrub"

	maxTestScrubInputBytes = 16 << 10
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
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect privacy egress zones and test PII scrubbing",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationStatus,
				Summary:     "Show privacy egress zones, effective persona modes, and scrub counts",
				Description: "Reports active model egress zones, effective per-persona privacy modes, global egress_scrub configuration, edge model health, and aggregate replacement counts without exposing raw PII.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputRecord, "egress_scrub", "local_ner_enabled", "edge_route", "edge_healthy", "egress_zones", "persona_modes", "replacement_counts"),
			},
			{
				ID:          operationTestScrub,
				Summary:     "Dry-run PII scrubbing on sample text",
				Description: "Runs secret screening first to refuse raw credentials, then applies deterministic nonced PII pseudonymization to sample text without persisting or logging the input or output.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "text",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxTestScrubInputBytes,
						Summary:   "sample text to test against the privacy scrubber",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "scrubbed", "replacement_count", "classes"),
			},
		},
	}
}
