package relayproto

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

var updateNoiseVectors = flag.Bool("update", false, "update golden relay noise vectors")

type noiseGoldenVector struct {
	ProtocolName                         string `json:"protocol_name"`
	RouteID                              string `json:"route_id"`
	Ed25519SeedHex                       string `json:"ed25519_seed_hex"`
	Ed25519PubKeyHex                     string `json:"ed25519_pubkey_hex"`
	ResponderStaticPrivHex               string `json:"responder_static_priv_hex"`
	ResponderStaticPubHex                string `json:"responder_static_pub_hex"`
	X25519BindingSigB64                  string `json:"x25519_binding_sig_b64"`
	InitiatorEphemeralPrivHex            string `json:"initiator_ephemeral_priv_hex"`
	InitiatorEphemeralPubHex             string `json:"initiator_ephemeral_pub_hex"`
	ResponderEphemeralPrivHex            string `json:"responder_ephemeral_priv_hex"`
	ResponderEphemeralPubHex             string `json:"responder_ephemeral_pub_hex"`
	PrologueHex                          string `json:"prologue_hex"`
	Msg1Hex                              string `json:"msg1_hex"`
	Msg2Hex                              string `json:"msg2_hex"`
	HandshakeHashHex                     string `json:"handshake_hash_hex"`
	C2DKeyHex                            string `json:"c2d_key_hex"`
	D2CKeyHex                            string `json:"d2c_key_hex"`
	TransportC2DN0PlaintextHex           string `json:"transport_c2d_n0_plaintext_hex"`
	TransportC2DN0CiphertextHex          string `json:"transport_c2d_n0_ciphertext_hex"`
	TransportD2CN0PlaintextHex           string `json:"transport_d2c_n0_plaintext_hex"`
	TransportD2CN0CiphertextHex          string `json:"transport_d2c_n0_ciphertext_hex"`
	RekeyThreshold                       uint64 `json:"rekey_threshold"`
	TransportC2DPreRekeyPlaintextHex     string `json:"transport_c2d_pre_rekey_n_minus_1_plaintext_hex"`
	TransportC2DPreRekeyCiphertextHex    string `json:"transport_c2d_pre_rekey_n_minus_1_ciphertext_hex"`
	C2DPostRekeyKeyHex                   string `json:"c2d_post_rekey_key_hex"`
	TransportC2DPostRekeyN0PlaintextHex  string `json:"transport_c2d_post_rekey_n0_plaintext_hex"`
	TransportC2DPostRekeyN0CiphertextHex string `json:"transport_c2d_post_rekey_n0_ciphertext_hex"`
}

