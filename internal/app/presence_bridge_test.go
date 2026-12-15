package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubPresenceChannel struct {
	mu           sync.Mutex
	name         string
	updates      []runtimechannelhost.PresenceUpdate
	endedTurns   map[string]bool
	zombieUpdate bool
}

func (s *stubPresenceChannel) ChannelName() string { return s.name }
func (s *stubPresenceChannel) Start(context.Context, runtimeingress.IngressSink) error {
	return nil
}
func (s *stubPresenceChannel) Deliver(context.Context, *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	return runtimechannelhost.ProviderReceipt{}, nil
}
func (s *stubPresenceChannel) Health(context.Context) runtimechannelhost.ChannelHealth {
	return runtimechannelhost.ChannelHealth{Status: runtimechannelhost.ChannelHealthy}
}
func (s *stubPresenceChannel) PresenceStarted(context.Context, *runtimechannelhost.DeliveryRequest) error {
	return nil
}
func (s *stubPresenceChannel) PresenceUpdated(_ context.Context, req *runtimechannelhost.DeliveryRequest, update runtimechannelhost.PresenceUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req != nil && s.endedTurns[req.EffectID] {
		s.zombieUpdate = true
	}
	s.updates = append(s.updates, update)
	return nil
}
func (s *stubPresenceChannel) PresenceEnded(_ context.Context, turnID string, _ runtimechannelhost.PresenceEnd) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.endedTurns == nil {
		s.endedTurns = make(map[string]bool)
	}
	s.endedTurns[turnID] = true
	return nil
}

func TestCommandCenterPresenceBridgeRoutesSnapshotsToActiveTurn(t *testing.T) {
	t.Parallel()
	inner := &stubPresenceChannel{name: "telegram"}
	bridge := newCommandCenterPresenceBridge()
	wrapped := bridge.WrapChannels([]runtimechannelhost.ChannelPort{inner})
	if len(wrapped) != 1 {
		t.Fatalf("len(wrapped) = %d, want 1", len(wrapped))
	}
	presence, ok := wrapped[0].(runtimechannelhost.PresencePort)
	if !ok {
		t.Fatal("wrapped channel must implement PresencePort")
	}
	if id, ok := wrapped[0].(runtimechannelhost.ChannelIdentity); !ok || id.ChannelName() != "telegram" {
		t.Fatalf("ChannelIdentity = (%v, %q), want (true, telegram)", ok, id.ChannelName())
	}

	req := &runtimechannelhost.DeliveryRequest{
		EffectID:       "turn-1",
		ConversationID: "sess-1",
	}
	if err := presence.PresenceStarted(t.Context(), req); err != nil {
		t.Fatalf("PresenceStarted: %v", err)
	}
	bridge.OnSnapshot(t.Context(), &cc.CommandCenterSnapshot{
		RunID:     "cc-1",
		SessionID: "sess-1",
		Title:     "Mission",
		Focus:     "Testing",
		State:     cc.RunStateRunning,
		Steps:     []cc.RunStep{{Title: "Step A", Status: cc.StepInProgress, OwnerWorker: "spec-1"}},
		Workers:   []cc.WorkerSummary{{Name: "spec-1", State: "running"}},
	})
	if len(inner.updates) != 1 || inner.updates[0].Checklist == nil {
		t.Fatalf("expected 1 checklist PresenceUpdate, got %+v", inner.updates)
	}
	if inner.updates[0].Checklist.Focus != "Testing" || inner.updates[0].Checklist.ActiveWorkers != 1 {
		t.Fatalf("unexpected checklist update: %+v", inner.updates[0].Checklist)
	}

	if err := presence.PresenceEnded(t.Context(), "turn-1", runtimechannelhost.PresenceEnd{}); err != nil {
		t.Fatalf("PresenceEnded: %v", err)
	}
	bridge.OnSnapshot(t.Context(), &cc.CommandCenterSnapshot{
		RunID:     "cc-1",
		SessionID: "sess-1",
		Title:     "Mission",
		State:     cc.RunStateSucceeded,
	})
	if len(inner.updates) != 1 {
		t.Fatalf("expected no updates after PresenceEnded, got %d", len(inner.updates))
	}
}

func TestCommandCenterPresenceBridgeConcurrentEndPreventsZombieUpdates(t *testing.T) {
	t.Parallel()
	inner := &stubPresenceChannel{name: "telegram"}
	bridge := newCommandCenterPresenceBridge()
	wrapped := bridge.WrapChannels([]runtimechannelhost.ChannelPort{inner})
	presence, ok := wrapped[0].(runtimechannelhost.PresencePort)
	if !ok {
		t.Fatal("wrapped channel must implement PresencePort")
	}

	for i := range 64 {
		turnID := "turn-" + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i%10)))
		req := &runtimechannelhost.DeliveryRequest{
			EffectID:       turnID,
			ConversationID: "sess-race",
		}
		if err := presence.PresenceStarted(t.Context(), req); err != nil {
			t.Fatalf("PresenceStarted: %v", err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				bridge.OnSnapshot(t.Context(), &cc.CommandCenterSnapshot{
					RunID:     "cc-race",
					SessionID: "sess-race",
					Title:     "Mission",
					Focus:     "Working",
					State:     cc.RunStateRunning,
				})
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = presence.PresenceEnded(t.Context(), turnID, runtimechannelhost.PresenceEnd{})
		}()
		close(start)
		wg.Wait()
	}

	inner.mu.Lock()
	zombie := inner.zombieUpdate
	inner.mu.Unlock()
	if zombie {
		t.Fatal("PresenceUpdated was called after PresenceEnded for the same turn")
	}
}

type syncTTYBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncTTYBuffer) WriteContext(_ context.Context, p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncTTYBuffer) Close() error { return nil }

func (b *syncTTYBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type notifyingCCSubscriber struct {
	inner      terminal.CommandCenterSubscriber
	subscribed chan struct{}
}

func (s *notifyingCCSubscriber) Subscribe(runID string, obs cc.HubObserver) func() {
	unsub := s.inner.Subscribe(runID, obs)
	select {
	case s.subscribed <- struct{}{}:
	default:
	}
	return unsub
}

type funcTerminalRunner struct {
	onRun func(ctx context.Context, req *terminal.Request)
}

func (r funcTerminalRunner) Run(ctx context.Context, req *terminal.Request) iter.Seq2[terminal.Event, error] {
	return func(yield func(terminal.Event, error) bool) {
		if r.onRun != nil {
			r.onRun(ctx, req)
		}
		if !yield(terminal.Event{Kind: "message.completed", Payload: json.RawMessage(`{"text":"Mission complete"}`)}, nil) {
			return
		}
		yield(terminal.Event{Kind: "turn.completed"}, nil)
	}
}

type staticTerminalSessions struct {
	id string
}

func (s staticTerminalSessions) Create(_ context.Context, owner, _ string) (terminal.Session, error) {
	return terminal.Session{ID: s.id, OwnerID: owner}, nil
}

func (s staticTerminalSessions) Get(_ context.Context, id string) (terminal.Session, error) {
	return terminal.Session{ID: id, OwnerID: "owner"}, nil
}

func (s staticTerminalSessions) ListEvents(_ context.Context, _ string, _ uint64, _ int) ([]terminal.Event, error) {
	return nil, nil
}

func TestTerminalConsoleStreamsRealCommandCenterRunSnapshots(t *testing.T) {
	t.Parallel()
	db := openChildTestDB(t)
	sessSvc := turnstore.NewSessionService(db)
	sessID := "sess-term-cc-e2e"
	if err := sessSvc.Create(t.Context(), &turn.Session{
		ID:       sessID,
		OwnerID:  "owner",
		Metadata: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	ccCfg := commandcenter.Default()
	ccCfg.Enabled = true
	mod, err := commandcenter.New(&commandcenter.ModuleDeps{
		Config: ccCfg,
		DB:     db,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}

	sub := &notifyingCCSubscriber{
		inner:      mod.Control(),
		subscribed: make(chan struct{}, 1),
	}
	out := &syncTTYBuffer{}
	tty := terminal.NewTTYRenderer(terminal.TTYOptions{
		Out:     out,
		Styling: false,
		Hz:      200,
	})
	var runErr error
	runner := funcTerminalRunner{
		onRun: func(ctx context.Context, req *terminal.Request) {
			<-sub.subscribed
			started, err := mod.Manager().StartRun(ctx, &commandcenter.StartRunInput{
				SessionID:     req.SessionID,
				ParentTurnID:  "turn-term-e2e",
				ParentAgentID: "main",
				Title:         "Terminal E2E Mission",
				Steps: []cc.RunStep{
					{Title: "Inspect logs", Status: cc.StepInProgress},
					{Title: "Verify patch", Status: cc.StepPending},
				},
			})
			if err != nil {
				runErr = err
				return
			}
			_, runErr = mod.Manager().UpdateSteps(ctx, started.RunID, req.SessionID, "Verifying terminal checklist stream", []cc.RunStep{
				{Title: "Inspect logs", Status: cc.StepDone},
				{Title: "Verify patch", Status: cc.StepInProgress, OwnerWorker: "verifier-r1"},
			})
		},
	}

	console, err := terminal.New(&terminal.Deps{
		Runner:        runner,
		Sessions:      staticTerminalSessions{id: sessID},
		In:            strings.NewReader("run e2e\n"),
		Out:           io.Discard,
		Diag:          io.Discard,
		Config:        terminal.Default(),
		Principal:     "owner",
		SessionID:     sessID,
		TTY:           tty,
		CommandCenter: sub,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	if err := console.Run(t.Context()); err != nil {
		t.Fatalf("console.Run: %v", err)
	}
	if runErr != nil {
		t.Fatalf("command center run failed: %v", runErr)
	}

	rendered := out.String()
	for _, want := range []string{
		"focus: Verifying terminal checklist stream",
		"✓ Inspect logs",
		"⏳ Verify patch [verifier-r1]",
		"Mission complete",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("terminal output missing %q in:\n%s", want, rendered)
		}
	}
}
