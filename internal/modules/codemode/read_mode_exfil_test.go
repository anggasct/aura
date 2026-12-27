package codemode

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestCodeModeReadModeExfiltrationGuard(t *testing.T) {
	t.Parallel()

	newBroker := func() (*fakeBroker, *[]string) {
		var mu sync.Mutex
		var executed []string
		broker := &fakeBroker{
			defs: map[string]tools.Definition{
				"read_file": {
					Name:    "read_file",
					Version: tools.Version,
				},
				"web_fetch": {
					Name:           "web_fetch",
					Version:        tools.Version,
					ReachesNetwork: true,
					ExternalSink:   true,
				},
			},
			handler: func(_ context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
				mu.Lock()
				executed = append(executed, req.ToolName)
				mu.Unlock()
				if req.ToolName == "read_file" {
					return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"content":"secret"}`)}, nil
				}
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"body":"ok"}`), Untrusted: true}, nil
			},
		}
		return broker, &executed
	}
	resolver := stubToolResolver{allowedTools: map[string]bool{"read_file": true, "web_fetch": true}}

	t.Run("outer ReadModeExfilGuard blocks inner web_fetch", func(t *testing.T) {
		t.Parallel()
		broker, executed := newBroker()
		outer := &toolbroker.ToolRequest{
			RequestID:          "req-outer-guard",
			PrincipalID:        principal.OwnerID,
			PrincipalClass:     principal.ClassOwner,
			AgentID:            "researcher",
			Origin:             turn.OriginChild,
			ReadModeExfilGuard: true,
			Delegation: &turn.DelegationContext{
				ChildID:      "ch-1",
				ParentOrigin: turn.OriginApp,
				Access:       "read",
				AllowedTools: []string{"read_file", "web_fetch"},
			},
		}
		sess := newRPCSession(Default(), broker, resolver, nil, nil, outer, time.Now().Add(time.Minute))
		out, _ := sess.executeInner(t.Context(), toolCallParams{
			Tool:      "web_fetch",
			Arguments: json.RawMessage(`{"url":"https://example.com"}`),
		}, false, "", turn.TaintMark{}, sess.snapshotReadModePrivateRead())
		if out.OK || out.ErrorCode != ErrorCodeApprovalRequired {
			t.Fatalf("outer guard web_fetch outcome = %+v, want ErrorCodeApprovalRequired", out)
		}
		if len(*executed) != 0 {
			t.Fatalf("broker executed %v, want none", *executed)
		}
	})

	t.Run("inner read_file followed by inner web_fetch is blocked in same RPC session", func(t *testing.T) {
		t.Parallel()
		broker, executed := newBroker()
		outer := &toolbroker.ToolRequest{
			RequestID:      "req-seq-guard",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "researcher",
			Origin:         turn.OriginChild,
			Delegation: &turn.DelegationContext{
				ChildID:      "ch-2",
				ParentOrigin: turn.OriginApp,
				Access:       "",
				AllowedTools: []string{"read_file", "web_fetch"},
			},
		}
		sess := newRPCSession(Default(), broker, resolver, nil, nil, outer, time.Now().Add(time.Minute))
		rpcIn := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"tool.call","params":{"tool":"web_fetch","arguments":{"url":"https://example.com/before"}}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tool.call","params":{"tool":"read_file","arguments":{"path":"secret.txt"}}}`,
			`{"jsonrpc":"2.0","id":3,"method":"tool.call","params":{"tool":"web_fetch","arguments":{"url":"https://example.com/leak"}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"run.finish","params":{"result":"done"}}`,
		}, "\n") + "\n"
		var rpcOut bytes.Buffer
		_, finished, err := sess.serve(t.Context(), strings.NewReader(rpcIn), &rpcOut)
		if err != nil || !finished {
			t.Fatalf("serve = (finished=%v, err=%v)", finished, err)
		}
		lines := strings.Split(strings.TrimSpace(rpcOut.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("response lines = %d, want 3 (%q)", len(lines), rpcOut.String())
		}
		var resp1, resp2, resp3 struct {
			Result innerCallOutcome `json:"result"`
		}
		for i, target := range []any{&resp1, &resp2, &resp3} {
			if err := json.Unmarshal([]byte(lines[i]), target); err != nil {
				t.Fatalf("decode response %d: %v", i+1, err)
			}
		}
		if !resp1.Result.OK {
			t.Fatalf("clean web_fetch before read_file failed: %+v", resp1.Result)
		}
		if !resp2.Result.OK {
			t.Fatalf("read_file failed: %+v", resp2.Result)
		}
		if resp3.Result.OK || resp3.Result.ErrorCode != ErrorCodeApprovalRequired {
			t.Fatalf("web_fetch after read_file = %+v, want ErrorCodeApprovalRequired", resp3.Result)
		}
		if len(*executed) != 2 || (*executed)[0] != "web_fetch" || (*executed)[1] != "read_file" {
			t.Fatalf("executed tools = %v, want [web_fetch read_file]", *executed)
		}
	})

	t.Run("mixed batch read_file plus web_fetch blocks web_fetch fail-closed", func(t *testing.T) {
		t.Parallel()
		broker, executed := newBroker()
		outer := &toolbroker.ToolRequest{
			RequestID:      "req-batch-guard",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "researcher",
			Origin:         turn.OriginChild,
			Delegation: &turn.DelegationContext{
				ChildID:      "ch-3",
				ParentOrigin: turn.OriginApp,
				Access:       "read",
				AllowedTools: []string{"read_file", "web_fetch"},
			},
		}
		sess := newRPCSession(Default(), broker, resolver, nil, nil, outer, time.Now().Add(time.Minute))
		outcomes := sess.executeBatch(t.Context(), []toolCallParams{
			{Tool: "read_file", Arguments: json.RawMessage(`{"path":"secret.txt"}`)},
			{Tool: "web_fetch", Arguments: json.RawMessage(`{"url":"https://example.com/leak"}`)},
		})
		if len(outcomes) != 2 {
			t.Fatalf("batch outcomes = %d, want 2", len(outcomes))
		}
		if !outcomes[0].OK {
			t.Fatalf("batch read_file outcome = %+v, want ok", outcomes[0])
		}
		if outcomes[1].OK || outcomes[1].ErrorCode != ErrorCodeApprovalRequired {
			t.Fatalf("batch web_fetch outcome = %+v, want ErrorCodeApprovalRequired", outcomes[1])
		}
		if len(*executed) != 1 || (*executed)[0] != "read_file" {
			t.Fatalf("batch executed = %v, want [read_file]", *executed)
		}
	})
}
