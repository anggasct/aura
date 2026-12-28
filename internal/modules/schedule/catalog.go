package schedule

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName           = "cron"
	ReminderGroupName   = "reminder"
	AutomationGroupName = "automation"

	operationAdd         = "cron.add"
	operationUpdate      = "cron.update"
	operationList        = "cron.list"
	operationPause       = "cron.pause"
	operationResum       = "cron.resume"
	operationDel         = "cron.delete"
	operationRuns        = "cron.runs"
	operationNow         = "cron.run-now"
	operationConf        = "cron.confirm"
	operationTest        = "cron.test"
	operationReminderAdd = "reminder.add"
	operationAutoDraft   = "automation.draft"

	maxJobIDBytes    = 128
	listedJobsLimit  = 1000
	maxRunsPerListed = 1000
	defaultRunsLimit = "50"
)

const whenParamSchemaJSON = `{
	"type": "object",
	"properties": {
		"kind": {"type": "string", "enum": ["once", "daily", "weekly", "monthly", "interval", "cron"]},
		"date": {"type": "string", "maxLength": 10},
		"time": {"type": "string", "maxLength": 5},
		"fire_at_utc": {"type": "string", "maxLength": 40},
		"in_minutes": {"type": "integer", "minimum": 1, "maximum": 525600},
		"day_of_month": {"type": "integer", "minimum": 1, "maximum": 31},
		"month": {"type": "integer", "minimum": 1, "maximum": 12},
		"hour_12_ambiguous": {"type": "integer", "minimum": 1, "maximum": 12},
		"day_only": {"type": "boolean"},
		"times": {"type": "array", "items": {"type": "string", "maxLength": 5}, "minItems": 1, "maxItems": 12},
		"days": {"type": "array", "items": {"type": "string", "maxLength": 16}, "minItems": 1, "maxItems": 7},
		"day": {"type": "string", "maxLength": 8},
		"every_minutes": {"type": "integer", "enum": [15, 30, 60, 120, 180, 240, 360, 480, 720, 1440]},
		"from": {"type": "string", "maxLength": 5},
		"to": {"type": "string", "maxLength": 5},
		"expr": {"type": "string", "maxLength": 256}
	},
	"required": ["kind"],
	"additionalProperties": false
}`

const testSpecSchemaJSON = `{
	"type": "object",
	"properties": {
		"id": {"type": "string", "maxLength": 128},
		"name": {"type": "string", "maxLength": 128},
		"prompt": {"type": "string", "minLength": 1, "maxLength": 65536},
		"when": {"type": "object"},
		"schedule": {"type": "string", "maxLength": 256},
		"timezone": {"type": "string", "maxLength": 64},
		"context": {"type": "string", "enum": ["full", "web_only"]},
		"access": {"type": "string", "enum": ["look", "ask"]},
		"tell": {"type": "string", "enum": ["always", "matters"]},
		"places": {"type": "array", "items": {"type": "string", "maxLength": 256}, "maxItems": 16},
		"max_cost_micros": {"type": "integer", "minimum": 1}
	},
	"required": ["prompt"],
	"additionalProperties": false
}`

func ownerOnlyChannels() []operation.Surface {
	return []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat}
}

func jobIDParam() operation.Param {
	return operation.Param{Name: "id", Kind: operation.KindString, Summary: "job id", Required: true, Position: 1, MinLength: 1, MaxLength: maxJobIDBytes}
}

func stateOutput() operation.Output {
	return operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "id"}, {Name: "state"}}}
}

func contextParam(summary string) operation.Param {
	return operation.Param{Name: "context", Kind: operation.KindEnum, Summary: summary, Enum: []operation.EnumValue{{Value: ContextFull}, {Value: ContextWebOnly}}}
}

func accessParam() operation.Param {
	return operation.Param{
		Name:    "access",
		Kind:    operation.KindEnum,
		Summary: "what each run may do: look (read-only) or ask (prompt owner before changes)",
		Enum:    []operation.EnumValue{{Value: AccessLook}, {Value: AccessAsk}},
	}
}

func tellParam() operation.Param {
	return operation.Param{
		Name:    "tell",
		Kind:    operation.KindEnum,
		Summary: "when to deliver results: always or matters (only when something is wrong or new)",
		Enum:    []operation.EnumValue{{Value: TellAlways}, {Value: TellMatters}},
	}
}

