package storage

import (
	"slices"
	"strings"
)

type RestoreGroup string

const (
	GroupContent      RestoreGroup = "content"
	GroupAccess       RestoreGroup = "access"
	GroupSafety       RestoreGroup = "safety"
	GroupProofAudit   RestoreGroup = "proof_audit"
	GroupMoney        RestoreGroup = "money"
	GroupKeys         RestoreGroup = "keys"
	GroupChannelState RestoreGroup = "channel_state"
	GroupMesh         RestoreGroup = "mesh"
	GroupWaitingClear RestoreGroup = "waiting_clear"
	GroupWaitingMoved RestoreGroup = "waiting_moved"
	GroupComputed     RestoreGroup = "computed"
)

type OrphanPolicy string

const (
	OrphanNone                     OrphanPolicy = "none"
	OrphanReassignTombstoneSession OrphanPolicy = "reassign_tombstone_session"
	OrphanNullColumn               OrphanPolicy = "null_column"
	OrphanReplayTombstones         OrphanPolicy = "replay_tombstones"
	OrphanSelectiveVaultReimport   OrphanPolicy = "selective_vault_reimport"
	OrphanClampedNewRevision       OrphanPolicy = "clamped_new_revision"
	OrphanResetNextRunAt           OrphanPolicy = "reset_next_run_at"
	OrphanRebuildOnBoot            OrphanPolicy = "rebuild_on_boot"
	OrphanClearOnRestore           OrphanPolicy = "clear_on_restore"
	OrphanMarkTerminal             OrphanPolicy = "mark_terminal"
)

type RestoreTableRule struct {
	Table        string
	Owner        string
	Group        RestoreGroup
	OrphanPolicy OrphanPolicy
}

func (g RestoreGroup) LiveWins() bool {
	switch g {
	case GroupAccess, GroupSafety, GroupProofAudit, GroupMoney, GroupKeys, GroupChannelState, GroupMesh:
		return true
	default:
		return false
	}
}

