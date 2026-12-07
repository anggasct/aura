package approval

import (
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestRenderCardIncludesSpecialistAttribution(t *testing.T) {
	t.Parallel()
	def := &auraagent.Definition{ID: "finance", Name: "Finance"}
	rendered := RenderCard(&Prompt{
		ToolName:    "write_file",
		ToolVersion: "v1",
		SessionID:   "child:ch_123",
		TurnID:      "ch_123:g1",
		PrincipalID: principal.OwnerID,
		Arguments:   `{"path":"budget.csv"}`,
		Delegation: &turn.DelegationContext{
			ChildID:           "ch_123",
			ParentSessionID:   "sess-main",
			ParentAgentID:     "main",
			SpecialistAgentID: "finance",
			SpecialistName:    "Finance",
			TaskSummary:       "Prepare Q4 tax summary",
		},
	}, CardOptions{Persona: def})

	if !strings.Contains(rendered.Header, "Specialist: Finance (finance)") {
		t.Fatalf("Header missing specialist attribution:\n%s", rendered.Header)
	}
	if !strings.Contains(rendered.Header, "Delegated task (ch_123): Prepare Q4 tax summary") {
		t.Fatalf("Header missing delegated task attribution:\n%s", rendered.Header)
	}

	sameName := RenderCard(&Prompt{
		ToolName:    "write_file",
		ToolVersion: "v1",
		SessionID:   "child:ch_456",
		PrincipalID: principal.OwnerID,
		Arguments:   "{}",
		Delegation: &turn.DelegationContext{
			ChildID:           "ch_456",
			SpecialistAgentID: "researcher",
			SpecialistName:    "researcher",
		},
	}, CardOptions{})
	if !strings.Contains(sameName.Header, "Specialist: researcher") || strings.Contains(sameName.Header, "(researcher)") {
		t.Fatalf("Header should not duplicate identical specialist name/id:\n%s", sameName.Header)
	}
}
