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

func TestTTYRendererCommandCenterSnapshotCollapsesNewlinesAndANSI(t *testing.T) {
	out := &bufferTTYOutput{}
	r := NewTTYRenderer(TTYOptions{
		Out:     out,
		Styling: true,
	})
	r.Begin()

	raw, err := json.Marshal(cc.CommandCenterSnapshot{
		RunID: "cc-2",
		Title: "Mission",
		Focus: "Line one\n\x1b[31mLine two\x1b[0m  three",
		State: cc.RunStateRunning,
		Steps: []cc.RunStep{
			{
				Position:    1,
				Title:       "Step\nwith \x1b[2Jnewlines",
				Status:      cc.StepInProgress,
				OwnerWorker: "spec\n1",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	r.Observe(Event{Kind: "commandcenter.snapshot", Payload: raw})
	if err := r.paint(t.Context()); err != nil {
		t.Fatalf("paint: %v", err)
	}

	if len(r.progress) != 2 {
		t.Fatalf("len(r.progress) = %d, want 2 (%v)", len(r.progress), r.progress)
	}
	for i, line := range r.progress {
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("progress[%d] contains newline: %q", i, line)
		}
		if strings.Contains(line, "\x1b") {
			t.Fatalf("progress[%d] contains ANSI escape: %q", i, line)
		}
	}
	if r.progress[0] != "focus: Line one Line two three" {
		t.Fatalf("focus line = %q, want collapsed single line", r.progress[0])
	}
	if r.progress[1] != "⏳ Step with newlines [spec 1]" {
		t.Fatalf("step line = %q, want collapsed single line", r.progress[1])
	}
	if gotNewlines := strings.Count(out.buf.String(), "\n"); gotNewlines != r.frameLines {
		t.Fatalf("emitted newlines = %d, frameLines = %d (must match for ANSI rewind)", gotNewlines, r.frameLines)
	}
}
