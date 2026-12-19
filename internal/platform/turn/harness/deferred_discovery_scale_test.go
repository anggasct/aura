package harness

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func TestDeferredDiscovery500ToolScaleAndLatency(t *testing.T) {
	t.Parallel()
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-scale-500")

	defs := []BuiltinToolDefinition{
		{Name: "read_file", Version: auratools.Version, Description: "Read a workspace file", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "write_file", Version: auratools.Version, Description: "Write a workspace file", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskChange},
		{Name: "exec", Version: auratools.Version, Description: "Run a shell command", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskChange},
	}

	var mcpServers []string
	var plugins []string
	for s := range 10 {
		server := fmt.Sprintf("svc%02d", s)
		mcpServers = append(mcpServers, auratools.MCPServerEntry(server))
		for i := range 30 {
			defs = append(defs, BuiltinToolDefinition{
				Name:        fmt.Sprintf("mcp_%s_op_%02d", server, i),
				Version:     auratools.Version,
				Server:      server,
				Description: fmt.Sprintf("MCP operation %02d on service %s for telemetry metrics", i, server),
				Schema:      json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
				Risk:        auratools.RiskRead,
				SearchTags:  []string{server, "telemetry"},
			})
		}
	}
	for p := range 5 {
		plug := fmt.Sprintf("plug%02d", p)
		plugins = append(plugins, plug)
		for i := range 40 {
			defs = append(defs, BuiltinToolDefinition{
				Name:        auratools.PluginToolWireName(plug, fmt.Sprintf("act_%02d", i)),
				Version:     auratools.Version,
				Plugin:      plug,
				Description: fmt.Sprintf("Plugin action %02d for connector %s", i, plug),
				Schema:      json.RawMessage(`{"type":"object","properties":{"payload":{"type":"string"}}}`),
				Risk:        auratools.RiskRead,
				SearchTags:  []string{plug, "connector"},
			})
		}
	}
	targetName := "mcp_svc07_billing_invoice_export"
	defs = append(defs, BuiltinToolDefinition{
		Name:        targetName,
		Version:     auratools.Version,
		Server:      "svc07",
		Description: "Export quarterly billing invoice ledger in CSV format",
		Schema:      json.RawMessage(`{"type":"object","properties":{"quarter":{"type":"string"}}}`),
		Risk:        auratools.RiskRead,
		SearchTags:  []string{"billing", "invoice", "csv"},
	})

	builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"exported":true}`)}

	planTools := make(map[string]Tool, len(defs))
	planMeta := make(map[string]deferredToolMeta, len(defs))
	built, err := buildBuiltinTools(defs)
	if err != nil {
		t.Fatalf("buildBuiltinTools: %v", err)
	}
	for i := range defs {
		planTools[defs[i].Name] = built[i]
		planMeta[defs[i].Name] = deferredToolMetaFromDefinition(&defs[i])
	}
	benchPlan := &operationPlan{
		coreNames:          map[string]bool{"read_file": true, "write_file": true, "exec": true},
		authorizedDeferred: planTools,
		deferredMeta:       planMeta,
		maxHydrated:        32,
		autoHydrateLimit:   5,
	}
	searchTool, err := newToolSearchTool(benchPlan)
	if err != nil {
		t.Fatalf("newToolSearchTool: %v", err)
	}
	runnable, ok := searchTool.(RunnableTool)
	if !ok {
		t.Fatal("tool_search does not implement RunnableTool")
	}

	const iterations = 100
	durations := make([]time.Duration, iterations)
	for i := range iterations {
		start := time.Now()
		res, runErr := runnable.Run(t.Context(), &CallMeta{}, map[string]any{
			"query":           "billing invoice export csv",
			"hydrate_matches": false,
		})
		durations[i] = time.Since(start)
		if runErr != nil {
			t.Fatalf("tool_search run %d: %v", i, runErr)
		}
		matches, _ := res["matches"].([]any)
		if len(matches) == 0 {
			t.Fatalf("expected match for %s", targetName)
		}
		top, _ := matches[0].(map[string]any)
		if top["name"] != targetName {
			t.Fatalf("top match = %v, want %s", top["name"], targetName)
		}
	}
	slices.Sort(durations)
	p99 := durations[int(float64(iterations)*0.99)-1]
	if p99 >= 10*time.Millisecond {
		t.Fatalf("tool_search p99 latency = %v, want < 10ms", p99)
	}

	model := &deferredCapturingModel{
		steps: []deferredScriptStep{
			{calls: []*llm.FunctionCall{{
				ID:   "scale-search",
				Name: auratools.ToolSearchToolName,
				Args: map[string]any{"query": "billing invoice export csv"},
			}}},
			{calls: []*llm.FunctionCall{{
				ID:   "scale-exec",
				Name: targetName,
				Args: map[string]any{"quarter": "2026Q4"},
			}}},
			{answer: "exported"},
		},
	}

	allowed := append([]string{"read_file", "write_file", "exec"}, mcpServers...)
	resolver := &stubResolver{definition: auraagent.Definition{
		ID:           "main",
		Name:         "aura",
		Audience:     auraagent.AudienceOwner,
		Instructions: "test",
		Tools:        allowed,
		Plugins:      plugins,
	}}

	exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(resolver, nil),
		WithBuiltinToolExecutor(builtin),
		WithDeferredDiscovery(DefaultDeferredDiscoveryConfig()),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, exec, &turn.TurnRequest{
		TurnID:         "turn-scale-500",
		SessionID:      "sess-scale-500",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "export quarterly billing invoice"}},
	})

	if len(model.requests) != 3 {
		t.Fatalf("model calls = %d, want 3", len(model.requests))
	}
	step1 := declaredToolNames(model.requests[0])
	if len(step1) >= 25 {
		t.Fatalf("step-1 tool count = %d, want < 25", len(step1))
	}
	if !slices.Contains(step1, auratools.ToolSearchToolName) {
		t.Fatalf("step-1 missing tool_search: %v", step1)
	}
	step2 := declaredToolNames(model.requests[1])
	if !slices.Contains(step2, targetName) {
		t.Fatalf("step-2 missing hydrated target %s: %v", targetName, step2)
	}
	if len(builtin.requests) != 1 || builtin.requests[0].ToolName != targetName {
		t.Fatalf("executed builtin requests = %+v, want [%s]", builtin.requests, targetName)
	}
}
