package discord

import (
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

func TestDiscordRenderSessionUsesChecklistWhenPresent(t *testing.T) {
	vault := secret.New()
	vault.Set("tok", "dc-secret-888")
	adapter := &Adapter{secretVault: vault}
	session := &presenceSession{
		started: time.Now(),
		version: 5,
		checklist: &runtimechannelhost.ChecklistUpdate{
			Title: "Audit Mission",
			Focus: "Checking dc-secret-888 status",
			State: "running",
			Steps: []runtimechannelhost.ChecklistStep{
				{Title: "Inspect", Status: "done"},
				{Title: "Test", Status: "in_progress", OwnerWorker: "spec-1"},
			},
			ActiveWorkers: 2,
			Verification:  "approved",
		},
	}
	got, ver := adapter.renderSession(session, time.Now())
	if ver != 5 {
		t.Fatalf("version = %d, want 5", ver)
	}
	if !strings.Contains(got, "Audit Mission [running]") || !strings.Contains(got, "⏳ Test [spec-1]") || !strings.Contains(got, "Verification: APPROVED") {
		t.Fatalf("unexpected rendered checklist:\n%s", got)
	}
	if strings.Contains(got, "dc-secret-888") {
		t.Fatalf("rendered checklist leaked secret:\n%s", got)
	}
}

func TestDiscordChecklistUpdateIgnoresAbsentSession(t *testing.T) {
	adapter := &Adapter{presence: make(map[string]*presenceSession)}
	req := &runtimechannelhost.DeliveryRequest{
		EffectID:     "ended-turn-1",
		ReplyContext: []byte(`{"channel_id":"123456789012345678"}`),
	}
	err := adapter.PresenceUpdated(t.Context(), req, runtimechannelhost.PresenceUpdate{
		Checklist: &runtimechannelhost.ChecklistUpdate{Title: "Late Update", State: "running"},
	})
	if err != nil {
		t.Fatalf("PresenceUpdated(absent checklist) = %v, want nil", err)
	}
	if len(adapter.presence) != 0 {
		t.Fatalf("len(adapter.presence) = %d, want 0 (no zombie session)", len(adapter.presence))
	}
}
