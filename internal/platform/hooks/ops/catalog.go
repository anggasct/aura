package hooksops

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "hooks"

	operationHooksList = "hooks.list"
	operationHooksTest = "hooks.test"
)

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect and dry-run declarative lifecycle hooks",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationHooksList,
				Summary:     "List configured lifecycle hook rules",
				Description: "Lists configured declarative PreToolUse, PostToolUse, and Stop verifier hook rules with their matchers, failure policies, timeouts, and pinned SHA-256 prefixes.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "event"},
						{Name: "mode"},
						{Name: "failure_policy"},
						{Name: "timeout"},
						{Name: "tools"},
						{Name: "path_globs"},
						{Name: "sha256_prefix"},
					},
				},
			},
			{
				ID:          operationHooksTest,
				Summary:     "Dry-run one configured lifecycle hook rule",
				Description: "Evaluates one named lifecycle hook rule against synthetic tool input in the sandbox so operators can verify SHA-256 pins and JSON output contracts.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:     "id",
						Kind:     operation.KindString,
						Required: true,
						Position: 1,
						Summary:  "configured hook rule id",
					},
					{
						Name:    "tool_name",
						Kind:    operation.KindString,
						Summary: "synthetic tool name to evaluate against",
					},
					{
						Name:    "arguments_json",
						Kind:    operation.KindString,
						Summary: "synthetic JSON object of tool arguments",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "matched"},
						{Name: "decision"},
						{Name: "status"},
						{Name: "duration_ms"},
						{Name: "error_code"},
						{Name: "diagnostics"},
					},
				},
			},
		},
	}
}