func deterministicNoiseVector(t *testing.T) noiseGoldenVector {
	t.Helper()

	seed := bytes.Repeat([]byte{0x42}, ed25519.SeedSize)
	edPriv := ed25519.NewKeyFromSeed(seed)
	edPub, ok := edPriv.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("unexpected ed25519 public key type")
	}
	routeID, err := DeriveRouteID(edPub)
	if err != nil {
		t.Fatalf("DeriveRouteID: %v", err)
	}

	staticRaw, err := hkdf.Key(sha256.New, seed, []byte("aura-relay-x25519-salt-v1"), "aura-relay-x25519-static-v1", 32)
	if err != nil {
		t.Fatalf("hkdf static key: %v", err)
	}
	respStatic, err := ecdh.X25519().NewPrivateKey(staticRaw)
	if err != nil {
		t.Fatalf("respStatic: %v", err)
	}
	rpk := respStatic.PublicKey().Bytes()

	bindMsg, err := BuildX25519BindingMessage(routeID, rpk)
	if err != nil {
		t.Fatalf("BuildX25519BindingMessage: %v", err)
	}
	bindSig := ed25519.Sign(edPriv, bindMsg)
	if err := VerifyX25519BindingSignature(edPub, routeID, rpk, bindSig); err != nil {
		t.Fatalf("VerifyX25519BindingSignature: %v", err)
	}

	initEphemRaw := make([]byte, 32)
	respEphemRaw := make([]byte, 32)
	for i := range 32 {
		initEphemRaw[i] = byte(0x10 + i)
		respEphemRaw[i] = byte(0x80 + i)
	}
	initEphem, err := ecdh.X25519().NewPrivateKey(initEphemRaw)
	if err != nil {
		t.Fatalf("initEphem: %v", err)
	}
	respEphem, err := ecdh.X25519().NewPrivateKey(respEphemRaw)
	if err != nil {
		t.Fatalf("respEphem: %v", err)
	}

	initHS, err := newNoiseNKInitiatorWithEphemeral(routeID, rpk, initEphem)
	if err != nil {
		t.Fatalf("initiator: %v", err)
	}
	respHS, err := newNoiseNKResponderWithEphemeral(routeID, respStatic, respEphem)
	if err != nil {
		t.Fatalf("responder: %v", err)
	}

	msg1, err := initHS.WriteMsg1()
	if err != nil {
		t.Fatalf("WriteMsg1: %v", err)
	}
	if len(msg1) != NoiseMsg1Len {
		t.Fatalf("len(msg1) = %d, want %d", len(msg1), NoiseMsg1Len)
	}
	if err := respHS.ReadMsg1(msg1); err != nil {
		t.Fatalf("ReadMsg1: %v", err)
	}
	msg2, respSess, err := respHS.WriteMsg2()
	if err != nil {
		t.Fatalf("WriteMsg2: %v", err)
	}
	if len(msg2) != NoiseMsg2Len {
		t.Fatalf("len(msg2) = %d, want %d", len(msg2), NoiseMsg2Len)
	}
	initSess, err := initHS.ReadMsg2(msg2)
	if err != nil {
		t.Fatalf("ReadMsg2: %v", err)
	}

	if initSess.HandshakeHash != respSess.HandshakeHash {
		t.Fatalf("handshake hash mismatch")
	}
	c2dKey := initSess.Send.KeyCopy()
	d2cKey := respSess.Send.KeyCopy()
	if !bytes.Equal(c2dKey, respSess.Recv.KeyCopy()) {
		t.Fatal("c2d key mismatch between initiator and responder")
	}
	if !bytes.Equal(d2cKey, initSess.Recv.KeyCopy()) {
		t.Fatal("d2c key mismatch between initiator and responder")
	}

	c2dPlain0 := []byte("aura-relay-c2d-hello-v1")
	c2dCT0, err := initSess.Send.Encrypt(c2dPlain0)
	if err != nil {
		t.Fatalf("c2d encrypt n=0: %v", err)
	}
	gotC2D0, err := respSess.Recv.Decrypt(c2dCT0)
	if err != nil || !bytes.Equal(gotC2D0, c2dPlain0) {
		t.Fatalf("c2d decrypt n=0 failed: err=%v", err)
	}

	d2cPlain0 := []byte("aura-relay-d2c-ready-v1")
	d2cCT0, err := respSess.Send.Encrypt(d2cPlain0)
	if err != nil {
		t.Fatalf("d2c encrypt n=0: %v", err)
	}
	gotD2C0, err := initSess.Recv.Decrypt(d2cCT0)
	if err != nil || !bytes.Equal(gotD2C0, d2cPlain0) {
		t.Fatalf("d2c decrypt n=0 failed: err=%v", err)
	}

	if err := initSess.Send.advanceNonceForTest(NoiseRekeyThreshold - 1); err != nil {
		t.Fatalf("advance send nonce: %v", err)
	}
	if err := respSess.Recv.advanceNonceForTest(NoiseRekeyThreshold - 1); err != nil {
		t.Fatalf("advance recv nonce: %v", err)
	}

	preRekeyPlain := []byte("boundary-message-before-rekey")
	preRekeyCT, err := initSess.Send.Encrypt(preRekeyPlain)
	if err != nil {
		t.Fatalf("pre-rekey encrypt: %v", err)
	}
	gotPreRekey, err := respSess.Recv.Decrypt(preRekeyCT)
	if err != nil || !bytes.Equal(gotPreRekey, preRekeyPlain) {
		t.Fatalf("pre-rekey decrypt failed: err=%v", err)
	}
	if initSess.Send.Nonce() != 0 || respSess.Recv.Nonce() != 0 {
		t.Fatalf("post-rekey nonce not reset to 0: send=%d recv=%d", initSess.Send.Nonce(), respSess.Recv.Nonce())
	}
	if initSess.Send.RekeyCount() != 1 || respSess.Recv.RekeyCount() != 1 {
		t.Fatalf("post-rekey count = (%d,%d), want (1,1)", initSess.Send.RekeyCount(), respSess.Recv.RekeyCount())
	}

	postRekeyKey := initSess.Send.KeyCopy()
	if bytes.Equal(postRekeyKey, c2dKey) {
		t.Fatal("rekey did not rotate key")
	}
	if !bytes.Equal(postRekeyKey, respSess.Recv.KeyCopy()) {
		t.Fatal("post-rekey key mismatch between initiator and responder")
	}

	postRekeyPlain := []byte("post-rekey-n0-message")
	postRekeyCT, err := initSess.Send.Encrypt(postRekeyPlain)
	if err != nil {
		t.Fatalf("post-rekey encrypt: %v", err)
	}
	gotPostRekey, err := respSess.Recv.Decrypt(postRekeyCT)
	if err != nil || !bytes.Equal(gotPostRekey, postRekeyPlain) {
		t.Fatalf("post-rekey decrypt failed: err=%v", err)
	}

	prologue := append([]byte(noiseProloguePrefix), routeID...)
	return noiseGoldenVector{
		ProtocolName:                         NoiseProtocolName,
		RouteID:                              routeID,
		Ed25519SeedHex:                       hex.EncodeToString(seed),
		Ed25519PubKeyHex:                     hex.EncodeToString(edPub),
		ResponderStaticPrivHex:               hex.EncodeToString(respStatic.Bytes()),
		ResponderStaticPubHex:                hex.EncodeToString(rpk),
		X25519BindingSigB64:                  base64.StdEncoding.EncodeToString(bindSig),
		InitiatorEphemeralPrivHex:            hex.EncodeToString(initEphem.Bytes()),
		InitiatorEphemeralPubHex:             hex.EncodeToString(initEphem.PublicKey().Bytes()),
		ResponderEphemeralPrivHex:            hex.EncodeToString(respEphem.Bytes()),
		ResponderEphemeralPubHex:             hex.EncodeToString(respEphem.PublicKey().Bytes()),
		PrologueHex:                          hex.EncodeToString(prologue),
		Msg1Hex:                              hex.EncodeToString(msg1),
		Msg2Hex:                              hex.EncodeToString(msg2),
		HandshakeHashHex:                     hex.EncodeToString(initSess.HandshakeHash[:]),
		C2DKeyHex:                            hex.EncodeToString(c2dKey),
		D2CKeyHex:                            hex.EncodeToString(d2cKey),
		TransportC2DN0PlaintextHex:           hex.EncodeToString(c2dPlain0),
		TransportC2DN0CiphertextHex:          hex.EncodeToString(c2dCT0),
		TransportD2CN0PlaintextHex:           hex.EncodeToString(d2cPlain0),
		TransportD2CN0CiphertextHex:          hex.EncodeToString(d2cCT0),
		RekeyThreshold:                       NoiseRekeyThreshold,
		TransportC2DPreRekeyPlaintextHex:     hex.EncodeToString(preRekeyPlain),
		TransportC2DPreRekeyCiphertextHex:    hex.EncodeToString(preRekeyCT),
		C2DPostRekeyKeyHex:                   hex.EncodeToString(postRekeyKey),
		TransportC2DPostRekeyN0PlaintextHex:  hex.EncodeToString(postRekeyPlain),
		TransportC2DPostRekeyN0CiphertextHex: hex.EncodeToString(postRekeyCT),
	}
}

