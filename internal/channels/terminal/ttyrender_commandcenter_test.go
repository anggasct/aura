package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"strings"
	"sync"
	"testing"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
)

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

	rendered := out.String()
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
	if gotNewlines := strings.Count(out.String(), "\n"); gotNewlines != r.frameLines {
		t.Fatalf("emitted newlines = %d, frameLines = %d (must match for ANSI rewind)", gotNewlines, r.frameLines)
	}
}

type stubCommandCenterHub struct {
	mu         sync.Mutex
	observers  map[int]cc.HubObserver
	nextID     int
	subscribed chan struct{}
}

func newStubCommandCenterHub() *stubCommandCenterHub {
	return &stubCommandCenterHub{
		observers:  make(map[int]cc.HubObserver),
		subscribed: make(chan struct{}, 1),
	}
}

func (h *stubCommandCenterHub) Subscribe(_ string, obs cc.HubObserver) func() {
	h.mu.Lock()
	id := h.nextID
	h.nextID++
	h.observers[id] = obs
	h.mu.Unlock()
	select {
	case h.subscribed <- struct{}{}:
	default:
	}
	return func() {
		h.mu.Lock()
		delete(h.observers, id)
		h.mu.Unlock()
	}
}

func (h *stubCommandCenterHub) publish(ctx context.Context, snap *cc.CommandCenterSnapshot) {
	h.mu.Lock()
	obs := make([]cc.HubObserver, 0, len(h.observers))
	for _, o := range h.observers {
		obs = append(obs, o)
	}
	h.mu.Unlock()
	for _, o := range obs {
		o.OnSnapshot(ctx, snap)
	}
}

func (h *stubCommandCenterHub) observerCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.observers)
}

type ccHookRunner struct {
	onRun func(ctx context.Context, req *Request)
}

func (r ccHookRunner) Run(ctx context.Context, req *Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if r.onRun != nil {
			r.onRun(ctx, req)
		}
		if !yield(Event{Kind: "message.completed", Payload: json.RawMessage(`{"text":"All done"}`)}, nil) {
			return
		}
		yield(Event{Kind: "turn.completed"}, nil)
	}
}

type ccStubSessions struct {
	id string
}

func (s ccStubSessions) Create(_ context.Context, owner, _ string) (Session, error) {
	return Session{ID: s.id, OwnerID: owner}, nil
}

func (s ccStubSessions) Get(_ context.Context, id string) (Session, error) {
	return Session{ID: id, OwnerID: "owner"}, nil
}

func (s ccStubSessions) ListEvents(_ context.Context, _ string, _ uint64, _ int) ([]Event, error) {
	return nil, nil
}

func TestConsoleStreamTurnReceivesCommandCenterSnapshots(t *testing.T) {
	out := &bufferTTYOutput{}
	tty := NewTTYRenderer(TTYOptions{
		Out:     out,
		Styling: false,
		Hz:      200,
	})
	hub := newStubCommandCenterHub()
	runner := ccHookRunner{
		onRun: func(ctx context.Context, req *Request) {
			<-hub.subscribed
			hub.publish(ctx, &cc.CommandCenterSnapshot{
				RunID:     "cc-foreign",
				SessionID: "sess-other",
				Title:     "Other",
				Focus:     "Should not appear",
				State:     cc.RunStateRunning,
			})
			hub.publish(ctx, &cc.CommandCenterSnapshot{
				RunID:     "cc-live",
				SessionID: req.SessionID,
				Title:     "Mission",
				Focus:     "Streaming live terminal checklist",
				State:     cc.RunStateRunning,
				Steps: []cc.RunStep{
					{Position: 1, Title: "Gather context", Status: cc.StepDone},
					{Position: 2, Title: "Run verifier", Status: cc.StepInProgress, OwnerWorker: "verifier-r1"},
				},
			})
		},
	}

	console, err := New(&Deps{
		Runner:        runner,
		Sessions:      ccStubSessions{id: "sess-term-1"},
		In:            strings.NewReader("run mission\n"),
		Out:           io.Discard,
		Diag:          io.Discard,
		Config:        Default(),
		Principal:     "owner",
		SessionID:     "sess-term-1",
		TTY:           tty,
		CommandCenter: hub,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	if err := console.Run(t.Context()); err != nil {
		t.Fatalf("console.Run: %v", err)
	}
	if hub.observerCount() != 0 {
		t.Fatalf("observer count after turn = %d, want 0", hub.observerCount())
	}

	rendered := out.String()
	if strings.Contains(rendered, "Should not appear") {
		t.Fatalf("terminal output leaked foreign session snapshot:\n%s", rendered)
	}
	for _, want := range []string{
		"focus: Streaming live terminal checklist",
		"✓ Gather context",
		"⏳ Run verifier [verifier-r1]",
		"All done",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("terminal output missing %q in:\n%s", want, rendered)
		}
	}
}
