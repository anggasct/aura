package proactive

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestStep67MigrationAppendsPersonalSource(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "v63.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	v63 := []sqlite.Migration{
		{Version: schemaStepVersion, Owner: "proactive", SQL: schemaStep59SQL},
		{Version: goalsHandoffStepVersion, Owner: "proactive", SQL: schemaStep63SQL},
	}
	if err := sqlite.Migrate(ctx, db, v63); err != nil {
		t.Fatalf("migrate to step 63: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO proactive_state (id, enabled_sources_json, updated_at)
		VALUES (1, '["approvals","email","goals"]', ?)`, now,
	); err != nil {
		t.Fatalf("seed v63 proactive_state: %v", err)
	}

	v67 := append(slices.Clone(v63), sqlite.Migration{
		Version: personalSourceStepVersion,
		Owner:   "proactive",
		SQL:     schemaStep67SQL,
	})
	if err := sqlite.Migrate(ctx, db, v67); err != nil {
		t.Fatalf("migrate to step 67: %v", err)
	}

	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.LoadState(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.EnabledSources, SourcePersonal) {
		t.Fatalf("enabled sources = %v, want %q included", st.EnabledSources, SourcePersonal)
	}
	count := 0
	for _, s := range st.EnabledSources {
		if s == SourcePersonal {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("personal source count = %d, want 1 (%v)", count, st.EnabledSources)
	}
}

func TestPersonalSourceConfigAndTriggerLifecycle(t *testing.T) {
	cfg := Default()
	if !slices.Contains(cfg.EnabledSources, SourcePersonal) {
		t.Fatalf("Default().EnabledSources = %v, want %q included", cfg.EnabledSources, SourcePersonal)
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("Default().Validate() with empty timezone must fail when un-decoded")
	}
	cfg.Timezone = "UTC"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() with resolved timezone = %v", err)
	}

	badCfg := cfg
	badCfg.EnabledSources = []string{"nonexistent"}
	if err := badCfg.Validate(); err == nil || !strings.Contains(err.Error(), SourcePersonal) {
		t.Fatalf("invalid source error = %v, want mention of %q", err, SourcePersonal)
	}

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	notifier := &handoffTestNotifier{}
	personalSrc := &handoffTestSource{
		name: SourcePersonal,
		obs: []Observation{{
			Source:     SourcePersonal,
			ExternalID: "gcal:invite:ev-1",
			Category:   "calendar_invitation",
			StateKey:   "etag-1|2026-12-08T08:00:00Z",
			Priority:   PriorityInfo,
			Title:      "Calendar invitation: Quarterly Review",
			Summary:    "Starts 2026-12-08T10:00:00Z",
			OccurredAt: now.Add(time.Hour),
			Untrusted:  true,
		}},
	}
	svcCfg := Default()
	svcCfg.Enabled = true
	svcCfg.DestinationAlias = "owner"
	svcCfg.EnabledSources = []string{SourcePersonal}
	svc, err := NewService(&ServiceDeps{
		Config:   svcCfg,
		Store:    store,
		Notifier: notifier,
		Sources:  []Source{personalSrc},
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Configure(ctx, &ConfigureInput{
		EnabledSources: &[]string{SourcePersonal},
	}); err != nil {
		t.Fatalf("Configure(sources=[personal]): %v", err)
	}
	if _, err := svc.AddTrigger(ctx, &AddTriggerInput{
		Name:     "watch calendar invites",
		Kind:     TriggerKindConditional,
		Source:   SourcePersonal,
		Priority: PriorityWarning,
		Condition: Condition{
			Match: "all",
			Predicates: []Predicate{
				{Field: "category", Op: "eq", Value: "calendar_invitation"},
			},
		},
	}); err != nil {
		t.Fatalf("AddTrigger(source=personal): %v", err)
	}
	res, err := svc.RunNow(ctx, CheckKindPeriodic)
	if err != nil {
		t.Fatalf("RunCheck: %v", err)
	}
	if res.FindingsCount == 0 {
		t.Fatalf("RunCheck findings = 0, want >= 1 (%+v)", res)
	}
	if len(notifier.calls) == 0 || !notifier.calls[0].Tainted {
		t.Fatalf("notifier calls = %+v, want tainted notification from untrusted personal observation", notifier.calls)
	}
}
