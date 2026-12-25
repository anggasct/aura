package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestUnifiedNodeAndMeshPairingSettlement(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		nodes.Schema(),
		mesh.Schema(),
	)

	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)

	nodesStore, err := nodes.NewStore(db, nodes.StoreOptions{ApprovalCards: cards})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{Store: nodesStore, Signer: identity})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	nodesMod, err := nodes.NewModule(nodesSvc)
	if err != nil {
		t.Fatalf("nodes.NewModule: %v", err)
	}

	meshCfg := mesh.Default()
	meshCfg.Enabled = true
	meshCfg.NodeName = "primary-station"
	meshCfg.Role = mesh.RolePrimary
	meshMod, err := mesh.New(&mesh.ModuleDeps{
		Config:   meshCfg,
		DataRoot: t.TempDir(),
		DB:       db,
	})
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	if _, err := meshMod.Service().BootstrapKeyEpoch(t.Context(), 1, nil, "", ""); err != nil {
		t.Fatalf("BootstrapKeyEpoch: %v", err)
	}

	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		MeshEnabled: func() bool {
			return meshMod.Service().Enabled()
		},
		MeshEnrollValidator: func(vCtx context.Context, req *appdevice.MeshEnrollRequest) error {
			return meshMod.Service().ValidateEnrollRequest(vCtx, principal.OwnerID, req.NodeID, req.SigAlg, req.PubKeySigB64, req.KEMAlg, req.PubKeyKEMB64)
		},
		OnPairingSettled: func(txCtx context.Context, ev *appdevice.PairingSettledEvent) (*appdevice.MeshBootstrapBundle, error) {
			return settleUnifiedDevicePairing(txCtx, nodesMod, meshMod, ev)
		},
	})

	ownerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	ownerCode, _, err := appStore.CreatePairingCode(t.Context(), principal.OwnerID, "cli")
	if err != nil {
		t.Fatalf("CreatePairingCode(owner): %v", err)
	}
	ownerRedeem, err := appStore.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             ownerCode,
		DeviceName:            "Owner Phone",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(ownerPub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode(owner): %v", err)
	}
	if err := appStore.OnResolved(t.Context(), ownerRedeem.ApprovalCard, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("OnResolved(owner): %v", err)
	}
	ownerClaimed, err := appStore.ClaimPairingStatus(t.Context(), ownerRedeem.Request.ID, ownerRedeem.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus(owner): %v", err)
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.station.test"
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    appStore,
		Nodes:    newAppNodeServiceAdapter(nodesSvc),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	codeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/pair/code", bytes.NewReader([]byte(`{"requested_role":"standalone","include_mesh":true}`)))
	codeReq.Header.Set("Authorization", "Bearer "+ownerClaimed.Credential)
	codeReq.Header.Set("Content-Type", "application/json")
	codeResp, err := srv.Client().Do(codeReq)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/code: %v", err)
	}
	var codeOut struct {
		Code          string `json:"code"`
		URI           string `json:"uri"`
		CLICommand    string `json:"cli_command"`
		RequestedRole string `json:"requested_role"`
		IncludeMesh   bool   `json:"include_mesh"`
	}
	if err := json.NewDecoder(codeResp.Body).Decode(&codeOut); err != nil {
		t.Fatalf("decode pair code: %v", err)
	}
	_ = codeResp.Body.Close()
	if codeResp.StatusCode != http.StatusCreated || codeOut.RequestedRole != "standalone" || !codeOut.IncludeMesh {
		t.Fatalf("unexpected pair code response: status=%d body=%+v", codeResp.StatusCode, codeOut)
	}

	devPub, _, _ := ed25519.GenerateKey(rand.Reader)
	meshSigPub, _, _ := ed25519.GenerateKey(rand.Reader)
	meshKEMPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("X25519 GenerateKey: %v", err)
	}
	meshNodeID := "mesh_standby_laptop_01"

	redeemResult, err := appStore.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             codeOut.Code,
		DeviceName:            "MacBook Standalone",
		Platform:              appdevice.PlatformMacOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(devPub),
		RequestedCapabilities: []string{appdevice.CapabilityNodes},
		RequestedRole:         appdevice.RoleStandalone,
		MeshEnroll: &appdevice.MeshEnrollRequest{
			NodeID:       meshNodeID,
			NodeName:     "MacBook Standalone",
			MeshRole:     appdevice.MeshRoleStandby,
			SigAlg:       mesh.SigAlgEd25519,
			PubKeySigB64: base64.StdEncoding.EncodeToString(meshSigPub),
			KEMAlg:       mesh.KEMAlgX25519,
			PubKeyKEMB64: base64.StdEncoding.EncodeToString(meshKEMPriv.PublicKey().Bytes()),
		},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode(standalone+mesh): %v", err)
	}
	if !strings.Contains(redeemResult.ApprovalCard.CardText, "Standalone Aura computer (standby sync)") ||
		!strings.Contains(redeemResult.ApprovalCard.CardText, meshNodeID) {
		t.Fatalf("approval card missing role or mesh details: %q", redeemResult.ApprovalCard.CardText)
	}

	if err := appStore.OnResolved(t.Context(), redeemResult.ApprovalCard, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("OnResolved(standalone+mesh): %v", err)
	}

	status, err := appStore.ClaimPairingStatus(t.Context(), redeemResult.Request.ID, redeemResult.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus(standalone+mesh): %v", err)
	}
	if status.DeviceID == "" || status.Credential == "" || status.MeshBootstrap == nil {
		t.Fatalf("expected device_id, credential, and mesh_bootstrap on one-time claim, got %+v", status)
	}
	if status.MeshBootstrap.KeyEpoch != 1 || len(status.MeshBootstrap.WrappedEpochKey) == 0 {
		t.Fatalf("expected wrapped key epoch 1 in mesh_bootstrap, got %+v", status.MeshBootstrap)
	}

	if _, err := appStore.ClaimPairingStatus(t.Context(), redeemResult.Request.ID, redeemResult.PollToken); !fault.HasCode(err, appdevice.ErrorCodePairingClaimed) {
		t.Fatalf("expected second claim to fail with credential_already_claimed, got %v", err)
	}

	nodeRec, found, err := nodesStore.GetNode(t.Context(), status.DeviceID)
	if err != nil || !found {
		t.Fatalf("expected seeded device_node row, found=%v err=%v", found, err)
	}
	if nodeRec.DeviceRole != nodes.RoleStandalone || nodeRec.MeshNodeID != meshNodeID {
		t.Fatalf("unexpected seeded node record: role=%q mesh_node_id=%q", nodeRec.DeviceRole, nodeRec.MeshNodeID)
	}

	peer, err := meshMod.Service().Store().GetPeer(t.Context(), principal.OwnerID, meshNodeID)
	if err != nil {
		t.Fatalf("expected active mesh_peer row: %v", err)
	}
	if peer.Role != mesh.RoleStandby || peer.Status != mesh.PeerStatusActive {
		t.Fatalf("expected standby active mesh peer, got role=%q status=%q", peer.Role, peer.Status)
	}

	lease, err := meshMod.Service().Store().GetLeaderLease(t.Context(), principal.OwnerID)
	if err == nil && lease != nil && lease.LeaderNodeID == meshNodeID {
		t.Fatalf("standby peer must never hold mesh_leader_lease")
	}

	if err := meshMod.Service().ValidateEnrollRequest(
		t.Context(),
		principal.OwnerID,
		meshNodeID,
		mesh.SigAlgEd25519,
		base64.StdEncoding.EncodeToString(meshSigPub),
		mesh.KEMAlgX25519,
		base64.StdEncoding.EncodeToString(meshKEMPriv.PublicKey().Bytes()),
	); !fault.HasCode(err, mesh.ErrorCodeForbidden) {
		t.Fatalf("expected existing peer node_id collision to fail with mesh_forbidden, got %v", err)
	}
	if _, err := meshMod.Service().EnrollStandbyPeerWithBootstrap(t.Context(), principal.OwnerID, &mesh.ApprovePeerRequest{
		NodeID:       status.MeshBootstrap.PrimaryNodeID,
		Name:         "Hijack Primary",
		Role:         mesh.RoleStandby,
		SigAlg:       mesh.SigAlgEd25519,
		PubKeySigB64: base64.StdEncoding.EncodeToString(meshSigPub),
		KEMAlg:       mesh.KEMAlgX25519,
		PubKeyKEMB64: base64.StdEncoding.EncodeToString(meshKEMPriv.PublicKey().Bytes()),
	}); !fault.HasCode(err, mesh.ErrorCodeForbidden) {
		t.Fatalf("expected primary station node_id overwrite to fail with mesh_forbidden, got %v", err)
	}

	_ = time.Second
}

