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
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestRemoteNodeExecutionMigrationsAndConstraints(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		Schema(),
	)

	now := time.Now().UTC().Format(utcNanoLayout)
	exp := time.Now().UTC().Add(24 * time.Hour).Format(utcNanoLayout)
	secretHash := sha256Hex([]byte("secret-remote-1"))
	_, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('devrem000001', 'owner', 'owner', 'owner', 'Work Laptop', 'linux',
		          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]', ?, ?, ?, ?)`,
		secretHash, now, now, exp,
	)
	if err != nil {
		t.Fatalf("insert app_device: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node (
			device_id, owner_id, protocol_version, node_class, os_platform, device_role,
			remote_exec_enabled, created_at, updated_at
		) VALUES ('devrem000001', 'owner', 'node.v1', 'desktop', 'linux', 'invalid_role', 1, ?, ?)`,
		now, now,
	); err == nil {
		t.Fatalf("expected invalid device_role to fail CHECK constraint")
	}

	_, err = db.ExecContext(t.Context(), `
		INSERT INTO device_node (
			device_id, owner_id, protocol_version, node_class, os_platform, device_role,
			remote_exec_enabled, created_at, updated_at
		) VALUES ('devrem000001', 'owner', 'node.v1', 'desktop', 'linux', 'executor', 1, ?, ?)`,
		now, now,
	)
	if err != nil {
		t.Fatalf("insert valid executor device_node: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (
			device_id, capability_id, os_supported, os_permission, owner_enabled,
			policy, hazard_class, updated_at
		) VALUES ('devrem000001', 'remote.browser_desktop', 1, 'granted', 0, 'allowed', 'security_critical', ?)`,
		now,
	); err == nil {
		t.Fatalf("expected remote.browser_desktop with policy=allowed to fail CHECK constraint")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_capability (
			device_id, capability_id, os_supported, os_permission, owner_enabled,
			policy, hazard_class, updated_at
		) VALUES ('devrem000001', 'remote.browser_desktop', 1, 'granted', 0, 'ask_each_time', 'security_critical', ?)`,
		now,
	); err != nil {
		t.Fatalf("insert remote.browser_desktop with ask_each_time: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_workspace (
			device_id, workspace_alias, label, root_path, read_only, sandbox_posture, updated_at
		) VALUES ('devrem000001', 'repo', 'Repo', '/tmp/repo', 0, 'invalid_posture', ?)`,
		now,
	); err == nil {
		t.Fatalf("expected invalid sandbox_posture to fail CHECK constraint")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO device_node_workspace (
			device_id, workspace_alias, label, root_path, read_only, sandbox_posture, updated_at
		) VALUES ('devrem000001', 'repo', 'Repo', '/tmp/repo', 0, 'linux_landlock', ?)`,
		now,
	); err != nil {
		t.Fatalf("insert valid device_node_workspace: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_pairing_code (
			id, secret_sha256, owner_id, created_by, requested_role, include_mesh, expires_at, created_at
		) VALUES ('code0001', ?, 'owner', 'devrem000001', 'bogus_role', 0, ?, ?)`,
		secretHash, exp, now,
	); err == nil {
		t.Fatalf("expected invalid app_pairing_code requested_role to fail CHECK constraint")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_pairing_code (
			id, secret_sha256, owner_id, created_by, requested_role, include_mesh, expires_at, created_at
		) VALUES ('code0002', ?, 'owner', 'devrem000001', 'standalone', 1, ?, ?)`,
		secretHash, exp, now,
	); err != nil {
		t.Fatalf("insert valid app_pairing_code: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_pairing_request (
			id, pairing_code_id, poll_token_sha256, device_name, platform,
			public_key_alg, public_key_b64, requested_capabilities_json,
			requested_role, mesh_enroll_json, state, expires_at, created_at
		) VALUES ('pair_1', 'code0002', ?, 'Laptop', 'linux', 'ed25519',
		          'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]',
		          'invalid_role', '{}', 'pending', ?, ?)`,
		sha256Hex([]byte("poll-1")), exp, now,
	); err == nil {
		t.Fatalf("expected invalid app_pairing_request requested_role to fail CHECK constraint")
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM app_device WHERE id = 'devrem000001'`); err != nil {
		t.Fatalf("delete app_device for cascade: %v", err)
	}
	var wsCount int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM device_node_workspace WHERE device_id = 'devrem000001'`).Scan(&wsCount); err != nil {
		t.Fatalf("count workspaces after cascade: %v", err)
	}
	if wsCount != 0 {
		t.Fatalf("expected device_node_workspace cascade delete, got %d rows", wsCount)
	}

	if err := dbsqlite.RunInTx(t.Context(), db, func(_ context.Context) error { return nil }); err != nil {
		t.Fatalf("tx check: %v", err)
	}
}

