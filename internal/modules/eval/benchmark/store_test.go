package benchmark

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func openTestDB(t *testing.T, extra ...sqlite.SchemaOwner) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "bench.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	owners := append([]sqlite.SchemaOwner{Schema()}, extra...)
	migrations, err := sqlite.History(owners...)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return db
}

func sampleCanonicalFixture(t *testing.T, trigger string) json.RawMessage {
	t.Helper()
	spec := FixtureSpec{
		SchemaVersion:    FixtureSchemaVersion,
		PrefixEvents:     []FixtureEvent{},
		TriggerTurn:      FixtureTurn{Text: trigger, Origin: "cli"},
		ToolReplayPolicy: ToolReplayPolicyStrictDeny,
		Expectation: BenchmarkExpectation{
			Outcome:       "completed",
			RequiredKinds: []string{"turn.message"},
			MinScore:      100,
		},
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal fixture spec: %v", err)
	}
	_, canon, err := ValidateAndCanonicalizeFixture(raw, nil)
	if err != nil {
		t.Fatalf("ValidateAndCanonicalizeFixture: %v", err)
	}
	return canon
}

func TestSQLiteStoreRoundTripAndRestrictDelete(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	store, err := NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	canon := sampleCanonicalFixture(t, "hello benchmark")
	created, err := store.Capture(t.Context(), &CapturedFixtureInput{
		Slug:              "tool-failure-case",
		Title:             "Tool failure replay",
		Category:          CategoryToolFailure,
		AgentID:           "main",
		SourceSessionHash: HashSessionID("sess-1"),
		SourceSequence:    3,
		SourceEventDigest: "sha256:abc",
		SourceTainted:     true,
		Origin:            OriginCapture,
		FixtureJSON:       canon,
		ContentDigest:     ContentDigest(CategoryToolFailure, "main", canon),
		Surface:           "cli",
		Reason:            "captured from session",
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if created.Status != StatusProposed || !created.SourceTainted {
		t.Fatalf("captured fixture status=%s tainted=%v, want proposed/true", created.Status, created.SourceTainted)
	}

	activated, err := store.Activate(t.Context(), &ActivateInput{
		ID:      created.Slug,
		Surface: "cli",
		Reason:  "verified",
	})
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	if activated.Status != StatusActive || activated.Version != 2 || activated.ActivatedAt == nil {
		t.Fatalf("activated fixture unexpected: %+v", activated)
	}

	audits, err := store.ListAudits(t.Context(), created.ID, 10)
	if err != nil {
		t.Fatalf("ListAudits: %v", err)
	}
	if len(audits) != 2 {
		t.Fatalf("len(audits) = %d, want 2", len(audits))
	}

	v, vJSON, vDigest, err := CanonicalizeVariant(&VariantConfig{Name: "baseline"})
	if err != nil {
		t.Fatalf("CanonicalizeVariant: %v", err)
	}
	run := BenchmarkRun{
		Label:             "smoke",
		AgentID:           "main",
		Mode:              ModeOfflineReplay,
		Status:            RunStatusPassed,
		SuiteDigest:       SuiteDigest([]Fixture{activated}),
		VariantName:       v.Name,
		VariantJSON:       vJSON,
		VariantDigest:     vDigest,
		FixturesTotal:     1,
		TrialsPerFixture:  2,
		KValue:            1,
		TrialsCompleted:   2,
		TrialsPassed:      2,
		PassAt1:           1.0,
		PassAtK:           1.0,
		PassPowK:          1.0,
		CacheHitRatio:     0.5,
		PromptTokensTotal: 200,
		CachedTokensTotal: 100,
	}
	trials := []BenchmarkTrial{
		{FixtureID: activated.ID, TrialIndex: 1, FixtureDigest: activated.ContentDigest, Passed: true, Score: 1.0, PromptTokens: 100, CachedTokens: 50},
		{FixtureID: activated.ID, TrialIndex: 2, FixtureDigest: activated.ContentDigest, Passed: true, Score: 1.0, PromptTokens: 100, CachedTokens: 50},
	}
	if err := store.SaveRun(t.Context(), &run, trials); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}

	gotRun, gotTrials, err := store.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if gotRun.ID != run.ID || len(gotTrials) != 2 {
		t.Fatalf("GetRun mismatch: id=%s trials=%d", gotRun.ID, len(gotTrials))
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM benchmark_fixture WHERE id = ?`, activated.ID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT to block hard deleting fixture referenced by benchmark_trial")
	}

	retired, err := store.Retire(t.Context(), &RetireInput{ID: activated.ID, Reason: "superseded", Surface: "cli"})
	if err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if retired.Status != StatusRetired || retired.RetiredReason != "superseded" {
		t.Fatalf("retired fixture unexpected: %+v", retired)
	}

	if _, err := store.Retire(t.Context(), &RetireInput{ID: activated.ID, Reason: "again"}); !fault.HasCode(err, ErrorCodeInvalidState) {
		t.Fatalf("double retire err = %v, want %s", err, ErrorCodeInvalidState)
	}
}
