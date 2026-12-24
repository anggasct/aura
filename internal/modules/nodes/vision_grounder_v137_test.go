package nodes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type testSigner struct {
	priv ed25519.PrivateKey
}

func (s *testSigner) Sign(payload []byte) []byte {
	return ed25519.Sign(s.priv, payload)
}

type fakeNodeTransport struct {
	online map[string]bool
	onSend func(deviceID string, frame *turn.HubFrame) error
	sent   []*turn.HubFrame
}

func (f *fakeNodeTransport) SendToDevice(_ context.Context, deviceID string, frame *turn.HubFrame) error {
	f.sent = append(f.sent, frame)
	if f.onSend != nil {
		return f.onSend(deviceID, frame)
	}
	return nil
}

func (f *fakeNodeTransport) IsDeviceOnline(deviceID string) bool {
	return f.online[deviceID]
}

func TestNodesMigrationV124ToV137PreservesConstraintsAndEnablesVisionGrounder(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "nodes-v137.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	pre137 := sqlite.StaticSchema{
		Name: "nodes",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep94SQL},
			{Version: meetingCaptureStepVersion, SQL: schemaStep115SQL, DisableForeignKeys: true},
			{Version: remoteExecStepVersion, SQL: schemaStep124SQL, DisableForeignKeys: true},
		},
	}
	preMigs, err := sqlite.History(appdevice.Schema(), pre137)
	if err != nil {
		t.Fatalf("sqlite.History pre137: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, preMigs); err != nil {
		t.Fatalf("migrate v124: %v", err)
	}

	now := time.Now().UTC().Format(utcNanoLayout)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, secret_sha256, capabilities_json,
			credential_version, paired_at, last_seen_at, idle_expires_at
		) VALUES ('devhomelab01', 'owner-1', 'owner-1', 'owner', 'Homelab', 'linux', 'ed25519', 'cHVi', 'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', '["desktop_use"]', 1, ?, ?, ?)
	`, now, now, now); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node (device_id, owner_id, protocol_version, node_class, os_platform, created_at, updated_at)
		VALUES ('devhomelab01', 'owner-1', 'node.v1', 'desktop', 'linux', ?, ?)
	`, now, now); err != nil {
		t.Fatalf("seed device_node: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (device_id, capability_id, os_supported, os_permission, owner_enabled, policy, hazard_class, updated_at)
		VALUES ('devhomelab01', 'remote.browser_desktop', 1, 'granted', 1, 'ask_each_time', 'security_critical', ?)
	`, now); err != nil {
		t.Fatalf("seed existing capability: %v", err)
	}

	fullMigs, err := sqlite.History(appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("sqlite.History full: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, fullMigs); err != nil {
		t.Fatalf("upgrade v124->v137: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (device_id, capability_id, os_supported, os_permission, owner_enabled, policy, hazard_class, updated_at)
		VALUES ('devhomelab01', 'vision.grounder', 1, 'granted', 1, 'while_in_use', 'informational', ?)
	`, now); err != nil {
		t.Fatalf("insert vision.grounder after v137: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (device_id, capability_id, os_supported, os_permission, owner_enabled, policy, hazard_class, updated_at)
		VALUES ('devhomelab01', 'messages.send', 1, 'granted', 1, 'allowed', 'security_critical', ?)
	`, now); err == nil {
		t.Fatal("v137 must preserve messages.send CHECK constraint")
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (device_id, capability_id, os_supported, os_permission, owner_enabled, policy, hazard_class, updated_at)
		VALUES ('devhomelab01', 'audio.meeting_capture', 1, 'granted', 1, 'allowed', 'security_critical', ?)
	`, now); err == nil {
		t.Fatal("v137 must preserve audio.meeting_capture CHECK constraint")
	}
	if _, err := db.ExecContext(t.Context(), `
		UPDATE device_node_capability SET policy = 'allowed' WHERE device_id = 'devhomelab01' AND capability_id = 'remote.browser_desktop'
	`); err == nil {
		t.Fatal("v137 must preserve remote.browser_desktop CHECK constraint")
	}
}

func TestNodesDesktopRPCGrounderRPCAndOnDevicePanic(t *testing.T) {
	t.Parallel()
	db, err := sqlite.Open(t.Context(), ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	migs, err := sqlite.History(appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migs); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	store, err := NewStore(db, StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	var panicDeviceCalled string
	transport := &fakeNodeTransport{online: map[string]bool{"devhomelab01": true}}
	svc, err := NewService(&ServiceOptions{
		Store:     store,
		Transport: transport,
		Signer:    &testSigner{priv: priv},
		OnDevicePanic: func(_ context.Context, _, deviceID string) {
			panicDeviceCalled = deviceID
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	now := time.Now().UTC().Format(utcNanoLayout)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, secret_sha256, capabilities_json,
			credential_version, paired_at, last_seen_at, idle_expires_at
		) VALUES ('devhomelab01', 'owner-1', 'owner-1', 'owner', 'Homelab', 'linux', 'ed25519', 'cHVi', 'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', '["desktop_use"]', 1, ?, ?, ?)
	`, now, now, now); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node (device_id, owner_id, protocol_version, node_class, os_platform, online, created_at, updated_at)
		VALUES ('devhomelab01', 'owner-1', 'node.v1', 'desktop', 'linux', 1, ?, ?)
	`, now, now); err != nil {
		t.Fatalf("seed node: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (device_id, capability_id, os_supported, os_permission, owner_enabled, policy, hazard_class, updated_at)
		VALUES ('devhomelab01', 'vision.grounder', 1, 'granted', 1, 'while_in_use', 'informational', ?)
	`, now); err != nil {
		t.Fatalf("seed vision.grounder: %v", err)
	}

	dev := &appdevice.Device{ID: "devhomelab01", OwnerID: "owner-1"}
	transport.onSend = func(_ string, frame *turn.HubFrame) error {
		switch frame.Type {
		case FrameNodeDesktopRPC:
			var req DesktopRPCRequestFrame
			_ = json.Unmarshal(frame.Payload, &req)
			rawRes, mErr := json.Marshal(DesktopRPCResultFrame{
				RequestID: req.RequestID,
				SessionID: req.SessionID,
				OK:        true,
				Payload:   json.RawMessage(`{"ok":true}`),
			})
			if mErr != nil {
				return mErr
			}
			go func() {
				_ = svc.HandleNodeFrame(context.Background(), dev, &turn.HubFrame{
					Stream:  turn.HubStreamNode,
					Type:    FrameNodeDesktopRPCResult,
					Payload: rawRes,
				})
			}()
		case FrameNodeGrounderRPC:
			var req GrounderRPCRequestFrame
			_ = json.Unmarshal(frame.Payload, &req)
			rawRes, mErr := json.Marshal(GrounderRPCResultFrame{
				RequestID:    req.RequestID,
				OK:           true,
				XNorm:        420,
				YNorm:        310,
				Confidence:   0.94,
				ElementLabel: "Export Button",
			})
			if mErr != nil {
				return mErr
			}
			go func() {
				_ = svc.HandleNodeFrame(context.Background(), dev, &turn.HubFrame{
					Stream:  turn.HubStreamNode,
					Type:    FrameNodeGrounderRPCResult,
					Payload: rawRes,
				})
			}()
		}
		return nil
	}

	dRes, err := svc.SendDesktopRPC(t.Context(), "owner-1", "devhomelab01", "ds_1", "desktop.start", json.RawMessage(`{}`), 2*time.Second)
	if err != nil || !dRes.OK {
		t.Fatalf("SendDesktopRPC: err=%v res=%+v", err, dRes)
	}

	gRes, err := svc.SendGrounderRPC(t.Context(), "owner-1", "devhomelab01", "Export", []byte{0xff, 0xd8, 0xff, 0xd9}, 2*time.Second)
	if err != nil || !gRes.OK || gRes.XNorm != 420 {
		t.Fatalf("SendGrounderRPC: err=%v res=%+v", err, gRes)
	}

	oversized := make([]byte, MaxGrounderPayloadBytes+1)
	if _, err := svc.SendGrounderRPC(t.Context(), "owner-1", "devhomelab01", "Export", oversized, 2*time.Second); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("oversized grounder payload must fail invalid_argument, got %v", err)
	}

	if _, err := svc.PanicDevice(t.Context(), "owner-1", "devhomelab01"); err != nil {
		t.Fatalf("PanicDevice: %v", err)
	}
	if panicDeviceCalled != "devhomelab01" {
		t.Fatalf("OnDevicePanic = %q, want devhomelab01", panicDeviceCalled)
	}
}
