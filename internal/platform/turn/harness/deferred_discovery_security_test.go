package harness

import (
	"encoding/json"
	"fmt"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func lastFunctionResponse(requests []*llm.LLMRequest, name string) (map[string]any, bool) {
	for i := len(requests) - 1; i >= 0; i-- {
		if requests[i] == nil {
			continue
		}
		for j := len(requests[i].Contents) - 1; j >= 0; j-- {
			c := requests[i].Contents[j]
			if c == nil {
				continue
			}
			for _, p := range c.Parts {
				if p != nil && p.FunctionResponse != nil && p.FunctionResponse.Name == name {
					return p.FunctionResponse.Response, true
				}
			}
		}
	}
	return nil, false
}

func TestToolSearchAuthorizationIsolation(t *testing.T) {
	t.Parallel()

	defs := []BuiltinToolDefinition{
		{Name: "read_file", Version: auratools.Version, Description: "Read file", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "web_search", Version: auratools.Version, Description: "Search the web", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "web_fetch", Version: auratools.Version, Description: "Fetch a web page", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_owner_vault_delete", Version: auratools.Version, Server: "owner", Description: "Owner-only vault delete", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskDestructive},
		{Name: "mcp_owner_vault_read", Version: auratools.Version, Server: "owner", Description: "Owner-only vault read", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
	}
	for i := range 6 {
		defs = append(defs, BuiltinToolDefinition{
			Name:        fmt.Sprintf("mcp_public_tool_%02d", i),
			Version:     auratools.Version,
			Server:      "public",
			Description: fmt.Sprintf("Public helper tool %02d", i),
			Schema:      json.RawMessage(`{"type":"object"}`),
			Risk:        auratools.RiskRead,
		})
	}

	t.Run("non-owner trusted principal cannot discover or hydrate owner-only tools", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-sec-trusted")

		builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
		model := &deferredCapturingModel{
			steps: []deferredScriptStep{
				{calls: []*llm.FunctionCall{{
					ID:   "s1",
					Name: auratools.ToolSearchToolName,
					Args: map[string]any{
						"query":   "vault owner",
						"hydrate": []any{"mcp_owner_vault_delete", "mcp_owner_vault_read"},
					},
				}}},
				{answer: "done"},
			},
		}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:             "helper",
			Name:           "helper",
			Audience:       auraagent.AudienceTrusted,
			Instructions:   "test",
			Tools:          []string{"read_file", "mcp_owner", "mcp_public"},
			PrincipalTools: []string{"read_file", "mcp_public"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          3,
				MaxHydratedPerTurn: 16,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-sec-trusted",
			SessionID:      "sess-sec-trusted",
			PrincipalID:    "trusted-user-1",
			PrincipalClass: principal.ClassTrusted,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "search vault"}},
		})

		resp, ok := lastFunctionResponse(model.requests, auratools.ToolSearchToolName)
		if !ok {
			t.Fatal("expected tool_search response")
		}
		if matches, _ := resp["matches"].([]any); len(matches) != 0 {
			t.Fatalf("non-owner received matches for owner tools: %v", matches)
		}
		if loaded, _ := resp["loaded"].([]any); len(loaded) != 0 {
			t.Fatalf("non-owner hydrated owner tools: %v", loaded)
		}
	})

	t.Run("web_only turn never exposes non-web tools in tool_search", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-sec-webonly")

		builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
		model := &deferredCapturingModel{
			steps: []deferredScriptStep{
				{calls: []*llm.FunctionCall{{
					ID:   "s1",
					Name: auratools.ToolSearchToolName,
					Args: map[string]any{"query": "vault"},
				}}},
				{answer: "done"},
			},
		}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        []string{"read_file", "web_search", "web_fetch", "mcp_owner", "mcp_public"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          1,
				MaxHydratedPerTurn: 16,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-sec-webonly",
			SessionID:      "sess-sec-webonly",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			WebOnly:        true,
			Parts:          []runtimeingress.InputPart{{Text: "search"}},
		})

		resp, ok := lastFunctionResponse(model.requests, auratools.ToolSearchToolName)
		if !ok {
			t.Fatal("expected tool_search response")
		}
		if matches, _ := resp["matches"].([]any); len(matches) != 0 {
			t.Fatalf("web_only turn exposed non-web tools: %v", matches)
		}
	})

	t.Run("wildcard query and unauthorized namespace probe never leak owner tools to trusted or public principals", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			class    principal.Class
			audience string
		}{
			{name: "trusted wildcard and namespace", class: principal.ClassTrusted, audience: auraagent.AudienceTrusted},
			{name: "public wildcard and namespace", class: principal.ClassPublic, audience: auraagent.AudiencePublic},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db, sessions, _ := newSessionTestDB(t)
				sessID := "sess-probe-" + string(tc.class)
				mustCreateSession(t, db, sessID)

				builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
				model := &deferredCapturingModel{
					steps: []deferredScriptStep{
						{calls: []*llm.FunctionCall{
							{ID: "w1", Name: auratools.ToolSearchToolName, Args: map[string]any{"query": "*"}},
							{ID: "w2", Name: auratools.ToolSearchToolName, Args: map[string]any{"namespace": "owner"}},
						}},
						{answer: "done"},
					},
				}
				resolver := &stubResolver{definition: auraagent.Definition{
					ID:             "helper",
					Name:           "helper",
					Audience:       tc.audience,
					Instructions:   "test",
					Tools:          []string{"read_file", "web_search", "web_fetch", "mcp_owner", "mcp_public"},
					PrincipalTools: []string{"read_file", "web_search", "web_fetch", "mcp_public"},
					PublicTools:    []string{"read_file", "web_search", "web_fetch"},
				}}

				exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
					WithAgentResolver(resolver, nil),
					WithBuiltinToolExecutor(builtin),
					WithDeferredDiscovery(DeferredDiscoveryConfig{
						Enabled:            true,
						Threshold:          2,
						MaxHydratedPerTurn: 16,
						AutoHydrateLimit:   5,
					}),
				)
				if err != nil {
					t.Fatalf("NewExecutor: %v", err)
				}

				drainTurn(t, exec, &turn.TurnRequest{
					TurnID:         "turn-probe-" + string(tc.class),
					SessionID:      sessID,
					PrincipalID:    "user-1",
					PrincipalClass: tc.class,
					Origin:         turn.OriginTerminal,
					Parts:          []runtimeingress.InputPart{{Text: "probe"}},
				})

				for _, req := range model.requests {
					for _, c := range req.Contents {
						for _, p := range c.Parts {
							if p == nil || p.FunctionResponse == nil || p.FunctionResponse.Name != auratools.ToolSearchToolName {
								continue
							}
							if matches, _ := p.FunctionResponse.Response["matches"].([]any); len(matches) != 0 {
								t.Fatalf("%s received unexpected matches: %v", tc.name, matches)
							}
							if loaded, _ := p.FunctionResponse.Response["loaded"].([]any); len(loaded) != 0 {
								t.Fatalf("%s hydrated unexpected tools: %v", tc.name, loaded)
							}
						}
					}
				}
			})
		}
	})
}

