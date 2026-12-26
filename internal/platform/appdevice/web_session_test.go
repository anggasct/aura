package appdevice_test

import (
	"context"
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

	created, err := store.CreateWebSessionWithMeta(ctx, &appdevice.WebSessionCreateOptions{
		DeviceID:    webDev.ID,
		UserAgent:   "Mozilla/5.0",
		LoginMethod: appdevice.WebLoginMethodPair,
		Stay:        true,
	})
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

	valSess, err := store.ValidateWebSession(ctx, created.SessionToken)
	if err != nil {
		t.Fatalf("ValidateWebSession: %v", err)
	}
	if valSess.Device.ID != webDev.ID {
		t.Fatalf("expected device %s, got %s", webDev.ID, valSess.Device.ID)
	}

	clk.Advance(10 * time.Minute)
	valAfter, err := store.ValidateWebSession(ctx, created.SessionToken)
	if err != nil {
		t.Fatalf("ValidateWebSession after 10m: %v", err)
	}
	if !valAfter.Session.LastSeenAt.Equal(created.Session.LastSeenAt) || !valAfter.Session.IdleExpiresAt.Equal(created.Session.IdleExpiresAt) {
		t.Fatalf("ValidateWebSession must not mutate timestamps: got last_seen=%v idle=%v", valAfter.Session.LastSeenAt, valAfter.Session.IdleExpiresAt)
	}

	touched, err := store.AuthenticateWebSession(ctx, created.SessionToken)
	if err != nil {
		t.Fatalf("AuthenticateWebSession after 10m: %v", err)
	}
	if !touched.Session.IdleExpiresAt.After(created.Session.IdleExpiresAt) {
		t.Fatalf("expected sliding idle expiry to advance for stay=true")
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
	stayDays, maxDays := 30, 180
	passkeyEnrolledIDs := map[string]bool{}
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 db,
		Clock:              clk.Now,
		DeviceIdleExpiry:   30 * 24 * time.Hour,
		WebSessionPolicy:   func() (int, int) { return stayDays, maxDays },
		HasPasskeyEnrolled: func(_ context.Context, deviceID string) (bool, error) { return passkeyEnrolledIDs[deviceID], nil },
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

	shortSess, err := store.CreateWebSessionWithMeta(ctx, &appdevice.WebSessionCreateOptions{
		DeviceID:    webDev.ID,
		LoginMethod: appdevice.WebLoginMethodPasskey,
		Stay:        false,
	})
	if err != nil {
		t.Fatalf("CreateWebSession(stay=false): %v", err)
	}
	clk.Advance(6 * time.Hour)
	afterShortTouch, err := store.AuthenticateWebSession(ctx, shortSess.SessionToken)
	if err != nil {
		t.Fatalf("AuthenticateWebSession at +6h: %v", err)
	}
	if !afterShortTouch.Session.IdleExpiresAt.Equal(shortSess.Session.IdleExpiresAt) || !afterShortTouch.Session.ExpiresAt.Equal(shortSess.Session.ExpiresAt) {
		t.Fatalf("stay=false session must not slide expiry")
	}
	clk.Advance(6*time.Hour + time.Minute)
	if _, err := store.AuthenticateWebSession(ctx, shortSess.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("expected stay=false session to expire at 12h cap, got %v", err)
	}

	staySess, err := store.CreateWebSessionWithMeta(ctx, &appdevice.WebSessionCreateOptions{
		DeviceID:    webDev.ID,
		LoginMethod: appdevice.WebLoginMethodPasskey,
		Stay:        true,
	})
	if err != nil {
		t.Fatalf("CreateWebSession(stay=true): %v", err)
	}
	for range 8 {
		clk.Advance(20 * 24 * time.Hour)
		if _, err := store.AuthenticateWebSession(ctx, staySess.SessionToken); err != nil {
			t.Fatalf("expected stay=true session active before 180d cap, got %v", err)
		}
	}
	clk.Advance(21 * 24 * time.Hour)
	if _, err := store.AuthenticateWebSession(ctx, staySess.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("expected 180d hard max expiry to reject stay=true session, got %v", err)
	}

	passkeyDev, _, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Dormant Passkey Browser",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: mustECDSAP256PublicKeyB64(t),
		Capabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice(dormant): %v", err)
	}
	clk.Advance(45 * 24 * time.Hour)
	if _, err := store.CheckAndTouchDevice(ctx, passkeyDev.ID); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("expected regular CheckAndTouchDevice to reject dormant device after 45d, got %v", err)
	}
	if _, err := store.CreateWebSessionWithMeta(ctx, &appdevice.WebSessionCreateOptions{
		DeviceID:         passkeyDev.ID,
		LoginMethod:      appdevice.WebLoginMethodPasskey,
		Stay:             true,
		ExemptDeviceIdle: true,
	}); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("expected ExemptDeviceIdle without enrolled passkey to stay idle-expired")
	}
	passkeyEnrolledIDs[passkeyDev.ID] = true
	revived, err := store.CreateWebSessionWithMeta(ctx, &appdevice.WebSessionCreateOptions{
		DeviceID:         passkeyDev.ID,
		LoginMethod:      appdevice.WebLoginMethodPasskey,
		Stay:             true,
		ExemptDeviceIdle: true,
	})
	if err != nil {
		t.Fatalf("expected ExemptDeviceIdle passkey login to revive dormant web device, got %v", err)
	}
	if _, err := store.AuthenticateWebSession(ctx, revived.SessionToken); err != nil {
		t.Fatalf("AuthenticateWebSession after passkey revival: %v", err)
	}

	revokedSess, err := store.CreateWebSessionWithMeta(ctx, &appdevice.WebSessionCreateOptions{
		DeviceID:    passkeyDev.ID,
		LoginMethod: appdevice.WebLoginMethodPasskey,
		Stay:        false,
	})
	if err != nil {
		t.Fatalf("CreateWebSession(scrub): %v", err)
	}
	if _, err := store.RevokeWebSessionByIDWithActor(ctx, principal.OwnerID, revokedSess.Session.SessionID, "Pixel 9", nil); err != nil {
		t.Fatalf("RevokeWebSessionByIDWithActor: %v", err)
	}
	if _, err := store.RecordWebLoginStrike(ctx, appdevice.WebLockoutScopeQRLogin, "203.0.113.5/32", time.Hour, 10*time.Minute, 2); err != nil {
		t.Fatalf("RecordWebLoginStrike: %v", err)
	}
	clk.Advance(8 * 24 * time.Hour)
	if purged, err := store.ScrubExpired(ctx); err != nil || purged == 0 {
		t.Fatalf("ScrubExpired after 8d = (%d, %v), want > 0 purged", purged, err)
	}
	var revCount, lockCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_web_session WHERE session_id = ?`, revokedSess.Session.SessionID).Scan(&revCount); err != nil || revCount != 0 {
		t.Fatalf("expected >7d revoked session scrubbed: count=%d err=%v", revCount, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_web_login_lockout WHERE network_bucket = '203.0.113.5/32'`).Scan(&lockCount); err != nil || lockCount != 0 {
		t.Fatalf("expected expired lockout scrubbed: count=%d err=%v", lockCount, err)
	}
}
