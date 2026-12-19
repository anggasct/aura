package proactive

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "proactive"

	operationStatus        = "proactive.status"
	operationConfigure     = "proactive.configure"
	operationBudget        = "proactive.budget"
	operationTriggerAdd    = "proactive.trigger-add"
	operationTriggerList   = "proactive.trigger-list"
	operationTriggerUpdate = "proactive.trigger-update"
	operationSuppress      = "proactive.suppress"
	operationRuns          = "proactive.runs"
	operationRun           = "proactive.run"

	defaultListLimit = "50"
	maxListLimit     = 500
)

func intPtr(v int64) *int64 {
	return &v
}

func conditionParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","description":"Structured trigger condition evaluated deterministically first with optional read-only model judgment.","properties":{"match":{"type":"string","enum":["all","any"]},"predicates":{"type":"array","items":{"type":"object","properties":{"field":{"type":"string","minLength":1,"maxLength":128},"op":{"type":"string","enum":["eq","neq","contains","regex","lt","lte","gt","gte","exists"]},"value":{"type":"string","maxLength":512}},"required":["field","op"],"additionalProperties":false}},"url":{"type":"string","maxLength":2048},"mcp_server":{"type":"string","maxLength":128},"mcp_tool":{"type":"string","maxLength":128},"mcp_args":{"type":"object"},"judge_prompt":{"type":"string","maxLength":2048},"message":{"type":"string","maxLength":1024}},"additionalProperties":false}`)
}

func stringArraySchema(desc string) json.RawMessage {
	return json.RawMessage(`{"type":"array","description":"` + desc + `","items":{"type":"string","minLength":1,"maxLength":128}}`)
}

func urgentRulesSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","description":"Owner urgent rules that elevate matching findings to urgent priority.","items":{"type":"object","properties":{"source":{"type":"string","maxLength":64},"category":{"type":"string","maxLength":64},"contains":{"type":"string","minLength":1,"maxLength":256}},"required":["contains"],"additionalProperties":false}}`)
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "periodic checks, briefs, and triggers run on a separate budget when enabled",
		},
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage proactive checks, briefs, triggers, and budget",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:       operationStatus,
				Summary:  "Show proactive status, schedule, sources, and budget",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "enabled"},
						{Name: "interval_seconds"},
						{Name: "timezone"},
						{Name: "morning_brief_time"},
						{Name: "evening_brief_time"},
						{Name: "active_triggers"},
						{Name: "suppressions"},
						{Name: "budget_day_used_micros"},
						{Name: "budget_daily_cap_micros"},
						{Name: "budget_month_used_micros"},
						{Name: "budget_monthly_cap_micros"},
					},
				},
			},
			{
				ID:       operationConfigure,
				Summary:  "Enable, disable, or configure proactive checks and briefs",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "enabled", Kind: operation.KindBoolean, Summary: "enable or disable proactive checks"},
					{Name: "interval_seconds", Kind: operation.KindInteger, Summary: "check interval in seconds (60..86400)", Minimum: intPtr(60), Maximum: intPtr(86400)},
					{Name: "timezone", Kind: operation.KindString, Summary: "IANA timezone for briefs and triggers", MaxLength: 64},
					{Name: "destination", Kind: operation.KindString, Summary: "broadcast destination alias", MaxLength: 64},
					{Name: "morning_brief", Kind: operation.KindString, Summary: "morning brief HH:MM or empty to disable", MaxLength: 16},
					{Name: "evening_brief", Kind: operation.KindString, Summary: "evening brief HH:MM or empty to disable", MaxLength: 16},
					{Name: "brief_topics", Kind: operation.KindJSON, Summary: "JSON list of brief focus topics", Schema: stringArraySchema("Brief topics")},
					{Name: "sources", Kind: operation.KindJSON, Summary: "JSON list of enabled source names", Schema: stringArraySchema("Enabled sources")},
					{Name: "urgent_rules", Kind: operation.KindJSON, Summary: "JSON list of urgent escalation rules", Schema: urgentRulesSchema()},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "enabled"},
						{Name: "interval_seconds"},
						{Name: "timezone"},
						{Name: "morning_brief_time"},
						{Name: "evening_brief_time"},
					},
				},
			},
			{
				ID:       operationBudget,
				Summary:  "Set daily and monthly proactive budget caps in USD micros",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "daily_micros", Kind: operation.KindInteger, Summary: "daily proactive cap in USD micros (1000000 = $1)", Required: true, Minimum: intPtr(0)},
					{Name: "monthly_micros", Kind: operation.KindInteger, Summary: "monthly proactive cap in USD micros", Required: true, Minimum: intPtr(0)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "daily_cap_micros"},
						{Name: "monthly_cap_micros"},
						{Name: "day_used_micros"},
						{Name: "month_used_micros"},
					},
				},
			},
			{
				ID:       operationTriggerAdd,
				Summary:  "Create a conditional, one-off, or recurring trigger",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Summary: "trigger name", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "kind", Kind: operation.KindEnum, Summary: "trigger kind", Default: json.RawMessage(`"conditional"`), Enum: []operation.EnumValue{{Value: TriggerKindConditional}, {Value: TriggerKindOneOff}, {Value: TriggerKindRecurring}}},
					{Name: "source", Kind: operation.KindEnum, Summary: "target source", Default: json.RawMessage(`"any"`), Enum: []operation.EnumValue{{Value: SourceAny}, {Value: SourceApprovals}, {Value: SourceWorkflows}, {Value: SourceSchedule}, {Value: SourceEmail}, {Value: SourceWeb}, {Value: SourceMCP}, {Value: SourceGoals}, {Value: SourcePersonal}, {Value: SourceNodes}, {Value: SourceSmartHome}}},
					{Name: "condition", Kind: operation.KindJSON, Summary: "trigger condition JSON", Schema: conditionParamSchema()},
					{Name: "priority", Kind: operation.KindEnum, Summary: "alert priority", Default: json.RawMessage(`"info"`), Enum: []operation.EnumValue{{Value: PriorityInfo}, {Value: PriorityWarning}, {Value: PriorityUrgent}}},
					{Name: "schedule_expr", Kind: operation.KindString, Summary: "recurring interval (e.g. 1h) or daily@HH:MM", MaxLength: 64},
					{Name: "fire_at", Kind: operation.KindString, Summary: "RFC3339 fire time for one_off trigger", MaxLength: 64},
					{Name: "expires_at", Kind: operation.KindString, Summary: "optional RFC3339 expiry time", MaxLength: 64},
					{Name: "cooldown_seconds", Kind: operation.KindInteger, Summary: "minimum seconds between fires", Minimum: intPtr(0)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "kind"},
						{Name: "state"},
					},
				},
			},
			{
				ID:       operationTriggerList,
				Summary:  "List proactive triggers",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "state", Kind: operation.KindEnum, Summary: "optional state filter", Enum: []operation.EnumValue{{Value: TriggerStateActive}, {Value: TriggerStatePaused}, {Value: TriggerStateFired}, {Value: TriggerStateExpired}}},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows", Minimum: intPtr(1), Maximum: intPtr(maxListLimit), Default: json.RawMessage(defaultListLimit)},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "kind"},
						{Name: "source"},
						{Name: "state"},
						{Name: "priority"},
						{Name: "fire_count"},
					},
				},
			},
			{
				ID:       operationTriggerUpdate,
				Summary:  "Pause, resume, edit, or delete a proactive trigger",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "trigger id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "action", Kind: operation.KindEnum, Summary: "state transition action", Default: json.RawMessage(`"edit"`), Enum: []operation.EnumValue{{Value: "edit"}, {Value: "pause"}, {Value: "resume"}, {Value: "delete"}}},
					{Name: "name", Kind: operation.KindString, Summary: "updated trigger name", MaxLength: 128},
					{Name: "priority", Kind: operation.KindEnum, Summary: "updated priority", Enum: []operation.EnumValue{{Value: PriorityInfo}, {Value: PriorityWarning}, {Value: PriorityUrgent}}},
					{Name: "condition", Kind: operation.KindJSON, Summary: "updated condition JSON", Schema: conditionParamSchema()},
					{Name: "schedule_expr", Kind: operation.KindString, Summary: "updated recurring schedule", MaxLength: 64},
					{Name: "expires_at", Kind: operation.KindString, Summary: "updated RFC3339 expiry or empty", MaxLength: 64},
					{Name: "cooldown_seconds", Kind: operation.KindInteger, Summary: "updated cooldown seconds", Minimum: intPtr(0)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "state"},
					},
				},
			},
			{
				ID:       operationSuppress,
				Summary:  "Add, list, or delete suppression rules for repeated findings",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "action", Kind: operation.KindEnum, Summary: "suppress action", Default: json.RawMessage(`"add"`), Enum: []operation.EnumValue{{Value: "add"}, {Value: "list"}, {Value: "delete"}}},
					{Name: "id", Kind: operation.KindString, Summary: "suppression rule id for delete", MaxLength: 128},
					{Name: "pattern", Kind: operation.KindString, Summary: "pattern or fingerprint to suppress", MaxLength: 256},
					{Name: "source", Kind: operation.KindString, Summary: "optional source scope", MaxLength: 64},
					{Name: "category", Kind: operation.KindString, Summary: "optional category scope", MaxLength: 64},
					{Name: "match_type", Kind: operation.KindEnum, Summary: "match mode", Default: json.RawMessage(`"contains"`), Enum: []operation.EnumValue{{Value: MatchTypeContains}, {Value: MatchTypeExact}, {Value: MatchTypeFingerprint}}},
					{Name: "reason", Kind: operation.KindString, Summary: "optional reason", MaxLength: 256},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "action"},
						{Name: "id"},
						{Name: "count"},
					},
				},
			},
			{
				ID:       operationRuns,
				Summary:  "List proactive check and brief audit history",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows", Minimum: intPtr(1), Maximum: intPtr(maxListLimit), Default: json.RawMessage(defaultListLimit)},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "kind"},
						{Name: "started_at"},
						{Name: "outcome"},
						{Name: "findings_count"},
						{Name: "notified_count"},
						{Name: "reason"},
					},
				},
			},
			{
				ID:             operationRun,
				Summary:        "Run a proactive check or brief immediately",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "kind", Kind: operation.KindEnum, Summary: "run kind", Default: json.RawMessage(`"periodic"`), Enum: []operation.EnumValue{{Value: CheckKindPeriodic}, {Value: CheckKindMorningBrief}, {Value: CheckKindEveningBrief}}},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "kind"},
						{Name: "outcome"},
						{Name: "findings_count"},
						{Name: "notified_count"},
						{Name: "reason"},
					},
				},
			},
		},
	}
}