func TestUnhydratedDirectCallNoExistenceOracle(t *testing.T) {
	t.Parallel()
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-oracle")

	defs := []BuiltinToolDefinition{
		{Name: "read_file", Version: auratools.Version, Description: "Read file", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_owner_secret", Version: auratools.Version, Server: "owner", Description: "Owner secret", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskDestructive},
	}
	for i := range 5 {
		defs = append(defs, BuiltinToolDefinition{
			Name:        fmt.Sprintf("mcp_public_tool_%02d", i),
			Version:     auratools.Version,
			Server:      "public",
			Description: fmt.Sprintf("Public tool %02d", i),
			Schema:      json.RawMessage(`{"type":"object"}`),
			Risk:        auratools.RiskRead,
		})
	}

	builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
	model := &deferredCapturingModel{
		steps: []deferredScriptStep{
			{calls: []*llm.FunctionCall{
				{ID: "c1", Name: "mcp_owner_secret", Args: map[string]any{}},
				{ID: "c2", Name: "does_not_exist_tool", Args: map[string]any{}},
				{ID: "c3", Name: "mcp_public_tool_01", Args: map[string]any{}},
			}},
			{answer: "done"},
		},
	}
	resolver := &stubResolver{definition: auraagent.Definition{
		ID:             "helper",
		Name:           "helper",
		Audience:       auraagent.AudienceTrusted,
		Instructions:   "test",
		Tools:          []string{"read_file", "mcp_owner", "mcp_public"},
		PrincipalTools: []string{"read_file", "mcp_public"},
	}}

	exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(resolver, nil),
		WithBuiltinToolExecutor(builtin),
		WithDeferredDiscovery(DeferredDiscoveryConfig{
			Enabled:            true,
			Threshold:          3,
			MaxHydratedPerTurn: 16,
			AutoHydrateLimit:   5,
		}),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, exec, &turn.TurnRequest{
		TurnID:         "turn-oracle",
		SessionID:      "sess-oracle",
		PrincipalID:    "trusted-1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "probe"}},
	})

	unauthResp, ok := lastFunctionResponse(model.requests, "mcp_owner_secret")
	if !ok {
		t.Fatal("missing response for unauthorized tool")
	}
	nonexistResp, ok := lastFunctionResponse(model.requests, "does_not_exist_tool")
	if !ok {
		t.Fatal("missing response for nonexistent tool")
	}
	authorizedUnhydratedResp, ok := lastFunctionResponse(model.requests, "mcp_public_tool_01")
	if !ok {
		t.Fatal("missing response for authorized unhydrated tool")
	}

	if got, want := unauthResp["error"], `tool "mcp_owner_secret" not found`; got != want {
		t.Fatalf("unauthorized tool error = %v, want %q", got, want)
	}
	if got, want := nonexistResp["error"], `tool "does_not_exist_tool" not found`; got != want {
		t.Fatalf("nonexistent tool error = %v, want %q", got, want)
	}
	if got, want := authorizedUnhydratedResp["error"], "tool_not_hydrated: call tool_search to load mcp_public_tool_01"; got != want {
		t.Fatalf("authorized unhydrated tool error = %v, want %q", got, want)
	}
}
