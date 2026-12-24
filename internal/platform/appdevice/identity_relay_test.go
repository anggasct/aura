package appdevice_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

func TestServerIdentityRelayDerivationAndBinding(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	id1, err := appdevice.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity 1: %v", err)
	}
	id2, err := appdevice.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity 2: %v", err)
	}

	route1, err := id1.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID 1: %v", err)
	}
	route2, err := id2.RelayRouteID()
	if err != nil {
		t.Fatalf("RelayRouteID 2: %v", err)
	}
	if route1 != route2 {
		t.Fatalf("route_id changed across reload: %q vs %q", route1, route2)
	}

	k1, err := id1.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519 1: %v", err)
	}
	k2, err := id2.DeriveRelayStaticX25519()
	if err != nil {
		t.Fatalf("DeriveRelayStaticX25519 2: %v", err)
	}
	if !bytes.Equal(k1.PublicKey().Bytes(), k2.PublicKey().Bytes()) {
		t.Fatal("derived x25519 static public key changed across reload")
	}

	nonceRaw := bytes.Repeat([]byte{0x55}, 32)
	regRoute, pubB64, sigB64, err := id1.SignRelayRegistration("relay.example.com", nonceRaw)
	if err != nil {
		t.Fatalf("SignRelayRegistration: %v", err)
	}
	if regRoute != route1 {
		t.Fatalf("reg route %q != %q", regRoute, route1)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil {
		t.Fatalf("decode pub: %v", err)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		t.Fatalf("decode sig: %v", err)
	}
	if err := relayproto.VerifyRegisterSignature(pubBytes, regRoute, "relay.example.com", nonceRaw, sigBytes); err != nil {
		t.Fatalf("VerifyRegisterSignature: %v", err)
	}

	proof, err := id1.SignIdentityChallenge("0123456789abcdef0123456789abcdef", "https://"+route1+".relay.aura.internal")
	if err != nil {
		t.Fatalf("SignIdentityChallenge: %v", err)
	}
	if proof.RelayRouteID != route1 {
		t.Fatalf("proof.RelayRouteID = %q, want %q", proof.RelayRouteID, route1)
	}
	if err := appdevice.VerifyRelayX25519Binding(id1.PublicKey(), proof.RelayRouteID, proof.RelayStaticX25519B64, proof.RelayBindingSignatureB64); err != nil {
		t.Fatalf("VerifyRelayX25519Binding: %v", err)
	}
	tampered := bytes.Repeat([]byte{0x99}, 32)
	if err := appdevice.VerifyRelayX25519Binding(id1.PublicKey(), proof.RelayRouteID, base64.StdEncoding.EncodeToString(tampered), proof.RelayBindingSignatureB64); err == nil {
		t.Fatal("expected tampered rpk binding to fail")
	}
}
