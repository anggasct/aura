package app

import (
	"fmt"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/apps"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/modules/bots"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/inbox"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	memoryconsolidation "github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/voice"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/halt"
	platformimagegen "github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/webhook"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func Schemas() []sqlite.SchemaOwner {
	return []sqlite.SchemaOwner{
		turnstore.Schema(),
		durablesqlite.Schema(),
		effect.Schema(),
		usage.Schema(),
		principal.Schema(),
		model.Schema(),
		storage.Schema(),
		webhook.Schema(),
		knowledge.Schema(),
		memory.Schema(),
		memoryconsolidation.Schema(),
		profile.Schema(),
		schedule.Schema(),
		broadcast.Schema(),
		workflow.Schema(),
		handoff.Schema(),
		skills.Schema(),
		plugin.Schema(),
		child.Schema(),
		personaeval.Schema(),
		discord.Schema(),
		telegram.Schema(),
		email.Schema(),
		operation.Schema(),
		workspace.Schema(),
		mcp.Schema(),
		limitation.Schema(),
		shellexec.Schema(),
		capabilityeval.Schema(),
		commandcenter.Schema(),
		security.Schema(),
		halt.Schema(),
		proactive.Schema(),
		goals.Schema(),
		staff.Schema(),
		voice.Schema(),
		appdevice.Schema(),
		selfimprove.Schema(),
		canvas.Schema(),
		talk.Schema(),
		federation.Schema(),
		benchmark.Schema(),
		reviewer.Schema(),
		delegation.Schema(),
		nodes.Schema(),
		smarthome.Schema(),
		archive.Schema(),
		configcontrol.Schema(),
		ambient.Schema(),
		mesh.Schema(),
		constitution.Schema(),
		telephony.Schema(),
		avatar.Schema(),
		meetings.Schema(),
		platformimagegen.Schema(),
		purchases.Schema(),
		desktop.Schema(),
		diagnostics.Schema(),
		apps.Schema(),
		inbox.Schema(),
		bots.Schema(),
		proactiveReminderBackfillSchema(),
	}
}

const proactiveReminderBackfillStepVersion = 173

const proactiveReminderBackfillStepSQL = `
INSERT OR IGNORE INTO scheduled_job (
    id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
    overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
    workflow_id, workflow_input_json, context, tainted, taint_source,
    trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
    trigger_timeout_seconds, trigger_alert_on_failure,
    when_json, access, tell, places_json, max_cost_micros, mode, ring, private
)
SELECT
    'rem_' || substr(replace(id, '-', ''), 1, 10) || '_' || printf('%x', rowid),
    substr(trim(name), 1, 128),
    '0 0 1 1 *',
    '',
    substr(trim(name), 1, 300),
    'app',
    'owner',
    'skip',
    86400,
    'active',
    1,
    created_at,
    updated_at,
    NULL,
    NULL,
    'full',
    0,
    NULL,
    '',
    '',
    '',
    '',
    0,
    1,
    json_object('kind', 'once', 'fire_at_utc', fire_at),
    'look',
    'always',
    '["app"]',
    NULL,
    'remind',
    1,
    0
FROM proactive_trigger
WHERE kind = 'one_off'
  AND trim(fire_at) <> ''
  AND state = 'active'
  AND consumer_ref = ''
  AND delivery_mode = 'notify'
  AND COALESCE(json_array_length(CASE WHEN json_valid(condition_json) THEN condition_json ELSE '{}' END, '$.predicates'), 0) = 0
  AND trim(COALESCE(json_extract(CASE WHEN json_valid(condition_json) THEN condition_json ELSE '{}' END, '$.judge_prompt'), '')) = '';

UPDATE proactive_trigger
SET state = 'fired'
WHERE kind = 'one_off'
  AND trim(fire_at) <> ''
  AND state = 'active'
  AND consumer_ref = ''
  AND delivery_mode = 'notify'
  AND COALESCE(json_array_length(CASE WHEN json_valid(condition_json) THEN condition_json ELSE '{}' END, '$.predicates'), 0) = 0
  AND trim(COALESCE(json_extract(CASE WHEN json_valid(condition_json) THEN condition_json ELSE '{}' END, '$.judge_prompt'), '')) = '';
`

func proactiveReminderBackfillSchema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "proactive_reminders",
		Steps: []sqlite.Step{
			{Version: proactiveReminderBackfillStepVersion, SQL: proactiveReminderBackfillStepSQL},
		},
	}
}

func Migrations() []sqlite.Migration {
	migrations, err := sqlite.History(Schemas()...)
	if err != nil {
		panic(fmt.Sprintf("invalid schema owners: %v", err))
	}
	return migrations
}
