package limitation_test

import (
	"context"
	"testing"

	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type stubLimitationLearnChecker struct {
	enabled map[string]bool
}

func (s stubLimitationLearnChecker) IsSessionLearnEnabled(_ context.Context, sessionID string) (bool, error) {
	if v, ok := s.enabled[sessionID]; ok {
		return v, nil
	}
	return true, nil
}

func TestObserveToolAndFailureRecordersSkipLearnDisabledSessions(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	cfg := limitation.Default()
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Config: cfg,
		Store:  store,
		LearnChecker: stubLimitationLearnChecker{enabled: map[string]bool{
			"sess-learn-off": false,
			"sess-learn-on":  true,
		}},
		Now: clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}
	ctx := t.Context()

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_oom_killed",
		Diagnostic:     "killed by cgroup OOM killer",
		Approval:       toolbroker.ApprovalApproved,
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-learn-off",
		TurnID:         "turn-off-1",
		AgentID:        "main",
	})
	mod.RecordVerifierFailure(ctx, &limitation.VerifierFailureInput{
		RunID:      "run-off-1",
		SessionID:  "sess-learn-off",
		AgentID:    "main",
		ReasonCode: "invalid_format",
	})
	mod.RecordStaffCheckFailure(ctx, &limitation.StaffCheckFailureInput{
		GroupID:    "grp-off-1",
		SessionID:  "sess-learn-off",
		AgentID:    "main",
		ReasonCode: "invalid_format",
	})

	entriesOff, err := store.List(ctx, &limitation.ListFilter{Limit: 20})
	if err != nil {
		t.Fatalf("List after learn=0: %v", err)
	}
	if len(entriesOff) != 0 {
		t.Fatalf("learn=0 session leaked limitations: %+v", entriesOff)
	}

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_oom_killed",
		Diagnostic:     "killed by cgroup OOM killer",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-learn-on",
		TurnID:         "turn-on-1",
		AgentID:        "main",
	})
	entriesOn, err := store.List(ctx, &limitation.ListFilter{Limit: 20})
	if err != nil {
		t.Fatalf("List after learn=1: %v", err)
	}
	if len(entriesOn) != 1 {
		t.Fatalf("learn=1 entries = %d, want 1", len(entriesOn))
	}
}
