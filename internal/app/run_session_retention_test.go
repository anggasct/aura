package app

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/workflow"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func openRunSessionRetentionDB(t *testing.T) (db *sql.DB, artifactRoot string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	artifactRoot = filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(artifactRoot, 0o700); err != nil {
		t.Fatalf("mkdir artifacts: %v", err)
	}
	sqlitetest.Seed(t, dbPath, Schemas()...)
	var err error
	db, err = sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, artifactRoot
}

func TestRunSessionRetentionPrunesWorkflowTreesAndCascadesBlobs(t *testing.T) {
	ctx := t.Context()
	db, artifactRoot := openRunSessionRetentionDB(t)
	oldTime := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	oldStr := oldTime.Format(time.RFC3339Nano)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)

	legacyStepSess := func(runID, stepID string) string {
		sum := sha256.Sum256([]byte(runID + "/" + stepID))
		return "wf-" + hex.EncodeToString(sum[:])[:24]
	}("run-root", "step-1")

	for _, s := range []struct {
		id    string
		owner string
	}{
		{id: "owner-chat", owner: principal.OwnerID},
		{id: "wf-run-root", owner: principal.OwnerID},
		{id: "wf-run-root-step1-1", owner: principal.OwnerID},
		{id: "wf-run-child", owner: principal.OwnerID},
		{id: "wf-run-grandchild", owner: principal.OwnerID},
		{id: legacyStepSess, owner: "workflow"},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			s.id, s.owner, oldStr, oldStr,
		); err != nil {
			t.Fatalf("insert session %s: %v", s.id, err)
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at) VALUES ('def-1', 1, 'goal', 'defined', '{}', 'sha', ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert workflow_definition: %v", err)
	}
	for _, r := range []struct {
		id     string
		parent any
		dk     string
	}{
		{id: "run-root", parent: nil, dk: "dur-root"},
		{id: "run-child", parent: "run-root", dk: "dur-child"},
		{id: "run-grandchild", parent: "run-child", dk: "dur-grandchild"},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO workflow_run (id, definition_id, definition_version, durable_key, goal, input_json, status, created_at, updated_at, principal_id, principal_class, agent_id, origin_session_id, completion_notified_at, parent_run_id)
			 VALUES (?, 'def-1', 1, ?, 'goal', '{}', 'succeeded', ?, ?, ?, 'owner', 'main', 'owner-chat', ?, ?)`,
			r.id, r.dk, oldStr, oldStr, principal.OwnerID, oldStr, r.parent,
		); err != nil {
			t.Fatalf("insert workflow_run %s: %v", r.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_step_run (run_id, step_id, status, attempt, updated_at) VALUES ('run-root', 'step-1', 'succeeded', 1, ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert workflow_step_run: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_correlation (source, event_type, external_id, run_id, signal_name, dedupe_key, created_at)
		 VALUES ('github', 'pull_request', 'pr:1', 'run-root', 'sig-1', 'dk-1', ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert workflow_correlation: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_proposal (id, session_id, agent_id, principal_id, spec_json, spec_sha256, status, run_id, created_at)
		 VALUES ('prop-spent', 'owner-chat', 'main', ?, '{}', 'sha', 'approved', 'run-root', ?)`,
		principal.OwnerID, oldStr,
	); err != nil {
		t.Fatalf("insert workflow_proposal: %v", err)
	}

	artifacts := storage.NewArtifactStore(db, artifactRoot, 10<<20)
	if _, err := artifacts.Put(ctx, strings.NewReader("workflow artifact payload"), &storage.ArtifactMetadata{
		ID:        "art-wf-1",
		SessionID: "wf-run-root",
		MediaType: "text/plain",
	}); err != nil {
		t.Fatalf("artifacts.Put: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE blob SET created_at = ?`, oldStr); err != nil {
		t.Fatalf("age blob: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workspace_taint (id, scope, path, content_sha256, device, inode, source, session_id, recorded_at)
		 VALUES ('taint-wf-1', 'file', 'a.txt', 'sha-a', 1, 1, 'tool_result', 'wf-run-root', ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert workspace_taint: %v", err)
	}

	afterPrune, err := runSessionRetentionAfterPrune(db, turnstore.NewTurnStore(db), artifactRoot, 30*24*time.Hour, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("runSessionRetentionAfterPrune: %v", err)
	}
	if _, err := afterPrune(ctx, cutoff); err != nil {
		t.Fatalf("afterPrune: %v", err)
	}

	for _, table := range []string{"workflow_run", "workflow_step_run", "workflow_correlation", "artifact_ref", "blob"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if n != 0 {
			t.Fatalf("%s count = %d, want 0", table, n)
		}
	}
	var wfSessCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id GLOB 'wf-*'`).Scan(&wfSessCount); err != nil {
		t.Fatalf("count wf sessions: %v", err)
	}
	if wfSessCount != 0 {
		t.Fatalf("remaining wf-* sessions = %d, want 0", wfSessCount)
	}
	var propRunID string
	if err := db.QueryRowContext(ctx, `SELECT run_id FROM workflow_proposal WHERE id = 'prop-spent'`).Scan(&propRunID); err != nil {
		t.Fatalf("read spent proposal: %v", err)
	}
	if propRunID != "run-root" {
		t.Fatalf("spent proposal run_id = %q, want run-root", propRunID)
	}
	var taintSess sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT session_id FROM workspace_taint WHERE path = 'a.txt'`).Scan(&taintSess); err != nil {
		t.Fatalf("read workspace_taint: %v", err)
	}
	if taintSess.Valid {
		t.Fatalf("workspace_taint session_id = %q, want NULL", taintSess.String)
	}
}

func TestRunSessionRetentionPrunesCronSessionsMemoryAndGlobalOccurrences(t *testing.T) {
	ctx := t.Context()
	db, artifactRoot := openRunSessionRetentionDB(t)
	oldTime := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	oldStr := oldTime.Format(time.RFC3339Nano)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)

	perFireSess := "cron:job-1:20260101T100000.000000000"
	legacySess := "cron:job-legacy"
	for _, sid := range []string{perFireSess, legacySess} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			sid, principal.OwnerID, oldStr, oldStr,
		); err != nil {
			t.Fatalf("insert session %s: %v", sid, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
		 VALUES ('ev-cron-1', ?, 1, 'turn-cron-1', 'inv-1', 'agent', 'adk_event', 1, '{}', ?)`,
		perFireSess, oldStr,
	); err != nil {
		t.Fatalf("insert runtime_event: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, tainted, created_at)
		 VALUES ('mem-cron-1', ?, ?, 'event_text', 1, 1, 'scheduled report body', 'derived_untrusted', 1, ?)`,
		principal.OwnerID, perFireSess, oldStr,
	); err != nil {
		t.Fatalf("insert memory_document: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_job (id, name, cron_expression, timezone, prompt, origin_channel, origin_destination, overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at)
		 VALUES ('job-1', 'Daily', '0 10 * * *', 'UTC', 'run', 'terminal', 'local', 'skip', 60, 'deleted', 1, ?, ?)`,
		oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert scheduled_job: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_occurrence (id, job_id, job_version, scheduled_for_utc, state, result_event_id, created_at, updated_at)
		 VALUES ('occ-old', 'job-1', 1, ?, 'completed', 'ev-cron-1', ?, ?)`,
		oldStr, oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert scheduled_occurrence: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workspace_taint (id, scope, path, content_sha256, device, inode, source, session_id, recorded_at)
		 VALUES ('taint-cron-1', 'file', 'cron.txt', 'sha-c', 1, 2, 'tool_result', ?, ?)`,
		perFireSess, oldStr,
	); err != nil {
		t.Fatalf("insert workspace_taint: %v", err)
	}

	afterPrune, err := runSessionRetentionAfterPrune(db, turnstore.NewTurnStore(db), artifactRoot, 30*24*time.Hour, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("runSessionRetentionAfterPrune: %v", err)
	}
	if _, err := afterPrune(ctx, cutoff); err != nil {
		t.Fatalf("afterPrune: %v", err)
	}

	for _, q := range []struct {
		name string
		sql  string
		want int
	}{
		{name: "cron sessions", sql: `SELECT COUNT(*) FROM session WHERE id GLOB 'cron:*'`, want: 0},
		{name: "memory documents", sql: `SELECT COUNT(*) FROM memory_document`, want: 0},
		{name: "memory fts", sql: `SELECT COUNT(*) FROM memory_document_fts`, want: 0},
		{name: "terminal occurrences", sql: `SELECT COUNT(*) FROM scheduled_occurrence`, want: 0},
		{name: "scheduled jobs preserved", sql: `SELECT COUNT(*) FROM scheduled_job`, want: 1},
		{name: "workspace taint preserved", sql: `SELECT COUNT(*) FROM workspace_taint WHERE path = 'cron.txt' AND session_id IS NULL`, want: 1},
	} {
		var got int
		if err := db.QueryRowContext(ctx, q.sql).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q.name, err)
		}
		if got != q.want {
			t.Fatalf("%s = %d, want %d", q.name, got, q.want)
		}
	}
}

func TestRunSessionRetentionSafetyBarriersAndKeysetPagination(t *testing.T) {
	ctx := t.Context()
	db, _ := openRunSessionRetentionDB(t)
	oldTime := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	oldStr := oldTime.Format(time.RFC3339Nano)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	recentStr := cutoff.Add(time.Hour).Format(time.RFC3339Nano)

	turns := turnstore.NewTurnStore(db)
	retainedRuns, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		t.Fatalf("NewRetainedRunCheck: %v", err)
	}
	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule.NewSQLiteStore: %v", err)
	}
	taintStore := workspace.NewTaintStore(db)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at) VALUES ('def-1', 1, 'goal', 'defined', '{}', 'sha', ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert workflow_definition: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_job (id, name, cron_expression, timezone, prompt, origin_channel, origin_destination, overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at)
		 VALUES ('job-b', 'Barrier', '0 10 * * *', 'UTC', 'run', 'terminal', 'local', 'skip', 60, 'active', 1, ?, ?)`,
		oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert scheduled_job: %v", err)
	}

	blocked1 := "cron:job-b:20260101T000001.000000000"
	blocked2 := "cron:job-b:20260101T000002.000000000"
	blockedProposal := "cron:job-b:20260101T000003.000000000"
	eligible1 := "cron:job-b:20260101T000004.000000000"
	eligible2 := "cron:job-b:20260101T000005.000000000"
	for _, s := range []struct {
		id string
		at string
	}{
		{id: blocked1, at: "2026-01-01T00:00:01Z"},
		{id: blocked2, at: "2026-01-01T00:00:02Z"},
		{id: blockedProposal, at: "2026-01-01T00:00:03Z"},
		{id: eligible1, at: "2026-01-01T00:00:04Z"},
		{id: eligible2, at: "2026-01-01T00:00:05Z"},
		{id: "wf-run-blocked-prop", at: oldStr},
		{id: "wf-run-blocked-recent", at: oldStr},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			s.id, principal.OwnerID, s.at, s.at,
		); err != nil {
			t.Fatalf("insert session %s: %v", s.id, err)
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_occurrence (id, job_id, job_version, scheduled_for_utc, state, created_at, updated_at)
		 VALUES ('occ-fired', 'job-b', 1, '2026-01-01T00:00:01Z', 'fired', ?, ?)`,
		oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert fired occurrence: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, updated_at)
		 VALUES ('eff-unk', ?, 't-1', 'c-1', 'k-unk', 'telegram', 'send', 'effectful', 'unknown', 'd', '{}', ?, ?)`,
		blocked2, oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert unknown effect: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_proposal (id, session_id, agent_id, principal_id, spec_json, spec_sha256, status, created_at)
		 VALUES ('prop-cron', ?, 'main', ?, '{}', 'sha', 'approved', ?)`,
		blockedProposal, principal.OwnerID, oldStr,
	); err != nil {
		t.Fatalf("insert cron workflow_proposal: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_approval (definition_id, definition_version, spec_sha256, kind, approver_id, proposal_id, approved_at)
		 VALUES ('def-1', 1, 'sha', 'proposal', ?, 'prop-cron', ?)`,
		principal.OwnerID, oldStr,
	); err != nil {
		t.Fatalf("insert workflow_approval: %v", err)
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_run (id, definition_id, definition_version, durable_key, goal, input_json, status, created_at, updated_at, principal_id, principal_class, agent_id)
		 VALUES ('run-blocked-prop', 'def-1', 1, 'dur-bp', 'goal', '{}', 'succeeded', ?, ?, ?, 'owner', 'main'),
		        ('run-blocked-recent', 'def-1', 1, 'dur-br', 'goal', '{}', 'succeeded', ?, ?, ?, 'owner', 'main')`,
		oldStr, oldStr, principal.OwnerID, oldStr, oldStr, principal.OwnerID,
	); err != nil {
		t.Fatalf("insert blocked workflow runs: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_proposal (id, session_id, agent_id, principal_id, spec_json, spec_sha256, status, created_at)
		 VALUES ('prop-wf', 'wf-run-blocked-prop', 'main', ?, '{}', 'sha', 'proposed', ?)`,
		principal.OwnerID, oldStr,
	); err != nil {
		t.Fatalf("insert wf workflow_proposal: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
		 VALUES ('ev-recent-wf', 'wf-run-blocked-recent', 1, 't-recent', 'i-1', 'agent', 'adk_event', 1, '{}', ?)`,
		recentStr,
	); err != nil {
		t.Fatalf("insert recent wf event: %v", err)
	}

	schedReport, err := schedule.PruneRunSessions(ctx, db, &schedule.SessionRetentionOptions{
		Store:          schedStore,
		Sessions:       turns,
		Durable:        retainedRuns,
		Effects:        effectRetentionPort{db: db},
		Children:       childRetentionPort{db: db},
		Proposals:      proposalRetentionPort{db: db},
		WorkspaceTaint: taintStore,
	}, cutoff, 2)
	if err != nil {
		t.Fatalf("PruneRunSessions: %v", err)
	}
	if schedReport.DeletedSessions != 2 {
		t.Fatalf("cron DeletedSessions = %d, want 2 (keyset cursor must skip blocked rows without starving eligible rows)", schedReport.DeletedSessions)
	}

	wfReport, err := workflow.PruneEndedRuns(ctx, db, &workflow.RetentionOptions{
		Sessions:       turns,
		Durable:        retainedRuns,
		Effects:        effectRetentionPort{db: db},
		Children:       childRetentionPort{db: db},
		WorkspaceTaint: taintStore,
	}, cutoff, 2)
	if err != nil {
		t.Fatalf("PruneEndedRuns: %v", err)
	}
	if wfReport.DeletedRuns != 0 || wfReport.DeletedSessions != 0 {
		t.Fatalf("blocked workflow runs were pruned: %+v", wfReport)
	}
}

func TestPrincipalErasureClassifiesCronRunSessionsAndCleansOrphanedTurnRuns(t *testing.T) {
	ctx := t.Context()
	db, artifactRoot := openRunSessionRetentionDB(t)
	now := time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)

	principalID := "telegram:999"
	cronSess := "cron:job-p:20260812T090000.000000000"
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
		cronSess, principalID, nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert cron session: %v", err)
	}
	payload, err := json.Marshal(struct {
		SessionID string `json:"session_id"`
	}{SessionID: cronSess})
	if err != nil {
		t.Fatalf("marshal turn payload: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('turn-cron-orphan', 'turn', ?, 'succeeded', ?, ?)`,
		payload, nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}

	activities, err := turnstore.NewTurnStore(db).PrincipalActivity(ctx)
	if err != nil {
		t.Fatalf("PrincipalActivity: %v", err)
	}
	if len(activities) != 0 {
		t.Fatalf("PrincipalActivity = %+v, want cron:* excluded", activities)
	}

	report, _, err := erasePrincipal(ctx, db, principal.ErasureScope{PrincipalID: principalID, Apply: true}, artifactRoot)
	if err != nil {
		t.Fatalf("erasePrincipal: %v", err)
	}
	if report.Count(principal.ErasureLineRunSessions) != 1 || report.Count(principal.ErasureLineSessions) != 0 {
		t.Fatalf("erasure counts = (run_sessions=%d, sessions=%d), want (1, 0)",
			report.Count(principal.ErasureLineRunSessions), report.Count(principal.ErasureLineSessions))
	}
	var remainingRuns int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM durable_run WHERE key = 'turn-cron-orphan'`).Scan(&remainingRuns); err != nil {
		t.Fatalf("count durable_run: %v", err)
	}
	if remainingRuns != 0 {
		t.Fatalf("orphaned turn durable_run was not erased: remaining = %d", remainingRuns)
	}
}
