package consolidation_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubSecretScanner struct {
	secrets []string
}

func (s *stubSecretScanner) Contains(text string) bool {
	for _, sec := range s.secrets {
		if sec != "" && strings.Contains(text, sec) {
			return true
		}
	}
	return false
}

type stubBenchmarkVerifier struct {
	runID  string
	passed bool
}

func (b *stubBenchmarkVerifier) VerifyPlaybook(_ context.Context, _ *consolidation.Playbook) (runID string, passed bool, err error) {
	return b.runID, b.passed, nil
}

func TestPlaybookApprovalGatesAndBrokerEnforcement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)

	cfg := consolidation.Default()
	cfg.Enabled = true
	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:    cfg,
		Store:     store,
		Secrets:   &stubSecretScanner{secrets: []string{"vault-secret-999"}},
		Benchmark: &stubBenchmarkVerifier{runID: "bench-run-1", passed: true},
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	taintedPB, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "tainted-pb",
		Title:            "Tainted Playbook",
		TriggerPattern:   "run tainted",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "echo ok"}},
		Tainted:          true,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook tainted: %v", err)
	}
	if taintedPB.Status != consolidation.PlaybookStatusQuarantined {
		t.Fatalf("new playbook status = %q, want quarantined", taintedPB.Status)
	}
	if _, err := svc.ApprovePlaybook(ctx, principal.OwnerID, taintedPB.ID, principal.OwnerID); !fault.HasCode(err, consolidation.ErrorCodePlaybookTainted) {
		t.Fatalf("ApprovePlaybook(tainted) err = %v, want %s", err, consolidation.ErrorCodePlaybookTainted)
	}

	secretPB, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "secret-pb",
		Title:            "Secret Playbook",
		TriggerPattern:   "use vault-secret-999",
		Steps:            []consolidation.PlaybookStep{{Tool: "http", Summary: "call api with sk-live-1234567890abcdef123456"}},
		Tainted:          false,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook secret: %v", err)
	}
	if _, err := svc.ApprovePlaybook(ctx, principal.OwnerID, secretPB.ID, principal.OwnerID); !fault.HasCode(err, consolidation.ErrorCodePlaybookSecretDetected) {
		t.Fatalf("ApprovePlaybook(secret) err = %v, want %s", err, consolidation.ErrorCodePlaybookSecretDetected)
	}

	cleanPB, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "release-check",
		Title:            "Release Verification",
		TriggerPattern:   "verify release",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "run unit tests"}, {Tool: "git", Summary: "check git status"}},
		Tainted:          false,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook clean: %v", err)
	}

	var approveDesc operation.Descriptor
	found := false
	for _, d := range consolidation.Descriptors() {
		if d.ID == consolidation.OperationPlaybooksApprove {
			approveDesc = d
			found = true
			break
		}
	}
	if !found {
		t.Fatal("memory.playbooks-approve descriptor missing")
	}
	if approveDesc.Exposure != operation.ExposureOwner ||
		approveDesc.Risk != operation.RiskTrustGrant ||
		!approveDesc.Preview ||
		approveDesc.Confirmation != operation.ConfirmPreviewWithCode {
		t.Fatalf("unexpected approve descriptor: %+v", approveDesc)
	}

	approved, err := svc.ApprovePlaybook(ctx, principal.OwnerID, cleanPB.Slug, principal.OwnerID)
	if err != nil {
		t.Fatalf("ApprovePlaybook clean: %v", err)
	}
	if approved.Status != consolidation.PlaybookStatusActive || approved.BenchmarkRunID != "bench-run-1" {
		t.Fatalf("approved playbook = %+v, want active with benchmark_run_id=bench-run-1", approved)
	}

	blocks, err := svc.BuildTurnContext(ctx, &turn.TurnRequest{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
	}, []string{"main"})
	if err != nil {
		t.Fatalf("BuildTurnContext: %v", err)
	}
	if len(blocks) == 0 {
		t.Fatal("expected advisory playbook context block")
	}
	if !strings.Contains(blocks[0].Content, "all tool approvals and sandbox policies still apply") {
		t.Fatalf("expected advisory ToolBroker/sandbox caveat in playbook block, got: %s", blocks[0].Content)
	}
	if blocks[0].Caveat != turn.RecallEvidenceCaveat {
		t.Fatalf("playbook block caveat = %q, want %q", blocks[0].Caveat, turn.RecallEvidenceCaveat)
	}
}
