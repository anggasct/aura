package nodes

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testNodeTransport struct {
	mu     sync.Mutex
	online map[string]bool
	sent   map[string][]*turn.HubFrame
	onSend func(deviceID string, frame *turn.HubFrame) error
}

func newTestNodeTransport() *testNodeTransport {
	return &testNodeTransport{
		online: map[string]bool{},
		sent:   map[string][]*turn.HubFrame{},
	}
}

func (tr *testNodeTransport) setOnline(deviceID string, up bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.online[deviceID] = up
}

func (tr *testNodeTransport) IsDeviceOnline(deviceID string) bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.online[deviceID]
}

func (tr *testNodeTransport) SendToDevice(_ context.Context, deviceID string, frame *turn.HubFrame) error {
	tr.mu.Lock()
	if !tr.online[deviceID] {
		tr.mu.Unlock()
		return errors.New("device offline")
	}
	tr.sent[deviceID] = append(tr.sent[deviceID], frame)
	cb := tr.onSend
	tr.mu.Unlock()
	if cb != nil {
		return cb(deviceID, frame)
	}
	return nil
}

func (tr *testNodeTransport) sentFrames(deviceID string) []*turn.HubFrame {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return slices.Clone(tr.sent[deviceID])
}

type edSigner struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func newTestSigner(t *testing.T) *edSigner {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return &edSigner{pub: pub, priv: priv}
}

func (s *edSigner) Sign(payload []byte) []byte {
	return ed25519.Sign(s.priv, payload)
}

type mapPersonaAudience struct {
	owners map[string]bool
}

func (m mapPersonaAudience) IsOwnerAudience(personaID string) bool {
	return m.owners[personaID]
}

type testRig struct {
	db        *sql.DB
	devStore  *appdevice.Store
	store     *Store
	svc       *Service
	mod       *Module
	transport *testNodeTransport
	signer    *edSigner
	artifacts storage.ArtifactStore
	effects   *effect.Executor
	broker    *toolbroker.Broker
	registry  *operation.Registry
	prompts   []*toolbroker.ApprovalPrompt
	now       time.Time
}

