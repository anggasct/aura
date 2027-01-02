package toolbroker

import (
	"context"
	"encoding/json"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestOwnerToolCeilingEnforcedInBroker(t *testing.T) {
	t.Parallel()

	known := []string{"read_file", "write_file", "exec", "web_fetch", tools.OperationSearchToolName, "aura_cron_list"}
	catalog := []tools.Definition{
		{Name: "read_file", Version: tools.Version},
		{Name: "write_file", Version: tools.Version, Effectful: true, StateChanging: true},
		{Name: "exec", Version: tools.Version, RequiresApproval: true, Effectful: true},
		{Name: "web_fetch", Version: tools.Version, ExternalSink: true},
		{Name: tools.OperationSearchToolName, Version: tools.Version, OptIn: true, OwnerOptIn: true},
		{Name: "aura_cron_list", Version: tools.Version, Operation: "cron.list", OptIn: true, OwnerOptIn: true},
	}

	reg, err := auraagent.Build([]auraagent.Persona{
		{ID: "none_persona", Description: "none", Instructions: "i", ToolsPolicy: auraagent.ToolsPolicyNone},
		{ID: "empty_listed", Description: "empty", Instructions: "i", ToolsPolicy: auraagent.ToolsPolicyListed, Tools: []string{}},
		{ID: "read_only", Description: "ro", Instructions: "i", ToolsPolicy: auraagent.ToolsPolicyListed, Tools: []string{"read_file"}},
		{ID: "all_plain", Description: "all", Instructions: "i", ToolsPolicy: auraagent.ToolsPolicyAll},
	}, known, catalog, nil, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	access := auraagent.NewAccessPolicy(reg, nil, nil)
	calls := map[string]int{}
	adapter := func(name string) Adapter {
		return func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			calls[name]++
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}
	}

	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          newBrokerEffectExecutor(t),
		Access:           access,
		ApprovalDecider:  func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil },
		Adapters: map[string]Adapter{
			"read_file@v1":             adapter("read_file"),
			"exec@v1":                  adapter("exec"),
			"web_fetch@v1":             adapter("web_fetch"),
			"aura_operation_search@v1": adapter("aura_operation_search"),
		},
	})
	if err != nil {
		t.Fatalf("New broker: %v", err)
	}

	opDef := &tools.Definition{
		Name:        "aura_cron_list",
		Version:     tools.Version,
		Operation:   "cron.list",
		OptIn:       true,
		OwnerOptIn:  true,
		Risk:        tools.RiskRead,
		Description: "list cron jobs",
		Schema:      json.RawMessage(`{"type":"object","additionalProperties":false}`),
		Validator:   func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	opRule := DefaultRule(opDef)
	if err := broker.RegisterTool(opDef, adapter("aura_cron_list"), &opRule); err != nil {
		t.Fatalf("RegisterTool aura_cron_list: %v", err)
	}

	ownerReq := func(agentID, toolName, args string, caps ...string) *ToolRequest {
		req := brokerRequest(toolName, args, caps...)
		req.PrincipalID = principal.OwnerID
		req.PrincipalClass = principal.ClassOwner
		req.AgentID = agentID
		req.EventSequence = 1
		return req
	}

	cases := []struct {
		name    string
		req     *ToolRequest
		wantErr ResultClass
	}{
		{name: "none_denies_read_file", req: ownerReq("none_persona", "read_file", `{"path":"a.txt"}`, "workspace-read"), wantErr: ResultToolTierDenied},
		{name: "none_denies_exec", req: ownerReq("none_persona", "exec", `{"command":["true"]}`, "exec-linux"), wantErr: ResultToolTierDenied},
		{name: "none_denies_operation", req: ownerReq("none_persona", "aura_cron_list", `{}`), wantErr: ResultToolTierDenied},
		{name: "empty_listed_denies_read_file", req: ownerReq("empty_listed", "read_file", `{"path":"a.txt"}`, "workspace-read"), wantErr: ResultToolTierDenied},
		{name: "empty_listed_denies_exec", req: ownerReq("empty_listed", "exec", `{"command":["true"]}`, "exec-linux"), wantErr: ResultToolTierDenied},
		{name: "empty_listed_denies_operation", req: ownerReq("empty_listed", "aura_cron_list", `{}`), wantErr: ResultToolTierDenied},
		{name: "read_only_allows_read_file", req: ownerReq("read_only", "read_file", `{"path":"a.txt"}`, "workspace-read")},
		{name: "read_only_denies_forged_exec", req: ownerReq("read_only", "exec", `{"command":["true"]}`, "exec-linux"), wantErr: ResultToolTierDenied},
		{name: "all_plain_allows_read_file", req: ownerReq("all_plain", "read_file", `{"path":"a.txt"}`, "workspace-read")},
		{name: "all_plain_denies_optin_operation", req: ownerReq("all_plain", "aura_cron_list", `{}`), wantErr: ResultToolTierDenied},
		{name: "unknown_agent_denied", req: ownerReq("forged_agent", "read_file", `{"path":"a.txt"}`, "workspace-read"), wantErr: ResultToolTierDenied},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := calls[tc.req.ToolName]
			_, err := broker.Execute(t.Context(), tc.req)
			if tc.wantErr != "" {
				if classOf(err) != tc.wantErr {
					t.Fatalf("Execute(%s) err = %v, want %s", tc.name, err, tc.wantErr)
				}
				if calls[tc.req.ToolName] != before {
					t.Fatalf("adapter invoked despite denial")
				}
				return
			}
			if err != nil {
				t.Fatalf("Execute(%s) failed: %v", tc.name, err)
			}
			if calls[tc.req.ToolName] != before+1 {
				t.Fatalf("adapter not invoked on allowed call")
			}
		})
	}
}

