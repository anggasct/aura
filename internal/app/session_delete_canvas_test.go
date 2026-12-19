package app_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/app"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestDeleteOwnerSessionCascadesCanvasInteractions(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "session_canvas.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), canvas.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	canvasStore, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	ts := turnstore.NewTurnStore(db)
	app.RegisterCanvasSessionDeleteHook(ts, canvasStore)

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID:        "app/main/s_del",
		OwnerID:   "owner",
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	bp := json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","text":"hi"}}`)
	sessionPanel, err := canvasStore.Upsert(ctx, &canvas.Panel{
		ID:            "pnl_sess",
		OwnerID:       "owner",
		SessionID:     "app/main/s_del",
		SchemaVersion: canvas.SchemaVersionA2UI,
		Kind:          canvas.PanelKindDashboard,
		Title:         "Session Panel",
		Status:        canvas.PanelStatusActive,
		Blueprint:     bp,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("Upsert session panel: %v", err)
	}
	globalPanel, err := canvasStore.Upsert(ctx, &canvas.Panel{
		ID:            "pnl_global",
		OwnerID:       "owner",
		SessionID:     "",
		SchemaVersion: canvas.SchemaVersionA2UI,
		Kind:          canvas.PanelKindDashboard,
		Title:         "Global Panel",
		Status:        canvas.PanelStatusActive,
		Blueprint:     bp,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if err != nil {
		t.Fatalf("Upsert global panel: %v", err)
	}

	if err := canvasStore.RecordInteraction(ctx, &canvas.InteractionRecord{
		ID:           "int_sess",
		PanelID:      sessionPanel.ID,
		OwnerID:      "owner",
		PanelVersion: 1,
		ActionID:     "go",
		PayloadJSON:  `{}`,
		ResultJSON:   `{}`,
		Tainted:      true,
		TaintSource:  turn.TaintSourceCanvasInteraction,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("RecordInteraction session: %v", err)
	}
	if err := canvasStore.RecordInteraction(ctx, &canvas.InteractionRecord{
		ID:           "int_global",
		PanelID:      globalPanel.ID,
		OwnerID:      "owner",
		PanelVersion: 1,
		ActionID:     "go",
		PayloadJSON:  `{}`,
		ResultJSON:   `{}`,
		Tainted:      true,
		TaintSource:  turn.TaintSourceCanvasInteraction,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("RecordInteraction global: %v", err)
	}

	if _, err := ts.DeleteOwnerSession(ctx, &turnstore.DeleteSessionRequest{
		OwnerID:   "owner",
		SessionID: "app/main/s_del",
	}); err != nil {
		t.Fatalf("DeleteOwnerSession: %v", err)
	}

	if _, err := canvasStore.Get(ctx, "owner", sessionPanel.ID); err == nil {
		t.Fatalf("expected session-scoped panel to be deleted")
	}
	if _, err := canvasStore.Get(ctx, "owner", globalPanel.ID); err != nil {
		t.Fatalf("expected global panel to be preserved: %v", err)
	}
	sessInts, err := canvasStore.ListInteractions(ctx, "owner", sessionPanel.ID, 10)
	if err != nil || len(sessInts) != 0 {
		t.Fatalf("expected session canvas_interaction rows cascaded, got %d (err=%v)", len(sessInts), err)
	}
	globalInts, err := canvasStore.ListInteractions(ctx, "owner", globalPanel.ID, 10)
	if err != nil || len(globalInts) != 1 {
		t.Fatalf("expected global canvas_interaction row preserved, got %d (err=%v)", len(globalInts), err)
	}
}
