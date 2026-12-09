package appdevice

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/durable"
)

func TestServerIdentity_PersistencePermsChallengeAndAEAD(t *testing.T) {
	dir := t.TempDir()
	id1, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(1): %v", err)
	}
	id2, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(2): %v", err)
	}
	if id1.Fingerprint() != id2.Fingerprint() || !strings.HasPrefix(id1.Fingerprint(), "sha256:") {
		t.Fatalf("fingerprint mismatch: %q vs %q", id1.Fingerprint(), id2.Fingerprint())
	}

	proof, err := id1.SignIdentityChallenge("0123456789abcdef", "HTTPS://Aura.Example.COM:443/")
	if err != nil {
		t.Fatalf("SignIdentityChallenge: %v", err)
	}
	if proof.PublicBaseURL != "https://aura.example.com" {
		t.Fatalf("canonical url = %q", proof.PublicBaseURL)
	}
	if err := VerifyIdentityChallenge(id1.PublicKey(), proof.Nonce, "https://aura.example.com", proof.Signature); err != nil {
		t.Fatalf("VerifyIdentityChallenge: %v", err)
	}
	if err := VerifyIdentityChallenge(id1.PublicKey(), proof.Nonce, "https://evil.example.com", proof.Signature); err == nil {
		t.Fatal("expected verification failure for wrong URL")
	}
	if _, err := id1.SignIdentityChallenge("short", "https://aura.example.com"); err == nil {
		t.Fatal("expected error for short nonce")
	}
	if _, err := id1.SignIdentityChallenge("0123456789ABCDEF", "https://aura.example.com"); err == nil {
		t.Fatal("expected error for uppercase nonce")
	}

	enc, err := id1.EncryptPairingCredential("req1", "dev123456789", "aura_dev_dev123456789_secret")
	if err != nil {
		t.Fatalf("EncryptPairingCredential: %v", err)
	}
	dec, err := id2.DecryptPairingCredential("req1", "dev123456789", enc)
	if err != nil || dec != "aura_dev_dev123456789_secret" {
		t.Fatalf("DecryptPairingCredential = %q, %v", dec, err)
	}
	if _, err := id2.DecryptPairingCredential("req2", "dev123456789", enc); err == nil {
		t.Fatal("expected AAD mismatch failure")
	}

	keyPath := filepath.Join(dir, IdentityFileName)
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if _, err := LoadOrCreateIdentity(dir); err == nil {
		t.Fatal("expected unsafe permissions error")
	}
}

func TestDeviceKeyNormalizationAndUnlockSignatures(t *testing.T) {
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	edSPKI, err := x509.MarshalPKIXPublicKey(edPub)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey ed25519: %v", err)
	}
	normRaw, err := NormalizeDevicePublicKey(KeyAlgEd25519, base64.StdEncoding.EncodeToString(edPub))
	if err != nil {
		t.Fatalf("NormalizeDevicePublicKey ed25519 raw: %v", err)
	}
	normSPKI, err := NormalizeDevicePublicKey(KeyAlgEd25519, base64.StdEncoding.EncodeToString(edSPKI))
	if err != nil {
		t.Fatalf("NormalizeDevicePublicKey ed25519 spki: %v", err)
	}
	if normRaw != normSPKI {
		t.Fatalf("ed25519 normalized mismatch: %q vs %q", normRaw, normSPKI)
	}
	if _, err := NormalizeDevicePublicKey(KeyAlgEd25519, base64.StdEncoding.EncodeToString(ed25519SmallOrderPoints[0][:])); err == nil {
		t.Fatal("expected low-order ed25519 point to be rejected")
	}

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecSPKI, err := x509.MarshalPKIXPublicKey(&ecPriv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey p256: %v", err)
	}
	ecdhPub, err := ecPriv.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("ECDH: %v", err)
	}
	ecNorm1, err := NormalizeDevicePublicKey(KeyAlgECDSAP256, base64.StdEncoding.EncodeToString(ecSPKI))
	if err != nil {
		t.Fatalf("NormalizeDevicePublicKey p256 spki: %v", err)
	}
	ecNorm2, err := NormalizeDevicePublicKey(KeyAlgECDSAP256, base64.StdEncoding.EncodeToString(ecdhPub.Bytes()))
	if err != nil {
		t.Fatalf("NormalizeDevicePublicKey p256 sec1: %v", err)
	}
	if ecNorm1 != ecNorm2 {
		t.Fatalf("p256 normalized mismatch: %q vs %q", ecNorm1, ecNorm2)
	}

	msg, err := BuildUnlockMessage("tok1", "dev123456789", strings.Repeat("a", 64), "", strings.Repeat("b", 64), durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	if _, err := BuildUnlockMessage("tok\x001", "dev123456789", strings.Repeat("a", 64), "", strings.Repeat("b", 64), durable.ApprovalActionApprove); err == nil {
		t.Fatal("expected null byte rejection")
	}

	edSig := ed25519.Sign(edPriv, msg)
	if err := VerifyDeviceUnlockSignature(KeyAlgEd25519, normRaw, msg, SigFormatEd25519, base64.StdEncoding.EncodeToString(edSig)); err != nil {
		t.Fatalf("VerifyDeviceUnlockSignature ed25519: %v", err)
	}

	digest := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, ecPriv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.Sign: %v", err)
	}
	derBytes, err := asn1.Marshal(struct{ R, S *big.Int }{R: r, S: s})
	if err != nil {
		t.Fatalf("asn1.Marshal: %v", err)
	}
	if err := VerifyDeviceUnlockSignature(KeyAlgECDSAP256, ecNorm1, msg, SigFormatASN1DER, base64.StdEncoding.EncodeToString(derBytes)); err != nil {
		t.Fatalf("VerifyDeviceUnlockSignature asn1_der: %v", err)
	}
	if err := VerifyDeviceUnlockSignature(KeyAlgECDSAP256, ecNorm1, msg, SigFormatASN1DER, base64.StdEncoding.EncodeToString(append(derBytes, 0x00))); err == nil {
		t.Fatal("expected trailing ASN.1 bytes to be rejected")
	}
	var p1363 [64]byte
	r.FillBytes(p1363[:32])
	s.FillBytes(p1363[32:])
	if err := VerifyDeviceUnlockSignature(KeyAlgECDSAP256, ecNorm1, msg, SigFormatP1363, base64.StdEncoding.EncodeToString(p1363[:])); err != nil {
		t.Fatalf("VerifyDeviceUnlockSignature p1363: %v", err)
	}
	if err := VerifyDeviceUnlockSignature(KeyAlgECDSAP256, ecNorm1, msg, "", base64.StdEncoding.EncodeToString(p1363[:])); err == nil {
		t.Fatal("expected missing sig_format on ecdsa_p256 to fail")
	}
}