// A worker asks its coordinator with a tool that no persona lists: the task grants
// it. The grant counts for workers only, and never for a coordinator's tool.
func TestAWorkerMayUseTheToolItsTaskWasGiven(t *testing.T) {
	t.Parallel()
	reg, err := auraagent.Build([]auraagent.Persona{
		{ID: "none_persona", Description: "none", Instructions: "i", ToolsPolicy: auraagent.ToolsPolicyNone},
		{ID: "read_only", Description: "ro", Instructions: "i", ToolsPolicy: auraagent.ToolsPolicyListed, Tools: []string{"read_file"}},
	}, []string{"read_file"}, nil, nil, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          newBrokerEffectExecutor(t),
		Access:           auraagent.NewAccessPolicy(reg, nil, nil),
		ApprovalDecider:  func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil },
	})
	if err != nil {
		t.Fatalf("New broker: %v", err)
	}
	for _, def := range []*tools.Definition{{Name: "ask_boss", OptIn: true}, {Name: "start_team", OptIn: true, Orchestration: true}, {Name: "send_mail", OptIn: true, Channel: principal.ChannelEmail}} {
		def.Version = tools.Version
		def.Description = def.Name
		def.Schema = json.RawMessage(`{"type":"object","additionalProperties":false}`)
		def.Validator = func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
		rule := DefaultRule(def)
		ok := func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		}
		if err := broker.RegisterTool(def, ok, &rule); err != nil {
			t.Fatalf("RegisterTool(%s): %v", def.Name, err)
		}
	}
	granted := &turn.ToolRestriction{Allowed: []string{"ask_boss", "start_team", "send_mail"}}
	cases := []struct {
		name        string
		agent, tool string
		origin      turn.Origin
		restriction *turn.ToolRestriction
		allowed     bool
	}{
		{name: "a worker with the grant", agent: "read_only", tool: "ask_boss", origin: turn.OriginChild, restriction: granted, allowed: true},
		{name: "General with the grant", agent: auraagent.GeneralID, tool: "ask_boss", origin: turn.OriginChild, restriction: granted, allowed: true},
		{name: "a worker without the grant", agent: "read_only", tool: "ask_boss", origin: turn.OriginChild, restriction: &turn.ToolRestriction{Allowed: []string{"read_file"}}},
		{name: "a worker without any restriction", agent: "read_only", tool: "ask_boss", origin: turn.OriginChild},
		{name: "a chat with the same list", agent: "read_only", tool: "ask_boss", origin: turn.OriginApp, restriction: granted},
		{name: "a persona without tools", agent: "none_persona", tool: "ask_boss", origin: turn.OriginChild, restriction: granted},
		{name: "a coordinator's tool", agent: auraagent.GeneralID, tool: "start_team", origin: turn.OriginChild, restriction: granted},
		{name: "a channel's tool", agent: auraagent.GeneralID, tool: "send_mail", origin: turn.OriginChild, restriction: granted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := brokerRequest(tc.tool, `{}`)
			req.PrincipalID, req.PrincipalClass = principal.OwnerID, principal.ClassOwner
			req.AgentID, req.Origin, req.EventSequence = tc.agent, tc.origin, 1
			_, err := broker.Execute(turn.WithToolRestriction(t.Context(), tc.restriction), req)
			if tc.allowed && err != nil {
				t.Fatalf("Execute = %v, want it to run", err)
			}
			if !tc.allowed && classOf(err) != ResultToolTierDenied {
				t.Fatalf("Execute = %v, want %s", err, ResultToolTierDenied)
			}
		})
	}
}
