package consolidation

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	OperationConsolidate      = "memory.consolidate"
	OperationGraphSearch      = "memory.graph-search"
	OperationGraphRebuild     = "memory.graph-rebuild"
	OperationPlaybooksList    = "memory.playbooks-list"
	OperationPlaybooksApprove = "memory.playbooks-approve"
	OperationPlaybooksRetire  = "memory.playbooks-retire"

	maxAgentIDBytes    = 64
	maxPredicateBytes  = 128
	maxPlaybookIDBytes = 128
	maxListLimit       = 100
	defaultListLimit   = "20"
)

func GraphRowsTaint(raw json.RawMessage) bool {
	var parsed struct {
		Entities []struct {
			Tainted *bool `json:"tainted"`
		} `json:"entities"`
		Relations []struct {
			Tainted *bool `json:"tainted"`
		} `json:"relations"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return true
	}
	if parsed.Entities == nil || parsed.Relations == nil {
		return true
	}
	for i := range parsed.Entities {
		if parsed.Entities[i].Tainted == nil || *parsed.Entities[i].Tainted {
			return true
		}
	}
	for i := range parsed.Relations {
		if parsed.Relations[i].Tainted == nil || *parsed.Relations[i].Tainted {
			return true
		}
	}
	return false
}

func PlaybookRowsTaint(raw json.RawMessage) bool {
	var parsed struct {
		Rows []struct {
			Tainted *bool `json:"tainted"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Rows == nil {
		return true
	}
	for i := range parsed.Rows {
		if parsed.Rows[i].Tainted == nil || *parsed.Rows[i].Tainted {
			return true
		}
	}
	return false
}

func entityKindEnum() []operation.EnumValue {
	kinds := []string{"person", "place", "project", "thing", "organization", "concept", "commitment", "preference"}
	out := make([]operation.EnumValue, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, operation.EnumValue{Value: k})
	}
	return out
}

func playbookStatusEnum() []operation.EnumValue {
	statuses := []string{PlaybookStatusQuarantined, PlaybookStatusVerified, PlaybookStatusActive, PlaybookStatusRetired}
	out := make([]operation.EnumValue, 0, len(statuses))
	for _, st := range statuses {
		out = append(out, operation.EnumValue{Value: st})
	}
	return out
}

