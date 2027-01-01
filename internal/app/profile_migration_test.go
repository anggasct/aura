package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const profileAgentOriginStep = 28

func TestProfileAgentOriginStepKeepsEveryFactItsEvidenceAndItsIndex(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var before []sqlite.Migration
	history := Migrations()
	for _, step := range history {
		if step.Version < profileAgentOriginStep {
			before = append(before, step)
		}
	}
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "profile-origin.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, before); err != nil {
		t.Fatalf("Migrate the earlier steps: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES ('sess-1', 'owner-1', '', '{}', ?, ?)`,
		stamp, stamp); err != nil {
		t.Fatalf("create the session: %v", err)
	}
	if _, err := turnstore.NewEventStore(db).AppendSequenced(ctx, "sess-1", &turn.Event{
		ID: "evt-1", SessionID: "sess-1", TurnID: "t1", InvocationID: "inv-1", Author: "owner-1",
		Kind: "message.completed", SchemaVersion: 1, Payload: []byte(`{"text":"i prefer go"}`), CreatedAt: now,
	}); err != nil {
		t.Fatalf("append the event: %v", err)
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	verified := profile.Fact{
		ID: "pf-owner", OwnerID: "owner-1", Category: "tool", Key: "editor", Value: "neovim", ValueDigest: "d-owner",
		Status: profile.StatusActive, Origin: profile.OriginOwner, OwnerVerified: true, Confidence: 1,
		ConfidencePolicy: profile.ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
	}
	learned := profile.Fact{
		ID: "pf-learned", OwnerID: "owner-1", Category: "tool", Key: "editor", Value: "vim", ValueDigest: "d-learned",
		Status: profile.StatusCandidate, Origin: profile.OriginDerived, Confidence: 0.6, ConflictsWithID: "pf-owner",
		ConfidencePolicy: profile.ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
	}
	for _, fact := range []*profile.Fact{&verified, &learned} {
		verifiedInt := 0
		if fact.OwnerVerified {
			verifiedInt = 1
		}
		var conflicts any
		if fact.ConflictsWithID != "" {
			conflicts = fact.ConflictsWithID
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO profile_fact (
	id, owner_id, category, fact_key, fact_value, value_digest,
	status, origin, owner_verified, confidence, confidence_policy_version,
	conflicts_with_id, expires_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`,
			fact.ID, fact.OwnerID, fact.Category, fact.Key, fact.Value, fact.ValueDigest,
			fact.Status, fact.Origin, verifiedInt, fact.Confidence, fact.ConfidencePolicy,
			conflicts, fact.CreatedAt.UTC().Format(time.RFC3339Nano), fact.UpdatedAt.UTC().Format(time.RFC3339Nano),
		); err != nil {
			t.Fatalf("seed %s: %v", fact.ID, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_evidence (
	fact_id, source_event_id, source_digest, extractor_provider, extractor_model, prompt_version, observed_at
) VALUES ('pf-learned', 'evt-1', 'digest-1', 'p', 'm', 'v1', ?)`, now.UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed the evidence: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate the step: %v", err)
	}

	for _, want := range []*profile.Fact{&verified, &learned} {
		got, found, err := store.GetFact(ctx, want.ID)
		if err != nil || !found || got.Value != want.Value || got.Status != want.Status || got.Origin != want.Origin ||
			got.OwnerVerified != want.OwnerVerified || got.ConflictsWithID != want.ConflictsWithID || !got.CreatedAt.Equal(want.CreatedAt) {
			t.Fatalf("fact %s = %+v, %v, %v, want %+v", want.ID, got, found, err, want)
		}
	}
	evidence, err := store.ListEvidence(ctx, "pf-learned")
	if err != nil || len(evidence) != 1 || evidence[0].SourceEventID != "evt-1" || evidence[0].SourceDigest != "digest-1" {
		t.Fatalf("evidence = %+v, %v, want the row kept", evidence, err)
	}
	hits, err := store.SearchFacts(ctx, "owner-1", "", "neovim", false, 10, now)
	if err != nil || len(hits) != 1 || hits[0].ID != "pf-owner" {
		t.Fatalf("search = %+v, %v, want the index rebuilt", hits, err)
	}

	agent := profile.Fact{
		ID: "pf-agent", OwnerID: "owner-1", Category: "routine", Key: "standup", Value: "09:30", ValueDigest: "d-agent",
		Status: profile.StatusCandidate, Origin: profile.OriginAgent, Confidence: 0.5,
		ConfidencePolicy: profile.ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.InsertFact(ctx, &agent); err != nil {
		t.Fatalf("insert an agent fact: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET origin = 'model' WHERE id = 'pf-agent'`); !fault.HasCode(sqlite.Classify(err), sqlite.ErrorCodeConstraintCheck) {
		t.Fatalf("an unknown origin = %v, want %s", err, sqlite.ErrorCodeConstraintCheck)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM profile_fact WHERE id = 'pf-learned'`); err != nil {
		t.Fatalf("delete a fact: %v", err)
	}
	if remaining, err := store.ListEvidence(ctx, "pf-learned"); err != nil || len(remaining) != 0 {
		t.Fatalf("evidence after the delete = %+v, %v, want it cascaded", remaining, err)
	}
}

const profilePersonCategoryStep = 48

func TestProfilePersonCategoryStepPreservesReverseConflictTaintEvidenceAndEmbeddings(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var before []sqlite.Migration
	history := Migrations()
	for _, step := range history {
		if step.Version < profilePersonCategoryStep {
			before = append(before, step)
		}
	}
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "profile-person.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, before); err != nil {
		t.Fatalf("Migrate before step 48: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES ('sess-p1', 'owner-1', '', '{}', ?, ?)`,
		stamp, stamp); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := turnstore.NewEventStore(db).AppendSequenced(ctx, "sess-p1", &turn.Event{
		ID: "evt-p1", SessionID: "sess-p1", TurnID: "t1", InvocationID: "inv-1", Author: "owner-1",
		Kind: "message.completed", SchemaVersion: 1, Payload: []byte(`{"text":"rivia is our product owner"}`), CreatedAt: now,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_fact (
	id, owner_id, category, fact_key, fact_value, value_digest,
	status, origin, owner_verified, confidence, confidence_policy_version,
	conflicts_with_id, expires_at, created_at, updated_at, taint_source
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, ?)`,
		"pf-lower", "owner-1", "tool", "editor", "vim", "d-lower",
		profile.StatusCandidate, profile.OriginDerived, 0, 0.7, profile.ConfidencePolicyV1,
		stamp, stamp, "web",
	); err != nil {
		t.Fatalf("seed pf-lower: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_fact (
	id, owner_id, category, fact_key, fact_value, value_digest,
	status, origin, owner_verified, confidence, confidence_policy_version,
	conflicts_with_id, expires_at, created_at, updated_at, taint_source
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, ?)`,
		"pf-higher", "owner-1", "tool", "editor", "neovim", "d-higher",
		profile.StatusActive, profile.OriginOwner, 1, 1.0, profile.ConfidencePolicyV1,
		stamp, stamp, nil,
	); err != nil {
		t.Fatalf("seed pf-higher: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET conflicts_with_id = 'pf-higher' WHERE id = 'pf-lower'`); err != nil {
		t.Fatalf("link reverse-rowid conflict: %v", err)
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_evidence (
	fact_id, source_event_id, source_digest, extractor_provider, extractor_model, prompt_version, observed_at
) VALUES ('pf-lower', 'evt-p1', 'digest-p1', 'p', 'm', 'v1', ?)`, stamp); err != nil {
		t.Fatalf("seed evidence: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_embedding (fact_id, fingerprint, content_sha256, vector, created_at)
VALUES ('pf-higher', 'fp-1', 'sha-1', X'0000803F', ?)`, stamp); err != nil {
		t.Fatalf("seed profile_embedding: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate step 48: %v", err)
	}

	fkRows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_check: %v", err)
	}
	defer func() { _ = fkRows.Close() }()
	if fkRows.Next() {
		t.Fatalf("PRAGMA foreign_key_check reported foreign key violations")
	}
	if err := fkRows.Err(); err != nil {
		t.Fatalf("PRAGMA foreign_key_check err: %v", err)
	}

	colRows, err := db.QueryContext(ctx, `PRAGMA table_info(profile_fact)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	defer func() { _ = colRows.Close() }()
	var cols []string
	for colRows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := colRows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		cols = append(cols, name)
	}
	if err := colRows.Err(); err != nil {
		t.Fatalf("table_info err: %v", err)
	}
	if len(cols) != 26 || cols[25] != "forgotten_status" || cols[23] != "resumes_id" || cols[24] != "resumes_until" || cols[19] != "taint_source" || cols[20] != "sentence" || cols[21] != "sentence_lang" || cols[22] != "last_used_at" {
		t.Fatalf("profile_fact columns = %v, want 26 columns ending in taint_source, sentence, sentence_lang, last_used_at, resumes_id, resumes_until, forgotten_status", cols)
	}

	lower, found, err := store.GetFact(ctx, "pf-lower")
	if err != nil || !found || lower.ConflictsWithID != "pf-higher" || lower.TaintSource != "web" {
		t.Fatalf("pf-lower = %+v, %v, %v; want reverse conflict and taint_source=web", lower, found, err)
	}
	evidence, err := store.ListEvidence(ctx, "pf-lower")
	if err != nil || len(evidence) != 1 {
		t.Fatalf("evidence = %+v, %v, want 1 row preserved", evidence, err)
	}
	var embedCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = 'pf-higher'`).Scan(&embedCount); err != nil || embedCount != 1 {
		t.Fatalf("profile_embedding count = %d, %v, want 1 preserved", embedCount, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET fact_value = 'helix' WHERE id = 'pf-higher'`); err != nil {
		t.Fatalf("update pf-higher: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = 'pf-higher'`).Scan(&embedCount); err != nil || embedCount != 0 {
		t.Fatalf("profile_embedding after update = %d, %v, want 0 via cleanup trigger", embedCount, err)
	}

	personFact := profile.Fact{
		ID: "pf-person", OwnerID: "owner-1", Category: "person", Key: "Rivia", Value: "teammate, Product Owner",
		ValueDigest: "d-person", Status: profile.StatusActive, Origin: profile.OriginOwner, OwnerVerified: true,
		Confidence: 1.0, ConfidencePolicy: profile.ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.InsertFact(ctx, &personFact); err != nil {
		t.Fatalf("InsertFact person: %v", err)
	}
	hits, err := store.SearchFacts(ctx, "owner-1", "person", "Rivia", false, 10, now)
	if err != nil || len(hits) != 1 || hits[0].ID != "pf-person" {
		t.Fatalf("SearchFacts person = %+v, %v, want pf-person via FTS", hits, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET category = '   ' WHERE id = 'pf-person'`); !fault.HasCode(sqlite.Classify(err), sqlite.ErrorCodeConstraintCheck) {
		t.Fatalf("blank category update = %v, want %s", err, sqlite.ErrorCodeConstraintCheck)
	}
}

const profileTaxonomyStep = 53

func TestProfileTaxonomyStep53RemapsCategoriesAndDropsHardcodedCheck(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var before []sqlite.Migration
	history := Migrations()
	for _, step := range history {
		if step.Version < profileTaxonomyStep {
			before = append(before, step)
		}
	}
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "profile-taxonomy.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, before); err != nil {
		t.Fatalf("Migrate before step 53: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES ('sess-t1', 'owner-1', '', '{}', ?, ?)`,
		stamp, stamp); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := turnstore.NewEventStore(db).AppendSequenced(ctx, "sess-t1", &turn.Event{
		ID: "evt-t1", SessionID: "sess-t1", TurnID: "t1", InvocationID: "inv-1", Author: "owner-1",
		Kind: "message.completed", SchemaVersion: 1, Payload: []byte(`{"text":"profile taxonomy seed"}`), CreatedAt: now,
	}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	seeded := []struct {
		id      string
		oldCat  string
		wantCat string
		key     string
		val     string
	}{
		{"pf-tz", "timezone", "identity", "timezone", "Asia/Jakarta"},
		{"pf-lang", "language", "communication", "chat_language", "Indonesian"},
		{"pf-tool", "tool", "workflow", "editor", "neovim"},
		{"pf-habit", "habit", "routine", "standup", "09:30"},
		{"pf-pref", "preference", "preference", "theme", "dark"},
		{"pf-proj", "project", "project", "main", "Aura"},
		{"pf-pers", "person", "person", "Rivia", "teammate, Product Owner"},
	}
	for _, row := range seeded {
		if _, err := db.ExecContext(ctx, `
INSERT INTO profile_fact (
	id, owner_id, category, fact_key, fact_value, value_digest,
	status, origin, owner_verified, confidence, confidence_policy_version,
	conflicts_with_id, expires_at, created_at, updated_at, taint_source
) VALUES (?, 'owner-1', ?, ?, ?, ?, 'active', 'owner', 1, 1.0, 'conf-v1', NULL, NULL, ?, ?, NULL)`,
			row.id, row.oldCat, row.key, row.val, "dig-"+row.id, stamp, stamp,
		); err != nil {
			t.Fatalf("seed %s: %v", row.id, err)
		}
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_evidence (
	fact_id, source_event_id, source_digest, extractor_provider, extractor_model, prompt_version, observed_at
) VALUES ('pf-tool', 'evt-t1', 'digest-t1', 'p', 'm', 'v2', ?)`, stamp); err != nil {
		t.Fatalf("seed evidence: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO profile_embedding (fact_id, fingerprint, content_sha256, vector, created_at)
VALUES ('pf-tool', 'fp-1', 'sha-1', X'0000803F', ?)`, stamp); err != nil {
		t.Fatalf("seed embedding: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through step 53: %v", err)
	}

	for _, row := range seeded {
		got, found, err := store.GetFact(ctx, row.id)
		if err != nil || !found {
			t.Fatalf("GetFact(%s) = %+v, %v, %v", row.id, got, found, err)
		}
		if got.Category != row.wantCat {
			t.Errorf("fact %s category = %q, want %q", row.id, got.Category, row.wantCat)
		}
	}
	ev, err := store.ListEvidence(ctx, "pf-tool")
	if err != nil || len(ev) != 1 {
		t.Fatalf("evidence = %+v, %v, want 1 row preserved", ev, err)
	}
	var embedCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = 'pf-tool'`).Scan(&embedCount); err != nil || embedCount != 1 {
		t.Fatalf("embedding count = %d, %v, want 1 preserved", embedCount, err)
	}

	for _, cat := range profile.Categories {
		f := profile.Fact{
			ID: "pf-new-" + cat, OwnerID: "owner-1", Category: cat, Key: "k-" + cat, Value: "v-" + cat,
			ValueDigest: "d-new-" + cat, Status: profile.StatusActive, Origin: profile.OriginOwner, OwnerVerified: true,
			Confidence: 1.0, ConfidencePolicy: profile.ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.InsertFact(ctx, &f); err != nil {
			t.Fatalf("InsertFact(%s): %v", cat, err)
		}
	}
	for _, retired := range []string{"timezone", "language", "tool", "habit", "unknown"} {
		f := profile.Fact{
			ID: "pf-bad-" + retired, OwnerID: "owner-1", Category: retired, Key: "k", Value: "v",
			ValueDigest: "d-bad-" + retired, Status: profile.StatusActive, Origin: profile.OriginOwner, OwnerVerified: true,
			Confidence: 1.0, ConfidencePolicy: profile.ConfidencePolicyV1, CreatedAt: now, UpdatedAt: now,
		}
		if err := store.InsertFact(ctx, &f); !fault.HasCode(err, profile.ErrorCodeProfileInvalid) {
			t.Errorf("InsertFact(%s) = %v, want %s", retired, err, profile.ErrorCodeProfileInvalid)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE profile_fact SET category = '' WHERE id = 'pf-tz'`); !fault.HasCode(sqlite.Classify(err), sqlite.ErrorCodeConstraintCheck) {
		t.Fatalf("empty category update = %v, want %s", err, sqlite.ErrorCodeConstraintCheck)
	}
}
