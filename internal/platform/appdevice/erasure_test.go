package appdevice_test

import (
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestPushDeliveryEraserDoesNotDeletePrefixOverlappingSiblingPrincipal(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, principal.Schema(), appdevice.Schema())
	ctx := t.Context()
	now := sqlite.FormatTime(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))

	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_device (id, owner_id, principal_id, principal_class, name, platform, public_key_alg, public_key_b64, capabilities_json, secret_sha256, paired_at, last_seen_at, idle_expires_at)
		VALUES ('dev123456789', 'local-owner', 'local-owner', 'owner', 'Phone', 'ios', 'ed25519', 'cHVia2V5', '[]', ?, ?, ?, ?)`,
		strings.Repeat("b", 64), now, now, now,
	); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}

	target := "telegram:8123459999"
	sibling := "telegram:81234599990"
	rows := []struct {
		id, refID, collapseKey, title, text string
	}{
		{"target-ref", "bot-silent:sales:" + target, "bot-silent:sales:" + target, "Visitor muted", "Limit exceeded"},
		{"target-title", "alert-1", "alert-1", target + " muted for 24h", "Reached limit"},
		{"sibling-ref", "bot-silent:sales:" + sibling, "bot-silent:sales:" + sibling, "Sibling muted", "Limit exceeded"},
		{"sibling-title", "alert-2", "alert-2", sibling + " muted for 24h", "Details for " + sibling + "."},
	}
	for _, r := range rows {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO app_push_delivery (id, device_id, event_type, ref_id, priority, collapse_key, state, title, text, created_at, updated_at)
			VALUES (?, 'dev123456789', 'proactive_alert', ?, 'normal', ?, 'sent', ?, ?, ?, ?)`,
			r.id, r.refID, r.collapseKey, r.title, r.text, now, now,
		); err != nil {
			t.Fatalf("seed push %s: %v", r.id, err)
		}
	}

	report, err := principal.Erase(ctx, db, principal.ErasureScope{PrincipalID: target, Apply: true}, []principal.Eraser{
		appdevice.NewPushDeliveryEraser(db),
	})
	if err != nil {
		t.Fatalf("principal.Erase: %v", err)
	}
	if report.Count(principal.ErasureLinePushDeliveries) != 2 {
		t.Fatalf("erased push deliveries = %d, want 2", report.Count(principal.ErasureLinePushDeliveries))
	}

	remaining := map[string]bool{}
	qRows, err := db.QueryContext(ctx, `SELECT id FROM app_push_delivery`)
	if err != nil {
		t.Fatalf("query remaining push rows: %v", err)
	}
	defer func() { _ = qRows.Close() }()
	for qRows.Next() {
		var id string
		if err := qRows.Scan(&id); err != nil {
			t.Fatalf("scan id: %v", err)
		}
		remaining[id] = true
	}
	if err := qRows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	if len(remaining) != 2 || !remaining["sibling-ref"] || !remaining["sibling-title"] {
		t.Fatalf("remaining push rows = %v, want only sibling-ref and sibling-title", remaining)
	}
}
