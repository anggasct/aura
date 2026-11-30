package runtimeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"iter"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	"github.com/anggasct/aura/internal/platform/turn/turntest"
)

type recordingExecutor struct {
	inner *turntest.FakeExecutor
	mu    sync.Mutex
	seen  []turn.TurnRequest
}

func (r *recordingExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	r.mu.Lock()
	r.seen = append(r.seen, *req)
	r.mu.Unlock()
	return r.inner.Execute(ctx, req)
}

func (r *recordingExecutor) requests() []turn.TurnRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]turn.TurnRequest(nil), r.seen...)
}

func acceptedPayloadOf(t *testing.T, db *sql.DB, turnID string) []byte {
	t.Helper()
	var payload []byte
	if err := db.QueryRowContext(context.Background(), `SELECT payload_json FROM runtime_event WHERE turn_id = ? AND kind = ?`, turnID, turn.EventKindTurnAccepted).Scan(&payload); err != nil {
		t.Fatalf("read accepted payload: %v", err)
	}
	return payload
}

type stubPersonas map[string]turn.PersonaFingerprint

func (s stubPersonas) Fingerprint(agentID string) (turn.PersonaFingerprint, bool) {
	fingerprint, ok := s[agentID]
	return fingerprint, ok
}

func (s stubPersonas) Knowledge(string, principal.Class) []string { return nil }

func (s stubPersonas) KnowledgeContextMode(string) string { return "" }

func (s stubPersonas) Message(string, string) string { return "" }

func personaFixture(agentID, soul string) turn.PersonaFingerprint {
	return turn.PersonaFingerprint{AgentID: agentID, SoulSHA256: soul, ToolsSHA256: "tools-" + agentID, ModelRoute: "primary"}
}