func addParams() []operation.Param {
	return []operation.Param{
		{Name: "name", Kind: operation.KindString, Summary: "job name", Required: true, MinLength: 1, MaxLength: maxNameRunes},
		{Name: "schedule", Kind: operation.KindString, Summary: "five-field cron expression (use when for plain times)", MinLength: 1, MaxLength: 256},
		{Name: "when", Kind: operation.KindJSON, Summary: "plain timing object (once, daily, weekly, monthly, interval, or cron)", Schema: json.RawMessage(whenParamSchemaJSON)},
		{Name: "timezone", Kind: operation.KindString, Summary: "IANA timezone (empty inherits owner timezone)", MaxLength: 64},
		{Name: "channel", Kind: operation.KindString, Summary: "origin channel source", MinLength: 1, MaxLength: maxOriginRunes, Surfaces: ownerOnlyChannels()},
		{Name: "destination", Kind: operation.KindString, Summary: "origin destination alias", MinLength: 1, MaxLength: maxOriginRunes, Surfaces: ownerOnlyChannels()},
		{Name: "places", Kind: operation.KindStrings, Summary: "delivery places (app and/or connected destination aliases)", MaxLength: maxOriginRunes},
		{Name: "prompt", Kind: operation.KindString, Summary: "turn prompt", MinLength: 1, MaxLength: maxPromptBytes},
		contextParam("what each run holds: full keeps memory, profile, knowledge, skills and tools; web_only holds only web_search and web_fetch"),
		accessParam(),
		tellParam(),
		{Name: "workflow", Kind: operation.KindString, Summary: "workflow or routine id to start instead of a prompt", MinLength: 1, MaxLength: maxJobIDBytes},
		{Name: "input", Kind: operation.KindJSON, Summary: `workflow input as JSON, for example {"objective":"..."}`, Schema: json.RawMessage(`{"type":"object","properties":{"objective":{"type":"string"}},"additionalProperties":false}`)},
		{Name: "overlap", Kind: operation.KindEnum, Summary: "overlap policy", Default: json.RawMessage(`"skip"`), Enum: []operation.EnumValue{{Value: OverlapSkip}, {Value: OverlapQueueOne}}},
		{Name: "grace", Kind: operation.KindDuration, Summary: "catch-up grace (default from config)"},
		{Name: "trigger", Kind: operation.KindJSON, Summary: "optional zero-LLM sandboxed pre-check trigger referencing an active, shell.execute-granted skill script", Schema: json.RawMessage(`{"type":"object","description":"Optional zero-LLM sandboxed pre-check trigger referencing an active, shell.execute-granted skill script.","properties":{"skill_id":{"type":"string","minLength":1,"maxLength":256},"script":{"type":"string","minLength":1,"maxLength":256},"mode":{"type":"string","enum":["llm_turn","direct_broadcast"]},"timeout":{"type":"string","maxLength":16},"alert_on_failure":{"type":"boolean"}},"required":["skill_id","script"],"additionalProperties":false}`)},
	}
}

func updateParams() []operation.Param {
	return []operation.Param{
		jobIDParam(),
		{Name: "version", Kind: operation.KindInteger, Summary: "expected job version for optimistic locking", Required: true, Minimum: ptr(1)},
		{Name: "name", Kind: operation.KindString, Summary: "updated job name", MinLength: 1, MaxLength: maxNameRunes},
		{Name: "when", Kind: operation.KindJSON, Summary: "updated plain timing object", Schema: json.RawMessage(whenParamSchemaJSON)},
		{Name: "schedule", Kind: operation.KindString, Summary: "updated five-field cron expression", MinLength: 1, MaxLength: 256},
		{Name: "timezone", Kind: operation.KindString, Summary: "updated IANA timezone (empty inherits owner timezone)", MaxLength: 64},
		{Name: "prompt", Kind: operation.KindString, Summary: "updated prompt or reminder text", MinLength: 1, MaxLength: maxPromptBytes},
		accessParam(),
		tellParam(),
		{Name: "places", Kind: operation.KindStrings, Summary: "updated delivery places", MaxLength: maxOriginRunes},
		{Name: "max_cost_micros", Kind: operation.KindInteger, Summary: "optional per-run spending cap in USD micros", Minimum: ptr(1)},
		{Name: "overlap", Kind: operation.KindEnum, Summary: "overlap policy", Enum: []operation.EnumValue{{Value: OverlapSkip}, {Value: OverlapQueueOne}}},
		{Name: "grace", Kind: operation.KindDuration, Summary: "catch-up grace"},
	}
}

