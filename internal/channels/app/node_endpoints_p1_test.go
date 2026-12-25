package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubNodeEndpointsService struct {
	targetsCalled          bool
	approveWorkspaceCalled bool
	disableWorkspaceCalled bool
	panicCalled            bool
	resumeCalled           bool
}

func (s *stubNodeEndpointsService) ListCapabilities(_ context.Context, dev *appdevice.Device, _ string) (string, json.RawMessage, error) {
	return dev.ID, json.RawMessage(`[]`), nil
}

func (s *stubNodeEndpointsService) EnableCapability(_ context.Context, _ *appdevice.Device, _, _, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (s *stubNodeEndpointsService) DisableCapability(_ context.Context, dev *appdevice.Device, _, _ string) (string, error) {
	return dev.ID, nil
}

func (s *stubNodeEndpointsService) ListAudit(_ context.Context, _ *appdevice.Device, _, _ string, _ int) (json.RawMessage, error) {
	return json.RawMessage(`[]`), nil
}

func (s *stubNodeEndpointsService) UploadCaptureArtifact(_ context.Context, _ *appdevice.Device, _, _, _ string, _ io.Reader) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (s *stubNodeEndpointsService) IngestEventBatch(_ context.Context, _ *appdevice.Device, _ json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`[]`), nil
}

func (s *stubNodeEndpointsService) ListTargets(_ context.Context, _ *appdevice.Device) (json.RawMessage, error) {
	s.targetsCalled = true
	return json.RawMessage(`[{"device_id":"devexec00001","name":"Laptop","device_role":"executor","online":true}]`), nil
}

func (s *stubNodeEndpointsService) ApproveWorkspace(_ context.Context, _ *appdevice.Device, deviceID, alias string) (json.RawMessage, error) {
	s.approveWorkspaceCalled = true
	return json.Marshal(map[string]any{
		"device_id":         deviceID,
		"workspace_alias":   alias,
		"approval_token_id": "aprnws_123456",
	})
}

func (s *stubNodeEndpointsService) DisableWorkspace(_ context.Context, _ *appdevice.Device, deviceID, alias string) (json.RawMessage, error) {
	s.disableWorkspaceCalled = true
	return json.Marshal(map[string]any{
		"device_id":       deviceID,
		"workspace_alias": alias,
		"owner_enabled":   false,
	})
}

func (s *stubNodeEndpointsService) PanicNode(_ context.Context, _ *appdevice.Device, deviceID string) (json.RawMessage, error) {
	s.panicCalled = true
	return json.Marshal(map[string]any{
		"device_id":    deviceID,
		"panic_halted": true,
	})
}

func (s *stubNodeEndpointsService) ResumeNode(_ context.Context, _ *appdevice.Device, deviceID string) (json.RawMessage, error) {
	s.resumeCalled = true
	return json.Marshal(map[string]any{
		"device_id":    deviceID,
		"panic_halted": false,
	})
}

func (s *stubNodeEndpointsService) PreflightTarget(_ context.Context, _ *appdevice.Device, deviceID, _ string) (*appchannel.NodePreflightResult, error) {
	return &appchannel.NodePreflightResult{DeviceID: deviceID, DeviceName: deviceID}, nil
}

