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
