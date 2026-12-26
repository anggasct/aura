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
		{Name: "approval_label"},
		{Name: "approval_source"},
		{Name: "approval_expires_at"},
		{Name: "configured_approval_mode"},
		{Name: "sandbox_mode"},
		{Name: "sandbox_label"},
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
			Summary: "Manage owner safety levels and protected area settings",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationSecurityStatus,
				Summary:     "Show effective safety level and protected area status",
				Description: "Shows effective and configured owner safety level (Ask about everything, Ask about risky things, or Don't ask) and protected area status.",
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
				Summary:       "Set owner safety level",
				Description:   "Persists a runtime override for owner safety level: strict (Ask about everything), auto_safe (Ask about risky things), or bypass (Don't ask). Loosening is refused in messenger chats.",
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
						Summary: "safety level: strict (Ask about everything), auto_safe (Ask about risky things), or bypass (Don't ask)",
					},
					{
						Name:    "ttl",
						Kind:    operation.KindString,
						Summary: "optional expiry for Don't ask (e.g. 1h, until_tonight, or until_changed)",
					},
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: statusOutputFields(),
				},
			},
			{
				ID:            operationSecuritySandbox,
				Summary:       "Set protected area or full access mode",
				Description:   "Persists a runtime override for protected area (enforce) or full access (none). Loosening is refused in messenger chats.",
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
						Summary: "enforce (Protected area) or none (Full access)",
					},
					{
						Name:    "ttl",
						Kind:    operation.KindString,
						Summary: "optional expiry duration for full access (e.g. 15m, 30m, 1h; between 1m and 24h)",
					},
				},
				Output: operation.Output{
					Kind:   operation.OutputRecord,
					Fields: statusOutputFields(),
				},
			},
			{
				ID:            operationSecurityReset,
				Summary:       "Reset safety overrides to config defaults",
				Description:   "Clears persisted safety overrides so effective levels return to the configured defaults. Loosening resets are refused in messenger chats.",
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
