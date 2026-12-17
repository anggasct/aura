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
	"github.com/anggasct/aura/internal/platform/turn"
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
	t.Parallel()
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
	t.Parallel()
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
		 VALUES ('ev-cron-1', ?, 1, 'turn-cron-1', 'inv-1', 'agent', 'turn.message', 1, '{}', ?)`,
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
	t.Parallel()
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
		 VALUES ('ev-recent-wf', 'wf-run-blocked-recent', 1, 't-recent', 'i-1', 'agent', 'turn.message', 1, '{}', ?)`,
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
	t.Parallel()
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

func TestRunSessionRetentionDurableAndChildBarriers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openRunSessionRetentionDB(t)
	oldTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	oldStr := oldTime.Format(time.RFC3339Nano)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at)
		 VALUES ('def-d', 1, 'goal', 'defined', '{}', 'sha', ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert workflow_definition: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_run (id, definition_id, definition_version, durable_key, goal, input_json, status, created_at, updated_at, principal_id, principal_class, agent_id)
		 VALUES ('run-dur', 'def-d', 1, 'workflow/run-dur', 'goal', '{}', 'succeeded', ?, ?, ?, 'owner', 'main')`,
		oldStr, oldStr, principal.OwnerID,
	); err != nil {
		t.Fatalf("insert workflow_run: %v", err)
	}

	cronFireSess := "cron:job-d:20260101T000000.000000000"
	cronTurnSess := "cron:job-d:20260101T000001.000000000"
	cronActiveSess := "cron:job-d:20260101T000002.000000000"
	cronChildSess := "cron:job-d:20260101T000003.000000000"
	childSubSess := "child-sub-1"

	for _, sid := range []string{"wf-run-dur", cronFireSess, cronTurnSess, cronActiveSess, cronChildSess, childSubSess} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			sid, principal.OwnerID, oldStr, oldStr,
		); err != nil {
			t.Fatalf("insert session %s: %v", sid, err)
		}
	}

	for _, dr := range []struct {
		key     string
		handler string
	}{
		{key: "workflow/run-dur", handler: "workflow"},
		{key: "schedule/job-d/20260101T000000.000000000Z", handler: "schedule"},
		{key: "turn-retained-1", handler: "turn"},
		{key: "child/c-retained", handler: "child"},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, ?, '{}', 'succeeded', ?, ?)`,
			dr.key, dr.handler, oldStr, oldStr,
		); err != nil {
			t.Fatalf("insert durable_run %s: %v", dr.key, err)
		}
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
		 VALUES ('ev-turn-dur', ?, 1, 'turn-retained-1', 'inv-1', 'agent', 'turn.message', 1, '{}', ?),
		        ('ev-active-turn', ?, 1, 'turn-active-1', 'inv-2', 'agent', 'turn.message', 1, '{}', ?)`,
		cronTurnSess, oldStr, cronActiveSess, oldStr,
	); err != nil {
		t.Fatalf("insert runtime_event: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_session_turn (turn_id, session_id, sequence, state, descriptor_json, created_at, updated_at)
		 VALUES ('turn-active-1', ?, 1, 'active', '{}', ?, ?)`,
		cronActiveSess, oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert durable_session_turn: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO child_run (id, idempotency_key, parent_session_id, parent_turn_id, parent_invocation_id, child_session_id, durable_key, context_digest, grants_json, budget_json, state, deadline, created_at, updated_at)
		 VALUES ('c-retained', 'idem-cr', ?, 't-1', 'inv-cr', ?, 'child/c-retained', 'dig', '[]', '{}', 'succeeded', ?, ?, ?)`,
		cronChildSess, childSubSess, oldStr, oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert child_run: %v", err)
	}

	turns := turnstore.NewTurnStore(db)
	retainedRuns, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		t.Fatalf("NewRetainedRunCheck: %v", err)
	}
	taintStore := workspace.NewTaintStore(db)
	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	wfReport, err := workflow.PruneEndedRuns(ctx, db, &workflow.RetentionOptions{
		Sessions:       turns,
		Durable:        retainedRuns,
		Effects:        effectRetentionPort{db: db},
		Children:       childRetentionPort{db: db},
		WorkspaceTaint: taintStore,
	}, cutoff, 10)
	if err != nil {
		t.Fatalf("PruneEndedRuns: %v", err)
	}
	if wfReport.DeletedRuns != 0 || wfReport.DeletedSessions != 0 {
		t.Fatalf("durable-backed workflow run was pruned: %+v", wfReport)
	}

	schedReport, err := schedule.PruneRunSessions(ctx, db, &schedule.SessionRetentionOptions{
		Store:          schedStore,
		Sessions:       turns,
		Durable:        retainedRuns,
		Effects:        effectRetentionPort{db: db},
		Children:       childRetentionPort{db: db},
		Proposals:      proposalRetentionPort{db: db},
		WorkspaceTaint: taintStore,
	}, cutoff, 10)
	if err != nil {
		t.Fatalf("PruneRunSessions: %v", err)
	}
	if schedReport.DeletedSessions != 0 {
		t.Fatalf("durable/child-blocked cron sessions were pruned: %+v", schedReport)
	}
}

func TestRunSessionRetentionEffectIntentAndApprovalBarriers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openRunSessionRetentionDB(t)
	oldTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	oldStr := oldTime.Format(time.RFC3339Nano)
	recentStr := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)

	sessPrepared := "cron:job-e:20260101T000001.000000000"
	sessStarted := "cron:job-e:20260101T000002.000000000"
	sessRecentFin := "cron:job-e:20260101T000003.000000000"
	sessApproved := "cron:job-e:20260101T000004.000000000"
	sessExpired := "cron:job-e:20260101T000005.000000000"

	for _, sid := range []string{sessPrepared, sessStarted, sessRecentFin, sessApproved, sessExpired} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			sid, principal.OwnerID, oldStr, oldStr,
		); err != nil {
			t.Fatalf("insert session %s: %v", sid, err)
		}
	}

	intents := []struct {
		id         string
		sessionID  string
		state      string
		finishedAt any
	}{
		{id: "ei-prep", sessionID: sessPrepared, state: "prepared", finishedAt: nil},
		{id: "ei-start", sessionID: sessStarted, state: "started", finishedAt: nil},
		{id: "ei-recent", sessionID: sessRecentFin, state: "succeeded", finishedAt: recentStr},
		{id: "ei-appr", sessionID: sessApproved, state: "failed", finishedAt: oldStr},
		{id: "ei-exp", sessionID: sessExpired, state: "succeeded", finishedAt: oldStr},
	}
	for _, in := range intents {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, finished_at, updated_at)
			 VALUES (?, ?, 't-1', 'c-1', ?, 'telegram', 'send', 'effectful', ?, 'dig', '{}', ?, ?, ?)`,
			in.id, in.sessionID, "k-"+in.id, in.state, oldStr, in.finishedAt, oldStr,
		); err != nil {
			t.Fatalf("insert effect_intent %s: %v", in.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO effect_approval (id, intent_id, action, request_digest, owner_id, reason, token_hash, issued_at, expires_at)
		 VALUES ('ea-1', 'ei-appr', 'retry', 'dig', ?, 'audit', 'tok-hash-1', ?, ?)`,
		principal.OwnerID, oldStr, recentStr,
	); err != nil {
		t.Fatalf("insert effect_approval: %v", err)
	}

	schedStore, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	retainedRuns, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		t.Fatalf("NewRetainedRunCheck: %v", err)
	}
	report, err := schedule.PruneRunSessions(ctx, db, &schedule.SessionRetentionOptions{
		Store:          schedStore,
		Sessions:       turnstore.NewTurnStore(db),
		Durable:        retainedRuns,
		Effects:        effectRetentionPort{db: db},
		Children:       childRetentionPort{db: db},
		Proposals:      proposalRetentionPort{db: db},
		WorkspaceTaint: workspace.NewTaintStore(db),
	}, cutoff, 2)
	if err != nil {
		t.Fatalf("PruneRunSessions: %v", err)
	}
	if report.DeletedSessions != 1 {
		t.Fatalf("DeletedSessions = %d, want 1 (only expired unapproved terminal effect session)", report.DeletedSessions)
	}
	var expiredIntentCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM effect_intent WHERE id = 'ei-exp'`).Scan(&expiredIntentCount); err != nil {
		t.Fatalf("count ei-exp: %v", err)
	}
	if expiredIntentCount != 0 {
		t.Fatalf("expired unapproved terminal effect_intent count = %d, want 0 (cascaded)", expiredIntentCount)
	}
	var protectedCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id IN (?, ?, ?, ?)`,
		sessPrepared, sessStarted, sessRecentFin, sessApproved).Scan(&protectedCount); err != nil {
		t.Fatalf("count protected sessions: %v", err)
	}
	if protectedCount != 4 {
		t.Fatalf("protected sessions remaining = %d, want 4", protectedCount)
	}
}

func TestRunSessionRetentionWorkflowTreeBarriersAndKeysetPagination(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openRunSessionRetentionDB(t)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	recentStr := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at)
		 VALUES ('def-t', 1, 'goal', 'defined', '{}', 'sha', ?)`,
		t0.Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("insert workflow_definition: %v", err)
	}

	runs := []struct {
		id         string
		status     string
		updatedAt  string
		originSess any
		notifiedAt any
		parent     any
	}{
		{id: "root-running-child", status: "succeeded", updatedAt: t0.Add(1 * time.Second).Format(time.RFC3339Nano)},
		{id: "child-running", status: "running", updatedAt: t0.Add(1 * time.Second).Format(time.RFC3339Nano), parent: "root-running-child"},
		{id: "root-recent-child", status: "succeeded", updatedAt: t0.Add(2 * time.Second).Format(time.RFC3339Nano)},
		{id: "child-recent", status: "succeeded", updatedAt: recentStr, parent: "root-recent-child"},
		{id: "root-unnotified", status: "succeeded", updatedAt: t0.Add(3 * time.Second).Format(time.RFC3339Nano), originSess: "owner-chat", notifiedAt: nil},
		{id: "root-eligible", status: "succeeded", updatedAt: t0.Add(4 * time.Second).Format(time.RFC3339Nano), originSess: "owner-chat", notifiedAt: t0.Add(4 * time.Second).Format(time.RFC3339Nano)},
	}
	for _, r := range runs {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO workflow_run (id, definition_id, definition_version, durable_key, goal, input_json, status, created_at, updated_at, principal_id, principal_class, agent_id, origin_session_id, completion_notified_at, parent_run_id)
			 VALUES (?, 'def-t', 1, ?, 'goal', '{}', ?, ?, ?, ?, 'owner', 'main', ?, ?, ?)`,
			r.id, "dur-"+r.id, r.status, r.updatedAt, r.updatedAt, principal.OwnerID, r.originSess, r.notifiedAt, r.parent,
		); err != nil {
			t.Fatalf("insert workflow_run %s: %v", r.id, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			"wf-"+r.id, principal.OwnerID, r.updatedAt, r.updatedAt,
		); err != nil {
			t.Fatalf("insert session wf-%s: %v", r.id, err)
		}
	}

	retainedRuns, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		t.Fatalf("NewRetainedRunCheck: %v", err)
	}
	report, err := workflow.PruneEndedRuns(ctx, db, &workflow.RetentionOptions{
		Sessions:       turnstore.NewTurnStore(db),
		Durable:        retainedRuns,
		Effects:        effectRetentionPort{db: db},
		Children:       childRetentionPort{db: db},
		WorkspaceTaint: workspace.NewTaintStore(db),
	}, cutoff, 1)
	if err != nil {
		t.Fatalf("PruneEndedRuns: %v", err)
	}
	if report.DeletedRuns != 1 || report.DeletedSessions != 1 {
		t.Fatalf("report = %+v, want DeletedRuns=1 DeletedSessions=1", report)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_run WHERE id = 'root-eligible'`).Scan(&remaining); err != nil {
		t.Fatalf("count root-eligible: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("root-eligible was not pruned")
	}
	var blockedRemaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_run`).Scan(&blockedRemaining); err != nil {
		t.Fatalf("count remaining runs: %v", err)
	}
	if blockedRemaining != 5 {
		t.Fatalf("blocked workflow_run count = %d, want 5", blockedRemaining)
	}
}

func TestRunSessionRetentionCronBarriersCascadesAndSweeperAfterPrune(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, artifactRoot := openRunSessionRetentionDB(t)
	oldTime := time.Now().UTC().Add(-60 * 24 * time.Hour).Truncate(time.Second)
	oldStr := oldTime.Format(time.RFC3339Nano)
	recentStr := time.Now().UTC().Add(-1 * time.Hour).Truncate(time.Second).Format(time.RFC3339Nano)

	blockedRecentEv := "cron:job-c:20250101T000001.000000000"
	blockedLegacy := "cron:job-legacy-fired"
	eligibleSess := "cron:job-c:20250101T000002.000000000"

	for _, sid := range []string{blockedRecentEv, blockedLegacy, eligibleSess} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			sid, principal.OwnerID, oldStr, oldStr,
		); err != nil {
			t.Fatalf("insert session %s: %v", sid, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_job (id, name, cron_expression, timezone, prompt, origin_channel, origin_destination, overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at)
		 VALUES ('job-legacy-fired', 'Legacy', '0 * * * *', 'UTC', 'run', 'terminal', 'local', 'skip', 60, 'active', 1, ?, ?)`,
		oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert scheduled_job: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_occurrence (id, job_id, job_version, scheduled_for_utc, state, created_at, updated_at)
		 VALUES ('occ-legacy-fired', 'job-legacy-fired', 1, ?, 'fired', ?, ?)`,
		oldStr, oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert scheduled_occurrence: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at)
		 VALUES ('ev-cron-recent', ?, 1, 't-rec', 'inv-1', 'agent', 'turn.message', 1, '{}', ?),
		        ('ev-cron-taint', ?, 1, 't-el', 'inv-2', 'system', ?, 1, '{}', ?)`,
		blockedRecentEv, recentStr, eligibleSess, turn.EventKindSessionTainted, oldStr,
	); err != nil {
		t.Fatalf("insert runtime_event: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, tainted, created_at)
		 VALUES ('mem-el-1', ?, ?, 'event_text', 1, 1, 'cron output', 'derived_untrusted', 1, ?)`,
		principal.OwnerID, eligibleSess, oldStr,
	); err != nil {
		t.Fatalf("insert memory_document: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO memory_embedding (document_id, fingerprint, content_sha256, vector, created_at)
		 VALUES ('mem-el-1', 'fp-1', 'sha-1', X'01020304', ?)`,
		oldStr,
	); err != nil {
		t.Fatalf("insert memory_embedding: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at)
		 VALUES ('schedule/job-c/20250101T000002.000000000Z', 'schedule', '{}', 'succeeded', ?, ?)`,
		oldStr, oldStr,
	); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}

	afterPrune, err := runSessionRetentionAfterPrune(db, turnstore.NewTurnStore(db), artifactRoot, 30*24*time.Hour, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("runSessionRetentionAfterPrune: %v", err)
	}
	sweeper, err := durablesqlite.NewRetentionSweeper(&durablesqlite.RetentionSweeperOptions{
		Pruner:     retentionRuntime(t, db),
		Handlers:   testRetentionHandlers(),
		AfterPrune: afterPrune,
		Retention:  30 * 24 * time.Hour,
		Batch:      100,
	})
	if err != nil {
		t.Fatalf("NewRetentionSweeper: %v", err)
	}
	counts, err := sweeper.DeleteOrphansThenPrune(ctx)
	if err != nil {
		t.Fatalf("DeleteOrphansThenPrune: %v", err)
	}
	if counts.Deleted != 1 || counts.PrunedExtra != 1 {
		t.Fatalf("counts = %+v, want Deleted=1 PrunedExtra=1", counts)
	}

	for _, q := range []struct {
		name string
		sql  string
	}{
		{name: "eligible session", sql: `SELECT COUNT(*) FROM session WHERE id = 'cron:job-c:20250101T000002.000000000'`},
		{name: "session.tainted.v1 event", sql: `SELECT COUNT(*) FROM runtime_event WHERE id = 'ev-cron-taint'`},
		{name: "memory_document", sql: `SELECT COUNT(*) FROM memory_document WHERE id = 'mem-el-1'`},
		{name: "memory_embedding", sql: `SELECT COUNT(*) FROM memory_embedding WHERE document_id = 'mem-el-1'`},
	} {
		var n int
		if err := db.QueryRowContext(ctx, q.sql).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", q.name, err)
		}
		if n != 0 {
			t.Fatalf("%s count = %d, want 0", q.name, n)
		}
	}
	var blockedRemaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id IN (?, ?)`, blockedRecentEv, blockedLegacy).Scan(&blockedRemaining); err != nil {
		t.Fatalf("count blocked sessions: %v", err)
	}
	if blockedRemaining != 2 {
		t.Fatalf("blocked cron sessions remaining = %d, want 2", blockedRemaining)
	}
}
