package profile

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestVerifiedFactConfidenceInvariantAndRepair(t *testing.T) {
	t.Parallel()
	store, db := newTestSQLiteStore(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	t.Run("write paths normalize verified confidence to 1.0", func(t *testing.T) {
		inserted := Fact{
			ID:               "pf-verified-insert",
			OwnerID:          principal.OwnerID,
			Category:         "identity",
			Key:              "role",
			Value:            "engineer",
			ValueDigest:      ValueDigest("engineer"),
			Status:           StatusActive,
			Origin:           OriginAgent,
			OwnerVerified:    true,
			Confidence:       0.5,
			ConfidencePolicy: ConfidencePolicyV1,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := store.InsertFact(t.Context(), &inserted); err != nil {
			t.Fatalf("InsertFact: %v", err)
		}
		var rawConf float64
		if err := db.QueryRowContext(t.Context(), `SELECT confidence FROM profile_fact WHERE id = ?`, inserted.ID).Scan(&rawConf); err != nil {
			t.Fatalf("select inserted confidence: %v", err)
		}
		if rawConf != 1.0 {
			t.Fatalf("stored confidence after InsertFact = %v, want 1.0", rawConf)
		}

		cand, err := store.InsertCandidate(t.Context(), &Fact{
			ID:               "pf-verified-cand",
			OwnerID:          principal.OwnerID,
			Category:         "identity",
			Key:              "timezone",
			Value:            "UTC+7",
			ValueDigest:      ValueDigest("UTC+7"),
			Status:           StatusCandidate,
			Origin:           OriginAgent,
			OwnerVerified:    true,
			Confidence:       0.6,
			ConfidencePolicy: ConfidencePolicyV1,
			CreatedAt:        now,
			UpdatedAt:        now,
		}, nil, 0.7)
		if err != nil {
			t.Fatalf("InsertCandidate: %v", err)
		}
		if cand.Confidence != 1.0 {
			t.Fatalf("InsertCandidate returned confidence = %v, want 1.0", cand.Confidence)
		}

		inserted.Confidence = 0.4
		inserted.UpdatedAt = now.Add(time.Minute)
		if err := store.UpdateFact(t.Context(), &inserted); err != nil {
			t.Fatalf("UpdateFact: %v", err)
		}
		if err := db.QueryRowContext(t.Context(), `SELECT confidence FROM profile_fact WHERE id = ?`, inserted.ID).Scan(&rawConf); err != nil {
			t.Fatalf("select updated confidence: %v", err)
		}
		if rawConf != 1.0 {
			t.Fatalf("stored confidence after UpdateFact = %v, want 1.0", rawConf)
		}

		if err := store.SetState(t.Context(), inserted.ID, StatusActive, "", 0.5, true, now.Add(2*time.Minute)); err != nil {
			t.Fatalf("SetState: %v", err)
		}
		if err := db.QueryRowContext(t.Context(), `SELECT confidence FROM profile_fact WHERE id = ?`, inserted.ID).Scan(&rawConf); err != nil {
			t.Fatalf("select setstate confidence: %v", err)
		}
		if rawConf != 1.0 {
			t.Fatalf("stored confidence after SetState = %v, want 1.0", rawConf)
		}
	})

	t.Run("legacy verified row normalized on scan reinforce render and repaired idempotently", func(t *testing.T) {
		legacyID := "pf-legacy-verified"
		legacyUpdated := sqlite.FormatTime(now)
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO profile_fact (
				id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
				owner_verified, confidence, confidence_policy_version, created_at, updated_at
			) VALUES (?, ?, 'identity', 'occupation', 'software engineer', ?, 'active', 'agent', 1, 0.5, 'v1', ?, ?)`,
			legacyID, principal.OwnerID, ValueDigest("software engineer"), legacyUpdated, legacyUpdated,
		); err != nil {
			t.Fatalf("insert legacy row: %v", err)
		}
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO profile_embedding (fact_id, fingerprint, content_sha256, vector, created_at)
			VALUES (?, 'local:embed-v1:2', 'sha-1', X'0000803f00000000', ?)`,
			legacyID, legacyUpdated,
		); err != nil {
			t.Fatalf("insert legacy embedding: %v", err)
		}

		got, found, err := store.GetFact(t.Context(), legacyID)
		if err != nil || !found {
			t.Fatalf("GetFact = (%+v, %v, %v), want found", got, found, err)
		}
		if got.Confidence != 1.0 {
			t.Fatalf("scanned confidence = %v, want 1.0", got.Confidence)
		}

		rendered := (&ContextPart{
			Facts: []ContextFact{{
				ID:         legacyID,
				Category:   "identity",
				Key:        "occupation",
				Value:      "software engineer",
				Confidence: 0.5,
				Origin:     OriginAgent,
				Verified:   true,
			}},
		}).Render()
		if !strings.Contains(rendered, "verified=owner conf=1]") {
			t.Fatalf("Render() = %q, want verified=owner conf=1]", rendered)
		}

		row := rowOf(&Fact{ID: legacyID, OwnerVerified: true, Confidence: 0.5})
		if row.Confidence != 1.0 {
			t.Fatalf("rowOf confidence = %v, want 1.0", row.Confidence)
		}
		rev := reviewRowOf("active", &Fact{ID: legacyID, OwnerVerified: true, Confidence: 0.5})
		if rev.Confidence != 1.0 {
			t.Fatalf("reviewRowOf confidence = %v, want 1.0", rev.Confidence)
		}

		repaired, err := store.RepairVerifiedConfidence(t.Context())
		if err != nil {
			t.Fatalf("RepairVerifiedConfidence: %v", err)
		}
		if repaired != 1 {
			t.Fatalf("repaired = %d, want 1", repaired)
		}
		var rawConf float64
		var rawUpdated string
		if err := db.QueryRowContext(t.Context(), `SELECT confidence, updated_at FROM profile_fact WHERE id = ?`, legacyID).Scan(&rawConf, &rawUpdated); err != nil {
			t.Fatalf("select repaired row: %v", err)
		}
		if rawConf != 1.0 {
			t.Fatalf("repaired db confidence = %v, want 1.0", rawConf)
		}
		if rawUpdated != legacyUpdated {
			t.Fatalf("updated_at changed from %q to %q", legacyUpdated, rawUpdated)
		}
		var embCount int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = ?`, legacyID).Scan(&embCount); err != nil {
			t.Fatalf("count embedding: %v", err)
		}
		if embCount != 1 {
			t.Fatalf("embedding count = %d, want 1 (preserved)", embCount)
		}

		again, err := store.RepairVerifiedConfidence(t.Context())
		if err != nil {
			t.Fatalf("second RepairVerifiedConfidence: %v", err)
		}
		if again != 0 {
			t.Fatalf("second repaired = %d, want 0", again)
		}

		if _, err := db.ExecContext(t.Context(), `UPDATE profile_fact SET confidence = 0.5 WHERE id = ?`, legacyID); err != nil {
			t.Fatalf("corrupt confidence for reinforce test: %v", err)
		}
		seedProfileEvent(t, db, "sess-reinforce", "ev-reinforce-1")
		reinforced, err := store.Reinforce(t.Context(), legacyID, &Evidence{
			SourceEventID: "ev-reinforce-1",
			SourceDigest:  ValueDigest("ev-reinforce-1"),
			ObservedAt:    now.Add(5 * time.Minute),
		}, 0.7)
		if err != nil {
			t.Fatalf("Reinforce: %v", err)
		}
		if reinforced.Confidence != 1.0 {
			t.Fatalf("Reinforce confidence = %v, want 1.0", reinforced.Confidence)
		}
		if err := db.QueryRowContext(t.Context(), `SELECT confidence FROM profile_fact WHERE id = ?`, legacyID).Scan(&rawConf); err != nil {
			t.Fatalf("select reinforced confidence: %v", err)
		}
		if rawConf != 1.0 {
			t.Fatalf("db confidence after Reinforce = %v, want 1.0", rawConf)
		}
	})
}

func TestNormalizeDerivedCategoryAndMetaArtifactGuard(t *testing.T) {
	t.Parallel()
	prompt, err := ExtractPrompt(CurrentPromptVersion, 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt: %v", err)
	}
	for _, want := range []string{
		"always classify occupation, role, profession, and job title under identity, never project",
		"Code Mode Run",
		"exec job",
		"self-audit",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("ExtractPrompt missing %q", want)
		}
	}

	remapCases := []struct {
		category string
		key      string
		value    string
		want     string
	}{
		{"project", "occupation", "Software Engineer", "identity"},
		{"project", "Profession", "Backend Developer", "identity"},
		{"project", "job title", "Staff Engineer", "identity"},
		{"project", "Primary Role", "Tech Lead", "identity"},
		{"project", "current occupation", "Architect", "identity"},
		{"project", "main job title", "Principal Engineer", "identity"},
		{"project", "employer", "Acme Corp", "identity"},
		{"project", "Aura", "personal AI companion", "project"},
		{"project", "side business", "coffee roastery", "project"},
		{"skill", "occupation", "Go", "skill"},
	}
	for _, tc := range remapCases {
		if got := NormalizeDerivedCategory(tc.category, tc.key, tc.value); got != tc.want {
			t.Errorf("NormalizeDerivedCategory(%q, %q, %q) = %q, want %q", tc.category, tc.key, tc.value, got, tc.want)
		}
	}

	blocked := []struct {
		category string
		key      string
		value    string
	}{
		{"project", "Code Mode Run", "batch read-only tool runner"},
		{"workflow", "tool", "uses code_mode_run for batching"},
		{"workflow", "code mode", "python sandbox"},
		{"workflow", "exec job", "background shell runner"},
		{"workflow", "exec jobs", "async execution"},
		{"workflow", "background exec", "runs commands"},
		{"workflow", "shell exec", "linux sandbox"},
		{"project", "self-audit", "2026-12-01 review"},
		{"project", "audit report", "findings summary"},
		{"project", "audit run", "daily check"},
		{"workflow", "approval card", "discord interactive"},
		{"workflow", "tool broker", "policy gate"},
		{"workflow", "operation search", "dynamic discovery"},
		{"workflow", "runtime budget", "token cap"},
		{"workflow", "search", "kb_search"},
		{"workflow", "profile tool", "aura_profile_list"},
		{"workflow", "routing", "aura_bindings_explain"},
		{"workflow", "command center", "cc_start_run"},
	}
	for _, tc := range blocked {
		if reason := DerivedMetaArtifactReason(tc.category, tc.key, tc.value); reason == "" {
			t.Errorf("DerivedMetaArtifactReason(%q, %q, %q) = empty, want blocked", tc.category, tc.key, tc.value)
		}
	}

	allowed := []struct {
		category string
		key      string
		value    string
	}{
		{"project", "Aura", "personal AI companion"},
		{"preference", "theme", "dark mode"},
		{"skill", "Go backend", "production services"},
		{"workflow", "CI", "runs unit tests"},
	}
	for _, tc := range allowed {
		if reason := DerivedMetaArtifactReason(tc.category, tc.key, tc.value); reason != "" {
			t.Errorf("DerivedMetaArtifactReason(%q, %q, %q) = %q, want allowed", tc.category, tc.key, tc.value, reason)
		}
	}
}

func TestProposeFactAppliesCategoryRemapAndMetaArtifactGuard(t *testing.T) {
	t.Parallel()
	store, db := newTestSQLiteStore(t)
	svc, err := NewService(store, ServiceOptions{MinConfidence: 0.7, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	seedProfileEvent(t, db, "sess-propose", "ev-1")
	ev := &Evidence{
		SourceEventID: "ev-1",
		SourceDigest:  ValueDigest("ev-1"),
		ObservedAt:    now,
	}

	fact, err := svc.ProposeFact(t.Context(), principal.OwnerID, "project", "occupation", "Software Engineer", ev, now)
	if err != nil {
		t.Fatalf("ProposeFact occupation: %v", err)
	}
	if fact.Category != "identity" {
		t.Fatalf("proposed category = %q, want identity", fact.Category)
	}

	if _, err := svc.ProposeFact(t.Context(), principal.OwnerID, "project", "Code Mode Run", "sandbox batcher", ev, now); !fault.HasCode(err, ErrorCodeProfileInvalid) {
		t.Fatalf("ProposeFact meta-artifact = %v, want ErrorCodeProfileInvalid", err)
	}

	explicit, err := svc.SetFact(t.Context(), principal.OwnerID, "project", "self-audit", "explicit owner note", nil, now)
	if err != nil {
		t.Fatalf("SetFact owner-explicit: %v", err)
	}
	if explicit.Category != "project" {
		t.Fatalf("explicit SetFact category = %q, want project", explicit.Category)
	}
}

func TestDeduplicateActiveFactsAndModuleStartupHygiene(t *testing.T) {
	t.Parallel()
	store, _ := newTestSQLiteStore(t)
	svc, err := NewService(store, ServiceOptions{MinConfidence: 0.7, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	now := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)

	mustInsert := func(f Fact) {
		t.Helper()
		f.OwnerID = principal.OwnerID
		f.ValueDigest = ValueDigest(f.Value)
		f.ConfidencePolicy = ConfidencePolicyV1
		if f.CreatedAt.IsZero() {
			f.CreatedAt = now
		}
		if f.UpdatedAt.IsZero() {
			f.UpdatedAt = now
		}
		if err := store.InsertFact(t.Context(), &f); err != nil {
			t.Fatalf("InsertFact(%s): %v", f.ID, err)
		}
	}

	mustInsert(Fact{
		ID: "pf-win-verified", Category: "identity", Key: "occupation", Value: "Staff Software Engineer",
		Status: StatusActive, Origin: OriginOwner, OwnerVerified: true, Confidence: 1.0,
	})
	mustInsert(Fact{
		ID: "pf-lose-dup-key-active", Category: "identity", Key: "Occupation!", Value: "Software Engineer",
		Status: StatusActive, Origin: OriginDerived, OwnerVerified: false, Confidence: 0.8,
	})
	mustInsert(Fact{
		ID: "pf-lose-dup-val-cand", Category: "identity", Key: "occupation", Value: "staff software engineer",
		Status: StatusCandidate, Origin: OriginDerived, OwnerVerified: false, Confidence: 0.6,
	})
	mustInsert(Fact{
		ID: "pf-keep-conflict-cand", Category: "identity", Key: "occupation", Value: "Product Manager",
		Status: StatusCandidate, Origin: OriginDerived, OwnerVerified: false, Confidence: 0.6,
	})
	mustInsert(Fact{
		ID: "pf-lose-cross-cat", Category: "project", Key: "occupation", Value: "Staff Software Engineer",
		Status: StatusActive, Origin: OriginDerived, OwnerVerified: false, Confidence: 0.7,
	})
	mustInsert(Fact{
		ID: "pf-keep-project", Category: "project", Key: "Aura", Value: "personal AI companion",
		Status: StatusActive, Origin: OriginDerived, OwnerVerified: false, Confidence: 0.8,
	})

	if _, err := svc.DeduplicateActiveFacts(t.Context(), "", now); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("empty owner = %v, want invalid_argument", err)
	}
	if _, err := svc.DeduplicateActiveFacts(t.Context(), principal.OwnerID, time.Time{}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("zero time = %v, want invalid_argument", err)
	}

	res, err := svc.DeduplicateActiveFacts(t.Context(), principal.OwnerID, now)
	if err != nil {
		t.Fatalf("DeduplicateActiveFacts: %v", err)
	}
	if res.Scanned != 6 || res.Rejected != 3 {
		t.Fatalf("DeduplicateActiveFacts = %+v, want Scanned=6 Rejected=3", res)
	}

	for _, id := range []string{"pf-lose-dup-key-active", "pf-lose-dup-val-cand", "pf-lose-cross-cat"} {
		f, found, err := store.GetFact(t.Context(), id)
		if err != nil || !found {
			t.Fatalf("GetFact(%s) = (%v, %v)", id, found, err)
		}
		if f.Status != StatusRejected || f.ConflictsWithID != "pf-win-verified" {
			t.Fatalf("loser %s = (status=%q conflicts=%q), want rejected -> pf-win-verified", id, f.Status, f.ConflictsWithID)
		}
	}

	conflict, found, err := store.GetFact(t.Context(), "pf-keep-conflict-cand")
	if err != nil || !found || conflict.Status != StatusCandidate {
		t.Fatalf("genuine conflict candidate = (%+v, %v, %v), want preserved candidate", conflict, found, err)
	}

	again, err := svc.DeduplicateActiveFacts(t.Context(), principal.OwnerID, now)
	if err != nil {
		t.Fatalf("second DeduplicateActiveFacts: %v", err)
	}
	if again.Rejected != 0 {
		t.Fatalf("second DeduplicateActiveFacts Rejected = %d, want 0", again.Rejected)
	}
}

func TestModuleRunExecutesStartupHygieneWithoutExtractorOrEmbeddings(t *testing.T) {
	t.Parallel()
	_, db := newTestSQLiteStore(t)
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	ts := sqlite.FormatTime(now)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO profile_fact (
			id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
			owner_verified, confidence, confidence_policy_version, created_at, updated_at
		) VALUES
		('pf-boot-win', ?, 'identity', 'role', 'Architect', ?, 'active', 'owner', 1, 0.5, 'v1', ?, ?),
		('pf-boot-dup', ?, 'identity', 'Role', 'Architect', ?, 'candidate', 'derived', 0, 0.6, 'v1', ?, ?)`,
		principal.OwnerID, ValueDigest("Architect"), ts, ts,
		principal.OwnerID, ValueDigest("Architect"), ts, ts,
	); err != nil {
		t.Fatalf("seed rows: %v", err)
	}

	cfg := Default()
	cfg.EmbeddingEnabled = false
	mod, err := New(t.Context(), &Deps{
		Config:  cfg,
		DB:      db,
		Scanner: &stubScanner{},
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("profile.New: %v", err)
	}

	var rawConf float64
	if err := db.QueryRowContext(t.Context(), `SELECT confidence FROM profile_fact WHERE id = 'pf-boot-win'`).Scan(&rawConf); err != nil {
		t.Fatalf("select confidence after New: %v", err)
	}
	if rawConf != 1.0 {
		t.Fatalf("confidence after New = %v, want 1.0", rawConf)
	}

	mod.Run(t.Context())

	dup, found, err := mod.store.GetFact(t.Context(), "pf-boot-dup")
	if err != nil || !found {
		t.Fatalf("GetFact(pf-boot-dup) = (%v, %v)", found, err)
	}
	if dup.Status != StatusRejected || dup.ConflictsWithID != "pf-boot-win" {
		t.Fatalf("after Module.Run dup = (status=%q conflicts=%q), want rejected -> pf-boot-win", dup.Status, dup.ConflictsWithID)
	}
}
