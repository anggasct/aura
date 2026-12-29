package runtimeengine

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/turn"
	turntest "github.com/anggasct/aura/internal/platform/turn/turntest"
)

func TestTheWorkerOnlyRunsDelegatedTasks(t *testing.T) {
	personas := stubPersonas{
		agent.DefaultID: personaFixture(agent.DefaultID, "main"),
		agent.GeneralID: personaFixture(agent.GeneralID, "worker"),
	}
	engine, _, _ := newTestRuntime(t, Deps{Config: Default(), DefaultAgentID: agent.DefaultID, Personas: personas}, turntest.NewFakeExecutor(nil))

	direct := sampleRequest("session-a", "turn-direct")
	direct.AgentID, direct.Origin = agent.GeneralID, turn.OriginApp
	if err := engine.stampPersona(direct); err == nil {
		t.Fatal("a chat turn ran as General")
	}

	open := sampleRequest("session-b", "turn-open")
	open.AgentID, open.Origin = "engineer", turn.OriginChild
	accepted := personaFixture("engineer", "old")
	open.Persona = &accepted
	if err := engine.stampPersona(open); err != nil {
		t.Fatalf("stampPersona: %v", err)
	}
	if open.AgentID != agent.GeneralID || open.Persona.SoulSHA256 != "worker" {
		t.Fatalf("open task runs as %q %+v, want General", open.AgentID, open.Persona)
	}

	chat := sampleRequest("session-c", "turn-chat")
	chat.AgentID, chat.Origin = "engineer", turn.OriginApp
	if err := engine.stampPersona(chat); err == nil {
		t.Fatal("a chat with a retired persona was accepted")
	}
}
