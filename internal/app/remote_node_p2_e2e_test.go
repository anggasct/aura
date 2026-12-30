package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/nodeclient"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/server"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type stubRemoteTransport struct {
	mu          sync.Mutex
	online      map[string]bool
	runners     map[string]*nodeclient.Runner
	svc         *nodes.Service
	dropOnSend  map[string]bool
	dispatchedN atomic.Int32
}

func (t *stubRemoteTransport) IsDeviceOnline(deviceID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.online[deviceID]
}

func (t *stubRemoteTransport) SendToDevice(ctx context.Context, deviceID string, frame *turn.HubFrame) error {
	t.mu.Lock()
	isOnline := t.online[deviceID]
	runner := t.runners[deviceID]
	drop := t.dropOnSend[deviceID]
	svc := t.svc
	t.mu.Unlock()
	if !isOnline {
		return errors.New("device offline")
	}
	if frame.Type == nodes.FrameNodeExecV1 || frame.Type == nodes.FrameNodeExecV2 {
		t.dispatchedN.Add(1)
		if drop {
			bgCtx := context.WithoutCancel(ctx)
			go func(c context.Context) {
				time.Sleep(20 * time.Millisecond)
				t.mu.Lock()
				t.online[deviceID] = false
				t.mu.Unlock()
				svc.OnDeviceDisconnected(c, deviceID)
			}(bgCtx)
			return nil
		}
		if runner != nil && svc != nil {
			var ef nodeclient.ExecFrame
			if err := json.Unmarshal(frame.Payload, &ef); err != nil {
				return err
			}
			bgCtx := context.WithoutCancel(ctx)
			go func(c context.Context) {
				res := runner.HandleExec(ctx, &ef, nil)
				raw, mErr := json.Marshal(res)
				if mErr != nil {
					return
				}
				_ = svc.HandleNodeFrame(c, &appdevice.Device{
					ID:      deviceID,
					OwnerID: principal.OwnerID,
				}, &turn.HubFrame{
					Stream:  turn.HubStreamNode,
					Type:    nodes.FrameNodeExecResult,
					Payload: raw,
				})
			}(bgCtx)
		}
	}
	return nil
}

type stubPersonaAudience struct {
	nonOwner map[string]bool
}

func (s *stubPersonaAudience) IsOwnerAudience(personaID string) bool {
	return !s.nonOwner[personaID]
}

type stubTurnSubmitter struct {
	mu      sync.Mutex
	lastReq *turn.TurnRequest
}

func (s *stubTurnSubmitter) Submit(_ context.Context, req *turn.TurnRequest) (appchannel.SubmitResult, error) {
	s.mu.Lock()
	cp := *req
	cp.ExecutionTarget = req.ExecutionTarget.Clone()
	s.lastReq = &cp
	s.mu.Unlock()
	return appchannel.SubmitResult{TurnID: req.TurnID}, nil
}

