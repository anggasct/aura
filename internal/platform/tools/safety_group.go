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

	if def.Risk == RiskDestructive ||
		name == "delete_file" ||
		strings.Contains(op, ".delete") ||
		strings.Contains(op, ".remove") ||
		strings.Contains(op, ".erase") ||
		strings.Contains(op, ".purge") ||
		strings.Contains(op, ".forget") {
		return SafetyGroupDeletion
	}
	if def.Channel != "" ||
		def.ActionCategory == ActionCategoryOutboundCall ||
		name == "email_send" ||
		name == HandoffToolName ||
		strings.HasPrefix(op, "broadcast.") ||
		strings.HasPrefix(op, "telephony.") ||
		strings.HasPrefix(op, "handoff.") ||
		strings.HasSuffix(op, ".message.send") {
		return SafetyGroupMessaging
	}
	if strings.HasPrefix(op, "home.") ||
		strings.HasPrefix(op, "nodes.") ||
		strings.HasPrefix(op, "desktop.") ||
		strings.HasPrefix(op, "ambient.") ||
		strings.HasPrefix(op, "talk.") ||
		strings.HasPrefix(op, "voice.") ||
		strings.HasPrefix(op, "avatar.") {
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
		strings.HasPrefix(op, "workflow.") ||
		strings.HasPrefix(op, "goals.") ||
		strings.HasPrefix(op, "children.") ||
		strings.HasPrefix(op, "center.") ||
		strings.HasPrefix(op, "skills.") ||
		strings.HasPrefix(op, "improve.") ||
		strings.HasPrefix(op, "sync.") ||
		strings.HasPrefix(op, "benchmarks.") ||
		strings.HasPrefix(op, "evals.") ||
		strings.HasPrefix(op, "persona.") {
		return SafetyGroupCommands
	}
	if name == "write_file" ||
		name == "edit_file" ||
		name == "multi_edit" ||
		name == "move_file" ||
		strings.HasPrefix(op, "workspace.") ||
		strings.HasPrefix(op, "projects.") ||
		strings.HasPrefix(op, "storage.") ||
		strings.HasPrefix(op, "kb.") ||
		strings.HasPrefix(op, "memory.") ||
		strings.HasPrefix(op, "profile.") ||
		strings.HasPrefix(op, "archive.") ||
		strings.HasPrefix(op, "attachments.") ||
		strings.HasPrefix(op, "images.") ||
		strings.HasPrefix(op, "canvas.") ||
		strings.HasPrefix(op, "meetings.") ||
		strings.HasPrefix(op, "sessions.") {
		return SafetyGroupExternalFiles
	}
	if IsChangingTool(def) {
		return SafetyGroupAppTool
	}
	return SafetyGroupNone
}
