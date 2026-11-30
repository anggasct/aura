package app

import (
	"context"
	"testing"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubPresenceChannel struct {
	name    string
	updates []runtimechannelhost.PresenceUpdate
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
func (s *stubPresenceChannel) PresenceUpdated(_ context.Context, _ *runtimechannelhost.DeliveryRequest, update runtimechannelhost.PresenceUpdate) error {
	s.updates = append(s.updates, update)
	return nil
}
func (s *stubPresenceChannel) PresenceEnded(context.Context, string, runtimechannelhost.PresenceEnd) error {
	return nil
}

func TestCommandCenterPresenceBridgeRoutesSnapshotsToActiveTurn(t *testing.T) {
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
