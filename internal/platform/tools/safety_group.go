package tools

import "strings"

type SafetyGroup string

const (
	SafetyGroupNone          SafetyGroup = ""
	SafetyGroupMessaging     SafetyGroup = "messaging"
	SafetyGroupDeletion      SafetyGroup = "deletion"
	SafetyGroupCommands      SafetyGroup = "commands"
	SafetyGroupExternalFiles SafetyGroup = "external_files"
	SafetyGroupHomeDevices   SafetyGroup = "home_devices"
	SafetyGroupAppTool       SafetyGroup = "app_tool"
)

func AllSafetyGroups() []SafetyGroup {
	return []SafetyGroup{
		SafetyGroupMessaging,
		SafetyGroupDeletion,
		SafetyGroupCommands,
		SafetyGroupExternalFiles,
		SafetyGroupHomeDevices,
		SafetyGroupAppTool,
	}
}

func (g SafetyGroup) Valid() bool {
	switch g {
	case SafetyGroupMessaging,
		SafetyGroupDeletion,
		SafetyGroupCommands,
		SafetyGroupExternalFiles,
		SafetyGroupHomeDevices,
		SafetyGroupAppTool:
		return true
	default:
		return false
	}
}

func (g SafetyGroup) Label() string {
	switch g {
	case SafetyGroupMessaging:
		return "Sending messages and emails"
	case SafetyGroupDeletion:
		return "Deleting files or records"
	case SafetyGroupCommands:
		return "Running commands and code"
	case SafetyGroupExternalFiles:
		return "Changing files"
	case SafetyGroupHomeDevices:
		return "Home devices and paired devices"
	case SafetyGroupAppTool:
		return "Connected apps and tools"
	default:
		return ""
	}
}

func IsChangingTool(def *Definition) bool {
	if def == nil {
		return false
	}
	return def.Effectful || def.StateChanging || def.RequiresApproval || def.IsExternalSink()
}

