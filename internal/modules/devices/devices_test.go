package devices_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/devices"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testDevicesRig struct {
	mod         *devices.Module
	store       *appdevice.Store
	identity    *appdevice.ServerIdentity
	cards       durable.ApprovalCardStore
	resolver    durable.ApprovalResolver
	clock       *durabletest.ManualClock
	grantOpened *atomic.Int32
	progress    *syncBuffer
}

func newTestDevicesRig(t *testing.T) *testDevicesRig {
	t.Helper()
	clock := durabletest.NewManualClock(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
	db := operationtest.OpenDatabase(t, appdevice.Schema())
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		Clock:         clock.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	var grantOpened atomic.Int32
	progress := &syncBuffer{}
	mod, err := devices.New(&devices.ModuleDeps{
		Store:            store,
		Identity:         identity,
		ApprovalCards:    cards,
		ApprovalResolver: resolver,
		Status: devices.StatusInfo{
			Enabled:            true,
			ListenAddress:      "127.0.0.1:8285",
			PublicBaseURL:      "https://aura.example.com/",
			APNsEnabled:        true,
			FCMEnabled:         false,
			UnifiedPushEnabled: true,
		},
		ActiveWSCount: func() int { return 2 },
		OnGrantOpened: func(context.Context, *durable.ApprovalCard) {
			grantOpened.Add(1)
		},
		ProgressWriter: progress,
		Clock:          clock.Now,
	})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}
	return &testDevicesRig{
		mod:         mod,
		store:       store,
		identity:    identity,
		cards:       cards,
		resolver:    resolver,
		clock:       clock,
		grantOpened: &grantOpened,
		progress:    progress,
	}
}

func invokeDevicesOp(t *testing.T, mod *devices.Module, surface operation.Surface, id string, input any) operation.Result {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	var binding operation.Binding
	found := false
	for _, b := range mod.Bindings() {
		if b.ID == id {
			binding = b
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("binding %s not found", id)
	}
	res, err := binding.Handle(t.Context(), &operation.Call{
		Caller: operation.Caller{
			Surface:     surface,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
		},
		Input: raw,
	})
	if err != nil {
		t.Fatalf("invoke %s: %v", id, err)
	}
	return res
}

func TestDevicesStatusPairRenameGrantRevoke(t *testing.T) {
	rig := newTestDevicesRig(t)
	mod, store, identity, resolver, grantOpened := rig.mod, rig.store, rig.identity, rig.resolver, rig.grantOpened

	statusRes := invokeDevicesOp(t, mod, operation.SurfaceCLI, "devices.status", map[string]any{})
	var status struct {
		Enabled             bool   `json:"enabled"`
		PublicBaseURL       string `json:"public_base_url"`
		Fingerprint         string `json:"fingerprint"`
		PairedDevices       int    `json:"paired_devices"`
		ActiveDevices       int    `json:"active_devices"`
		ActiveWSConnections int    `json:"active_ws_connections"`
		APNsEnabled         bool   `json:"apns_enabled"`
		UnifiedPushEnabled  bool   `json:"unifiedpush_enabled"`
	}
	if err := json.Unmarshal(statusRes.Data, &status); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if !status.Enabled || status.Fingerprint != identity.Fingerprint() || status.ActiveWSConnections != 2 || !status.APNsEnabled || !status.UnifiedPushEnabled {
		t.Fatalf("unexpected status: %+v", status)
	}

	pairRes := invokeDevicesOp(t, mod, operation.SurfaceCLI, "devices.pair", map[string]any{"qr": true})
	var paired struct {
		Code        string `json:"code"`
		URI         string `json:"uri"`
		Fingerprint string `json:"fingerprint"`
		QR          string `json:"qr"`
		State       string `json:"state"`
	}
	if err := json.Unmarshal(pairRes.Data, &paired); err != nil {
		t.Fatalf("unmarshal pair: %v", err)
	}
	if paired.Code == "" || !strings.HasPrefix(paired.URI, "aura://pair?") || !strings.Contains(paired.QR, paired.Code) || paired.State != "pending" {
		t.Fatalf("unexpected pair output: %+v", paired)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemRes, err := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             paired.Code,
		DeviceName:            "Pixel 9",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         redeemRes.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: redeemRes.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing card: %v", err)
	}
	polled, err := store.ClaimPairingStatus(t.Context(), redeemRes.Request.ID, redeemRes.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}
	if polled.State != appdevice.PairingStateApproved || polled.DeviceID == "" {
		t.Fatalf("unexpected polled status: %+v", polled)
	}

	listRes := invokeDevicesOp(t, mod, operation.SurfaceChat, "devices.list", map[string]any{})
	var listRows []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(listRes.Data, &listRows); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listRows) != 1 || listRows[0].ID != polled.DeviceID || listRows[0].Name != "Pixel 9" || listRows[0].Status != "active" {
		t.Fatalf("unexpected list: %+v", listRows)
	}

	renameRes := invokeDevicesOp(t, mod, operation.SurfaceCLI, "devices.rename", map[string]any{
		"id":   polled.DeviceID,
		"name": "Work Pixel",
	})
	var renamed struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(renameRes.Data, &renamed); err != nil {
		t.Fatalf("unmarshal rename: %v", err)
	}
	if renamed.Name != "Work Pixel" {
		t.Fatalf("renamed = %+v", renamed)
	}

	grantRes := invokeDevicesOp(t, mod, operation.SurfaceCLI, "devices.grant", map[string]any{
		"id":           polled.DeviceID,
		"capabilities": "chat,approvals,voice",
	})
	var granted struct {
		GrantRequestID  string   `json:"grant_request_id"`
		ApprovalTokenID string   `json:"approval_token_id"`
		Capabilities    []string `json:"capabilities"`
		State           string   `json:"state"`
	}
	if err := json.Unmarshal(grantRes.Data, &granted); err != nil {
		t.Fatalf("unmarshal grant: %v", err)
	}
	if granted.GrantRequestID == "" || granted.ApprovalTokenID == "" || granted.State != appdevice.GrantStatePending || grantOpened.Load() != 1 {
		t.Fatalf("unexpected grant result: %+v, opened=%d", granted, grantOpened.Load())
	}

	revokeRes := invokeDevicesOp(t, mod, operation.SurfaceCLI, "devices.revoke", map[string]any{
		"id": polled.DeviceID,
	})
	var revoked struct {
		ID        string `json:"id"`
		RevokedAt string `json:"revoked_at"`
	}
	if err := json.Unmarshal(revokeRes.Data, &revoked); err != nil {
		t.Fatalf("unmarshal revoke: %v", err)
	}
	if revoked.ID != polled.DeviceID || revoked.RevokedAt == "" {
		t.Fatalf("unexpected revoke: %+v", revoked)
	}
}

