package devices_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/modules/devices"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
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
	db          *sql.DB
	mod         *devices.Module
	registry    *operation.Registry
	store       *appdevice.Store
	identity    *appdevice.ServerIdentity
	cards       durable.ApprovalCardStore
	resolver    durable.ApprovalResolver
	clock       *durabletest.ManualClock
	grantOpened *atomic.Int32
	progress    *syncBuffer
	confirmW    *io.PipeWriter
	isTTY       *atomic.Bool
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
		DB:                 db,
		Identity:           identity,
		ApprovalCards:      cards,
		Clock:              clock.Now,
		CountOwnerPasskeys: func(context.Context, string) (int, error) { return 1, nil },
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	var grantOpened atomic.Int32
	progress := &syncBuffer{}
	confirmR, confirmW := io.Pipe()
	t.Cleanup(func() {
		_ = confirmW.Close()
		_ = confirmR.Close()
	})
	var isTTY atomic.Bool
	isTTY.Store(true)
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
		ConfirmReader:  confirmR,
		IsTerminal:     isTTY.Load,
		Clock:          clock.Now,
	})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	return &testDevicesRig{
		db:          db,
		mod:         mod,
		registry:    opRig.Registry,
		store:       store,
		identity:    identity,
		cards:       cards,
		resolver:    resolver,
		clock:       clock,
		grantOpened: &grantOpened,
		progress:    progress,
		confirmW:    confirmW,
		isTTY:       &isTTY,
	}
}

