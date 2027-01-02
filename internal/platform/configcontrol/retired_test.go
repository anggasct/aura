package configcontrol

import (
	"slices"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
)

func TestRetiredNamesNeverWidenAPersona(t *testing.T) {
	persona := func(fields map[string]any) map[string]any {
		return map[string]any{"agents": map[string]any{"definitions": []any{fields}}}
	}
	onlyRetired := []any{"cc_start_run", "aura_center_status"}
	readOnly := make([]any, 0)
	for _, name := range auraagent.MainReadOnlyTools() {
		readOnly = append(readOnly, name)
	}
	cases := []struct {
		name        string
		in          map[string]any
		wantTools   []any
		wantPolicy  any
		wantEnabled any
		wantEffects []string
	}{
		{name: "nothing retired", in: map[string]any{"id": "writer", "tools": []any{"read_file"}}, wantTools: []any{"read_file"}},
		{name: "an empty list stays as it was", in: map[string]any{"id": "writer", "tools": []any{}}, wantTools: []any{}},
		{name: "other tools remain", in: map[string]any{"id": "writer", "tools": []any{"read_file", "cc_read_board"}}, wantTools: []any{"read_file"}, wantEffects: []string{retiredEffectIgnored}},
		{name: "an own persona with nothing left is switched off", in: map[string]any{"id": "writer", "enabled": true, "tools": onlyRetired}, wantTools: []any{}, wantPolicy: auraagent.ToolsPolicyNone, wantEnabled: false, wantEffects: []string{retiredEffectSwitchedOff}},
		{name: "General with nothing left is switched off", in: map[string]any{"id": auraagent.GeneralID, "tools": onlyRetired}, wantTools: []any{}, wantPolicy: auraagent.ToolsPolicyNone, wantEnabled: false, wantEffects: []string{retiredEffectSwitchedOff}},
		{name: "main keeps the read-only tools", in: map[string]any{"id": auraagent.DefaultID, "tools": onlyRetired}, wantTools: readOnly, wantPolicy: auraagent.ToolsPolicyListed, wantEffects: []string{retiredEffectReadOnly}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found := StripDeprecatedConfigFields(persona(tc.in))
			effects := make([]string, 0, len(found))
			for _, r := range found {
				effects = append(effects, r.Effect)
			}
			if !slices.Equal(effects, tc.wantEffects) {
				t.Errorf("effects = %v, want %v", effects, tc.wantEffects)
			}
			if got, _ := tc.in["tools"].([]any); !slices.Equal(got, tc.wantTools) {
				t.Errorf("tools = %v, want %v", got, tc.wantTools)
			}
			if tc.in["tools_policy"] != tc.wantPolicy {
				t.Errorf("tools_policy = %v, want %v", tc.in["tools_policy"], tc.wantPolicy)
			}
			if tc.in["enabled"] != tc.wantEnabled {
				t.Errorf("enabled = %v, want %v", tc.in["enabled"], tc.wantEnabled)
			}
		})
	}
}

func TestRetiredNamesAreDroppedEverywhere(t *testing.T) {
	root := map[string]any{
		"command_center": map[string]any{"enabled": true},
		"models":         map[string]any{"adaptive": map[string]any{"force_deep_tools": []any{"exec", "cc_start_run"}}},
		"mcp_server":     map[string]any{"allow_operations": []any{"memory.search", "center.status"}},
		"agents": map[string]any{"definitions": []any{map[string]any{
			"id":              "sales",
			"core_tools":      []any{"cc_post_message"},
			"principal_tools": []any{"cc_read_board", "web_search"},
			"public_tools":    []any{"cc_read_board"},
			"messages":        map[string]any{"command_summary_center": "x", "welcome": "hi"},
		}}},
	}
	found := StripDeprecatedConfigFields(root)
	paths := make([]string, 0, len(found))
	for _, r := range found {
		paths = append(paths, r.Path)
	}
	want := []string{
		"command_center", "models.adaptive.force_deep_tools", "mcp_server.allow_operations", "agents.definitions[0].core_tools",
		"agents.definitions[0].principal_tools", "agents.definitions[0].public_tools", "agents.definitions[0].messages",
	}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	if again := StripDeprecatedConfigFields(root); len(again) != 0 {
		t.Fatalf("a second read still finds %+v", again)
	}
}
