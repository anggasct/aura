package agentops_test

import (
	"encoding/json"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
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
		Rows []struct {
			ID string `json:"id"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &listed); err != nil {
		t.Fatalf("decode agents.list: %v", err)
	}
	if len(listed.Rows) < 4 {
		t.Fatalf("agents.list rows = %d, want at least 4 builtins", len(listed.Rows))
	}

	show, err := rig.Registry.Invoke(t.Context(), "agents.show", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"id":"engineer"}`)})
	if err != nil {
		t.Fatalf("agents.show: %v", err)
	}
	var shown struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(show.Data, &shown); err != nil {
		t.Fatalf("decode agents.show: %v", err)
	}
	if shown.ID != "engineer" {
		t.Fatalf("agents.show id = %q, want engineer", shown.ID)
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
}
