package shellexec

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "exec"

	operationExecAllowList   = "exec.allow-list"
	operationExecAllowAdd    = "exec.allow-add"
	operationExecAllowRevoke = "exec.allow-revoke"
)

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage auto-approved exec command prefixes",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationExecAllowList,
				Summary:     "List auto-approved exec command prefixes",
				Description: "Lists built-in read-only exec commands and active owner-saved wildcard command prefix rules.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "pattern"},
						{Name: "source"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:            operationExecAllowAdd,
				Summary:       "Allow a wildcard exec command prefix",
				Description:   "Adds a persistent 1- or 2-token command prefix rule (such as 'go test') that auto-approves matching exec calls on clean owner turns.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{
						Name:      "pattern",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						Rest:      true,
						MinLength: 1,
						MaxLength: maxPatternBytes + 2,
						Summary:   "command prefix to auto-approve (for example 'go test')",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "pattern"},
						{Name: "label"},
						{Name: "created"},
					},
				},
			},
			{
				ID:          operationExecAllowRevoke,
				Summary:     "Revoke an auto-approved exec command prefix",
				Description: "Revokes an active owner-saved exec command prefix rule by rule id or pattern.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "target",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						Rest:      true,
						MinLength: 1,
						MaxLength: maxPatternBytes + 2,
						Summary:   "allow rule id or command prefix pattern",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "pattern"},
						{Name: "revoked"},
					},
				},
			},
		},
	}
}
