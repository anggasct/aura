package agentops_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

func newAgentOpsRig(t *testing.T) *operationtest.Rig {
	t.Helper()
	db := operationtest.OpenDatabase(t)
	reg, err := auraagent.Build(nil, []string{"read_file", "write_file", "list_dir", "exec", "web_fetch", "web_search"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	ops, err := agentops.NewOperations(&agentops.OperationDeps{
		Registry: reg,
		Accounts: []auraagent.ChannelAccount{
			{Channel: auraagent.BindingChannelDiscord, Name: "office", Persona: "main"},
			{Channel: auraagent.BindingChannelDiscord, Name: "bare"},
			{Channel: auraagent.BindingChannelTelegram, Name: "bot", Persona: "main"},
		},
		Bindings: []auraagent.Binding{
			{Channel: auraagent.BindingChannelDiscord, Account: "office", ChannelID: "123", Persona: "engineer"},
			{Channel: auraagent.BindingChannelTelegram, Account: "bot", ChatID: "-100", ThreadID: "42", Persona: "reviewer"},
		},
	})
	if err != nil {
		t.Fatalf("agentops.NewOperations: %v", err)
	}
	return operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{agentops.AgentsCatalog(), agentops.BindingsCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
}

func TestAgentsListAndShow(t *testing.T) {
	rig := newAgentOpsRig(t)
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	res, err := rig.Registry.Invoke(t.Context(), "agents.list", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("agents.list: %v", err)
	}
	var listed struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &listed); err != nil {
		t.Fatalf("decode agents.list: %v", err)
	}
	if len(listed.Rows) < 2 {
		t.Fatalf("agents.list rows = %d, want at least main and general", len(listed.Rows))
	}
	for _, row := range listed.Rows {
		if _, ok := row["routing_tags"]; !ok {
			t.Fatalf("agents.list row missing routing_tags: %+v", row)
		}
		if _, ok := row["capabilities"]; ok {
			t.Fatalf("agents.list row unexpectedly contains capabilities: %+v", row)
		}
	}

	show, err := rig.Registry.Invoke(t.Context(), "agents.show", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"id":"engineer"}`)})
	if err != nil {
		t.Fatalf("agents.show: %v", err)
	}
	var shown struct {
		ID          string   `json:"id"`
		RoutingTags []string `json:"routing_tags"`
	}
	if err := json.Unmarshal(show.Data, &shown); err != nil {
		t.Fatalf("decode agents.show: %v", err)
	}
	if shown.ID != "engineer" {
		t.Fatalf("agents.show id = %q, want engineer", shown.ID)
	}
	if !slices.Contains(shown.RoutingTags, auraagent.RoutingTagRepositoryRead) {
		t.Fatalf("agents.show routing_tags = %v, want %q", shown.RoutingTags, auraagent.RoutingTagRepositoryRead)
	}

	_, err = rig.Registry.Invoke(t.Context(), "agents.show", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"id":"missing"}`)})
	if !fault.HasCode(err, operation.ErrorCodeFailed) || !fault.HasCode(err, auraagent.ErrorCodeNotFound) {
		t.Fatalf("agents.show(missing) = %v, want operation_failed wrapping agent_not_found", err)
	}
}

