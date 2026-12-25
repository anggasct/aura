package devices_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

type staticPublicIP struct{ ip net.IP }

func (s staticPublicIP) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return []net.IP{s.ip}, nil
}

func TestDevicesListIncludesPushStatusAndCLIColumn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newTestDevicesRig(t)

	newEd25519Pub := func() string {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("gen ed25519: %v", err)
		}
		return base64.StdEncoding.EncodeToString(pub)
	}
	newKeyPair := func() (string, string) {
		priv, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("gen p256: %v", err)
		}
		auth := make([]byte, relayproto.PushAuthSecretBytes)
		_, _ = rand.Read(auth)
		return base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(auth)
	}

	devGW, _, err := rig.store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Pixel GW",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: newEd25519Pub(),
	})
	if err != nil {
		t.Fatalf("create gw dev: %v", err)
	}
	pub1, auth1 := newKeyPair()
	if _, err := rig.store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: devGW.ID,
		Provider: appdevice.PushProviderGateway,
		Target:   "handle-gw",
		P256DH:   pub1,
		Auth:     auth1,
	}, nil); err != nil {
		t.Fatalf("upsert gw push: %v", err)
	}
	if err := rig.store.RecordDevicePushTestResult(ctx, devGW.ID, appdevice.PushCheckResultArrived, time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("record test result: %v", err)
	}

	devUP, _, err := rig.store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Phone UP",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: newEd25519Pub(),
	})
	if err != nil {
		t.Fatalf("create up dev: %v", err)
	}
	pub2, auth2 := newKeyPair()
	if _, err := rig.store.UpsertDevicePush(ctx, &appdevice.UpsertDevicePushRequest{
		DeviceID: devUP.ID,
		Provider: appdevice.PushProviderUnifiedPush,
		Target:   "https://ntfy.example.com/up/1",
		P256DH:   pub2,
		Auth:     auth2,
	}, staticPublicIP{ip: net.ParseIP("93.184.216.34")}); err != nil {
		t.Fatalf("upsert up push: %v", err)
	}

	devGone, _, err := rig.store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Old Phone",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: newEd25519Pub(),
	})
	if err != nil {
		t.Fatalf("create gone dev: %v", err)
	}
	nowStr := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if _, err := rig.db.ExecContext(ctx, `
		INSERT INTO app_push_delivery (
			id, device_id, event_type, ref_id, priority, collapse_key,
			state, attempts, not_before, last_error_code,
			title, text, expires_at, sent_at, acked_at, fallback_after,
			created_at, updated_at
		) VALUES ('push_gone_1', ?, 'approval', 'ref-1', 'urgent', '',
		          'failed', 1, '', 'token_gone', '', '', '', '', '', '', ?, ?)`,
		devGone.ID, nowStr, nowStr); err != nil {
		t.Fatalf("insert token_gone row: %v", err)
	}

	devOff, _, err := rig.store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Laptop",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: newEd25519Pub(),
	})
	if err != nil {
		t.Fatalf("create off dev: %v", err)
	}

	res := invokeDevicesOp(t, rig.registry, operation.SurfaceChat, "devices.list", map[string]any{})
	var payload struct {
		Rows []struct {
			ID   string                     `json:"id"`
			Push appdevice.DevicePushStatus `json:"push"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &payload); err != nil {
		t.Fatalf("unmarshal devices.list: %v", err)
	}
	byID := map[string]appdevice.DevicePushStatus{}
	for _, r := range payload.Rows {
		byID[r.ID] = r.Push
	}
	if byID[devGW.ID].State != "on" || byID[devGW.ID].Provider != "gateway" || byID[devGW.ID].CheckResult != "arrived" || byID[devGW.ID].CheckedAt == "" {
		t.Fatalf("unexpected gw push status: %+v", byID[devGW.ID])
	}
	if byID[devUP.ID].State != "on" || byID[devUP.ID].Provider != "unifiedpush" {
		t.Fatalf("unexpected up push status: %+v", byID[devUP.ID])
	}
	if byID[devGone.ID].State != "unreachable" {
		t.Fatalf("unexpected gone push status: %+v", byID[devGone.ID])
	}
	if byID[devOff.ID].State != "off" {
		t.Fatalf("unexpected off push status: %+v", byID[devOff.ID])
	}

	rendered := runDevicesCLI(t, rig.registry, "devices", "list")
	for _, want := range []string{"PUSH", "on (gateway)", "on (unifiedpush)", "unreachable", "off"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("CLI table missing %q:\n%s", want, rendered)
		}
	}
}
