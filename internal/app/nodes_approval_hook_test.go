package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type rulesStubNodeTransport struct {
	deviceID string
	svc      *nodes.Service
}

func (s *rulesStubNodeTransport) IsDeviceOnline(deviceID string) bool {
	return deviceID == s.deviceID
}

func (s *rulesStubNodeTransport) SendToDevice(ctx context.Context, deviceID string, frame *turn.HubFrame) error {
	if frame == nil || frame.Type != nodes.FrameNodeCmdV1 || s.svc == nil {
		return nil
	}
	var cmd nodes.CommandFrame
	if err := json.Unmarshal(frame.Payload, &cmd); err != nil {
		return err
	}
	resPayload, err := json.Marshal(nodes.CommandResultFrame{
		CommandID: cmd.CommandID,
		IntentID:  cmd.IntentID,
		Status:    "succeeded",
		Data:      json.RawMessage(`{"ok":true}`),
	})
	if err != nil {
		return err
	}
	dev := &appdevice.Device{ID: deviceID, OwnerID: "owner-1"}
	go func(dctx context.Context) {
		_ = s.svc.HandleNodeFrame(dctx, dev, &turn.HubFrame{
			Stream:  turn.HubStreamNode,
			Type:    nodes.FrameNodeCmdResult,
			Payload: resPayload,
		})
	}(context.WithoutCancel(ctx))
	return nil
}

type nodeCapSpySettlementHook struct {
	resolved []string
	terminal []string
}

func (s *nodeCapSpySettlementHook) OnResolved(_ context.Context, card *durable.ApprovalCard, _ string) error {
	s.resolved = append(s.resolved, card.TokenID)
	return nil
}

func (s *nodeCapSpySettlementHook) OnTerminal(_ context.Context, card *durable.ApprovalCard, _ string) error {
	s.terminal = append(s.terminal, card.TokenID)
	return nil
}