func TestDevicesPairWaitBootstrapsViaCLI(t *testing.T) {
	rig := newTestDevicesRig(t)
	mod, store := rig.mod, rig.store

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var pairBinding operation.Binding
	for _, b := range mod.Bindings() {
		if b.ID == "devices.pair" {
			pairBinding = b
			break
		}
	}

	done := make(chan operation.Result, 1)
	errCh := make(chan error, 1)
	go func() {
		res, err := pairBinding.Handle(ctx, &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input: json.RawMessage(`{"wait":true,"qr":true}`),
		})
		if err != nil {
			errCh <- err
			return
		}
		done <- res
	}()

	var setupCode string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out := rig.progress.String()
		for line := range strings.SplitSeq(out, "\n") {
			if code, ok := strings.CutPrefix(line, "Setup code: "); ok && strings.TrimSpace(code) != "" {
				setupCode = strings.TrimSpace(code)
				break
			}
		}
		if setupCode != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if setupCode == "" {
		t.Fatalf("pair --wait did not emit setup code before waiting; progress=%q", rig.progress.String())
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemRes, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Bootstrap Phone",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}

	select {
	case err := <-errCh:
		t.Fatalf("pair --wait failed: %v", err)
	case res := <-done:
		var out struct {
			DeviceID string `json:"device_id"`
			State    string `json:"state"`
		}
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal wait result: %v", err)
		}
		if out.State != appdevice.PairingStateApproved || out.DeviceID == "" {
			t.Fatalf("unexpected wait result: %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pair --wait did not auto-approve pairing request")
	}

	claimed, err := store.ClaimPairingStatus(ctx, redeemRes.Request.ID, redeemRes.PollToken)
	if err != nil || claimed.State != appdevice.PairingStateApproved || claimed.Credential == "" {
		t.Fatalf("ClaimPairingStatus = %+v, %v", claimed, err)
	}
}
