package personaeval

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "persona"

	operationList        = "persona.list"
	operationEval        = "persona.eval"
	operationEvalResults = "persona.eval-results"

	maxPersonaIDBytes = 64
)

func int64Ptr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func personaIDParam() operation.Param {
	return operation.Param{
		Name:      "id",
		Kind:      operation.KindString,
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxPersonaIDBytes,
		Summary:   "persona id",
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect personas and run persona evaluations",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:             operationEval,
				Summary:        "Run a persona evaluation and record the result",
				Description:    "Runs a persona's policy evaluation, and optionally its live behavior evaluation when --behavior is set, recording the result.",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: true,
				Params: []operation.Param{
					personaIDParam(),
					{
						Name:    "behavior",
						Kind:    operation.KindBoolean,
						Summary: "also run the live behavior evaluation (persona must set evals.behavior)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "persona", "digest", "cases", "failed", "failed_cases", "behavior_lines", "result"),
			},
			{
				ID:              operationEvalResults,
				Summary:         "List recorded evaluation results for a persona",
				Description:     "Lists recorded policy and behavior evaluation runs for one persona, newest first.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					personaIDParam(),
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: int64Ptr(1),
						Maximum: int64Ptr(200),
						Default: json.RawMessage(`20`),
						Summary: "maximum results to list",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "created", "layer", "result", "cases", "failed", "digest", "current"),
			},
			{
				ID:          operationList,
				Summary:     "List personas with their soul source and digest",
				Description: "Lists every registered persona with its display name, soul source, soul SHA-256 prefix, and model route.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputTable, "id", "name", "soul", "soul_sha256", "model_route"),
			},
		},
	}
}