func (s *stubTurnSubmitter) Cancel(_ context.Context, _ string) (bool, error) { return false, nil }
func (s *stubTurnSubmitter) HasActiveTurn(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func setupPairedRemoteNode(
	t *testing.T,
	appStore *appdevice.Store,
	nodesSvc *nodes.Service,
	transport *stubRemoteTransport,
	identity *appdevice.ServerIdentity,
	name string,
	wsDir string,
	extraWS []nodeclient.WorkspaceConfig,
	caps []string,
	approveCaps bool,
	approveWorkspaces bool,
) (string, *nodeclient.Runner) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	code, _, err := appStore.CreatePairingCodeWithOptions(t.Context(), principal.OwnerID, "cli", appdevice.RoleExecutor, false)
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	redeem, err := appStore.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             code,
		DeviceName:            name,
		Platform:              appdevice.PlatformLinux,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityNodes},
		RequestedRole:         appdevice.RoleExecutor,
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if err := appStore.OnResolved(t.Context(), redeem.ApprovalCard, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("OnResolved: %v", err)
	}
	claimed, err := appStore.ClaimPairingStatus(t.Context(), redeem.Request.ID, redeem.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}
	deviceID := claimed.DeviceID

	workspaces := []nodeclient.WorkspaceConfig{{Alias: "repo", Label: "Repo", Path: wsDir}}
	workspaces = append(workspaces, extraWS...)
	nodeCfg := &nodeclient.NodeConfig{
		Role:              appdevice.RoleExecutor,
		RemoteExecEnabled: true,
		Capabilities:      caps,
		Workspaces:        workspaces,
	}
	runner := &nodeclient.Runner{
		Creds: &nodeclient.Credentials{
			DeviceID:        deviceID,
			ServerPubKeyB64: identity.PublicKeyBase64(),
			Role:            appdevice.RoleExecutor,
		},
		Config: nodeCfg,
		Replay: nodeclient.NewReplayCache(),
	}

	manifestCaps := make([]nodes.ManifestCapability, 0, len(caps))
	for _, c := range caps {
		manifestCaps = append(manifestCaps, nodes.ManifestCapability{
			ID:           c,
			OSSupported:  true,
			OSPermission: nodes.OSPermGranted,
		})
	}
	execWS := make([]nodes.ExecutionWorkspace, 0, len(workspaces))
	for _, w := range workspaces {
		execWS = append(execWS, nodes.ExecutionWorkspace{
			Alias:    w.Alias,
			Label:    w.Label,
			RootPath: w.Path,
			ReadOnly: w.ReadOnly,
		})
	}
	rep := nodeclient.RunContainmentCanary(t.Context())
	helloPayload, err := json.Marshal(nodes.NodeManifest{
		ProtocolVersion:   nodes.ProtocolVersionV1,
		ProtocolMajor:     nodes.ProtocolMajorV2,
		NodeClass:         nodes.NodeClassDesktop,
		OSPlatform:        "linux",
		DeviceRole:        nodes.RoleExecutor,
		RemoteExecEnabled: true,
		ExecutionProfile: &nodes.ExecutionProfile{
			SandboxPosture:     rep.SandboxPosture,
			Containment:        rep.Containment,
			ContainmentReason:  rep.Reason,
			ContainmentAt:      rep.CheckedAt,
			MaxConcurrentTasks: 4,
			Workspaces:         execWS,
		},
		Capabilities: manifestCaps,
	})
	if err != nil {
		t.Fatalf("Marshal hello: %v", err)
	}
	devRec, _, _ := appStore.GetDevice(t.Context(), deviceID)
	if err := nodesSvc.HandleNodeFrame(t.Context(), devRec, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    nodes.FrameNodeHello,
		Payload: helloPayload,
	}); err != nil {
		t.Fatalf("HandleNodeFrame(hello): %v", err)
	}
	if err := nodesSvc.HandleNodeFrame(t.Context(), devRec, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    nodes.FrameNodeHeartbeat,
		Payload: json.RawMessage(`{"uptime_s":1,"active_tasks":0}`),
	}); err != nil {
		t.Fatalf("HandleNodeFrame(heartbeat): %v", err)
	}

	if approveCaps {
		for _, c := range caps {
			policy := nodes.PolicyAllowed
			if c == nodes.CapRemoteBrowserDesktop {
				policy = nodes.PolicyAskEachTime
			}
			_, card, err := nodesSvc.Store().CreateEnableRequest(t.Context(), deviceID, c, policy, nil, principal.OwnerID)
			if err != nil {
				t.Fatalf("CreateEnableRequest(%s): %v", c, err)
			}
			if err := nodesSvc.Store().OnResolved(t.Context(), card, durable.ApprovalDecisionApproved); err != nil {
				t.Fatalf("approve cap %s: %v", c, err)
			}
		}
	}
	if approveWorkspaces {
		for _, w := range workspaces {
			_, card, err := nodesSvc.Store().CreateWorkspaceApprovalRequest(t.Context(), deviceID, w.Alias, principal.OwnerID)
			if err != nil {
				t.Fatalf("CreateWorkspaceApprovalRequest(%s): %v", w.Alias, err)
			}
			if err := nodesSvc.Store().OnResolved(t.Context(), card, durable.ApprovalDecisionApproved); err != nil {
				t.Fatalf("approve ws %s: %v", w.Alias, err)
			}
		}
	}

	transport.mu.Lock()
	transport.online[deviceID] = true
	transport.runners[deviceID] = runner
	transport.mu.Unlock()
	return deviceID, runner
}

