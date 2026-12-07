package terminal

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestRenderApprovalCardIncludesSpecialistAttribution(t *testing.T) {
	t.Parallel()
	rendered := renderApprovalCard(&ApprovalCard{
		ToolName:    "exec",
		ToolVersion: "v1",
		SessionID:   "child:ch_9",
		PrincipalID: "local-owner",
		Arguments:   `{"command":["go","test"]}`,
		Delegation: &turn.DelegationContext{
			ChildID:           "ch_9",
			SpecialistAgentID: "engineer",
			SpecialistName:    "Engineer",
			TaskSummary:       "Run package tests",
		},
	}, 0)

	if !strings.Contains(rendered, "specialist: Engineer (engineer)") {
		t.Fatalf("rendered card missing specialist line:\n%s", rendered)
	}
	if !strings.Contains(rendered, "delegated task (ch_9): Run package tests") {
		t.Fatalf("rendered card missing delegated task line:\n%s", rendered)
	}
}
