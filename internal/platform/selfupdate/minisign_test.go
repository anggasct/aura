package selfupdate_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"testing"

	"golang.org/x/crypto/blake2b"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/selfupdate"
)

type testMinisignKey struct {
	keyID  [8]byte
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubB64 string
}

func generateTestMinisignKey(t *testing.T) testMinisignKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	var keyID [8]byte
	if _, err := rand.Read(keyID[:]); err != nil {
		t.Fatalf("generate key id: %v", err)
	}
	return testMinisignKey{
		keyID:  keyID,
		pub:    pub,
		priv:   priv,
		pubB64: encodeMinisignPubKey(keyID, pub),
	}
}

func encodeMinisignPubKey(keyID [8]byte, pub []byte) string {
	raw := make([]byte, 0, 42)
	raw = append(raw, 'E', 'd')
	raw = append(raw, keyID[:]...)
	raw = append(raw, pub...)
	return base64.StdEncoding.EncodeToString(raw)
}

func formatTrustedComment(repo, tag, version, commit, profile string, ts int64) string {
	return fmt.Sprintf("aura-release-v1 repo=%s tag=%s version=%s commit=%s profile=%s timestamp=%d",
		repo, tag, version, commit, profile, ts)
}

func signTestMinisign(t *testing.T, key testMinisignKey, payload []byte, trustedComment string, prehashed bool) []byte {
	t.Helper()
	algo := [2]byte{'E', 'd'}
	msg := payload
	if prehashed {
		algo = [2]byte{'E', 'D'}
		sum := blake2b.Sum512(payload)
		msg = sum[:]
	}
	primarySig := ed25519.Sign(key.priv, msg)
	primaryBlock := make([]byte, 0, 74)
	primaryBlock = append(primaryBlock, algo[0], algo[1])
	primaryBlock = append(primaryBlock, key.keyID[:]...)
	primaryBlock = append(primaryBlock, primarySig...)

	globalMsg := make([]byte, 0, len(primarySig)+len(trustedComment))
	globalMsg = append(globalMsg, primarySig...)
	globalMsg = append(globalMsg, trustedComment...)
	globalSig := ed25519.Sign(key.priv, globalMsg)

	return []byte(fmt.Sprintf("untrusted comment: signature from aura test key\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(primaryBlock),
		trustedComment,
		base64.StdEncoding.EncodeToString(globalSig),
	))
}

func TestVerifyMinisignReleasePureAndPrehashed(t *testing.T) {
	t.Parallel()
	key := generateTestMinisignKey(t)
	payload := []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  aura-linux-amd64.tar.gz\n")
	comment := formatTrustedComment("anggasct/aura", "v0.4.0", "v0.4.0", "fc29484e11111111111111111111111111111111", "native-linux", 1766534400)
	expect := selfupdate.TrustedCommentExpectation{
		Repo:    "anggasct/aura",
		Tag:     "v0.4.0",
		Commit:  "fc29484e",
		Profile: "native-linux",
	}

	for _, tc := range []struct {
		name      string
		prehashed bool
		pubFormat string
	}{
		{name: "pure Ed raw base64", prehashed: false, pubFormat: key.pubB64},
		{name: "prehashed ED raw base64", prehashed: true, pubFormat: key.pubB64},
		{name: "prehashed ED two-line pub file", prehashed: true, pubFormat: "untrusted comment: minisign public key\n" + key.pubB64 + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sig := signTestMinisign(t, key, payload, comment, tc.prehashed)
			got, err := selfupdate.VerifyMinisignRelease(tc.pubFormat, sig, payload, expect)
			if err != nil {
				t.Fatalf("VerifyMinisignRelease: %v", err)
			}
			if got.Repo != "anggasct/aura" || got.Tag != "v0.4.0" || got.Profile != "native-linux" || got.Timestamp != 1766534400 {
				t.Fatalf("unexpected trusted comment: %+v", got)
			}
		})
	}
}