func TestNodesSchemaMigration(t *testing.T) {
	allMigs := Migrations()
	var upTo85 []dbsqlite.Migration
	for _, m := range allMigs {
		if m.Version <= 92 {
			upTo85 = append(upTo85, m)
		}
	}
	db, err := dbsqlite.Open(t.Context(), filepath.Join(t.TempDir(), "nodes-mig.db"), dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := dbsqlite.Migrate(t.Context(), db, upTo85); err != nil {
		t.Fatalf("migrate to v85: %v", err)
	}
	now := time.Now().UTC()
	nowStr := now.Format("2006-01-02T15:04:05.000000000Z")
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO proactive_state (
			id, enabled, interval_seconds, timezone, destination_alias,
			morning_brief_time, evening_brief_time, brief_topics_json, enabled_sources_json, updated_at
		) VALUES (1, 1, 1800, 'UTC', '', '', '', '[]', '["approvals","personal"]', ?)`,
		nowStr,
	); err != nil {
		t.Fatalf("seed v84 proactive_state: %v", err)
	}
	if err := dbsqlite.Migrate(t.Context(), db, allMigs); err != nil {
		t.Fatalf("upgrade v84 -> latest: %v", err)
	}

	var enabledSources string
	if err := db.QueryRowContext(t.Context(), `SELECT enabled_sources_json FROM proactive_state WHERE id = 1`).Scan(&enabledSources); err != nil {
		t.Fatalf("query proactive_state: %v", err)
	}
	var sources []string
	if err := json.Unmarshal([]byte(enabledSources), &sources); err != nil {
		t.Fatalf("unmarshal enabled_sources_json: %v", err)
	}
	if !slices.Contains(sources, proactive.SourceNodes) {
		t.Fatalf("expected proactive_state.enabled_sources_json to contain %q, got %v", proactive.SourceNodes, sources)
	}

	expStr := now.Add(24 * time.Hour).Format("2006-01-02T15:04:05.000000000Z")
	secretHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('devmig000001', 'owner-1', 'owner-1', 'owner', 'Pixel 9', 'android', 'ed25519', 'cHVi', '["nodes"]', ?, ?, ?, ?)`,
		secretHash, nowStr, nowStr, expStr,
	); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}
	store, err := nodes.NewStore(db, nodes.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := store.UpsertHello(t.Context(), "devmig000001", "owner-1", &nodes.NodeManifest{
		ProtocolVersion: nodes.ProtocolVersionV1,
		NodeClass:       nodes.NodeClassMobile,
		OSPlatform:      "android",
		Capabilities: []nodes.ManifestCapability{
			{ID: nodes.CapMessagesSend, OSSupported: true, OSPermission: nodes.OSPermGranted},
		},
	}); err != nil {
		t.Fatalf("UpsertHello: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM app_device WHERE id = 'devmig000001'`); err != nil {
		t.Fatalf("delete app_device: %v", err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM device_node WHERE device_id = 'devmig000001'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected cascade delete on device_node, count=%d err=%v", count, err)
	}
}

func TestCompositeApprovalHookRoutesNodeCapDeviceGrant(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		nodes.Schema(),
	)
	now := time.Now().UTC()
	nowStr := now.Format("2006-01-02T15:04:05.000000000Z")
	expStr := now.Add(24 * time.Hour).Format("2006-01-02T15:04:05.000000000Z")
	secretHash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('devroute0001', 'owner-1', 'owner-1', 'owner', 'Pixel 9', 'android', 'ed25519', 'cHVi', '["nodes"]', ?, ?, ?, ?)`,
		secretHash, nowStr, nowStr, expStr,
	); err != nil {
		t.Fatalf("seed app_device: %v", err)
	}

	appDevSpy := &nodeCapSpySettlementHook{}
	pushedReasons := []string{}
	nodeStore, err := nodes.NewStore(db, nodes.StoreOptions{
		OnPolicyUpdated: func(_ context.Context, _ string, reason string) {
			pushedReasons = append(pushedReasons, reason)
		},
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := nodeStore.UpsertHello(t.Context(), "devroute0001", "owner-1", &nodes.NodeManifest{
		ProtocolVersion: nodes.ProtocolVersionV1,
		NodeClass:       nodes.NodeClassMobile,
		OSPlatform:      "android",
		Capabilities: []nodes.ManifestCapability{
			{ID: nodes.CapCameraCapture, OSSupported: true, OSPermission: nodes.OSPermGranted},
			{ID: nodes.CapLocationCurrent, OSSupported: true, OSPermission: nodes.OSPermGranted},
		},
	}); err != nil {
		t.Fatalf("UpsertHello: %v", err)
	}

	hook := &compositeApprovalSettlementHook{appDevice: appDevSpy}
	hook.BindNodes(nodeStore)

	_, cardApprove, err := nodeStore.CreateEnableRequest(t.Context(), "devroute0001", nodes.CapCameraCapture, nodes.PolicyAskEachTime, nil, "owner-1")
	if err != nil {
		t.Fatalf("CreateEnableRequest approve: %v", err)
	}
	cardApprove.ResolvedBy = "owner-1"
	if err := hook.OnResolved(t.Context(), cardApprove, "approve"); err != nil {
		t.Fatalf("OnResolved node_cap: %v", err)
	}
	if len(appDevSpy.resolved) != 0 {
		t.Fatalf("expected appdevice hook not to receive node_cap card, got %v", appDevSpy.resolved)
	}
	capRec, found, err := nodeStore.GetCapability(t.Context(), "devroute0001", nodes.CapCameraCapture)
	if err != nil || !found || !capRec.OwnerEnabled {
		t.Fatalf("expected camera.capture enabled after settlement, got found=%v rec=%+v err=%v", found, capRec, err)
	}
	if len(pushedReasons) != 1 || pushedReasons[0] != "approved" {
		t.Fatalf("expected policy update push 'approved', got %v", pushedReasons)
	}

	_, cardExpire, err := nodeStore.CreateEnableRequest(t.Context(), "devroute0001", nodes.CapLocationCurrent, nodes.PolicyAllowed, nil, "owner-1")
	if err != nil {
		t.Fatalf("CreateEnableRequest expire: %v", err)
	}
	if err := hook.OnTerminal(t.Context(), cardExpire, durable.ApprovalCardStateExpired); err != nil {
		t.Fatalf("OnTerminal node_cap: %v", err)
	}
	if len(appDevSpy.terminal) != 0 {
		t.Fatalf("expected appdevice hook not to receive node_cap terminal, got %v", appDevSpy.terminal)
	}
	capLoc, _, _ := nodeStore.GetCapability(t.Context(), "devroute0001", nodes.CapLocationCurrent)
	if capLoc.OwnerEnabled {
		t.Fatalf("expected expired request not to enable capability")
	}

	appGrantCard := &durable.ApprovalCard{
		TokenID:    "aprgrant_1",
		ApprovalID: "device_grant:grnt_1",
		Kind:       durable.ApprovalKindDeviceGrant,
		ToolName:   "devices.grant",
	}
	if err := hook.OnResolved(t.Context(), appGrantCard, "approve"); err != nil {
		t.Fatalf("OnResolved app grant: %v", err)
	}
	if len(appDevSpy.resolved) != 1 || appDevSpy.resolved[0] != "aprgrant_1" {
		t.Fatalf("expected app grant card to route to appdevice hook, got %v", appDevSpy.resolved)
	}
}
