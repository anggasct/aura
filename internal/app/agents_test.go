package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
)

func writeAgentsConfig(t *testing.T, agentsSection string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	base := `version: 1
models:
  definitions:
    primary:
      protocol: openai_chat_compat
      model: test-model
      api_key_ref: env://AURA_TEST_MODEL_KEY
      capabilities:
        streaming: true
        tools: true
        context_tokens: 200000
        tokenizer: anthropic
`
	if agentsSection != "" {
		base += agentsSection
	}
	if err := os.WriteFile(path, []byte(base), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func runAgentsCommand(t *testing.T, gf *GlobalFlags, args ...string) (string, error) {
	t.Helper()
	cmd := newAgentsCmd(gf)
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestAgentsListPrintsRegisteredDefinitions(t *testing.T) {
	gf := &GlobalFlags{ConfigPath: writeAgentsConfig(t, "")}
	out, err := runAgentsCommand(t, gf, "list")
	if err != nil {
		t.Fatalf("agents list: %v", err)
	}
	for _, want := range []string{"ROUTING_TAGS", "main", "engineer", "reviewer", "researcher"} {
		if !strings.Contains(out, want) {
			t.Errorf("agents list output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "repository.write") || !strings.Contains(out, "web.search") {
		t.Errorf("agents list output lacks routing tags:\n%s", out)
	}
}

func TestAgentsShowPrintsOneDefinition(t *testing.T) {
	gf := &GlobalFlags{ConfigPath: writeAgentsConfig(t, "")}
	out, err := runAgentsCommand(t, gf, "show", "engineer")
	if err != nil {
		t.Fatalf("agents show: %v", err)
	}
	for _, want := range []string{"id: engineer", "instructions:", "model_route: primary", "routing_tags:", "repository.read"} {
		if !strings.Contains(out, want) {
			t.Errorf("agents show output lacks %q:\n%s", want, out)
		}
	}
}

func TestAgentsShowUnknownIDFailsWithStableError(t *testing.T) {
	gf := &GlobalFlags{ConfigPath: writeAgentsConfig(t, "")}
	_, err := runAgentsCommand(t, gf, "show", "nonexistent")
	if err == nil {
		t.Fatal("agents show accepted an unknown id")
	}
	code, ok := fault.CodeOf[auraagent.ErrorCode](err)
	if !ok || code != auraagent.ErrorCodeNotFound {
		t.Fatalf("error = %v, want agent_not_found", err)
	}
}

func TestAgentsListReflectsConfigOverride(t *testing.T) {
	agents := `
agents:
  definitions:
    - id: engineer
      instructions: "Custom engineer instructions"
      routing_tags: [repository.read]
      model_route: primary
`
	gf := &GlobalFlags{ConfigPath: writeAgentsConfig(t, agents)}
	out, err := runAgentsCommand(t, gf, "list")
	if err != nil {
		t.Fatalf("agents list: %v", err)
	}
	if strings.Count(out, "engineer\n") != 1 && !strings.Contains(out, "engineer\trepository.read") {
		t.Errorf("override did not replace the builtin entry:\n%s", out)
	}
	if strings.Contains(out, "shell.execute") {
		t.Errorf("overridden engineer still declares dropped routing tags:\n%s", out)
	}
}

func TestInvalidAgentConfigFailsCommandsAtStartup(t *testing.T) {
	agents := `
agents:
  definitions:
    - id: broken
      description: broken
      instructions: x
      routing_tags: [kernel.root]
`
	gf := &GlobalFlags{ConfigPath: writeAgentsConfig(t, agents)}
	_, err := runAgentsCommand(t, gf, "list")
	if !fault.HasCode(err, auraagent.ErrorCodeUnknownRoutingTag) {
		t.Fatalf("agents list unknown routing tag err = %v, want %s", err, auraagent.ErrorCodeUnknownRoutingTag)
	}
	if _, err := appconfig.Load(gf.ConfigPath); err != nil {
		t.Logf("appconfig.Load: %v", err)
	}
}

func TestPersonasMayListTheGitHubPlugin(t *testing.T) {
	t.Parallel()
	persona := func(plugins, tools, principalTools, publicTools []string) []auraagent.Persona {
		return []auraagent.Persona{{
			ID: "ops", Description: "d", Instructions: "i", Audience: auraagent.AudienceTrusted,
			Plugins: plugins, Tools: tools, PrincipalTools: principalTools, PublicTools: publicTools,
		}}
	}
	cases := []struct {
		name        string
		definitions []auraagent.Persona
		code        auraagent.ErrorCode
	}{
		{"github plugin with trusted ceiling", persona([]string{"github"}, []string{"read_file"}, []string{"plugin_github_merge"}, nil), ""},
		{"legacy builtin github_merge rejected", persona(nil, []string{"read_file", "github_merge"}, []string{"github_merge"}, nil), auraagent.ErrorCodeUnknownTool},
		{"plugin tool in tools rejected", persona([]string{"github"}, []string{"plugin_github_merge"}, nil, nil), auraagent.ErrorCodeUnknownTool},
		{"plugin tool in public_tools rejected", persona([]string{"github"}, nil, nil, []string{"plugin_github_merge"}), auraagent.ErrorCodePersonaInvalid},
		{"plugin tool without plugin listed rejected", persona(nil, nil, []string{"plugin_github_merge"}, nil), auraagent.ErrorCodePersonaInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := appconfig.Default()
			cfg.Agents = &auraagent.Config{Definitions: tc.definitions}
			_, err := buildAgentRegistry(&cfg)
			if tc.code == "" {
				if err != nil {
					t.Fatalf("buildAgentRegistry: %v", err)
				}
				return
			}
			if !fault.HasCode(err, tc.code) {
				t.Fatalf("buildAgentRegistry error = %v, want %s", err, tc.code)
			}
		})
	}
}
