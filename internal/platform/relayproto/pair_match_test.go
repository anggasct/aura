package relayproto_test

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/relayproto"
)

type pairMatchVectorFile struct {
	Version int               `json:"version"`
	Domain  string            `json:"domain"`
	Vectors []pairMatchVector `json:"vectors"`
}

type pairMatchVector struct {
	Name              string `json:"name"`
	RequestID         string `json:"request_id"`
	KeyAlg            string `json:"key_alg"`
	Encoding          string `json:"encoding"`
	PublicKeyB64      string `json:"public_key_b64"`
	ServerFingerprint string `json:"server_fingerprint"`
	ExpectedSHA256Hex string `json:"expected_sha256_hex"`
	ExpectedNumber    string `json:"expected_number"`
}

func TestPairMatchNumberGoldenVectors(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "pair-match-vectors.json"))
	if err != nil {
		t.Fatalf("read pair-match-vectors.json: %v", err)
	}
	var vf pairMatchVectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("unmarshal pair-match-vectors.json: %v", err)
	}
	if vf.Version != 1 || vf.Domain != "aura-pair-match-v1" || len(vf.Vectors) < 6 {
		t.Fatalf("unexpected vector file header: version=%d domain=%q count=%d", vf.Version, vf.Domain, len(vf.Vectors))
	}

	hasHighBit := false
	seenEd := map[string]string{}
	seenP256 := map[string]string{}
	for _, v := range vf.Vectors {
		got, err := relayproto.PairMatchNumberFromBase64(v.RequestID, v.KeyAlg, v.PublicKeyB64, v.ServerFingerprint)
		if err != nil {
			t.Fatalf("vector %s: PairMatchNumberFromBase64: %v", v.Name, err)
		}
		if got != v.ExpectedNumber {
			t.Errorf("vector %s: got %q, want %q", v.Name, got, v.ExpectedNumber)
		}
		if len(got) != 2 || got < "10" || got > "99" {
			t.Errorf("vector %s: number %q outside 10..99", v.Name, got)
		}
		sumBytes, err := hex.DecodeString(v.ExpectedSHA256Hex)
		if err != nil || len(sumBytes) != sha256.Size {
			t.Fatalf("vector %s: invalid expected_sha256_hex %q", v.Name, v.ExpectedSHA256Hex)
		}
		if sumBytes[0] >= 0x80 {
			hasHighBit = true
		}
		if v.Name == "ed25519_raw" || v.Name == "ed25519_spki_der" || v.Name == "ed25519_uppercase_normalized" {
			seenEd[v.Name] = got
		}
		if v.Name == "ecdsa_p256_raw" || v.Name == "ecdsa_p256_spki_der" {
			seenP256[v.Name] = got
		}
	}
	if !hasHighBit {
		t.Fatal("golden vectors must include a high-bit SHA-256 vector (>= 0x80) to test unsigned 64-bit math")
	}
	if seenEd["ed25519_raw"] == "" || seenEd["ed25519_raw"] != seenEd["ed25519_spki_der"] || seenEd["ed25519_raw"] != seenEd["ed25519_uppercase_normalized"] {
		t.Fatalf("ed25519 raw/spki/uppercase mismatch: %+v", seenEd)
	}
	if seenP256["ecdsa_p256_raw"] == "" || seenP256["ecdsa_p256_raw"] != seenP256["ecdsa_p256_spki_der"] {
		t.Fatalf("ecdsa_p256 raw/spki mismatch: %+v", seenP256)
	}
}

func TestPairMatchNumberRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	edSeed := sha256.Sum256([]byte("invalid-input-test-ed25519"))
	edPub, ok := ed25519.NewKeyFromSeed(edSeed[:]).Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("unexpected ed25519 public key type")
	}
	fp := "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	if _, err := relayproto.PairMatchNumber("", "ed25519", edPub, fp); err == nil {
		t.Fatal("expected error for empty request_id")
	}
	if _, err := relayproto.PairMatchNumber("req\x001", "ed25519", edPub, fp); err == nil {
		t.Fatal("expected error for NUL in request_id")
	}
	if _, err := relayproto.PairMatchNumber("req1", "rsa", edPub, fp); err == nil {
		t.Fatal("expected error for unsupported key_alg")
	}
	if _, err := relayproto.PairMatchNumber("req1", "ed25519", edPub[:16], fp); err == nil {
		t.Fatal("expected error for short ed25519 key")
	}
	if _, err := relayproto.PairMatchNumber("req1", "ecdsa_p256", make([]byte, 65), fp); err == nil {
		t.Fatal("expected error for invalid P-256 point")
	}
	if _, err := relayproto.PairMatchNumber("req1", "ed25519", edPub, ""); err == nil {
		t.Fatal("expected error for empty server_fingerprint")
	}

	p256Seed := sha256.Sum256([]byte("invalid-input-test-p256"))
	p256Key, err := ecdh.P256().NewPrivateKey(p256Seed[:])
	if err != nil {
		t.Fatalf("p256 key: %v", err)
	}
	rawP256 := p256Key.PublicKey().Bytes()
	ecPub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(rawP256[1:33]),
		Y:     new(big.Int).SetBytes(rawP256[33:65]),
	}
	spkiP256, err := x509.MarshalPKIXPublicKey(ecPub)
	if err != nil {
		t.Fatalf("marshal p256 spki: %v", err)
	}
	n1, err := relayproto.PairMatchNumber("req_p256", "ecdsa_p256", rawP256, fp)
	if err != nil {
		t.Fatalf("PairMatchNumber raw: %v", err)
	}
	n2, err := relayproto.PairMatchNumber("req_p256", "ecdsa_p256", spkiP256, fp)
	if err != nil {
		t.Fatalf("PairMatchNumber spki: %v", err)
	}
	if n1 != n2 {
		t.Fatalf("raw %q != spki %q", n1, n2)
	}
	var sum [sha256.Size]byte
	h := sha256.New()
	_, _ = h.Write([]byte("aura-pair-match-v1\x00req_p256\x00ecdsa_p256\x00"))
	_, _ = h.Write(rawP256)
	_, _ = h.Write([]byte("\x00" + fp))
	h.Sum(sum[:0])
	wantVal := binary.BigEndian.Uint64(sum[:8])%90 + 10
	if got := base64.StdEncoding.EncodeToString(rawP256); got == "" || n1 != string([]byte{byte('0' + wantVal/10), byte('0' + wantVal%10)}) {
		t.Fatalf("direct formula mismatch: got %q want %d", n1, wantVal)
	}
}
