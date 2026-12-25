package relayproto

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
)

const (
	PushSendSigningDomain = "aura-push-v1\x00"
	PushPriorityHigh      = "high"
	PushPriorityNormal    = "normal"
	PushMaxTTLSeconds     = 2419200
)

type PushRegisterRequest struct {
	Token     string `json:"token"`
	ProjectID string `json:"project_id"`
	ServerKey string `json:"server_key"`
}

type PushRegisterResponse struct {
	Handle string `json:"handle"`
}

type PushSendRequest struct {
	Epoch     string `json:"epoch"`
	Handle    string `json:"handle"`
	Body      string `json:"body"`
	Priority  string `json:"priority"`
	TTL       int    `json:"ttl"`
	Time      int64  `json:"time"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
}

type PushGatewayErrorResponse struct {
	Error string `json:"error"`
	Epoch string `json:"epoch,omitempty"`
	Time  int64  `json:"time,omitempty"`
}

func EncodePushKey32(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errNew(ErrorCodeInvalidArgument, "ed25519 public key must be 32 bytes")
	}
	return base64.RawURLEncoding.EncodeToString(pub), nil
}

func DecodePushKey32(encoded string) (ed25519.PublicKey, error) {
	raw, err := decodeFlexibleBase64(encoded, ed25519.PublicKeySize)
	if err != nil {
		return nil, errNew(ErrorCodeInvalidArgument, "server_key must be a 32-byte base64 or base64url ed25519 public key")
	}
	return ed25519.PublicKey(raw), nil
}

func EncodePushSignature64(sig []byte) (string, error) {
	if len(sig) != ed25519.SignatureSize {
		return "", errNew(ErrorCodeInvalidArgument, "ed25519 signature must be 64 bytes")
	}
	return base64.RawURLEncoding.EncodeToString(sig), nil
}

func DecodePushSignature64(encoded string) ([]byte, error) {
	raw, err := decodeFlexibleBase64(encoded, ed25519.SignatureSize)
	if err != nil {
		return nil, errNew(ErrorCodeInvalidSignature, "signature must be a 64-byte base64 or base64url ed25519 signature")
	}
	return raw, nil
}

func decodeFlexibleBase64(encoded string, wantLen int) ([]byte, error) {
	if encoded == "" || strings.ContainsAny(encoded, " \t\r\n") {
		return nil, errNew(ErrorCodeInvalidArgument, "invalid base64 input")
	}
	encodings := []*base64.Encoding{
		base64.RawURLEncoding.Strict(),
		base64.StdEncoding.Strict(),
		base64.URLEncoding.Strict(),
		base64.RawStdEncoding.Strict(),
	}
	for _, enc := range encodings {
		raw, err := enc.DecodeString(encoded)
		if err == nil && len(raw) == wantLen {
			return raw, nil
		}
	}
	return nil, errNew(ErrorCodeInvalidArgument, "invalid base64 length or alphabet")
}

func BuildPushSendSigningMessage(epoch, handle, body, priority string, ttl int, unixTime int64, nonce string) ([]byte, error) {
	if ttl < 0 || ttl > PushMaxTTLSeconds {
		return nil, errNew(ErrorCodeInvalidArgument, "ttl out of range")
	}
	fields := []string{
		epoch,
		handle,
		body,
		priority,
		strconv.Itoa(ttl),
		strconv.FormatInt(unixTime, 10),
		nonce,
	}
	total := len(PushSendSigningDomain)
	for _, f := range fields {
		if len(f) > math.MaxUint32 {
			return nil, errNew(ErrorCodeInvalidArgument, "push signing field exceeds uint32 length")
		}
		total += 4 + len(f)
	}
	out := make([]byte, 0, total)
	out = append(out, PushSendSigningDomain...)
	var lenBuf [4]byte
	for _, f := range fields {
		n := len(f)
		if n < 0 || n > math.MaxUint32 {
			return nil, errNew(ErrorCodeInvalidArgument, "push signing field exceeds uint32 length")
		}
		binary.BigEndian.PutUint32(lenBuf[:], uint32(n))
		out = append(out, lenBuf[:]...)
		out = append(out, f...)
	}
	return out, nil
}

func SignPushSendRequest(priv ed25519.PrivateKey, req *PushSendRequest) error {
	if len(priv) != ed25519.PrivateKeySize {
		return errNew(ErrorCodeInvalidArgument, "ed25519 private key must be 64 bytes")
	}
	if req == nil {
		return errNew(ErrorCodeInvalidArgument, "push send request must not be nil")
	}
	msg, err := BuildPushSendSigningMessage(req.Epoch, req.Handle, req.Body, req.Priority, req.TTL, req.Time, req.Nonce)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, msg)
	req.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return nil
}

func VerifyPushSendSignature(pub ed25519.PublicKey, req *PushSendRequest) error {
	if len(pub) != ed25519.PublicKeySize {
		return errNew(ErrorCodeInvalidSignature, "ed25519 public key must be 32 bytes")
	}
	if req == nil {
		return errNew(ErrorCodeInvalidSignature, "push send request must not be nil")
	}
	sig, err := DecodePushSignature64(req.Signature)
	if err != nil {
		return err
	}
	msg, err := BuildPushSendSigningMessage(req.Epoch, req.Handle, req.Body, req.Priority, req.TTL, req.Time, req.Nonce)
	if err != nil {
		return errNew(ErrorCodeInvalidSignature, "invalid push send signing fields")
	}
	if !ed25519.Verify(pub, msg, sig) {
		return errNew(ErrorCodeInvalidSignature, "push send signature verification failed")
	}
	return nil
}