func newNodesTestRig(t *testing.T, secrets []string) *testRig {
	t.Helper()
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		effect.Schema(),
		principal.Schema(),
		storage.Schema(),
		operation.Schema(),
		appdevice.Schema(),
		Schema(),
	)
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: "session-1", OwnerID: "owner-1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: func() time.Time { return now }})
	transport := newTestNodeTransport()
	signer := newTestSigner(t)
	artifacts := storage.NewArtifactStore(db, t.TempDir(), storage.DefaultArtifactQuotaBytes)

	rig := &testRig{
		db:        db,
		devStore:  devStore,
		transport: transport,
		signer:    signer,
		artifacts: artifacts,
		now:       now,
	}

	var pushCB func(context.Context, string, string)
	store, err := NewStore(db, StoreOptions{
		Clock: func() time.Time { return rig.now },
		OnPolicyUpdated: func(ctx context.Context, deviceID, reason string) {
			if pushCB != nil {
				pushCB(ctx, deviceID, reason)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := Default()
	cfg.CommandTimeout = 5000000000
	svc, err := NewService(&ServiceOptions{
		Config:    cfg,
		Store:     store,
		Devices:   devStore,
		Transport: transport,
		Signer:    signer,
		Artifacts: artifacts,
		PersonaAudience: mapPersonaAudience{
			owners: map[string]bool{"main": true},
		},
		Secrets: func() []string { return secrets },
		Clock:   func() time.Time { return rig.now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	pushCB = svc.PushPolicyUpdated
	mod, err := NewModule(svc)
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Policy:            approval.Policy{Version: "v1"},
		HostCapabilities:  capabilitytest.Host(t),
		Effects:           effects,
		ApprovalReachable: func(string) bool { return true },
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			cp := *prompt
			rig.prompts = append(rig.prompts, &cp)
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	confirmer, err := operation.NewConfirmer(t.TempDir())
	if err != nil {
		t.Fatalf("NewConfirmer: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{Catalog()}, mod.Bindings(), &operation.Deps{
		DB:        db,
		Effects:   effects,
		Tools:     broker,
		Confirmer: confirmer,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(reg); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	rig.store = store
	rig.svc = svc
	rig.mod = mod
	rig.effects = effects
	rig.broker = broker
	rig.registry = reg
	return rig
}

func (r *testRig) seedDevice(t *testing.T, id, platform string, manifest *NodeManifest) *appdevice.Device {
	t.Helper()
	nowStr := formatUTCNano(r.now)
	expStr := formatUTCNano(r.now.Add(24 * time.Hour))
	secretHash := sha256Hex([]byte("secret-" + id))
	if _, err := r.db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES (?, 'owner-1', 'owner-1', 'owner', ?, ?, 'ed25519', 'cHVi', '["nodes","approvals"]', ?, ?, ?, ?)`,
		id, "Device "+id, platform, secretHash, nowStr, nowStr, expStr,
	); err != nil {
		t.Fatalf("seed app_device %s: %v", id, err)
	}
	dev, found, err := r.devStore.GetDevice(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("GetDevice %s: found=%v err=%v", id, found, err)
	}
	r.transport.setOnline(id, true)
	if manifest != nil {
		if _, err := r.store.UpsertHello(t.Context(), id, "owner-1", manifest); err != nil {
			t.Fatalf("UpsertHello %s: %v", id, err)
		}
	}
	return dev
}

func (r *testRig) execTool(t *testing.T, toolName, argsJSON string, seq uint64) (toolbroker.ToolResult, error) {
	t.Helper()
	return r.broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      newID("req_"),
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		ToolName:       toolName,
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(argsJSON),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
		IdempotencyKey: newID("idem_"),
		EventSequence:  seq,
		Origin:         turn.OriginTerminal,
	})
}

func hasNodeCode(err error, want ErrorCode) bool {
	if err == nil {
		return false
	}
	if fault.HasCode(err, want) {
		return true
	}
	var np *toolbroker.NotPerformedError
	if errors.As(err, &np) && np.Code == string(want) {
		return true
	}
	if code, ok := fault.CodeString(err); ok && code == string(want) {
		return true
	}
	if code, ok := fault.InnerCodeString(err, string(toolbroker.ResultExecutionFailed)); ok && code == string(want) {
		return true
	}
	return strings.Contains(err.Error(), string(want))
}

func TestOptInTwiceGate(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	dev := rig.seedDevice(t, "devoptin0001", "android", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapLocationCurrent, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapCameraCapture, OSSupported: true, OSPermission: OSPermDenied},
			{ID: CapScreenSnapshot, OSSupported: false, OSPermission: OSPermUnknown},
		},
	})

	if _, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"location","device_id":"devoptin0001"}`, 1); !hasNodeCode(err, ErrorCodeCapabilityDisabled) {
		t.Fatalf("expected node_capability_disabled before owner enable, got %v", err)
	}
	if _, err := rig.execTool(t, "aura_nodes_capture", `{"kind":"photo","device_id":"devoptin0001"}`, 2); !hasNodeCode(err, ErrorCodeOSPermissionRevoked) {
		t.Fatalf("expected node_os_permission_revoked when OS denied, got %v", err)
	}
	if _, err := rig.execTool(t, "aura_nodes_capture", `{"kind":"screen","device_id":"devoptin0001"}`, 3); !hasNodeCode(err, ErrorCodeCapabilityUnsupported) {
		t.Fatalf("expected node_capability_unsupported when os_supported=false, got %v", err)
	}

	if _, err := rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapLocationCurrent, PolicyAllowed, nil, "owner-1"); err != nil {
		t.Fatalf("EnableCapabilitySync: %v", err)
	}
	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		var cmd CommandFrame
		_ = json.Unmarshal(frame.Payload, &cmd)
		go rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{
			CommandID: cmd.CommandID,
			IntentID:  cmd.IntentID,
			Status:    "succeeded",
			Data:      json.RawMessage(`{"lat":37.7,"lng":-122.4}`),
		})
		return nil
	}
	if _, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"location","device_id":"devoptin0001"}`, 4); err != nil {
		t.Fatalf("expected location read to succeed once opted-in twice, got %v", err)
	}

	if _, err := rig.store.UpdateCapabilities(t.Context(), dev.ID, []ManifestCapability{
		{ID: CapLocationCurrent, OSSupported: true, OSPermission: OSPermRevoked},
	}, nil, nil); err != nil {
		t.Fatalf("UpdateCapabilities revoke: %v", err)
	}
	if _, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"location","device_id":"devoptin0001"}`, 5); !hasNodeCode(err, ErrorCodeOSPermissionRevoked) {
		t.Fatalf("expected node_os_permission_revoked immediately on OS revocation, got %v", err)
	}

	listRes, err := rig.execTool(t, "aura_nodes_list", `{}`, 6)
	if err != nil {
		t.Fatalf("nodes.list: %v", err)
	}
	if strings.Contains(string(listRes.Output), CapLocationCurrent) {
		t.Fatalf("expected revoked capability omitted from nodes.list, got %s", string(listRes.Output))
	}

	if err := rig.store.DisableCapability(t.Context(), dev.ID, CapLocationCurrent); err != nil {
		t.Fatalf("DisableCapability: %v", err)
	}
	capRec, _, _ := rig.store.GetCapability(t.Context(), dev.ID, CapLocationCurrent)
	if capRec.OwnerEnabled {
		t.Fatalf("expected owner_enabled == false after disable")
	}
}

func TestDynamicPolicyAndRiskPrecedence(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	dev := rig.seedDevice(t, "devpol000001", "android", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		AppForeground:   false,
		Capabilities: []ManifestCapability{
			{ID: CapCameraCapture, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapLocationCurrent, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapMessagesSend, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapCalendarWrite, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapCameraCapture, PolicyAskEachTime, nil, "owner-1")
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapLocationCurrent, PolicyWhileInUse, nil, "owner-1")
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapMessagesSend, PolicyAskEachTime, nil, "owner-1")
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapCalendarWrite, PolicyAllowed, nil, "owner-1")

	if _, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"location","device_id":"devpol000001"}`, 1); !hasNodeCode(err, ErrorCodeNodeNotInUse) {
		t.Fatalf("expected node_not_in_use for backgrounded while_in_use device, got %v", err)
	}

	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		var cmd CommandFrame
		_ = json.Unmarshal(frame.Payload, &cmd)
		go rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{
			CommandID:  cmd.CommandID,
			IntentID:   cmd.IntentID,
			Status:     "succeeded",
			ArtifactID: "art_cam_1",
			Data:       json.RawMessage(`{"media_type":"image/jpeg","size_bytes":100,"sha256":"abc"}`),
		})
		return nil
	}

	rig.prompts = nil
	if _, err := rig.execTool(t, "aura_nodes_capture", `{"kind":"photo","device_id":"devpol000001"}`, 2); err != nil {
		t.Fatalf("capture with ask_each_time: %v", err)
	}
	if len(rig.prompts) != 1 || rig.prompts[0].StandingGrantAllowed || !strings.Contains(rig.prompts[0].Arguments, "camera.capture") {
		t.Fatalf("expected ask_each_time approval prompt with NoStandingGrant and preview lines, got %+v", rig.prompts)
	}

	rig.prompts = nil
	if _, err := rig.execTool(t, "aura_nodes_message_send", `{"device_id":"devpol000001","recipient":"+15551234567","text":"Exact hello text"}`, 3); err != nil {
		t.Fatalf("message.send: %v", err)
	}
	if len(rig.prompts) != 1 || !rig.prompts[0].FreshApproval || !strings.Contains(rig.prompts[0].Arguments, "+15551234567") || !strings.Contains(rig.prompts[0].Arguments, "Exact hello text") {
		t.Fatalf("expected fresh exact-display prompt for message.send, got %+v", rig.prompts)
	}

	rig.prompts = nil
	if _, err := rig.execTool(t, "aura_nodes_delete", `{"device_id":"devpol000001","kind":"calendar_event","item_id":"ev_99"}`, 4); err != nil {
		t.Fatalf("nodes.delete: %v", err)
	}
	if len(rig.prompts) != 1 || !rig.prompts[0].FreshApproval || rig.prompts[0].RiskClass != "destructive" {
		t.Fatalf("expected fresh destructive approval prompt for nodes.delete, got %+v", rig.prompts)
	}
}

func TestNodeOwnerPersonaOnly(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	dev := rig.seedDevice(t, "deviso000001", "ios", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "ios",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapHealthSummary, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapHealthSummary, PolicyAllowed, nil, "owner-1")

	cases := []struct {
		name    string
		class   principal.Class
		agentID string
		origin  turn.Origin
	}{
		{"trusted_principal", principal.ClassTrusted, "main", turn.OriginTerminal},
		{"public_principal", principal.ClassPublic, "main", turn.OriginTerminal},
		{"non_owner_persona", principal.ClassOwner, "guest-persona", turn.OriginTerminal},
		{"child_origin", principal.ClassOwner, "main", turn.OriginChild},
		{"workflow_origin", principal.ClassOwner, "main", turn.OriginWorkflow},
		{"proactive_origin", principal.ClassOwner, "main", turn.OriginProactive},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rig.broker.Execute(t.Context(), &toolbroker.ToolRequest{
				RequestID:      newID("req_"),
				TurnID:         "turn-iso",
				SessionID:      "session-1",
				PrincipalID:    "owner-1",
				PrincipalClass: tc.class,
				AgentID:        tc.agentID,
				ToolName:       "aura_nodes_sense",
				ToolVersion:    "v1",
				Arguments:      json.RawMessage(`{"kind":"health_summary","device_id":"deviso000001"}`),
				Trust:          approval.TrustOwnerInput,
				Deadline:       time.Now().Add(time.Minute),
				IdempotencyKey: newID("idem_"),
				EventSequence:  uint64(i + 1),
				Origin:         tc.origin,
			})
			if err == nil {
				t.Fatalf("expected denial for %s", tc.name)
			}
			if !fault.HasCode(err, toolbroker.ResultToolTierDenied) && !fault.HasCode(err, ErrorCodeToolTierDenied) {
				t.Fatalf("expected tool_tier_denied for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestNodeUntrustedTaintAndSecrets(t *testing.T) {
	rig := newNodesTestRig(t, []string{"SUPER_SECRET_VAULT_TOKEN_999"})
	dev := rig.seedDevice(t, "devtnt000001", "android", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapContactsSearch, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapCommandsDevice, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapContactsSearch, PolicyAllowed, nil, "owner-1")
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapCommandsDevice, PolicyAllowed, nil, "owner-1")

	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		var cmd CommandFrame
		_ = json.Unmarshal(frame.Payload, &cmd)
		data := json.RawMessage(`[{"name":"Alice"}]`)
		if cmd.Action == "clipboard_read" {
			data = json.RawMessage(`{"text":"leaked SUPER_SECRET_VAULT_TOKEN_999"}`)
		}
		go rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{
			CommandID: cmd.CommandID,
			IntentID:  cmd.IntentID,
			Status:    "succeeded",
			Data:      data,
		})
		return nil
	}

	res, err := rig.execTool(t, "aura_nodes_query", `{"kind":"contacts","device_id":"devtnt000001","query":"Alice"}`, 1)
	if err != nil {
		t.Fatalf("nodes.query contacts: %v", err)
	}
	if !res.Untrusted {
		t.Fatalf("expected contacts query result to be marked Untrusted for session taint")
	}

	_, err = rig.execTool(t, "aura_nodes_command", `{"action":"clipboard_read","device_id":"devtnt000001"}`, 2)
	if !hasNodeCode(err, ErrorCodeSecretRedacted) {
		t.Fatalf("expected node_secret_redacted for clipboard containing vault secret, got %v", err)
	}

	devSense := rig.seedDevice(t, "devsns000001", "android", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapLocationCurrent, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapHealthSummary, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	_, _ = rig.store.EnableCapabilitySync(t.Context(), devSense.ID, CapLocationCurrent, PolicyAllowed, nil, "owner-1")
	_, _ = rig.store.EnableCapabilitySync(t.Context(), devSense.ID, CapHealthSummary, PolicyAllowed, json.RawMessage(`{"metrics":["steps","sleep_hours"]}`), "owner-1")

	var sensePayload json.RawMessage
	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		var cmd CommandFrame
		_ = json.Unmarshal(frame.Payload, &cmd)
		go rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{
			CommandID: cmd.CommandID,
			IntentID:  cmd.IntentID,
			Status:    "succeeded",
			Data:      sensePayload,
		})
		return nil
	}

	sensePayload = json.RawMessage(`{"lat":37.7,"lng":-122.4,"poi_text":"External Cafe"}`)
	poiRes, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"location","device_id":"devsns000001"}`, 3)
	if err != nil {
		t.Fatalf("location with POI: %v", err)
	}
	if !poiRes.Untrusted {
		t.Fatalf("expected POI-bearing location to be marked Untrusted")
	}
	logs, err := rig.store.ListUsageLogs(t.Context(), UsageLogFilter{OwnerID: "owner-1", DeviceID: devSense.ID, Limit: 5})
	if err != nil || len(logs) == 0 || !logs[0].TaintedOutput {
		t.Fatalf("expected tainted_output=true in usage log for POI location, got %+v err=%v", logs, err)
	}

	sensePayload = json.RawMessage(`{"lat":37.7,"lng":-122.4,"owner_place":"Home"}`)
	cleanLocRes, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"location","device_id":"devsns000001"}`, 4)
	if err != nil {
		t.Fatalf("clean location: %v", err)
	}
	if cleanLocRes.Untrusted {
		t.Fatalf("expected clean coords/owner_place location not to be tainted")
	}

	sensePayload = json.RawMessage(`{"metrics":{"steps":8500,"sleep_hours":7.5,"heart_rate":72}}`)
	healthRes, err := rig.execTool(t, "aura_nodes_sense", `{"kind":"health_summary","device_id":"devsns000001"}`, 5)
	if err != nil {
		t.Fatalf("health_summary: %v", err)
	}
	if healthRes.Untrusted {
		t.Fatalf("expected numeric health_summary not to be tainted")
	}
	if strings.Contains(string(healthRes.Output), "heart_rate") || !strings.Contains(string(healthRes.Output), "steps") {
		t.Fatalf("expected health_summary filtered to configured metrics, got %s", string(healthRes.Output))
	}
}

func TestNodeCommandLeaseAndManifestDrift(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	actionsV1 := []DesktopAction{
		{
			ActionID:    "toggle_dnd",
			Summary:     "Toggle DND",
			RiskClass:   "change",
			HazardClass: HazardReversibleEnv,
			ArgsSchema:  json.RawMessage(`{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"],"additionalProperties":false}`),
		},
	}
	dev := rig.seedDevice(t, "devdsk000001", "macos", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassDesktop,
		OSPlatform:      "macos",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapCommandsDesktopAction, OSSupported: true, OSPermission: OSPermGranted},
		},
		DesktopActions: actionsV1,
	})
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapCommandsDesktopAction, PolicyAllowed, nil, "owner-1")

	var capturedCmd CommandFrame
	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		_ = json.Unmarshal(frame.Payload, &capturedCmd)
		go rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{
			CommandID: capturedCmd.CommandID,
			IntentID:  capturedCmd.IntentID,
			Status:    "succeeded",
			Data:      json.RawMessage(`{"stdout":"ok"}`),
		})
		return nil
	}

	if _, err := rig.execTool(t, "aura_nodes_command", `{"action":"desktop_action","device_id":"devdsk000001","desktop_action_id":"toggle_dnd","params":{"enabled":true}}`, 1); err != nil {
		t.Fatalf("desktop_action: %v", err)
	}
	if err := VerifyCommandLease(&capturedCmd, rig.signer.pub, rig.now.Add(time.Second)); err != nil {
		t.Fatalf("VerifyCommandLease: %v", err)
	}

	actionsV2 := []DesktopAction{
		{ActionID: "toggle_dnd", Summary: "Modified summary", RiskClass: "change", HazardClass: HazardReversibleEnv},
	}
	drifted, err := rig.store.UpdateCapabilities(t.Context(), dev.ID, []ManifestCapability{
		{ID: CapCommandsDesktopAction, OSSupported: true, OSPermission: OSPermGranted},
	}, actionsV2, nil)
	if err != nil || !drifted {
		t.Fatalf("expected manifest drift on desktop_actions edit, drifted=%v err=%v", drifted, err)
	}
	capRec, _, _ := rig.store.GetCapability(t.Context(), dev.ID, CapCommandsDesktopAction)
	if capRec.OwnerEnabled {
		t.Fatalf("expected owner_enabled reset to 0 on manifest drift")
	}
	if _, err := rig.execTool(t, "aura_nodes_command", `{"action":"desktop_action","device_id":"devdsk000001","desktop_action_id":"toggle_dnd","params":{"enabled":true}}`, 2); !hasNodeCode(err, ErrorCodeManifestDrift) {
		t.Fatalf("expected node_manifest_drift after actions change, got %v", err)
	}
}

