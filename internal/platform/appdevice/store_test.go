package appdevice_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *stepClock) Timer(_ time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now()
	return ch
}

func openAppDeviceDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "appdevice.db")
	sqlitetest.Seed(t, path, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(t.Context(), path, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestPairingLifecycle_LockoutAtomicClaimUnlockGrantRotateRevoke(t *testing.T) {
	ctx := t.Context()
	db := openAppDeviceDB(t)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	clk := &stepClock{now: time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)}
	approvalStore := durablesqlite.NewApprovalCardStore(db)

	var revokedIDs []string
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 db,
		Identity:           identity,
		ApprovalCards:      approvalStore,
		Clock:              clk.Now,
		MaxDevices:         2,
		PairingCodeTTL:     5 * time.Minute,
		PairingRequestTTL:  10 * time.Minute,
		DeviceIdleExpiry:   24 * time.Hour,
		TokenRotationGrace: 5 * time.Minute,
		CountOwnerPasskeys: func(context.Context, string) (int, error) { return 1, nil },
		OnDeviceRevoked: func(deviceID string) {
			revokedIDs = append(revokedIDs, deviceID)
		},
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})

	setupCode, codeRec, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	codeID, _, ok := strings.Cut(setupCode, "-")
	if !ok || codeID != codeRec.ID {
		t.Fatalf("unexpected setupCode %q", setupCode)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(edPub)

	for i := range 5 {
		_, badErr := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
			SetupCode:             codeID + "-aaaaaaaaaaaaaaaa",
			DeviceName:            "iPhone 16 Pro",
			Platform:              appdevice.PlatformIOS,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          pubB64,
			RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
		})
		if i < 4 && !fault.HasCode(badErr, appdevice.ErrorCodePairingInvalid) {
			t.Fatalf("attempt %d err = %v, want pairing_code_invalid", i+1, badErr)
		}
		if i == 4 && !fault.HasCode(badErr, appdevice.ErrorCodePairingLocked) {
			t.Fatalf("attempt 5 err = %v, want pairing_code_locked", badErr)
		}
	}

	setupCode2, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode 2: %v", err)
	}
	redeemed, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode2,
		DeviceName:            "iPhone 16 Pro",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          pubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, dupErr := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode2,
		DeviceName:            "Second",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          pubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	}); !fault.HasCode(dupErr, appdevice.ErrorCodePairingUsed) {
		t.Fatalf("reuse setup code err = %v, want pairing_code_used", dupErr)
	}

	pendingStatus, err := store.ClaimPairingStatus(ctx, redeemed.Request.ID, redeemed.PollToken)
	if err != nil || pendingStatus.State != appdevice.PairingStatePending {
		t.Fatalf("pendingStatus = %+v, err=%v", pendingStatus, err)
	}

	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         redeemed.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: redeemed.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing approval: %v", err)
	}

	claimed, err := store.ClaimPairingStatus(ctx, redeemed.Request.ID, redeemed.PollToken)
	if err != nil || claimed.State != appdevice.PairingStateApproved || claimed.Credential == "" || claimed.DeviceID == "" {
		t.Fatalf("ClaimPairingStatus = %+v, err=%v", claimed, err)
	}
	if _, err := store.ClaimPairingStatus(ctx, redeemed.Request.ID, redeemed.PollToken); !fault.HasCode(err, appdevice.ErrorCodePairingClaimed) {
		t.Fatalf("second claim err = %v, want credential_already_claimed", err)
	}

	dev, err := store.AuthenticateDevice(ctx, claimed.Credential)
	if err != nil || dev.ID != claimed.DeviceID {
		t.Fatalf("AuthenticateDevice = %+v, err=%v", dev, err)
	}

	grantReq, grantCard, err := store.CreateGrantRequest(ctx, dev.ID, []string{appdevice.CapabilityVoice, appdevice.CapabilityNotifications}, "cli:owner")
	if err != nil || grantReq == nil || grantCard == nil {
		t.Fatalf("CreateGrantRequest: %v", err)
	}
	chal, err := store.IssueApprovalChallenge(ctx, grantCard.TokenID, dev.ID, grantCard.ArgumentsDigest, grantCard.PreviewDigest)
	if err != nil {
		t.Fatalf("IssueApprovalChallenge: %v", err)
	}
	msg, err := appdevice.BuildUnlockMessage(grantCard.TokenID, dev.ID, grantCard.ArgumentsDigest, grantCard.PreviewDigest, chal.Nonce, durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	sig := ed25519.Sign(edPriv, msg)
	proof := &durable.ApprovalUnlockProof{
		Nonce:        chal.Nonce,
		SigFormat:    appdevice.SigFormatEd25519,
		SignatureB64: base64.StdEncoding.EncodeToString(sig),
	}
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         grantCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelApp,
		Actor:           principal.OwnerID,
		DeviceID:        dev.ID,
		DeviceLabel:     dev.Name,
		ArgumentsDigest: grantCard.ArgumentsDigest,
		CheckDigest:     true,
		UnlockProof:     proof,
	}); err != nil {
		t.Fatalf("Resolve grant with unlock proof: %v", err)
	}
	updatedDev, _, err := store.GetDevice(ctx, dev.ID)
	if err != nil || !updatedDev.HasCapability(appdevice.CapabilityVoice) || !updatedDev.HasCapability(appdevice.CapabilityNotifications) {
		t.Fatalf("updatedDev caps = %v, err=%v", updatedDev.Capabilities, err)
	}

	if err := store.VerifyAndConsume(ctx, &durable.ApprovalUnlockVerifyRequest{
		TokenID:         grantCard.TokenID,
		DeviceID:        dev.ID,
		Action:          durable.ApprovalActionApprove,
		ArgumentsDigest: grantCard.ArgumentsDigest,
		PreviewDigest:   grantCard.PreviewDigest,
		Proof:           proof,
	}); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("replayed unlock proof err = %v, want unlock_proof_invalid", err)
	}

	rot1, err := store.RotateDeviceCredential(ctx, dev.ID, "rot-key-1")
	if err != nil {
		t.Fatalf("RotateDeviceCredential 1: %v", err)
	}
	rot2, err := store.RotateDeviceCredential(ctx, dev.ID, "rot-key-1")
	if err != nil {
		t.Fatalf("RotateDeviceCredential idempotent retry: %v", err)
	}
	if rot2.CredentialVersion != rot1.CredentialVersion {
		t.Fatalf("idempotent rotate bumped version: %d vs %d", rot2.CredentialVersion, rot1.CredentialVersion)
	}
	if _, err := store.AuthenticateDevice(ctx, claimed.Credential); err != nil {
		t.Fatalf("old credential should remain valid during grace: %v", err)
	}
	if _, err := store.AuthenticateDevice(ctx, rot2.Credential); err != nil {
		t.Fatalf("rotated credential failed auth: %v", err)
	}
	clk.Advance(6 * time.Minute)
	if _, err := store.AuthenticateDevice(ctx, claimed.Credential); !fault.HasCode(err, appdevice.ErrorCodeDeviceUnauthorized) {
		t.Fatalf("expired previous credential err = %v, want device_unauthorized", err)
	}
	if _, err := store.AuthenticateDevice(ctx, rot2.Credential); err != nil {
		t.Fatalf("current credential failed after grace: %v", err)
	}

	clk.Advance(25 * time.Hour)
	if _, err := store.AuthenticateDevice(ctx, rot2.Credential); !fault.HasCode(err, appdevice.ErrorCodeDeviceIdleExpired) {
		t.Fatalf("idle expired err = %v, want device_idle_expired", err)
	}

	if _, err := store.RevokeDevice(ctx, dev.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	if len(revokedIDs) != 1 || revokedIDs[0] != dev.ID {
		t.Fatalf("revoked callback = %v, want [%s]", revokedIDs, dev.ID)
	}
	if _, err := store.AuthenticateDevice(ctx, rot2.Credential); !fault.HasCode(err, appdevice.ErrorCodeDeviceRevoked) {
		t.Fatalf("revoked auth err = %v, want device_revoked", err)
	}
}

