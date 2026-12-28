package ask

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

type entryFunc func(ctx *formatContext) (title, detail string)

func shortPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := strings.ReplaceAll(trimmed, "\\", "/")
	base := path.Base(cleaned)
	if base == "" || base == "." || base == "/" {
		return trimmed
	}
	return base
}

func targetNodeLabel(ctx *formatContext) string {
	if name := strings.TrimSpace(ctx.in.TargetDeviceName); name != "" {
		return name
	}
	if ctx.in.ExecutionTarget != nil && strings.TrimSpace(ctx.in.ExecutionTarget.DeviceID) != "" {
		return strings.TrimSpace(ctx.in.ExecutionTarget.DeviceID)
	}
	return "this computer"
}

func folderLabel(ctx *formatContext) string {
	if folder, ok := ctx.rawStr("folder"); ok && strings.TrimSpace(folder) != "" {
		return strings.TrimSpace(folder)
	}
	if ctx.in.ExecutionTarget != nil {
		if f := strings.TrimSpace(ctx.in.ExecutionTarget.WorkspaceAlias); f != "" {
			return f
		}
		if p := cmp.Or(
			strings.TrimSpace(ctx.in.ExecutionTarget.ProjectName),
			strings.TrimSpace(ctx.in.ExecutionTarget.ProjectSlug),
			strings.TrimSpace(ctx.in.ExecutionTarget.ProjectID),
		); p != "" {
			return p
		}
	}
	return "default workspace"
}

func containmentSummary(ctx *formatContext) string {
	c := strings.TrimSpace(ctx.in.Containment)
	if c == "" {
		return ""
	}
	r := strings.TrimSpace(ctx.in.ContainmentReason)
	if r == "" {
		return escape(c)
	}
	return escape(c) + " (" + escape(r) + ")"
}

func openCommandWarning(ctx *formatContext) string {
	if strings.TrimSpace(ctx.in.Containment) != "open" {
		return ""
	}
	return "This command can reach everything of your account on " + escape(targetNodeLabel(ctx)) + ", not only your folders."
}

