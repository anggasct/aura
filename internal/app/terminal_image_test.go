package app

import (
	"context"
	"encoding/json"
	"iter"
	"testing"

	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type captureEngine struct {
	got *turn.TurnRequest
}

func (c *captureEngine) Run(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	c.got = req
	return func(yield func(turn.Event, error) bool) {}
}

func TestTerminalRunnerPreservesImageParts(t *testing.T) {
	t.Parallel()
	engine := &captureEngine{}
	runner, err := terminal.NewRuntimeRunner(engine, "")
	if err != nil {
		t.Fatalf("NewRuntimeRunner: %v", err)
	}
	envelope := json.RawMessage(`{"kind":"image_ref.v1"}`)
	req := &terminal.Request{
		SessionID:   "sess-1",
		PrincipalID: "owner",
		Parts: []terminal.Input{
			{Text: "look"},
			{Image: envelope},
		},
	}
	for range runner.Run(t.Context(), req) {
	}
	if engine.got == nil {
		t.Fatal("engine never received request")
	}
	if len(engine.got.Parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(engine.got.Parts))
	}
	if engine.got.Parts[0].Text != "look" {
		t.Errorf("text part = %q", engine.got.Parts[0].Text)
	}
	if string(engine.got.Parts[1].Image) != string(envelope) {
		t.Errorf("image envelope lost: %s", engine.got.Parts[1].Image)
	}
}
