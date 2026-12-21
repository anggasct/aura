package securityops

import (
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/security"
)

const (
	GroupName = "security"

	operationSecurityStatus   = "security.status"
	operationSecurityApproval = "security.approval"
	operationSecuritySandbox  = "security.sandbox"
	operationSecurityReset    = "security.reset"
)

func statusOutputFields() []operation.OutputField {
	return []operation.OutputField{
		{Name: "approval_mode"},
		{Name: "approval_source"},
		{Name: "configured_approval_mode"},
		{Name: "sandbox_mode"},
		{Name: "sandbox_source"},
		{Name: "configured_sandbox_mode"},
		{Name: "sandbox_expires_at"},
		{Name: "updated_at"},
		{Name: "updated_by"},
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage owner approval and sandbox modes",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationSecurityStatus,
				Summary:     "Show effective approval and sandbox modes",
				Description: "Shows effective and configured owner approval and sandbox modes along with whether a persisted override is active.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: statusOutputFields(),
				},
			},
			{
				ID:            operationSecurityApproval,
				Summary:       "Set owner approval mode",
				Description:   "Persists a runtime override for owner tool approval mode (strict, auto_safe, or bypass). Non-owner and webhook turns never bypass.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Params: []operation.Param{
					{
						Name:     "mode",
						Kind:     operation.KindEnum,
						Required: true,
						Position: 1,
						Enum: []operation.EnumValue{
							{Value: string(security.ApprovalModeStrict)},
							{Value: string(security.ApprovalModeAutoSafe)},
							{Value: string(security.ApprovalModeBypass)},
						},
						Summary: "owner approval mode (strict, auto_safe, or bypass)",
					},
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: statusOutputFields(),
				},
			},
			{
				ID:            operationSecuritySandbox,
				Summary:       "Set owner sandbox mode",
				Description:   "Persists a runtime override for owner tool sandbox mode (enforce or none). Non-owner and webhook turns always enforce sandboxing.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Params: []operation.Param{
					{
						Name:     "mode",
						Kind:     operation.KindEnum,
						Required: true,
						Position: 1,
						Enum: []operation.EnumValue{
							{Value: string(security.SandboxModeEnforce)},
							{Value: string(security.SandboxModeNone)},
						},
						Summary: "owner sandbox mode (enforce or none)",
					},
					{
						Name:    "ttl",
						Kind:    operation.KindString,
						Summary: "optional expiry duration for none mode (e.g. 15m, 30m, 1h; between 1m and 24h)",
					},
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: statusOutputFields(),
				},
			},
			{
				ID:            operationSecurityReset,
				Summary:       "Reset security mode overrides to config defaults",
				Description:   "Clears persisted approval and sandbox mode overrides so effective modes return to the configured values.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: statusOutputFields(),
				},
			},
		},
	}
}