func SafetyGroupFor(def *Definition) SafetyGroup {
	if def == nil {
		return SafetyGroupNone
	}
	if def.SafetyGroup.Valid() {
		return def.SafetyGroup
	}
	if def.Server != "" || def.Plugin != nil {
		return SafetyGroupAppTool
	}
	op := strings.ToLower(strings.TrimSpace(def.Operation))
	name := strings.ToLower(strings.TrimSpace(def.Name))

	if name == "a2a_delegate" ||
		strings.HasPrefix(op, "mcp.") ||
		strings.HasPrefix(op, "plugin.") ||
		strings.HasPrefix(op, "federation.") {
		return SafetyGroupAppTool
	}

	if def.Risk == RiskDestructive ||
		name == "delete_file" ||
		strings.Contains(op, ".delete") ||
		strings.Contains(op, ".remove") ||
		strings.Contains(op, ".erase") ||
		strings.Contains(op, ".purge") ||
		strings.Contains(op, ".forget") ||
		strings.Contains(op, ".revoke") ||
		strings.Contains(op, ".discard") ||
		strings.Contains(op, ".clear") ||
		strings.Contains(op, ".prune") ||
		strings.Contains(op, ".shred") {
		return SafetyGroupDeletion
	}
	if def.Channel != "" ||
		def.ActionCategory == ActionCategoryOutboundCall ||
		def.ActionCategory == ActionCategoryMessage ||
		name == "email_send" ||
		name == HandoffToolName ||
		strings.HasPrefix(op, "broadcast.") ||
		strings.HasPrefix(op, "telephony.") ||
		strings.HasPrefix(op, "handoff.") ||
		strings.HasPrefix(op, "pairing.") ||
		strings.HasPrefix(op, "principal.") ||
		strings.HasSuffix(op, ".message.send") ||
		op == "nodes.message" {
		return SafetyGroupMessaging
	}
	if def.ActionCategory == ActionCategoryPhysicalSecurity ||
		strings.HasPrefix(op, "home.") ||
		strings.HasPrefix(op, "nodes.") ||
		strings.HasPrefix(op, "desktop.") ||
		strings.HasPrefix(op, "ambient.") ||
		strings.HasPrefix(op, "talk.") ||
		strings.HasPrefix(op, "voice.") ||
		strings.HasPrefix(op, "avatar.") ||
		strings.HasPrefix(op, "devices.") ||
		strings.HasPrefix(op, "node.") {
		return SafetyGroupHomeDevices
	}
	if name == "exec" ||
		name == "code_execute" ||
		name == "workflow_start" ||
		name == "workflow_cancel" ||
		name == "child_spawn" ||
		name == "child_message" ||
		name == "spawn_worker" ||
		strings.HasPrefix(name, "git_") ||
		strings.HasPrefix(name, "browser_") ||
		strings.HasPrefix(op, "exec.") ||
		strings.HasPrefix(op, "interpreter.") ||
		strings.HasPrefix(op, "browser.") ||
		strings.HasPrefix(op, "cron.") ||
		strings.HasPrefix(op, "reminder.") ||
		strings.HasPrefix(op, "automation.") ||
		strings.HasPrefix(op, "workflow.") ||
		strings.HasPrefix(op, "goals.") ||
		strings.HasPrefix(op, "children.") ||
		strings.HasPrefix(op, "center.") ||
		strings.HasPrefix(op, "staff.") ||
		strings.HasPrefix(op, "skills.") ||
		strings.HasPrefix(op, "improve.") ||
		strings.HasPrefix(op, "sync.") ||
		strings.HasPrefix(op, "benchmarks.") ||
		strings.HasPrefix(op, "evals.") ||
		strings.HasPrefix(op, "persona.") ||
		strings.HasPrefix(op, "agents.") ||
		strings.HasPrefix(op, "bot.") ||
		strings.HasPrefix(op, "plan.") ||
		strings.HasPrefix(op, "todo.") ||
		strings.HasPrefix(op, "proactive.") ||
		strings.HasPrefix(op, "config.") ||
		strings.HasPrefix(op, "secrets.") ||
		strings.HasPrefix(op, "security.") ||
		strings.HasPrefix(op, "safety.") ||
		strings.HasPrefix(op, "constitution.") ||
		strings.HasPrefix(op, "limits.") ||
		strings.HasPrefix(op, "hooks.") ||
		strings.HasPrefix(op, "reviewer.") ||
		strings.HasPrefix(op, "delegation.") ||
		strings.HasPrefix(op, "apikey.") ||
		strings.HasPrefix(op, "grants.") ||
		strings.HasPrefix(op, "owner.") ||
		strings.HasPrefix(op, "mesh.") ||
		strings.HasPrefix(op, "effects.") ||
		strings.HasPrefix(op, "approvals.") ||
		strings.HasPrefix(op, "aura.") ||
		strings.HasPrefix(op, "web.") ||
		strings.HasPrefix(op, "setup.") ||
		strings.HasPrefix(op, "limitations.") ||
		strings.HasPrefix(op, "diagnostics.") ||
		strings.HasPrefix(op, "purchases.") ||
		strings.HasPrefix(op, "privacy.") ||
		strings.HasPrefix(op, "usage.") ||
		strings.HasPrefix(op, "models.") {
		return SafetyGroupCommands
	}
	if name == "write_file" ||
		name == "edit_file" ||
		name == "multi_edit" ||
		name == "move_file" ||
		strings.HasPrefix(op, "workspace.") ||
		strings.HasPrefix(op, "projects.") ||
		strings.HasPrefix(op, "storage.") ||
		strings.HasPrefix(op, "backup.") ||
		strings.HasPrefix(op, "kb.") ||
		strings.HasPrefix(op, "memory.") ||
		strings.HasPrefix(op, "profile.") ||
		strings.HasPrefix(op, "archive.") ||
		strings.HasPrefix(op, "attachments.") ||
		strings.HasPrefix(op, "images.") ||
		strings.HasPrefix(op, "canvas.") ||
		strings.HasPrefix(op, "views.") ||
		strings.HasPrefix(op, "meetings.") ||
		strings.HasPrefix(op, "sessions.") {
		return SafetyGroupExternalFiles
	}
	return SafetyGroupNone
}
