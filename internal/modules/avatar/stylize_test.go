package avatar_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			switch {
			case y < h/3:
				img.Set(x, y, color.RGBA{R: 12, G: 14, B: 18, A: 255})
			case y < (2*h)/3:
				img.Set(x, y, color.RGBA{R: 40, G: 180, B: 220, A: 255})
			default:
				img.Set(x, y, color.RGBA{R: 220, G: 245, B: 255, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestAvatarStylizeImageUntrustedInputGuard(t *testing.T) {
	ctx := t.Context()
	db := openAvatarTestDB(t)
	now := func() time.Time { return time.Date(2026, 12, 19, 19, 15, 0, 0, time.UTC) }

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	keys := &stubDeviceKeyLookup{
		devices: map[string]avatar.OwnerDeviceKey{
			"owner/dev-1": {
				DeviceID:     "dev-1",
				OwnerID:      "owner",
				PublicKeyAlg: appdevice.KeyAlgEd25519,
				PublicKeyB64: base64.StdEncoding.EncodeToString(edPub),
			},
		},
	}

	mod, err := avatar.New(&avatar.ModuleDeps{
		DB:         db,
		DeviceKeys: keys,
		Now:        now,
	})
	if err != nil {
		t.Fatalf("avatar.New: %v", err)
	}
	svc := mod.Service()

	_, err = svc.StylizeImage(ctx, "owner", &avatar.StylizeImageRequest{
		AgentID:      "main",
		ImageBytes:   []byte("<html><script>alert(1)</script></html>"),
		DeclaredMIME: "image/png",
	})
	if !fault.HasCode(err, avatar.ErrorCodeImageRejected) {
		t.Fatalf("expected avatar_image_rejected for polyglot html payload, got %v", err)
	}

	oversized := make([]byte, avatar.MaxStylizeImageBytes+16)
	_, err = svc.StylizeImage(ctx, "owner", &avatar.StylizeImageRequest{
		AgentID:      "main",
		ImageBytes:   oversized,
		DeclaredMIME: "image/png",
	})
	if !fault.HasCode(err, avatar.ErrorCodeImageRejected) {
		t.Fatalf("expected avatar_image_rejected for oversized payload, got %v", err)
	}

	bombPNG := makeTestPNG(t, avatar.MaxStylizeDimension+64, 64)
	_, err = svc.StylizeImage(ctx, "owner", &avatar.StylizeImageRequest{
		AgentID:      "main",
		ImageBytes:   bombPNG,
		DeclaredMIME: "image/png",
	})
	if !fault.HasCode(err, avatar.ErrorCodeImageRejected) {
		t.Fatalf("expected avatar_image_rejected for over-dimension png, got %v", err)
	}

	validPNG := makeTestPNG(t, 64, 64)
	_, err = svc.StylizeImage(ctx, "owner", &avatar.StylizeImageRequest{
		AgentID:            "main",
		ImageBytes:         validPNG,
		DeclaredMIME:       "image/png",
		ContainsRealPerson: true,
	})
	if !fault.HasCode(err, avatar.ErrorCodeLikenessConsentRequired) {
		t.Fatalf("expected avatar_likeness_consent_required for unconsented real-person image, got %v", err)
	}

	stmtSum := sha256.Sum256([]byte("owner consent statement"))
	stmtHash := hex.EncodeToString(stmtSum[:])
	ch, err := svc.IssueConsentChallenge("owner", "dev-1")
	if err != nil {
		t.Fatalf("IssueConsentChallenge: %v", err)
	}
	signedAt := now().Format(time.RFC3339Nano)
	msg, err := avatar.BuildConsentMessage("owner", avatar.SubjectSelfOwner, "Owner", stmtHash, "dev-1", ch.Nonce, signedAt, true)
	if err != nil {
		t.Fatalf("BuildConsentMessage: %v", err)
	}
	consent, err := svc.RecordConsent(ctx, "owner", &avatar.RecordConsentRequest{
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner",
		ConsentStatementSHA256: stmtHash,
		OwnerDeviceID:          "dev-1",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, msg)),
		ChallengeNonce:         ch.Nonce,
		SignedAt:               signedAt,
		BiometricVerified:      true,
	})
	if err != nil {
		t.Fatalf("RecordConsent: %v", err)
	}

	profile, err := svc.StylizeImage(ctx, "owner", &avatar.StylizeImageRequest{
		AgentID:            "main",
		ImageBytes:         validPNG,
		DeclaredMIME:       "image/png",
		ContainsRealPerson: true,
		ConsentID:          consent.ID,
	})
	if err != nil {
		t.Fatalf("StylizeImage consented: %v", err)
	}
	if profile.PresetID != avatar.PresetCustomStylized || profile.RigManifest.Schema != avatar.RigSchemaV1 {
		t.Fatalf("unexpected stylized profile: %+v", profile)
	}
	rawManifest, err := json.Marshal(profile.RigManifest)
	if err != nil {
		t.Fatalf("marshal rig manifest: %v", err)
	}
	if len(rawManifest) > avatar.MaxManifestBytes {
		t.Fatalf("rig manifest exceeds 32 KiB: %d", len(rawManifest))
	}
	if bytes.Contains(rawManifest, validPNG[:8]) {
		t.Fatalf("raw PNG bytes leaked into rig manifest")
	}
}