func invokeDevicesOp(t *testing.T, reg *operation.Registry, surface operation.Surface, id string, input any) operation.Result {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	res, err := reg.Invoke(t.Context(), id, &operation.Call{
		Caller: operation.Caller{
			Surface:     surface,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			Direct:      true,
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
	reg, store, identity, resolver, grantOpened := rig.registry, rig.store, rig.identity, rig.resolver, rig.grantOpened

	statusRes := invokeDevicesOp(t, reg, operation.SurfaceCLI, "devices.status", map[string]any{})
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

	pairRes := invokeDevicesOp(t, reg, operation.SurfaceCLI, "devices.pair", map[string]any{"qr": true})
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

	listRes := invokeDevicesOp(t, reg, operation.SurfaceChat, "devices.list", map[string]any{})
	var listPayload struct {
		Rows []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listPayload); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listPayload.Rows) != 1 || listPayload.Rows[0].ID != polled.DeviceID || listPayload.Rows[0].Name != "Pixel 9" || listPayload.Rows[0].Status != "active" {
		t.Fatalf("unexpected list: %+v", listPayload.Rows)
	}

	renameRes := invokeDevicesOp(t, reg, operation.SurfaceCLI, "devices.rename", map[string]any{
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

	grantRes := invokeDevicesOp(t, reg, operation.SurfaceCLI, "devices.grant", map[string]any{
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

	revokeRes := invokeDevicesOp(t, reg, operation.SurfaceCLI, "devices.revoke", map[string]any{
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

func waitForProgressSubstring(t *testing.T, buf *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), want) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in progress output:\n%s", want, buf.String())
}

func extractSetupCodeFromProgress(t *testing.T, buf *syncBuffer) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out := buf.String()
		for line := range strings.SplitSeq(out, "\n") {
			if code, ok := strings.CutPrefix(line, "Setup code: "); ok && strings.TrimSpace(code) != "" {
				return strings.TrimSpace(code)
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("pair --wait did not emit setup code before waiting; progress=%q", buf.String())
	return ""
}

func TestDevicesPairWaitRequiresTypedYesAndNeverAutoApproves(t *testing.T) {
	t.Run("typed_yes_approves_after_printing_match_number_and_abilities", func(t *testing.T) {
		rig := newTestDevicesRig(t)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		done := make(chan operation.Result, 1)
		errCh := make(chan error, 1)
		go func() {
			res, err := rig.registry.Invoke(ctx, "devices.pair", &operation.Call{
				Caller: operation.Caller{
					Surface:     operation.SurfaceCLI,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Direct:      true,
				},
				Input: json.RawMessage(`{"wait":true,"qr":true}`),
			})
			if err != nil {
				errCh <- err
				return
			}
			done <- res
		}()

		setupCode := extractSetupCodeFromProgress(t, rig.progress)
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
		redeemRes, err := rig.store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
			SetupCode:             setupCode,
			DeviceName:            "Pixel 9",
			Platform:              appdevice.PlatformAndroid,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
		})
		if err != nil {
			t.Fatalf("RedeemPairingCode: %v", err)
		}
		wantNum, err := relayproto.PairMatchNumber(redeemRes.Request.ID, appdevice.KeyAlgEd25519, pub, rig.identity.Fingerprint())
		if err != nil {
			t.Fatalf("PairMatchNumber: %v", err)
		}

		waitForProgressSubstring(t, rig.progress, "Connect this device? Type yes")
		out := rig.progress.String()
		for _, want := range []string{
			"Device: Pixel 9 (android)",
			"Match number: " + wantNum,
			"Chat and see your history",
			"Answer questions and permissions",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("progress output missing %q:\n%s", want, out)
			}
		}

		select {
		case res := <-done:
			t.Fatalf("pair --wait auto-approved without typed yes: %s", res.Data)
		case err := <-errCh:
			t.Fatalf("pair --wait failed before confirmation: %v", err)
		case <-time.After(150 * time.Millisecond):
		}

		_, _ = io.WriteString(rig.confirmW, "yes\n")

		select {
		case err := <-errCh:
			t.Fatalf("pair --wait failed: %v", err)
		case res := <-done:
			var waitOut struct {
				DeviceID string `json:"device_id"`
				State    string `json:"state"`
			}
			if err := json.Unmarshal(res.Data, &waitOut); err != nil {
				t.Fatalf("unmarshal wait result: %v", err)
			}
			if waitOut.State != appdevice.PairingStateApproved || waitOut.DeviceID == "" {
				t.Fatalf("unexpected wait result: %+v", waitOut)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("pair --wait did not approve after typing yes")
		}

		claimed, err := rig.store.ClaimPairingStatus(ctx, redeemRes.Request.ID, redeemRes.PollToken)
		if err != nil || claimed.State != appdevice.PairingStateApproved || claimed.Credential == "" {
			t.Fatalf("ClaimPairingStatus = %+v, %v", claimed, err)
		}
	})

	for _, tc := range []struct {
		name  string
		input string
		eof   bool
	}{
		{name: "single_y_rejects", input: "y\n"},
		{name: "empty_line_rejects", input: "\n"},
		{name: "no_rejects", input: "no\n"},
		{name: "eof_rejects", eof: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newTestDevicesRig(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			done := make(chan operation.Result, 1)
			errCh := make(chan error, 1)
			go func() {
				res, err := rig.registry.Invoke(ctx, "devices.pair", &operation.Call{
					Caller: operation.Caller{
						Surface:     operation.SurfaceCLI,
						PrincipalID: principal.OwnerID,
						Class:       principal.ClassOwner,
						Direct:      true,
					},
					Input: json.RawMessage(`{"wait":true}`),
				})
				if err != nil {
					errCh <- err
					return
				}
				done <- res
			}()

			setupCode := extractSetupCodeFromProgress(t, rig.progress)
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			redeemRes, err := rig.store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
				SetupCode:             setupCode,
				DeviceName:            "Untrusted Phone",
				Platform:              appdevice.PlatformAndroid,
				PublicKeyAlg:          appdevice.KeyAlgEd25519,
				PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
				RequestedCapabilities: []string{appdevice.CapabilityChat},
			})
			if err != nil {
				t.Fatalf("RedeemPairingCode: %v", err)
			}

			waitForProgressSubstring(t, rig.progress, "Connect this device? Type yes")
			if tc.eof {
				_ = rig.confirmW.Close()
			} else {
				_, _ = io.WriteString(rig.confirmW, tc.input)
			}

			select {
			case err := <-errCh:
				t.Fatalf("pair --wait error: %v", err)
			case res := <-done:
				var waitOut struct {
					DeviceID string `json:"device_id"`
					State    string `json:"state"`
				}
				if err := json.Unmarshal(res.Data, &waitOut); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if waitOut.State != appdevice.PairingStateRejected || waitOut.DeviceID != "" {
					t.Fatalf("expected rejected with no device_id, got %+v", waitOut)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("pair --wait did not reject")
			}

			polled, err := rig.store.ClaimPairingStatus(ctx, redeemRes.Request.ID, redeemRes.PollToken)
			if err != nil || polled.State != appdevice.PairingStateRejected {
				t.Fatalf("expected rejected pairing status, got %+v, err=%v", polled, err)
			}
		})
	}

	t.Run("non_tty_never_approves_and_waits_for_other_surface", func(t *testing.T) {
		rig := newTestDevicesRig(t)
		rig.isTTY.Store(false)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		done := make(chan operation.Result, 1)
		errCh := make(chan error, 1)
		go func() {
			res, err := rig.registry.Invoke(ctx, "devices.pair", &operation.Call{
				Caller: operation.Caller{
					Surface:     operation.SurfaceCLI,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Direct:      true,
				},
				Input: json.RawMessage(`{"wait":true}`),
			})
			if err != nil {
				errCh <- err
				return
			}
			done <- res
		}()

		setupCode := extractSetupCodeFromProgress(t, rig.progress)
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		redeemRes, err := rig.store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
			SetupCode:             setupCode,
			DeviceName:            "Headless Phone",
			Platform:              appdevice.PlatformAndroid,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat},
		})
		if err != nil {
			t.Fatalf("RedeemPairingCode: %v", err)
		}

		waitForProgressSubstring(t, rig.progress, "Waiting for approval on another surface")
		select {
		case res := <-done:
			t.Fatalf("non-tty pair --wait must never auto-approve: %s", res.Data)
		case err := <-errCh:
			t.Fatalf("non-tty pair --wait failed: %v", err)
		case <-time.After(200 * time.Millisecond):
		}

		if _, err := rig.resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
			TokenID:         redeemRes.ApprovalCard.TokenID,
			Action:          durable.ApprovalActionApprove,
			Channel:         durable.ApprovalChannelTelegram,
			Actor:           principal.OwnerID,
			ResolvedBy:      principal.OwnerID,
			DeviceLabel:     "Telegram",
			ArgumentsDigest: redeemRes.ApprovalCard.ArgumentsDigest,
			CheckDigest:     true,
		}); err != nil {
			t.Fatalf("resolve on another surface: %v", err)
		}

		select {
		case err := <-errCh:
			t.Fatalf("non-tty pair --wait error: %v", err)
		case res := <-done:
			var waitOut struct {
				DeviceID string `json:"device_id"`
				State    string `json:"state"`
			}
			if err := json.Unmarshal(res.Data, &waitOut); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if waitOut.State != appdevice.PairingStateApproved || waitOut.DeviceID == "" {
				t.Fatalf("expected approved from other surface, got %+v", waitOut)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("non-tty pair --wait did not observe external approval")
		}
	})

	t.Run("missing_approval_card_exits_immediately_without_hanging", func(t *testing.T) {
		rig := newTestDevicesRig(t)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		done := make(chan operation.Result, 1)
		errCh := make(chan error, 1)
		go func() {
			res, err := rig.registry.Invoke(ctx, "devices.pair", &operation.Call{
				Caller: operation.Caller{
					Surface:     operation.SurfaceCLI,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Direct:      true,
				},
				Input: json.RawMessage(`{"wait":true}`),
			})
			if err != nil {
				errCh <- err
				return
			}
			done <- res
		}()

		setupCode := extractSetupCodeFromProgress(t, rig.progress)
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		redeemRes, err := rig.store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
			SetupCode:             setupCode,
			DeviceName:            "Missing Card Phone",
			Platform:              appdevice.PlatformAndroid,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat},
		})
		if err != nil {
			t.Fatalf("RedeemPairingCode: %v", err)
		}

		waitForProgressSubstring(t, rig.progress, "Connect this device? Type yes")
		if _, err := rig.db.ExecContext(ctx, `DELETE FROM durable_approval_card WHERE token_id = ?`, redeemRes.ApprovalCard.TokenID); err != nil {
			t.Fatalf("delete approval card: %v", err)
		}
		_, _ = io.WriteString(rig.confirmW, "yes\n")

		select {
		case err := <-errCh:
			t.Fatalf("pair --wait error: %v", err)
		case res := <-done:
			var waitOut struct {
				DeviceID string `json:"device_id"`
				State    string `json:"state"`
			}
			if err := json.Unmarshal(res.Data, &waitOut); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if waitOut.State != appdevice.PairingStateRejected || waitOut.DeviceID != "" {
				t.Fatalf("expected rejected with no device_id, got %+v", waitOut)
			}
		case <-time.After(1500 * time.Millisecond):
			t.Fatal("pair --wait hung when approval card was missing on confirmation")
		}
	})
}

