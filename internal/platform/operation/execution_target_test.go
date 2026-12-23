package operation

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestAgentCallClonesExecutionTarget(t *testing.T) {
	t.Parallel()

	direct := &turn.ExecutionTarget{
		ProjectID: "proj_direct",
		Folders:   []turn.ResolvedProjectFolder{{Alias: "repo", RootPath: "/srv/repo"}},
	}
	req := &toolbroker.ToolRequest{
		SessionID:       "sess-1",
		ExecutionTarget: direct,
	}
	call := agentCall(req)
	if call.Caller.ExecutionTarget == nil || call.Caller.ExecutionTarget.ProjectID != "proj_direct" {
		t.Fatalf("Caller.ExecutionTarget = %+v, want proj_direct", call.Caller.ExecutionTarget)
	}
	if len(call.Caller.ExecutionTarget.Folders) != 1 || call.Caller.ExecutionTarget.Folders[0].RootPath != "/srv/repo" {
		t.Fatalf("Caller.ExecutionTarget.Folders = %+v", call.Caller.ExecutionTarget.Folders)
	}
	direct.ProjectID = "mutated"
	if call.Caller.ExecutionTarget.ProjectID != "proj_direct" {
		t.Fatal("Caller.ExecutionTarget must be a deep clone isolated from request mutation")
	}

	delegReq := &toolbroker.ToolRequest{
		SessionID: "sess-2",
		Delegation: &turn.DelegationContext{
			ExecutionTarget: &turn.ExecutionTarget{ProjectID: "proj_deleg"},
		},
	}
	delegCall := agentCall(delegReq)
	if delegCall.Caller.ExecutionTarget == nil || delegCall.Caller.ExecutionTarget.ProjectID != "proj_deleg" {
		t.Fatalf("delegation fallback ExecutionTarget = %+v, want proj_deleg", delegCall.Caller.ExecutionTarget)
	}
}
