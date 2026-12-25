package relayproto_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

func mustB64URL(t *testing.T, s string) []byte {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode b64url %q: %v", s, err)
	}
	return raw
}

func TestRFC8291AppendixAExactBytes(t *testing.T) {
	t.Parallel()

	uaPrivRaw := mustB64URL(t, "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94")
	uaPubWant := mustB64URL(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")
	authSecret := mustB64URL(t, "BTBZMqHH6r4Tts7J_aSIgg")
	asPrivRaw := mustB64URL(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	asPubWant := mustB64URL(t, "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8")
	salt := mustB64URL(t, "DGv6ra1nlYgDCS1FRnbzlw")
	plaintext := []byte("When I grow up, I want to be a watermelon")
	wantCiphertextB64 := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"

	uaPriv, err := ecdh.P256().NewPrivateKey(uaPrivRaw)
	if err != nil {
		t.Fatalf("ua NewPrivateKey: %v", err)
	}
	if !bytes.Equal(uaPriv.PublicKey().Bytes(), uaPubWant) {
		t.Fatalf("ua public key mismatch")
	}
	asPriv, err := ecdh.P256().NewPrivateKey(asPrivRaw)
	if err != nil {
		t.Fatalf("as NewPrivateKey: %v", err)
	}
	if !bytes.Equal(asPriv.PublicKey().Bytes(), asPubWant) {
		t.Fatalf("as public key mismatch")
	}

	ct, err := relayproto.EncryptWebPushDeterministic(uaPubWant, authSecret, plaintext, asPriv, salt, 4096)
	if err != nil {
		t.Fatalf("EncryptWebPushDeterministic: %v", err)
	}
	gotB64 := base64.RawURLEncoding.EncodeToString(ct)
	if gotB64 != wantCiphertextB64 {
		t.Fatalf("RFC 8291 Appendix A ciphertext mismatch:\ngot:  %s\nwant: %s", gotB64, wantCiphertextB64)
	}

	gotPlain, err := relayproto.DecryptWebPush(uaPriv, authSecret, ct)
	if err != nil {
		t.Fatalf("DecryptWebPush: %v", err)
	}
	if !bytes.Equal(gotPlain, plaintext) {
		t.Fatalf("decrypted plaintext = %q, want %q", gotPlain, plaintext)
	}
}

func TestWebPushTamperedByteRejectedAndMultiRecord(t *testing.T) {
	t.Parallel()

	uaPriv, err := ecdh.P256().GenerateKey(bytes.NewReader(bytes.Repeat([]byte{0x11}, 64)))
	if err != nil {
		t.Fatalf("generate ua key: %v", err)
	}
	authSecret := bytes.Repeat([]byte{0x22}, relayproto.PushAuthSecretBytes)
	asPriv, err := ecdh.P256().GenerateKey(bytes.NewReader(bytes.Repeat([]byte{0x33}, 64)))
	if err != nil {
		t.Fatalf("generate as key: %v", err)
	}
	salt := bytes.Repeat([]byte{0x44}, relayproto.PushSaltBytes)
	plaintext := []byte("sensitive approval payload <tag> & quote")

	ct, err := relayproto.EncryptWebPushDeterministic(uaPriv.PublicKey().Bytes(), authSecret, plaintext, asPriv, salt, 32)
	if err != nil {
		t.Fatalf("EncryptWebPushDeterministic multi-record: %v", err)
	}
	gotPlain, err := relayproto.DecryptWebPush(uaPriv, authSecret, ct)
	if err != nil {
		t.Fatalf("DecryptWebPush multi-record: %v", err)
	}
	if !bytes.Equal(gotPlain, plaintext) {
		t.Fatalf("multi-record plaintext = %q, want %q", gotPlain, plaintext)
	}

	for _, idx := range []int{0, 15, 19, 20, 21, 50, len(ct) - 20, len(ct) - 1} {
		tampered := append([]byte(nil), ct...)
		tampered[idx] ^= 0x01
		if _, err := relayproto.DecryptWebPush(uaPriv, authSecret, tampered); !fault.HasCode(err, relayproto.ErrorCodeDecryptFailed) {
			t.Fatalf("tampered byte at index %d: got err=%v, want decrypt_failed", idx, err)
		}
	}

	trailing := append(append([]byte(nil), ct...), 0x00)
	if _, err := relayproto.DecryptWebPush(uaPriv, authSecret, trailing); !fault.HasCode(err, relayproto.ErrorCodeDecryptFailed) {
		t.Fatalf("expected trailing byte rejection, got %v", err)
	}

	if _, err := relayproto.EncryptWebPushDeterministic(uaPriv.PublicKey().Bytes(), authSecret, plaintext, asPriv, salt, uint32(math.MaxInt32)+1); !fault.HasCode(err, relayproto.ErrorCodeInvalidArgument) {
		t.Fatalf("expected oversized record size rejected on encrypt, got %v", err)
	}
	badRS := append([]byte(nil), ct...)
	binary.BigEndian.PutUint32(badRS[relayproto.PushSaltBytes:relayproto.PushSaltBytes+4], uint32(math.MaxInt32)+1)
	if _, err := relayproto.DecryptWebPush(uaPriv, authSecret, badRS); !fault.HasCode(err, relayproto.ErrorCodeDecryptFailed) {
		t.Fatalf("expected oversized record size rejected on decrypt, got %v", err)
	}
}

func TestPushPayloadTruncationAndHTMLNoEscapeAndSizeCaps(t *testing.T) {
	t.Parallel()

	longTitle := strings.Repeat("語", 50)
	longText := strings.Repeat(`"a\b\n<>&`+"🚀", 40)
	raw, err := relayproto.EncodePushPayload(&relayproto.PushPayload{
		DeliveryID: "del_1234567890",
		Event:      "approval",
		Ref:        "tok_abc",
		Title:      longTitle,
		Text:       longText,
		SentAt:     "2026-12-25T15:00:00Z",
	})
	if err != nil {
		t.Fatalf("EncodePushPayload: %v", err)
	}
	if strings.Contains(string(raw), `\u003c`) || strings.Contains(string(raw), `\u003e`) || strings.Contains(string(raw), `\u0026`) {
		t.Fatalf("HTML escaping must be disabled, got: %s", raw)
	}
	if !strings.Contains(string(raw), "<>&") {
		t.Fatalf("expected raw HTML characters unescaped in payload: %s", raw)
	}

	var decoded relayproto.PushPayload
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if decoded.V != 1 {
		t.Fatalf("V = %d, want 1", decoded.V)
	}
	if !utf8.ValidString(decoded.Title) || !utf8.ValidString(decoded.Text) {
		t.Fatalf("truncated strings must remain valid UTF-8")
	}

	var titleBuf bytes.Buffer
	titleEnc := json.NewEncoder(&titleBuf)
	titleEnc.SetEscapeHTML(false)
	if err := titleEnc.Encode(decoded.Title); err != nil {
		t.Fatalf("encode title: %v", err)
	}
	titleJSONInner := len(bytes.TrimSuffix(titleBuf.Bytes(), []byte("\n"))) - 2
	if titleJSONInner > relayproto.PushMaxTitleBytes {
		t.Fatalf("encoded title bytes = %d > %d", titleJSONInner, relayproto.PushMaxTitleBytes)
	}

	var textBuf bytes.Buffer
	textEnc := json.NewEncoder(&textBuf)
	textEnc.SetEscapeHTML(false)
	if err := textEnc.Encode(decoded.Text); err != nil {
		t.Fatalf("encode text: %v", err)
	}
	textJSONInner := len(bytes.TrimSuffix(textBuf.Bytes(), []byte("\n"))) - 2
	if textJSONInner > relayproto.PushMaxTextBytes {
		t.Fatalf("encoded text bytes = %d > %d", textJSONInner, relayproto.PushMaxTextBytes)
	}

	uaPriv, _ := ecdh.P256().GenerateKey(bytes.NewReader(bytes.Repeat([]byte{0x55}, 64)))
	ct, err := relayproto.EncryptWebPush(uaPriv.PublicKey().Bytes(), bytes.Repeat([]byte{0x66}, 16), raw)
	if err != nil {
		t.Fatalf("EncryptWebPush: %v", err)
	}
	if len(ct) > relayproto.PushTargetCiphertextBytes {
		t.Fatalf("encrypted payload len = %d > target %d", len(ct), relayproto.PushTargetCiphertextBytes)
	}

	maxRaw := bytes.Repeat([]byte{0x7f}, relayproto.PushMaxCiphertextBytes)
	encodedMax, err := relayproto.EncodeWebPushGatewayBody(maxRaw)
	if err != nil {
		t.Fatalf("EncodeWebPushGatewayBody(2048): %v", err)
	}
	if len(encodedMax) > relayproto.PushMaxCiphertextB64Len {
		t.Fatalf("encoded 2048 bytes len = %d > %d", len(encodedMax), relayproto.PushMaxCiphertextB64Len)
	}
	decodedMax, err := relayproto.DecodeWebPushGatewayBody(encodedMax)
	if err != nil || !bytes.Equal(decodedMax, maxRaw) {
		t.Fatalf("DecodeWebPushGatewayBody(2048): err=%v", err)
	}

	overRaw := bytes.Repeat([]byte{0x7f}, relayproto.PushMaxCiphertextBytes+1)
	if _, err := relayproto.EncodeWebPushGatewayBody(overRaw); !fault.HasCode(err, relayproto.ErrorCodePayloadTooLarge) {
		t.Fatalf("expected payload_too_large for 2049 raw bytes, got %v", err)
	}
	overB64 := base64.RawURLEncoding.EncodeToString(overRaw)
	if _, err := relayproto.DecodeWebPushGatewayBody(overB64); !fault.HasCode(err, relayproto.ErrorCodePayloadTooLarge) {
		t.Fatalf("expected payload_too_large on decode of 2049 raw bytes, got %v", err)
	}
	if _, err := relayproto.DecodeWebPushGatewayBody(encodedMax + "="); !fault.HasCode(err, relayproto.ErrorCodeInvalidArgument) {
		t.Fatalf("expected padded base64url rejected, got %v", err)
	}
}

func TestPushSendSigningAndVerification(t *testing.T) {
	t.Parallel()

	seed := bytes.Repeat([]byte{0xab}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("unexpected ed25519 public key type")
	}

	req := &relayproto.PushSendRequest{
		Epoch:    "0123456789abcdef0123456789abcdef",
		Handle:   "AQEBAQEBAQEBAQEBAQEBAQ",
		Body:     "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN",
		Priority: relayproto.PushPriorityHigh,
		TTL:      3600,
		Time:     1766674800,
		Nonce:    "aabbccdd00112233445566778899eeff",
	}
	if err := relayproto.SignPushSendRequest(priv, req); err != nil {
		t.Fatalf("SignPushSendRequest: %v", err)
	}
	if err := relayproto.VerifyPushSendSignature(pub, req); err != nil {
		t.Fatalf("VerifyPushSendSignature: %v", err)
	}

	bad := *req
	bad.Epoch = "ffffffffffffffffffffffffffffffff"
	if err := relayproto.VerifyPushSendSignature(pub, &bad); !fault.HasCode(err, relayproto.ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature on altered epoch, got %v", err)
	}

	otherPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0xcd}, ed25519.SeedSize))
	otherPub, ok := otherPriv.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("unexpected ed25519 public key type")
	}
	if err := relayproto.VerifyPushSendSignature(otherPub, req); !fault.HasCode(err, relayproto.ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature for wrong key, got %v", err)
	}
}

