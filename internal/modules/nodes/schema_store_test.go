package nodes

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestNodesSchemaConstraintsAndCascade(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		Schema(),
	)

	now := time.Now().UTC().Format(utcNanoLayout)
	exp := time.Now().UTC().Add(24 * time.Hour).Format(utcNanoLayout)
	secretHash := sha256Hex([]byte("secret-1"))
	_, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('dev000000001', 'owner-1', 'owner-1', 'owner', 'Pixel 9', 'android', 'ed25519', 'cHVi', '["nodes"]', ?, ?, ?, ?)`,
		secretHash, now, now, exp,
	)
	if err != nil {
		t.Fatalf("seed app_device: %v", err)
	}

	store, err := NewStore(db, StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, err = store.UpsertHello(t.Context(), "dev000000001", "owner-1", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		OSVersion:       "15",
		AppVersion:      "0.9.0",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapMessagesSend, OSSupported: true, OSPermission: OSPermGranted, HazardClass: HazardSecurityCritical},
			{ID: CapLocationPlaces, OSSupported: true, OSPermission: OSPermGranted, HazardClass: HazardInformational},
			{ID: CapAudioMeetingCapture, OSSupported: true, OSPermission: OSPermGranted, HazardClass: HazardSecurityCritical},
		},
	})
	if err != nil {
		t.Fatalf("UpsertHello: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		UPDATE device_node_capability SET policy = 'allowed' WHERE device_id = 'dev000000001' AND capability_id = 'messages.send'`); err == nil {
		t.Fatalf("expected CHECK constraint failure when loosening messages.send policy")
	}
	if _, err := db.ExecContext(t.Context(), `
		UPDATE device_node_capability SET policy = 'allowed' WHERE device_id = 'dev000000001' AND capability_id = 'audio.meeting_capture'`); err == nil {
		t.Fatalf("expected CHECK constraint failure when setting audio.meeting_capture policy to allowed")
	}
	if _, err := store.EnableCapabilitySync(t.Context(), "dev000000001", CapAudioMeetingCapture, PolicyAllowed, nil, "owner-1"); err == nil {
		t.Fatalf("expected store validation error when enabling audio.meeting_capture with allowed policy")
	}
	if _, err := store.EnableCapabilitySync(t.Context(), "dev000000001", CapAudioMeetingCapture, PolicyWhileInUse, nil, "owner-1"); err != nil {
		t.Fatalf("expected while_in_use policy to succeed for audio.meeting_capture: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_event (
			id, owner_id, device_id, event_kind, dedupe_key, occurred_at, received_at,
			payload_json, payload_sha256, untrusted, consumed_proactive_at, expires_at
		) VALUES ('ev_bad', 'owner-1', 'dev000000001', 'location.arrive', 'dk1', ?, ?, '{}', ?, 0, '', ?)`,
		now, now, sha256Hex([]byte("{}")), now,
	); err == nil {
		t.Fatalf("expected CHECK constraint failure when untrusted = 0")
	}

	dup, err := store.InsertEvent(t.Context(), "owner-1", "dev000000001", &EventFrame{
		ProtocolVersion: ProtocolVersionV1,
		EventKind:       EventLocationArrive,
		DedupeKey:       "dk-unique",
		OccurredAt:      now,
		Payload:         json.RawMessage(`{"place":"home"}`),
	}, 24*time.Hour)
	if err != nil || dup {
		t.Fatalf("InsertEvent first: dup=%v err=%v", dup, err)
	}
	dup2, err := store.InsertEvent(t.Context(), "owner-1", "dev000000001", &EventFrame{
		ProtocolVersion: ProtocolVersionV1,
		EventKind:       EventLocationArrive,
		DedupeKey:       "dk-unique",
		OccurredAt:      now,
		Payload:         json.RawMessage(`{"place":"home"}`),
	}, 24*time.Hour)
	if err != nil || !dup2 {
		t.Fatalf("InsertEvent duplicate: dup=%v err=%v", dup2, err)
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM app_device WHERE id = 'dev000000001'`); err != nil {
		t.Fatalf("delete app_device: %v", err)
	}
	for _, table := range []string{"device_node", "device_node_capability", "device_node_event"} {
		var count int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("expected cascade delete on %s, found %d rows", table, count)
		}
	}
}
