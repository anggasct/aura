package nodes

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestWebPlatformDeviceExcludedFromNodeTargets(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		Schema(),
	)

	now := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	nowStr := now.Format(utcNanoLayout)
	expStr := now.Add(24 * time.Hour).Format(utcNanoLayout)
	secretHash := sha256Hex([]byte("secret-web-exclusion"))

	for _, row := range []struct {
		id       string
		name     string
		platform string
		role     string
	}{
		{id: "devweb000001", name: "Chrome Browser", platform: appdevice.PlatformWeb, role: RoleCompanion},
		{id: "devexe000001", name: "Linux Executor", platform: appdevice.PlatformLinux, role: RoleExecutor},
	} {
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO app_device (
				id, owner_id, principal_id, principal_class, name, platform,
				public_key_alg, public_key_b64, capabilities_json, secret_sha256,
				paired_at, last_seen_at, idle_expires_at
			) VALUES (?, 'owner', 'owner', 'owner', ?, ?,
			          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes","chat"]', ?, ?, ?, ?)`,
			row.id, row.name, row.platform, secretHash, nowStr, nowStr, expStr,
		); err != nil {
			t.Fatalf("insert app_device %s: %v", row.id, err)
		}
		if _, err := db.ExecContext(t.Context(), `
			INSERT INTO device_node (
				device_id, owner_id, protocol_version, node_class, os_platform, device_role,
				online, remote_exec_enabled, created_at, updated_at
			) VALUES (?, 'owner', 'node.v1', 'desktop', 'linux', ?, 1, 1, ?, ?)`,
			row.id, row.role, nowStr, nowStr,
		); err != nil {
			t.Fatalf("insert device_node %s: %v", row.id, err)
		}
	}

	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:    db,
		Clock: func() time.Time { return now },
	})
	store, err := NewStore(db, StoreOptions{Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	svc, err := NewService(&ServiceOptions{
		Store:   store,
		Devices: devStore,
		Clock:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	targets, err := svc.ListTargets(t.Context(), "owner")
	if err != nil {
		t.Fatalf("ListTargets: %v", err)
	}
	if len(targets) != 1 || targets[0].DeviceID != "devexe000001" {
		t.Fatalf("targets = %+v, want only Linux executor (never web platform)", targets)
	}
}
