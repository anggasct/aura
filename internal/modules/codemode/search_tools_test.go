package codemode

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestCodeModeSearchToolsEnforcesPhase1ReadOnlyAndCeiling(t *testing.T) {
	t.Parallel()

	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"mcp_github_list_issues": {
				Name:        "mcp_github_list_issues",
				Version:     tools.Version,
				Server:      "github",
				Description: "List open GitHub issues",
				Schema:      json.RawMessage(`{"type":"object","properties":{"repo":{"type":"string"}}}`),
				Risk:        tools.RiskRead,
			},
			"mcp_github_delete_repo": {
				Name:             "mcp_github_delete_repo",
				Version:          tools.Version,
				Server:           "github",
				Description:      "Delete a GitHub repository",
				Schema:           json.RawMessage(`{"type":"object"}`),
				Risk:             tools.RiskDestructive,
				Effectful:        true,
				StateChanging:    true,
				RequiresApproval: true,
			},
			"aura_cron_list": {
				Name:        "aura_cron_list",
				Version:     tools.Version,
				Operation:   "cron.list",
				Description: "List scheduled cron jobs",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        tools.RiskRead,
			},
			"aura_cron_delete": {
				Name:        "aura_cron_delete",
				Version:     tools.Version,
				Operation:   "cron.delete",
				Description: "Delete a scheduled cron job",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        tools.RiskDestructive,
			},
			"email_send": {
				Name:        "email_send",
				Version:     tools.Version,
				Channel:     "email",
				Description: "Send an email",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        tools.RiskChange,
			},
			"tool_search": {
				Name:        tools.ToolSearchToolName,
				Version:     tools.Version,
				Description: "Search deferred tools",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        tools.RiskRead,
			},
			"read_file": {
				Name:        "read_file",
				Version:     tools.Version,
				Description: "Read a workspace file",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        tools.RiskRead,
			},
		},
		handler: func(_ context.Context, _ *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}

	resolver := searchTestResolver{
		allowed: map[string]bool{
			"mcp_github_list_issues": true,
			"mcp_github_delete_repo": true,
			"aura_cron_list":         true,
			"aura_cron_delete":       true,
			"email_send":             true,
			"tool_search":            true,
			"read_file":              true,
		},
		readOps: map[string]bool{
			"aura_cron_list":   true,
			"aura_cron_delete": true,
		},
	}

	t.Run("tool.search RPC returns only Phase-1 eligible read-only tools and respects namespace filter", func(t *testing.T) {
		t.Parallel()
		cfg := Default()
		outer := &toolbroker.ToolRequest{
			RequestID:      "req-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
		}
		sess := newRPCSession(cfg, broker, resolver, nil, nil, outer, time.Now().Add(time.Minute))

		frames := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"tool.search","params":{"query":"github","namespace":"github","limit":10}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tool.search","params":{"query":"cron","limit":10}}`,
			`{"jsonrpc":"2.0","id":3,"method":"tool.call","params":{"tool":"mcp_github_delete_repo","arguments":{}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"tool.call","params":{"tool":"aura_cron_delete","arguments":{}}}`,
			`{"jsonrpc":"2.0","id":5,"method":"run.finish","params":{"result":"ok","logs":"","logs_truncated":false,"error":""}}`,
		}, "\n") + "\n"

		var out bytes.Buffer
		_, finished, err := sess.serve(t.Context(), strings.NewReader(frames), &out)
		if err != nil {
			t.Fatalf("rpcSession.serve: %v", err)
		}
		if !finished {
			t.Fatal("expected run.finish")
		}

		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 4 {
			t.Fatalf("responses = %d, want 4:\n%s", len(lines), out.String())
		}

		var resp1 struct {
			Result []toolSummary `json:"result"`
		}
		if err := json.Unmarshal([]byte(lines[0]), &resp1); err != nil {
			t.Fatalf("decode resp1: %v", err)
		}
		if len(resp1.Result) != 1 || resp1.Result[0].Name != "mcp_github_list_issues" {
			t.Fatalf("github search = %+v, want only [mcp_github_list_issues]", resp1.Result)
		}
		if len(resp1.Result[0].Schema) == 0 {
			t.Fatal("expected schema in search_tools descriptor")
		}

		var resp2 struct {
			Result []toolSummary `json:"result"`
		}
		if err := json.Unmarshal([]byte(lines[1]), &resp2); err != nil {
			t.Fatalf("decode resp2: %v", err)
		}
		if len(resp2.Result) != 1 || resp2.Result[0].Name != "aura_cron_list" {
			t.Fatalf("cron search = %+v, want only [aura_cron_list]", resp2.Result)
		}

		for idx, rawLine := range lines[2:4] {
			var callResp struct {
				Result innerCallOutcome `json:"result"`
			}
			if err := json.Unmarshal([]byte(rawLine), &callResp); err != nil {
				t.Fatalf("decode call resp %d: %v", idx, err)
			}
			if callResp.Result.OK || callResp.Result.ErrorCode != ErrorCodeToolNotAllowed {
				t.Fatalf("inner call %d = %+v, want error_code=%s", idx, callResp.Result, ErrorCodeToolNotAllowed)
			}
		}

		broker.mu.Lock()
		executed := len(broker.observed)
		broker.mu.Unlock()
		if executed != 0 {
			t.Fatalf("broker executed %d calls for disallowed tools, want 0", executed)
		}
	})

	t.Run("child delegation ceiling restricts search_tools results", func(t *testing.T) {
		t.Parallel()
		cfg := Default()
		outer := &toolbroker.ToolRequest{
			RequestID:      "req-child",
			TurnID:         "turn-child",
			SessionID:      "sess-child",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			AgentID:        "specialist",
			Origin:         turn.OriginChild,
			Delegation: &turn.DelegationContext{
				ParentOrigin: turn.OriginTerminal,
				AllowedTools: []string{"read_file"},
			},
		}
		ceiling, enforce := childAllowedToolsSet(outer)
		got, err := searchEligibleToolsWithCeiling(broker, outer.AgentID, outer.PrincipalClass, nil, resolver, ceiling, enforce, &toolSearchParams{
			Query: "",
		})
		if err != nil {
			t.Fatalf("searchEligibleToolsWithCeiling: %v", err)
		}
		names := make([]string, len(got))
		for i := range got {
			names[i] = got[i].Name
		}
		if !slices.Equal(names, []string{"read_file"}) {
			t.Fatalf("child search_tools = %v, want [read_file]", names)
		}
		_ = cfg
	})
}

type searchTestResolver struct {
	allowed map[string]bool
	readOps map[string]bool
}

func (r searchTestResolver) AllowsTool(_ string, _ principal.Class, def *tools.Definition) bool {
	return def != nil && r.allowed[def.Name]
}

func (r searchTestResolver) AllowsReadOperation(_, toolName string) bool {
	return r.readOps[toolName]
}
