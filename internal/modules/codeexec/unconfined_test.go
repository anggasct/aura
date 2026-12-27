package codeexec

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestCodeExecRoutesToUnconfinedRunnerForOwnerOnly(t *testing.T) {
	rig := newRig(t, nil)
	runner, err := NewRunner(&Options{
		Store:     rig.store,
		Verified:  rig.set,
		Artifacts: rig.sink,
		RunRoot:   rig.runRoot,
		Limits:    rigLimits(),
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	var confinedCalls, unconfinedCalls atomic.Int32
	runner.sandbox = func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
		confinedCalls.Add(1)
		return sandbox.Result{ExitCode: 0, Stdout: "confined"}, nil
	}
	runner.unconfinedSandbox = func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
		unconfinedCalls.Add(1)
		return sandbox.Result{ExitCode: 0, Stdout: "unconfined"}, nil
	}

	argsJSON := json.RawMessage(`{"runtime":"python","source":"print(1)"}`)
	adapter := runner.Adapter()

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       ToolName,
		ToolVersion:    toolVersion,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		SessionID:      "sess-1",
		RequestID:      "req-1",
		Arguments:      argsJSON,
	}, approval.Constraints{}); err != nil {
		t.Fatalf("adapter(owner): %v", err)
	}
	if unconfinedCalls.Load() != 1 || confinedCalls.Load() != 0 {
		t.Fatalf("owner calls: unconfined=%d confined=%d, want 1/0", unconfinedCalls.Load(), confinedCalls.Load())
	}

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       ToolName,
		ToolVersion:    toolVersion,
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		SessionID:      "sess-2",
		RequestID:      "req-2",
		Arguments:      argsJSON,
	}, approval.Constraints{}); err != nil {
		t.Fatalf("adapter(trusted): %v", err)
	}
	if unconfinedCalls.Load() != 1 || confinedCalls.Load() != 1 {
		t.Fatalf("trusted calls: unconfined=%d confined=%d, want 1/1", unconfinedCalls.Load(), confinedCalls.Load())
	}

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       ToolName,
		ToolVersion:    toolVersion,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginWebhook,
		SessionID:      "sess-3",
		RequestID:      "req-3",
		Arguments:      argsJSON,
	}, approval.Constraints{}); err != nil {
		t.Fatalf("adapter(webhook): %v", err)
	}
	if unconfinedCalls.Load() != 1 || confinedCalls.Load() != 2 {
		t.Fatalf("webhook calls: unconfined=%d confined=%d, want 1/2", unconfinedCalls.Load(), confinedCalls.Load())
	}

	if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       ToolName,
		ToolVersion:    toolVersion,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		SessionID:      "sess-4",
		RequestID:      "req-4",
		Arguments:      argsJSON,
		Delegation: &turn.DelegationContext{
			ChildID:         "c1",
			Access:          "write",
			ConfinedWorkDir: t.TempDir(),
		},
	}, approval.Constraints{}); err != nil {
		t.Fatalf("adapter(confined child): %v", err)
	}
	if unconfinedCalls.Load() != 1 || confinedCalls.Load() != 3 {
		t.Fatalf("confined child calls: unconfined=%d confined=%d, want 1/3", unconfinedCalls.Load(), confinedCalls.Load())
	}
}
