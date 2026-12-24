package relayproto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestCanonicalHostPort(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "wss://Relay.Example.COM:443/v1/relay/daemon", want: "relay.example.com"},
		{in: "wss://relay.example.com:8443/v1/relay/daemon", want: "relay.example.com:8443"},
		{in: "Relay.Example.com:443", want: "relay.example.com"},
		{in: "127.0.0.1:18443", want: "127.0.0.1:18443"},
		{in: "ws://127.0.0.1:80/v1/relay/daemon", want: "127.0.0.1"},
		{in: "wss://[::1]:8443", want: "[::1]:8443"},
		{in: "wss://user:pass@relay.example.com", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tc := range cases {
		got, err := CanonicalHostPort(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("CanonicalHostPort(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("CanonicalHostPort(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("CanonicalHostPort(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRegisterSignatureAndRouteID(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	routeID, err := DeriveRouteID(pub)
	if err != nil {
		t.Fatalf("DeriveRouteID: %v", err)
	}
	if err := ValidateRouteID(routeID); err != nil {
		t.Fatalf("ValidateRouteID: %v", err)
	}
	nonce := bytes.Repeat([]byte{0xab}, 32)
	msg, err := BuildRegisterMessage(routeID, "relay.example.com", nonce)
	if err != nil {
		t.Fatalf("BuildRegisterMessage: %v", err)
	}
	sig := ed25519.Sign(priv, msg)
	if err := VerifyRegisterSignature(pub, routeID, "relay.example.com", nonce, sig); err != nil {
		t.Fatalf("VerifyRegisterSignature: %v", err)
	}
	if err := VerifyRegisterSignature(pub, routeID, "evil.example.com", nonce, sig); !fault.HasCode(err, ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature for wrong relay_host, got %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	otherRoute, _ := DeriveRouteID(otherPub)
	if err := VerifyRegisterSignature(pub, otherRoute, "relay.example.com", nonce, sig); !fault.HasCode(err, ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature for mismatched route_id, got %v", err)
	}
}

func TestAdaptivePoWSolveAndVerify(t *testing.T) {
	t.Parallel()

	nonce := bytes.Repeat([]byte{0xcd}, 32)
	powHex, err := SolvePoW(t.Context(), nonce, 10)
	if err != nil {
		t.Fatalf("SolvePoW: %v", err)
	}
	if err := VerifyPoW(nonce, powHex, 10); err != nil {
		t.Fatalf("VerifyPoW: %v", err)
	}
	if err := VerifyPoW(nonce, "ABCD", 10); !fault.HasCode(err, ErrorCodeInvalidPoW) {
		t.Fatalf("expected invalid_pow for uppercase hex, got %v", err)
	}
	if err := VerifyPoW(nonce, "a", 10); !fault.HasCode(err, ErrorCodeInvalidPoW) {
		t.Fatalf("expected invalid_pow for odd/short hex, got %v", err)
	}
	if err := VerifyPoW(nonce, hex.EncodeToString(make([]byte, 65)), 10); !fault.HasCode(err, ErrorCodeInvalidPoW) {
		t.Fatalf("expected invalid_pow for oversized pow_nonce, got %v", err)
	}
}

func TestDaemonFrameEncodeDecode(t *testing.T) {
	t.Parallel()

	var sid [16]byte
	copy(sid[:], "0123456789abcdef")
	payload := []byte("encrypted-noise-bytes")
	encoded := EncodeDaemonFrame(sid, 0x01, payload)
	gotSID, gotFlags, gotPayload, err := DecodeDaemonFrame(encoded, DefaultMaxNoisePayloadBytes)
	if err != nil {
		t.Fatalf("DecodeDaemonFrame: %v", err)
	}
	if gotSID != sid || gotFlags != 0x01 || !bytes.Equal(gotPayload, payload) {
		t.Fatal("decoded daemon frame mismatch")
	}
	badReserved := bytes.Clone(encoded)
	badReserved[18] = 0x01
	if _, _, _, err := DecodeDaemonFrame(badReserved, DefaultMaxNoisePayloadBytes); !fault.HasCode(err, ErrorCodeProtocolViolation) {
		t.Fatalf("expected protocol_violation for non-zero reserved byte, got %v", err)
	}
	if _, _, _, err := DecodeDaemonFrame(encoded, 4); !fault.HasCode(err, ErrorCodeFrameTooLarge) {
		t.Fatalf("expected frame_too_large, got %v", err)
	}
}
