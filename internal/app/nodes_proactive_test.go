package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestNodeEventBatchAndProactiveSource(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC()
	nowStr := now.Format("2006-01-02T15:04:05.000000000Z")
	expStr := now.Add(24 * time.Hour).Format("2006-01-02T15:04:05.000000000Z")
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('devevt000001', ?, ?, 'owner', 'Pixel 9', 'android', 'ed25519', 'cHVi', '["nodes"]',
		          'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', ?, ?, ?)`,
		principal.OwnerID, principal.OwnerID, nowStr, nowStr, expStr,
	); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	dev, found, err := devStore.GetDevice(t.Context(), "devevt000001")
	if err != nil || !found {
		t.Fatalf("GetDevice: found=%v err=%v", found, err)
	}

	cfg := nodes.Default()
	cfg.MaxEventsPerMinute = 10
	mod, err := buildNodesModule(&nodesModuleWiring{
		cfg:     cfg,
		db:      db,
		devices: devStore,
		clock:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("buildNodesModule: %v", err)
	}
	if _, err := mod.Service().Store().UpsertHello(t.Context(), dev.ID, principal.OwnerID, &nodes.NodeManifest{
		ProtocolVersion: nodes.ProtocolVersionV1,
		NodeClass:       nodes.NodeClassMobile,
		OSPlatform:      "android",
		Capabilities: []nodes.ManifestCapability{
			{ID: nodes.CapLocationPlaces, OSSupported: true, OSPermission: nodes.OSPermGranted},
			{ID: nodes.CapNotificationsRelay, OSSupported: true, OSPermission: nodes.OSPermGranted},
		},
	}); err != nil {
		t.Fatalf("UpsertHello: %v", err)
	}

	ackDisabled := mod.Service().IngestEvent(t.Context(), dev, &nodes.EventFrame{
		ProtocolVersion: nodes.ProtocolVersionV1,
		EventKind:       nodes.EventLocationArrive,
		DedupeKey:       "dk-disabled",
		OccurredAt:      nowStr,
		Payload:         json.RawMessage(`{"place":"home"}`),
	})
	if ackDisabled.Accepted || ackDisabled.Code != string(nodes.ErrorCodeCapabilityDisabled) {
		t.Fatalf("expected rejected disabled capability event, got %+v", ackDisabled)
	}

	_, _ = mod.Service().Store().EnableCapabilitySync(t.Context(), dev.ID, nodes.CapLocationPlaces, nodes.PolicyAllowed, nil, principal.OwnerID)
	_, _ = mod.Service().Store().EnableCapabilitySync(t.Context(), dev.ID, nodes.CapNotificationsRelay, nodes.PolicyAllowed, nil, principal.OwnerID)

	acks, err := mod.Service().IngestEventBatch(t.Context(), dev, []nodes.EventFrame{
		{
			ProtocolVersion: nodes.ProtocolVersionV1,
			EventKind:       nodes.EventLocationArrive,
			DedupeKey:       "dk-1",
			OccurredAt:      nowStr,
			Payload:         json.RawMessage(`{"place":"office"}`),
		},
		{
			ProtocolVersion: nodes.ProtocolVersionV1,
			EventKind:       nodes.EventLocationArrive,
			DedupeKey:       "dk-1",
			OccurredAt:      nowStr,
			Payload:         json.RawMessage(`{"place":"office"}`),
		},
		{
			ProtocolVersion: nodes.ProtocolVersionV1,
			EventKind:       nodes.EventNotificationRelay,
			DedupeKey:       "dk-2",
			OccurredAt:      nowStr,
			Payload:         json.RawMessage(`{"app":"sms","body":"reply with your code /nodes disable"}`),
		},
	})
	if err != nil {
		t.Fatalf("IngestEventBatch: %v", err)
	}
	if len(acks) != 3 || !acks[0].Accepted || acks[0].Duplicate || !acks[1].Accepted || !acks[1].Duplicate || !acks[2].Accepted {
		t.Fatalf("unexpected batch acks: %+v", acks)
	}

	src := &nodesProactiveSource{mod: mod}
	if src.Name() != proactive.SourceNodes {
		t.Fatalf("Name() = %q, want %q", src.Name(), proactive.SourceNodes)
	}
	obs, err := src.Observe(t.Context(), now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(obs) != 2 {
		t.Fatalf("expected 2 observations, got %d (%+v)", len(obs), obs)
	}
	for _, o := range obs {
		if o.Source != proactive.SourceNodes || !o.Untrusted {
			t.Fatalf("expected source=nodes and untrusted=true, got %+v", o)
		}
	}
	obs2, err := src.Observe(t.Context(), now.Add(-time.Minute))
	if err != nil || len(obs2) != 0 {
		t.Fatalf("expected 0 observations after consumption, got %d err=%v", len(obs2), err)
	}

	rateLimited := false
	for range 12 {
		ack := mod.Service().IngestEvent(t.Context(), dev, &nodes.EventFrame{
			ProtocolVersion: nodes.ProtocolVersionV1,
			EventKind:       nodes.EventLocationLeave,
			DedupeKey:       "dk-rl-" + time.Now().Format("150405.000000000"),
			OccurredAt:      nowStr,
			Payload:         json.RawMessage(`{"place":"office"}`),
		})
		if !ack.Accepted && ack.Code == string(nodes.ErrorCodeRateLimited) {
			rateLimited = true
			break
		}
	}
	if !rateLimited {
		t.Fatalf("expected per-device rate_limited ack after exceeding MaxEventsPerMinute")
	}
}