func TestToolBrokerRemoteTargetRoutingFailClosed(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		workspace.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		nodes.Schema(),
	)
	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
	})
	nodesStore, err := nodes.NewStore(db, nodes.StoreOptions{ApprovalCards: cards})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	transport := &stubRemoteTransport{
		online:     map[string]bool{},
		runners:    map[string]*nodeclient.Runner{},
		dropOnSend: map[string]bool{},
	}
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{
		Store:           nodesStore,
		Devices:         appStore,
		Transport:       transport,
		Signer:          identity,
		PersonaAudience: &stubPersonaAudience{nonOwner: map[string]bool{"guest_persona": true}},
	})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	transport.svc = nodesSvc

	remoteWS := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteWS, "note.txt"), []byte("from-remote-laptop"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	deviceID, _ := setupPairedRemoteNode(
		t, appStore, nodesSvc, transport, identity, "MacBook Pro", remoteWS, nil,
		[]string{nodes.CapRemoteWorkspaceRead, nodes.CapRemoteWorkspaceWrite, nodes.CapRemoteExec},
		true, true,
	)

	var stationToolCalls atomic.Int32
	var stationBrainCalls atomic.Int32
	broker, err := toolbroker.New(&toolbroker.Options{
		RemoteExecutor: nodesSvc.RemoteExecutor(),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerTool := func(name, opID string, stationCounter *atomic.Int32) {
		def := &tools.Definition{
			Name:      name,
			Version:   "v1",
			Operation: opID,
			Schema:    json.RawMessage(`{"type":"object"}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}
		if opID != "" {
			def.Risk = tools.RiskRead
			def.OptIn = true
			def.OwnerOptIn = true
		}
		if err := broker.RegisterTool(def, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
			stationCounter.Add(1)
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"source":"station"}`)}, nil
		}, &approval.Rule{ToolName: name, ToolVersion: "v1", RequiresApproval: false, AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput}}); err != nil {
			t.Fatalf("RegisterTool(%s): %v", name, err)
		}
	}
	registerTool("read_file", "", &stationToolCalls)
	registerTool("edit_file", "", &stationToolCalls)
	registerTool("aura_desktop_screenshot", "desktop.screenshot", &stationToolCalls)
	registerTool("memory_recall", "", &stationBrainCalls)

	res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-1",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		ToolName:       "read_file",
		ToolVersion:    "v1",
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"path":"note.txt"}`),
		ExecutionTarget: &turn.ExecutionTarget{
			Mode:     turn.ExecutionTargetModeNode,
			DeviceID: deviceID,
		},
	})
	if err != nil {
		t.Fatalf("remote read_file failed: %v", err)
	}
	if !strings.Contains(string(res.Output), "from-remote-laptop") {
		t.Fatalf("expected remote file content, got %s", string(res.Output))
	}
	if stationToolCalls.Load() != 0 {
		t.Fatalf("station local adapter was called %d times, want 0", stationToolCalls.Load())
	}

	brainRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-brain",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		ToolName:       "memory_recall",
		ToolVersion:    "v1",
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
		ExecutionTarget: &turn.ExecutionTarget{
			Mode:     turn.ExecutionTargetModeNode,
			DeviceID: deviceID,
		},
	})
	if err != nil || !strings.Contains(string(brainRes.Output), "station") || stationBrainCalls.Load() != 1 {
		t.Fatalf("station-brain tool must run on Station, err=%v out=%s calls=%d", err, string(brainRes.Output), stationBrainCalls.Load())
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:       "req-nonowner",
		TurnID:          "turn-1",
		SessionID:       "sess-1",
		PrincipalID:     "trusted-user",
		PrincipalClass:  principal.ClassTrusted,
		AgentID:         "main",
		ToolName:        "read_file",
		ToolVersion:     "v1",
		Trust:           approval.TrustOwnerInput,
		Arguments:       json.RawMessage(`{"path":"note.txt"}`),
		ExecutionTarget: &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	}); err == nil {
		t.Fatal("non-owner principal expected tool_tier_denied, got nil")
	} else if code, _ := fault.CodeString(err); code != "tool_tier_denied" {
		t.Fatalf("non-owner principal expected tool_tier_denied, got %q (%v)", code, err)
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:       "req-nonowner-persona",
		TurnID:          "turn-1",
		SessionID:       "sess-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "guest_persona",
		ToolName:        "read_file",
		ToolVersion:     "v1",
		Trust:           approval.TrustOwnerInput,
		Arguments:       json.RawMessage(`{"path":"note.txt"}`),
		ExecutionTarget: &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	}); err == nil || !fault.HasCode(err, nodes.ErrorCodeToolTierDenied) {
		t.Fatalf("non-owner persona expected tool_tier_denied, got %v", err)
	}

	transport.mu.Lock()
	transport.online[deviceID] = false
	transport.mu.Unlock()
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:       "req-offline",
		TurnID:          "turn-1",
		SessionID:       "sess-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "main",
		ToolName:        "read_file",
		ToolVersion:     "v1",
		Trust:           approval.TrustOwnerInput,
		Arguments:       json.RawMessage(`{"path":"note.txt"}`),
		ExecutionTarget: &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	}); err == nil || !fault.HasCode(err, nodes.ErrorCodeRemoteNodeOffline) {
		t.Fatalf("offline node expected remote_node_offline, got %v", err)
	}
	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:       "req-offline-desktop",
		TurnID:          "turn-1",
		SessionID:       "sess-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		Origin:          turn.OriginApp,
		AgentID:         "main",
		ToolName:        "aura_desktop_screenshot",
		ToolVersion:     "v1",
		Trust:           approval.TrustOwnerInput,
		Arguments:       json.RawMessage(`{}`),
		ExecutionTarget: &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	}); err == nil || !fault.HasCode(err, nodes.ErrorCodeRemoteNodeOffline) {
		t.Fatalf("offline node aura_desktop_screenshot expected remote_node_offline, got %v", err)
	}
	if stationToolCalls.Load() != 0 {
		t.Fatalf("offline node must NEVER fall back to Station, got %d station calls", stationToolCalls.Load())
	}

	ts := turnstore.NewTurnStore(db)
	sessSvc := turnstore.NewSessionService(db)
	ownerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	ownerCode, _, _ := appStore.CreatePairingCode(t.Context(), principal.OwnerID, "cli")
	ownerRedeem, _ := appStore.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             ownerCode,
		DeviceName:            "Phone",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(ownerPub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	_ = appStore.OnResolved(t.Context(), ownerRedeem.ApprovalCard, durable.ApprovalDecisionApproved)
	ownerClaimed, _ := appStore.ClaimPairingStatus(t.Context(), ownerRedeem.Request.ID, ownerRedeem.PollToken)

	projectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{DB: db})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}
	nodeProj, err := projectStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Remote Repo",
		Folders: []workspace.AddProjectFolderInput{
			{
				Alias:          "repo",
				Location:       workspace.FolderLocationNode,
				DeviceID:       deviceID,
				WorkspaceAlias: "repo",
				IsPrimary:      true,
				OwnerApproved:  true,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	submitter := &stubTurnSubmitter{}
	appCfg := appchannel.Default()
	appCfg.Enabled = true
	appCfg.PublicBaseURL = "https://aura.station.test"
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &appCfg,
		Identity: identity,
		Store:    appStore,
		Sessions: &appSessionStoreAdapter{db: db, ss: sessSvc, ts: ts},
		Turns:    submitter,
		Nodes:    newAppNodeServiceAdapter(nodesSvc),
		Projects: projectStore,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	sessID := "app-sess-1"
	if err := sessSvc.Create(t.Context(), &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	patchBody, err := json.Marshal(map[string]any{
		"project_id": nodeProj.ID,
	})
	if err != nil {
		t.Fatalf("Marshal patch: %v", err)
	}
	patchReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPatch, srv.URL+"/v1/app/sessions/"+sessID, bytes.NewReader(patchBody))
	patchReq.Header.Set("Authorization", "Bearer "+ownerClaimed.Credential)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := srv.Client().Do(patchReq)
	if err != nil {
		t.Fatalf("PATCH session: %v", err)
	}
	_ = patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH session status = %d, want 200", patchResp.StatusCode)
	}

	msgReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/sessions/"+sessID+"/messages", bytes.NewReader([]byte(`{"text":"read note"}`)))
	msgReq.Header.Set("Authorization", "Bearer "+ownerClaimed.Credential)
	msgReq.Header.Set("Content-Type", "application/json")
	msgResp, err := srv.Client().Do(msgReq)
	if err != nil {
		t.Fatalf("POST message offline: %v", err)
	}
	var offlineBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		DeviceID         string `json:"device_id"`
		CanSwitchProject bool   `json:"can_switch_project"`
	}
	_ = json.NewDecoder(msgResp.Body).Decode(&offlineBody)
	_ = msgResp.Body.Close()
	if msgResp.StatusCode != http.StatusConflict || offlineBody.Error.Code != "remote_node_offline" || !offlineBody.CanSwitchProject {
		t.Fatalf("expected 409 remote_node_offline with can_switch_project, got status=%d body=%+v", msgResp.StatusCode, offlineBody)
	}

	transport.mu.Lock()
	transport.online[deviceID] = true
	transport.mu.Unlock()
	if _, err := nodesSvc.PanicDevice(t.Context(), principal.OwnerID, deviceID); err != nil {
		t.Fatalf("PanicDevice: %v", err)
	}
	msgReq2, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/sessions/"+sessID+"/messages", bytes.NewReader([]byte(`{"text":"read note"}`)))
	msgReq2.Header.Set("Authorization", "Bearer "+ownerClaimed.Credential)
	msgReq2.Header.Set("Content-Type", "application/json")
	msgResp2, err := srv.Client().Do(msgReq2)
	if err != nil {
		t.Fatalf("POST message halted: %v", err)
	}
	var haltedBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		CanSwitchProject bool `json:"can_switch_project"`
	}
	_ = json.NewDecoder(msgResp2.Body).Decode(&haltedBody)
	_ = msgResp2.Body.Close()
	if msgResp2.StatusCode != http.StatusConflict || haltedBody.Error.Code != "remote_node_halted" || !haltedBody.CanSwitchProject {
		t.Fatalf("expected 409 remote_node_halted, got status=%d body=%+v", msgResp2.StatusCode, haltedBody)
	}

	t.Run("standalone embedded tunnel enforces mesh standby fencing", func(t *testing.T) {
		nodeCfg := &nodeclient.NodeConfig{Role: appdevice.RoleStandalone, RemoteExecEnabled: true}
		creds := &nodeclient.Credentials{ServerURL: "https://station.example", BearerToken: "tok"}

		primaryCfg := &config.Config{Mesh: mesh.Config{Enabled: true, Role: mesh.RolePrimary}}
		if _, _, err := buildStandaloneNodeRunner(primaryCfg, nodeCfg, creds); err == nil {
			t.Fatal("expected standalone embedded tunnel to fail closed when mesh.role=primary")
		}
		unsetRoleCfg := &config.Config{Mesh: mesh.Config{Enabled: true, Role: ""}}
		if _, _, err := buildStandaloneNodeRunner(unsetRoleCfg, nodeCfg, creds); err == nil {
			t.Fatal("expected standalone embedded tunnel to fail closed when mesh.role is unset")
		}
		standbyCfg := &config.Config{Mesh: mesh.Config{Enabled: true, Role: mesh.RoleStandby}}
		runner, ok, err := buildStandaloneNodeRunner(standbyCfg, nodeCfg, creds)
		if err != nil || !ok || runner == nil {
			t.Fatalf("expected standalone embedded runner with mesh.role=standby, got runner=%v ok=%v err=%v", runner, ok, err)
		}
	})
}

func TestRemoteExecutionApprovalsUnknownAndSecrets(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		nodes.Schema(),
		effect.Schema(),
	)
	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	appStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Identity: identity, ApprovalCards: cards})
	nodesStore, err := nodes.NewStore(db, nodes.StoreOptions{ApprovalCards: cards})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	transport := &stubRemoteTransport{
		online:     map[string]bool{},
		runners:    map[string]*nodeclient.Runner{},
		dropOnSend: map[string]bool{},
	}
	vaultSecret := "SUPER_SECRET_VAULT_TOKEN_999"
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{
		Store:     nodesStore,
		Devices:   appStore,
		Transport: transport,
		Signer:    identity,
		Secrets:   func() []string { return []string{vaultSecret} },
	})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	transport.svc = nodesSvc

	wsA := t.TempDir()
	wsB := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsA, "secret.txt"), []byte("vault="+vaultSecret+" gh=ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	nodeA, _ := setupPairedRemoteNode(t, appStore, nodesSvc, transport, identity, "Laptop Alpha", wsA, nil,
		[]string{nodes.CapRemoteWorkspaceRead, nodes.CapRemoteWorkspaceWrite, nodes.CapRemoteExec}, true, true)
	nodeB, _ := setupPairedRemoteNode(t, appStore, nodesSvc, transport, identity, "Workstation Beta", wsB, nil,
		[]string{nodes.CapRemoteWorkspaceRead, nodes.CapRemoteWorkspaceWrite, nodes.CapRemoteExec}, true, true)

	sessSvc := turnstore.NewSessionService(db)
	for _, sid := range []string{"sess-a", "sess-replay", "sess-secret", "sess-disc"} {
		if err := sessSvc.Create(t.Context(), &turn.Session{
			ID:        sid,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Origin:    string(turn.OriginApp),
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("Create session %s: %v", sid, err)
		}
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	var capturedPrompt *toolbroker.ApprovalPrompt
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:        effExec,
		Secrets:        []string{vaultSecret},
		RemoteExecutor: nodesSvc.RemoteExecutor(),
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			cp := *prompt
			capturedPrompt = &cp
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	writeDef := &tools.Definition{
		Name:      "write_file",
		Version:   "v1",
		Effectful: true,
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterTool(writeDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"source":"station"}`)}, nil
	}, &approval.Rule{ToolName: "write_file", ToolVersion: "v1", RequiresApproval: true, AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput}}); err != nil {
		t.Fatalf("RegisterTool(write_file): %v", err)
	}
	readDef := &tools.Definition{
		Name:      "read_file",
		Version:   "v1",
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterTool(readDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"source":"station"}`)}, nil
	}, &approval.Rule{ToolName: "read_file", ToolVersion: "v1", RequiresApproval: false, AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput}}); err != nil {
		t.Fatalf("RegisterTool(read_file): %v", err)
	}
	execDef := &tools.Definition{
		Name:      "exec",
		Version:   "v1",
		Effectful: true,
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterTool(execDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"source":"station"}`)}, nil
	}, &approval.Rule{ToolName: "exec", ToolVersion: "v1", RequiresApproval: false, AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput}}); err != nil {
		t.Fatalf("RegisterTool(exec): %v", err)
	}

	t.Run("approval prompt displays target identity and Node A grant cannot replay on Node B or Station", func(t *testing.T) {
		_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:             "req-write-a",
			TurnID:                "turn-a",
			SessionID:             "sess-a",
			PrincipalID:           principal.OwnerID,
			PrincipalClass:        principal.ClassOwner,
			AgentID:               "main",
			ToolName:              "write_file",
			ToolVersion:           "v1",
			Trust:                 approval.TrustOwnerInput,
			Arguments:             json.RawMessage(`{"path":"out.txt","content":"hi"}`),
			IdempotencyKey:        "idem-write-a",
			AllocateEventSequence: true,
			ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: nodeA},
		})
		if err != nil {
			t.Fatalf("write_file on Node A failed: %v", err)
		}
		if capturedPrompt == nil {
			t.Fatal("expected approval prompt to be invoked")
		}
		for _, want := range []string{"Target Node: Laptop Alpha", nodeA, "Workspace: repo", wsA, "Containment:"} {
			if !strings.Contains(capturedPrompt.Arguments, want) {
				t.Fatalf("approval prompt missing %q:\n%s", want, capturedPrompt.Arguments)
			}
		}

		reqA := &toolbroker.ToolRequest{
			RequestID:             "req-replay-check",
			TurnID:                "turn-replay",
			SessionID:             "sess-replay",
			PrincipalID:           principal.OwnerID,
			PrincipalClass:        principal.ClassOwner,
			AgentID:               "main",
			ToolName:              "write_file",
			ToolVersion:           "v1",
			Trust:                 approval.TrustOwnerInput,
			Arguments:             json.RawMessage(`{"path":"x.txt","content":"1"}`),
			IdempotencyKey:        "idem-replay-1",
			AllocateEventSequence: true,
			ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: nodeA},
		}
		grantA, err := broker.Grant(t.Context(), reqA, time.Minute)
		if err != nil {
			t.Fatalf("Grant(Node A): %v", err)
		}

		reqB := *reqA
		reqB.IdempotencyKey = "idem-replay-b"
		reqB.ExecutionTarget = &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: nodeB}
		reqB.Approval = &grantA
		if _, err := broker.Execute(t.Context(), &reqB); err == nil {
			t.Fatal("expected Node A grant replayed on Node B to fail closed")
		}

		reqStation := *reqA
		reqStation.IdempotencyKey = "idem-replay-station"
		reqStation.ExecutionTarget = &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeStation}
		reqStation.Approval = &grantA
		if _, err := broker.Execute(t.Context(), &reqStation); err == nil {
			t.Fatal("expected Node A grant replayed on Station to fail closed")
		}
	})

	t.Run("secret screening redacts vault and credential secrets and propagates taint", func(t *testing.T) {
		res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:             "req-read-secret",
			TurnID:                "turn-secret",
			SessionID:             "sess-secret",
			PrincipalID:           principal.OwnerID,
			PrincipalClass:        principal.ClassOwner,
			AgentID:               "main",
			ToolName:              "read_file",
			ToolVersion:           "v1",
			Trust:                 approval.TrustOwnerInput,
			Arguments:             json.RawMessage(`{"path":"secret.txt"}`),
			IdempotencyKey:        "idem-read-secret",
			AllocateEventSequence: true,
			ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: nodeA},
		})
		if err != nil {
			t.Fatalf("read_file secret: %v", err)
		}
		if strings.Contains(string(res.Output), vaultSecret) || strings.Contains(string(res.Output), "ghp_1234567890") {
			t.Fatalf("expected secrets to be redacted, got: %s", string(res.Output))
		}
		if !res.Untrusted || !res.WorkspaceTainted {
			t.Fatalf("expected Untrusted and WorkspaceTainted true, got %+v", res)
		}
	})

	t.Run("post-dispatch WS disconnect settles effect_intent and usage log as unknown with zero retry", func(t *testing.T) {
		beforeDispatches := transport.dispatchedN.Load()
		transport.mu.Lock()
		transport.dropOnSend[nodeB] = true
		transport.mu.Unlock()

		_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:             "req-disconnect",
			TurnID:                "turn-disc",
			SessionID:             "sess-disc",
			PrincipalID:           principal.OwnerID,
			PrincipalClass:        principal.ClassOwner,
			AgentID:               "main",
			ToolName:              "write_file",
			ToolVersion:           "v1",
			Trust:                 approval.TrustOwnerInput,
			Arguments:             json.RawMessage(`{"path":"disc.txt","content":"boom"}`),
			IdempotencyKey:        "idem-disc-1",
			AllocateEventSequence: true,
			ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: nodeB},
		})
		if err == nil {
			t.Fatal("expected post-dispatch disconnect to fail with unknown outcome")
		}
		if got := transport.dispatchedN.Load() - beforeDispatches; got != 1 {
			t.Fatalf("dispatched %d times, want exactly 1 (zero automatic retry)", got)
		}

		var intentState string
		if err := db.QueryRowContext(t.Context(), `SELECT state FROM effect_intent WHERE idempotency_key = ?`, "idem-disc-1").Scan(&intentState); err != nil {
			t.Fatalf("query effect_intent: %v", err)
		}
		if intentState != string(effect.StateUnknown) {
			t.Fatalf("effect_intent state = %q, want %q", intentState, effect.StateUnknown)
		}
		logs, err := nodesStore.ListUsageLogs(t.Context(), nodes.UsageLogFilter{
			OwnerID:  principal.OwnerID,
			DeviceID: nodeB,
			Limit:    5,
		})
		if err != nil || len(logs) == 0 {
			t.Fatalf("ListUsageLogs: %v (len=%d)", err, len(logs))
		}
		if logs[0].Status != nodes.UsageStatusUnknown {
			t.Fatalf("device_node_usage_log status = %q, want %q", logs[0].Status, nodes.UsageStatusUnknown)
		}
	})
}