func TestVerifyMinisignReleaseRejectsTamperingAndMismatches(t *testing.T) {
	t.Parallel()
	key := generateTestMinisignKey(t)
	otherKey := generateTestMinisignKey(t)
	payload := []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  aura-linux-amd64.tar.gz\n")
	comment := formatTrustedComment("anggasct/aura", "v0.4.0", "v0.4.0", "fc29484e", "native-linux", 1766534400)
	validSig := signTestMinisign(t, key, payload, comment, true)
	expect := selfupdate.TrustedCommentExpectation{
		Repo:    "anggasct/aura",
		Tag:     "v0.4.0",
		Commit:  "fc29484e",
		Profile: "native-linux",
	}

	tamperedCommentSig := append([]byte(nil), validSig...)
	tamperedCommentSig = []byte(string(tamperedCommentSig[:len(tamperedCommentSig)-90]) + "X" + string(tamperedCommentSig[len(tamperedCommentSig)-89:]))

	cases := []struct {
		name    string
		pub     string
		sig     []byte
		payload []byte
		expect  selfupdate.TrustedCommentExpectation
	}{
		{name: "empty pinned pubkey", pub: "", sig: validSig, payload: payload, expect: expect},
		{name: "tampered payload", pub: key.pubB64, sig: validSig, payload: []byte("tampered"), expect: expect},
		{name: "wrong key ID", pub: otherKey.pubB64, sig: validSig, payload: payload, expect: expect},
		{name: "tampered trusted comment or global sig", pub: key.pubB64, sig: tamperedCommentSig, payload: payload, expect: expect},
		{name: "mismatched repo", pub: key.pubB64, sig: validSig, payload: payload, expect: selfupdate.TrustedCommentExpectation{Repo: "evil/aura", Tag: "v0.4.0", Commit: "fc29484e", Profile: "native-linux"}},
		{name: "mismatched tag", pub: key.pubB64, sig: validSig, payload: payload, expect: selfupdate.TrustedCommentExpectation{Repo: "anggasct/aura", Tag: "v0.5.0", Commit: "fc29484e", Profile: "native-linux"}},
		{name: "mismatched commit", pub: key.pubB64, sig: validSig, payload: payload, expect: selfupdate.TrustedCommentExpectation{Repo: "anggasct/aura", Tag: "v0.4.0", Commit: "deadbeef", Profile: "native-linux"}},
		{name: "mismatched profile", pub: key.pubB64, sig: validSig, payload: payload, expect: selfupdate.TrustedCommentExpectation{Repo: "anggasct/aura", Tag: "v0.4.0", Commit: "fc29484e", Profile: "core"}},
		{name: "malformed trusted comment", pub: key.pubB64, sig: signTestMinisign(t, key, payload, "legacy comment without header", true), payload: payload, expect: expect},
		{name: "unknown trusted comment field", pub: key.pubB64, sig: signTestMinisign(t, key, payload, comment+" extra=attacker", true), payload: payload, expect: expect},
		{name: "tab control char in trusted comment", pub: key.pubB64, sig: signTestMinisign(t, key, payload, comment+"\textra=1", true), payload: payload, expect: expect},
		{name: "bare carriage return in signature", pub: key.pubB64, sig: append([]byte("untrusted comment: test\r"), validSig...), payload: payload, expect: expect},
		{name: "truncated signature file", pub: key.pubB64, sig: []byte("untrusted comment: x\nabc\n"), payload: payload, expect: expect},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := selfupdate.VerifyMinisignRelease(tc.pub, tc.sig, tc.payload, tc.expect); !fault.HasCode(err, selfupdate.ErrorCodeSignatureInvalid) {
				t.Fatalf("expected signature invalid error, got %v", err)
			}
		})
	}

	for _, badComment := range []string{
		comment + "\ninjected=1",
		comment + "\rinjected=1",
		comment + "\x00injected=1",
		comment + " unknown=value",
	} {
		if _, err := selfupdate.ParseTrustedComment(badComment); !fault.HasCode(err, selfupdate.ErrorCodeSignatureInvalid) {
			t.Fatalf("expected ParseTrustedComment rejection for %q, got %v", badComment, err)
		}
	}
}

func TestParseMinisignPublicKeyRejectsSmallOrderAndInvalidPoints(t *testing.T) {
	t.Parallel()
	var keyID [8]byte

	identity := make([]byte, 32)
	identity[0] = 1

	order2 := make([]byte, 32)
	order2[0] = 0xec
	for i := 1; i < 31; i++ {
		order2[i] = 0xff
	}
	order2[31] = 0x7f

	order4Pos := make([]byte, 32)
	order4Neg := make([]byte, 32)
	order4Neg[31] = 0x80

	nonCanonicalY := make([]byte, 32)
	for i := range 31 {
		nonCanonicalY[i] = 0xff
	}
	nonCanonicalY[31] = 0x7f

	order8Point, err := hex.DecodeString("c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a")
	if err != nil {
		t.Fatalf("decode order-8 point: %v", err)
	}
	order8NegPoint, err := hex.DecodeString("c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa")
	if err != nil {
		t.Fatalf("decode order-8 neg point: %v", err)
	}

	for _, tc := range []struct {
		name string
		pub  []byte
	}{
		{name: "order 1 identity", pub: identity},
		{name: "order 2 point", pub: order2},
		{name: "order 4 point sign 0", pub: order4Pos},
		{name: "order 4 point sign 1", pub: order4Neg},
		{name: "order 8 point", pub: order8Point},
		{name: "order 8 point neg", pub: order8NegPoint},
		{name: "non-canonical y >= p", pub: nonCanonicalY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			encoded := encodeMinisignPubKey(keyID, tc.pub)
			if _, err := selfupdate.ParseMinisignPublicKey(encoded); !fault.HasCode(err, selfupdate.ErrorCodeSignatureInvalid) {
				t.Fatalf("expected rejection for %s, got %v", tc.name, err)
			}
		})
	}
}
