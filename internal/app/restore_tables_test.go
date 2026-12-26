package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
)

func TestRestoreTableRegistryCoversAllSchemas(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name ASC`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer func() { _ = rows.Close() }()

	actualTables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		if storage.IsSQLiteInternalOrShadowTable(name) {
			continue
		}
		actualTables[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master: %v", err)
	}

	reg := storage.RestoreTableMap()
	var missing []string
	for name := range actualTables {
		if _, ok := reg[name]; !ok {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Fatalf("unclassified tables in restore registry: %s", strings.Join(missing, ", "))
	}

	var extra []string
	for name := range reg {
		if !actualTables[name] {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	if len(extra) > 0 {
		t.Fatalf("stale tables in restore registry not present in schema: %s", strings.Join(extra, ", "))
	}
}

func TestCrossGroupRestoreZeroForeignKeyViolations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	liveDBPath := filepath.Join(root, "aura.db")
	backupRoot := filepath.Join(root, "backups")
	migrations := Migrations()

	db, err := sqlite.OpenAndMigrate(ctx, liveDBPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	nowStr := sqlite.FormatTime(now)

	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-backup', 'owner-1', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert backup session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at) VALUES ('ev-backup', 'sess-backup', 1, 'turn-b1', 'inv-b1', 'user', 'turn.message', 1, '{}', ?)`, nowStr); err != nil {
		t.Fatalf("insert backup event: %v", err)
	}

	backupID := storage.BackupSnapshotDirNameForKind(now, storage.BackupKindNightly)
	backupDir := filepath.Join(backupRoot, backupID)
	if _, err := storage.BackupV2(ctx, db, backupDir, &storage.BackupOptions{
		Kind:              storage.BackupKindNightly,
		DataRoot:          root,
		SkipDiskPreflight: true,
		Now:               func() time.Time { return now },
	}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	manifestSHA, err := storage.ManifestSHA256(backupDir)
	if err != nil {
		t.Fatalf("ManifestSHA256: %v", err)
	}

	laterStr := sqlite.FormatTime(now.Add(time.Hour))
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-live-only', 'owner-1', ?, ?)`, laterStr, laterStr); err != nil {
		t.Fatalf("insert live-only session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, author, kind, schema_version, payload_json, created_at) VALUES ('ev-live-only', 'sess-live-only', 1, 'turn-l1', 'inv-l1', 'user', 'turn.message', 1, '{}', ?)`, laterStr); err != nil {
		t.Fatalf("insert live-only event: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, updated_at)
		VALUES ('eff-live-1', 'sess-live-only', 'turn-1', 'tc-1', 'idem-1', 'email', 'send', 'irreversible', 'succeeded', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', '{}', ?, ?)`,
		laterStr, laterStr,
	); err != nil {
		t.Fatalf("insert live effect_intent: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO webhook_execution (id, key_id, event_id, nonce, body_digest, state, result_event_id, created_at, updated_at, expires_at)
		VALUES ('wh-live-1', 'key-1', 'wh-ev-1', 'nonce-1', 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'completed', 'ev-live-only', ?, ?, ?)`,
		laterStr, laterStr, laterStr,
	); err != nil {
		t.Fatalf("insert live webhook_execution: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_reservation (id, invocation_id, attempt, model_definition_id, window_day, window_month, reserved_cost_micros, state, expires_at, created_at, updated_at)
		VALUES ('res-live-1', 'inv-live-1', 1, 'test-model', '2026-12-25', '2026-12', 50000, 'settled', ?, ?, ?)`,
		laterStr, laterStr, laterStr,
	); err != nil {
		t.Fatalf("insert live usage_reservation: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close live db: %v", err)
	}

	if err := storage.WriteRestoreRequest(root, &storage.RestoreRequest{
		BackupID:       backupID,
		ManifestSHA256: manifestSHA,
		Mode:           storage.RestoreModeInPlace,
		RequestedAt:    now.Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("WriteRestoreRequest: %v", err)
	}

	st, err := storage.ExecuteOrResumeRestore(ctx, &storage.RestoreEngineOptions{
		DataRoot:     root,
		BackupDir:    backupRoot,
		ArtifactRoot: root,
		Migrations:   migrations,
		Now:          func() time.Time { return now.Add(2 * time.Hour) },
	})
	if err != nil {
		t.Fatalf("ExecuteOrResumeRestore: %v", err)
	}
	if st.Phase != storage.PhaseBootVerifying {
		t.Fatalf("phase = %q, want %q", st.Phase, storage.PhaseBootVerifying)
	}
	if st.DataEpochAfter != 2 {
		t.Fatalf("DataEpochAfter = %d, want 2", st.DataEpochAfter)
	}

	restoredDB, err := sqlite.OpenReadOnly(ctx, liveDBPath)
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer func() { _ = restoredDB.Close() }()

	integrity, err := sqlite.VerifyIntegrity(ctx, restoredDB)
	if err != nil {
		t.Fatalf("VerifyIntegrity: %v", err)
	}
	if !integrity.IntegrityOK || !integrity.ForeignKeysOK || integrity.ForeignKeyRows != 0 {
		t.Fatalf("restored DB integrity failed: %+v", integrity)
	}

	var effSess string
	if err := restoredDB.QueryRowContext(ctx, `SELECT session_id FROM effect_intent WHERE id = 'eff-live-1'`).Scan(&effSess); err != nil {
		t.Fatalf("query effect_intent: %v", err)
	}
	if effSess != storage.RestoredEffectsSessID {
		t.Fatalf("orphaned effect_intent session_id = %q, want %q", effSess, storage.RestoredEffectsSessID)
	}

	var whEventID *string
	if err := restoredDB.QueryRowContext(ctx, `SELECT result_event_id FROM webhook_execution WHERE id = 'wh-live-1'`).Scan(&whEventID); err != nil {
		t.Fatalf("query webhook_execution: %v", err)
	}
	if whEventID != nil {
		t.Fatalf("orphaned webhook_execution result_event_id = %q, want NULL", *whEventID)
	}

	var resMicros int64
	if err := restoredDB.QueryRowContext(ctx, `SELECT reserved_cost_micros FROM usage_reservation WHERE id = 'res-live-1'`).Scan(&resMicros); err != nil {
		t.Fatalf("query usage_reservation: %v", err)
	}
	if resMicros != 50000 {
		t.Fatalf("usage_reservation reserved_micros = %d, want 50000", resMicros)
	}
}

func TestRestoreReplaysAllArchiveAndProfileForgetTombstones(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	liveDBPath := filepath.Join(root, "aura.db")
	backupRoot := filepath.Join(root, "backups")
	migrations := Migrations()

	db, err := sqlite.OpenAndMigrate(ctx, liveDBPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	nowStr := sqlite.FormatTime(now)
	laterStr := sqlite.FormatTime(now.Add(time.Hour))

	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-keep', 'owner-1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-tomb', 'owner-1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, created_at) VALUES ('doc-tomb', 'owner-1', 'sess-keep', 'summary', 1, 2, 'sensitive note', 'owner_input', ?)`, []any{nowStr}},
		{`INSERT INTO profile_entity (id, owner_id, agent_id, kind, canonical_name, canonical_key, created_at, updated_at) VALUES ('ent-tomb', 'owner-1', 'main', 'person', 'Alice', 'alice', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_entity (id, owner_id, agent_id, kind, canonical_name, canonical_key, created_at, updated_at) VALUES ('ent-pf-tomb', 'owner-1', 'main', 'project', 'Apollo', 'apollo', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO memory_relation (id, owner_id, agent_id, subject_entity_id, predicate, object_literal, confidence, tainted, valid_from, created_at) VALUES ('rel-tomb', 'owner-1', 'main', 'ent-tomb', 'knows', 'Bob', 0.9, 0, ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO memory_relation_source (relation_id, source_doc_id) VALUES ('rel-tomb', 'doc-tomb')`, nil},
		{`INSERT INTO memory_playbook (id, owner_id, agent_id, slug, title, trigger_pattern, steps_json, status, tainted, created_at, updated_at) VALUES ('pb-tomb', 'owner-1', 'main', 'pb-slug', 'Playbook', 'when x', '[]', 'active', 0, ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_fact (id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at) VALUES ('fact-arch', 'owner-1', 'main', 'pref', 'color', 'blue', 'dig-1', 'active', 'owner', 1.0, 'v1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_fact (id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at) VALUES ('fact-pf-exact', 'owner-1', 'main', 'bio', 'hometown', 'Jakarta', 'dig-2', 'active', 'owner', 1.0, 'v1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_fact (id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at) VALUES ('fact-pf-cat', 'owner-1', 'main', 'medical', 'allergy', 'peanuts', 'dig-3', 'active', 'owner', 1.0, 'v1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_fact (id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at) VALUES ('fact-pf-ent', 'owner-1', 'main', 'work', 'project_role', 'lead', 'dig-4', 'active', 'owner', 1.0, 'v1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_fact_entity (fact_id, entity_id, role, created_at) VALUES ('fact-pf-ent', 'ent-pf-tomb', 'subject', ?)`, []any{nowStr}},
		{`INSERT INTO profile_fact (id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at) VALUES ('fact-pf-topic', 'owner-1', 'main', 'misc', 'hobby', 'secret-sailboat', 'dig-5', 'active', 'owner', 1.0, 'v1', ?, ?)`, []any{nowStr, nowStr}},
		{`INSERT INTO profile_fact (id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin, confidence, confidence_policy_version, created_at, updated_at) VALUES ('fact-keep', 'owner-1', 'main', 'pref', 'language', 'en', 'dig-6', 'active', 'owner', 1.0, 'v1', ?, ?)`, []any{nowStr, nowStr}},
	}
	for i, s := range stmts {
		if _, err := db.ExecContext(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed stmt %d: %v", i, err)
		}
	}

	artifacts := storage.NewArtifactStore(db, root, 10<<20)
	art, err := artifacts.Put(ctx, strings.NewReader("erased-artifact-body"), &storage.ArtifactMetadata{
		ID: "art-tomb", SessionID: "sess-keep", Filename: "secret.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put artifact: %v", err)
	}

	backupID := storage.BackupSnapshotDirNameForKind(now, storage.BackupKindNightly)
	backupDir := filepath.Join(backupRoot, backupID)
	if _, err := storage.BackupV2(ctx, db, backupDir, &storage.BackupOptions{
		Kind:              storage.BackupKindNightly,
		DataRoot:          root,
		SkipDiskPreflight: true,
		Now:               func() time.Time { return now },
	}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	manifestSHA, err := storage.ManifestSHA256(backupDir)
	if err != nil {
		t.Fatalf("ManifestSHA256: %v", err)
	}

	archiveEntries := []struct {
		id, kind, target string
		seq              int
	}{
		{"at-1", "session", "sess-tomb", 1},
		{"at-2", "memory_document", "doc-tomb", 2},
		{"at-3", "profile_fact", "fact-arch", 3},
		{"at-4", "artifact", "art-tomb", 4},
		{"at-5", "entity", "ent-tomb", 5},
		{"at-6", "playbook", "pb-tomb", 6},
	}
	prevHash := strings.Repeat("0", 64)
	for _, ae := range archiveEntries {
		entryHash := fmt.Sprintf("%064d", ae.seq)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO archive_tombstone (id, owner_id, seq, target_kind, target_id, reason, prev_tombstone_sha256, entry_sha256, sig_alg, signer_key_id, signature_b64, created_at)
			VALUES (?, 'owner-1', ?, ?, ?, 'owner_forget', ?, ?, 'ed25519', 'k1', 'c2ln', ?)`,
			ae.id, ae.seq, ae.kind, ae.target, prevHash, entryHash, laterStr,
		); err != nil {
			t.Fatalf("insert archive_tombstone %s: %v", ae.kind, err)
		}
		prevHash = entryHash
	}

	pfTombs := []struct {
		id, scope, cat, fkey, vdig, ekey, topic string
	}{
		{"pft-1", "fact", "bio", "hometown", "dig-2", "", ""},
		{"pft-2", "category", "medical", "", "", "", ""},
		{"pft-3", "entity", "", "", "", "apollo", ""},
		{"pft-4", "topic", "", "", "", "", "sailboat"},
	}
	for _, pt := range pfTombs {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO profile_forget_tombstone (id, owner_id, agent_id, scope_kind, category, fact_key, value_digest, entity_key, topic_query, source_cutoff_at, created_at)
			VALUES (?, 'owner-1', 'main', ?, ?, ?, ?, ?, ?, ?, ?)`,
			pt.id, pt.scope, pt.cat, pt.fkey, pt.vdig, pt.ekey, pt.topic, laterStr, laterStr,
		); err != nil {
			t.Fatalf("insert profile_forget_tombstone %s: %v", pt.scope, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	if err := storage.WriteRestoreRequest(root, &storage.RestoreRequest{
		BackupID:       backupID,
		ManifestSHA256: manifestSHA,
		Mode:           storage.RestoreModeInPlace,
		RequestedAt:    now.Add(2 * time.Hour),
	}); err != nil {
		t.Fatalf("WriteRestoreRequest: %v", err)
	}
	if _, err := storage.ExecuteOrResumeRestore(ctx, &storage.RestoreEngineOptions{
		DataRoot:     root,
		BackupDir:    backupRoot,
		ArtifactRoot: root,
		Migrations:   migrations,
		Now:          func() time.Time { return now.Add(2 * time.Hour) },
	}); err != nil {
		t.Fatalf("ExecuteOrResumeRestore: %v", err)
	}

	restoredDB, err := sqlite.OpenReadOnly(ctx, liveDBPath)
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer func() { _ = restoredDB.Close() }()
	integrity, err := sqlite.VerifyIntegrity(ctx, restoredDB)
	if err != nil || !integrity.IntegrityOK || !integrity.ForeignKeysOK {
		t.Fatalf("restored DB integrity failed: %+v, err=%v", integrity, err)
	}

	assertGone := func(table, col, val string) {
		t.Helper()
		var n int
		if err := restoredDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+table+`" WHERE "`+col+`" = ?`, val).Scan(&n); err != nil {
			t.Fatalf("count %s.%s=%s: %v", table, col, val, err)
		}
		if n != 0 {
			t.Fatalf("expected %s.%s=%s to stay erased, count=%d", table, col, val, n)
		}
	}
	assertGone("session", "id", "sess-tomb")
	assertGone("memory_document", "id", "doc-tomb")
	assertGone("profile_fact", "id", "fact-arch")
	assertGone("artifact_ref", "id", "art-tomb")
	assertGone("blob", "digest", art.BlobDigest)
	assertGone("profile_entity", "id", "ent-tomb")
	assertGone("memory_relation", "id", "rel-tomb")
	assertGone("memory_playbook", "id", "pb-tomb")
	assertGone("profile_fact", "id", "fact-pf-exact")
	assertGone("profile_fact", "id", "fact-pf-cat")
	assertGone("profile_fact", "id", "fact-pf-ent")
	assertGone("profile_entity", "id", "ent-pf-tomb")
	assertGone("profile_fact", "id", "fact-pf-topic")

	var keptFacts int
	if err := restoredDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact WHERE id = 'fact-keep'`).Scan(&keptFacts); err != nil || keptFacts != 1 {
		t.Fatalf("expected unrelated fact-keep preserved, count=%d err=%v", keptFacts, err)
	}
}

func TestRestoreAutomationsBetweenAndScheduleReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	liveDBPath := filepath.Join(root, "aura.db")
	backupRoot := filepath.Join(root, "backups")
	migrations := Migrations()

	db, err := sqlite.OpenAndMigrate(ctx, liveDBPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	backupAt := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	restoreAt := backupAt.Add(2 * time.Hour)
	backupAtStr := sqlite.FormatTime(backupAt)
	oneOffDueStr := sqlite.FormatTime(backupAt.Add(30 * time.Minute))
	restoreAtStr := sqlite.FormatTime(restoreAt)

	seedStmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO scheduled_job (id, name, cron_expression, timezone, prompt, origin_channel, origin_destination, overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at)
		  VALUES ('job-hourly', 'Hourly Digest', '0 * * * *', 'UTC', 'digest', 'app', 'owner', 'skip', 900, 'active', 1, ?, ?)`, []any{backupAtStr, backupAtStr}},
		{`INSERT INTO scheduled_occurrence (id, job_id, job_version, scheduled_for_utc, state, created_at, updated_at)
		  VALUES ('occ-fired', 'job-hourly', 1, ?, 'fired', ?, ?)`, []any{backupAtStr, backupAtStr, backupAtStr}},
		{`INSERT INTO proactive_trigger (id, name, kind, state, source, condition_json, fire_at, created_at, updated_at)
		  VALUES ('trig-oneoff', 'Reminder', 'one_off', 'active', 'owner', '{}', ?, ?, ?)`, []any{oneOffDueStr, backupAtStr, backupAtStr}},
		{`INSERT INTO proactive_trigger (id, name, kind, state, source, condition_json, schedule_expr, created_at, updated_at)
		  VALUES ('trig-recur', 'Recurring Check', 'recurring', 'active', 'owner', '{}', '*/30 * * * *', ?, ?)`, []any{backupAtStr, backupAtStr}},
		{`INSERT INTO goal (id, owner_id, title, intent, status, budget_micros, created_at, updated_at)
		  VALUES ('goal-1', 'owner-1', 'Track flight', 'watch', 'watching', 100000, ?, ?)`, []any{backupAtStr, backupAtStr}},
		{`INSERT INTO goal_trigger (id, goal_id, plan_revision, watcher_key, proactive_trigger_id, state, created_at, updated_at)
		  VALUES ('gt-1', 'goal-1', 1, 'watch-1', 'trig-oneoff', 'active', ?, ?)`, []any{backupAtStr, backupAtStr}},
	}
	for i, s := range seedStmts {
		if _, err := db.ExecContext(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed stmt %d: %v", i, err)
		}
	}

	backupID := storage.BackupSnapshotDirNameForKind(backupAt, storage.BackupKindNightly)
	backupDir := filepath.Join(backupRoot, backupID)
	if _, err := storage.BackupV2(ctx, db, backupDir, &storage.BackupOptions{
		Kind:              storage.BackupKindNightly,
		DataRoot:          root,
		SkipDiskPreflight: true,
		Now:               func() time.Time { return backupAt },
	}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}
	manifestSHA, err := storage.ManifestSHA256(backupDir)
	if err != nil {
		t.Fatalf("ManifestSHA256: %v", err)
	}

	preview, err := storage.PreviewBackupRestore(ctx, db, backupDir, root, &storage.RestoreEngineOptions{
		DataRoot:     root,
		ArtifactRoot: root,
		Migrations:   migrations,
		Now:          func() time.Time { return restoreAt },
	})
	if err != nil {
		t.Fatalf("PreviewBackupRestore: %v", err)
	}
	gotAutoIDs := map[string]int{}
	for _, note := range preview.AutomationsMayHaveRun {
		gotAutoIDs[note.ID] = note.MissedRuns
	}
	if gotAutoIDs["job-hourly"] != 2 || gotAutoIDs["trig-oneoff"] != 1 || gotAutoIDs["trig-recur"] != 4 {
		t.Fatalf("unexpected AutomationsMayHaveRun = %+v", preview.AutomationsMayHaveRun)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	if err := storage.WriteRestoreRequest(root, &storage.RestoreRequest{
		BackupID:       backupID,
		ManifestSHA256: manifestSHA,
		Mode:           storage.RestoreModeInPlace,
		RequestedAt:    restoreAt,
	}); err != nil {
		t.Fatalf("WriteRestoreRequest: %v", err)
	}
	st, err := storage.ExecuteOrResumeRestore(ctx, &storage.RestoreEngineOptions{
		DataRoot:     root,
		BackupDir:    backupRoot,
		ArtifactRoot: root,
		Migrations:   migrations,
		Now:          func() time.Time { return restoreAt },
	})
	if err != nil {
		t.Fatalf("ExecuteOrResumeRestore: %v", err)
	}
	if len(st.AutomationsMayHaveRun) < 3 {
		t.Fatalf("expected AutomationsMayHaveRun in restore state, got %+v", st.AutomationsMayHaveRun)
	}

	restoredDB, err := sqlite.OpenReadOnly(ctx, liveDBPath)
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer func() { _ = restoredDB.Close() }()

	var oneOffState, recurLastEval, recurLastFired, gtState, occState string
	if err := restoredDB.QueryRowContext(ctx, `SELECT state FROM proactive_trigger WHERE id = 'trig-oneoff'`).Scan(&oneOffState); err != nil {
		t.Fatalf("query trig-oneoff: %v", err)
	}
	if oneOffState != "expired" {
		t.Fatalf("trig-oneoff state = %q, want expired", oneOffState)
	}
	if err := restoredDB.QueryRowContext(ctx, `SELECT last_evaluated_at, last_fired_at FROM proactive_trigger WHERE id = 'trig-recur'`).Scan(&recurLastEval, &recurLastFired); err != nil {
		t.Fatalf("query trig-recur: %v", err)
	}
	if recurLastEval != restoreAtStr || recurLastFired != restoreAtStr {
		t.Fatalf("trig-recur timestamps = (%q, %q), want %q", recurLastEval, recurLastFired, restoreAtStr)
	}
	if err := restoredDB.QueryRowContext(ctx, `SELECT state FROM goal_trigger WHERE id = 'gt-1'`).Scan(&gtState); err != nil {
		t.Fatalf("query gt-1: %v", err)
	}
	if gtState != "deleted" {
		t.Fatalf("goal_trigger gt-1 state = %q, want deleted", gtState)
	}
	if err := restoredDB.QueryRowContext(ctx, `SELECT state FROM scheduled_occurrence WHERE id = 'occ-fired'`).Scan(&occState); err != nil {
		t.Fatalf("query occ-fired: %v", err)
	}
	if occState != "cancelled" && occState != "expired" {
		t.Fatalf("scheduled_occurrence occ-fired state = %q, want cancelled or expired", occState)
	}
}

func TestRestoreBootVerifierWaitsForReadyzAndRevertsOnAttemptTwo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	migrations := Migrations()

	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	nowStr := sqlite.FormatTime(time.Now().UTC())
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-original', 'owner-1', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert original session: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	rawOrig, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read orig db: %v", err)
	}
	prevPath := dbPath + ".prev"
	if err := os.WriteFile(prevPath, rawOrig, 0o600); err != nil {
		t.Fatalf("write prev db: %v", err)
	}

	bootState := &storage.RestoreState{
		Phase:           storage.PhaseBootVerifying,
		BackupID:        "backup-20261225T030000.000000000Z-nightly",
		Mode:            storage.RestoreModeInPlace,
		BootAttempts:    2,
		DataEpochBefore: 1,
		DataEpochAfter:  2,
	}
	if err := storage.WriteRestoreState(root, bootState); err != nil {
		t.Fatalf("WriteRestoreState: %v", err)
	}

	failProbe, err := health.NewProbeServer(&health.ProbeServerOptions{
		Listen:  "127.0.0.1:0",
		Version: "test",
		Evaluate: func(context.Context) []health.Finding {
			return []health.Finding{{
				Component: health.ComponentMigration,
				Code:      "boot_failed",
				Status:    health.StatusDown,
				Detail:    "simulated boot failure",
			}}
		},
	})
	if err != nil {
		t.Fatalf("NewProbeServer fail: %v", err)
	}
	failLn, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fail probe: %v", err)
	}
	probeCtx, cancelFail := context.WithCancel(ctx)
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		_ = failProbe.Serve(probeCtx, failLn)
	}()

	var failErr atomic.Pointer[error]
	verifier := &restoreBootVerifier{
		dataRoot:     root,
		probe:        failProbe,
		timeout:      250 * time.Millisecond,
		pollInterval: 30 * time.Millisecond,
		onFail: func(e error) {
			failErr.Store(&e)
		},
	}
	verifier.Run(ctx)
	cancelFail()
	<-probeDone

	if failErr.Load() == nil || !fault.HasCode(*failErr.Load(), storage.ErrorCodeRestoreFailed) {
		t.Fatalf("expected onFail with ErrorCodeRestoreFailed, got %v", failErr.Load())
	}
	stAfterFail, err := storage.ReadRestoreState(root)
	if err != nil || stAfterFail.Phase != storage.PhaseBootVerifying {
		t.Fatalf("expected state to remain boot_verifying after failed readyz, got (%+v, %v)", stAfterFail, err)
	}
	if _, err := os.Stat(prevPath); err != nil {
		t.Fatalf("aura.db.prev must not be deleted before readyz passes: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Storage.Path = root
	handleRestoreBootFailure(ctx, &appconfig.LoadResult{Config: &cfg}, stAfterFail, errors.New("readyz failed"))
	stReverted, err := storage.ReadRestoreState(root)
	if err != nil || stReverted.Phase != storage.PhaseReverted {
		t.Fatalf("expected in-process revert on attempt 2, got (%+v, %v)", stReverted, err)
	}

	if err := os.WriteFile(prevPath, rawOrig, 0o600); err != nil {
		t.Fatalf("recreate prev db: %v", err)
	}
	bootState.Phase = storage.PhaseBootVerifying
	bootState.BootAttempts = 1
	if err := storage.WriteRestoreState(root, bootState); err != nil {
		t.Fatalf("WriteRestoreState ok case: %v", err)
	}
	okProbe, err := health.NewProbeServer(&health.ProbeServerOptions{
		Listen:  "127.0.0.1:0",
		Version: "test",
		Evaluate: func(context.Context) []health.Finding {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewProbeServer ok: %v", err)
	}
	okLn, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ok probe: %v", err)
	}
	okCtx, cancelOK := context.WithCancel(ctx)
	okDone := make(chan struct{})
	go func() {
		defer close(okDone)
		_ = okProbe.Serve(okCtx, okLn)
	}()
	okVerifier := &restoreBootVerifier{
		dataRoot:     root,
		probe:        okProbe,
		timeout:      2 * time.Second,
		pollInterval: 30 * time.Millisecond,
	}
	okVerifier.Run(ctx)
	cancelOK()
	<-okDone

	stDone, err := storage.ReadRestoreState(root)
	if err != nil || stDone.Phase != storage.PhaseDone {
		t.Fatalf("expected state done after readyz 200, got (%+v, %v)", stDone, err)
	}
	if _, err := os.Stat(prevPath); !os.IsNotExist(err) {
		t.Fatalf("expected aura.db.prev removed after verified boot, err=%v", err)
	}
}

func TestAppBackupServiceUpdatePlanPersistsAndNotifiesHygiene(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	cfg := appconfig.Default()
	cfg.Storage.Path = root
	origAt := cfg.Storage.BackupAt
	liveCfg := &atomic.Pointer[appconfig.Config]{}
	liveCfg.Store(&cfg)

	hygieneRef := &atomic.Pointer[storage.HygieneRunner]{}
	hygieneRunner, err := storage.NewHygieneRunner(&storage.HygieneOptions{
		DB:              db,
		DBPath:          dbPath,
		DataRoot:        root,
		ArtifactRoot:    root,
		BackupDir:       filepath.Join(root, storage.DefaultBackupDirName),
		BackupAt:        cfg.Storage.BackupAt,
		BackupEvery:     cfg.Storage.BackupEvery,
		BackupRetention: cfg.Storage.BackupRetention,
		ScheduleProvider: func() (string, string, *time.Location, int) {
			cur := liveCfg.Load()
			return cur.Storage.BackupAt, cur.Storage.BackupEvery, time.UTC, cur.Storage.BackupRetention
		},
	})
	if err != nil {
		t.Fatalf("NewHygieneRunner: %v", err)
	}
	hygieneRef.Store(hygieneRunner)

	runCtx, cancelRun := context.WithCancel(ctx)
	hygieneDone := make(chan struct{})
	go func() {
		defer close(hygieneDone)
		_ = hygieneRunner.Run(runCtx)
	}()
	defer func() {
		cancelRun()
		<-hygieneDone
	}()

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	coordinator := appconfig.NewReloadCoordinator(
		liveConfigReloadHook{liveCfg: liveCfg, vault: secret.New()},
		storageBackupReloadHook{hygieneRef: hygieneRef},
	)
	ctrlSvc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		Store:  store,
		Vault:  secret.New(),
		Reload: coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	backupSvc := newAppBackupService(&cfg, liveCfg, "", db, nil, ctrlSvc, store, nil, nil, root, nil, nil)

	dev := &appdevice.Device{
		ID:           "dev-owner-1",
		OwnerID:      principal.OwnerID,
		Capabilities: []string{appdevice.CapabilityConfigAdmin},
	}
	resp, err := backupSvc.UpdateBackupPlan(ctx, dev, appchannel.BackupPlanRequest{
		BackupAt:        "04:30",
		BackupEvery:     storage.BackupEveryWeekly,
		BackupRetention: 14,
	})
	if err != nil {
		t.Fatalf("UpdateBackupPlan: %v", err)
	}
	if resp.Plan.BackupAt != "04:30" || resp.Plan.BackupEvery != storage.BackupEveryWeekly || resp.Plan.BackupRetention != 14 {
		t.Fatalf("unexpected plan response: %+v", resp.Plan)
	}
	if cfg.Storage.BackupAt != origAt {
		t.Fatalf("original cfg mutated in place: got %q, want %q", cfg.Storage.BackupAt, origAt)
	}
	reloaded := liveCfg.Load()
	if reloaded.Storage.BackupAt != "04:30" || reloaded.Storage.BackupEvery != storage.BackupEveryWeekly || reloaded.Storage.BackupRetention != 14 {
		t.Fatalf("liveCfg not atomically updated: %+v", reloaded.Storage)
	}
	active, rev, err := store.Active(ctx)
	if err != nil || active.ActiveRevision < 1 || rev == nil || !strings.Contains(rev.SnapshotJSON, `"04:30"`) {
		t.Fatalf("expected durable config_revision persisted, active=%+v rev=%v err=%v", active, rev, err)
	}
}

func TestPrincipalErasePreservesUnrelatedBackupPinnedBlobs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := hardErasePrincipalBlobs(ctx, nil, root, time.Now().UTC()); err == nil {
		t.Fatal("expected hardErasePrincipalBlobs to fail closed when db == nil")
	}

	nowStr := sqlite.FormatTime(time.Now().UTC())
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-owner', 'owner-1', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert owner session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-target', 'discord:u-erase', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert target session: %v", err)
	}

	store := storage.NewArtifactStore(db, root, 10<<20)
	pinnedArt, err := store.Put(ctx, strings.NewReader("unrelated-backup-pinned-blob"), &storage.ArtifactMetadata{
		ID: "art-pinned", SessionID: "sess-owner", Filename: "pinned.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put pinned: %v", err)
	}
	if err := store.Unlink(ctx, pinnedArt.ID); err != nil {
		t.Fatalf("Unlink pinned: %v", err)
	}
	sharedArtOwner, err := store.Put(ctx, strings.NewReader("shared-between-two-sessions"), &storage.ArtifactMetadata{
		ID: "art-shared-owner", SessionID: "sess-owner", Filename: "shared.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put shared owner: %v", err)
	}
	if _, err := store.Put(ctx, strings.NewReader("shared-between-two-sessions"), &storage.ArtifactMetadata{
		ID: "art-shared-target", SessionID: "sess-target", Filename: "shared.txt", MediaType: "text/plain",
	}); err != nil {
		t.Fatalf("Put shared target: %v", err)
	}
	targetOnlyArt, err := store.Put(ctx, strings.NewReader("target-principal-exclusive-blob"), &storage.ArtifactMetadata{
		ID: "art-target-only", SessionID: "sess-target", Filename: "target.txt", MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("Put target-only: %v", err)
	}

	_, erasedBlobs, err := erasePrincipal(ctx, db, principal.ErasureScope{PrincipalID: "discord:u-erase", Apply: true}, root)
	if err != nil {
		t.Fatalf("erasePrincipal: %v", err)
	}
	if erasedBlobs != 1 {
		t.Fatalf("erasedBlobs = %d, want 1 (only target-exclusive blob)", erasedBlobs)
	}

	var pinnedCount, sharedCount, targetCount int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blob WHERE digest = ?`, pinnedArt.BlobDigest).Scan(&pinnedCount)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blob WHERE digest = ?`, sharedArtOwner.BlobDigest).Scan(&sharedCount)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blob WHERE digest = ?`, targetOnlyArt.BlobDigest).Scan(&targetCount)
	if pinnedCount != 1 {
		t.Fatalf("unrelated Tier-2 backup-pinned blob was destroyed, count=%d", pinnedCount)
	}
	if sharedCount != 1 {
		t.Fatalf("shared blob still referenced by owner session was destroyed, count=%d", sharedCount)
	}
	if targetCount != 0 {
		t.Fatalf("target-only blob was not hard-erased, count=%d", targetCount)
	}
}

func TestAppBackupServiceGoBackPreVerifiesBeforeConsumingChallenge(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	root := t.TempDir()
	backupRoot := filepath.Join(root, storage.DefaultBackupDirName)
	dbPath := filepath.Join(root, "aura.db")
	db, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	cfg := appconfig.Default()
	cfg.Storage.Path = root
	liveCfg := &atomic.Pointer[appconfig.Config]{}
	liveCfg.Store(&cfg)

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	var restartCalled atomic.Bool
	backupSvc := newAppBackupService(&cfg, liveCfg, "", db, nil, nil, store, nil, nil, root, func() {
		restartCalled.Store(true)
	}, nil)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:           "dev-owner-goback",
		OwnerID:      principal.OwnerID,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: []string{appdevice.CapabilityConfigAdmin},
	}

	bID := storage.BackupSnapshotDirNameForKind(time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC), storage.BackupKindNightly)
	bDir := filepath.Join(backupRoot, bID)
	if _, err := storage.BackupV2(ctx, db, bDir, &storage.BackupOptions{
		Kind:              storage.BackupKindNightly,
		DataRoot:          root,
		SkipDiskPreflight: true,
	}); err != nil {
		t.Fatalf("BackupV2: %v", err)
	}

	corruptPath := filepath.Join(bDir, "aura.db")
	rawDB, err := os.ReadFile(corruptPath)
	if err != nil {
		t.Fatalf("read backup db: %v", err)
	}
	rawDB[len(rawDB)/2] ^= 0xFF
	if err := os.WriteFile(corruptPath, rawDB, 0o600); err != nil {
		t.Fatalf("corrupt backup db: %v", err)
	}

	manifestSHA, err := storage.ManifestSHA256(bDir)
	if err != nil {
		t.Fatalf("ManifestSHA256: %v", err)
	}
	payloadSHA := configcontrol.BuildBackupGoBackPayloadSHA256(string(storage.RestoreModeInPlace), bID, manifestSHA)
	ch, err := store.IssueChallenge(ctx, dev.ID, dev.OwnerID, configcontrol.ActionBackupGoBack, 1, payloadSHA)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	msg, err := configcontrol.BuildConfigApplyMessage(dev.ID, ch.Nonce, 1, payloadSHA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	proof := &configcontrol.UnlockProof{
		Nonce:     ch.Nonce,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
	}

	_, err = backupSvc.StartGoBack(ctx, dev, bID, appchannel.BackupGoBackRequest{
		ManifestSHA256: manifestSHA,
		UnlockProof:    proof,
	})
	if !fault.HasCode(err, storage.ErrorCodeBackupDamaged) {
		t.Fatalf("StartGoBack on damaged backup = %v, want ErrorCodeBackupDamaged", err)
	}
	if restartCalled.Load() {
		t.Fatal("requestRestart must not be called when target backup is damaged")
	}
	var consumedAt *string
	if err := db.QueryRowContext(ctx, `SELECT consumed_at FROM app_config_challenge WHERE nonce = ?`, ch.Nonce).Scan(&consumedAt); err != nil {
		t.Fatalf("query challenge: %v", err)
	}
	if consumedAt != nil && *consumedAt != "" {
		t.Fatalf("challenge must NOT be consumed when target backup fails verification, consumed_at=%q", *consumedAt)
	}
	sets, err := storage.ListBackups(backupRoot)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	for _, s := range sets {
		if s.Kind == storage.BackupKindBeforeGoingBack {
			t.Fatalf("before_going_back snapshot must NOT be created when target backup is damaged: %+v", s)
		}
	}
}