func TestStandaloneNodeTunnelBootWithMissingOrDefaultCredentials(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.json")
	if err := nodeclient.SaveNodeConfig(cfgPath, &nodeclient.NodeConfig{
		Role:              appdevice.RoleStandalone,
		RemoteExecEnabled: true,
		Workspaces: []nodeclient.WorkspaceConfig{
			{Alias: "work", Label: "Work", Path: dir},
		},
	}); err != nil {
		t.Fatalf("SaveNodeConfig: %v", err)
	}
	standbyCfg := &config.Config{Mesh: mesh.Config{Enabled: true, Role: mesh.RoleStandby}}
	discardLogger := slog.New(slog.DiscardHandler)

	t.Run("empty AURA_NODE_CREDENTIALS_PATH with missing default credentials does not crash boot", func(t *testing.T) {
		homeDir := t.TempDir()
		t.Setenv("HOME", homeDir)
		t.Setenv("AURA_NODE_CONFIG_PATH", cfgPath)
		t.Setenv("AURA_NODE_CREDENTIALS_PATH", "")

		b := &build{group: server.NewLifecycleGroup(server.LifecycleOptions{})}
		if err := b.maybeStartStandaloneNodeTunnel(t.Context(), standbyCfg, discardLogger); err != nil {
			t.Fatalf("maybeStartStandaloneNodeTunnel returned error on missing default credentials: %v", err)
		}
	})

	t.Run("missing explicit credentials path does not crash boot", func(t *testing.T) {
		t.Setenv("AURA_NODE_CONFIG_PATH", cfgPath)
		t.Setenv("AURA_NODE_CREDENTIALS_PATH", filepath.Join(t.TempDir(), "missing-creds.json"))

		b := &build{group: server.NewLifecycleGroup(server.LifecycleOptions{})}
		if err := b.maybeStartStandaloneNodeTunnel(t.Context(), standbyCfg, discardLogger); err != nil {
			t.Fatalf("maybeStartStandaloneNodeTunnel returned error on missing explicit credentials: %v", err)
		}
	})

	t.Run("valid 0600 credentials registers standalone tunnel and enforces standby fencing", func(t *testing.T) {
		credsPath := filepath.Join(t.TempDir(), "node-credentials.json")
		if err := nodeclient.SaveCredentials(credsPath, &nodeclient.Credentials{
			ServerURL:       "https://station.example",
			ServerPubKeyB64: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			Fingerprint:     "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			DeviceID:        "dev_standby_boot",
			BearerToken:     "aura_dev_standby_token",
			Role:            appdevice.RoleStandalone,
		}); err != nil {
			t.Fatalf("SaveCredentials: %v", err)
		}
		t.Setenv("AURA_NODE_CONFIG_PATH", cfgPath)
		t.Setenv("AURA_NODE_CREDENTIALS_PATH", credsPath)

		primaryCfg := &config.Config{Mesh: mesh.Config{Enabled: true, Role: mesh.RolePrimary}}
		bPrimary := &build{group: server.NewLifecycleGroup(server.LifecycleOptions{})}
		if err := bPrimary.maybeStartStandaloneNodeTunnel(t.Context(), primaryCfg, discardLogger); err == nil {
			t.Fatal("expected standalone tunnel to fail closed when mesh.role=primary")
		}

		bStandby := &build{group: server.NewLifecycleGroup(server.LifecycleOptions{})}
		if err := bStandby.maybeStartStandaloneNodeTunnel(t.Context(), standbyCfg, discardLogger); err != nil {
			t.Fatalf("maybeStartStandaloneNodeTunnel with valid 0600 credentials failed: %v", err)
		}
	})
}

