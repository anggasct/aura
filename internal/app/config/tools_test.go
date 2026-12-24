package config

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
)

func execLinuxOptions(t *testing.T) LoadOptions {
	t.Helper()
	build, err := capability.NewBuild(string(capability.ProfileExecLinux), nil, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	return LoadOptions{Build: build, Registry: capability.EmptyRegistry()}
}

func TestMinimalConfigLoadsWithoutExplicitToolsSection(t *testing.T) {
	res, err := LoadWithOptions(writeTempConfig(t, "version: 1\n"), execLinuxOptions(t))
	if err != nil {
		t.Fatalf("LoadWithOptions error = %v", err)
	}
	if res.Config.Tools != nil {
		t.Fatalf("Tools = %+v, want nil when omitted from file", res.Config.Tools)
	}
}

func TestToolConfigAppliesDefaultsAndEnvironmentOverrides(t *testing.T) {
	t.Setenv("AURA_TOOLS_MAX_INLINE_RESULT_BYTES", "8192")
	t.Setenv("AURA_TOOLS_WEB_SEARCH_MAX_RESULTS", "3")
	result, err := LoadWithOptions(writeTempConfig(t, "version: 1\ntools: {}\nskills:\n  roots: [/srv/aura/skills]\ncontext:\n  recent_complete_turns: 5\nprofile: {}\nchildren:\n  recovery: interrupt\nvision: {}\n"), execLinuxOptions(t))
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if result.Config.Tools == nil {
		t.Fatal("Tools = nil")
	}
	if result.Config.Tools.MaxInlineResultBytes != 8192 || result.Config.Tools.WebSearch.MaxResults != 3 {
		t.Fatalf("Tools = %+v", result.Config.Tools)
	}
	if result.Config.Tools.Fetch.MaxDecodedBytes <= 0 || result.Config.Tools.Exec.Timeout <= 0 {
		t.Fatalf("tool defaults were not applied: %+v", result.Config.Tools)
	}
}

func TestBuiltinToolDefinitionsAllHaveDescriptions(t *testing.T) {
	defs := BuiltinToolDefinitions()
	if len(defs) == 0 {
		t.Fatal("BuiltinToolDefinitions() returned empty slice")
	}
	for i := range defs {
		if strings.TrimSpace(defs[i].Description) == "" {
			t.Errorf("builtin tool %q has empty Description", defs[i].Name)
		}
	}
}

func TestDeferredDiscoveryConfigDecodeAndValidation(t *testing.T) {
	t.Run("decodes tools deferred discovery and persona core_tools from YAML", func(t *testing.T) {
		yamlDoc := strings.Join([]string{
			"version: 1",
			"tools:",
			"  deferred_discovery: false",
			"  deferred_threshold: 40",
			"  max_hydrated_per_turn: 20",
			"  auto_hydrate_limit: 4",
			"agents:",
			"  definitions:",
			"    - id: main",
			"      core_tools: [read_file, write_file, exec, aura_memory_search]",
			"skills:",
			"  roots: [/srv/aura/skills]",
			"context:",
			"  recent_complete_turns: 5",
			"profile: {}",
			"children:",
			"  recovery: interrupt",
			"vision: {}",
			"",
		}, "\n")
		res, err := LoadWithOptions(writeTempConfig(t, yamlDoc), execLinuxOptions(t))
		if err != nil {
			t.Fatalf("LoadWithOptions: %v", err)
		}
		if res.Config.Tools.DeferredDiscovery {
			t.Fatal("DeferredDiscovery = true, want false")
		}
		if res.Config.Tools.DeferredThreshold != 40 || res.Config.Tools.MaxHydratedPerTurn != 20 || res.Config.Tools.AutoHydrateLimit != 4 {
			t.Fatalf("Tools deferred config = %+v", res.Config.Tools)
		}
		if res.Config.Agents == nil || len(res.Config.Agents.Definitions) != 1 || len(res.Config.Agents.Definitions[0].CoreTools) != 4 {
			t.Fatalf("Agents CoreTools = %+v", res.Config.Agents)
		}
	})

	t.Run("Tools.Validate rejects invalid deferred discovery bounds", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*Tools)
			want   string
		}{
			{name: "threshold below min", mutate: func(c *Tools) { c.DeferredThreshold = 0 }, want: "deferred_threshold"},
			{name: "threshold above max", mutate: func(c *Tools) { c.DeferredThreshold = MaxDeferredThreshold + 1 }, want: "deferred_threshold"},
			{name: "max hydrated below min", mutate: func(c *Tools) { c.MaxHydratedPerTurn = 0 }, want: "max_hydrated_per_turn"},
			{name: "max hydrated above max", mutate: func(c *Tools) { c.MaxHydratedPerTurn = MaxMaxHydratedPerTurn + 1 }, want: "max_hydrated_per_turn"},
			{name: "auto hydrate negative", mutate: func(c *Tools) { c.AutoHydrateLimit = -1 }, want: "auto_hydrate_limit"},
			{name: "auto hydrate above max", mutate: func(c *Tools) { c.AutoHydrateLimit = MaxAutoHydrateLimit + 1 }, want: "auto_hydrate_limit"},
			{name: "auto hydrate exceeds max hydrated", mutate: func(c *Tools) { c.MaxHydratedPerTurn = 3; c.AutoHydrateLimit = 4 }, want: "auto_hydrate_limit"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := DefaultTools()
				tc.mutate(cfg)
				err := cfg.Validate()
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Validate() = %v, want error mentioning %q", err, tc.want)
				}
			})
		}
	})
}

func TestToolsWorkspaceKeyRejected(t *testing.T) {
	_, err := LoadWithOptions(writeTempConfig(t, "version: 1\ntools:\n  workspace: /srv/aura/workspace\nskills:\n  roots: [/srv/aura/skills]\ncontext:\n  recent_complete_turns: 5\nprofile: {}\nchildren:\n  recovery: interrupt\nvision: {}\n"), execLinuxOptions(t))
	if err == nil || !strings.Contains(err.Error(), "tools.workspace") || !strings.Contains(err.Error(), "config_unknown_key") {
		t.Fatalf("LoadWithOptions error = %v, want config_unknown_key for tools.workspace", err)
	}
}
