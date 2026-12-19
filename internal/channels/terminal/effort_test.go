package terminal

import (
	"context"
	"iter"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type captureRuntime struct {
	reqs []*turn.TurnRequest
}

func (c *captureRuntime) Run(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	c.reqs = append(c.reqs, req)
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{Kind: turn.EventKindTurnCompleted, TurnID: "t1"}, nil)
	}
}

func TestRuntimeRunnerForwardsEffortHint(t *testing.T) {
	rt := &captureRuntime{}
	runner, err := NewRuntimeRunner(rt, "main")
	if err != nil {
		t.Fatalf("NewRuntimeRunner: %v", err)
	}
	for _, err := range runner.Run(t.Context(), &Request{
		SessionID:   "main/terminal/s1",
		PrincipalID: "owner",
		Parts:       []Input{{Text: "hello"}},
		EffortHint:  runtimeingress.EffortMax,
	}) {
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	if len(rt.reqs) != 1 || rt.reqs[0].EffortHint != runtimeingress.EffortMax {
		t.Fatalf("reqs = %+v, want EffortHint=max", rt.reqs)
	}
}

func TestConsoleEffortCommandForwardsEffortHint(t *testing.T) {
	_, _, runner, spy := runCommands(t, newFakeSessions(), "/effort high solve this\n")
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(runner.calls))
	}
	req := runner.calls[0]
	if req.EffortHint != runtimeingress.EffortHigh {
		t.Errorf("EffortHint = %q, want high", req.EffortHint)
	}
	if len(req.Parts) != 1 || req.Parts[0].Text != "solve this" {
		t.Errorf("Parts = %+v, want [{Text: solve this}]", req.Parts)
	}
	if len(spy.seen) != 1 || spy.seen[0] != (recordedCommand{"effort", "terminal", "owner", "ok"}) {
		t.Errorf("observed = %+v, want effort/terminal/owner/ok", spy.seen)
	}
}