func acceptedPersona(t *testing.T, payload []byte) (string, *turn.PersonaFingerprint) {
	t.Helper()
	var decoded struct {
		AgentID string                   `json:"agent_id"`
		Persona *turn.PersonaFingerprint `json:"persona_fingerprint"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode accepted payload %s: %v", payload, err)
	}
	return decoded.AgentID, decoded.Persona
}

func TestAcceptStampsEnvelopePersonaAndFingerprint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := &recordingExecutor{inner: turntest.NewFakeExecutor([]turntest.FakeStep{jsonStep(turn.EventKindMessageCompleted)})}
		personas := stubPersonas{"main": personaFixture("main", "soul-main"), "kuma": personaFixture("kuma", "soul-kuma")}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), DefaultAgentID: "main", Personas: personas}, executor)
		env := sampleEnvelope("conv-1", "msg-1")
		env.AgentID = "kuma"
		env.ConversationID = "kuma/telegram/conv-1"
		mustCreateSession(t, db, env.ConversationID)

		ref, err := engine.Accept(context.Background(), env)
		if err != nil {
			t.Fatalf("Accept: %v", err)
		}
		waitFor(t, func() bool { return terminalCount(t, db, ref.TurnID) == 1 })
		if got := executor.requests(); len(got) != 1 || got[0].AgentID != "kuma" || got[0].Persona == nil || got[0].Persona.SoulSHA256 != "soul-kuma" {
			t.Fatalf("executor requests = %+v, want one kuma turn with its fingerprint", got)
		}
		agentID, persona := acceptedPersona(t, acceptedPayloadOf(t, db, ref.TurnID))
		if agentID != "kuma" || persona == nil || *persona != personas["kuma"] {
			t.Fatalf("accepted persona = %q %+v, want kuma fingerprint", agentID, persona)
		}
	})
}

func TestRunDefaultsPersonaAndRejectsUnknown(t *testing.T) {
	executor := turntest.NewFakeExecutor([]turntest.FakeStep{jsonStep(turn.EventKindMessageCompleted)})
	personas := stubPersonas{"main": personaFixture("main", "soul-main")}
	engine, db, _ := newTestRuntime(t, Deps{Config: Default(), DefaultAgentID: "main", Personas: personas}, executor)
	mustCreateSession(t, db, "session-a")

	events, err := collect(t, engine, sampleRequest("session-a", "turn-default"))
	if err != nil {
		t.Fatalf("default turn: %v", err)
	}
	if agentID, persona := acceptedPersona(t, events[0].Payload); agentID != "main" || persona == nil || persona.SoulSHA256 != "soul-main" {
		t.Fatalf("default accepted payload = %s, want main fingerprint", events[0].Payload)
	}

	req := sampleRequest("session-a", "turn-unknown")
	req.AgentID = "ghost"
	_, err = collect(t, engine, req)
	if !fault.HasCode(err, turn.ErrorCodePersonaNotFound) {
		t.Fatalf("unknown persona error = %v, want persona_not_found", err)
	}
	if got := eventCountByKind(t, db, "turn-unknown", turn.EventKindTurnAccepted); got != 0 {
		t.Fatalf("unknown persona journaled %d accepted events", got)
	}
}

func TestDurableDescriptorKeepsAcceptedPersona(t *testing.T) {
	req := sampleRequest("session-a", "turn-0")
	req.AgentID = "kuma"
	accepted := personaFixture("kuma", "soul-v1")
	req.Persona = &accepted
	payload, err := json.Marshal(turnDescriptorFromRequest(req))
	if err != nil {
		t.Fatalf("marshal descriptor: %v", err)
	}
	var desc struct {
		AgentID string                   `json:"agent_id"`
		Persona *turn.PersonaFingerprint `json:"persona_fingerprint"`
	}
	if err := json.Unmarshal(payload, &desc); err != nil || desc.Persona == nil {
		t.Fatalf("descriptor %s does not persist the fingerprint: %v", payload, err)
	}

	engine, _, _ := newTestRuntime(t, Deps{Config: Default(), DefaultAgentID: "main", Personas: stubPersonas{"kuma": personaFixture("kuma", "soul-v2")}}, turntest.NewFakeExecutor(nil))
	var stored runtimesessions.Descriptor
	if err := json.Unmarshal(payload, &stored); err != nil {
		t.Fatalf("unmarshal descriptor: %v", err)
	}
	resumed := turnRequestFromDescriptor(&stored)
	if err := engine.stampPersona(resumed); err != nil {
		t.Fatalf("stampPersona: %v", err)
	}
	if resumed.AgentID != "kuma" || resumed.Persona == nil || resumed.Persona.SoulSHA256 != "soul-v1" {
		t.Fatalf("resumed persona = %q %+v, want the accepted soul-v1 fingerprint", resumed.AgentID, resumed.Persona)
	}
}

type knowledgeModePersonas struct {
	stubPersonas
	collections []string
	mode        string
}

func (p knowledgeModePersonas) Knowledge(string, principal.Class) []string { return p.collections }

func (p knowledgeModePersonas) KnowledgeContextMode(string) string { return p.mode }

func TestDurableDescriptorKnowledgeContextModeRoundTripAndLegacyDefault(t *testing.T) {
	personas := knowledgeModePersonas{
		stubPersonas: stubPersonas{"kuma": personaFixture("kuma", "soul-v1")},
		collections:  []string{"notes"},
		mode:         turn.KnowledgeContextModeOnDemand,
	}
	engine, _, _ := newTestRuntime(t, Deps{Config: Default(), DefaultAgentID: "kuma", Personas: personas}, turntest.NewFakeExecutor(nil))

	req := sampleRequest("session-a", "turn-on-demand")
	req.AgentID = "kuma"
	if err := engine.stampPersona(req); err != nil {
		t.Fatalf("stampPersona: %v", err)
	}
	if req.KnowledgeContextMode != turn.KnowledgeContextModeOnDemand {
		t.Fatalf("stamped KnowledgeContextMode = %q, want %q", req.KnowledgeContextMode, turn.KnowledgeContextModeOnDemand)
	}
	payload, err := json.Marshal(turnDescriptorFromRequest(req))
	if err != nil {
		t.Fatalf("marshal descriptor: %v", err)
	}
	var stored runtimesessions.Descriptor
	if err := json.Unmarshal(payload, &stored); err != nil {
		t.Fatalf("unmarshal descriptor: %v", err)
	}
	resumed := turnRequestFromDescriptor(&stored)
	if resumed.KnowledgeContextMode != turn.KnowledgeContextModeOnDemand {
		t.Fatalf("resumed KnowledgeContextMode = %q, want %q", resumed.KnowledgeContextMode, turn.KnowledgeContextModeOnDemand)
	}

	stored.KnowledgeContextMode = ""
	legacyResumed := turnRequestFromDescriptor(&stored)
	if legacyResumed.KnowledgeContextMode != turn.KnowledgeContextModeAuto {
		t.Fatalf("legacy resumed KnowledgeContextMode = %q, want %q", legacyResumed.KnowledgeContextMode, turn.KnowledgeContextModeAuto)
	}

	webReq := sampleRequest("session-a", "turn-web-only")
	webReq.AgentID = "kuma"
	webReq.WebOnly = true
	if err := engine.stampPersona(webReq); err != nil {
		t.Fatalf("stampPersona(WebOnly): %v", err)
	}
	if len(webReq.Knowledge) != 0 || webReq.KnowledgeContextMode != "" {
		t.Fatalf("WebOnly stamped knowledge=%v mode=%q, want empty", webReq.Knowledge, webReq.KnowledgeContextMode)
	}
	webDesc := turnDescriptorFromRequest(webReq)
	webResumed := turnRequestFromDescriptor(&webDesc)
	if webResumed.KnowledgeContextMode != "" {
		t.Fatalf("WebOnly resumed KnowledgeContextMode = %q, want empty", webResumed.KnowledgeContextMode)
	}
}