func TestNodeOfflineAndUnknownSettlement(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	dev := rig.seedDevice(t, "devoff000001", "android", &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		AppForeground:   true,
		Capabilities: []ManifestCapability{
			{ID: CapCameraCapture, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev.ID, CapCameraCapture, PolicyAllowed, nil, "owner-1")

	rig.transport.setOnline(dev.ID, false)
	if _, err := rig.execTool(t, "aura_nodes_capture", `{"kind":"photo","device_id":"devoff000001"}`, 1); !hasNodeCode(err, ErrorCodeNodeOffline) {
		t.Fatalf("expected node_offline for offline device, got %v", err)
	}

	rig.transport.setOnline(dev.ID, true)
	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		go rig.svc.OnDeviceDisconnected(t.Context(), deviceID)
		return nil
	}
	if _, err := rig.execTool(t, "aura_nodes_capture", `{"kind":"photo","device_id":"devoff000001"}`, 2); err == nil {
		t.Fatalf("expected error on mid-flight disconnect")
	}
	unknowns, err := rig.effects.Journal().ListByState(t.Context(), effect.StateUnknown, 0)
	if err != nil || len(unknowns) != 1 {
		t.Fatalf("expected 1 unknown effect_intent, got %+v err=%v", unknowns, err)
	}
	logs, err := rig.store.ListUsageLogs(t.Context(), UsageLogFilter{OwnerID: "owner-1", DeviceID: dev.ID})
	if err != nil || len(logs) == 0 || logs[0].Status != UsageStatusUnknown || !logs[0].VisibleIndicator {
		t.Fatalf("expected usage log status=unknown with visible_indicator=true, got %+v err=%v", logs, err)
	}
}

func TestNodeMultiDeviceAndArtifactUpload(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	m := &NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassMobile,
		OSPlatform:      "android",
		AppForeground:   false,
		Capabilities: []ManifestCapability{
			{ID: CapCameraCapture, OSSupported: true, OSPermission: OSPermGranted},
		},
	}
	dev1 := rig.seedDevice(t, "devmul000001", "android", m)
	dev2 := rig.seedDevice(t, "devmul000002", "android", m)
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev1.ID, CapCameraCapture, PolicyAllowed, nil, "owner-1")
	_, _ = rig.store.EnableCapabilitySync(t.Context(), dev2.ID, CapCameraCapture, PolicyAllowed, nil, "owner-1")

	if _, err := rig.execTool(t, "aura_nodes_capture", `{"kind":"photo"}`, 1); !hasNodeCode(err, ErrorCodeNodeAmbiguous) {
		t.Fatalf("expected node_ambiguous when two online devices match, got %v", err)
	}

	if _, err := rig.svc.UploadCaptureArtifact(t.Context(), dev1, "unbound_int", "unbound_cmd", "image/jpeg", bytes.NewReader([]byte("jpg"))); !fault.HasCode(err, ErrorCodeInvalidCommandLease) {
		t.Fatalf("expected invalid_command_lease on unbound upload, got %v", err)
	}

	var uploadedArtID string
	rig.transport.onSend = func(deviceID string, frame *turn.HubFrame) error {
		if frame.Type != FrameNodeCmdV1 {
			return nil
		}
		var cmd CommandFrame
		_ = json.Unmarshal(frame.Payload, &cmd)
		go func() {
			up, err := rig.svc.UploadCaptureArtifact(t.Context(), dev2, cmd.IntentID, cmd.CommandID, "image/jpeg", bytes.NewReader([]byte("jpeg-bytes")))
			if err != nil {
				rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{CommandID: cmd.CommandID, IntentID: cmd.IntentID, Status: "failed", ErrorMessage: err.Error()})
				return
			}
			uploadedArtID = up.ArtifactID
			meta, marshalErr := json.Marshal(up)
			if marshalErr != nil {
				rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{CommandID: cmd.CommandID, IntentID: cmd.IntentID, Status: "failed", ErrorMessage: marshalErr.Error()})
				return
			}
			rig.svc.deliverCommandResult(deviceID, &CommandResultFrame{
				CommandID:  cmd.CommandID,
				IntentID:   cmd.IntentID,
				Status:     "succeeded",
				ArtifactID: up.ArtifactID,
				Data:       meta,
			})
		}()
		return nil
	}

	replyCtx, err := json.Marshal(struct {
		DeviceID string `json:"device_id"`
	}{DeviceID: dev2.ID})
	if err != nil {
		t.Fatalf("marshal reply context: %v", err)
	}
	res, err := rig.broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      newID("req_"),
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		ToolName:       "aura_nodes_capture",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"kind":"photo"}`),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
		IdempotencyKey: newID("idem_"),
		EventSequence:  2,
		Origin:         turn.OriginApp,
		ReplyContext:   replyCtx,
	})
	if err != nil {
		t.Fatalf("capture with originating device_id: %v", err)
	}
	if uploadedArtID == "" || !strings.Contains(string(res.Output), uploadedArtID) {
		t.Fatalf("expected uploaded artifact_id %q in result %s", uploadedArtID, string(res.Output))
	}
}

func TestNodeV1ForwardCompat(t *testing.T) {
	rig := newNodesTestRig(t, nil)
	dev := rig.seedDevice(t, "devfwd000001", "android", nil)

	helloPayload, err := json.Marshal(NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassWearable,
		OSPlatform:        "android",
		AppForeground:     true,
		CapabilitiesFlags: &CapabilitiesFlags{LocalSLM: true},
		Capabilities: []ManifestCapability{
			{ID: CapLocationCurrent, OSSupported: true, OSPermission: OSPermGranted, HazardClass: HazardInformational},
		},
	})
	if err != nil {
		t.Fatalf("marshal hello payload: %v", err)
	}
	if err := rig.svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHello,
		Payload: helloPayload,
	}); err != nil {
		t.Fatalf("HandleNodeFrame hello: %v", err)
	}

	node, found, err := rig.store.GetNode(t.Context(), dev.ID)
	if err != nil || !found {
		t.Fatalf("GetNode: found=%v err=%v", found, err)
	}
	if node.ProtocolVersion != ProtocolVersionV1 || node.NodeClass != NodeClassWearable || len(node.CapabilitiesSHA256) != 64 {
		t.Fatalf("unexpected node record: %+v", node)
	}
	var ef EdgeFeatures
	if err := json.Unmarshal(node.EdgeFeaturesJSON, &ef); err != nil || !ef.LocalSLM {
		t.Fatalf("expected normalized local_slm=true in edge_features_json, got %s", string(node.EdgeFeaturesJSON))
	}

	badAlg := &CommandFrame{
		ProtocolVersion:    ProtocolVersionV1,
		IntentID:           "int_1",
		CommandID:          "cmd_1",
		DeviceID:           dev.ID,
		CapabilityID:       CapLocationCurrent,
		Action:             "location",
		IssuedAt:           formatUTCNano(rig.now),
		ExpiresAt:          formatUTCNano(rig.now.Add(20 * time.Second)),
		SigAlg:             "unknown_pq_alg",
		ServerSignatureB64: "AAAA",
	}
	if err := VerifyCommandLease(badAlg, rig.signer.pub, rig.now.Add(time.Second)); !fault.HasCode(err, ErrorCodeUnsupportedSigAlg) {
		t.Fatalf("expected unsupported_sig_alg fail-closed, got %v", err)
	}

	if err := rig.svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameEdgeTriageResult,
		Payload: json.RawMessage(`{"event_id":"triage_1","summary":"advisory"}`),
	}); err != nil {
		t.Fatalf("HandleNodeFrame edge triage unwired: %v", err)
	}
	frames := rig.transport.sentFrames(dev.ID)
	foundUnavailable := false
	for _, f := range frames {
		if f.Type == FrameNodeEventAck && strings.Contains(string(f.Payload), "capability_unavailable") {
			foundUnavailable = true
		}
	}
	if !foundUnavailable {
		t.Fatalf("expected capability_unavailable ack for unwired device.edge_triage_result")
	}
}
