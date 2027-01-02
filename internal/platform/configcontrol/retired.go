package configcontrol

import (
	"fmt"
	"slices"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
)

// RetiredSetting is a stored setting that names something Aura no longer has. It
// is left out when the configuration is read, so it never stops a start.
type RetiredSetting struct {
	Path   string
	Names  []string
	Effect string
}

var retiredSections = []string{"command_center"}

var retiredToolNames = []string{
	"cc_start_run",
	"cc_spawn_worker",
	"cc_update_steps",
	"cc_verify_proposal",
	"cc_finish_run",
	"cc_post_message",
	"cc_read_board",
	"aura_center_status",
	"aura_center_log",
	"aura_center_steer",
	"aura_center_cancel",
}

var retiredOperations = []string{"center.status", "center.log", "center.steer", "center.cancel"}

var retiredPersonaMessages = []string{"command_summary_center"}

const (
	retiredEffectIgnored     = "ignored"
	retiredEffectSwitchedOff = "the persona has no tool left and is switched off"
	retiredEffectReadOnly    = "the persona has no tool left and keeps the read-only tools"
)

func stripRetiredSettings(root map[string]any) []RetiredSetting {
	var found []RetiredSetting
	for _, section := range retiredSections {
		if _, named := root[section]; named {
			delete(root, section)
			found = append(found, RetiredSetting{Path: section, Names: []string{section}, Effect: retiredEffectIgnored})
		}
	}
	if models, ok := root["models"].(map[string]any); ok {
		if adaptive, ok := models["adaptive"].(map[string]any); ok {
			if names := dropRetired(adaptive, "force_deep_tools", retiredToolNames); len(names) > 0 {
				found = append(found, RetiredSetting{Path: "models.adaptive.force_deep_tools", Names: names, Effect: retiredEffectIgnored})
			}
		}
	}
	if server, ok := root["mcp_server"].(map[string]any); ok {
		if names := dropRetired(server, "allow_operations", retiredOperations); len(names) > 0 {
			found = append(found, RetiredSetting{Path: "mcp_server.allow_operations", Names: names, Effect: retiredEffectIgnored})
		}
	}
	agents, ok := root["agents"].(map[string]any)
	if !ok {
		return found
	}
	definitions, ok := agents["definitions"].([]any)
	if !ok {
		return found
	}
	for i, raw := range definitions {
		if persona, ok := raw.(map[string]any); ok {
			found = append(found, stripRetiredFromPersona(persona, fmt.Sprintf("agents.definitions[%d]", i))...)
		}
	}
	return found
}

// stripRetiredFromPersona never widens what a persona may use. An empty tools list
// can mean every tool, so a list that held only retired names becomes an explicit
// one.
func stripRetiredFromPersona(persona map[string]any, path string) []RetiredSetting {
	var found []RetiredSetting
	if names := dropRetired(persona, "tools", retiredToolNames); len(names) > 0 {
		effect := retiredEffectIgnored
		if left, _ := persona["tools"].([]any); len(left) == 0 {
			if id, _ := persona["id"].(string); id == auraagent.DefaultID {
				effect = retiredEffectReadOnly
				persona["tools_policy"] = auraagent.ToolsPolicyListed
				readOnly := make([]any, 0, len(auraagent.MainReadOnlyTools()))
				for _, name := range auraagent.MainReadOnlyTools() {
					readOnly = append(readOnly, name)
				}
				persona["tools"] = readOnly
			} else {
				effect = retiredEffectSwitchedOff
				persona["tools_policy"] = auraagent.ToolsPolicyNone
				persona["enabled"] = false
			}
		}
		found = append(found, RetiredSetting{Path: path + ".tools", Names: names, Effect: effect})
	}
	for _, list := range []string{"core_tools", "principal_tools", "public_tools"} {
		if names := dropRetired(persona, list, retiredToolNames); len(names) > 0 {
			found = append(found, RetiredSetting{Path: path + "." + list, Names: names, Effect: retiredEffectIgnored})
		}
	}
	if messages, ok := persona["messages"].(map[string]any); ok {
		for _, key := range retiredPersonaMessages {
			if _, named := messages[key]; named {
				delete(messages, key)
				found = append(found, RetiredSetting{Path: path + ".messages", Names: []string{key}, Effect: retiredEffectIgnored})
			}
		}
	}
	return found
}

func dropRetired(parent map[string]any, key string, retired []string) []string {
	list, ok := parent[key].([]any)
	if !ok {
		return nil
	}
	var dropped []string
	kept := make([]any, 0, len(list))
	for _, item := range list {
		if name, isText := item.(string); isText && slices.Contains(retired, name) {
			if !slices.Contains(dropped, name) {
				dropped = append(dropped, name)
			}
			continue
		}
		kept = append(kept, item)
	}
	if len(dropped) > 0 {
		parent[key] = kept
	}
	return dropped
}