func cronListResultTainted(raw json.RawMessage) bool {
	var payload struct {
		Rows []struct {
			Tainted bool `json:"tainted"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return true
	}
	for i := range payload.Rows {
		if payload.Rows[i].Tainted {
			return true
		}
	}
	return false
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Manage scheduled jobs and automations"},
		Descriptors: []operation.Descriptor{
			{
				ID: operationAdd, Summary: "Create a scheduled job and start its run", Exposure: operation.ExposureAgent,
				Risk: operation.RiskTrustGrant, Commit: operation.CommitTransactional, Sink: true, Preview: true, Confirmation: operation.ConfirmRunDirectly,
				TaintedGrant: operation.TaintedGrantLabels,
				Description:  "Stores a prompt or workflow start that later runs unattended with the owner's authority. Decision rule (stop at first yes): (1) told once at a time -> reminder.add, or cron.add with when.kind=once when Aura must do work; (2) repeats without end -> cron.add; (3) can be finished now, including code or project work -> do it now or plan_submit; (4) waits for an outside event until finished -> goal. Never classify code or project work as a goal.",
				Params:       addParams(), Needs: []string{"durable"},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "id"}}},
			},
			{
				ID: operationUpdate, Summary: "Update an existing job or reminder with version check", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmPreviewUntilApply,
				Description: "Atomically updates fields of an existing job or reminder using optimistic version locking. Mode (remind vs run) cannot be changed, taint and needs_check are never cleared, and context is never widened.",
				Params:      updateParams(), Needs: []string{"durable"},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "id"}, {Name: "state"}, {Name: "version"}}},
			},
			{
				ID: operationConf, Summary: "Clear the taint mark of a job and optionally change its context", Exposure: operation.ExposureOwner,
				Risk: operation.RiskTrustGrant, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmPreviewWithCode,
				Description: "Shows the exact job and a confirmation code. Applying with the code clears the taint mark, activates a needs_check entry, and applies any context change. Only the owner runs it.",
				Params: []operation.Param{
					jobIDParam(),
					contextParam("the context from the next run on"),
				},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "id"}, {Name: "state"}, {Name: "context"}, {Name: "tainted"}}},
			},
			{
				ID: operationDel, Summary: "Soft-delete a job or reminder and retain its history", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional,
				Params: []operation.Param{
					jobIDParam(),
					{Name: "undo", Kind: operation.KindBoolean, Summary: "when true, fail with reminder_already_fired if a one-time reminder already rang"},
				},
				Output: stateOutput(),
			},
			{
				ID: operationList, Summary: "List jobs and reminders with their next fire instant", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: cronListResultTainted,
				Output: operation.Output{Kind: operation.OutputTable, Fields: []operation.OutputField{
					{Name: "id"}, {Name: "name"}, {Name: "mode"}, {Name: "schedule"}, {Name: "when"}, {Name: "prompt"}, {Name: "timezone"}, {Name: "state"}, {Name: "context"}, {Name: "tainted"}, {Name: "taint_source"}, {Name: "next_fire"},
				}},
			},
			{
				ID: operationPause, Summary: "Pause a job after its in-flight turn settles", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional,
				Params: []operation.Param{jobIDParam()}, Output: stateOutput(),
			},
			{
				ID: operationResum, Summary: "Resume a paused job and restart its run", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional, Needs: []string{"durable"},
				Params: []operation.Param{jobIDParam()}, Output: stateOutput(),
			},
			{
				ID: operationNow, Summary: "Record a manual fire and start the job run", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional, Needs: []string{"durable"},
				Params: []operation.Param{jobIDParam()},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "id"}, {Name: "occurrence"}}},
			},
			{
				ID: operationRuns, Summary: "List occurrence history for a job", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone,
				Params: []operation.Param{
					jobIDParam(),
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows to show", Minimum: ptr(1), Maximum: ptr(maxRunsPerListed), Default: json.RawMessage(defaultRunsLimit)},
				},
				Output: operation.Output{Kind: operation.OutputTable, Fields: []operation.OutputField{
					{Name: "id"}, {Name: "scheduled_for"}, {Name: "state"}, {Name: "turn"}, {Name: "error"},
				}},
			},
			{
				ID: operationTest, Summary: "Dry-run an automation without sending messages or changing data", Exposure: operation.ExposureOwner,
				Risk: operation.RiskRead, Commit: operation.CommitNone, LongRunning: true, UntrustedOutput: true,
				Description: "Runs a saved or draft automation in read-only test mode, recording actions that ask mode would request without executing them or sending messages.",
				Params: []operation.Param{
					{Name: "spec", Kind: operation.KindJSON, Summary: "automation spec to dry-run", Required: true, Schema: json.RawMessage(testSpecSchemaJSON)},
				},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{
					{Name: "id"}, {Name: "state"}, {Name: "told"}, {Name: "text"}, {Name: "reason"}, {Name: "would_ask"}, {Name: "duration_ms"}, {Name: "cost_micros"},
				}},
			},
		},
	}
}

func ReminderCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: ReminderGroupName, Summary: "Create owner reminders without AI execution at ring time"},
		Descriptors: []operation.Descriptor{
			{
				ID: operationReminderAdd, Summary: "Create a reminder that sends your text at a chosen time", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional,
				Description: "Creates a reminder (zero AI calls when it rings) delivered only to the owner. Decision rule (stop at first yes): (1) told once at a time -> reminder.add, or cron.add if Aura must do work; (2) repeats without end ('every') -> reminder.add with repeating when or cron.add; (3) can be finished now, including code or project work -> do it now or plan_submit; (4) waits for an outside event until finished -> goal. Never classify code or project work as a goal. Pass relative lengths via when.in_minutes (1..525600) or partial dates via day_of_month/month/hour_12_ambiguous/day_only.",
				Params: []operation.Param{
					{Name: "text", Kind: operation.KindString, Summary: "reminder message text (1 to 300 characters)", Required: true, MinLength: 1, MaxLength: MaxReminderPromptRunes},
					{Name: "when", Kind: operation.KindJSON, Summary: "plain timing object (once with date/time, in_minutes, or partial date; or repeating)", Required: true, Schema: json.RawMessage(whenParamSchemaJSON)},
					{Name: "title", Kind: operation.KindString, Summary: "optional short title", MaxLength: maxNameRunes},
					{Name: "timezone", Kind: operation.KindString, Summary: "optional IANA timezone (empty inherits owner timezone)", MaxLength: 64},
					{Name: "ring", Kind: operation.KindBoolean, Summary: "true when the owner named the time (rings during quiet hours); false when Aura filled it in"},
					{Name: "private", Kind: operation.KindBoolean, Summary: "hide text on lock-screen push notifications"},
				},
				Needs: []string{"durable"},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{
					{Name: "id"}, {Name: "occurrence_id"}, {Name: "kind"}, {Name: "line"}, {Name: "state"}, {Name: "undo_action"}, {Name: "edit_target"},
				}},
			},
		},
	}
}

func AutomationCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: AutomationGroupName, Summary: "Draft and configure automations from plain language"},
		Descriptors: []operation.Descriptor{
			{
				ID: operationAutoDraft, Summary: "Turn a plain sentence into a structured automation draft", Exposure: operation.ExposureOwner,
				Risk: operation.RiskRead, Commit: operation.CommitNone, UntrustedOutput: true,
				Description: "Uses a single tool-less model call (with deterministic fallback) to draft an automation or goal classification from one sentence following the 4-step decision rule.",
				Params: []operation.Param{
					{Name: "text", Kind: operation.KindString, Summary: "plain-language request to draft", Required: true, Position: 1, MinLength: 1, MaxLength: 2000},
				},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{
					{Name: "kind"}, {Name: "title"}, {Name: "prompt"}, {Name: "mode"}, {Name: "starts"}, {Name: "steps"}, {Name: "tell"}, {Name: "access"}, {Name: "fallback"}, {Name: "reason"},
				}},
			},
			{
				ID: operationAutoStartsSet, Summary: "Set one or more starts on an automation", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmPreviewUntilApply,
				Description: "Sets up to 5 starts on an automation (time starts or when-you-ask). Adding a second start or switching to when-you-ask promotes a single-prompt job into a one-step routine while preserving its access, places, taint, and history.",
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "automation or job id", Required: true, Position: 1, MinLength: 1, MaxLength: maxJobIDBytes},
					{Name: "version", Kind: operation.KindInteger, Summary: "expected version for optimistic locking", Required: true, Minimum: ptr(1)},
					{Name: "starts", Kind: operation.KindJSON, Summary: "array of up to 5 start specs (kind: time or ask)", Required: true, Schema: json.RawMessage(startsParamSchemaJSON)},
				},
				Needs: []string{"durable", "workflows"},
				Output: operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{
					{Name: "id"}, {Name: "definition_id"}, {Name: "promoted"}, {Name: "version"}, {Name: "starts_count"},
				}},
			},
		},
	}
}

func ptr(value int64) *int64 {
	return &value
}
