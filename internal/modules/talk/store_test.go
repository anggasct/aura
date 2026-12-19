package talk_test

import (
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestTalkPreferenceRealtimeMigration(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "talk_migrate.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	fullHistory, err := sqlite.History(talk.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if len(fullHistory) < 2 {
		t.Fatalf("expected at least 2 talk migration steps, got %d", len(fullHistory))
	}
	if err := sqlite.Migrate(ctx, db, fullHistory[:1]); err != nil {
		t.Fatalf("Migrate v84 baseline: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO talk_preference (owner_id, mode, tts_mode, voice, speed, language, wake_word_enabled, wake_phrase, barge_in_enabled, updated_at)
		VALUES ('owner-1', 'two_way', 'server', 'alloy', 1.2, 'en-US', 1, 'Hey Aura', 1, '2026-12-19T00:00:00Z')
	`); err != nil {
		t.Fatalf("seed v84 row: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, fullHistory); err != nil {
		t.Fatalf("Migrate v84 -> v85: %v", err)
	}

	store, err := talk.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	pref, err := store.GetPreference(ctx, "owner-1")
	if err != nil {
		t.Fatalf("GetPreference after upgrade: %v", err)
	}
	if pref.VisionEnabled || pref.RealtimeAdapter != "" {
		t.Fatalf("expected upgraded defaults (false, ''), got (%v, %q)", pref.VisionEnabled, pref.RealtimeAdapter)
	}

	restrictedMgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:  store,
		Config: talk.Default(),
	})
	if err != nil {
		t.Fatalf("NewManager restricted: %v", err)
	}
	trueVal := true
	if _, err := restrictedMgr.Configure(ctx, "owner-1", &talk.ConfigureRequest{VisionEnabled: &trueVal}); !fault.HasCode(err, talk.ErrorCodeVisionNotEnabled) {
		t.Fatalf("Configure vision_enabled=true under disabled server ceiling = %v, want vision_not_enabled", err)
	}

	enabledCfg := talk.Default()
	enabledCfg.Realtime.VisionEnabled = true
	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:  store,
		Config: enabledCfg,
	})
	if err != nil {
		t.Fatalf("NewManager enabled: %v", err)
	}
	adapterVal := multimodal.AdapterOpenAIWS
	updated, err := mgr.Configure(ctx, "owner-1", &talk.ConfigureRequest{
		VisionEnabled:   &trueVal,
		RealtimeAdapter: &adapterVal,
	})
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if !updated.VisionEnabled || updated.RealtimeAdapter != multimodal.AdapterOpenAIWS {
		t.Fatalf("updated preference = (%v, %q), want (true, %q)", updated.VisionEnabled, updated.RealtimeAdapter, multimodal.AdapterOpenAIWS)
	}

	reloaded, err := store.GetPreference(ctx, "owner-1")
	if err != nil {
		t.Fatalf("GetPreference reloaded: %v", err)
	}
	if !reloaded.VisionEnabled || reloaded.RealtimeAdapter != multimodal.AdapterOpenAIWS {
		t.Fatalf("reloaded preference = (%v, %q), want (true, %q)", reloaded.VisionEnabled, reloaded.RealtimeAdapter, multimodal.AdapterOpenAIWS)
	}
}
