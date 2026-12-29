package profile

import (
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestGeneralGetsNoProfileFacts(t *testing.T) {
	reg := &countingRegistry{fakeRegistry: newFakeRegistry()}
	svc, err := NewService(reg, ServiceOptions{MinConfidence: 0.70})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.SetFact(t.Context(), principal.OwnerID, "workflow", "editor", "neovim", nil, time.Now().UTC()); err != nil {
		t.Fatalf("SetFact: %v", err)
	}
	mod := &Module{service: svc, maxFacts: 10, maxTokens: 1024}
	blocks, err := mod.TurnContext(t.Context(), &turn.TurnRequest{
		TurnID: "turn-1", SessionID: "session-1", AgentID: auraagent.GeneralID,
		PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner, Origin: turn.OriginTerminal,
	})
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 0 || reg.searchCalls != 0 {
		t.Fatalf("blocks = %+v after %d searches, want none", blocks, reg.searchCalls)
	}
}