func formatExec(ctx *formatContext) (title, detail string) {
	node := targetNodeLabel(ctx)
	title = "Run a command on " + escape(node) + "?"
	cwd := "(default)"
	if rawCwd, ok := ctx.str("cwd"); ok && rawCwd != "" {
		cwd = rawCwd
	}
	netMode := "off"
	if ctx.in.Network {
		netMode = "allowed"
	}
	lines := []string{
		"node: " + escape(node),
		"folder: " + escape(folderLabel(ctx)),
		"cwd: " + cwd,
		"network: " + netMode,
	}
	if c := containmentSummary(ctx); c != "" {
		lines = append(lines, "containment: "+c)
	}
	if w := openCommandWarning(ctx); w != "" {
		lines = append(lines, w)
	}
	for _, key := range []string{"shell", "background", "timeout_seconds", "wait_seconds"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	if cmd, ok := ctx.str("command"); ok {
		lines = append(lines, "command: "+cmd)
	}
	return title, strings.Join(lines, "\n")
}

func formatWriteFile(ctx *formatContext) (title, detail string) {
	rawPath, _ := ctx.rawStr("path")
	if rawPath != "" {
		title = "Change " + escape(shortPath(rawPath)) + "?"
	} else {
		title = "Write a file?"
	}
	var lines []string
	if rawPath != "" {
		lines = append(lines, "path: "+escape(rawPath))
	}
	if folder, ok := ctx.str("folder"); ok {
		lines = append(lines, "folder: "+folder)
	}
	if overwrite, ok := ctx.val("overwrite"); ok {
		lines = append(lines, "overwrite: "+overwrite)
	}
	if appendFlag, ok := ctx.val("append"); ok {
		lines = append(lines, "append: "+appendFlag)
	}
	if content, ok := ctx.str("content"); ok {
		lines = append(lines, "content: "+content)
	}
	return title, strings.Join(lines, "\n")
}

func formatEditFile(ctx *formatContext) (title, detail string) {
	rawPath, _ := ctx.rawStr("path")
	if rawPath != "" {
		title = "Change " + escape(shortPath(rawPath)) + "?"
	} else {
		title = "Edit a file?"
	}
	var lines []string
	if rawPath != "" {
		lines = append(lines, "path: "+escape(rawPath))
	}
	for _, key := range []string{"folder", "start_line", "end_line", "replace_all", "target", "replacement"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatMultiEdit(ctx *formatContext) (title, detail string) {
	var paths []string
	var editLines []string
	if rawEdits, ok := ctx.raw("edits"); ok {
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(rawEdits, &items); err == nil {
			seen := make(map[string]bool, len(items))
			for i, item := range items {
				var p string
				if pRaw, exists := item["path"]; exists {
					_ = json.Unmarshal(pRaw, &p)
				}
				cleanPath := ctx.applyRedact(p)
				if cleanPath != "" && !seen[cleanPath] {
					seen[cleanPath] = true
					paths = append(paths, cleanPath)
				}
				editLines = append(editLines, fmt.Sprintf("edit %d: %s", i+1, ctx.formatValue(mustRawMap(item))))
			}
		} else {
			editLines = append(editLines, "edits: "+ctx.formatValue(rawEdits))
		}
	}
	switch len(paths) {
	case 0:
		title = "Change multiple files?"
	case 1:
		title = "Change " + escape(shortPath(paths[0])) + "?"
	default:
		title = fmt.Sprintf("Change %d files?", len(paths))
	}
	var lines []string
	if len(paths) > 0 {
		escapedPaths := make([]string, len(paths))
		for i, p := range paths {
			escapedPaths[i] = escape(p)
		}
		lines = append(lines, "files: "+strings.Join(escapedPaths, ", "))
	}
	if folder, ok := ctx.str("folder"); ok {
		lines = append(lines, "folder: "+folder)
	}
	lines = append(lines, editLines...)
	return title, strings.Join(lines, "\n")
}

func mustRawMap(m map[string]json.RawMessage) json.RawMessage {
	data, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage("{}")
	}
	return data
}

func formatDeleteFile(ctx *formatContext) (title, detail string) {
	rawPath, _ := ctx.rawStr("path")
	if rawPath != "" {
		title = "Delete " + escape(shortPath(rawPath)) + "?"
	} else {
		title = "Delete a file?"
	}
	var lines []string
	if rawPath != "" {
		lines = append(lines, "path: "+escape(rawPath))
	}
	if folder, ok := ctx.str("folder"); ok {
		lines = append(lines, "folder: "+folder)
	}
	return title, strings.Join(lines, "\n")
}

func formatMoveFile(ctx *formatContext) (title, detail string) {
	src, _ := ctx.rawStr("source")
	dst, _ := ctx.rawStr("destination")
	switch {
	case src != "" && dst != "":
		title = fmt.Sprintf("Move %s to %s?", escape(shortPath(src)), escape(shortPath(dst)))
	case src != "":
		title = "Move " + escape(shortPath(src)) + "?"
	default:
		title = "Move a file?"
	}
	var lines []string
	if src != "" {
		lines = append(lines, "source: "+escape(src))
	}
	if dst != "" {
		lines = append(lines, "destination: "+escape(dst))
	}
	for _, key := range []string{"folder", "overwrite"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatEmailSend(ctx *formatContext) (title, detail string) {
	to, hasTo := ctx.rawStr("to")
	if to != "" {
		shortTo, _ := capRunes(escape(to), 64)
		title = "Send an email to " + shortTo + "?"
	} else {
		title = "Send an email?"
	}
	var lines []string
	if hasTo {
		lines = append(lines, "to: "+escape(to))
	}
	for _, key := range []string{"account", "subject", "body"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatBrowserAction(verb string, keys ...string) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		rawURL, hasExpected := ctx.rawStr("expected_url")
		urlKey := "expected_url"
		if !hasExpected {
			rawURL, _ = ctx.rawStr("url")
			urlKey = "url"
		}
		host := hostOfURL(rawURL)
		if host != "" {
			title = verb + " on " + escape(host) + "?"
		} else {
			title = verb + " in browser?"
		}
		var lines []string
		if host != "" {
			lines = append(lines, "host: "+escape(host))
		}
		if rawURL != "" {
			lines = append(lines, urlKey+": "+escape(rawURL))
		}
		for _, key := range keys {
			if val, ok := ctx.val(key); ok {
				lines = append(lines, key+": "+val)
			}
		}
		return title, strings.Join(lines, "\n")
	}
}

func formatWebFetch(ctx *formatContext) (title, detail string) {
	rawURL, _ := ctx.rawStr("url")
	host := hostOfURL(rawURL)
	if host != "" {
		title = "Open " + escape(host) + "?"
	} else {
		title = "Fetch a web page?"
	}
	var lines []string
	if host != "" {
		lines = append(lines, "host: "+escape(host))
	}
	if rawURL != "" {
		lines = append(lines, "url: "+escape(rawURL))
	}
	return title, strings.Join(lines, "\n")
}

func formatWebSearch(ctx *formatContext) (title, detail string) {
	query, _ := ctx.rawStr("query")
	if query != "" {
		shortQ, _ := capRunes(escape(query), 64)
		title = fmt.Sprintf("Search the web for %q?", shortQ)
	} else {
		title = "Search the web?"
	}
	var lines []string
	if query != "" {
		lines = append(lines, "query: "+escape(query))
	}
	if maxRes, ok := ctx.val("max_results"); ok {
		lines = append(lines, "max_results: "+maxRes)
	}
	return title, strings.Join(lines, "\n")
}

func formatCodeExecute(ctx *formatContext) (title, detail string) {
	runtime, _ := ctx.rawStr("runtime")
	if runtime != "" {
		title = "Run " + escape(runtime) + " code?"
	} else {
		title = "Run code?"
	}
	var lines []string
	if runtime != "" {
		lines = append(lines, "runtime: "+escape(runtime))
	}
	if c := containmentSummary(ctx); c != "" {
		lines = append(lines, "containment: "+c)
	}
	if w := openCommandWarning(ctx); w != "" {
		lines = append(lines, w)
	}
	for _, key := range []string{"source", "stdin", "output_files"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func simpleEntry(verb, targetKey string, keys ...string) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		var targetRaw string
		var hasTarget bool
		if targetKey != "" {
			targetRaw, hasTarget = ctx.rawStr(targetKey)
		}
		escapedTarget := escape(targetRaw)
		if escapedTarget != "" {
			shortVal, _ := capRunes(escapedTarget, 64)
			title = verb + " " + shortVal + "?"
		} else {
			title = verb + "?"
		}
		var lines []string
		if hasTarget {
			lines = append(lines, escape(targetKey)+": "+escapedTarget)
		}
		for _, key := range keys {
			if key == targetKey {
				continue
			}
			if val, ok := ctx.val(key); ok {
				lines = append(lines, escape(key)+": "+val)
			}
		}
		return title, strings.Join(lines, "\n")
	}
}

func fixedEntry(titleText string, keys ...string) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		return titleText, ctx.lines(keys...)
	}
}

func formatGitBranch(ctx *formatContext) (title, detail string) {
	action, _ := ctx.rawStr("action")
	name, _ := ctx.rawStr("name")
	switch {
	case action != "" && name != "":
		title = fmt.Sprintf("Git %s branch %s?", escape(action), escape(name))
	case name != "":
		title = "Change Git branch " + escape(name) + "?"
	default:
		title = "Change a Git branch?"
	}
	var lines []string
	if action != "" {
		lines = append(lines, "action: "+escape(action))
	}
	if name != "" {
		lines = append(lines, "name: "+escape(name))
	}
	for _, key := range []string{"from_ref", "folder", "repo_path"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatGitCommit(ctx *formatContext) (title, detail string) {
	msg, _ := ctx.rawStr("message")
	if msg != "" {
		shortMsg, _ := capRunes(escape(msg), 64)
		title = "Commit changes: " + shortMsg + "?"
	} else {
		title = "Commit changes?"
	}
	var lines []string
	if msg != "" {
		lines = append(lines, "message: "+escape(msg))
	}
	for _, key := range []string{"paths", "staged_only", "folder", "repo_path"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatGitPush(ctx *formatContext) (title, detail string) {
	remote, _ := ctx.rawStr("remote")
	branch, _ := ctx.rawStr("branch")
	switch {
	case remote != "" && branch != "":
		title = fmt.Sprintf("Push %s to %s?", escape(branch), escape(remote))
	case branch != "":
		title = "Push branch " + escape(branch) + "?"
	case remote != "":
		title = "Push to " + escape(remote) + "?"
	default:
		title = "Push Git commits?"
	}
	var lines []string
	if remote != "" {
		lines = append(lines, "remote: "+escape(remote))
	}
	if branch != "" {
		lines = append(lines, "branch: "+escape(branch))
	}
	for _, key := range []string{"set_upstream", "folder", "repo_path"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatSkillRunScript(ctx *formatContext) (title, detail string) {
	skillID, _ := ctx.rawStr("skill_id")
	script, _ := ctx.rawStr("script")
	switch {
	case skillID != "" && script != "":
		title = fmt.Sprintf("Run %s script %s?", escape(skillID), escape(shortPath(script)))
	case script != "":
		title = "Run skill script " + escape(shortPath(script)) + "?"
	default:
		title = "Run a skill script?"
	}
	var lines []string
	if skillID != "" {
		lines = append(lines, "skill_id: "+escape(skillID))
	}
	if script != "" {
		lines = append(lines, "script: "+escape(script))
	}
	for _, key := range []string{"args", "cwd", "stdin"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatOutboundCall(ctx *formatContext) (title, detail string) {
	callee, _ := ctx.rawStr("callee_name")
	number, _ := ctx.rawStr("callee_number_e164")
	who := cmp.Or(callee, number)
	if who != "" {
		title = "Call " + escape(who) + "?"
	} else {
		title = "Place an outbound phone call?"
	}
	var lines []string
	if callee != "" {
		lines = append(lines, "callee_name: "+escape(callee))
	}
	if number != "" {
		lines = append(lines, "callee_number_e164: "+escape(number))
	}
	for _, key := range []string{"purpose", "max_duration_seconds", "recording_mode", "voicemail_policy", "allowed_commitments", "forbidden_actions", "shareable_owner_facts"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatNodeMessageSend(ctx *formatContext) (title, detail string) {
	recipient, _ := ctx.rawStr("recipient")
	if recipient != "" {
		title = "Send a message to " + escape(recipient) + "?"
	} else {
		title = "Send a message from your device?"
	}
	var lines []string
	if recipient != "" {
		lines = append(lines, "recipient: "+escape(recipient))
	}
	for _, key := range []string{"text", "device_id"} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatHomeActuate(critical bool) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		entity, _ := ctx.rawStr("entity_id")
		service, _ := ctx.rawStr("service")
		verb := "Control"
		if critical {
			verb = "Run security action on"
		}
		switch {
		case service != "" && entity != "":
			title = fmt.Sprintf("%s %s (%s)?", verb, escape(entity), escape(service))
		case entity != "":
			title = fmt.Sprintf("%s %s?", verb, escape(entity))
		default:
			if critical {
				title = "Run a smart-home security action?"
			} else {
				title = "Control a smart-home device?"
			}
		}
		var lines []string
		if entity != "" {
			lines = append(lines, "entity_id: "+escape(entity))
		}
		if service != "" {
			lines = append(lines, "service: "+escape(service))
		}
		for _, key := range []string{"domain", "data"} {
			if val, ok := ctx.val(key); ok {
				lines = append(lines, key+": "+val)
			}
		}
		return title, strings.Join(lines, "\n")
	}
}

func formatAmbientActuate(critical bool) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		actuator, _ := ctx.rawStr("actuator_id")
		action, _ := ctx.rawStr("action")
		prefix := "Trigger actuator"
		if critical {
			prefix = "Trigger critical actuator"
		}
		switch {
		case action != "" && actuator != "":
			title = fmt.Sprintf("%s %s (%s)?", prefix, escape(actuator), escape(action))
		case actuator != "":
			title = fmt.Sprintf("%s %s?", prefix, escape(actuator))
		default:
			title = prefix + "?"
		}
		var lines []string
		if actuator != "" {
			lines = append(lines, "actuator_id: "+escape(actuator))
		}
		if action != "" {
			lines = append(lines, "action: "+escape(action))
		}
		for _, key := range []string{"node_id", "params", "preconditions"} {
			if val, ok := ctx.val(key); ok {
				lines = append(lines, key+": "+val)
			}
		}
		return title, strings.Join(lines, "\n")
	}
}

func formatPurchasesPrepare(ctx *formatContext) (title, detail string) {
	merchant, _ := ctx.rawStr("merchant_name")
	domain, _ := ctx.rawStr("merchant_domain")
	who := cmp.Or(merchant, domain)
	if who != "" {
		title = "Prepare a purchase at " + escape(who) + "?"
	} else {
		title = "Prepare a purchase?"
	}
	var lines []string
	if merchant != "" {
		lines = append(lines, "merchant_name: "+escape(merchant))
	}
	if domain != "" {
		lines = append(lines, "merchant_domain: "+escape(domain))
	}
	for _, key := range []string{
		"total_minor", "currency", "subtotal_minor", "tax_minor", "shipping_minor", "fees_minor",
		"line_items", "checkout_url", "shipping_address_summary", "estimated_delivery",
		"return_policy_summary", "merchant_mcc", "tolerance_bps", "goal_id",
	} {
		if val, ok := ctx.val(key); ok {
			lines = append(lines, key+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatDesktopAction(titleText string, keys ...string) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		kind, hasKind := ctx.rawStr("action_kind")
		if hasKind && kind != "" {
			title = fmt.Sprintf("%s (%s)?", titleText, escape(kind))
		} else {
			title = titleText + "?"
		}
		var lines []string
		if hasKind && kind != "" {
			lines = append(lines, "action_kind: "+escape(kind))
		}
		for _, key := range keys {
			if key == "action_kind" {
				continue
			}
			if val, ok := ctx.val(key); ok {
				lines = append(lines, key+": "+val)
			}
		}
		return title, strings.Join(lines, "\n")
	}
}

func formatProfileSet(ctx *formatContext) (title, detail string) {
	key, _ := ctx.rawStr("key")
	if key != "" {
		title = "Save profile fact " + escape(key) + "?"
	} else {
		title = "Save a profile fact?"
	}
	var lines []string
	if key != "" {
		lines = append(lines, "key: "+escape(key))
	}
	for _, field := range []string{"value", "category", "entities", "valid_from", "valid_until"} {
		if val, ok := ctx.val(field); ok {
			lines = append(lines, field+": "+val)
		}
	}
	return title, strings.Join(lines, "\n")
}

func formatCountedOrSingle(verb, idKey string, keys ...string) entryFunc {
	return func(ctx *formatContext) (title, detail string) {
		raw, ok := ctx.rawStr(idKey)
		escapedRaw := escape(raw)
		if ok && escapedRaw != "" {
			shortVal, _ := capRunes(escapedRaw, 64)
			title = verb + " " + shortVal + "?"
		} else {
			title = verb + "?"
		}
		var lines []string
		if ok {
			lines = append(lines, idKey+": "+escapedRaw)
		}
		for _, key := range keys {
			if key == idKey {
				continue
			}
			if val, exists := ctx.val(key); exists {
				lines = append(lines, key+": "+val)
			}
		}
		return title, strings.Join(lines, "\n")
	}
}

var builtinEntries = map[string]entryFunc{
	"a2a_delegate":                  simpleEntry("Delegate task to peer", "peer", "input", "idempotency_key"),
	"aura_ambient_actuate":          formatAmbientActuate(false),
	"aura_ambient_actuate_critical": formatAmbientActuate(true),
	"aura_attachments_send":         simpleEntry("Send attachment", "filename", "path", "artifact_id", "caption", "content", "media_type", "session_id"),
	"aura_automation_starts_set":    simpleEntry("Update automation starts", "id", "version", "starts"),
	"aura_broadcast_notify":         simpleEntry("Send notification", "message", "priority"),
	"aura_browser_close":            fixedEntry("Close the browser?"),
	"aura_canvas_dismiss":           simpleEntry("Dismiss canvas panel", "panel_id"),
	"aura_canvas_present":           simpleEntry("Show canvas panel", "title", "subtitle", "kind", "panel_id", "session_id", "status", "pinned", "components"),
	"aura_canvas_present_a2ui":      simpleEntry("Show interactive canvas panel", "title", "subtitle", "kind", "panel_id", "session_id", "status", "pinned", "blueprint"),
	"aura_canvas_present_mcp_app":   simpleEntry("Show MCP app panel", "title", "mcp_server", "resource_uri", "subtitle", "panel_id", "session_id", "status", "pinned"),
	"aura_canvas_update":            simpleEntry("Update canvas panel", "panel_id", "title", "subtitle", "status", "pinned", "components", "checklist_updates"),
	"aura_views_commit_refresh":     simpleEntry("Commit refreshed saved view data", "view_id", "blueprint", "summary", "unchanged"),
	"aura_center_cancel":            simpleEntry("Cancel Command Center run", "run_id", "worker"),
	"aura_children_cancel":          simpleEntry("Cancel worker task", "id"),
	"aura_children_discard":         simpleEntry("Discard worker worktree", "id", "force"),
	"aura_children_merge":           simpleEntry("Merge worker changes", "id", "strategy", "commit_message", "cleanup"),
	"aura_cron_add":                 simpleEntry("Create scheduled task", "name", "schedule", "when", "timezone", "prompt", "workflow", "trigger", "context", "access", "tell", "places", "grace", "input", "overlap"),
	"aura_cron_delete":              simpleEntry("Delete scheduled task", "id", "undo"),
	"aura_cron_pause":               simpleEntry("Pause scheduled task", "id"),
	"aura_cron_resume":              simpleEntry("Resume scheduled task", "id"),
	"aura_cron_run_now":             simpleEntry("Run scheduled task now", "id"),
	"aura_cron_update":              simpleEntry("Update scheduled task", "id", "version", "name", "when", "schedule", "timezone", "prompt", "access", "tell", "places", "max_cost_micros", "overlap", "grace"),
	"aura_desktop_act_batch":        simpleEntry("Run desktop action batch", "expected_app_id", "session_id", "expected_snapshot_hash", "steps"),
	"aura_desktop_commit":           formatDesktopAction("Commit desktop action", "session_id", "node_ref_id", "key_combo", "x", "y"),
	"aura_desktop_navigate":         formatDesktopAction("Navigate desktop", "session_id", "node_ref_id", "key_combo", "scroll_delta_x", "scroll_delta_y", "x", "y"),
	"aura_desktop_session_start":    simpleEntry("Start desktop control session", "target", "device_id", "mode", "resolution", "talk_session_id"),
	"aura_desktop_session_stop":     simpleEntry("Stop desktop control session", "session_id"),
	"aura_desktop_type":             simpleEntry("Type text on desktop", "text", "node_ref_id", "session_id"),
	"aura_desktop_type_secret":      simpleEntry("Type a secret on desktop", "secret_ref", "node_ref_id", "session_id"),
	"aura_evals_activate":           simpleEntry("Activate evaluation", "id"),
	"aura_evals_propose":            simpleEntry("Propose evaluation", "title", "slug", "kind", "agent_id", "capability_group", "limitation_id", "spec"),
	"aura_evals_retire":             simpleEntry("Retire evaluation", "id", "reason"),
	"aura_evals_run":                simpleEntry("Run evaluation", "label", "agent_id", "capability_group", "case", "mode", "budget_micros"),
	"aura_evals_update":             simpleEntry("Update evaluation", "id", "title", "reason", "spec"),
	"aura_exec_jobs_stop":           simpleEntry("Stop background command", "id"),
	"aura_goals_approve":            simpleEntry("Approve goal", "id", "revision", "digest"),
	"aura_goals_cancel":             simpleEntry("Cancel goal", "id", "reason"),
	"aura_goals_create":             simpleEntry("Create goal", "title", "intent", "deadline", "budget_usd", "constraints", "dependencies", "lead_time", "resource_keys"),
	"aura_goals_edit":               simpleEntry("Edit goal", "id", "title", "intent", "deadline", "clear_deadline", "budget_usd", "constraints", "dependencies", "lead_time", "resource_keys", "when"),
	"aura_goals_pause":              simpleEntry("Pause goal", "id", "reason"),
	"aura_goals_plan":               simpleEntry("Save goal plan", "id", "summary", "deadline", "steps", "allowed_domains", "allowed_recipients", "allowed_tools", "max_budget_usd", "max_runs", "max_steps_per_run", "watchers", "workflows"),
	"aura_goals_resume":             simpleEntry("Resume goal", "id"),
	"aura_home_actuate":             formatHomeActuate(false),
	"aura_home_security_actuate":    formatHomeActuate(true),
	"aura_images_edit":              simpleEntry("Edit image", "prompt", "source_artifact_id", "mask_artifact_id", "reference_artifact_ids", "negative_prompt", "size", "quality", "background", "count", "route", "seed", "session_id"),
	"aura_images_generate":          simpleEntry("Generate image", "prompt", "negative_prompt", "aspect_ratio", "size", "style", "quality", "background", "count", "reference_artifact_ids", "route", "seed", "session_id"),
	"aura_kb_add":                   simpleEntry("Add to knowledge base", "source", "collection"),
	"aura_kb_embed":                 simpleEntry("Enable embeddings for knowledge collection", "collection"),
	"aura_kb_folder_sync":           simpleEntry("Sync knowledge folder", "collection", "folder_id"),
	"aura_kb_refresh":               simpleEntry("Refresh knowledge source", "source", "collection"),
	"aura_kb_remove":                simpleEntry("Remove from knowledge base", "source", "collection"),
	"aura_kb_unembed":               simpleEntry("Disable embeddings for knowledge collection", "collection"),
	"aura_limitations_report":       simpleEntry("Record limitation", "summary", "topic", "category", "capability_group", "severity", "detail"),
	"aura_mcp_trust_approve":        simpleEntry("Trust MCP server", "server"),
	"aura_mcp_trust_revoke":         simpleEntry("Revoke trust for MCP server", "server"),
	"aura_meetings_followup_send":   simpleEntry("Send meeting follow-up", "meeting_id", "draft_id", "approval_token_id"),
	"aura_memory_forget":            simpleEntry("Forget memories matching", "query", "id", "session", "limit"),
	"aura_memory_purge":             fixedEntry("Purge stored memories?", "limit"),
	"aura_models_circuit_reset":     simpleEntry("Reset model circuit breaker", "definition_id"),
	"aura_nodes_calendar_write":     simpleEntry("Update calendar event", "title", "mode", "start_at", "end_at", "location", "notes", "calendar_id", "event_id", "device_id"),
	"aura_nodes_command":            simpleEntry("Run device command", "action", "device_id", "desktop_action_id", "params"),
	"aura_nodes_delete":             simpleEntry("Delete item on device", "kind", "item_id", "device_id"),
	"aura_nodes_message_send":       formatNodeMessageSend,
	"aura_persona_eval":             simpleEntry("Evaluate persona", "id", "behavior"),
	"aura_plugin_approve":           simpleEntry("Approve plugin", "id", "digest"),
	"aura_plugin_disable":           simpleEntry("Disable plugin", "id"),
	"aura_plugin_install":           simpleEntry("Install plugin from", "path"),
	"aura_plugin_remove":            simpleEntry("Remove plugin", "id"),
	"aura_proactive_budget":         fixedEntry("Update proactive spending limits?", "daily_micros", "monthly_micros"),
	"aura_proactive_configure":      fixedEntry("Update proactive check settings?", "enabled", "destination", "sources", "brief_topics", "morning_brief", "evening_brief", "interval_seconds", "timezone", "urgent_rules"),
	"aura_proactive_run":            simpleEntry("Run proactive check", "kind"),
	"aura_proactive_suppress":       simpleEntry("Suppress proactive alert", "pattern", "action", "category", "id", "match_type", "reason", "source"),
	"aura_proactive_trigger_add":    simpleEntry("Add proactive trigger", "name", "kind", "source", "condition", "priority", "schedule_expr", "fire_at", "expires_at", "cooldown_seconds"),
	"aura_proactive_trigger_update": simpleEntry("Update proactive trigger", "id", "name", "action", "condition", "priority", "schedule_expr", "expires_at", "cooldown_seconds"),
	"aura_profile_accept":           simpleEntry("Accept profile fact", "id", "supersede"),
	"aura_profile_date":             simpleEntry("Update profile fact dates", "id", "valid_from", "valid_until", "clear_valid_from", "clear_valid_until", "supersede"),
	"aura_profile_forget":           simpleEntry("Forget profile facts", "key", "category", "entity", "topic", "id", "ids"),
	"aura_profile_reject":           formatCountedOrSingle("Reject profile suggestion", "id", "ids"),
	"aura_profile_set":              formatProfileSet,
	"aura_purchases_checkout":       simpleEntry("Pay for order", "order_id", "order_digest"),
	"aura_purchases_dispute_draft":  simpleEntry("Draft purchase dispute for order", "order_id", "kind", "reason", "evidence"),
	"aura_purchases_dispute_submit": simpleEntry("Submit purchase dispute", "dispute_id"),
	"aura_purchases_prepare":        formatPurchasesPrepare,
	"aura_reminder_add":             simpleEntry("Set reminder", "text", "when", "title", "timezone", "ring", "private"),
	"aura_reviewer_rule_add":        simpleEntry("Add reviewer rule", "name", "effect", "description", "scope", "limits"),
	"aura_reviewer_rule_delete":     simpleEntry("Delete reviewer rule", "id"),
	"aura_reviewer_rule_update":     simpleEntry("Update reviewer rule", "id", "name", "effect", "enabled", "description", "scope", "limits"),
	"aura_sessions_compact":         simpleEntry("Compact conversation", "session", "keep_recent_turns"),
	"aura_skills_accept":            simpleEntry("Approve skill", "id", "grant", "digest"),
	"aura_skills_create":            simpleEntry("Create skill", "name", "description", "instructions", "compatibility", "license", "requested_capabilities", "references", "scripts"),
	"aura_skills_disable":           simpleEntry("Disable skill", "id"),
	"aura_skills_reject":            simpleEntry("Reject skill", "id", "reason"),
	"aura_staff_answer":             simpleEntry("Answer specialist question", "token_id", "answer"),
	"aura_staff_cancel":             simpleEntry("Cancel team work", "group_id", "child_id", "all"),
	"aura_staff_delegate":           simpleEntry("Delegate task to specialist", "title", "agent_id", "task", "tasks", "check", "background", "workspace_mode", "repo_path", "base_ref", "budget_tokens", "timeout_seconds", "routing_tags", "tools"),
	"aura_staff_finish":             simpleEntry("Finish team work group", "group_id"),
	"aura_staff_message":            simpleEntry("Send message to specialist", "child_id", "message", "interrupt", "background", "additional_tokens", "timeout_seconds"),
	"aura_staff_retry":              simpleEntry("Retry team work tasks", "group_id", "positions"),
	"aura_sync_run":                 fixedEntry("Sync with paired devices now?"),
	"aura_telephony_call_outbound":  formatOutboundCall,
	"aura_telephony_call_owner":     simpleEntry("Call you", "reason", "urgent"),
	"aura_usage_reconcile":          fixedEntry("Reconcile usage records?"),
	"aura_voice_configure":          fixedEntry("Update voice settings?", "reply_mode", "scope", "stt_language", "tts_voice"),
	"aura_voice_speak":              simpleEntry("Speak text aloud", "text", "voice", "provider", "format"),
	"aura_voice_transcribe":         simpleEntry("Transcribe audio", "source", "language", "provider"),
	"aura_workflow_propose":         fixedEntry("Propose a new workflow?", "spec"),
	"aura_workflow_save_routine":    simpleEntry("Save workflow as routine", "name", "run_id"),
	"browser_click":                 formatBrowserAction("Click", "selector"),
	"browser_fill":                  formatBrowserAction("Fill a field", "selector", "value"),
	"browser_navigate":              formatBrowserAction("Open page", "wait_until", "fresh_context"),
	"browser_screenshot":            fixedEntry("Take a browser screenshot?", "selector", "full_page"),
	"cc_spawn_worker":               simpleEntry("Start Command Center worker", "worker_name", "agent_id", "run_id", "task", "workspace_mode", "repo_path", "base_ref", "budget_tokens", "timeout_seconds", "tools"),
	"code_execute":                  formatCodeExecute,
	"code_mode_run":                 fixedEntry("Run batch script?", "script", "timeout_seconds"),
	"delete_file":                   formatDeleteFile,
	"edit_file":                     formatEditFile,
	"email_send":                    formatEmailSend,
	"exec":                          formatExec,
	"git_branch":                    formatGitBranch,
	"git_commit":                    formatGitCommit,
	"git_push":                      formatGitPush,
	"handoff_to_owner":              simpleEntry("Hand off conversation to you", "reason"),
	"message_child":                 simpleEntry("Send message to worker", "child_id", "message", "interrupt", "background", "additional_tokens", "additional_cost", "timeout_seconds", "idempotency_key"),
	"move_file":                     formatMoveFile,
	"multi_edit":                    formatMultiEdit,
	"skill_run_script":              formatSkillRunScript,
	"spawn_child":                   simpleEntry("Start background worker", "agent_id", "task", "background", "workspace_mode", "repo_path", "base_ref", "budget_tokens", "budget_cost", "budget_tools", "timeout_seconds", "tools", "references", "idempotency_key"),
	"web_fetch":                     formatWebFetch,
	"web_search":                    formatWebSearch,
	"workflow_cancel":               simpleEntry("Cancel workflow run", "run_id"),
	"workflow_start":                simpleEntry("Start workflow", "id", "objective"),
	"write_file":                    formatWriteFile,
}
