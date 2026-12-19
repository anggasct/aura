package principal_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestPrincipalAPIKeyScopesMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "principal-migration.db")

	baseOwner := sqlite.StaticSchema{
		Name: "principal",
		SQL:  principal.Schema().SchemaSQL(),
	}
	baseMigrations, err := sqlite.History(baseOwner)
	if err != nil {
		t.Fatalf("baseline history: %v", err)
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := sqlite.Migrate(ctx, db, baseMigrations); err != nil {
		t.Fatalf("migrate baseline: %v", err)
	}

	legacyIssued, err := principal.NewKey()
	if err != nil {
		t.Fatalf("issue legacy key: %v", err)
	}
	created := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO api_key (id, key_sha256, persona_id, class, label, created_at, revoked_at)
VALUES (?, ?, 'main', 'trusted', 'legacy-key', ?, NULL)`,
		legacyIssued.ID, legacyIssued.Digest, sqlite.FormatTime(created)); err != nil {
		t.Fatalf("insert legacy key: %v", err)
	}

	fullMigrations, err := sqlite.History(principal.Schema())
	if err != nil {
		t.Fatalf("full history: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, fullMigrations); err != nil {
		t.Fatalf("migrate with step 85: %v", err)
	}

	store := principal.NewAPIKeyStore(db)
	legacy, err := store.GetByID(ctx, legacyIssued.ID)
	if err != nil {
		t.Fatalf("read legacy key after upgrade: %v", err)
	}
	if len(legacy.Scopes) != 0 {
		t.Fatalf("expected legacy key scopes to default empty, got %v", legacy.Scopes)
	}
	if legacy.MaxRequestsPerMinute != 0 || legacy.DailyBudgetMicros != 0 {
		t.Fatalf("expected legacy key limits to default 0, got rpm=%d budget=%d", legacy.MaxRequestsPerMinute, legacy.DailyBudgetMicros)
	}
	if legacy.HasScope("mcp:read") || legacy.HasScope("a2a:invoke") {
		t.Fatalf("legacy key must not carry mcp or a2a scopes by default")
	}

	scopedIssued, err := principal.NewKey()
	if err != nil {
		t.Fatalf("issue scoped key: %v", err)
	}
	scoped := &principal.APIKey{
		ID:                   scopedIssued.ID,
		KeySHA256:            scopedIssued.Digest,
		PersonaID:            "main",
		Class:                string(principal.ClassTrusted),
		Label:                "ide-client",
		Scopes:               []string{"mcp:read", "mcp:op:memory.search"},
		MaxRequestsPerMinute: 30,
		DailyBudgetMicros:    2_500_000,
		CreatedAt:            created,
	}
	if err := store.Create(ctx, scoped); err != nil {
		t.Fatalf("create scoped key: %v", err)
	}
	got, err := store.GetByID(ctx, scopedIssued.ID)
	if err != nil {
		t.Fatalf("get scoped key: %v", err)
	}
	if !slices.Equal(got.Scopes, []string{"mcp:read", "mcp:op:memory.search"}) {
		t.Fatalf("scopes mismatch: got %v", got.Scopes)
	}
	if got.MaxRequestsPerMinute != 30 || got.DailyBudgetMicros != 2_500_000 {
		t.Fatalf("limits mismatch: rpm=%d budget=%d", got.MaxRequestsPerMinute, got.DailyBudgetMicros)
	}

	t.Run("rejects invalid scopes json and negative constraints", func(t *testing.T) {
		badIssued, err := principal.NewKey()
		if err != nil {
			t.Fatalf("issue bad key: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO api_key (id, key_sha256, persona_id, class, label, scopes_json, max_requests_per_minute, daily_budget_micros, created_at)
VALUES (?, ?, 'main', 'trusted', 'bad-json', 'not-json', 0, 0, ?)`,
			badIssued.ID, badIssued.Digest, sqlite.FormatTime(created)); err == nil {
			t.Fatal("expected CHECK constraint failure for invalid scopes_json")
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO api_key (id, key_sha256, persona_id, class, label, scopes_json, max_requests_per_minute, daily_budget_micros, created_at)
VALUES (?, ?, 'main', 'trusted', 'neg-rpm', '[]', -1, 0, ?)`,
			badIssued.ID, badIssued.Digest, sqlite.FormatTime(created)); err == nil {
			t.Fatal("expected CHECK constraint failure for negative max_requests_per_minute")
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO api_key (id, key_sha256, persona_id, class, label, scopes_json, max_requests_per_minute, daily_budget_micros, created_at)
VALUES (?, ?, 'main', 'trusted', 'neg-budget', '[]', 0, -5, ?)`,
			badIssued.ID, badIssued.Digest, sqlite.FormatTime(created)); err == nil {
			t.Fatal("expected CHECK constraint failure for negative daily_budget_micros")
		}
		negKey := &principal.APIKey{
			ID:                   badIssued.ID,
			KeySHA256:            badIssued.Digest,
			PersonaID:            "main",
			Class:                string(principal.ClassTrusted),
			Label:                "neg-store",
			MaxRequestsPerMinute: -1,
			CreatedAt:            created,
		}
		if err := store.Create(ctx, negKey); !fault.HasCode(err, principal.ErrorCodeAPIKeyInvalid) {
			t.Fatalf("expected ErrorCodeAPIKeyInvalid for negative rpm, got %v", err)
		}
	})
}
