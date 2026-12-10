package selfimprove

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaStepVersion = 76

const schemaStep76SQL = `
CREATE TABLE self_improve_state (
    id                        INTEGER PRIMARY KEY CHECK (id = 1),
    enabled                   INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    paused                    INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    pause_reason              TEXT NOT NULL DEFAULT '' CHECK (length(pause_reason) <= 256),
    zone_levels_json          TEXT NOT NULL CHECK (json_valid(zone_levels_json) AND length(zone_levels_json) <= 4096),
    cycle_interval_seconds    INTEGER NOT NULL DEFAULT 21600 CHECK (cycle_interval_seconds BETWEEN 300 AND 604800),
    curation_interval_seconds INTEGER NOT NULL DEFAULT 86400 CHECK (curation_interval_seconds BETWEEN 3600 AND 2592000),
    last_cycle_at             TEXT,
    last_curation_at          TEXT,
    budget_paused_window      TEXT NOT NULL DEFAULT '' CHECK (length(budget_paused_window) <= 32),
    updated_at                TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE TABLE self_improve_proposal (
    id                             TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    kind                           TEXT NOT NULL CHECK (kind IN (
                                       'skill_create',
                                       'skill_update',
                                       'routine_create',
                                       'routine_update',
                                       'instruction_overlay',
                                       'curation_retire_skill',
                                       'curation_retire_routine',
                                       'config_patch',
                                       'upstream_draft'
                                   )),
    zone                           TEXT NOT NULL CHECK (zone IN (
                                       'skills',
                                       'routines',
                                       'instructions',
                                       'curation',
                                       'configuration',
                                       'upstream'
                                   )),
    status                         TEXT NOT NULL CHECK (status IN (
                                       'proposed',
                                       'building',
                                       'proving',
                                       'reviewing',
                                       'awaiting_approval',
                                       'deferred_pin',
                                       'promoted',
                                       'rejected',
                                       'failed',
                                       'expired',
                                       'rolled_back'
                                   )),
    pending_pin_action             TEXT NOT NULL DEFAULT '' CHECK (pending_pin_action IN ('', 'promote', 'rollback')),
    origin                         TEXT NOT NULL CHECK (origin IN ('scheduled', 'owner', 'curation')),
    limitation_id                  TEXT NOT NULL DEFAULT '' CHECK (length(limitation_id) <= 64),
    limitation_occurrence_snapshot INTEGER NOT NULL DEFAULT 0 CHECK (limitation_occurrence_snapshot >= 0),
    target_key                     TEXT NOT NULL CHECK (length(target_key) BETWEEN 1 AND 128),
    target_base_digest             TEXT NOT NULL DEFAULT '' CHECK (length(target_base_digest) <= 64),
    idea_fingerprint               TEXT NOT NULL CHECK (length(idea_fingerprint) = 64),
    title                          TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 160),
    rationale                      TEXT NOT NULL CHECK (length(rationale) BETWEEN 1 AND 2048),
    artifact_json                  TEXT NOT NULL CHECK (json_valid(artifact_json) AND length(artifact_json) <= 131072),
    artifact_digest                TEXT NOT NULL CHECK (length(artifact_digest) = 64),
    rollback_snapshot_json         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(rollback_snapshot_json) AND length(rollback_snapshot_json) <= 65536),
    requires_owner_approval        INTEGER NOT NULL DEFAULT 1 CHECK (requires_owner_approval IN (0, 1)),
    approval_reason                TEXT NOT NULL DEFAULT '' CHECK (length(approval_reason) <= 256),
    approval_token_id              TEXT NOT NULL DEFAULT '' CHECK (length(approval_token_id) <= 64),
    baseline_eval_run_id           TEXT NOT NULL DEFAULT '' CHECK (length(baseline_eval_run_id) <= 64),
    candidate_eval_run_id          TEXT NOT NULL DEFAULT '' CHECK (length(candidate_eval_run_id) <= 64),
    eval_compare_json              TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(eval_compare_json) AND length(eval_compare_json) <= 32768),
    proposed_eval_case_id          TEXT NOT NULL DEFAULT '' CHECK (length(proposed_eval_case_id) <= 64),
    reviewer_verdict               TEXT NOT NULL DEFAULT '' CHECK (reviewer_verdict IN ('', 'approve', 'reject')),
    reviewer_rationale             TEXT NOT NULL DEFAULT '' CHECK (length(reviewer_rationale) <= 1024),
    reviewer_model                 TEXT NOT NULL DEFAULT '' CHECK (length(reviewer_model) <= 128),
    cost_micros                    INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    outcome_note                   TEXT NOT NULL DEFAULT '' CHECK (length(outcome_note) <= 1024),
    promoted_at                    TEXT,
    undone_at                      TEXT,
    created_at                     TEXT NOT NULL,
    updated_at                     TEXT NOT NULL,
    CHECK ((status = 'deferred_pin') = (pending_pin_action != ''))
);

CREATE UNIQUE INDEX self_improve_proposal_active_target_uidx
    ON self_improve_proposal(zone, target_key)
    WHERE status IN ('proposed', 'building', 'proving', 'reviewing', 'awaiting_approval', 'deferred_pin');

CREATE INDEX self_improve_proposal_status_updated_idx
    ON self_improve_proposal(status, updated_at DESC, id DESC);

CREATE INDEX self_improve_proposal_idea_fp_idx
    ON self_improve_proposal(idea_fingerprint, created_at DESC);

CREATE INDEX self_improve_proposal_limitation_idx
    ON self_improve_proposal(limitation_id, created_at DESC)
    WHERE limitation_id != '';

CREATE INDEX self_improve_proposal_approval_idx
    ON self_improve_proposal(approval_token_id)
    WHERE approval_token_id != '';

CREATE TABLE self_improve_proposal_event (
    id          TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    proposal_id TEXT NOT NULL REFERENCES self_improve_proposal(id) ON DELETE CASCADE,
    from_status TEXT NOT NULL DEFAULT '' CHECK (length(from_status) <= 32),
    to_status   TEXT NOT NULL CHECK (length(to_status) BETWEEN 1 AND 32),
    actor       TEXT NOT NULL CHECK (length(actor) BETWEEN 1 AND 64),
    surface     TEXT NOT NULL CHECK (length(surface) BETWEEN 1 AND 32),
    detail      TEXT NOT NULL DEFAULT '' CHECK (length(detail) <= 512),
    created_at  TEXT NOT NULL
);

CREATE INDEX self_improve_proposal_event_proposal_idx
    ON self_improve_proposal_event(proposal_id, created_at DESC, id DESC);

CREATE TABLE self_improve_persona_overlay (
    id                    TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    agent_id              TEXT NOT NULL CHECK (length(agent_id) BETWEEN 1 AND 64),
    revision              INTEGER NOT NULL CHECK (revision >= 1),
    proposal_id           TEXT NOT NULL REFERENCES self_improve_proposal(id) ON DELETE RESTRICT,
    overlay_text          TEXT NOT NULL CHECK (length(overlay_text) <= 32768),
    base_soul_sha256      TEXT NOT NULL CHECK (length(base_soul_sha256) = 64),
    effective_soul_sha256 TEXT NOT NULL CHECK (length(effective_soul_sha256) = 64),
    active                INTEGER NOT NULL DEFAULT 0 CHECK (active IN (0, 1)),
    created_at            TEXT NOT NULL,
    activated_at          TEXT,
    deactivated_at        TEXT,
    UNIQUE(agent_id, revision)
);

CREATE UNIQUE INDEX self_improve_persona_overlay_active_uidx
    ON self_improve_persona_overlay(agent_id)
    WHERE active = 1;

CREATE TABLE self_improve_cycle_log (
    id                    TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    kind                  TEXT NOT NULL CHECK (kind IN ('propose', 'curate', 'deferred_retry')),
    outcome               TEXT NOT NULL CHECK (outcome IN ('silent', 'proposed', 'promoted', 'budget_paused', 'paused', 'failed')),
    limitations_inspected INTEGER NOT NULL DEFAULT 0 CHECK (limitations_inspected >= 0),
    proposals_created     INTEGER NOT NULL DEFAULT 0 CHECK (proposals_created >= 0),
    proposals_promoted    INTEGER NOT NULL DEFAULT 0 CHECK (proposals_promoted >= 0),
    cost_micros           INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    reason                TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 512),
    created_at            TEXT NOT NULL
);

CREATE INDEX self_improve_cycle_log_created_idx
    ON self_improve_cycle_log(created_at DESC, id DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "self_improve",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep76SQL},
		},
	}
}