func TestPairingCancelAndUnclaimedExpiryPreventGhostDevices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	baseTime := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	clk := &stepClock{now: baseTime}

	db := openAppDeviceDB(t)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	var revokedIDs []string
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                db,
		Identity:          identity,
		ApprovalCards:     cards,
		Clock:             clk.Now,
		PairingCodeTTL:    5 * time.Minute,
		PairingRequestTTL: 10 * time.Minute,
		OnDeviceRevoked: func(deviceID string) {
			revokedIDs = append(revokedIDs, deviceID)
		},
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clk,
		UnlockVerifier: store,
		SettlementHook: store,
	})

	newRedeem := func(name string) *appdevice.RedeemPairingResult {
		t.Helper()
		code, _, cErr := store.CreatePairingCode(ctx, principal.OwnerID, "owner:test")
		if cErr != nil {
			t.Fatalf("CreatePairingCode: %v", cErr)
		}
		pub, _, kErr := ed25519.GenerateKey(rand.Reader)
		if kErr != nil {
			t.Fatalf("GenerateKey: %v", kErr)
		}
		res, rErr := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
			SetupCode:             code,
			DeviceName:            name,
			Platform:              appdevice.PlatformWeb,
			PublicKeyAlg:          appdevice.KeyAlgEd25519,
			PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
			RequestedCapabilities: []string{appdevice.CapabilityChat},
		})
		if rErr != nil {
			t.Fatalf("RedeemPairingCode: %v", rErr)
		}
		return res
	}

	t.Run("cancel pending expires request, cancels approval card, and blocks late approval", func(t *testing.T) {
		redeem := newRedeem("Abandoned Browser")
		if _, _, err := store.CancelPairingRequest(ctx, redeem.Request.ID, "wrong-poll-token"); !fault.HasCode(err, appdevice.ErrorCodeDeviceUnauthorized) {
			t.Fatalf("wrong poll token cancel err = %v, want device_unauthorized", err)
		}
		status, closedCard, err := store.CancelPairingRequest(ctx, redeem.Request.ID, redeem.PollToken)
		if err != nil {
			t.Fatalf("CancelPairingRequest pending: %v", err)
		}
		if status.State != appdevice.PairingStateExpired {
			t.Fatalf("status.State = %q, want expired", status.State)
		}
		if closedCard == nil || closedCard.State != durable.ApprovalCardStateCancelled {
			t.Fatalf("closedCard = %+v, want cancelled card", closedCard)
		}

		if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
			TokenID:         redeem.ApprovalCard.TokenID,
			Action:          durable.ApprovalActionApprove,
			Channel:         durable.ApprovalChannelDiscord,
			Actor:           principal.OwnerID,
			ArgumentsDigest: redeem.ApprovalCard.ArgumentsDigest,
			CheckDigest:     true,
		}); !fault.HasCode(err, durablesqlite.ErrorCodeRunTerminal) {
			t.Fatalf("late Resolve err = %v, want run_terminal", err)
		}
		devs, err := store.ListDevices(ctx, principal.OwnerID)
		if err != nil {
			t.Fatalf("ListDevices: %v", err)
		}
		for _, d := range devs {
			if d.Name == "Abandoned Browser" {
				t.Fatalf("cancelled pairing created ghost device %s", d.ID)
			}
		}
	})

	t.Run("cancel approved but unclaimed revokes ghost device", func(t *testing.T) {
		redeem := newRedeem("Race Browser")
		if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
			TokenID:         redeem.ApprovalCard.TokenID,
			Action:          durable.ApprovalActionApprove,
			Channel:         durable.ApprovalChannelDiscord,
			Actor:           principal.OwnerID,
			ArgumentsDigest: redeem.ApprovalCard.ArgumentsDigest,
			CheckDigest:     true,
		}); err != nil {
			t.Fatalf("Resolve approve: %v", err)
		}
		prBefore, found, err := store.GetPairingRequestByCodeID(ctx, redeem.Request.PairingCodeID)
		if err != nil || !found || prBefore.DeviceID == "" {
			t.Fatalf("GetPairingRequestByCodeID = (%+v, %v, %v)", prBefore, found, err)
		}
		ghostID := prBefore.DeviceID

		status, _, err := store.CancelPairingRequest(ctx, redeem.Request.ID, redeem.PollToken)
		if err != nil || status.State != appdevice.PairingStateExpired {
			t.Fatalf("CancelPairingRequest approved = (%+v, %v)", status, err)
		}
		dev, ok, err := store.GetDevice(ctx, ghostID)
		if err != nil || !ok {
			t.Fatalf("GetDevice(%s) = (%+v, %v, %v)", ghostID, dev, ok, err)
		}
		if dev.Active() {
			t.Fatalf("unclaimed device %s remained active after cancel", ghostID)
		}
	})

	t.Run("cancel after claim returns pairing_claimed and keeps device active", func(t *testing.T) {
		redeem := newRedeem("Claimed Browser")
		if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
			TokenID:         redeem.ApprovalCard.TokenID,
			Action:          durable.ApprovalActionApprove,
			Channel:         durable.ApprovalChannelDiscord,
			Actor:           principal.OwnerID,
			ArgumentsDigest: redeem.ApprovalCard.ArgumentsDigest,
			CheckDigest:     true,
		}); err != nil {
			t.Fatalf("Resolve approve: %v", err)
		}
		claimed, err := store.ClaimPairingStatus(ctx, redeem.Request.ID, redeem.PollToken)
		if err != nil || claimed.DeviceID == "" {
			t.Fatalf("ClaimPairingStatus = (%+v, %v)", claimed, err)
		}
		if _, _, err := store.CancelPairingRequest(ctx, redeem.Request.ID, redeem.PollToken); !fault.HasCode(err, appdevice.ErrorCodePairingClaimed) {
			t.Fatalf("cancel after claim err = %v, want pairing_claimed", err)
		}
		dev, ok, err := store.GetDevice(ctx, claimed.DeviceID)
		if err != nil || !ok || !dev.Active() {
			t.Fatalf("claimed device should stay active: (%+v, %v, %v)", dev, ok, err)
		}
	})

	t.Run("expired unclaimed approved pairing revokes ghost device via ClaimPairingStatus and ScrubExpired", func(t *testing.T) {
		redeemClaim := newRedeem("Expired Claim Browser")
		redeemScrub := newRedeem("Expired Scrub Browser")
		redeemPending := newRedeem("Expired Pending Browser")

		for _, r := range []*appdevice.RedeemPairingResult{redeemClaim, redeemScrub} {
			if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
				TokenID:         r.ApprovalCard.TokenID,
				Action:          durable.ApprovalActionApprove,
				Channel:         durable.ApprovalChannelDiscord,
				Actor:           principal.OwnerID,
				ArgumentsDigest: r.ApprovalCard.ArgumentsDigest,
				CheckDigest:     true,
			}); err != nil {
				t.Fatalf("Resolve approve: %v", err)
			}
		}
		prClaim, _, err := store.GetPairingRequestByCodeID(ctx, redeemClaim.Request.PairingCodeID)
		if err != nil {
			t.Fatalf("GetPairingRequestByCodeID claim: %v", err)
		}
		prScrub, _, err := store.GetPairingRequestByCodeID(ctx, redeemScrub.Request.PairingCodeID)
		if err != nil {
			t.Fatalf("GetPairingRequestByCodeID scrub: %v", err)
		}

		clk.Advance(11 * time.Minute)

		expiredStatus, err := store.ClaimPairingStatus(ctx, redeemClaim.Request.ID, redeemClaim.PollToken)
		if err != nil || expiredStatus.State != appdevice.PairingStateExpired {
			t.Fatalf("ClaimPairingStatus after expiry = (%+v, %v)", expiredStatus, err)
		}
		devClaim, _, err := store.GetDevice(ctx, prClaim.DeviceID)
		if err != nil || devClaim.Active() {
			t.Fatalf("expired unclaimed device %s remained active after ClaimPairingStatus", prClaim.DeviceID)
		}

		if _, err := store.ScrubExpired(ctx); err != nil {
			t.Fatalf("ScrubExpired: %v", err)
		}
		devScrub, _, err := store.GetDevice(ctx, prScrub.DeviceID)
		if err != nil || devScrub.Active() {
			t.Fatalf("expired unclaimed device %s remained active after ScrubExpired", prScrub.DeviceID)
		}
		pendingCard, found, err := cards.GetCardByToken(ctx, redeemPending.ApprovalCard.TokenID)
		if err != nil || !found || pendingCard.State != durable.ApprovalCardStateExpired {
			t.Fatalf("pending card after ScrubExpired = (%+v, %v, %v), want expired", pendingCard, found, err)
		}
		if len(revokedIDs) < 3 {
			t.Fatalf("expected OnDeviceRevoked to fire for unclaimed devices, got %v", revokedIDs)
		}
	})
}
