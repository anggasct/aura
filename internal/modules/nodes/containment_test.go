package nodes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/approval"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func setupContainmentNodeFixture(t *testing.T, deviceID, platform string) (*Store, *Service, *p1NodeTransport, ed25519.PublicKey) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		Schema(),
	)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	nowStr := now.Format(utcNanoLayout)
	expStr := now.Add(24 * time.Hour).Format(utcNanoLayout)

	_, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES (?, ?, ?, 'owner', 'Laptop', ?,
		          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]', ?, ?, ?, ?)`,
		deviceID, principal.OwnerID, principal.OwnerID, platform, sha256Hex([]byte("secret-"+deviceID)), nowStr, nowStr, expStr,
	)
	if err != nil {
		t.Fatalf("insert app_device: %v", err)
	}

	cards := durablesqlite.NewApprovalCardStore(db)
	store, err := NewStore(db, StoreOptions{ApprovalCards: cards, Clock: clock})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	transport := &p1NodeTransport{
		online: map[string]bool{deviceID: true},
	}
	svc, err := NewService(&ServiceOptions{
		Store:             store,
		Devices:           &stubDeviceLookup{id: deviceID, name: "Laptop", platform: platform},
		Transport:         transport,
		Signer:            testEd25519Signer{priv: priv},
		Clock:             clock,
		HeartbeatLeaseTTL: 45 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return store, svc, transport, pub
}

type stubDeviceLookup struct {
	id       string
	name     string
	platform string
}

func (s *stubDeviceLookup) GetDevice(_ context.Context, deviceID string) (*appdevice.Device, bool, error) {
	if deviceID != s.id {
		return nil, false, nil
	}
	return &appdevice.Device{
		ID:             s.id,
		OwnerID:        principal.OwnerID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		Name:           s.name,
		Platform:       s.platform,
		Capabilities:   []string{appdevice.CapabilityNodes, appdevice.CapabilityApprovals, appdevice.CapabilityChat},
	}, true, nil
}

func TestLegacyV1LinuxLandlockDowngradedToOpenAndOpenDispatchGated(t *testing.T) {
	store, svc, transport, _ := setupContainmentNodeFixture(t, "devlegacy001", "linux")
	dev := &appdevice.Device{
		ID:             "devlegacy001",
		OwnerID:        principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		Name:           "Laptop",
		Capabilities:   []string{appdevice.CapabilityNodes, appdevice.CapabilityApprovals},
	}

	legacyHello, err := json.Marshal(NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassDesktop,
		OSPlatform:        "linux",
		DeviceRole:        RoleExecutor,
		RemoteExecEnabled: true,
		ExecutionProfile: &ExecutionProfile{
			SandboxPosture:     SandboxPostureLinuxLandlock,
			MaxConcurrentTasks: 4,
			Workspaces: []ExecutionWorkspace{
				{Alias: "repo", Label: "Repo", RootPath: "/home/dev/repo"},
			},
		},
		Capabilities: []ManifestCapability{
			{ID: CapRemoteExec, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	if err != nil {
		t.Fatalf("Marshal hello: %v", err)
	}
	if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHello,
		Payload: legacyHello,
	}); err != nil {
		t.Fatalf("HandleNodeFrame(hello): %v", err)
	}
	if _, err := store.EnableCapabilitySync(t.Context(), "devlegacy001", CapRemoteExec, PolicyAllowed, nil, principal.OwnerID); err != nil {
		t.Fatalf("EnableCapabilitySync: %v", err)
	}
	if _, err := store.ApproveWorkspaceSync(t.Context(), "devlegacy001", "repo", principal.OwnerID); err != nil {
		t.Fatalf("ApproveWorkspaceSync: %v", err)
	}

	targets, err := svc.ListTargets(t.Context(), principal.OwnerID)
	if err != nil || len(targets) != 1 {
		t.Fatalf("ListTargets = %+v, err=%v", targets, err)
	}
	if targets[0].Containment != ContainmentOpen || targets[0].ContainmentReason != "legacy_v1_unverified" || targets[0].SandboxPosture != SandboxPostureHostOSCore {
		t.Fatalf("legacy v1 target not downgraded: %+v", targets[0])
	}

	execDef := &tools.Definition{Name: "exec", Version: "v1"}
	req := &toolbroker.ToolRequest{
		RequestID:       "req-1",
		TurnID:          "turn-1",
		SessionID:       "sess-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "main",
		ToolName:        "exec",
		ToolVersion:     "v1",
		Arguments:       json.RawMessage(`{"command":"ls"}`),
		ExecutionTarget: &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: "devlegacy001"},
	}
	decision, err := svc.RemoteExecutor().EvaluateTarget(t.Context(), req, execDef)
	if err != nil {
		t.Fatalf("EvaluateTarget: %v", err)
	}
	if decision.Containment != ContainmentOpen || !decision.RequireApproval || !decision.NoStandingGrant {
		t.Fatalf("legacy v1 open command must require approval without standing grant: %+v", decision)
	}
	joined := strings.Join(decision.PreviewLines, "\n")
	if !strings.Contains(joined, "This command can reach everything of your account on Laptop, not only your folders.") {
		t.Fatalf("approval preview missing open warning:\n%s", joined)
	}

	unconfirmed := decision
	unconfirmed.OpenContainmentAllowed = false
	if _, err := svc.RemoteExecutor().ExecuteRemote(t.Context(), req, &unconfirmed, approval.Constraints{}); err == nil {
		t.Fatal("expected unconfirmed open command to be refused before dispatch")
	}

	var dispatchedType string
	transport.onSend = func(_ string, frame *turn.HubFrame) {
		dispatchedType = frame.Type
		if frame.Type == FrameNodeExecV1 {
			var ef ExecFrame
			_ = json.Unmarshal(frame.Payload, &ef)
			svc.deliverExecResult("devlegacy001", &ExecResultFrame{
				CommandID: ef.CommandID,
				IntentID:  ef.IntentID,
				Status:    "succeeded",
				Output:    json.RawMessage(`{"stdout":"ok"}`),
			})
		}
	}
	confirmed := decision
	confirmed.OpenContainmentAllowed = true
	if _, err := svc.RemoteExecutor().ExecuteRemote(t.Context(), req, &confirmed, approval.Constraints{}); err != nil {
		t.Fatalf("confirmed legacy v1 exec failed: %v", err)
	}
	if dispatchedType != FrameNodeExecV1 {
		t.Fatalf("legacy v1 node dispatched %q, want %q", dispatchedType, FrameNodeExecV1)
	}
}

func TestV2CanaryLockedAndOpenDispatchFrameSigning(t *testing.T) {
	store, svc, transport, pub := setupContainmentNodeFixture(t, "devv2node001", "linux")
	dev := &appdevice.Device{
		ID:             "devv2node001",
		OwnerID:        principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		Name:           "Laptop",
		Capabilities:   []string{appdevice.CapabilityNodes, appdevice.CapabilityApprovals},
	}

	sendHello := func(containment, reason, checkedAt string) {
		t.Helper()
		posture := SandboxPostureHostOSCore
		if containment == ContainmentLocked {
			posture = SandboxPostureLinuxLandlock
		}
		payload, err := json.Marshal(NodeManifest{
			ProtocolVersion:   ProtocolVersionV1,
			ProtocolMajor:     ProtocolMajorV2,
			NodeClass:         NodeClassDesktop,
			OSPlatform:        "linux",
			DeviceRole:        RoleExecutor,
			RemoteExecEnabled: true,
			ExecutionProfile: &ExecutionProfile{
				SandboxPosture:     posture,
				Containment:        containment,
				ContainmentReason:  reason,
				ContainmentAt:      checkedAt,
				MaxConcurrentTasks: 4,
				Workspaces: []ExecutionWorkspace{
					{Alias: "repo", Label: "Repo", RootPath: "/home/dev/repo"},
				},
			},
			Capabilities: []ManifestCapability{
				{ID: CapRemoteExec, OSSupported: true, OSPermission: OSPermGranted},
			},
		})
		if err != nil {
			t.Fatalf("Marshal hello: %v", err)
		}
		if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
			Stream:  turn.HubStreamNode,
			Type:    FrameNodeHello,
			Payload: payload,
		}); err != nil {
			t.Fatalf("HandleNodeFrame(hello): %v", err)
		}
	}

	sendHello(ContainmentLocked, "", "2026-12-26T10:00:00Z")
	if _, err := store.EnableCapabilitySync(t.Context(), "devv2node001", CapRemoteExec, PolicyAllowed, nil, principal.OwnerID); err != nil {
		t.Fatalf("EnableCapabilitySync: %v", err)
	}
	if _, err := store.ApproveWorkspaceSync(t.Context(), "devv2node001", "repo", principal.OwnerID); err != nil {
		t.Fatalf("ApproveWorkspaceSync: %v", err)
	}

	sendHello(ContainmentLocked, "", "2026-12-27T10:00:00Z")
	ws, found, err := store.GetWorkspace(t.Context(), "devv2node001", "repo")
	if err != nil || !found || !ws.OwnerEnabled || ws.ManifestDrift {
		t.Fatalf("daily containment_at refresh must not cause manifest drift, got ws=%+v err=%v", ws, err)
	}

	var sentFrame *ExecFrame
	var sentType string
	transport.onSend = func(_ string, frame *turn.HubFrame) {
		sentType = frame.Type
		if frame.Type == FrameNodeExecV2 {
			var ef ExecFrame
			if uErr := json.Unmarshal(frame.Payload, &ef); uErr == nil {
				sentFrame = &ef
				svc.deliverExecResult("devv2node001", &ExecResultFrame{
					CommandID: ef.CommandID,
					IntentID:  ef.IntentID,
					Status:    "succeeded",
					Output:    json.RawMessage(`{"stdout":"ok"}`),
				})
			}
		}
	}

	execDef := &tools.Definition{Name: "exec", Version: "v1"}
	req := &toolbroker.ToolRequest{
		RequestID:       "req-v2-1",
		TurnID:          "turn-v2-1",
		SessionID:       "sess-v2-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "main",
		ToolName:        "exec",
		ToolVersion:     "v1",
		Arguments:       json.RawMessage(`{"command":"make test","background":true}`),
		ExecutionTarget: &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: "devv2node001"},
	}
	decision, err := svc.RemoteExecutor().EvaluateTarget(t.Context(), req, execDef)
	if err != nil {
		t.Fatalf("EvaluateTarget(locked): %v", err)
	}
	if decision.Containment != ContainmentLocked || decision.RequireApproval {
		t.Fatalf("locked node with PolicyAllowed expected locked/no-ask, got %+v", decision)
	}
	if _, err := svc.RemoteExecutor().ExecuteRemote(t.Context(), req, &decision, approval.Constraints{
		Timeout: 2 * time.Hour,
	}); err != nil {
		t.Fatalf("ExecuteRemote(locked): %v", err)
	}
	if sentType != FrameNodeExecV2 || sentFrame == nil {
		t.Fatalf("expected %s frame, got %q", FrameNodeExecV2, sentType)
	}
	if sentFrame.ProtocolVersion != ProtocolVersionV2 || sentFrame.Containment != ContainmentLocked || sentFrame.AccessMode != AccessModeFolders || !sentFrame.Background {
		t.Fatalf("unexpected v2 exec frame fields: %+v", sentFrame)
	}
	if sentFrame.TimeoutMS != int64((2*time.Hour)/time.Millisecond) {
		t.Fatalf("TimeoutMS = %d, want 2h in ms", sentFrame.TimeoutMS)
	}
	issued, _ := parseUTCNano(sentFrame.IssuedAt)
	expires, _ := parseUTCNano(sentFrame.ExpiresAt)
	if ttl := expires.Sub(issued); ttl <= 0 || ttl > MaxRemoteExecLeaseTTL {
		t.Fatalf("dispatch lease TTL = %s, want <= %s", ttl, MaxRemoteExecLeaseTTL)
	}
	payload, pErr := CanonicalExecSigningPayload(sentFrame)
	if pErr != nil || !strings.HasPrefix(string(payload), "aura-node-exec-v2\x00") {
		t.Fatalf("unexpected canonical payload: err=%v payload=%q", pErr, string(payload))
	}
	_ = pub

	transport.onSend = func(_ string, frame *turn.HubFrame) {
		var ef ExecFrame
		_ = json.Unmarshal(frame.Payload, &ef)
		svc.deliverExecResult("devv2node001", &ExecResultFrame{
			CommandID:    ef.CommandID,
			IntentID:     ef.IntentID,
			Status:       "denied",
			ErrorCode:    string(ErrorCodeContainmentUnavailable),
			ErrorMessage: "cgroup v2 missing",
		})
	}
	if _, err := svc.RemoteExecutor().ExecuteRemote(t.Context(), req, &decision, approval.Constraints{}); !fault.HasCode(err, ErrorCodeContainmentUnavailable) {
		t.Fatalf("expected containment_unavailable error when node refuses locked frame, got %v", err)
	}

	sendHello(ContainmentOpen, "cgroup_v2_missing", "2026-12-27T11:00:00Z")
	wsAfterFlip, _, err := store.GetWorkspace(t.Context(), "devv2node001", "repo")
	if err != nil {
		t.Fatalf("GetWorkspace after containment flip: %v", err)
	}
	if wsAfterFlip.OwnerEnabled || !wsAfterFlip.ManifestDrift {
		t.Fatalf("containment flip locked->open must invalidate workspace approval, got enabled=%v drift=%v", wsAfterFlip.OwnerEnabled, wsAfterFlip.ManifestDrift)
	}
}