func TestBindingsExplain(t *testing.T) {
	rig := newAgentOpsRig(t)
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	res, err := rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"discord","account":"office","channel_id":"123"}`),
	})
	if err != nil {
		t.Fatalf("bindings.explain(discord): %v", err)
	}
	var out struct {
		Matched bool   `json:"matched"`
		Persona string `json:"persona"`
		Score   int    `json:"score"`
		Binding string `json:"binding"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.Matched || out.Persona != "engineer" || out.Score != 4 {
		t.Fatalf("explain = %+v, want matched engineer score 4", out)
	}

	unmatched, err := rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"discord","account":"bare"}`),
	})
	if err != nil {
		t.Fatalf("bindings.explain(bare): %v", err)
	}
	if err := json.Unmarshal(unmatched.Data, &out); err != nil {
		t.Fatalf("decode unmatched: %v", err)
	}
	if out.Matched {
		t.Fatalf("bare account matched = %+v, want false", out)
	}

	for _, bad := range []string{
		`{"channel":"discord","account":"office","chat":"-100"}`,
		`{"channel":"telegram","account":"bot","guild":"1"}`,
		`{"channel":"telegram","account":"bot","topic":"42"}`,
		`{"channel":"discord","account":"unknown"}`,
	} {
		if _, err := rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{Caller: cliCaller, Input: json.RawMessage(bad)}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
			t.Fatalf("explain(%s) = %v, want operation_input_invalid", bad, err)
		}
	}

	autoRes, err := rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"telegram","chat":"-100","topic":"42"}`),
	})
	if err != nil {
		t.Fatalf("bindings.explain(telegram auto-account): %v", err)
	}
	if err := json.Unmarshal(autoRes.Data, &out); err != nil {
		t.Fatalf("decode auto-account: %v", err)
	}
	if !out.Matched || out.Persona != "reviewer" {
		t.Fatalf("auto-account explain = %+v, want matched reviewer", out)
	}

	autoDefaultRes, err := rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"telegram"}`),
	})
	if err != nil {
		t.Fatalf("bindings.explain(telegram default): %v", err)
	}
	if err := json.Unmarshal(autoDefaultRes.Data, &out); err != nil {
		t.Fatalf("decode telegram default: %v", err)
	}
	if !out.Matched || out.Persona != "main" || out.Binding != "account default (telegram:bot)" {
		t.Fatalf("telegram default = %+v, want account default (telegram:bot)", out)
	}

	_, err = rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"discord"}`),
	})
	if !fault.HasCode(err, operation.ErrorCodeInputInvalid) || !strings.Contains(err.Error(), "available: bare, office") {
		t.Fatalf("ambiguous omitted account err = %v, want available: bare, office", err)
	}

	_, err = rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"discord","account":"unknown"}`),
	})
	if !fault.HasCode(err, operation.ErrorCodeInputInvalid) || !strings.Contains(err.Error(), "available: bare, office") {
		t.Fatalf("unknown account err = %v, want available: bare, office", err)
	}
}

func TestBindingsExplainNoConfiguredAccounts(t *testing.T) {
	db := operationtest.OpenDatabase(t)
	reg, err := auraagent.Build(nil, []string{"read_file"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	ops, err := agentops.NewOperations(&agentops.OperationDeps{Registry: reg})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{agentops.AgentsCatalog(), agentops.BindingsCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	_, err = rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"discord"}`),
	})
	if !fault.HasCode(err, operation.ErrorCodeInputInvalid) || !strings.Contains(err.Error(), "no accounts are configured under channels.discord.accounts") {
		t.Fatalf("omitted with 0 accounts = %v", err)
	}

	_, err = rig.Registry.Invoke(t.Context(), "bindings.explain", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"channel":"discord","account":"default"}`),
	})
	if !fault.HasCode(err, operation.ErrorCodeInputInvalid) || !strings.Contains(err.Error(), "(no accounts configured)") {
		t.Fatalf("unknown with 0 accounts = %v", err)
	}
}

func TestAgentsShowUnavailableTools(t *testing.T) {
	db := operationtest.OpenDatabase(t)
	configured := []auraagent.Persona{
		{
			ID:           "analyst",
			Description:  "Data analyst",
			Instructions: "Analyze data.",
			Tools:        []string{"read_file", "exec", "code_execute"},
		},
	}
	reg, err := auraagent.Build(configured, []string{"read_file", "write_file", "list_dir", "exec", "web_fetch", "web_search", "code_execute"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	defs := []tools.Definition{
		{Name: "read_file"},
		{Name: "exec", RequiredCapabilities: []string{"exec-linux"}},
		{Name: "code_execute", RequiredCapabilities: []string{"code-interpreter"}},
	}
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	t.Run("lists inactive capability tools", func(t *testing.T) {
		ops, err := agentops.NewOperations(&agentops.OperationDeps{
			Registry:           reg,
			ActiveCapabilities: []string{"exec-linux"},
			ToolDefinitions:    defs,
		})
		if err != nil {
			t.Fatalf("NewOperations: %v", err)
		}
		rig := operationtest.NewRig(t, &operationtest.Options{
			DB:       db,
			Catalogs: []operation.Catalog{agentops.AgentsCatalog(), agentops.BindingsCatalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		})
		res, err := rig.Registry.Invoke(t.Context(), "agents.show", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"id":"analyst"}`),
		})
		if err != nil {
			t.Fatalf("agents.show: %v", err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &raw); err != nil {
			t.Fatalf("decode raw: %v", err)
		}
		for _, key := range []string{"id", "description", "instructions", "model_route", "tools", "unavailable_tools", "routing_tags", "plugins", "turn_timeout"} {
			if _, ok := raw[key]; !ok {
				t.Errorf("agents.show missing key %q", key)
			}
		}
		if _, ok := raw["capabilities"]; ok {
			t.Errorf("agents.show unexpectedly contains legacy capabilities key")
		}
		var unavailable []string
		if err := json.Unmarshal(raw["unavailable_tools"], &unavailable); err != nil {
			t.Fatalf("decode unavailable_tools: %v", err)
		}
		if !slices.Contains(unavailable, "code_execute (requires code-interpreter)") {
			t.Fatalf("unavailable_tools = %v, want code_execute (requires code-interpreter)", unavailable)
		}
	})

	t.Run("omits unavailable_tools when all active", func(t *testing.T) {
		ops, err := agentops.NewOperations(&agentops.OperationDeps{
			Registry:           reg,
			ActiveCapabilities: []string{"exec-linux", "code-interpreter"},
			ToolDefinitions:    defs,
		})
		if err != nil {
			t.Fatalf("NewOperations: %v", err)
		}
		rig := operationtest.NewRig(t, &operationtest.Options{
			DB:       db,
			Catalogs: []operation.Catalog{agentops.AgentsCatalog(), agentops.BindingsCatalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		})
		res, err := rig.Registry.Invoke(t.Context(), "agents.show", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"id":"analyst"}`),
		})
		if err != nil {
			t.Fatalf("agents.show: %v", err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &raw); err != nil {
			t.Fatalf("decode raw: %v", err)
		}
		if _, ok := raw["unavailable_tools"]; ok {
			t.Fatalf("expected unavailable_tools omitted when all capabilities active, got %s", raw["unavailable_tools"])
		}
	})
}
