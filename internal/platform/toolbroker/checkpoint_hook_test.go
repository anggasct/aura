package toolbroker_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestBrokerBeforeFirstWorkspaceMutationHook(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32

	broker, err := toolbroker.New(&toolbroker.Options{
		Policy: approval.Policy{
			Version: "test-v1",
			Rules:   map[string]approval.Rule{},
		},
		BeforeFirstWorkspaceMutation: func(_ context.Context, _ *toolbroker.ToolRequest) error {
			calls.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	noopAdapter := func(_ context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{
			ToolName:    req.ToolName,
			ToolVersion: tools.Version,
			Class:       toolbroker.ResultOK,
			Output:      json.RawMessage(`{"ok":true}`),
		}, nil
	}
	for _, name := range []string{"read_file", "write_file", "edit_file"} {
		if err := broker.RegisterTool(&tools.Definition{
			Name:      name,
			Version:   tools.Version,
			Schema:    []byte(`{"type":"object"}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}, noopAdapter, &approval.Rule{
			ToolName:     name,
			ToolVersion:  tools.Version,
			AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput},
		}); err != nil {
			t.Fatalf("RegisterTool %s: %v", name, err)
		}
	}

	baseReq := func(toolName, turnID string) *toolbroker.ToolRequest {
		return &toolbroker.ToolRequest{
			RequestID:      "req-" + toolName + "-" + turnID,
			SessionID:      "sess-1",
			TurnID:         turnID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Trust:          approval.TrustOwnerInput,
			Origin:         turn.OriginTerminal,
			ToolName:       toolName,
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{}`),
		}
	}

	if _, err := broker.Execute(t.Context(), baseReq("read_file", "turn-1")); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("read_file triggered checkpoint %d times, want 0", calls.Load())
	}

	delegated := baseReq("write_file", "turn-1")
	delegated.Delegation = &turn.DelegationContext{ChildID: "child-1"}
	if _, err := broker.Execute(t.Context(), delegated); err != nil {
		t.Fatalf("delegated write_file: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("delegated write_file triggered checkpoint %d times, want 0", calls.Load())
	}

	if _, err := broker.Execute(t.Context(), baseReq("write_file", "turn-1")); err != nil {
		t.Fatalf("first write_file: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("first write_file triggered checkpoint %d times, want 1", calls.Load())
	}

	if _, err := broker.Execute(t.Context(), baseReq("edit_file", "turn-1")); err != nil {
		t.Fatalf("second mutating tool in same turn: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("second mutating tool in same turn triggered checkpoint %d times, want 1", calls.Load())
	}

	if _, err := broker.Execute(t.Context(), baseReq("write_file", "turn-2")); err != nil {
		t.Fatalf("mutating tool in new turn: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("new turn triggered checkpoint %d times, want 2", calls.Load())
	}
}
