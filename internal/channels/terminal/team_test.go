package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
)

type stubTerminalOwnerQuestionResolver struct {
	mu       sync.Mutex
	answered map[string]string
}

func (s *stubTerminalOwnerQuestionResolver) AnswerOwnerQuestion(_ context.Context, tokenID, answer, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answered == nil {
		s.answered = make(map[string]string)
	}
	s.answered[tokenID] = answer
	return nil
}

func (s *stubTerminalOwnerQuestionResolver) CancelOwnerQuestion(context.Context, string) error {
	return nil
}

type bufferTTYOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *bufferTTYOutput) WriteContext(_ context.Context, p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *bufferTTYOutput) Close() error { return nil }

func (b *bufferTTYOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestTerminalStaffClarificationBridgeConcurrentAndClose(t *testing.T) {
	t.Parallel()
	res := &stubTerminalOwnerQuestionResolver{}
	bridge := NewStaffClarificationBridge(res)

	p1 := kitclarify.OwnerQuestionPrompt{
		TokenID:         "tok-term-1",
		ChildID:         "ch-1",
		ParentSessionID: "sess-1",
		PersonaName:     "Reviewer",
		Question:        "Check strict API mode?",
		ContextSummary:  "Reviewing OpenAPI types",
		State:           "pending",
	}
	p2 := kitclarify.OwnerQuestionPrompt{
		TokenID:         "tok-term-2",
		ChildID:         "ch-2",
		ParentSessionID: "sess-1",
		PersonaName:     "Coder",
		Question:        "Keep compatibility alias?",
		State:           "pending",
	}
	bridge.Enqueue(&p1)
	bridge.Enqueue(&p2)

	pending := bridge.PendingForSession("sess-1")
	if len(pending) != 2 {
		t.Fatalf("PendingForSession len = %d, want 2", len(pending))
	}
	rendered := formatTerminalStaffPrompt(&p1)
	for _, want := range []string{"Reviewer", "tok-term-1", "Check strict API mode?", "/staff answer tok-term-1"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("formatted prompt missing %q in:\n%s", want, rendered)
		}
	}

	if err := bridge.Answer(t.Context(), "tok-term-1", "Yes, strict"); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	pending = bridge.PendingForSession("sess-1")
	if len(pending) != 1 || pending[0].TokenID != "tok-term-2" {
		t.Fatalf("pending after Answer = %+v", pending)
	}
	bridge.Close("tok-term-2")
	if len(bridge.PendingForSession("sess-1")) != 0 {
		t.Fatalf("expected no pending questions after Close")
	}
}

func TestTTYRendererTeamChecklistEvent(t *testing.T) {
	t.Parallel()
	out := &bufferTTYOutput{}
	r := NewTTYRenderer(TTYOptions{
		Out:     out,
		Styling: false,
	})
	r.Begin()

	raw, err := json.Marshal(TeamChecklistSnapshot{
		SessionID: "sess-1",
		Title:     "Team Audit",
		Focus:     "Team Audit",
		State:     "working",
		Steps: []TeamChecklistStep{
			{Title: "Check API", Status: "done", OwnerWorker: "Reviewer"},
			{Title: "Update docs", Status: "in_progress", OwnerWorker: "Coder"},
		},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	r.Observe(Event{Kind: "team.checklist", Payload: raw})
	if err := r.paint(t.Context()); err != nil {
		t.Fatalf("paint: %v", err)
	}

	rendered := out.String()
	for _, want := range []string{"focus: Team Audit", "✓ Check API [Reviewer]", "⏳ Update docs [Coder]"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("TTY team checklist missing %q in:\n%s", want, rendered)
		}
	}
}
