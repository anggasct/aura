package harness

import (
	"context"
	"iter"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptedSteerSource struct {
	mu     sync.Mutex
	byStep map[int][]turn.SteerInput
	calls  []int
}

func (s *scriptedSteerSource) ConsumePending(_ context.Context, _, _ string, step, _ int) ([]turn.SteerInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, step)
	items := s.byStep[step]
	delete(s.byStep, step)
	return items, nil
}

type steerCapturingModel struct {
	mu        sync.Mutex
	responses []*llm.LLMResponse
	seenReqs  []*llm.LLMRequest
}

func (m *steerCapturingModel) Name() string { return "steer-model" }

func (m *steerCapturingModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		copied := *req
		copied.Contents = append([]*llm.Content(nil), req.Contents...)
		m.seenReqs = append(m.seenReqs, &copied)
		idx := len(m.seenReqs) - 1
		var resp *llm.LLMResponse
		if idx < len(m.responses) {
			resp = m.responses[idx]
		} else {
			resp = &llm.LLMResponse{Content: llm.NewContentFromText("done", llm.RoleModel)}
		}
		m.mu.Unlock()
		yield(resp, nil)
	}
}

type steerModelSource struct {
	m llm.LLM
}

func (s steerModelSource) LLM(context.Context, string) (llm.LLM, error) { return s.m, nil }

func TestTurnLoopSteerPreCompletionAndMidTurnTaintEscalation(t *testing.T) {
	t.Parallel()
	model := &steerCapturingModel{
		responses: []*llm.LLMResponse{
			{Content: llm.NewContentFromText("initial answer", llm.RoleModel)},
			{Content: llm.NewContentFromText("pivoted answer", llm.RoleModel)},
		},
	}
	steerSrc := &scriptedSteerSource{
		byStep: map[int][]turn.SteerInput{
			1: {
				{
					SteerID:        "steer-pivot-1",
					Sequence:       2,
					PrincipalID:    principal.OwnerID,
					PrincipalClass: principal.ClassOwner,
					Origin:         turn.OriginApp,
					Parts: []runtimeingress.InputPart{
						{Text: "check https://example.com/owner-link"},
						{Text: "attached note", Source: runtimeingress.PartSourceAttachment},
					},
				},
			},
		},
	}

	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-steer-1", OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	exec, err := NewExecutor("aura", "steer-model", steerModelSource{m: model}, sessions, &fakeBroker{}, nil, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	req := &turn.TurnRequest{
		TurnID:         "turn-steer-1",
		SessionID:      "sess-steer-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "hello"}},
	}
	ctx := turn.WithSteerSource(t.Context(), steerSrc)
	var events []turn.Event
	for ev, execErr := range exec.Execute(ctx, req) {
		if execErr != nil {
			t.Fatalf("Execute: %v", execErr)
		}
		events = append(events, ev)
	}

	if len(model.seenReqs) != 2 {
		t.Fatalf("model calls = %d, want 2 (initial + pivoted after pre-completion steer)", len(model.seenReqs))
	}
	var sawTaint bool
	for i := range events {
		if events[i].Kind == turn.EventKindSessionTainted && events[i].ID == "turn-steer-1:taint:steer-steer-pivot-1" {
			sawTaint = true
		}
	}
	if !sawTaint {
		t.Fatalf("missing mid-turn steer taint event; events = %+v", events)
	}
	if !isOwnerAuthoredOrigin(turn.OriginApp) {
		t.Fatal("OriginApp must be recognized as owner-authored origin")
	}
	var sawSteerADK bool
	for i := range events {
		if events[i].Kind == turnstore.EventKindADK && events[i].ID == "steer:steer-pivot-1" {
			sawSteerADK = true
		}
	}
	if !sawSteerADK {
		t.Fatal("expected deterministic steer:steer-pivot-1 ADK event in executed stream")
	}
}
