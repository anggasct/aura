package limitation_test

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestObserverSafeDiagnosticsAndPrivacyGates(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	cfg := limitation.Default()
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Config: cfg,
		Store:  store,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	ctx := t.Context()

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_oom_killed",
		Diagnostic:     "killed by cgroup OOM killer (memory limit exceeded)",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-owner-1",
		TurnID:         "turn-1",
		AgentID:        "main",
	})

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "write_file",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "file_exists",
		Diagnostic:     `file "notes.txt" already exists; pass overwrite: true`,
		PrincipalClass: principal.ClassOwner,
		Tainted:        true,
		TaintSource:    "web_fetch",
		SessionID:      "sess-owner-2",
		TurnID:         "turn-2",
		AgentID:        "main",
	})

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "write_file",
		Class:          toolbroker.ResultPolicyDenied,
		ErrorCode:      "path_outside_workspace",
		Diagnostic:     "write path is outside the workspace",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-owner-3",
		TurnID:         "turn-3",
		AgentID:        "main",
	})

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_disk_limited",
		Diagnostic:     "killed after exceeding workspace disk limit",
		PrincipalClass: principal.ClassPublic,
		SessionID:      "sess-public-1",
		TurnID:         "turn-pub-1",
		AgentID:        "main",
	})

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_command_not_found",
		Diagnostic:     "failed with token ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-owner-4",
		TurnID:         "turn-4",
		AgentID:        "main",
	})

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_nonzero_exit",
		Diagnostic:     "command exited with status 1",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-owner-6",
		TurnID:         "turn-6",
		AgentID:        "main",
	})

	entries, err := store.List(ctx, &limitation.ListFilter{Status: "all", Limit: 20, IncludeTainted: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	bySubject := make(map[string]limitation.Entry, len(entries))
	for i := range entries {
		bySubject[entries[i].SubjectKey] = entries[i]
	}

	oomEntry, ok := bySubject["exec:exec_oom_killed"]
	if !ok {
		t.Fatal("missing exec:exec_oom_killed entry")
	}
	if oomEntry.Detail != "killed by cgroup OOM killer (memory limit exceeded)" {
		t.Fatalf("oom detail = %q", oomEntry.Detail)
	}
	oomDetail, err := store.Show(ctx, oomEntry.ID, 5)
	if err != nil {
		t.Fatalf("Get oom: %v", err)
	}
	if len(oomDetail.RecentOccurrences) != 1 || oomDetail.RecentOccurrences[0].Excerpt != oomEntry.Detail {
		t.Fatalf("oom occurrence = %+v, want matching excerpt", oomDetail.RecentOccurrences)
	}

	taintedEntry, ok := bySubject["write_file:file_exists"]
	if !ok {
		t.Fatal("missing write_file:file_exists entry")
	}
	if taintedEntry.Detail != "" {
		t.Fatalf("tainted owner entry detail = %q, want empty", taintedEntry.Detail)
	}
	taintedDetail, err := store.Show(ctx, taintedEntry.ID, 5)
	if err != nil {
		t.Fatalf("Get tainted: %v", err)
	}
	if len(taintedDetail.RecentOccurrences) != 1 || taintedDetail.RecentOccurrences[0].Excerpt != "" {
		t.Fatalf("tainted occurrence excerpt = %q, want empty", taintedDetail.RecentOccurrences[0].Excerpt)
	}

	policyEntry, ok := bySubject["write_file:policy_denied"]
	if !ok {
		t.Fatal("missing write_file:policy_denied entry")
	}
	if policyEntry.Detail != "" {
		t.Fatalf("policy_block detail = %q, want empty", policyEntry.Detail)
	}
	policyDetail, err := store.Show(ctx, policyEntry.ID, 5)
	if err != nil {
		t.Fatalf("Get policy: %v", err)
	}
	if len(policyDetail.RecentOccurrences) != 1 || policyDetail.RecentOccurrences[0].Excerpt != "" {
		t.Fatalf("policy_block excerpt = %q, want empty", policyDetail.RecentOccurrences[0].Excerpt)
	}

	diskEntry, ok := bySubject["exec:exec_disk_limited"]
	if !ok {
		t.Fatal("missing exec:exec_disk_limited entry")
	}
	if diskEntry.Detail != "" {
		t.Fatalf("non-owner detail = %q, want empty", diskEntry.Detail)
	}
	diskDetail, err := store.Show(ctx, diskEntry.ID, 5)
	if err != nil {
		t.Fatalf("Get disk: %v", err)
	}
	if len(diskDetail.RecentOccurrences) != 1 || diskDetail.RecentOccurrences[0].Excerpt != "" || diskDetail.RecentOccurrences[0].SessionID != "" || diskDetail.RecentOccurrences[0].TurnID != "" {
		t.Fatalf("non-owner occurrence leaked metadata: %+v", diskDetail.RecentOccurrences[0])
	}

	mod.ObserveTool(ctx, &toolbroker.Observation{
		ToolName:       "exec",
		Class:          toolbroker.ResultExecutionFailed,
		ErrorCode:      "exec_disk_limited",
		Diagnostic:     "killed after exceeding workspace disk limit",
		PrincipalClass: principal.ClassOwner,
		SessionID:      "sess-owner-5",
		TurnID:         "turn-5",
		AgentID:        "main",
	})
	backfilled, err := store.Show(ctx, diskEntry.ID, 5)
	if err != nil {
		t.Fatalf("Get backfilled disk: %v", err)
	}
	if backfilled.Detail != "killed after exceeding workspace disk limit" {
		t.Fatalf("clean owner backfill detail = %q, want populated", backfilled.Detail)
	}

	secretEntry, ok := bySubject["exec:exec_command_not_found"]
	if !ok {
		t.Fatal("missing exec:exec_command_not_found entry")
	}
	if strings.Contains(secretEntry.Detail, "ghp_") {
		t.Fatalf("secret-bearing diagnostic leaked token: %q", secretEntry.Detail)
	}
	if _, recorded := bySubject["exec:exec_nonzero_exit"]; recorded {
		t.Fatal("exec_nonzero_exit must not be recorded in limitation journal")
	}
}

func TestRecordVerifierFailure(t *testing.T) {
	t.Parallel()
	store, clock, _ := openLimitationTestDB(t)
	cfg := limitation.Default()
	mod, err := limitation.NewModule(&limitation.ModuleDeps{
		Config: cfg,
		Store:  store,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	ctx := t.Context()
	in := &limitation.VerifierFailureInput{
		RunID:       "cc-run-1",
		SessionID:   "sess-ver-1",
		AgentID:     "main",
		Round:       2,
		ReasonCode:  "ambiguous_output",
		Tainted:     true,
		TaintSource: "tool_result",
	}
	mod.RecordVerifierFailure(ctx, in)
	mod.RecordVerifierFailure(ctx, in)

	entries, err := store.List(ctx, &limitation.ListFilter{Status: "all", Limit: 10, IncludeTainted: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Category != limitation.CategoryToolFailure || e.SubjectKey != "cc_verify_proposal:ambiguous_output" || e.OccurrenceCount != 1 {
		t.Fatalf("unexpected entry: %+v", e)
	}
	detail, err := store.Show(ctx, e.ID, 5)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if len(detail.RecentOccurrences) != 1 {
		t.Fatalf("occurrences = %d, want 1", len(detail.RecentOccurrences))
	}
	occ := detail.RecentOccurrences[0]
	if occ.IdempotencyKey != "cc-verify-fail:cc-run-1:r2" || !occ.Tainted || occ.TaintSource != "tool_result" || occ.ErrorCode != "ambiguous_output" || occ.ToolName != "cc_verify_proposal" {
		t.Fatalf("unexpected occurrence: %+v", occ)
	}
}
