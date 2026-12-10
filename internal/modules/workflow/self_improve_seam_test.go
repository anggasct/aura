package workflow

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestWorkflowSelfImproveMigrationRetireRestoreAndPersonaPins(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "wf-v74.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre74 []sqlite.Migration
	for _, m := range history {
		if m.Version < 74 {
			pre74 = append(pre74, m)
		}
	}
	if err := sqlite.Migrate(ctx, db, pre74); err != nil {
		t.Fatalf("Migrate pre-74: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO workflow_definition (id, version, goal, name, spec_json, spec_sha256, source, created_at)
		VALUES ('wf_legacy', 1, 'Legacy goal', 'Legacy', '{"id":"wf_legacy","version":1,"steps":[]}', 'sha-legacy', 'defined', '2026-06-01T00:00:00Z')
	`); err != nil {
		t.Fatalf("seed workflow_definition: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO workflow_approval (definition_id, definition_version, spec_sha256, kind, approver_id, persona_pins, approved_at)
		VALUES ('wf_legacy', 1, 'sha-legacy', 'installed', 'owner-1', '{"main":{"soul_sha256":"abc","model_route":"primary"}}', '2026-06-01T00:00:00Z')
	`); err != nil {
		t.Fatalf("seed workflow_approval: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through 74: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE workflow_approval SET persona_pins = '{}' WHERE definition_id = 'wf_legacy'`); err == nil {
		t.Fatal("expected workflow_approval_persona_pins_immutable trigger to block update after migration")
	}

	interp, _, store := serialTestSetup(t, &fakeToolRunner{})
	deps := testValidationDeps()
	if err := interp.Install(ctx, nil, deps); err != nil {
		t.Fatalf("Install: %v", err)
	}
	mainDef, err := deps.Agents.Resolve(nil, ptr(agent.DefaultID))
	if err != nil {
		t.Fatalf("Resolve(main): %v", err)
	}
	mainFP := mainDef.Fingerprint()

	specV1 := `{"id":"routine_daily_check","version":1,"goal":"Check daily status","steps":[{"id":"s1","timeout":30000000000,"executor":{"kind":"agent","agent_id":"main","prompt":"Summarize status"}}]}`
	if _, _, err := interp.ValidateCandidateRoutine("Daily Check", specV1); err != nil {
		t.Fatalf("ValidateCandidateRoutine: %v", err)
	}

	savedV1, err := interp.SaveSelfImprovedRoutine(ctx, "Daily Check", specV1, "prop-1", nil)
	if err != nil {
		t.Fatalf("SaveSelfImprovedRoutine v1: %v", err)
	}
	if savedV1.Version != 1 {
		t.Fatalf("savedV1.Version = %d, want 1", savedV1.Version)
	}
	appr, err := store.Approval(ctx, savedV1.ID, savedV1.Version)
	if err != nil || appr.Kind != ApprovalSelfImprove || appr.SelfImproveProposalID != "prop-1" {
		t.Fatalf("Approval = (%+v, %v), want kind=self_improve proposal_id=prop-1", appr, err)
	}

	specV2 := `{"id":"routine_daily_check","version":1,"goal":"Check daily status v2","steps":[{"id":"s1","timeout":30000000000,"executor":{"kind":"agent","agent_id":"main","prompt":"Summarize status v2"}}]}`
	savedV2, err := interp.SaveSelfImprovedRoutine(ctx, "Daily Check", specV2, "prop-2", nil)
	if err != nil {
		t.Fatalf("SaveSelfImprovedRoutine v2: %v", err)
	}
	if savedV2.Version != 2 {
		t.Fatalf("savedV2.Version = %d, want 2", savedV2.Version)
	}

	if err := interp.RetireRoutine(ctx, savedV2.ID, savedV2.Version, "undo v2"); err != nil {
		t.Fatalf("RetireRoutine v2: %v", err)
	}
	routines, err := store.Routines(ctx)
	if err != nil || len(routines) != 1 || routines[0].Version != 1 {
		t.Fatalf("Routines after retiring v2 = (%+v, %v), want only v1", routines, err)
	}

	if err := interp.RestoreRoutine(ctx, savedV2.ID, savedV2.Version); err != nil {
		t.Fatalf("RestoreRoutine v2: %v", err)
	}
	routines, err = store.Routines(ctx)
	if err != nil || len(routines) != 1 || routines[0].Version != 2 {
		t.Fatalf("Routines after restoring v2 = (%+v, %v), want v2", routines, err)
	}

	if err := store.RetireRoutineVersion(ctx, savedV1.ID, savedV1.Version, "retire old", time.Now().UTC()); err != nil {
		t.Fatalf("RetireRoutineVersion v1: %v", err)
	}
	if err := interp.RestoreRoutine(ctx, savedV1.ID, savedV1.Version); !fault.HasCode(err, ErrorCodeApprovalConflict) {
		t.Fatalf("RestoreRoutine v1 with newer active v2 err = %v, want %s", err, ErrorCodeApprovalConflict)
	}

	stats, err := store.ListRoutinesWithStats(ctx)
	if err != nil || len(stats) != 1 || stats[0].ID != savedV2.ID || stats[0].Version != 2 {
		t.Fatalf("ListRoutinesWithStats = (%+v, %v)", stats, err)
	}

	if _, err := store.db.ExecContext(ctx, `
		INSERT INTO workflow_run (id, durable_key, definition_id, definition_version, goal, status, input_json, created_at, updated_at)
		VALUES ('run-pin-1', 'dk-pin-1', ?, ?, 'Check daily status', 'running', '{}', '2026-06-15T12:00:00Z', '2026-06-15T12:00:00Z')
	`, savedV2.ID, savedV2.Version); err != nil {
		t.Fatalf("insert running workflow_run: %v", err)
	}
	pinned, err := store.HasActiveRunsPinnedToPersona(ctx, agent.DefaultID, mainFP.SoulSHA256)
	if err != nil || !pinned {
		t.Fatalf("HasActiveRunsPinnedToPersona(running) = (%v, %v), want true", pinned, err)
	}
	if err := interp.RetireRoutine(ctx, savedV2.ID, savedV2.Version, "blocked by active run"); !fault.HasCode(err, ErrorCodeRoutineInvalid) {
		t.Fatalf("RetireRoutine with active run err = %v, want %s", err, ErrorCodeRoutineInvalid)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE workflow_run SET status = 'succeeded' WHERE id = 'run-pin-1'`); err != nil {
		t.Fatalf("complete workflow_run: %v", err)
	}
	pinned, err = store.HasActiveRunsPinnedToPersona(ctx, agent.DefaultID, mainFP.SoulSHA256)
	if err != nil || pinned {
		t.Fatalf("HasActiveRunsPinnedToPersona(succeeded) = (%v, %v), want false", pinned, err)
	}
}