func TestWorkspaceApprovalManifestDriftLeaseSweeperAndPanicResume(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		Schema(),
	)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	nowStr := now.Format(utcNanoLayout)
	expStr := now.Add(24 * time.Hour).Format(utcNanoLayout)
	_, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json, secret_sha256,
			paired_at, last_seen_at, idle_expires_at
		) VALUES ('devexec00001', 'owner', 'owner', 'owner', 'MacBook Pro', 'macos',
		          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]', ?, ?, ?, ?)`,
		sha256Hex([]byte("secret-exec-1")), nowStr, nowStr, expStr,
	)
	if err != nil {
		t.Fatalf("insert app_device: %v", err)
	}

	cards := durablesqlite.NewApprovalCardStore(db)
	store, err := NewStore(db, StoreOptions{
		ApprovalCards: cards,
		Clock:         clock,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	var sentFrames []*turn.HubFrame
	var presenceFrames []*turn.HubFrame
	transport := &p1NodeTransport{
		online: map[string]bool{"devexec00001": true},
		onSend: func(_ string, frame *turn.HubFrame) {
			sentFrames = append(sentFrames, frame)
		},
	}
	svc, err := NewService(&ServiceOptions{
		Store:             store,
		Transport:         transport,
		Signer:            testEd25519Signer{priv: priv},
		Clock:             clock,
		HeartbeatLeaseTTL: 45 * time.Second,
		PresencePublisher: func(_ string, frame *turn.HubFrame) {
			presenceFrames = append(presenceFrames, frame)
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	dev := &appdevice.Device{
		ID:             "devexec00001",
		OwnerID:        "owner",
		PrincipalClass: string(principal.ClassOwner),
		Name:           "MacBook Pro",
		Capabilities:   []string{appdevice.CapabilityNodes, appdevice.CapabilityApprovals, appdevice.CapabilityChat},
	}

	helloPayload, err := json.Marshal(NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassDesktop,
		OSPlatform:        "macos",
		DeviceRole:        RoleExecutor,
		RemoteExecEnabled: true,
		ExecutionProfile: &ExecutionProfile{
			SandboxPosture:     SandboxPostureHostOSCore,
			MaxConcurrentTasks: 4,
			Workspaces: []ExecutionWorkspace{
				{Alias: "aura", Label: "Aura Repo", RootPath: "/Users/dev/aura", ReadOnly: false},
			},
		},
		Capabilities: []ManifestCapability{
			{ID: CapRemoteWorkspaceRead, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapRemoteExec, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	if err != nil {
		t.Fatalf("marshal hello: %v", err)
	}
	if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHello,
		Payload: helloPayload,
	}); err != nil {
		t.Fatalf("HandleNodeFrame(hello): %v", err)
	}

	ws, card, err := svc.ApproveWorkspaceAppAPI(t.Context(), dev, "devexec00001", "aura")
	if err != nil {
		t.Fatalf("ApproveWorkspaceAppAPI: %v", err)
	}
	if ws.OwnerEnabled {
		t.Fatalf("workspace must remain disabled until approval card resolves")
	}
	if !strings.HasPrefix(card.ApprovalID, WorkspaceApprovalToolPrefix) {
		t.Fatalf("expected workspace approval card prefix %q, got %q", WorkspaceApprovalToolPrefix, card.ApprovalID)
	}
	if err := store.OnResolved(t.Context(), card, "approve"); err != nil {
		t.Fatalf("OnResolved(workspace): %v", err)
	}
	approvedWS, found, err := store.GetWorkspace(t.Context(), "devexec00001", "aura")
	if err != nil || !found || !approvedWS.OwnerEnabled {
		t.Fatalf("expected approved workspace enabled, got found=%v enabled=%v err=%v", found, approvedWS.OwnerEnabled, err)
	}

	driftedHello, err := json.Marshal(NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassDesktop,
		OSPlatform:        "macos",
		DeviceRole:        RoleExecutor,
		RemoteExecEnabled: true,
		ExecutionProfile: &ExecutionProfile{
			SandboxPosture:     SandboxPostureHostOSCore,
			MaxConcurrentTasks: 4,
			Workspaces: []ExecutionWorkspace{
				{Alias: "aura", Label: "Aura Repo", RootPath: "/Users/dev/other-path", ReadOnly: false},
			},
		},
		Capabilities: []ManifestCapability{
			{ID: CapRemoteWorkspaceRead, OSSupported: true, OSPermission: OSPermGranted},
			{ID: CapRemoteExec, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	if err != nil {
		t.Fatalf("marshal drifted hello: %v", err)
	}
	if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHello,
		Payload: driftedHello,
	}); err != nil {
		t.Fatalf("HandleNodeFrame(drifted hello): %v", err)
	}
	driftedWS, _, err := store.GetWorkspace(t.Context(), "devexec00001", "aura")
	if err != nil {
		t.Fatalf("GetWorkspace after drift: %v", err)
	}
	if driftedWS.OwnerEnabled || !driftedWS.ManifestDrift {
		t.Fatalf("expected drifted workspace disabled with manifest_drift=true, got enabled=%v drift=%v", driftedWS.OwnerEnabled, driftedWS.ManifestDrift)
	}

	sentFrames = nil
	panicNode, err := svc.PanicAppAPI(t.Context(), dev, "devexec00001")
	if err != nil {
		t.Fatalf("PanicAppAPI: %v", err)
	}
	if !panicNode.PanicHalted {
		t.Fatalf("expected panic_halted=true")
	}
	var abortSeen *AbortFrame
	for _, f := range sentFrames {
		if f.Type == FrameNodeAbort {
			var af AbortFrame
			if uErr := json.Unmarshal(f.Payload, &af); uErr == nil {
				abortSeen = &af
			}
		}
	}
	if abortSeen == nil {
		t.Fatalf("expected signed node.abort frame on panic")
	}
	if err := VerifyAbortFrame(abortSeen, pub, now); err != nil {
		t.Fatalf("VerifyAbortFrame failed: %v", err)
	}

	resumedNode, err := svc.ResumeAppAPI(t.Context(), dev, "devexec00001")
	if err != nil {
		t.Fatalf("ResumeAppAPI: %v", err)
	}
	if resumedNode.PanicHalted {
		t.Fatalf("expected panic_halted=false after resume")
	}

	if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHeartbeat,
		Payload: json.RawMessage(`{"uptime_s":15,"active_tasks":0,"panic_halted":false}`),
	}); err != nil {
		t.Fatalf("HandleNodeFrame(heartbeat): %v", err)
	}
	presenceFrames = nil
	now = now.Add(46 * time.Second)
	expired := svc.SweepExpiredLeases(t.Context())
	if expired != 1 {
		t.Fatalf("expected 1 expired lease, got %d", expired)
	}
	nodeAfterSweep, _, err := store.GetNode(t.Context(), "devexec00001")
	if err != nil {
		t.Fatalf("GetNode after sweep: %v", err)
	}
	if nodeAfterSweep.Online {
		t.Fatalf("expected node offline after heartbeat lease expiry")
	}
	if len(presenceFrames) == 0 || presenceFrames[len(presenceFrames)-1].Type != FrameNodePresenceChanged {
		t.Fatalf("expected node.presence.changed broadcast on lease expiry")
	}

	if err := store.SeedPairedNode(t.Context(), "devcomp00001", "owner", "ios", RoleCompanion, ""); err != nil {
		_, _ = db.ExecContext(t.Context(), `
			INSERT INTO app_device (
				id, owner_id, principal_id, principal_class, name, platform,
				public_key_alg, public_key_b64, capabilities_json, secret_sha256,
				paired_at, last_seen_at, idle_expires_at
			) VALUES ('devcomp00001', 'owner', 'owner', 'owner', 'Phone', 'ios',
			          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]', ?, ?, ?, ?)`,
			sha256Hex([]byte("secret-comp-1")), nowStr, nowStr, expStr,
		)
		if err := store.SeedPairedNode(t.Context(), "devcomp00001", "owner", "ios", RoleCompanion, ""); err != nil {
			t.Fatalf("SeedPairedNode(companion): %v", err)
		}
	}
	if _, err := store.UpsertHello(t.Context(), "devcomp00001", "owner", &NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassMobile,
		OSPlatform:        "ios",
		DeviceRole:        RoleStandalone,
		RemoteExecEnabled: true,
		MeshNodeID:        "mesh_spoof",
	}); !fault.HasCode(err, ErrorCodeToolTierDenied) {
		t.Fatalf("expected companion role escalation over node.hello to fail with tool_tier_denied, got %v", err)
	}
	if _, err := store.UpsertHello(t.Context(), "devcomp00001", "owner", &NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassMobile,
		OSPlatform:        "ios",
		DeviceRole:        RoleCompanion,
		RemoteExecEnabled: true,
	}); !fault.HasCode(err, ErrorCodeToolTierDenied) {
		t.Fatalf("expected companion remote_exec_enabled=true to fail with tool_tier_denied, got %v", err)
	}

	_, pendingCard, err := svc.ApproveWorkspaceAppAPI(t.Context(), dev, "devexec00001", "aura")
	if err != nil {
		t.Fatalf("ApproveWorkspaceAppAPI(toctou): %v", err)
	}
	mutatedHello, err := json.Marshal(NodeManifest{
		ProtocolVersion:   ProtocolVersionV1,
		NodeClass:         NodeClassDesktop,
		OSPlatform:        "macos",
		DeviceRole:        RoleExecutor,
		RemoteExecEnabled: true,
		ExecutionProfile: &ExecutionProfile{
			SandboxPosture:     SandboxPostureHostOSCore,
			MaxConcurrentTasks: 4,
			Workspaces: []ExecutionWorkspace{
				{Alias: "aura", Label: "Aura Repo", RootPath: "/Users/dev/mutated-path", ReadOnly: false},
			},
		},
		Capabilities: []ManifestCapability{
			{ID: CapRemoteWorkspaceRead, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	if err != nil {
		t.Fatalf("marshal mutated hello: %v", err)
	}
	if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHello,
		Payload: mutatedHello,
	}); err != nil {
		t.Fatalf("HandleNodeFrame(mutated hello): %v", err)
	}
	if err := store.OnResolved(t.Context(), pendingCard, "approve"); !fault.HasCode(err, ErrorCodeManifestDrift) {
		t.Fatalf("expected TOCTOU workspace approval to fail with node_manifest_drift, got %v", err)
	}
	afterDriftWS, found, err := store.GetWorkspace(t.Context(), "devexec00001", "aura")
	if err != nil || !found {
		t.Fatalf("GetWorkspace after drift settlement: found=%v err=%v", found, err)
	}
	if afterDriftWS.ApprovalTokenID != "" || afterDriftWS.OwnerEnabled {
		t.Fatalf("expected drifted workspace approval_token_id cleared and owner_enabled=false after commit, got token=%q enabled=%v", afterDriftWS.ApprovalTokenID, afterDriftWS.OwnerEnabled)
	}
}

func TestResolveTargetDeviceSkipsPanicHaltedNodesAndHelloSyncsHaltState(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		Schema(),
	)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	nowStr := now.Format(utcNanoLayout)
	expStr := now.Add(24 * time.Hour).Format(utcNanoLayout)

	for _, id := range []string{"devhalted001", "devhealthy01"} {
		_, err := db.ExecContext(t.Context(), `
			INSERT INTO app_device (
				id, owner_id, principal_id, principal_class, name, platform,
				public_key_alg, public_key_b64, capabilities_json, secret_sha256,
				paired_at, last_seen_at, idle_expires_at
			) VALUES (?, 'owner', 'owner', 'owner', ?, 'linux',
			          'ed25519', 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=', '["nodes"]', ?, ?, ?, ?)`,
			id, id, sha256Hex([]byte("secret-"+id)), nowStr, nowStr, expStr,
		)
		if err != nil {
			t.Fatalf("insert app_device %s: %v", id, err)
		}
	}

	cards := durablesqlite.NewApprovalCardStore(db)
	store, err := NewStore(db, StoreOptions{ApprovalCards: cards, Clock: clock})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	var sentFrames []*turn.HubFrame
	transport := &p1NodeTransport{
		online: map[string]bool{"devhalted001": true, "devhealthy01": true},
		onSend: func(_ string, frame *turn.HubFrame) {
			sentFrames = append(sentFrames, frame)
		},
	}
	svc, err := NewService(&ServiceOptions{
		Store:             store,
		Transport:         transport,
		Signer:            testEd25519Signer{priv: priv},
		Clock:             clock,
		HeartbeatLeaseTTL: 45 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	helloPayload, err := json.Marshal(NodeManifest{
		ProtocolVersion: ProtocolVersionV1,
		NodeClass:       NodeClassDesktop,
		OSPlatform:      "linux",
		DeviceRole:      RoleExecutor,
		Capabilities: []ManifestCapability{
			{ID: CapCameraCapture, OSSupported: true, OSPermission: OSPermGranted},
		},
	})
	if err != nil {
		t.Fatalf("marshal hello: %v", err)
	}
	for _, id := range []string{"devhalted001", "devhealthy01"} {
		dev := &appdevice.Device{
			ID:             id,
			OwnerID:        "owner",
			PrincipalClass: string(principal.ClassOwner),
			Capabilities:   []string{appdevice.CapabilityNodes, appdevice.CapabilityApprovals},
		}
		if err := svc.HandleNodeFrame(t.Context(), dev, &turn.HubFrame{
			Stream:  turn.HubStreamNode,
			Type:    FrameNodeHello,
			Payload: helloPayload,
		}); err != nil {
			t.Fatalf("hello %s: %v", id, err)
		}
		if _, err := store.RecordHeartbeat(t.Context(), id, 45*time.Second); err != nil {
			t.Fatalf("heartbeat %s: %v", id, err)
		}
		_, card, err := svc.EnableCapabilityAppAPI(t.Context(), dev, id, CapCameraCapture, PolicyAllowed, nil)
		if err != nil {
			t.Fatalf("EnableCapabilityAppAPI %s: %v", id, err)
		}
		if err := store.OnResolved(t.Context(), card, "approve"); err != nil {
			t.Fatalf("OnResolved %s: %v", id, err)
		}
	}

	if _, err := svc.PanicDevice(t.Context(), "owner", "devhalted001"); err != nil {
		t.Fatalf("PanicDevice(devhalted001): %v", err)
	}
	resolved, err := svc.ResolveTargetDevice(t.Context(), "owner", CapCameraCapture, "", "", "")
	if err != nil {
		t.Fatalf("ResolveTargetDevice with one halted and one healthy: %v", err)
	}
	if resolved.Node.DeviceID != "devhealthy01" {
		t.Fatalf("ResolveTargetDevice picked %q, want devhealthy01", resolved.Node.DeviceID)
	}

	if _, err := svc.PanicDevice(t.Context(), "owner", "devhealthy01"); err != nil {
		t.Fatalf("PanicDevice(devhealthy01): %v", err)
	}
	if _, err := svc.ResolveTargetDevice(t.Context(), "owner", CapCameraCapture, "", "", ""); !fault.HasCode(err, ErrorCodeNodeHalted) {
		t.Fatalf("ResolveTargetDevice when all enabled devices halted = %v, want %s", err, ErrorCodeNodeHalted)
	}

	transport.online["devhalted001"] = false
	if _, err := svc.ResumeDevice(t.Context(), "owner", "devhalted001"); err != nil {
		t.Fatalf("offline ResumeDevice: %v", err)
	}
	sentFrames = nil
	transport.online["devhalted001"] = true
	if err := svc.HandleNodeFrame(t.Context(), &appdevice.Device{
		ID:             "devhalted001",
		OwnerID:        "owner",
		PrincipalClass: string(principal.ClassOwner),
		Capabilities:   []string{appdevice.CapabilityNodes},
	}, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeHello,
		Payload: helloPayload,
	}); err != nil {
		t.Fatalf("reconnect hello: %v", err)
	}
	var sawPolicy bool
	for _, f := range sentFrames {
		if f.Type == FrameNodePolicyUpdated {
			var pf PolicyUpdatedFrame
			if err := json.Unmarshal(f.Payload, &pf); err != nil {
				t.Fatalf("unmarshal PolicyUpdatedFrame: %v", err)
			}
			if pf.PanicHalted {
				t.Fatalf("expected reconnect PolicyUpdatedFrame.PanicHalted=false after offline resume")
			}
			sawPolicy = true
		}
	}
	if !sawPolicy {
		t.Fatal("expected node.policy.updated frame on reconnect hello")
	}
}

type p1NodeTransport struct {
	online map[string]bool
	onSend func(deviceID string, frame *turn.HubFrame)
}

func (t *p1NodeTransport) SendToDevice(_ context.Context, deviceID string, frame *turn.HubFrame) error {
	if t.onSend != nil {
		t.onSend(deviceID, frame)
	}
	return nil
}

func (t *p1NodeTransport) IsDeviceOnline(deviceID string) bool {
	return t.online[deviceID]
}

type testEd25519Signer struct {
	priv ed25519.PrivateKey
}

func (s testEd25519Signer) Sign(payload []byte) []byte {
	return ed25519.Sign(s.priv, payload)
}