func Descriptors() []operation.Descriptor {
	needs := []string{"memory"}
	one := int64(1)
	maxLimit := int64(maxListLimit)
	return []operation.Descriptor{
		{
			ID:             OperationConsolidate,
			Summary:        "Run one bounded sleep-time memory consolidation pass",
			Exposure:       operation.ExposureOwner,
			Risk:           operation.RiskChange,
			Commit:         operation.CommitExternalIdempotent,
			ReachesNetwork: true,
			Preview:        false,
			Needs:          needs,
			Description:    "Runs one bounded sleep-time consolidation pass over unprocessed memory episodes, extracting temporal entity relations and candidate procedural playbooks within the isolated consolidation budget pool. Setting ignore-idle bypasses the idle window only and never bypasses budget caps.",
			Params: []operation.Param{
				{Name: "ignore_idle", Kind: operation.KindBoolean, Summary: "bypass the idle window gate for this manual pass", Default: json.RawMessage("false")},
				{Name: "agent", Kind: operation.KindString, Summary: "restrict consolidation to a single persona id", MinLength: 1, MaxLength: maxAgentIDBytes},
			},
			Output: operation.Output{Kind: operation.OutputText},
		},
		{
			ID:          OperationGraphSearch,
			Summary:     "Query consolidated entities and temporal memory relations",
			Exposure:    operation.ExposureAgent,
			Risk:        operation.RiskRead,
			Commit:      operation.CommitNone,
			Preview:     false,
			ResultTaint: GraphRowsTaint,
			Needs:       needs,
			Description: "Searches consolidated entity nodes and temporal subject-predicate-object relations across active or historical edges. Clean sessions filter out tainted entries automatically.",
			Texts: []operation.SurfaceText{
				{Surface: operation.SurfaceAgent, Text: "Searches consolidated entity nodes and temporal relations within your persona's readable memory scope. Clean sessions exclude tainted entries."},
			},
			Params: []operation.Param{
				{Name: "query", Kind: operation.KindString, Summary: "entity search terms", MinLength: 1, MaxLength: runtimeingress.MaxQueryRunes},
				{Name: "kind", Kind: operation.KindEnum, Summary: "filter entities by kind", Enum: entityKindEnum()},
				{Name: "predicate", Kind: operation.KindString, Summary: "filter relations by exact predicate", MinLength: 1, MaxLength: maxPredicateBytes},
				{Name: "historical", Kind: operation.KindBoolean, Summary: "include superseded historical relations", Default: json.RawMessage("false")},
				{Name: "limit", Kind: operation.KindInteger, Summary: "maximum entities and relations to return", Minimum: &one, Maximum: &maxLimit, Default: json.RawMessage(defaultListLimit)},
			},
			Output: operation.Output{
				Kind: operation.OutputRecord,
				Fields: []operation.OutputField{
					{Name: "entities"},
					{Name: "relations"},
				},
			},
		},
		{
			ID:             OperationGraphRebuild,
			Summary:        "Truncate derived memory relations and rebuild from canonical memory",
			Exposure:       operation.ExposureOwner,
			Risk:           operation.RiskDestructive,
			Commit:         operation.CommitExternalIdempotent,
			ReachesNetwork: true,
			Preview:        true,
			Confirmation:   operation.ConfirmPreviewUntilApply,
			Needs:          needs,
			Description:    "Increments the consolidation generation epoch, cancels any in-flight consolidation pass, truncates derived memory relations and source links, resets watermarks, and replays relation extraction from canonical memory documents and profile entities. Approved procedural playbooks and canonical memory are preserved.",
			Params: []operation.Param{
				{Name: "agent", Kind: operation.KindString, Summary: "restrict rebuild to a single persona id", MinLength: 1, MaxLength: maxAgentIDBytes},
			},
			Output: operation.Output{Kind: operation.OutputText},
		},
		{
			ID:          OperationPlaybooksList,
			Summary:     "List consolidated procedural playbooks by status and scope",
			Exposure:    operation.ExposureAgent,
			Risk:        operation.RiskRead,
			Commit:      operation.CommitNone,
			Preview:     false,
			ResultTaint: PlaybookRowsTaint,
			Needs:       needs,
			Description: "Lists procedural playbooks extracted from recurring owner trajectories, filtered by status and persona scope.",
			Texts: []operation.SurfaceText{
				{Surface: operation.SurfaceAgent, Text: "Lists procedural playbooks within your persona's readable memory scope. Clean sessions exclude tainted playbooks."},
			},
			Params: []operation.Param{
				{Name: "status", Kind: operation.KindEnum, Summary: "filter playbooks by lifecycle status", Enum: playbookStatusEnum()},
				{Name: "limit", Kind: operation.KindInteger, Summary: "maximum playbooks to return", Minimum: &one, Maximum: &maxLimit, Default: json.RawMessage(defaultListLimit)},
			},
			Output: operation.Output{
				Kind: operation.OutputTable,
				Fields: []operation.OutputField{
					{Name: "id"},
					{Name: "agent"},
					{Name: "slug"},
					{Name: "title"},
					{Name: "status"},
					{Name: "tainted"},
					{Name: "steps"},
				},
			},
		},
		{
			ID:           OperationPlaybooksApprove,
			Summary:      "Promote an untainted secret-screened playbook to active",
			Exposure:     operation.ExposureOwner,
			Risk:         operation.RiskTrustGrant,
			Commit:       operation.CommitTransactional,
			Preview:      true,
			Confirmation: operation.ConfirmPreviewWithCode,
			Needs:        needs,
			Description:  "Promotes a quarantined or verified procedural playbook to active after verifying zero taint, secret screening, optional replay trajectory benchmark gate, and explicit owner preview-with-code confirmation.",
			Params: []operation.Param{
				{Name: "id", Kind: operation.KindString, Summary: "playbook id or slug to approve", Required: true, Position: 1, MinLength: 1, MaxLength: maxPlaybookIDBytes},
			},
			Output: operation.Output{Kind: operation.OutputText},
		},
		{
			ID:          OperationPlaybooksRetire,
			Summary:     "Retire a procedural playbook without deleting audit history",
			Exposure:    operation.ExposureOwner,
			Risk:        operation.RiskChange,
			Commit:      operation.CommitTransactional,
			Preview:     false,
			Needs:       needs,
			Description: "Marks a procedural playbook as retired so it is no longer injected into future turns while preserving its audit history.",
			Params: []operation.Param{
				{Name: "id", Kind: operation.KindString, Summary: "playbook id or slug to retire", Required: true, Position: 1, MinLength: 1, MaxLength: maxPlaybookIDBytes},
			},
			Output: operation.Output{Kind: operation.OutputText},
		},
	}
}