func TestPairCodeRoleEscalationAndNodeControlEndpoints(t *testing.T) {
	db := sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		durablesqlite.Schema(),
		principal.Schema(),
		appdevice.Schema(),
	)
	identity, err := appdevice.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
	})

	ownerPub, ownerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	setupCode, _, err := store.CreatePairingCode(t.Context(), principal.OwnerID, "cli")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	redeemed, err := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Owner Phone",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(ownerPub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode(owner): %v", err)
	}
	if err := store.OnResolved(t.Context(), redeemed.ApprovalCard, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("OnResolved(owner): %v", err)
	}
	claimed, err := store.ClaimPairingStatus(t.Context(), redeemed.Request.ID, redeemed.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus(owner): %v", err)
	}

	stubNodes := &stubNodeEndpointsService{}
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.test"
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    store,
		Nodes:    stubNodes,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/pair/code", bytes.NewReader([]byte(`{"requested_role":"companion","include_mesh":false}`)))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+claimed.Credential)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/code: %v", err)
	}
	var codeOut struct {
		Code          string `json:"code"`
		URI           string `json:"uri"`
		CLICommand    string `json:"cli_command"`
		RequestedRole string `json:"requested_role"`
		IncludeMesh   bool   `json:"include_mesh"`
		Fingerprint   string `json:"fingerprint"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&codeOut); err != nil {
		t.Fatalf("decode pair code response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	if codeOut.Code == "" || !strings.HasPrefix(codeOut.URI, "aura://pair?") || !strings.Contains(codeOut.CLICommand, "aura node pair") {
		t.Fatalf("unexpected pair code response: %+v", codeOut)
	}

	candPub, _, _ := ed25519.GenerateKey(rand.Reader)
	escBody, err := json.Marshal(map[string]any{
		"setup_code":             codeOut.Code,
		"device_name":            "Rogue Laptop",
		"platform":               "linux",
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(candPub),
		"requested_capabilities": []string{"nodes"},
		"requested_role":         "standalone",
		"match":                  1,
	})
	if err != nil {
		t.Fatalf("marshal escalation body: %v", err)
	}
	escReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/pair/redeem", bytes.NewReader(escBody))
	escReq.Header.Set("Content-Type", "application/json")
	escResp, err := srv.Client().Do(escReq)
	if err != nil {
		t.Fatalf("POST /v1/app/pair/redeem escalation: %v", err)
	}
	var escErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(escResp.Body).Decode(&escErr)
	_ = escResp.Body.Close()
	if escResp.StatusCode != http.StatusForbidden || escErr.Error.Code != string(appdevice.ErrorCodeRoleEscalationDenied) {
		t.Fatalf("expected 403 role_escalation_denied, got status=%d code=%q", escResp.StatusCode, escErr.Error.Code)
	}

	targetsReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/app/node/targets", http.NoBody)
	targetsReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	targetsResp, err := srv.Client().Do(targetsReq)
	if err != nil {
		t.Fatalf("GET /v1/app/node/targets: %v", err)
	}
	_ = targetsResp.Body.Close()
	if targetsResp.StatusCode != http.StatusOK || !stubNodes.targetsCalled {
		t.Fatalf("expected 200 OK from /v1/app/node/targets, got %d called=%v", targetsResp.StatusCode, stubNodes.targetsCalled)
	}

	wsApproveReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00001/workspaces/aura/approve", http.NoBody)
	wsApproveReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	wsApproveResp, err := srv.Client().Do(wsApproveReq)
	if err != nil {
		t.Fatalf("POST workspace approve: %v", err)
	}
	_ = wsApproveResp.Body.Close()
	if wsApproveResp.StatusCode != http.StatusAccepted || !stubNodes.approveWorkspaceCalled {
		t.Fatalf("expected 202 Accepted from workspace approve, got %d", wsApproveResp.StatusCode)
	}

	wsDisableReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00001/workspaces/aura/disable", http.NoBody)
	wsDisableReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	wsDisableResp, err := srv.Client().Do(wsDisableReq)
	if err != nil {
		t.Fatalf("POST workspace disable: %v", err)
	}
	_ = wsDisableResp.Body.Close()
	if wsDisableResp.StatusCode != http.StatusOK || !stubNodes.disableWorkspaceCalled {
		t.Fatalf("expected 200 OK from workspace disable, got %d", wsDisableResp.StatusCode)
	}

	panicReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00001/panic", http.NoBody)
	panicReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	panicResp, err := srv.Client().Do(panicReq)
	if err != nil {
		t.Fatalf("POST panic: %v", err)
	}
	_ = panicResp.Body.Close()
	if panicResp.StatusCode != http.StatusOK || !stubNodes.panicCalled {
		t.Fatalf("expected 200 OK zero-friction panic, got %d", panicResp.StatusCode)
	}

	noProofReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00001/resume", bytes.NewReader([]byte(`{}`)))
	noProofReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	noProofReq.Header.Set("Content-Type", "application/json")
	noProofResp, err := srv.Client().Do(noProofReq)
	if err != nil {
		t.Fatalf("POST resume without proof: %v", err)
	}
	_ = noProofResp.Body.Close()
	if noProofResp.StatusCode != http.StatusForbidden || stubNodes.resumeCalled {
		t.Fatalf("expected 403 on resume without unlock proof, got %d", noProofResp.StatusCode)
	}

	reqDigest := operation.Digest(json.RawMessage(`{"device_id":"devexec00001"}`))
	prevDigestSum := sha256.Sum256([]byte("nodes.resume:devexec00001:"))
	prevDigest := hex.EncodeToString(prevDigestSum[:])
	ch, err := store.IssueOperationChallenge(t.Context(), "nodes.resume", claimed.DeviceID, reqDigest, prevDigest)
	if err != nil {
		t.Fatalf("IssueOperationChallenge: %v", err)
	}
	signingPayload, err := appdevice.BuildOperationUnlockMessage("nodes.resume", claimed.DeviceID, reqDigest, prevDigest, ch.Nonce)
	if err != nil {
		t.Fatalf("BuildOperationUnlockMessage: %v", err)
	}
	sig := ed25519.Sign(ownerPriv, signingPayload)
	resumeBody, err := json.Marshal(map[string]any{
		"request_digest": reqDigest,
		"preview_digest": prevDigest,
		"unlock_proof": durable.ApprovalUnlockProof{
			Nonce:        ch.Nonce,
			SigFormat:    appdevice.SigFormatEd25519,
			SignatureB64: base64.StdEncoding.EncodeToString(sig),
		},
	})
	if err != nil {
		t.Fatalf("marshal resume body: %v", err)
	}

	crossNodeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00002/resume", bytes.NewReader(resumeBody))
	crossNodeReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	crossNodeReq.Header.Set("Content-Type", "application/json")
	crossNodeResp, err := srv.Client().Do(crossNodeReq)
	if err != nil {
		t.Fatalf("POST cross-node resume replay: %v", err)
	}
	_ = crossNodeResp.Body.Close()
	if crossNodeResp.StatusCode != http.StatusForbidden || stubNodes.resumeCalled {
		t.Fatalf("expected 403 on cross-node resume replay, got %d called=%v", crossNodeResp.StatusCode, stubNodes.resumeCalled)
	}

	resumeReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00001/resume", bytes.NewReader(resumeBody))
	resumeReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	resumeReq.Header.Set("Content-Type", "application/json")
	resumeResp, err := srv.Client().Do(resumeReq)
	if err != nil {
		t.Fatalf("POST resume with proof: %v", err)
	}
	_ = resumeResp.Body.Close()
	if resumeResp.StatusCode != http.StatusOK || !stubNodes.resumeCalled {
		t.Fatalf("expected 200 OK on resume with valid unlock proof, got %d called=%v", resumeResp.StatusCode, stubNodes.resumeCalled)
	}

	replayReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/node/devexec00001/resume", bytes.NewReader(resumeBody))
	replayReq.Header.Set("Authorization", "Bearer "+claimed.Credential)
	replayReq.Header.Set("Content-Type", "application/json")
	replayResp, err := srv.Client().Do(replayReq)
	if err != nil {
		t.Fatalf("POST resume nonce replay: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on consumed nonce replay, got %d", replayResp.StatusCode)
	}

	_ = time.Second
}
