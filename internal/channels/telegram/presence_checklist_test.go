package telegram

import (
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

func TestTelegramRenderSessionUsesChecklistWhenPresent(t *testing.T) {
	vault := secret.New()
	vault.Set("tok", "tg-secret-999")
	adapter := &Adapter{secretVault: vault}
	session := &presenceSession{
		started: time.Now(),
		version: 3,
		checklist: &runtimechannelhost.ChecklistUpdate{
			Title: "Deploy Mission",
			Focus: "Checking tg-secret-999 status",
			State: "running",
			Steps: []runtimechannelhost.ChecklistStep{
				{Title: "Build", Status: "done"},
				{Title: "Verify", Status: "in_progress", OwnerWorker: "verifier-r1"},
			},
			ActiveWorkers: 1,
		},
	}
	got, ver := adapter.renderSession(session, time.Now())
	if ver != 3 {
		t.Fatalf("version = %d, want 3", ver)
	}
	if !strings.Contains(got, "Deploy Mission [running]") || !strings.Contains(got, "⏳ Verify [verifier-r1]") {
		t.Fatalf("unexpected rendered checklist:\n%s", got)
	}
	if strings.Contains(got, "tg-secret-999") {
		t.Fatalf("rendered checklist leaked secret:\n%s", got)
	}
}

func TestTelegramChecklistUpdateIgnoresAbsentSession(t *testing.T) {
	adapter := &Adapter{presence: make(map[string]*presenceSession)}
	req := &runtimechannelhost.DeliveryRequest{
		EffectID:     "ended-turn-1",
		ReplyContext: []byte(`{"chat_id":12345}`),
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