func TestOpenContainmentExecPromptAndFullAccessGate(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		nodes.Schema(),
		effect.Schema(),
	)
	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	appStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Identity: identity, ApprovalCards: cards})
	nodesStore, err := nodes.NewStore(db, nodes.StoreOptions{ApprovalCards: cards})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	transport := &stubRemoteTransport{
		online:     map[string]bool{},
		runners:    map[string]*nodeclient.Runner{},
		dropOnSend: map[string]bool{},
	}
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{
		Store:     nodesStore,
		Devices:   appStore,
		Transport: transport,
		Signer:    identity,
	})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	transport.svc = nodesSvc

	wsDir := t.TempDir()
	deviceID, _ := setupPairedRemoteNode(t, appStore, nodesSvc, transport, identity, "laptop", wsDir, nil,
		[]string{nodes.CapRemoteWorkspaceRead, nodes.CapRemoteExec}, true, true)

	devRec, _, _ := appStore.GetDevice(t.Context(), deviceID)
	openHello, err := json.Marshal(nodes.NodeManifest{
		ProtocolVersion:   nodes.ProtocolVersionV1,
		ProtocolMajor:     nodes.ProtocolMajorV2,
		NodeClass:         nodes.NodeClassDesktop,
		OSPlatform:        "macos",
		DeviceRole:        nodes.RoleExecutor,
		RemoteExecEnabled: true,
		ExecutionProfile: &nodes.ExecutionProfile{
			SandboxPosture:     nodes.SandboxPostureHostOSCore,
			Containment:        nodes.ContainmentOpen,
			ContainmentReason:  "macos_unconfined",
			ContainmentAt:      time.Now().UTC().Format(time.RFC3339Nano),
			MaxConcurrentTasks: 4,
			Workspaces: []nodes.ExecutionWorkspace{
				{Alias: "repo", Label: "Repo", RootPath: wsDir},
			},
		},
		Capabilities: []nodes.ManifestCapability{
			{ID: nodes.CapRemoteExec, OSSupported: true, OSPermission: nodes.OSPermGranted},
		},
	})
	if err != nil {
		t.Fatalf("Marshal openHello: %v", err)
	}
	if err := nodesSvc.HandleNodeFrame(t.Context(), devRec, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    nodes.FrameNodeHello,
		Payload: openHello,
	}); err != nil {
		t.Fatalf("HandleNodeFrame(openHello): %v", err)
	}
	if _, err := nodesStore.EnableCapabilitySync(t.Context(), deviceID, nodes.CapRemoteExec, nodes.PolicyAllowed, nil, principal.OwnerID); err != nil {
		t.Fatalf("EnableCapabilitySync: %v", err)
	}
	if _, err := nodesStore.ApproveWorkspaceSync(t.Context(), deviceID, "repo", principal.OwnerID); err != nil {
		t.Fatalf("ApproveWorkspaceSync: %v", err)
	}

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	mode := security.ApprovalModeAutoSafe
	var captured *toolbroker.ApprovalPrompt
	var askCount atomic.Int32
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:        effExec,
		RemoteExecutor: nodesSvc.RemoteExecutor(),
		ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
			return mode
		},
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			askCount.Add(1)
			cp := *prompt
			cp.Ask = prompt.Ask.Clone()
			captured = &cp
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	execDef := &tools.Definition{
		Name:      "exec",
		Version:   "v1",
		Effectful: true,
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterTool(execDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}, &approval.Rule{ToolName: "exec", ToolVersion: "v1", RequiresApproval: false, AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput}}); err != nil {
		t.Fatalf("RegisterTool(exec): %v", err)
	}

	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(t.Context(), &turn.Session{
		ID:        "sess-open-gate",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:             "req-open-confirm",
		TurnID:                "turn-open-1",
		SessionID:             "sess-open-gate",
		PrincipalID:           principal.OwnerID,
		PrincipalClass:        principal.ClassOwner,
		AgentID:               "main",
		ToolName:              "exec",
		ToolVersion:           "v1",
		Trust:                 approval.TrustOwnerInput,
		Arguments:             json.RawMessage(`{"command":"echo open-confirmed"}`),
		IdempotencyKey:        "idem-open-confirm",
		AllocateEventSequence: true,
		ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	})
	if err != nil {
		t.Fatalf("open exec with owner confirmation failed: %v", err)
	}
	if !strings.Contains(string(res.Output), "open-confirmed") {
		t.Fatalf("expected stdout open-confirmed, got %s", string(res.Output))
	}
	if askCount.Load() != 1 || captured == nil || captured.Ask == nil {
		t.Fatalf("expected 1 approval prompt for open command under Auto-Safe, got count=%d", askCount.Load())
	}
	wantWarn := "This command can reach everything of your account on laptop, not only your folders."
	if !strings.Contains(captured.Ask.Detail, wantWarn) || !strings.Contains(captured.Arguments, wantWarn) {
		t.Fatalf("approval prompt missing open warning %q\nAsk.Detail:\n%s\nArguments:\n%s", wantWarn, captured.Ask.Detail, captured.Arguments)
	}

	mode = security.ApprovalModeBypass
	resBypass, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:             "req-open-bypass",
		TurnID:                "turn-open-2",
		SessionID:             "sess-open-gate",
		PrincipalID:           principal.OwnerID,
		PrincipalClass:        principal.ClassOwner,
		AgentID:               "main",
		ToolName:              "exec",
		ToolVersion:           "v1",
		Trust:                 approval.TrustOwnerInput,
		Arguments:             json.RawMessage(`{"command":"echo open-bypass"}`),
		IdempotencyKey:        "idem-open-bypass",
		AllocateEventSequence: true,
		ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	})
	if err != nil {
		t.Fatalf("open exec under Bypass failed: %v", err)
	}
	if !strings.Contains(string(resBypass.Output), "open-bypass") {
		t.Fatalf("expected stdout open-bypass, got %s", string(resBypass.Output))
	}
	if askCount.Load() != 1 {
		t.Fatalf("expected Bypass mode not to re-prompt, got askCount=%d", askCount.Load())
	}

	mode = security.ApprovalModeAutoSafe
	headlessBroker, err := toolbroker.New(&toolbroker.Options{
		Effects:        effExec,
		RemoteExecutor: nodesSvc.RemoteExecutor(),
	})
	if err != nil {
		t.Fatalf("toolbroker.New(headless): %v", err)
	}
	if err := headlessBroker.RegisterTool(execDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}, &approval.Rule{ToolName: "exec", ToolVersion: "v1", RequiresApproval: false, AllowedTrust: []approval.TrustLabel{approval.TrustOwnerInput}}); err != nil {
		t.Fatalf("RegisterTool(exec headless): %v", err)
	}
	if _, err := headlessBroker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:             "req-open-headless",
		TurnID:                "turn-open-3",
		SessionID:             "sess-open-gate",
		PrincipalID:           principal.OwnerID,
		PrincipalClass:        principal.ClassOwner,
		AgentID:               "main",
		ToolName:              "exec",
		ToolVersion:           "v1",
		Trust:                 approval.TrustOwnerInput,
		Arguments:             json.RawMessage(`{"command":"echo should-not-run"}`),
		IdempotencyKey:        "idem-open-headless",
		AllocateEventSequence: true,
		ExecutionTarget:       &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: deviceID},
	}); err == nil {
		t.Fatal("expected open exec without decider or bypass to fail closed")
	}
}

func (s *stubTurnSubmitter) ActiveSessionIDs(context.Context) ([]string, error) { return nil, nil }
