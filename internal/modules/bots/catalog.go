package bots

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "bot"

	operationTest       = "bot.test"
	operationUseVersion = "bot.use-version"

	maxBotIDBytes = 64
)

func int64Ptr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func botIDParam() operation.Param {
	return operation.Param{
		Name:      "id",
		Kind:      operation.KindString,
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxBotIDBytes,
		Summary:   "bot persona id",
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Test and activate frozen bot versions",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              operationTest,
				Summary:         "Run safety, document, and owner tests for a bot version",
				Description:     "Runs fixed safety tests, generated document checks, and owner tests against an isolated copy of a bot version using an independent judge.",
				Exposure:        operation.ExposureOwner,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				LongRunning:     true,
				ReachesNetwork:  true,
				UntrustedOutput: true,
				Needs:           []string{"models", "knowledge"},
				Params: []operation.Param{
					botIDParam(),
					{
						Name:    "version",
						Kind:    operation.KindInteger,
						Minimum: int64Ptr(1),
						Summary: "specific version number to test (defaults to newest version)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "bot", "version", "state", "safety_passed", "safety_failed", "docs_passed", "docs_failed", "owner_passed", "owner_failed", "auto_went_live", "budget_reached", "judge_models", "result"),
			},
			{
				ID:            operationUseVersion,
				Summary:       "Activate a tested bot version as live",
				Description:   "Promotes a safety-passing bot version to live (or rolls back to an older version) while keeping removed documents excluded.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Needs:         []string{"knowledge"},
				Params: []operation.Param{
					botIDParam(),
					{
						Name:     "version",
						Kind:     operation.KindInteger,
						Required: true,
						Position: 2,
						Minimum:  int64Ptr(1),
						Summary:  "version number to put live",
					},
					{
						Name:    "allow_wrong",
						Kind:    operation.KindBoolean,
						Summary: "put live even when non-safety document or owner tests failed (never bypasses safety)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "bot", "version", "previous_live_version", "state", "collection", "result"),
			},
		},
	}
}
