package canvas_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestCanvasA2UIMigrationAndConstraints(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "canvas_mig.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), canvas.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(ctx, `
		INSERT INTO canvas_panel (
			id, owner_id, session_id, agent_id, kind, title, subtitle, status,
			pinned, version, components_json, created_at, updated_at, dismissed_at,
			schema_version, blueprint_json, tainted
		) VALUES ('bad_sv', 'owner', '', 'main', 'status', 'T', '', 'active', 0, 1, '[]', '2026-12-19T00:00:00Z', '2026-12-19T00:00:00Z', '', 'unknown.v9', '{}', 0)`); err == nil {
		t.Fatalf("expected CHECK constraint failure on invalid schema_version")
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO canvas_panel (
			id, owner_id, session_id, agent_id, kind, title, subtitle, status,
			pinned, version, components_json, created_at, updated_at, dismissed_at,
			schema_version, blueprint_json, tainted
		) VALUES ('bad_bp', 'owner', '', 'main', 'status', 'T', '', 'active', 0, 1, '[]', '2026-12-19T00:00:00Z', '2026-12-19T00:00:00Z', '', 'a2ui.v1', '{not-json', 0)`); err == nil {
		t.Fatalf("expected json_valid CHECK constraint failure on blueprint_json")
	}

	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	panel, err := store.Upsert(ctx, &canvas.Panel{
		ID:            "pnl_cascade",
		OwnerID:       "owner",
		SessionID:     "sess_c",
		SchemaVersion: canvas.SchemaVersionA2UI,
		Kind:          canvas.PanelKindDashboard,
		Title:         "Interactive Form",
		Status:        canvas.PanelStatusActive,
		Blueprint:     json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"hello"}}`),
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("Upsert a2ui panel: %v", err)
	}
	if err := store.RecordInteraction(ctx, &canvas.InteractionRecord{
		ID:             "int_1",
		PanelID:        panel.ID,
		OwnerID:        "owner",
		PanelVersion:   1,
		ActionID:       "submit",
		IdempotencyKey: "k1",
		RequestDigest:  "d1",
		PayloadJSON:    `{"a":1}`,
		ResultJSON:     `{}`,
		Tainted:        true,
		TaintSource:    turn.TaintSourceCanvasInteraction,
		CreatedAt:      now,
	}); err != nil {
		t.Fatalf("RecordInteraction: %v", err)
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM canvas_panel WHERE id = ?`, panel.ID); err != nil {
		t.Fatalf("delete canvas_panel: %v", err)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM canvas_interaction WHERE panel_id = ?`, panel.ID).Scan(&remaining); err != nil {
		t.Fatalf("count canvas_interaction: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("expected ON DELETE CASCADE to remove canvas_interaction rows, got %d", remaining)
	}
}
