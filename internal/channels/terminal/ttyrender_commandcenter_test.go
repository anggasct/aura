package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
)

type bufferTTYOutput struct {
	buf bytes.Buffer
}

func (b *bufferTTYOutput) WriteContext(_ context.Context, p []byte) (int, error) {
	return b.buf.Write(p)
}

func (b *bufferTTYOutput) Close() error { return nil }

func TestTTYRendererCommandCenterSnapshotNoColorAndBounded(t *testing.T) {
	out := &bufferTTYOutput{}
	r := NewTTYRenderer(TTYOptions{
		Out:     out,
		Styling: false,
	})
	r.Begin()

	steps := make([]cc.RunStep, 0, 12)
	for i := 1; i <= 12; i++ {
		st := cc.StepPending
		if i <= 2 {
			st = cc.StepDone
		} else if i <= 4 {
			st = cc.StepInProgress
		}
		steps = append(steps, cc.RunStep{
			Position:    i,
			Title:       "Step item",
			Status:      st,
			OwnerWorker: "spec-1",
		})
	}
	raw, err := json.Marshal(cc.CommandCenterSnapshot{
		RunID: "cc-1",
		Title: "Mission",
		Focus: "Running parallel checks",
		State: cc.RunStateRunning,
		Steps: steps,
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	r.Observe(Event{Kind: "commandcenter.snapshot", Payload: raw})
	if err := r.paint(t.Context()); err != nil {
		t.Fatalf("paint: %v", err)
	}

	rendered := out.buf.String()
	if strings.Contains(rendered, "\x1b[") {
		t.Fatalf("NO_COLOR render emitted ANSI escapes: %q", rendered)
	}
	if !strings.Contains(rendered, "focus: Running parallel checks") {
		t.Fatalf("expected focus line in:\n%s", rendered)
	}
	if len(r.progress) > maxProgressLines {
		t.Fatalf("progress lines = %d, want <= %d", len(r.progress), maxProgressLines)
	}
}