func runDevicesCLI(t *testing.T, reg *operation.Registry, args ...string) string {
	t.Helper()
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(t.Context(), reg)
	}
	cmds, err := operation.Commands([]operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()}, open)
	if err != nil {
		t.Fatalf("operation.Commands: %v", err)
	}
	root := &cobra.Command{Use: "aura", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cmds...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(args)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("CLI %v failed: %v", args, err)
	}
	return out.String()
}

func TestDevicesListThroughOperationRegistry(t *testing.T) {
	t.Parallel()
	rig := newTestDevicesRig(t)
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       rig.db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return rig.mod.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	t.Run("empty paired devices return rows array and render table", func(t *testing.T) {
		res, err := opRig.Registry.Invoke(t.Context(), "devices.list", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("Invoke(devices.list) empty failed: %v", err)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &env); err != nil {
			t.Fatalf("result is not a JSON object (%s): %v", string(res.Data), err)
		}
		rawRows, ok := env["rows"]
		if !ok || string(bytes.TrimSpace(rawRows)) != "[]" {
			t.Fatalf("expected empty rows array, got %s", string(res.Data))
		}
		rendered := runDevicesCLI(t, opRig.Registry, "devices", "list")
		if !strings.Contains(rendered, "ID\tNAME\tPLATFORM") {
			t.Fatalf("CLI devices list rendered %q, want header", rendered)
		}
	})

	setupCode, _, err := rig.store.CreatePairingCode(t.Context(), principal.OwnerID, "cli:"+principal.OwnerID)
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemRes, err := rig.store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Pixel 10",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := rig.resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         redeemRes.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		Actor:           principal.OwnerID,
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: redeemRes.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing card: %v", err)
	}
	polled, err := rig.store.ClaimPairingStatus(t.Context(), redeemRes.Request.ID, redeemRes.PollToken)
	if err != nil || polled.DeviceID == "" {
		t.Fatalf("ClaimPairingStatus = (%+v, %v)", polled, err)
	}

	t.Run("non-empty paired devices return populated rows and render table", func(t *testing.T) {
		res, err := opRig.Registry.Invoke(t.Context(), "devices.list", &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("Invoke(devices.list) populated failed: %v", err)
		}
		var payload struct {
			Rows []struct {
				ID     string `json:"id"`
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"rows"`
		}
		if err := json.Unmarshal(res.Data, &payload); err != nil {
			t.Fatalf("unmarshal devices.list rows: %v (%s)", err, string(res.Data))
		}
		if len(payload.Rows) != 1 || payload.Rows[0].ID != polled.DeviceID || payload.Rows[0].Name != "Pixel 10" || payload.Rows[0].Status != "active" {
			t.Fatalf("unexpected devices.list rows: %+v", payload.Rows)
		}
		rendered := runDevicesCLI(t, opRig.Registry, "devices", "list")
		if !strings.Contains(rendered, polled.DeviceID) || !strings.Contains(rendered, "Pixel 10") {
			t.Fatalf("CLI devices list missing device %s: %q", polled.DeviceID, rendered)
		}
	})

	t.Run("transactional devices.rename, devices.grant, and devices.revoke commit cleanly on chat surface", func(t *testing.T) {
		renameInput := json.RawMessage(`{"id":"` + polled.DeviceID + `","name":"Renamed Chat Phone"}`)
		renameRes, err := opRig.Registry.Invoke(t.Context(), "devices.rename", &operation.Call{
			Caller:         caller,
			Input:          renameInput,
			IdempotencyKey: "idem-rename-1",
			RequestDigest:  "digest-rename-1",
		})
		if err != nil {
			t.Fatalf("Invoke(devices.rename) on chat surface failed: %v", err)
		}
		if !strings.Contains(string(renameRes.Data), `"Renamed Chat Phone"`) {
			t.Fatalf("unexpected rename result: %s", string(renameRes.Data))
		}

		grantInput := json.RawMessage(`{"id":"` + polled.DeviceID + `","capabilities":"chat,approvals"}`)
		grantRes, err := opRig.Registry.Invoke(t.Context(), "devices.grant", &operation.Call{
			Caller:         caller,
			Input:          grantInput,
			IdempotencyKey: "idem-grant-1",
			RequestDigest:  "digest-grant-1",
		})
		if err != nil {
			t.Fatalf("Invoke(devices.grant) on chat surface failed: %v", err)
		}
		if !strings.Contains(string(grantRes.Data), `"pending"`) {
			t.Fatalf("unexpected grant result: %s", string(grantRes.Data))
		}

		revokeInput := json.RawMessage(`{"id":"` + polled.DeviceID + `"}`)
		revokeRes, err := opRig.Registry.Invoke(t.Context(), "devices.revoke", &operation.Call{
			Caller:         caller,
			Input:          revokeInput,
			IdempotencyKey: "idem-revoke-1",
			RequestDigest:  "digest-revoke-1",
		})
		if err != nil {
			t.Fatalf("Invoke(devices.revoke) on chat surface failed: %v", err)
		}
		if !strings.Contains(string(revokeRes.Data), `"revoked_at"`) {
			t.Fatalf("unexpected revoke result: %s", string(revokeRes.Data))
		}
		replayed, err := opRig.Registry.Invoke(t.Context(), "devices.revoke", &operation.Call{
			Caller:         caller,
			Input:          revokeInput,
			IdempotencyKey: "idem-revoke-1",
			RequestDigest:  "digest-revoke-1",
		})
		if err != nil {
			t.Fatalf("idempotent replay of devices.revoke failed: %v", err)
		}
		if string(replayed.Data) != string(revokeRes.Data) {
			t.Fatalf("replayed revoke data = %s, want %s", string(replayed.Data), string(revokeRes.Data))
		}
	})
}

func TestDevicesGrantPreviewAndConfirmLifecycle(t *testing.T) {
	rig := newTestDevicesRig(t)
	pairRes := invokeDevicesOp(t, rig.registry, operation.SurfaceCLI, "devices.pair", map[string]any{})
	var paired struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(pairRes.Data, &paired); err != nil {
		t.Fatalf("unmarshal pair: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemRes, err := rig.store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             paired.Code,
		DeviceName:            "Preview Phone",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := rig.resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         redeemRes.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: redeemRes.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing: %v", err)
	}
	polled, err := rig.store.ClaimPairingStatus(t.Context(), redeemRes.Request.ID, redeemRes.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}

	chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.registry})
	if err != nil {
		t.Fatalf("operation.NewChat: %v", err)
	}
	caller := &operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}
	grantInput := json.RawMessage(`{"id":"` + polled.DeviceID + `","capabilities":"chat,approvals,voice"}`)
	preview, err := chat.Preview(t.Context(), caller, "devices.grant", grantInput)
	if err != nil {
		t.Fatalf("chat.Preview(devices.grant): %v", err)
	}
	if !preview.UnlockRequired {
		t.Fatal("devices.grant preview must require hardware unlock")
	}
	if len(preview.PreviewDigest) != 64 {
		t.Fatalf("PreviewDigest = %q, want 64-char hex digest", preview.PreviewDigest)
	}
	joinedLines := strings.Join(preview.Lines, "\n")
	if !strings.Contains(joinedLines, "Preview Phone") || !strings.Contains(joinedLines, polled.DeviceID) || !strings.Contains(joinedLines, "voice") {
		t.Fatalf("unexpected preview lines: %v", preview.Lines)
	}

	confirmed, err := chat.Confirm(t.Context(), caller, "devices.grant", grantInput, preview.PreviewDigest)
	if err != nil {
		t.Fatalf("chat.Confirm(devices.grant): %v", err)
	}
	if confirmed.PreviewDigest != preview.PreviewDigest {
		t.Fatalf("confirmed digest = %q, want %q", confirmed.PreviewDigest, preview.PreviewDigest)
	}

	if _, err := rig.store.RenameDevice(t.Context(), polled.DeviceID, "Renamed Phone"); err != nil {
		t.Fatalf("RenameDevice: %v", err)
	}
	if _, err := chat.Confirm(t.Context(), caller, "devices.grant", grantInput, preview.PreviewDigest); err == nil {
		t.Fatal("expected stale preview error after device rename")
	}

	if _, err := chat.Preview(t.Context(), caller, "devices.grant", json.RawMessage(`{"id":"`+polled.DeviceID+`","capabilities":"not_a_real_cap"}`)); err == nil {
		t.Fatal("expected preview error for invalid capability")
	}
	if _, err := rig.store.RevokeDevice(t.Context(), polled.DeviceID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	if _, err := chat.Preview(t.Context(), caller, "devices.grant", grantInput); err == nil {
		t.Fatal("expected preview error for revoked device")
	}
}

func TestDevicesPairPrintsPhoneAndOtherDeviceLinksAndListExposesVia(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	rig := newTestDevicesRig(t)

	modWithRelay, err := devices.New(&devices.ModuleDeps{
		Store:            rig.store,
		Identity:         rig.identity,
		ApprovalCards:    rig.cards,
		ApprovalResolver: rig.resolver,
		Status: devices.StatusInfo{
			Enabled:              true,
			ListenAddress:        "127.0.0.1:8285",
			PublicBaseURL:        "http://127.0.0.1:8285",
			RelayEnabled:         true,
			RelayURL:             "wss://aura-relay.kirana.dev",
			OfficialServicesHost: "aura-relay.kirana.dev",
		},
		Clock: rig.clock.Now,
	})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}
	reg := operationtest.NewRig(t, &operationtest.Options{
		DB:       rig.db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return modWithRelay.Bindings() },
	})

	pairRes, err := reg.Registry.Invoke(ctx, "devices.pair", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			Direct:      true,
		},
		Input: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("devices.pair: %v", err)
	}
	var out struct {
		CodeID     string `json:"code_id"`
		Code       string `json:"code"`
		Link       string `json:"link"`
		URI        string `json:"uri"`
		PhoneReady bool   `json:"phone_ready"`
	}
	if err := json.Unmarshal(pairRes.Data, &out); err != nil {
		t.Fatalf("unmarshal devices.pair: %v", err)
	}
	if out.CodeID == "" || !out.PhoneReady {
		t.Fatalf("expected code_id and phone_ready=true, got %+v", out)
	}
	if !strings.HasPrefix(out.Link, "https://aura-relay.kirana.dev/p#") || !strings.Contains(out.Link, "relay=wss") {
		t.Fatalf("unexpected Phone link: %q", out.Link)
	}
	if !strings.HasPrefix(out.URI, "aura://pair?") || strings.Contains(out.URI, ".relay.aura.internal") || !strings.Contains(out.URI, "127.0.0.1") {
		t.Fatalf("Other device URI must remain direct on loopback even when relay is on: %q", out.URI)
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	redeemRes, err := rig.store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             out.Code,
		DeviceName:            "Relay Phone",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat},
		Via:                   appdevice.PairingViaRelay,
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := rig.resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         redeemRes.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: redeemRes.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing: %v", err)
	}

	listRes, err := reg.Registry.Invoke(ctx, "devices.list", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			Direct:      true,
		},
		Input: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("devices.list: %v", err)
	}
	var listOut struct {
		Rows []struct {
			ID  string `json:"id"`
			Via string `json:"via"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listOut); err != nil {
		t.Fatalf("unmarshal devices.list: %v", err)
	}
	if len(listOut.Rows) != 1 || listOut.Rows[0].Via != appdevice.PairingViaRelay {
		t.Fatalf("devices.list rows = %+v, want 1 row with via=relay", listOut.Rows)
	}
}

func TestDevicesModuleStatusFuncUpdatesDynamicallyWithoutRestart(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	rig := newTestDevicesRig(t)

	var currentStatus atomic.Pointer[devices.StatusInfo]
	initial := devices.StatusInfo{
		Enabled:              true,
		ListenAddress:        "127.0.0.1:8285",
		PublicBaseURL:        "http://127.0.0.1:8285",
		OfficialServicesHost: "aura-relay.kirana.dev",
	}
	currentStatus.Store(&initial)

	mod, err := devices.New(&devices.ModuleDeps{
		Store:            rig.store,
		Identity:         rig.identity,
		ApprovalCards:    rig.cards,
		ApprovalResolver: rig.resolver,
		Status:           initial,
		StatusFunc: func() devices.StatusInfo {
			return *currentStatus.Load()
		},
		Clock: rig.clock.Now,
	})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       rig.db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})

	invokePair := func() (link, uri string, phoneReady bool) {
		t.Helper()
		res := invokeDevicesOp(t, opRig.Registry, operation.SurfaceCLI, "devices.pair", map[string]any{})
		var out struct {
			Link       string `json:"link"`
			URI        string `json:"uri"`
			PhoneReady bool   `json:"phone_ready"`
		}
		if err := json.Unmarshal(res.Data, &out); err != nil {
			t.Fatalf("unmarshal devices.pair: %v", err)
		}
		return out.Link, out.URI, out.PhoneReady
	}

	_, _, phoneReady := invokePair()
	if phoneReady {
		t.Fatal("expected phone_ready=false before enabling relay or phone_address")
	}

	withRelay := initial
	withRelay.RelayEnabled = true
	withRelay.RelayURL = "wss://aura-relay.kirana.dev"
	currentStatus.Store(&withRelay)

	relayLink, _, phoneReady := invokePair()
	if !phoneReady || !strings.HasPrefix(relayLink, "https://aura-relay.kirana.dev/p#") || !strings.Contains(relayLink, "relay=wss") {
		t.Fatalf("expected live relay link after hot StatusFunc update, got phoneReady=%v link=%q", phoneReady, relayLink)
	}

	withAddress := initial
	withAddress.PublicBaseURL = "https://phone.example.com"
	withAddress.PhoneAddress = "https://phone.example.com"
	currentStatus.Store(&withAddress)

	addrLink, _, phoneReady := invokePair()
	if !phoneReady || !strings.Contains(addrLink, "phone.example.com") || strings.Contains(addrLink, "relay=") {
		t.Fatalf("expected live phone_address link without relay after hot StatusFunc update, got phoneReady=%v link=%q", phoneReady, addrLink)
	}

	statusRes := invokeDevicesOp(t, opRig.Registry, operation.SurfaceCLI, "devices.status", map[string]any{})
	var statusOut struct {
		PublicBaseURL string `json:"public_base_url"`
	}
	if err := json.Unmarshal(statusRes.Data, &statusOut); err != nil {
		t.Fatalf("unmarshal devices.status: %v", err)
	}
	if statusOut.PublicBaseURL != "https://phone.example.com" {
		t.Fatalf("devices.status public_base_url = %q, want https://phone.example.com", statusOut.PublicBaseURL)
	}

	webLoginRes, err := opRig.Registry.Invoke(ctx, "web.login", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			Direct:      true,
		},
		Input: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("web.login: %v", err)
	}
	var loginOut struct {
		LoginURL string `json:"login_url"`
	}
	if err := json.Unmarshal(webLoginRes.Data, &loginOut); err != nil {
		t.Fatalf("unmarshal web.login: %v", err)
	}
	if loginOut.LoginURL != "https://phone.example.com/login?mode=recovery" {
		t.Fatalf("web.login login_url = %q, want https://phone.example.com/login?mode=recovery", loginOut.LoginURL)
	}
}