var restoreTableRegistry = []RestoreTableRule{
	{Table: "session", Owner: "turn", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "runtime_event", Owner: "turn", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "conversation_session", Owner: "turn", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "session_fork", Owner: "turn", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "blob", Owner: "storage", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "artifact_ref", Owner: "storage", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "app_attachment_upload", Owner: "appdevice", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "kb_collection", Owner: "knowledge", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "kb_source", Owner: "knowledge", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "kb_chunk", Owner: "knowledge", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "kb_folder", Owner: "knowledge", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "memory_document", Owner: "memory", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "memory_relation", Owner: "memoryconsolidation", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "memory_relation_source", Owner: "memoryconsolidation", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "memory_playbook", Owner: "memoryconsolidation", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "memory_consolidation_cursor", Owner: "memoryconsolidation", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "memory_consolidation_run", Owner: "memoryconsolidation", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "profile_fact", Owner: "profile", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "profile_evidence", Owner: "profile", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "profile_entity", Owner: "profile", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "profile_fact_entity", Owner: "profile", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "profile_consolidation_cursor", Owner: "profile", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "owner_about", Owner: "profile", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "scheduled_job", Owner: "schedule", Group: GroupContent, OrphanPolicy: OrphanResetNextRunAt},
	{Table: "broadcast_destination", Owner: "broadcast", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "workflow_definition", Owner: "workflow", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "workflow_proposal", Owner: "workflow", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "workflow_approval", Owner: "workflow", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "workflow_routine_meta", Owner: "workflow", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "session_handoff", Owner: "handoff", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "bot_person", Owner: "bots", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "bot_version", Owner: "bots", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "bot_version_document", Owner: "bots", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "bot_test", Owner: "bots", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "bot_test_result", Owner: "bots", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "skill_package", Owner: "skills", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "child_message", Owner: "child", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "persona_eval_result", Owner: "personaeval", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "project", Owner: "workspace", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "project_folder", Owner: "workspace", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "workspace_checkpoint", Owner: "workspace", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "limitation_entry", Owner: "limitation", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "limitation_occurrence", Owner: "limitation", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "limitation_triage_event", Owner: "limitation", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "limitation_approval_window", Owner: "limitation", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "capability_eval_case", Owner: "capabilityeval", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "capability_eval_case_audit", Owner: "capabilityeval", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "capability_eval_run", Owner: "capabilityeval", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "capability_eval_case_result", Owner: "capabilityeval", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "command_run_message", Owner: "commandcenter", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "proactive_state", Owner: "proactive", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "proactive_trigger", Owner: "proactive", Group: GroupContent, OrphanPolicy: OrphanResetNextRunAt},
	{Table: "proactive_finding", Owner: "proactive", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "proactive_suppression", Owner: "proactive", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "proactive_source_health", Owner: "proactive", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "proactive_check_log", Owner: "proactive", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "goal", Owner: "goals", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "goal_envelope", Owner: "goals", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "goal_plan", Owner: "goals", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "goal_trigger", Owner: "goals", Group: GroupContent, OrphanPolicy: OrphanResetNextRunAt},
	{Table: "goal_event", Owner: "goals", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "goal_question", Owner: "goals", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "voice_preference", Owner: "voice", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "self_improve_state", Owner: "selfimprove", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "self_improve_proposal", Owner: "selfimprove", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "self_improve_proposal_event", Owner: "selfimprove", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "self_improve_persona_overlay", Owner: "selfimprove", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "self_improve_cycle_log", Owner: "selfimprove", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "canvas_panel", Owner: "canvas", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "canvas_interaction", Owner: "canvas", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "saved_view", Owner: "canvas", Group: GroupContent, OrphanPolicy: OrphanNullColumn},
	{Table: "saved_view_version", Owner: "canvas", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "saved_view_form_draft", Owner: "canvas", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "saved_view_run", Owner: "canvas", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "talk_preference", Owner: "talk", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "benchmark_fixture", Owner: "benchmark", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "benchmark_fixture_audit", Owner: "benchmark", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "benchmark_run", Owner: "benchmark", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "benchmark_trial", Owner: "benchmark", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "benchmark_ab_comparison", Owner: "benchmark", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "smarthome_entity", Owner: "smarthome", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "smarthome_rule", Owner: "smarthome", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "home_rule", Owner: "smarthome", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "smarthome_event_log", Owner: "smarthome", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "smarthome_entity_override", Owner: "smarthome", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "ambient_node", Owner: "ambient", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "ambient_rule", Owner: "ambient", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "ambient_event_log", Owner: "ambient", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "telephony_preference", Owner: "telephony", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "avatar_persona_profile", Owner: "avatar", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "meeting_speaker", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting_segment", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting_note", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting_note_item", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting_followup_draft", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting_ignore", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "meeting_memory_link", Owner: "meetings", Group: GroupContent, OrphanPolicy: OrphanNone},
	{Table: "generated_image", Owner: "platformimagegen", Group: GroupContent, OrphanPolicy: OrphanReplayTombstones},
	{Table: "inbox_update", Owner: "inbox", Group: GroupContent, OrphanPolicy: OrphanNullColumn},
	{Table: "home_dismissed", Owner: "appdevice", Group: GroupContent, OrphanPolicy: OrphanNone},

	{Table: "app_pairing_code", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_device", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_pairing_request", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_grant_request", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_operation_challenge", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_web_session", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_web_auth_challenge", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_web_qr_login", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_web_cli_login_code", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_web_login_lockout", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_device_push", Owner: "appdevice", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_webauthn_credential", Owner: "configcontrol", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_setup_token", Owner: "configcontrol", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "principal_grant", Owner: "principal", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "pairing_request", Owner: "principal", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "standing_grant", Owner: "principal", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "api_key", Owner: "principal", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "device_node", Owner: "nodes", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "device_node_capability", Owner: "nodes", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "device_node_enable_request", Owner: "nodes", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "device_node_workspace", Owner: "nodes", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "desktop_node_policy", Owner: "desktop", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "a2a_peer", Owner: "federation", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "a2a_peer_grant", Owner: "federation", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "delegation_grant", Owner: "delegation", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "delegation_token_jti", Owner: "delegation", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "plugin", Owner: "plugin", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "plugin_version", Owner: "plugin", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "plugin_grant", Owner: "plugin", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "mcp_trust", Owner: "mcp", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_config", Owner: "apps", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "app_state", Owner: "apps", Group: GroupAccess, OrphanPolicy: OrphanNone},
	{Table: "avatar_consent_record", Owner: "avatar", Group: GroupAccess, OrphanPolicy: OrphanNone},

	{Table: "security_mode_override", Owner: "security", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "security_exception", Owner: "security", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "owner_halt", Owner: "halt", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "exec_allow_rule", Owner: "shellexec", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "reviewer_state", Owner: "reviewer", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "reviewer_rule", Owner: "reviewer", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "reviewer_rule_revision", Owner: "reviewer", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "reviewer_approval_pattern", Owner: "reviewer", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "reviewer_suggestion", Owner: "reviewer", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "constitution_version", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "constitution_halt_event", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "constitution_pending_change", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "constitution_sentence", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "trust_ladder_state", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "access_circle", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "circle_resource_binding", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "estate_policy", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "estate_person", Owner: "constitution", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "purchase_policy", Owner: "purchases", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "workspace_taint", Owner: "workspace", Group: GroupSafety, OrphanPolicy: OrphanNone},
	{Table: "bot_block", Owner: "bots", Group: GroupSafety, OrphanPolicy: OrphanNone},

	{Table: "config_revision", Owner: "configcontrol", Group: GroupProofAudit, OrphanPolicy: OrphanClampedNewRevision},
	{Table: "config_active", Owner: "configcontrol", Group: GroupProofAudit, OrphanPolicy: OrphanClampedNewRevision},
	{Table: "effect_intent", Owner: "effect", Group: GroupProofAudit, OrphanPolicy: OrphanReassignTombstoneSession},
	{Table: "effect_approval", Owner: "effect", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "broadcast_item", Owner: "broadcast", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "operation_receipt", Owner: "operation", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "action_receipt", Owner: "delegation", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "smarthome_action_receipt", Owner: "smarthome", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "archive_tombstone", Owner: "archive", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "archive_audit_log", Owner: "archive", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "profile_forget_tombstone", Owner: "profile", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "bot_removed_document", Owner: "bots", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "erased_blob", Owner: "storage", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "storage_meta", Owner: "storage", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "backup_place", Owner: "storage", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "device_node_usage_log", Owner: "nodes", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "device_node_event", Owner: "nodes", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "desktop_session", Owner: "desktop", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "desktop_action_audit", Owner: "desktop", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "reviewer_decision", Owner: "reviewer", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "client_error_group", Owner: "diagnostics", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "client_error_event", Owner: "diagnostics", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "webhook_execution", Owner: "webhook", Group: GroupProofAudit, OrphanPolicy: OrphanNullColumn},
	{Table: "purchase_order", Owner: "purchases", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "purchase_virtual_card", Owner: "purchases", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "purchase_spend_ledger", Owner: "purchases", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "purchase_receipt", Owner: "purchases", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "purchase_dispute", Owner: "purchases", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "a2a_task", Owner: "federation", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "telephony_call", Owner: "telephony", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "telephony_transcript_turn", Owner: "telephony", Group: GroupProofAudit, OrphanPolicy: OrphanNone},
	{Table: "schema_migration", Owner: "sqlite", Group: GroupProofAudit, OrphanPolicy: OrphanNone},

	{Table: "usage_reservation", Owner: "usage", Group: GroupMoney, OrphanPolicy: OrphanNone},
	{Table: "usage_entry", Owner: "usage", Group: GroupMoney, OrphanPolicy: OrphanNone},
	{Table: "usage_pool_cap", Owner: "usage", Group: GroupMoney, OrphanPolicy: OrphanNone},
	{Table: "usage_scope_cap", Owner: "usage", Group: GroupMoney, OrphanPolicy: OrphanNone},
	{Table: "usage_group_cap", Owner: "usage", Group: GroupMoney, OrphanPolicy: OrphanNone},
	{Table: "bot_day", Owner: "bots", Group: GroupMoney, OrphanPolicy: OrphanNone},

	{Table: "secret_vault", Owner: "configcontrol", Group: GroupKeys, OrphanPolicy: OrphanSelectiveVaultReimport},

	{Table: "ingress_dedupe", Owner: "turn", Group: GroupChannelState, OrphanPolicy: OrphanNone},
	{Table: "channel_resume", Owner: "discord", Group: GroupChannelState, OrphanPolicy: OrphanNone},
	{Table: "telegram_cursor", Owner: "telegram", Group: GroupChannelState, OrphanPolicy: OrphanNone},
	{Table: "email_cursor", Owner: "email", Group: GroupChannelState, OrphanPolicy: OrphanNone},
	{Table: "home_connection_meta", Owner: "smarthome", Group: GroupChannelState, OrphanPolicy: OrphanNone},

	{Table: "mesh_peer", Owner: "mesh", Group: GroupMesh, OrphanPolicy: OrphanNone},
	{Table: "mesh_key_epoch", Owner: "mesh", Group: GroupMesh, OrphanPolicy: OrphanNone},
	{Table: "mesh_causal_log", Owner: "mesh", Group: GroupMesh, OrphanPolicy: OrphanNone},
	{Table: "mesh_pending_causal", Owner: "mesh", Group: GroupMesh, OrphanPolicy: OrphanNone},
	{Table: "mesh_sync_cursor", Owner: "mesh", Group: GroupMesh, OrphanPolicy: OrphanNone},
	{Table: "mesh_leader_lease", Owner: "mesh", Group: GroupMesh, OrphanPolicy: OrphanNone},

	{Table: "app_approval_challenge", Owner: "appdevice", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "app_push_delivery", Owner: "appdevice", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "durable_host", Owner: "durablesqlite", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "durable_approval_delivery", Owner: "durablesqlite", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "pending_clarification_delivery", Owner: "durablesqlite", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "durable_session_turn", Owner: "durablesqlite", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "durable_session_steer", Owner: "durablesqlite", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "app_config_challenge", Owner: "configcontrol", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "app_system_update_challenge", Owner: "configcontrol", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "home_rule_pending_timer", Owner: "smarthome", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "scheduled_reminder_delivery", Owner: "schedule", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},
	{Table: "automation_test", Owner: "schedule", Group: GroupWaitingClear, OrphanPolicy: OrphanClearOnRestore},

	{Table: "durable_run", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "durable_action", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "durable_signal", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "durable_wait", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "durable_timer", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "durable_approval", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "durable_approval_card", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "pending_clarification", Owner: "durablesqlite", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "child_run", Owner: "child", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "child_completion_outbox", Owner: "child", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "exec_job", Owner: "shellexec", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "exec_completion_outbox", Owner: "shellexec", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "command_run", Owner: "commandcenter", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "command_run_worker", Owner: "commandcenter", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "command_run_step", Owner: "commandcenter", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "command_run_outbox", Owner: "commandcenter", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "workflow_run", Owner: "workflow", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "workflow_step_run", Owner: "workflow", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "workflow_correlation", Owner: "workflow", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "goal_run", Owner: "goals", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "staff_clarification", Owner: "staff", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "staff_group", Owner: "staff", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "staff_group_child", Owner: "staff", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "staff_group_task", Owner: "staff", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "scheduled_occurrence", Owner: "schedule", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},
	{Table: "proactive_trigger_handoff", Owner: "proactive", Group: GroupWaitingMoved, OrphanPolicy: OrphanMarkTerminal},

	{Table: "kb_embedding", Owner: "knowledge", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "kb_chunk_fts", Owner: "knowledge", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "memory_embedding", Owner: "memory", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "memory_document_fts", Owner: "memory", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "message_fts", Owner: "memory", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "message_index_state", Owner: "memory", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "profile_embedding", Owner: "profile", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "profile_fact_fts", Owner: "profile", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "profile_entity_fts", Owner: "profile", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "meeting_segment_fts", Owner: "meetings", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "generated_image_fts", Owner: "platformimagegen", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
	{Table: "model_circuit_checkpoint", Owner: "model", Group: GroupComputed, OrphanPolicy: OrphanRebuildOnBoot},
}

var externalContentFTSTables = []string{
	"kb_chunk_fts",
	"memory_document_fts",
	"profile_fact_fts",
	"profile_entity_fts",
	"meeting_segment_fts",
	"generated_image_fts",
}

var ftsVirtualBaseTables = []string{
	"kb_chunk_fts",
	"memory_document_fts",
	"message_fts",
	"profile_fact_fts",
	"profile_entity_fts",
	"meeting_segment_fts",
	"generated_image_fts",
}

func isExternalContentFTSTable(name string) bool {
	return slices.Contains(externalContentFTSTables, name)
}

func RestoreTableRegistry() []RestoreTableRule {
	out := make([]RestoreTableRule, len(restoreTableRegistry))
	copy(out, restoreTableRegistry)
	return out
}

func RestoreTableMap() map[string]RestoreTableRule {
	out := make(map[string]RestoreTableRule, len(restoreTableRegistry))
	for _, r := range restoreTableRegistry {
		out[r.Table] = r
	}
	return out
}

func IsSQLiteInternalOrShadowTable(name string) bool {
	if strings.HasPrefix(name, "sqlite_") {
		return true
	}
	for _, base := range ftsVirtualBaseTables {
		if strings.HasPrefix(name, base+"_") {
			suffix := strings.TrimPrefix(name, base+"_")
			switch suffix {
			case "data", "idx", "content", "docsize", "config":
				return true
			}
		}
	}
	return false
}
