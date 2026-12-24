package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type remoteTestSigner struct {
	priv ed25519.PrivateKey
}

func (s *remoteTestSigner) Sign(payload []byte) []byte {
	return ed25519.Sign(s.priv, payload)
}

type remoteTestNodeTransport struct {
	online map[string]bool
	onSend func(deviceID string, frame *turn.HubFrame) error
}

func (t *remoteTestNodeTransport) SendToDevice(_ context.Context, deviceID string, frame *turn.HubFrame) error {
	if t.onSend != nil {
		return t.onSend(deviceID, frame)
	}
	return nil
}

func (t *remoteTestNodeTransport) IsDeviceOnline(deviceID string) bool {
	return t.online[deviceID]
}

func TestCompositeDesktopNodeBackendDrivesRemoteNodeV1EndToEnd(t *testing.T) {
	t.Parallel()
	db, err := sqlite.Open(t.Context(), ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	migs, err := sqlite.History(appdevice.Schema(), nodes.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migs); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	nodeStore, err := nodes.NewStore(db, nodes.StoreOptions{})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	var methods []string
	var abortSent bool
	transport := &remoteTestNodeTransport{online: map[string]bool{"devremote001": true}}
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{
		Store:     nodeStore,
		Transport: transport,
		Signer:    &remoteTestSigner{priv: priv},
	})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, secret_sha256, capabilities_json,
			credential_version, paired_at, last_seen_at, idle_expires_at
		) VALUES ('devremote001', 'owner-1', 'owner-1', 'owner', 'Office PC', 'windows', 'ed25519', 'cHVi', 'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', '["desktop_use"]', 1, ?, ?, ?)
	`, now, now, now); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node (device_id, owner_id, protocol_version, node_class, os_platform, online, created_at, updated_at)
		VALUES ('devremote001', 'owner-1', 'node.v1', 'desktop', 'windows', 1, ?, ?)
	`, now, now); err != nil {
		t.Fatalf("seed remote node: %v", err)
	}

	dev := &appdevice.Device{ID: "devremote001", OwnerID: "owner-1"}
	transport.onSend = func(_ string, frame *turn.HubFrame) error {
		switch frame.Type {
		case nodes.FrameNodeDesktopRPC:
			var req nodes.DesktopRPCRequestFrame
			_ = json.Unmarshal(frame.Payload, &req)
			methods = append(methods, req.Method)
			var payload json.RawMessage
			var mErr error
			switch req.Method {
			case "desktop.start":
				payload, mErr = json.Marshal(desktop.BackendSession{
					SessionID:     req.SessionID,
					Target:        desktop.TargetNode,
					DeviceID:      "devremote001",
					DisplayWidth:  1920,
					DisplayHeight: 1080,
				})
			case "desktop.inspect":
				payload, mErr = json.Marshal(desktop.AccessibilitySnapshot{
					FocusedAppID: "com.figma.Desktop",
					Nodes:        []desktop.A11yNode{{RefID: "n_1", AppID: "com.figma.Desktop", Role: "button", Name: "Export"}},
				})
			}
			if mErr != nil {
				return mErr
			}
			rawRes, mErr := json.Marshal(nodes.DesktopRPCResultFrame{
				RequestID: req.RequestID,
				SessionID: req.SessionID,
				OK:        true,
				Payload:   payload,
			})
			if mErr != nil {
				return mErr
			}
			go func() {
				_ = nodesSvc.HandleNodeFrame(context.Background(), dev, &turn.HubFrame{
					Stream:  turn.HubStreamNode,
					Type:    nodes.FrameNodeDesktopRPCResult,
					Payload: rawRes,
				})
			}()
		case nodes.FrameNodeAbort:
			abortSent = true
		}
		return nil
	}

	remote := newRemoteNodeDesktopBackend(nodesSvc, 2*time.Second, time.Now)
	composite := NewCompositeDesktopNodeBackend(nil, "", remote)

	sess, err := composite.Start(t.Context(), &desktop.StartBackendRequest{
		SessionID: "ds_remote_1",
		OwnerID:   "owner-1",
		Target:    desktop.TargetNode,
		DeviceID:  "devremote001",
		Mode:      string(desktop.ModeGuide),
	})
	if err != nil || sess.DisplayWidth != 1920 {
		t.Fatalf("CompositeDesktopNodeBackend.Start: sess=%+v err=%v", sess, err)
	}
	snap, err := composite.Inspect(t.Context(), "ds_remote_1")
	if err != nil || snap.FocusedAppID != "com.figma.Desktop" {
		t.Fatalf("CompositeDesktopNodeBackend.Inspect: snap=%+v err=%v", snap, err)
	}
	if err := composite.PerformAction(t.Context(), &desktop.ActionRequest{
		SessionID:  "ds_remote_1",
		ActionKind: "click",
		NodeRefID:  "n_1",
	}); err != nil {
		t.Fatalf("CompositeDesktopNodeBackend.PerformAction: %v", err)
	}
	if err := composite.Abort(t.Context(), "ds_remote_1", "panic"); err != nil {
		t.Fatalf("CompositeDesktopNodeBackend.Abort: %v", err)
	}
	if !abortSent || len(methods) != 3 {
		t.Fatalf("expected 3 RPCs + signed abort frame, got methods=%v abortSent=%v", methods, abortSent)
	}
}