func TestSharedPushVectorsFile(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "push_vectors.json"))
	if err != nil {
		t.Fatalf("read testdata/push_vectors.json: %v", err)
	}
	var doc struct {
		Version          int `json:"version"`
		RFC8291AppendixA struct {
			UAPrivateB64URL  string `json:"ua_private_b64url"`
			UAPublicB64URL   string `json:"ua_public_b64url"`
			AuthSecretB64URL string `json:"auth_secret_b64url"`
			ASPrivateB64URL  string `json:"as_private_b64url"`
			ASPublicB64URL   string `json:"as_public_b64url"`
			SaltB64URL       string `json:"salt_b64url"`
			RecordSize       uint32 `json:"record_size"`
			PlaintextUTF8    string `json:"plaintext_utf8"`
			CiphertextB64URL string `json:"ciphertext_b64url"`
		} `json:"rfc8291_appendix_a"`
		AuraPayloadVectors []struct {
			Name             string                 `json:"name"`
			Payload          relayproto.PushPayload `json:"payload"`
			PlaintextJSON    string                 `json:"plaintext_json"`
			UAPrivateB64URL  string                 `json:"ua_private_b64url"`
			UAPublicB64URL   string                 `json:"ua_public_b64url"`
			AuthSecretB64URL string                 `json:"auth_secret_b64url"`
			ASPrivateB64URL  string                 `json:"as_private_b64url"`
			ASPublicB64URL   string                 `json:"as_public_b64url"`
			SaltB64URL       string                 `json:"salt_b64url"`
			RecordSize       uint32                 `json:"record_size"`
			CiphertextB64URL string                 `json:"ciphertext_b64url"`
		} `json:"aura_payload_vectors"`
		AuraPushV1SignatureVectors []struct {
			Name              string `json:"name"`
			ServerSeedB64URL  string `json:"server_seed_b64url"`
			ServerPubB64URL   string `json:"server_public_b64url"`
			Epoch             string `json:"epoch"`
			Handle            string `json:"handle"`
			Body              string `json:"body"`
			Priority          string `json:"priority"`
			TTL               int    `json:"ttl"`
			Time              int64  `json:"time"`
			Nonce             string `json:"nonce"`
			CanonicalBytesHex string `json:"canonical_bytes_hex"`
			SignatureB64URL   string `json:"signature_b64url"`
		} `json:"aura_push_v1_signature_vectors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal push_vectors.json: %v", err)
	}
	if doc.Version != 1 {
		t.Fatalf("version = %d, want 1", doc.Version)
	}

	v := doc.RFC8291AppendixA
	uaPriv, err := ecdh.P256().NewPrivateKey(mustB64URL(t, v.UAPrivateB64URL))
	if err != nil {
		t.Fatalf("rfc8291 ua key: %v", err)
	}
	asPriv, err := ecdh.P256().NewPrivateKey(mustB64URL(t, v.ASPrivateB64URL))
	if err != nil {
		t.Fatalf("rfc8291 as key: %v", err)
	}
	ct, err := relayproto.EncryptWebPushDeterministic(mustB64URL(t, v.UAPublicB64URL), mustB64URL(t, v.AuthSecretB64URL), []byte(v.PlaintextUTF8), asPriv, mustB64URL(t, v.SaltB64URL), v.RecordSize)
	if err != nil {
		t.Fatalf("rfc8291 encrypt: %v", err)
	}
	if got := base64.RawURLEncoding.EncodeToString(ct); got != v.CiphertextB64URL {
		t.Fatalf("rfc8291 vector mismatch:\ngot:  %s\nwant: %s", got, v.CiphertextB64URL)
	}
	pt, err := relayproto.DecryptWebPush(uaPriv, mustB64URL(t, v.AuthSecretB64URL), ct)
	if err != nil || string(pt) != v.PlaintextUTF8 {
		t.Fatalf("rfc8291 decrypt: pt=%q err=%v", pt, err)
	}

	if len(doc.AuraPayloadVectors) == 0 {
		t.Fatal("expected at least one aura_payload_vectors entry")
	}
	for _, pv := range doc.AuraPayloadVectors {
		encodedJSON, err := relayproto.EncodePushPayload(&pv.Payload)
		if err != nil {
			t.Fatalf("vector %s EncodePushPayload: %v", pv.Name, err)
		}
		if string(encodedJSON) != pv.PlaintextJSON {
			t.Fatalf("vector %s plaintext JSON mismatch:\ngot:  %s\nwant: %s", pv.Name, encodedJSON, pv.PlaintextJSON)
		}
		uaP, err := ecdh.P256().NewPrivateKey(mustB64URL(t, pv.UAPrivateB64URL))
		if err != nil {
			t.Fatalf("vector %s ua key: %v", pv.Name, err)
		}
		asP, err := ecdh.P256().NewPrivateKey(mustB64URL(t, pv.ASPrivateB64URL))
		if err != nil {
			t.Fatalf("vector %s as key: %v", pv.Name, err)
		}
		gotCT, err := relayproto.EncryptWebPushDeterministic(mustB64URL(t, pv.UAPublicB64URL), mustB64URL(t, pv.AuthSecretB64URL), encodedJSON, asP, mustB64URL(t, pv.SaltB64URL), pv.RecordSize)
		if err != nil {
			t.Fatalf("vector %s encrypt: %v", pv.Name, err)
		}
		if gotB64 := base64.RawURLEncoding.EncodeToString(gotCT); gotB64 != pv.CiphertextB64URL {
			t.Fatalf("vector %s ciphertext mismatch:\ngot:  %s\nwant: %s", pv.Name, gotB64, pv.CiphertextB64URL)
		}
		gotPT, err := relayproto.DecryptWebPush(uaP, mustB64URL(t, pv.AuthSecretB64URL), gotCT)
		if err != nil || !bytes.Equal(gotPT, encodedJSON) {
			t.Fatalf("vector %s decrypt: got=%q err=%v", pv.Name, gotPT, err)
		}
	}

	if len(doc.AuraPushV1SignatureVectors) == 0 {
		t.Fatal("expected at least one aura_push_v1_signature_vectors entry")
	}
	for _, sv := range doc.AuraPushV1SignatureVectors {
		priv := ed25519.NewKeyFromSeed(mustB64URL(t, sv.ServerSeedB64URL))
		pub, ok := priv.Public().(ed25519.PublicKey)
		if !ok {
			t.Fatal("unexpected ed25519 public key type")
		}
		if gotPub := base64.RawURLEncoding.EncodeToString(pub); gotPub != sv.ServerPubB64URL {
			t.Fatalf("sig vector %s pub mismatch: got %s want %s", sv.Name, gotPub, sv.ServerPubB64URL)
		}
		msg, err := relayproto.BuildPushSendSigningMessage(sv.Epoch, sv.Handle, sv.Body, sv.Priority, sv.TTL, sv.Time, sv.Nonce)
		if err != nil {
			t.Fatalf("sig vector %s BuildPushSendSigningMessage: %v", sv.Name, err)
		}
		if gotHex := hex.EncodeToString(msg); gotHex != sv.CanonicalBytesHex {
			t.Fatalf("sig vector %s canonical bytes mismatch:\ngot:  %s\nwant: %s", sv.Name, gotHex, sv.CanonicalBytesHex)
		}
		req := &relayproto.PushSendRequest{
			Epoch:    sv.Epoch,
			Handle:   sv.Handle,
			Body:     sv.Body,
			Priority: sv.Priority,
			TTL:      sv.TTL,
			Time:     sv.Time,
			Nonce:    sv.Nonce,
		}
		if err := relayproto.SignPushSendRequest(priv, req); err != nil {
			t.Fatalf("sig vector %s SignPushSendRequest: %v", sv.Name, err)
		}
		if req.Signature != sv.SignatureB64URL {
			t.Fatalf("sig vector %s signature mismatch:\ngot:  %s\nwant: %s", sv.Name, req.Signature, sv.SignatureB64URL)
		}
		if err := relayproto.VerifyPushSendSignature(pub, req); err != nil {
			t.Fatalf("sig vector %s VerifyPushSendSignature: %v", sv.Name, err)
		}
	}
}

func TestPushGatewayClientSingleRetryAndFreshNonce(t *testing.T) {
	t.Parallel()

	seed := bytes.Repeat([]byte{0x42}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		t.Fatal("unexpected ed25519 public key type")
	}
	validBody := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x77}, 120))
	serverNow := time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC)

	t.Run("stops_after_one_retry_on_consecutive_409_clock", func(t *testing.T) {
		var mu sync.Mutex
		var seen []relayproto.PushSendRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req relayproto.PushSendRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			seen = append(seen, req)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(relayproto.PushGatewayErrorResponse{
				Error: "clock",
				Epoch: "epoch-after-409",
				Time:  serverNow.Unix(),
			})
		}))
		t.Cleanup(srv.Close)

		client, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
			BaseURL:          srv.URL,
			ServerPrivateKey: priv,
			Clock:            func() time.Time { return serverNow.Add(15 * time.Minute) },
		})
		if err != nil {
			t.Fatalf("NewPushGatewayClient: %v", err)
		}
		err = client.Send(t.Context(), "opaque-handle", validBody, relayproto.PushPriorityHigh, 300)
		if !fault.HasCode(err, relayproto.ErrorCodeClockSkew) {
			t.Fatalf("expected clock_skew after 2 consecutive 409s, got %v", err)
		}

		mu.Lock()
		reqs := append([]relayproto.PushSendRequest(nil), seen...)
		mu.Unlock()
		if len(reqs) != 2 {
			t.Fatalf("attempts = %d, want exactly 2 (initial + 1 retry)", len(reqs))
		}
		if reqs[0].Nonce == "" || reqs[1].Nonce == "" || reqs[0].Nonce == reqs[1].Nonce {
			t.Fatalf("retry must mint a fresh nonce: attempt1=%q attempt2=%q", reqs[0].Nonce, reqs[1].Nonce)
		}
		if reqs[1].Epoch != "epoch-after-409" || reqs[1].Time != serverNow.Unix() {
			t.Fatalf("attempt 2 did not sync epoch/time: %+v", reqs[1])
		}
		if err := relayproto.VerifyPushSendSignature(pub, &reqs[0]); err != nil {
			t.Fatalf("attempt 1 signature invalid: %v", err)
		}
		if err := relayproto.VerifyPushSendSignature(pub, &reqs[1]); err != nil {
			t.Fatalf("attempt 2 signature invalid: %v", err)
		}
	})

	t.Run("recovers_on_single_retry_with_fresh_nonce", func(t *testing.T) {
		var mu sync.Mutex
		var seen []relayproto.PushSendRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req relayproto.PushSendRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			seen = append(seen, req)
			n := len(seen)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(relayproto.PushGatewayErrorResponse{
					Error: "clock",
					Epoch: "epoch-synced",
					Time:  serverNow.Unix(),
				})
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"accepted"}`))
		}))
		t.Cleanup(srv.Close)

		client, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
			BaseURL:          srv.URL,
			ServerPrivateKey: priv,
			Clock:            func() time.Time { return serverNow.Add(-12 * time.Minute) },
		})
		if err != nil {
			t.Fatalf("NewPushGatewayClient: %v", err)
		}
		if err := client.Send(t.Context(), "opaque-handle", validBody, relayproto.PushPriorityNormal, 60); err != nil {
			t.Fatalf("expected recovery on single retry: %v", err)
		}

		mu.Lock()
		reqs := append([]relayproto.PushSendRequest(nil), seen...)
		mu.Unlock()
		if len(reqs) != 2 || reqs[0].Nonce == reqs[1].Nonce || reqs[1].Epoch != "epoch-synced" {
			t.Fatalf("unexpected retry sequence: %+v", reqs)
		}
		if err := relayproto.VerifyPushSendSignature(pub, &reqs[1]); err != nil {
			t.Fatalf("attempt 2 signature invalid: %v", err)
		}
	})
}
