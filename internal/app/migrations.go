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
		retiredCommandCenterSchema(),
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

// The schemas below belong to modules that no longer exist. Released steps never
// change, so a database of any age still migrates; the last step drops the tables.

const (
	retiredCommandCenterVersion         = 52
	retiredCommandCenterWorktreeVersion = 80
	retiredCommandCenterDropVersion     = 195
)

const retiredCommandCenterSQL = `
CREATE TABLE command_run (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    parent_turn_id TEXT NOT NULL,
    parent_agent_id TEXT NOT NULL,
    parent_origin TEXT NOT NULL DEFAULT '',
    parent_reply_context_json TEXT NOT NULL DEFAULT '',
    parent_wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (parent_wakeup_depth >= 0),
    title TEXT NOT NULL,
    focus TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN (
        'running','awaiting_clarification','awaiting_approval','verifying',
        'succeeded','failed','cancelled','interrupted'
    )),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    taint_source TEXT NOT NULL DEFAULT '',
    verification_state TEXT NOT NULL DEFAULT 'pending' CHECK (verification_state IN (
        'pending','approved','changes_requested','exhausted'
    )),
    verification_round INTEGER NOT NULL DEFAULT 0 CHECK (verification_round >= 0),
    verification_json TEXT NOT NULL DEFAULT '',
    pending_action_json TEXT NOT NULL DEFAULT '',
    max_workers INTEGER NOT NULL CHECK (max_workers >= 1),
    max_messages INTEGER NOT NULL CHECK (max_messages >= 1),
    max_tokens INTEGER NOT NULL CHECK (max_tokens >= 0),
    max_cost_micros INTEGER NOT NULL CHECK (max_cost_micros >= 0),
    tokens_used INTEGER NOT NULL DEFAULT 0 CHECK (tokens_used >= 0),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    deadline_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT
);

CREATE INDEX command_run_session_state_idx ON command_run(session_id, state, created_at, id);
CREATE INDEX command_run_state_updated_idx ON command_run(state, updated_at, id);

CREATE TABLE command_run_worker (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    worker_name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('specialist','verifier')),
    child_id TEXT NOT NULL UNIQUE,
    child_session_id TEXT NOT NULL UNIQUE REFERENCES session(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL,
    state TEXT NOT NULL,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    tokens_used INTEGER NOT NULL DEFAULT 0 CHECK (tokens_used >= 0),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    verdict_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT,
    PRIMARY KEY (run_id, worker_name)
);

CREATE INDEX command_run_worker_session_idx ON command_run_worker(child_session_id);

CREATE TABLE command_run_step (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 1),
    title TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending','in_progress','done','skipped','failed')),
    owner_worker TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (run_id, position)
);

CREATE TABLE command_run_message (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK (seq >= 1),
    sender_role TEXT NOT NULL CHECK (sender_role IN ('coordinator','worker','verifier','operator')),
    sender_name TEXT NOT NULL,
    mentions_json TEXT NOT NULL DEFAULT '[]',
    body TEXT NOT NULL,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    taint_source TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (run_id, seq)
);

CREATE TABLE command_run_outbox (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK (seq >= 1),
    target_kind TEXT NOT NULL CHECK (target_kind IN ('coordinator','worker')),
    target_name TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_at TEXT,
    delivered_at TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (run_id, seq, target_kind, target_name),
    FOREIGN KEY (run_id, seq) REFERENCES command_run_message(run_id, seq) ON DELETE CASCADE
);

CREATE INDEX command_run_outbox_pending_idx ON command_run_outbox(delivered_at, attempts, created_at);
`

const retiredCommandCenterWorktreeSQL = `
ALTER TABLE command_run_worker ADD COLUMN workspace_root TEXT NOT NULL DEFAULT '';
ALTER TABLE command_run_worker ADD COLUMN worktree_branch TEXT NOT NULL DEFAULT '';
`

const retiredCommandCenterDropSQL = `
DROP TABLE command_run_outbox;
DROP TABLE command_run_message;
DROP TABLE command_run_step;
DROP TABLE command_run_worker;
DROP TABLE command_run;
`

func retiredCommandCenterSchema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "commandcenter",
		Steps: []sqlite.Step{
			{Version: retiredCommandCenterVersion, SQL: retiredCommandCenterSQL},
			{Version: retiredCommandCenterWorktreeVersion, SQL: retiredCommandCenterWorktreeSQL},
			{Version: retiredCommandCenterDropVersion, SQL: retiredCommandCenterDropSQL},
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