func TestMeshPairingRejectedWhenMeshDisabled(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
		nodes.Schema(),
		mesh.Schema(),
	)

	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)

	nodesStore, err := nodes.NewStore(db, nodes.StoreOptions{ApprovalCards: cards})
	if err != nil {
		t.Fatalf("nodes.NewStore: %v", err)
	}
	nodesSvc, err := nodes.NewService(&nodes.ServiceOptions{Store: nodesStore, Signer: identity})
	if err != nil {
		t.Fatalf("nodes.NewService: %v", err)
	}
	nodesMod, err := nodes.NewModule(nodesSvc)
	if err != nil {
		t.Fatalf("nodes.NewModule: %v", err)
	}

	meshCfg := mesh.Default()
	meshCfg.Enabled = false
	meshMod, err := mesh.New(&mesh.ModuleDeps{
		Config:   meshCfg,
		DataRoot: t.TempDir(),
		DB:       db,
	})
	if err != nil {
		t.Fatalf("mesh.New(disabled): %v", err)
	}

	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		MeshEnabled: func() bool {
			return meshMod != nil && meshMod.Service() != nil && meshMod.Service().Enabled()
		},
		MeshEnrollValidator: func(vCtx context.Context, req *appdevice.MeshEnrollRequest) error {
			if meshMod == nil || meshMod.Service() == nil || !meshMod.Service().Enabled() {
				return fault.New(mesh.ErrorCodeDisabled, "mesh is disabled on this station")
			}
			return meshMod.Service().ValidateEnrollRequest(vCtx, principal.OwnerID, req.NodeID, req.SigAlg, req.PubKeySigB64, req.KEMAlg, req.PubKeyKEMB64)
		},
		OnPairingSettled: func(txCtx context.Context, ev *appdevice.PairingSettledEvent) (*appdevice.MeshBootstrapBundle, error) {
			return settleUnifiedDevicePairing(txCtx, nodesMod, meshMod, ev)
		},
	})

	ownerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	ownerCode, _, err := appStore.CreatePairingCode(t.Context(), principal.OwnerID, "cli")
	if err != nil {
		t.Fatalf("CreatePairingCode(owner): %v", err)
	}
	ownerRedeem, err := appStore.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             ownerCode,
		DeviceName:            "Owner Phone",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(ownerPub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode(owner): %v", err)
	}
	if err := appStore.OnResolved(t.Context(), ownerRedeem.ApprovalCard, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("OnResolved(owner): %v", err)
	}
	ownerClaimed, err := appStore.ClaimPairingStatus(t.Context(), ownerRedeem.Request.ID, ownerRedeem.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus(owner): %v", err)
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.station.test"
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    appStore,
		Nodes:    newAppNodeServiceAdapter(nodesSvc),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	codeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/pair/code", bytes.NewReader([]byte(`{"requested_role":"standalone","include_mesh":true}`)))
	codeReq.Header.Set("Authorization", "Bearer "+ownerClaimed.Credential)
	codeReq.Header.Set("Content-Type", "application/json")
	codeResp, err := srv.Client().Do(codeReq)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/code: %v", err)
	}
	var errOut struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(codeResp.Body).Decode(&errOut)
	_ = codeResp.Body.Close()
	if codeResp.StatusCode != http.StatusForbidden || errOut.Error.Code != string(appdevice.ErrorCodeMeshDisabled) {
		t.Fatalf("expected 403 mesh_disabled for include_mesh when mesh disabled, got status=%d code=%q", codeResp.StatusCode, errOut.Error.Code)
	}

	devPub, _, _ := ed25519.GenerateKey(rand.Reader)
	meshSigPub, _, _ := ed25519.GenerateKey(rand.Reader)
	meshKEMPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("X25519 GenerateKey: %v", err)
	}
	plainCode, _, err := appStore.CreatePairingCodeWithOptions(t.Context(), principal.OwnerID, "cli", appdevice.RoleStandalone, false)
	if err != nil {
		t.Fatalf("CreatePairingCodeWithOptions(standalone, false): %v", err)
	}
	if _, err := appStore.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             plainCode,
		DeviceName:            "MacBook Standalone",
		Platform:              appdevice.PlatformMacOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(devPub),
		RequestedCapabilities: []string{appdevice.CapabilityNodes},
		RequestedRole:         appdevice.RoleStandalone,
		MeshEnroll: &appdevice.MeshEnrollRequest{
			NodeID:       "mesh_standby_disabled_01",
			NodeName:     "MacBook Standalone",
			MeshRole:     appdevice.MeshRoleStandby,
			SigAlg:       mesh.SigAlgEd25519,
			PubKeySigB64: base64.StdEncoding.EncodeToString(meshSigPub),
			KEMAlg:       mesh.KEMAlgX25519,
			PubKeyKEMB64: base64.StdEncoding.EncodeToString(meshKEMPriv.PublicKey().Bytes()),
		},
	}); !fault.HasCode(err, appdevice.ErrorCodeMeshDisabled) {
		t.Fatalf("expected mesh_disabled on RedeemPairingCode when mesh disabled, got %v", err)
	}

	if _, err := settleUnifiedDevicePairing(t.Context(), nodesMod, meshMod, &appdevice.PairingSettledEvent{
		DeviceID:      "dev-disabled-1",
		OwnerID:       principal.OwnerID,
		Platform:      appdevice.PlatformMacOS,
		Capabilities:  []string{appdevice.CapabilityNodes},
		RequestedRole: appdevice.RoleStandalone,
		MeshEnroll: &appdevice.MeshEnrollRequest{
			NodeID:       "mesh_standby_disabled_01",
			NodeName:     "MacBook Standalone",
			MeshRole:     appdevice.MeshRoleStandby,
			SigAlg:       mesh.SigAlgEd25519,
			PubKeySigB64: base64.StdEncoding.EncodeToString(meshSigPub),
			KEMAlg:       mesh.KEMAlgX25519,
			PubKeyKEMB64: base64.StdEncoding.EncodeToString(meshKEMPriv.PublicKey().Bytes()),
		},
	}); !fault.HasCode(err, mesh.ErrorCodeDisabled) {
		t.Fatalf("expected mesh_disabled from settleUnifiedDevicePairing when mesh disabled, got %v", err)
	}
}
