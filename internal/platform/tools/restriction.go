package tools

import "strings"

func IsAutomationMutation(def *Definition) bool {
	if def == nil {
		return false
	}
	return IsAutomationMutationDescriptor(def.Name, def.Operation, def.Risk, def.Effectful, def.StateChanging, def.RequiresApproval)
}

func IsAutomationMutationDescriptor(name, operation string, risk Risk, effectful, stateChanging, requiresApproval bool) bool {
	readOnly := risk == RiskRead && !effectful && !stateChanging && !requiresApproval
	if readOnly {
		return false
	}
	op := strings.ToLower(strings.TrimSpace(operation))
	if op != "" {
		group, _, _ := strings.Cut(op, ".")
		switch group {
		case "cron", "reminder", "automation", "goals", "workflow", "triggers":
			return true
		}
	}
	lowerName := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasPrefix(lowerName, "aura_cron_"),
		strings.HasPrefix(lowerName, "aura_reminder_"),
		strings.HasPrefix(lowerName, "aura_automation_"),
		strings.HasPrefix(lowerName, "aura_goals_"),
		strings.HasPrefix(lowerName, "aura_workflow_"),
		strings.HasPrefix(lowerName, "aura_triggers_"):
		return true
	case lowerName == "workflow_start",
		lowerName == "workflow_propose",
		lowerName == "workflow_save_routine",
		lowerName == "workflow_approve",
		lowerName == "goals_create",
		lowerName == "goals_plan",
		lowerName == "goals_approve":
		return true
	}
	return false
}

func LookAllowed(def *Definition, allowReadOnlyExec bool) (allowed bool, reason string) {
	if def == nil {
		return false, "tool definition is missing"
	}
	name := strings.ToLower(strings.TrimSpace(def.Name))
	if name == AutomationResultToolName || name == "aura_views_commit_refresh" {
		return true, ""
	}
	if strings.HasPrefix(name, "browser_") {
		return false, "browser tools are not allowed in Only look mode"
	}
	if name == "code_execute" || name == "code_mode_run" || strings.HasPrefix(name, "code_execute") {
		return false, "code execution is not allowed in Only look mode"
	}
	if def.Server != "" || def.Plugin != nil || IsMCPEntry(name) || IsPluginEntry(name) {
		return false, "unverified app or external server tools are not allowed in Only look mode"
	}
	if name == "exec" {
		if allowReadOnlyExec {
			return true, ""
		}
		return false, "shell execution requires read-only OS sandbox containment in Only look mode"
	}
	if def.Effectful || def.StateChanging || def.RequiresApproval {
		return false, "changing or approval-requiring tools are not allowed in Only look mode"
	}
	if def.Risk != "" && def.Risk != RiskRead {
		return false, "non-read operations are not allowed in Only look mode"
	}
	if def.IsExternalSink() {
		if (name == "web_fetch" || name == "web_search") && def.SinkRelief != nil {
			return true, ""
		}
		return false, "external sink tools are not allowed in Only look mode"
	}
	return true, ""
}

func IsPrivateReadTool(def *Definition) bool {
	if def == nil {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(def.Name))
	switch name {
	case "web_fetch", "web_search", AutomationResultToolName, OperationSearchToolName, ToolSearchToolName:
		return false
	default:
		return true
	}
}
