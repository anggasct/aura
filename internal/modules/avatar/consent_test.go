package avatar_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

type stubDeviceKeyLookup struct {
	mu      sync.Mutex
	devices map[string]avatar.OwnerDeviceKey
}

func (s *stubDeviceKeyLookup) GetOwnerDevice(_ context.Context, ownerID, deviceID string) (avatar.OwnerDeviceKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[ownerID+"/"+deviceID]
	if !ok {
		return avatar.OwnerDeviceKey{}, fault.New(avatar.ErrorCodeNotFound, "device not found")
	}
	return dev, nil
}

type recordingBroadcaster struct {
	mu       sync.Mutex
	profiles []avatar.Profile
}

func (r *recordingBroadcaster) PublishProfileUpdated(_ string, profile *avatar.Profile) {
	if profile == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.profiles = append(r.profiles, *profile)
}

func TestAvatarAntiImpersonationAndConsentLifecycle(t *testing.T) {
	ctx := t.Context()
	db := openAvatarTestDB(t)
	fixedNow := time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC)
	now := func() time.Time { return fixedNow }
	signedAt := fixedNow.Format(time.RFC3339Nano)

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	ecdhPub, err := ecPriv.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("ecdsa ecdh pub: %v", err)
	}

	keys := &stubDeviceKeyLookup{
		devices: map[string]avatar.OwnerDeviceKey{
			"owner/dev-ed": {
				DeviceID:     "dev-ed",
				OwnerID:      "owner",
				PublicKeyAlg: appdevice.KeyAlgEd25519,
				PublicKeyB64: base64.StdEncoding.EncodeToString(edPub),
			},
			"owner/dev-ec": {
				DeviceID:     "dev-ec",
				OwnerID:      "owner",
				PublicKeyAlg: appdevice.KeyAlgECDSAP256,
				PublicKeyB64: base64.StdEncoding.EncodeToString(ecdhPub.Bytes()),
			},
		},
	}
	broadcaster := &recordingBroadcaster{}

	mod, err := avatar.New(&avatar.ModuleDeps{
		DB:          db,
		DeviceKeys:  keys,
		Broadcaster: broadcaster,
		Now:         now,
	})
	if err != nil {
		t.Fatalf("avatar.New: %v", err)
	}
	svc := mod.Service()

	realPerson := avatar.LikenessRealPerson
	_, err = svc.SetProfile(ctx, "owner", &avatar.SetProfileRequest{
		AgentID:       "main",
		LikenessClass: &realPerson,
	})
	if !fault.HasCode(err, avatar.ErrorCodeLikenessConsentRequired) {
		t.Fatalf("expected avatar_likeness_consent_required without consent_id, got %v", err)
	}

	publicFigure := avatar.LikenessPublicFigure
	_, err = svc.SetProfile(ctx, "owner", &avatar.SetProfileRequest{
		AgentID:       "main",
		LikenessClass: &publicFigure,
	})
	if !fault.HasCode(err, avatar.ErrorCodeImpersonationRefused) {
		t.Fatalf("expected avatar_impersonation_refused for public figure, got %v", err)
	}

	stmtHashSum := sha256.Sum256([]byte("I consent to stylized avatar representation of my own likeness."))
	stmtHash := hex.EncodeToString(stmtHashSum[:])

	chForged, err := svc.IssueConsentChallenge("owner", "dev-ed")
	if err != nil {
		t.Fatalf("IssueConsentChallenge forged: %v", err)
	}

	_, err = svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.LikenessPublicFigure,
		SubjectLabel:           "Famous Person",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ed",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
		ChallengeNonce:         chForged.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      true,
	})
	if !fault.HasCode(err, avatar.ErrorCodeImpersonationRefused) {
		t.Fatalf("expected avatar_impersonation_refused for public_figure consent, got %v", err)
	}

	_, err = svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner Self",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ed",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
		ChallengeNonce:         chForged.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      true,
	})
	if !fault.HasCode(err, avatar.ErrorCodeConsentSignatureInvalid) {
		t.Fatalf("expected avatar_consent_signature_invalid for forged ed25519 signature, got %v", err)
	}

	chEd, err := svc.IssueConsentChallenge("owner", "dev-ed")
	if err != nil {
		t.Fatalf("IssueConsentChallenge ed: %v", err)
	}
	msgEd, err := avatar.BuildConsentMessage("owner", avatar.SubjectSelfOwner, "Owner Self", stmtHash, "dev-ed", chEd.Nonce, signedAt, true)
	if err != nil {
		t.Fatalf("BuildConsentMessage: %v", err)
	}
	validEdSig := ed25519.Sign(edPriv, msgEd)

	_, err = svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner Self",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ed",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(validEdSig),
		ChallengeNonce:         chEd.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      false,
	})
	if !fault.HasCode(err, avatar.ErrorCodeLikenessConsentRequired) {
		t.Fatalf("expected avatar_likeness_consent_required when biometric_verified=false, got %v", err)
	}

	_, err = svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner Self",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ed",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(validEdSig),
		ChallengeNonce:         chEd.Nonce,
		SignedAt:               fixedNow.Add(-10 * time.Minute).Format(time.RFC3339Nano),
		BiometricVerified:      true,
	})
	if !fault.HasCode(err, avatar.ErrorCodeConsentSignatureInvalid) {
		t.Fatalf("expected avatar_consent_signature_invalid for stale signed_at, got %v", err)
	}

	recEd, err := svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner Self",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ed",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(validEdSig),
		ChallengeNonce:         chEd.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      true,
	})
	if err != nil {
		t.Fatalf("RecordConsent ed25519: %v", err)
	}

	_, err = svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner Self",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ed",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(validEdSig),
		ChallengeNonce:         chEd.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      true,
	})
	if !fault.HasCode(err, avatar.ErrorCodeConsentSignatureInvalid) {
		t.Fatalf("expected replay of single-use challenge nonce to fail with avatar_consent_signature_invalid, got %v", err)
	}

	chEc, err := svc.IssueConsentChallenge("owner", "dev-ec")
	if err != nil {
		t.Fatalf("IssueConsentChallenge ec: %v", err)
	}
	msgEc, err := avatar.BuildConsentMessage("owner", avatar.SubjectConsentedThirdParty, "Partner", stmtHash, "dev-ec", chEc.Nonce, signedAt, true)
	if err != nil {
		t.Fatalf("BuildConsentMessage ec: %v", err)
	}
	digestEc := sha256.Sum256(msgEc)
	derSig, err := ecdsa.SignASN1(rand.Reader, ecPriv, digestEc[:])
	if err != nil {
		t.Fatalf("ecdsa sign: %v", err)
	}
	if _, err := svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectConsentedThirdParty,
		SubjectLabel:           "Partner",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-ec",
		OwnerSignatureAlg:      avatar.SigAlgECDSAP256,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(derSig),
		ChallengeNonce:         chEc.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      true,
	}); err != nil {
		t.Fatalf("RecordConsent ecdsa_p256: %v", err)
	}

	customPreset := avatar.PresetCustomStylized
	consentID := recEd.ID
	profile, err := svc.SetProfile(ctx, "owner", &avatar.SetProfileRequest{
		AgentID:       "main",
		PresetID:      &customPreset,
		LikenessClass: &realPerson,
		ConsentID:     &consentID,
	})
	if err != nil {
		t.Fatalf("SetProfile with valid consent: %v", err)
	}
	if profile.ConsentID != recEd.ID || profile.LikenessClass != avatar.LikenessRealPerson {
		t.Fatalf("unexpected real_person profile: %+v", profile)
	}

	revoked, affected, err := svc.RevokeConsent(ctx, "owner", recEd.ID)
	if err != nil {
		t.Fatalf("RevokeConsent: %v", err)
	}
	if revoked.RevokedAt.IsZero() {
		t.Fatalf("expected revoked_at to be set")
	}
	if len(affected) != 1 || affected[0].AgentID != "main" || affected[0].PresetID != avatar.PresetObsidianOrb || affected[0].ConsentID != "" {
		t.Fatalf("expected dependent persona reset to obsidian_orb, got %+v", affected)
	}

	afterRevoke, err := svc.GetProfile(ctx, "owner", "main")
	if err != nil {
		t.Fatalf("GetProfile after revoke: %v", err)
	}
	if afterRevoke.PresetID != avatar.PresetObsidianOrb || afterRevoke.LikenessClass != avatar.LikenessSyntheticAI || afterRevoke.ConsentID != "" {
		t.Fatalf("expected persisted reset profile, got %+v", afterRevoke)
	}

	_, err = svc.SetProfile(ctx, "owner", &avatar.SetProfileRequest{
		AgentID:       "main",
		LikenessClass: &realPerson,
		ConsentID:     &consentID,
	})
	if !fault.HasCode(err, avatar.ErrorCodeConsentRevoked) {
		t.Fatalf("expected avatar_consent_revoked when reusing revoked consent, got %v", err)
	}

	broadcaster.mu.Lock()
	broadcastCount := len(broadcaster.profiles)
	lastBroadcast := broadcaster.profiles[broadcastCount-1]
	broadcaster.mu.Unlock()
	if broadcastCount < 2 || lastBroadcast.PresetID != avatar.PresetObsidianOrb {
		t.Fatalf("expected avatar.profile.updated broadcast after revoke, count=%d last=%+v", broadcastCount, lastBroadcast)
	}
}
