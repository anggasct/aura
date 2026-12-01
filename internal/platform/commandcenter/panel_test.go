package commandcenter

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
)

func TestBuildValidatePanelAndTextFallback(t *testing.T) {
	const rawSecret = "cc-secret-token-778899"
	vault := secret.New()
	vault.Set("api", rawSecret)

	snap := &CommandCenterSnapshot{
		SchemaVersion: SnapshotSchemaVersion,
		RunID:         "run-1",
		SessionID:     "sess-1",
		Title:         "Audit " + rawSecret,
		Focus:         "Running checks with " + rawSecret,
		State:         RunStateRunning,
		Tainted:       true,
		Steps: []RunStep{
			{Position: 1, Title: "Gather context", Status: StepDone, OwnerWorker: "research-1"},
			{Position: 2, Title: "Inspect " + rawSecret, Status: StepInProgress, OwnerWorker: "audit-1"},
			{Position: 3, Title: "Skipped step", Status: StepSkipped},
			{Position: 4, Title: "Failed step", Status: StepFailed},
			{Position: 5, Title: "Pending step", Status: StepPending},
		},
		Workers: []WorkerSummary{
			{Name: "research-1", Role: WorkerRoleSpecialist, State: "succeeded"},
			{Name: "audit-1", Role: WorkerRoleSpecialist, State: "running"},
		},
		Verification: &VerificationVerdict{
			Round:   1,
			Status:  VerdictApproved,
			Summary: "Clean " + rawSecret,
		},
		PendingAction: &PendingAction{
			Kind:     "clarification",
			ActionID: "clrf-1",
			Summary:  "Pick target " + rawSecret,
		},
		MessageCount: 1,
	}

	panel := BuildPanel(snap, []BoardMessage{{Seq: 1, SenderRole: "worker", SenderName: "audit-1", Body: "saw " + rawSecret}}, vault)
	if err := ValidatePanel(panel); err != nil {
		t.Fatalf("ValidatePanel: %v", err)
	}
	if strings.Contains(panel.TextFallback, rawSecret) {
		t.Fatalf("secret leaked into TextFallback: %s", panel.TextFallback)
	}
	for _, want := range []string{"✓", "⏳", "⊘", "✗", "○", "Workers: 1 active / 2 total", "APPROVED"} {
		if !strings.Contains(panel.TextFallback, want) {
			t.Errorf("TextFallback missing %q:\n%s", want, panel.TextFallback)
		}
	}

	clamped := RenderTextFallback(snap, 32, vault)
	if utf8.RuneCountInString(clamped) > 32 {
		t.Errorf("clamped rune count = %d, want <= 32", utf8.RuneCountInString(clamped))
	}

	bad := &PanelPayload{
		SchemaVersion: PanelSchemaVersion,
		Kind:          PanelKindDashboard,
		RunID:         "run-1",
		Components:    []PanelComponent{{ID: "x", Kind: "raw_html"}},
	}
	if err := ValidatePanel(bad); err == nil {
		t.Fatal("expected unknown component kind to fail validation")
	}
}
