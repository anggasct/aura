package status

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

func TestRenderChecklistGlyphsRedactionAndRuneCap(t *testing.T) {
	vault := secret.New()
	vault.Set("tok", "super-secret-token-xyz")

	update := &runtimechannelhost.ChecklistUpdate{
		Title: "Mission Alpha",
		Focus: "Auditing super-secret-token-xyz endpoints",
		State: "running",
		Steps: []runtimechannelhost.ChecklistStep{
			{Title: "Gather docs", Status: "done", OwnerWorker: "research-1"},
			{Title: "Run checks", Status: "in_progress", OwnerWorker: "spec-1"},
			{Title: "Verify patch", Status: "in_progress", OwnerWorker: "spec-2"},
			{Title: "Skip legacy", Status: "skipped"},
			{Title: "Fix lint", Status: "failed"},
			{Title: "Finalize", Status: "pending"},
		},
		ActiveWorkers: 2,
		Verification:  "approved",
		PendingAction: "clarification: pick target",
	}

	got := RenderChecklist(update, TelegramMaxChecklistRunes, vault)
	for _, want := range []string{
		"Mission Alpha [running]",
		"Focus: Auditing",
		"✓ Gather docs [research-1]",
		"⏳ Run checks [spec-1]",
		"⏳ Verify patch [spec-2]",
		"⊘ Skip legacy",
		"✗ Fix lint",
		"○ Finalize",
		"Workers: 2 active | Verification: APPROVED",
		"Pending: clarification: pick target",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("RenderChecklist missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "super-secret-token-xyz") {
		t.Fatalf("RenderChecklist leaked secret:\n%s", got)
	}

	clamped := RenderChecklist(update, 60, vault)
	if utf8.RuneCountInString(clamped) > 60 {
		t.Fatalf("clamped rune count = %d, want <= 60", utf8.RuneCountInString(clamped))
	}
	if !strings.HasSuffix(clamped, "...") {
		t.Fatalf("clamped text = %q, want ... suffix", clamped)
	}
}
