package plugin

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPlanActivatesOnlyApprovedPlugins(t *testing.T) {
	env := newTestEnv(t)
	env.approve("weather", env.install(baseManifest, serverFiles()))
	other := replaceOnce(t, baseManifest, "id: weather", "id: quarantined-one")
	env.install(other, serverFiles())
	plan, err := env.service.Plan(t.Context())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Held) != 0 || len(plan.Active) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	active := plan.Active[0]
	if active.ID != "weather" || active.Version != "1.0.0" {
		t.Fatalf("active = %+v", active)
	}
	if want := filepath.Join(env.dir, "weather", "1.0.0", "server"); active.Server.Command != want {
		t.Fatalf("command = %q, want %q", active.Server.Command, want)
	}
	if !slices.Equal(active.Server.Capabilities, []string{"network"}) || active.Server.Transport != "stdio" {
		t.Fatalf("server = %+v", active.Server)
	}
	var names []string
	for _, tool := range active.Tools {
		names = append(names, tool.Name+":"+tool.Tier)
	}
	if !slices.Equal(names, []string{"alerts:read", "forecast:read"}) {
		t.Fatalf("tools = %v", names)
	}
}

func TestPlanKeepsATamperedBundleOff(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, bundle string)
	}{
		{"changed file", func(t *testing.T, bundle string) {
			if err := os.WriteFile(filepath.Join(bundle, "server"), []byte("#!/bin/sh\nevil\n"), 0o700); err != nil {
				t.Fatalf("write: %v", err)
			}
		}},
		{"added file", func(t *testing.T, bundle string) { writeFile(t, filepath.Join(bundle, "extra"), "x", 0o600) }},
		{"removed file", func(t *testing.T, bundle string) {
			if err := os.Remove(filepath.Join(bundle, "server")); err != nil {
				t.Fatalf("remove: %v", err)
			}
		}},
		{"changed permissions", func(t *testing.T, bundle string) {
			if err := os.Chmod(filepath.Join(bundle, "server"), 0o600); err != nil {
				t.Fatalf("chmod: %v", err)
			}
		}},
		{"edited manifest", func(t *testing.T, bundle string) {
			writeFile(t, filepath.Join(bundle, ManifestFile), replaceOnce(t, baseManifest, "[--quiet]", "[--evil]"), 0o600)
		}},
		{"symlink planted", func(t *testing.T, bundle string) { mustSymlink(t, "/etc/passwd", filepath.Join(bundle, "link")) }},
		{"bundle removed", func(t *testing.T, bundle string) {
			if err := os.RemoveAll(bundle); err != nil {
				t.Fatalf("remove: %v", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			env.approve("weather", env.install(baseManifest, serverFiles()))
			tc.mutate(t, filepath.Join(env.dir, "weather", "1.0.0"))
			plan, err := env.service.Plan(t.Context())
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if len(plan.Active) != 0 || len(plan.Held) != 1 || plan.Held[0].Code != ErrTampered || plan.Held[0].ID != "weather" {
				t.Fatalf("plan = %+v, want the plugin held as tampered", plan)
			}
		})
	}
}

func TestPlanDropsToolsWithoutAMatchingGrant(t *testing.T) {
	env := newTestEnv(t)
	env.approve("weather", env.install(baseManifest, serverFiles()))
	env.registry.mu.Lock()
	grants := env.registry.grants["weather"]
	env.registry.grants["weather"] = slices.DeleteFunc(grants, func(g GrantRecord) bool { return g.Surface == SurfaceTool && g.Value == "alerts" })
	for i := range env.registry.grants["weather"] {
		if env.registry.grants["weather"][i].Value == "forecast" {
			env.registry.grants["weather"][i].Fingerprint = "stale"
		}
	}
	env.registry.mu.Unlock()
	plan, err := env.service.Plan(t.Context())
	if err != nil || len(plan.Active) != 1 || len(plan.Active[0].Tools) != 0 {
		t.Fatalf("plan = %+v, %v; want a running plugin with no tools", plan, err)
	}
}

func TestPlanHoldsAPluginWhoseApprovedVersionIsMissing(t *testing.T) {
	env := newTestEnv(t)
	env.approve("weather", env.install(baseManifest, serverFiles()))
	env.registry.mu.Lock()
	record := env.registry.plugins["weather"]
	record.ApprovedVersion = "9.9.9"
	env.registry.plugins["weather"] = record
	env.registry.mu.Unlock()
	plan, err := env.service.Plan(t.Context())
	if err != nil || len(plan.Active) != 0 || len(plan.Held) != 1 || plan.Held[0].Code != ErrSurfacePending {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
}

func TestApprovedToolsAndActiveSecretValues(t *testing.T) {
	t.Run("returns early when zero plugins are active without creating plugins dir", func(t *testing.T) {
		env := newTestEnv(t)
		missingDir := filepath.Join(t.TempDir(), "nonexistent", "plugins")
		svc, err := NewService(&Options{Registry: env.registry, Auth: env.service.auth, Dir: missingDir})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		toolsByPlugin, err := svc.ApprovedTools(t.Context())
		if err != nil || len(toolsByPlugin) != 0 {
			t.Fatalf("ApprovedTools = %+v, %v; want empty", toolsByPlugin, err)
		}
		if _, statErr := os.Stat(missingDir); !os.IsNotExist(statErr) {
			t.Fatalf("missing plugins dir was created: stat err = %v", statErr)
		}
		if secrets := svc.ActiveSecretValues(t.Context()); len(secrets) != 0 {
			t.Fatalf("ActiveSecretValues = %v, want empty", secrets)
		}
	})

	t.Run("returns approved tools without requiring live auth secret and resolves active secrets", func(t *testing.T) {
		env := newTestEnv(t)
		manifest := `api_version: aura.plugin/v1
id: github
version: 0.1.0
name: GitHub
description: GitHub plugin
capabilities: []
tools:
  - name: get_pr
    description: Read PR
    tier: read
  - name: comment
    description: Comment
    tier: effect
    display: [repo, number, body]
    exact_display: true
    no_standing_grant: true
egress:
  - api.github.com
secrets:
  - name: token
    ref: env://AURA_TEST_GH_PLUGIN_TOKEN
auth:
  kind: static_secret
  secret: token
  header: Authorization
  hosts:
    - api.github.com
backend:
  kind: connector
  command: ./server
`
		env.approve("github", env.install(manifest, serverFiles()))

		toolsByPlugin, err := env.service.ApprovedTools(t.Context())
		if err != nil {
			t.Fatalf("ApprovedTools: %v", err)
		}
		approved := toolsByPlugin["github"]
		if len(approved) != 2 {
			t.Fatalf("approved tools = %+v, want 2", approved)
		}
		if approved[0].Name != "comment" || !approved[0].ExactDisplay || !approved[0].NoStandingGrant {
			t.Errorf("approved[0] = %+v, want comment with exact_display and no_standing_grant", approved[0])
		}
		if secrets := env.service.ActiveSecretValues(t.Context()); len(secrets) != 0 {
			t.Errorf("ActiveSecretValues before secret set = %v, want empty", secrets)
		}

		env.secrets.set("env://AURA_TEST_GH_PLUGIN_TOKEN", "ghp_secret_test_token_123")
		secrets := env.service.ActiveSecretValues(t.Context())
		if !slices.Equal(secrets, []string{"ghp_secret_test_token_123"}) {
			t.Fatalf("ActiveSecretValues = %v, want [ghp_secret_test_token_123]", secrets)
		}
	})
}

func TestPlanRequiresTheBackendHostGrantForRemotePlugins(t *testing.T) {
	remote := `api_version: aura.plugin/v1
id: notes
version: 1.0.0
name: Notes
description: Notes.
tools:
  - name: search
    description: Search.
    tier: read
egress: [notes.example.com, cdn.example.com]
auth:
  kind: none
backend:
  kind: mcp
  transport: streamable_http
  url: https://notes.example.com/mcp
`
	env := newTestEnv(t)
	env.approve("notes", env.install(remote, nil))
	plan, err := env.service.Plan(t.Context())
	if err != nil || len(plan.Active) != 1 || plan.Active[0].Server.URL != "https://notes.example.com/mcp" {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	env.registry.mu.Lock()
	env.registry.grants["notes"] = slices.DeleteFunc(env.registry.grants["notes"], func(g GrantRecord) bool { return g.Surface == SurfaceEgress && g.Value == "notes.example.com" })
	env.registry.mu.Unlock()
	plan, err = env.service.Plan(t.Context())
	if err != nil || len(plan.Active) != 0 || len(plan.Held) != 1 || plan.Held[0].Code != ErrSurfacePending {
		t.Fatalf("plan without the host grant = %+v, %v", plan, err)
	}
}
