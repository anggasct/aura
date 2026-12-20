package appdevice_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

func mustECDSAP256PublicKeyB64(t *testing.T) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func TestWebSessionMigrationAndDeviceRevocationCascade(t *testing.T) {
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)}

	var revokedDevices []string
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:               db,
		Clock:            clk.Now,
		DeviceIdleExpiry: 30 * 24 * time.Hour,
		OnDeviceRevoked: func(deviceID string) {
			revokedDevices = append(revokedDevices, deviceID)
		},
	})

	webDev, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Browser Workspace",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: mustECDSAP256PublicKeyB64(t),
		Capabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice(web): %v", err)
	}

	mobileDev, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: mustECDSAP256PublicKeyB64(t),
		Capabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice(ios): %v", err)
	}

	if _, err := store.CreateWebSession(ctx, mobileDev.ID, "Mozilla/5.0"); !fault.HasCode(err, appdevice.ErrorCodeInvalidArgument) {
		t.Fatalf("expected invalid_argument for non-web device, got %v", err)
	}

	created, err := store.CreateWebSession(ctx, webDev.ID, "Mozilla/5.0")
	if err != nil {
		t.Fatalf("CreateWebSession: %v", err)
	}
	if created.SessionToken == "" || created.CSRFToken == "" {
		t.Fatalf("expected non-empty session and csrf tokens")
	}
	if appdevice.DeriveWebSessionCSRF(created.SessionToken) != created.CSRFToken {
		t.Fatalf("derived CSRF token mismatch")
	}
	if !appdevice.VerifyWebSessionCSRF(&created.Session, created.CSRFToken) {
		t.Fatalf("expected valid CSRF token to verify")
	}
	if appdevice.VerifyWebSessionCSRF(&created.Session, "wrong-csrf") {
		t.Fatalf("expected invalid CSRF token to fail")
	}

	authSess, err := store.AuthenticateWebSession(ctx, created.SessionToken)
	if err != nil {
		t.Fatalf("AuthenticateWebSession: %v", err)
	}
	if authSess.Device.ID != webDev.ID {
		t.Fatalf("expected device %s, got %s", webDev.ID, authSess.Device.ID)
	}

	clk.Advance(10 * time.Minute)
	touched, err := store.AuthenticateWebSession(ctx, created.SessionToken)
	if err != nil {
		t.Fatalf("AuthenticateWebSession after 10m: %v", err)
	}
	if !touched.Session.IdleExpiresAt.After(created.Session.IdleExpiresAt) {
		t.Fatalf("expected sliding idle expiry to advance")
	}

	created2, err := store.CreateWebSession(ctx, webDev.ID, "Safari/18")
	if err != nil {
		t.Fatalf("CreateWebSession(2): %v", err)
	}
	if _, err := store.RevokeWebSession(ctx, created2.SessionToken); err != nil {
		t.Fatalf("RevokeWebSession: %v", err)
	}
	if _, err := store.AuthenticateWebSession(ctx, created2.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceRevoked) {
		t.Fatalf("expected device_revoked for revoked web session, got %v", err)
	}

	if _, err := store.RevokeDevice(ctx, webDev.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	if len(revokedDevices) != 1 || revokedDevices[0] != webDev.ID {
		t.Fatalf("expected revocation callback for %s, got %v", webDev.ID, revokedDevices)
	}
	if _, err := store.AuthenticateWebSession(ctx, created.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceRevoked) {
		t.Fatalf("expected device revocation to atomically revoke web session, got %v", err)
	}

	var activeCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_web_session WHERE device_id = ? AND revoked_at = ''`, webDev.ID).Scan(&activeCount); err != nil {
		t.Fatalf("count active web sessions: %v", err)
	}
	if activeCount != 0 {
		t.Fatalf("expected 0 active web sessions after device revocation, got %d", activeCount)
	}
}

func TestWebAuthChallengeSingleUseAndExpiry(t *testing.T) {
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)}
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: clk.Now})

	chal, err := store.IssueWebAuthChallenge(ctx, "dev123456789")
	if err != nil {
		t.Fatalf("IssueWebAuthChallenge: %v", err)
	}
	if len(chal.ChallengeB64) < 32 {
		t.Fatalf("expected challenge >= 32 chars, got %d", len(chal.ChallengeB64))
	}

	consumed, err := store.ConsumeWebAuthChallenge(ctx, chal.ChallengeB64)
	if err != nil {
		t.Fatalf("ConsumeWebAuthChallenge: %v", err)
	}
	if consumed.DeviceID != "dev123456789" {
		t.Fatalf("expected device hint dev123456789, got %q", consumed.DeviceID)
	}

	if _, err := store.ConsumeWebAuthChallenge(ctx, chal.ChallengeB64); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("expected replay consume to fail with unlock_proof_invalid, got %v", err)
	}

	chal2, err := store.IssueWebAuthChallenge(ctx, "")
	if err != nil {
		t.Fatalf("IssueWebAuthChallenge(2): %v", err)
	}
	clk.Advance(121 * time.Second)
	if _, err := store.ConsumeWebAuthChallenge(ctx, chal2.ChallengeB64); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("expected expired challenge consume to fail, got %v", err)
	}
}

func TestWebSessionIdleAndMaxExpiry(t *testing.T) {
	ctx := t.Context()
	db := openAppDeviceDB(t)
	clk := &stepClock{now: time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:               db,
		Clock:            clk.Now,
		DeviceIdleExpiry: 30 * 24 * time.Hour,
	})

	webDev, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Browser Workspace",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: mustECDSAP256PublicKeyB64(t),
		Capabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	created, err := store.CreateWebSession(ctx, webDev.ID, "")
	if err != nil {
		t.Fatalf("CreateWebSession: %v", err)
	}
	clk.Advance(13 * time.Hour)
	if _, err := store.AuthenticateWebSession(ctx, created.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("expected idle expired after 13h, got %v", err)
	}

	createdMax, err := store.CreateWebSession(ctx, webDev.ID, "")
	if err != nil {
		t.Fatalf("CreateWebSession(max): %v", err)
	}
	for range 16 {
		clk.Advance(10 * time.Hour)
		if _, err := store.AuthenticateWebSession(ctx, createdMax.SessionToken); err != nil {
			t.Fatalf("expected session active before 7d hard cap, got %v", err)
		}
	}
	clk.Advance(10 * time.Hour)
	if _, err := store.AuthenticateWebSession(ctx, createdMax.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("expected 7d hard max expiry to reject session, got %v", err)
	}
}
