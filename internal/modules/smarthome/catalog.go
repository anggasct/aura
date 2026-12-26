package smarthome

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "home"

	operationHomeStatus          = "home.status"
	operationHomeList            = "home.list"
	operationHomeActuate         = "home.actuate"
	operationHomeSecurityActuate = "home.security-actuate"
	operationHomeRulesList       = "home.rules-list"
	operationHomeDevicesSync     = "home.devices-sync"
	operationHomeDevicesAllow    = "home.devices-allow"
	operationHomeDevicesRevoke   = "home.devices-revoke"
	operationHomeRulesUpsert     = "home.rules-upsert"
	operationHomeRulesDelete     = "home.rules-delete"
)

func intPtr(v int64) *int64 { return &v }

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Observe and control allowed Home Assistant devices",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              operationHomeStatus,
				Summary:         "Read live Home Assistant connection, presence, and home summary",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				ReachesNetwork:  true,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "online"},
						{Name: "offline_since"},
						{Name: "presence"},
						{Name: "open_doors"},
						{Name: "unlocked_locks"},
						{Name: "allowed_entities"},
						{Name: "active_rules"},
					},
				},
			},
			{
				ID:              operationHomeList,
				Summary:         "List allowed smart home entities",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "area", Kind: operation.KindString, Summary: "filter by area id or name", MaxLength: 128},
					{Name: "domain", Kind: operation.KindString, Summary: "filter by Home Assistant domain", MaxLength: 64},
					{Name: "hazard_class", Kind: operation.KindEnum, Summary: "filter by hazard class", Enum: hazardEnumValues()},
					{Name: "state", Kind: operation.KindString, Summary: "filter by current state", MaxLength: 128},
					{Name: "include_pending", Kind: operation.KindBoolean, Summary: "include pending devices (owner CLI/chat only)", Default: json.RawMessage(`false`), Surfaces: []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat}},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "entity_id"},
						{Name: "friendly_name"},
						{Name: "area_name"},
						{Name: "state"},
						{Name: "hazard_class"},
						{Name: "access_mode"},
						{Name: "status"},
					},
				},
			},
			{
				ID:              operationHomeActuate,
				Summary:         "Run a service on an allowed reversible smart home device",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Sink:            true,
				UntrustedOutput: true,
				ReachesNetwork:  true,
				Params: []operation.Param{
					{Name: "entity_id", Kind: operation.KindString, Summary: "target entity id", Required: true, Position: 1, MinLength: 3, MaxLength: 192},
					{Name: "service", Kind: operation.KindString, Summary: "Home Assistant service name", Required: true, Position: 2, MinLength: 1, MaxLength: 64},
					{Name: "domain", Kind: operation.KindString, Summary: "optional domain override", MaxLength: 64},
					{Name: "data", Kind: operation.KindJSON, Summary: "optional service data JSON object", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "entity_id"},
						{Name: "domain"},
						{Name: "service"},
						{Name: "state"},
						{Name: "overridden_rules"},
					},
				},
			},
			{
				ID:              operationHomeSecurityActuate,
				Summary:         "Run a service on a security-critical or irreversible home device",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskDestructive,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Sink:            true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				UntrustedOutput: true,
				ReachesNetwork:  true,
				Params: []operation.Param{
					{Name: "entity_id", Kind: operation.KindString, Summary: "target security entity id", Required: true, Position: 1, MinLength: 3, MaxLength: 192},
					{Name: "service", Kind: operation.KindString, Summary: "Home Assistant service name", Required: true, Position: 2, MinLength: 1, MaxLength: 64},
					{Name: "domain", Kind: operation.KindString, Summary: "optional domain override", MaxLength: 64},
					{Name: "data", Kind: operation.KindJSON, Summary: "optional service data JSON object", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "entity_id"},
						{Name: "domain"},
						{Name: "service"},
						{Name: "state"},
						{Name: "overridden_rules"},
					},
				},
			},
			{
				ID:              operationHomeRulesList,
				Summary:         "List deterministic smart home rules and active overrides",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "rules"},
						{Name: "overrides"},
					},
				},
			},
			{
				ID:              operationHomeDevicesSync,
				Summary:         "Sync Home Assistant areas and entities as pending by default",
				Exposure:        operation.ExposureOwner,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				UntrustedOutput: true,
				ReachesNetwork:  true,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "added"},
						{Name: "updated"},
						{Name: "total"},
					},
				},
			},
			{
				ID:              operationHomeDevicesAllow,
				Summary:         "Approve one smart home entity or area for Aura access",
				Exposure:        operation.ExposureOwner,
				Risk:            operation.RiskTrustGrant,
				Commit:          operation.CommitTransactional,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "entity_id", Kind: operation.KindString, Summary: "entity id to allow", MaxLength: 192},
					{Name: "area_id", Kind: operation.KindString, Summary: "area id to allow in batch", MaxLength: 128},
					{Name: "access_mode", Kind: operation.KindEnum, Summary: "read_only or control", Required: true, Enum: []operation.EnumValue{{Value: string(AccessModeReadOnly)}, {Value: string(AccessModeControl)}}},
					{Name: "hazard_class", Kind: operation.KindEnum, Summary: "optional hazard class (cannot downgrade below floor)", Enum: hazardEnumValues()},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "allowed_count"},
						{Name: "entities"},
					},
				},
			},
			{
				ID:       operationHomeDevicesRevoke,
				Summary:  "Revoke Aura access for one smart home entity or area",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "entity_id", Kind: operation.KindString, Summary: "entity id to revoke", MaxLength: 192},
					{Name: "area_id", Kind: operation.KindString, Summary: "area id to revoke", MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "revoked_count"},
					},
				},
			},
			{
				ID:       operationHomeRulesUpsert,
				Summary:  "Create or update a deterministic smart home rule",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "optional existing rule id", MaxLength: 128},
					{Name: "name", Kind: operation.KindString, Summary: "rule name", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "priority", Kind: operation.KindInteger, Summary: "rule priority (lower runs first)", Default: json.RawMessage(`100`), Minimum: intPtr(0), Maximum: intPtr(10000)},
					{Name: "entity_filter", Kind: operation.KindJSON, Summary: "entity filter JSON", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "event_kind", Kind: operation.KindString, Summary: "event kind filter", Default: json.RawMessage(`"state_changed"`), MaxLength: 64},
					{Name: "predicate", Kind: operation.KindJSON, Summary: "predicate JSON", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "script_skill_ref", Kind: operation.KindString, Summary: "optional accepted skill id", MaxLength: 128},
					{Name: "script_rel_path", Kind: operation.KindString, Summary: "optional relative script path", MaxLength: 256},
					{Name: "script_sha256", Kind: operation.KindString, Summary: "optional pinned script sha256", MaxLength: 64},
					{Name: "action_kind", Kind: operation.KindEnum, Summary: "rule action kind", Required: true, Enum: []operation.EnumValue{
						{Value: string(ActionKindNoop)},
						{Value: string(ActionKindDirectNotify)},
						{Value: string(ActionKindDirectActuate)},
						{Value: string(ActionKindEscalateTurn)},
					}},
					{Name: "action_config", Kind: operation.KindJSON, Summary: "action config JSON", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "cooldown_seconds", Kind: operation.KindInteger, Summary: "cooldown seconds", Default: json.RawMessage(`60`), Minimum: intPtr(0), Maximum: intPtr(86400)},
					{Name: "debounce_seconds", Kind: operation.KindInteger, Summary: "debounce seconds", Default: json.RawMessage(`0`), Minimum: intPtr(0), Maximum: intPtr(3600)},
					{Name: "enabled", Kind: operation.KindBoolean, Summary: "whether rule is enabled", Default: json.RawMessage(`true`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "action_kind"},
						{Name: "enabled"},
					},
				},
			},
			{
				ID:           operationHomeRulesDelete,
				Summary:      "Delete a deterministic smart home rule",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskDestructive,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "rule id to delete", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "deleted"},
					},
				},
			},
		},
	}
}

func hazardEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: string(HazardInformational)},
		{Value: string(HazardReversibleEnv)},
		{Value: string(HazardSecurityCritical)},
		{Value: string(HazardPhysicalIrreversible)},
	}
}
