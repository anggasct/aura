package ambient

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	GroupName = "ambient"

	operationAmbientNodesList       = "ambient.nodes-list"
	operationAmbientNodesApprove    = "ambient.nodes-approve"
	operationAmbientNodesRevoke     = "ambient.nodes-revoke"
	operationAmbientRulesUpsert     = "ambient.rules-upsert"
	operationAmbientRulesList       = "ambient.rules-list"
	operationAmbientActuate         = "ambient.actuate"
	operationAmbientActuateCritical = "ambient.actuate-critical"
)

func intPtr(v int64) *int64 { return &v }

func nodeClassEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: string(NodeClassMobile)},
		{Value: string(NodeClassDesktop)},
		{Value: string(NodeClassWearable)},
		{Value: string(NodeClassSpatialAR)},
		{Value: string(NodeClassSmartHome)},
		{Value: string(NodeClassEmbodiedRobot)},
	}
}

func nodeStatusEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: string(NodeStatusPending)},
		{Value: string(NodeStatusActive)},
		{Value: string(NodeStatusRevoked)},
	}
}

func actionKindEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: string(ActionKindNoop)},
		{Value: string(ActionKindDirectNotify)},
		{Value: string(ActionKindDirectActuate)},
		{Value: string(ActionKindEscalateTurn)},
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage universal ambient device and spatial nodes, zero-LLM rules, and safe actuation",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:       operationAmbientNodesList,
				Summary:  "List registered ambient device and spatial nodes",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "node_class", Kind: operation.KindEnum, Summary: "filter by node class", Enum: nodeClassEnumValues()},
					{Name: "status", Kind: operation.KindEnum, Summary: "filter by node status", Enum: nodeStatusEnumValues()},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "node_class"},
						{Name: "pubkey_alg"},
						{Name: "status"},
						{Name: "capabilities_sha256"},
						{Name: "last_seen_at"},
					},
				},
			},
			{
				ID:            operationAmbientNodesApprove,
				Summary:       "Approve a pending ambient node and pin its capabilities digest",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "node_id", Kind: operation.KindString, Summary: "ambient node id to approve", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "capabilities_sha256", Kind: operation.KindString, Summary: "expected pinned capabilities sha256 digest", Required: true, Position: 2, MinLength: 64, MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "status"},
						{Name: "capabilities_sha256"},
					},
				},
			},
			{
				ID:       operationAmbientNodesRevoke,
				Summary:  "Revoke an ambient node immediately across event intake and actuation",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "node_id", Kind: operation.KindString, Summary: "ambient node id to revoke", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
					},
				},
			},
			{
				ID:           operationAmbientRulesUpsert,
				Summary:      "Create or update a deterministic zero-LLM ambient context bus rule",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskChange,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "optional existing rule id", MaxLength: 128},
					{Name: "name", Kind: operation.KindString, Summary: "rule name", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "event_kind", Kind: operation.KindString, Summary: "event kind to match", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
					{Name: "action_kind", Kind: operation.KindEnum, Summary: "deterministic rule action", Required: true, Enum: actionKindEnumValues()},
					{Name: "node_filter", Kind: operation.KindJSON, Summary: "optional node filter JSON", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "predicate", Kind: operation.KindJSON, Summary: "optional predicate JSON", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "action_config", Kind: operation.KindJSON, Summary: "optional action config JSON", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "script_skill_ref", Kind: operation.KindString, Summary: "optional accepted trigger skill id", MaxLength: 128},
					{Name: "cooldown_seconds", Kind: operation.KindInteger, Summary: "minimum seconds between firings", Default: json.RawMessage(`60`), Minimum: intPtr(0), Maximum: intPtr(maxRuleCooldownSeconds)},
					{Name: "enabled", Kind: operation.KindBoolean, Summary: "whether the rule is enabled", Default: json.RawMessage(`true`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "event_kind"},
						{Name: "action_kind"},
						{Name: "enabled"},
					},
				},
			},
			{
				ID:       operationAmbientRulesList,
				Summary:  "List deterministic ambient context bus rules",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "event_kind", Kind: operation.KindString, Summary: "optional event kind filter", MaxLength: 128},
					{Name: "enabled_only", Kind: operation.KindBoolean, Summary: "return only enabled rules", Default: json.RawMessage(`false`)},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "event_kind"},
						{Name: "action_kind"},
						{Name: "cooldown_seconds"},
						{Name: "enabled"},
					},
				},
			},
			{
				ID:              operationAmbientActuate,
				Summary:         "Actuate an informational or reversible ambient node actuator via signed lease",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				Preview:         true,
				Confirmation:    operation.ConfirmRunDirectly,
				Sink:            true,
				ReachesNetwork:  true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "node_id", Kind: operation.KindString, Summary: "target ambient node id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "actuator_id", Kind: operation.KindString, Summary: "target actuator id", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
					{Name: "action", Kind: operation.KindString, Summary: "actuator action name", Required: true, Position: 3, MinLength: 1, MaxLength: 128},
					{Name: "params", Kind: operation.KindJSON, Summary: "optional action parameters JSON object", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "intent_id"},
						{Name: "lease_id"},
						{Name: "node_id"},
						{Name: "actuator_id"},
						{Name: "hazard_class"},
						{Name: "status"},
					},
				},
			},
			{
				ID:              operationAmbientActuateCritical,
				Summary:         "Actuate a security-critical or irreversible node actuator with fresh owner approval",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskDestructive,
				ActionCategory:  tools.ActionCategoryPhysicalSecurity,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				Sink:            true,
				ReachesNetwork:  true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "node_id", Kind: operation.KindString, Summary: "target ambient node id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "actuator_id", Kind: operation.KindString, Summary: "target critical actuator id", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
					{Name: "action", Kind: operation.KindString, Summary: "actuator action name", Required: true, Position: 3, MinLength: 1, MaxLength: 128},
					{Name: "params", Kind: operation.KindJSON, Summary: "optional action parameters JSON object", Schema: json.RawMessage(`{"type":"object"}`)},
					{Name: "preconditions", Kind: operation.KindJSON, Summary: "verified independent safety pre-conditions array", Required: true, Schema: json.RawMessage(`{"type":"array"}`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "intent_id"},
						{Name: "lease_id"},
						{Name: "node_id"},
						{Name: "actuator_id"},
						{Name: "hazard_class"},
						{Name: "status"},
					},
				},
			},
		},
	}
}