func TestNoiseNKGoldenVectors(t *testing.T) {
	t.Parallel()

	got := deterministicNoiseVector(t)
	rawGot, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatalf("marshal vector: %v", err)
	}
	rawGot = append(rawGot, '\n')

	goldenPath := filepath.Join("..", "..", "..", "testdata", "golden", "relay-noise-nk-vectors.json")
	if *updateNoiseVectors {
		if err := os.WriteFile(goldenPath, rawGot, 0o600); err != nil {
			t.Fatalf("write golden vector: %v", err)
		}
		return
	}
	wantRaw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden vector: %v", err)
	}
	if !bytes.Equal(rawGot, wantRaw) {
		t.Fatalf("golden vector mismatch; regenerate with -update\ngot:\n%s\nwant:\n%s", rawGot, wantRaw)
	}
}

func TestNoiseNKRejectsTamperingWrongKeyAndAllZeroDH(t *testing.T) {
	t.Parallel()

	seed := bytes.Repeat([]byte{0x11}, ed25519.SeedSize)
	edPriv := ed25519.NewKeyFromSeed(seed)
	edPub, _ := edPriv.Public().(ed25519.PublicKey)
	routeID, err := DeriveRouteID(edPub)
	if err != nil {
		t.Fatalf("DeriveRouteID: %v", err)
	}
	respStatic, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{0x22}, 32))
	if err != nil {
		t.Fatalf("respStatic: %v", err)
	}
	wrongStatic, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{0x33}, 32))
	if err != nil {
		t.Fatalf("wrongStatic: %v", err)
	}

	initHS, err := NewNoiseNKInitiator(routeID, wrongStatic.PublicKey().Bytes())
	if err != nil {
		t.Fatalf("initiator: %v", err)
	}
	msg1, err := initHS.WriteMsg1()
	if err != nil {
		t.Fatalf("WriteMsg1: %v", err)
	}
	respHS, err := NewNoiseNKResponder(routeID, respStatic)
	if err != nil {
		t.Fatalf("responder: %v", err)
	}
	if err := respHS.ReadMsg1(msg1); err == nil {
		t.Fatal("expected wrong rpk msg1 to fail")
	}

	lowOrder := make([]byte, 32)
	if _, err := x25519DH(respStatic, lowOrder); !fault.HasCode(err, ErrorCodeHandshakeFailed) {
		t.Fatalf("expected handshake_failed for all-zero low-order point, got %v", err)
	}

	goodInit, err := NewNoiseNKInitiator(routeID, respStatic.PublicKey().Bytes())
	if err != nil {
		t.Fatalf("goodInit: %v", err)
	}
	goodMsg1, err := goodInit.WriteMsg1()
	if err != nil {
		t.Fatalf("goodMsg1: %v", err)
	}
	tamperedMsg1 := bytes.Clone(goodMsg1)
	tamperedMsg1[len(tamperedMsg1)-1] ^= 0xff
	respTamper, err := NewNoiseNKResponder(routeID, respStatic)
	if err != nil {
		t.Fatalf("respTamper: %v", err)
	}
	if err := respTamper.ReadMsg1(tamperedMsg1); err == nil {
		t.Fatal("expected tampered msg1 to fail")
	}

	respGood, err := NewNoiseNKResponder(routeID, respStatic)
	if err != nil {
		t.Fatalf("respGood: %v", err)
	}
	if err := respGood.ReadMsg1(goodMsg1); err != nil {
		t.Fatalf("ReadMsg1: %v", err)
	}
	goodMsg2, respSess, err := respGood.WriteMsg2()
	if err != nil {
		t.Fatalf("WriteMsg2: %v", err)
	}
	initSess, err := goodInit.ReadMsg2(goodMsg2)
	if err != nil {
		t.Fatalf("ReadMsg2: %v", err)
	}

	ct, err := initSess.Send.Encrypt([]byte("secret-payload"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	tamperedCT := bytes.Clone(ct)
	tamperedCT[0] ^= 0x01
	if _, err := respSess.Recv.Decrypt(tamperedCT); !fault.HasCode(err, ErrorCodeDecryptFailed) {
		t.Fatalf("expected decrypt_failed on tampered transport frame, got %v", err)
	}

	respSess.Zero()
	if !respSess.Send.IsZeroed() || !respSess.Recv.IsZeroed() {
		t.Fatal("expected CipherState keys to be zeroed")
	}
	if _, err := respSess.Send.Encrypt([]byte("after-zero")); !fault.HasCode(err, ErrorCodeStreamClosed) {
		t.Fatalf("expected stream_closed after Zero(), got %v", err)
	}
}
