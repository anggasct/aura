package relayproto

import (
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"math/bits"
	"net/url"
	"strings"
)

const (
	Subprotocol = "aura-relay.v1"

	DaemonFrameHeaderSize       = 20
	DefaultMaxFrameBytes        = 262144
	DefaultMaxNoisePayloadBytes = DefaultMaxFrameBytes - DaemonFrameHeaderSize

	RouteIDLen           = 32
	SessionIDBytes       = 16
	SessionIDHexLen      = 32
	ChallengeNonceBytes  = 32
	ChallengeNonceHexLen = 64
	MinPoWNonceHexLen    = 2
	MaxPoWNonceHexLen    = 128
	MaxPoWBits           = 32

	CloseCodeBadRequest      = 4400
	CloseCodeAuthFailed      = 4401
	CloseCodeDaemonOffline   = 4404
	CloseCodeQueueOverflow   = 4408
	CloseCodeRateLimited     = 4429
	CloseCodeSessionShutdown = 4410

	MsgTypeChallenge    = "challenge"
	MsgTypeRegister     = "register"
	MsgTypeRegistered   = "registered"
	MsgTypeSessionOpen  = "session_open"
	MsgTypeSessionClose = "session_close"
	MsgTypeConnect      = "connect"
	MsgTypePoWChallenge = "pow_challenge"
	MsgTypePoWSolve     = "pow_solve"
	MsgTypeReady        = "ready"

	routeSalt           = "aura-relay-route-salt-v1"
	routeInfo           = "aura-relay-route-v1"
	registerDomain      = "aura-relay-register-v1\x00"
	powDomain           = "aura-relay-pow-v1\x00"
	x25519BindDomain    = "aura-relay-x25519-bind-v1\x00"
	noiseProloguePrefix = "aura-relay-noise-nk-v1\x00"
)

var routeBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

type ControlEnvelope struct {
	Type string `json:"type"`
}

type ChallengeMessage struct {
	Type           string `json:"type"`
	Nonce          string `json:"nonce"`
	RelayHost      string `json:"relay_host"`
	PoWBits        int    `json:"pow_bits"`
	ServerTimeUnix int64  `json:"server_time_unix"`
}

type RegisterMessage struct {
	Type             string `json:"type"`
	RouteID          string `json:"route_id"`
	Ed25519PubKeyB64 string `json:"ed25519_pubkey_b64"`
	SignatureB64     string `json:"signature_b64"`
	PoWNonce         string `json:"pow_nonce,omitempty"`
}

type RegisteredMessage struct {
	Type          string `json:"type"`
	RouteID       string `json:"route_id"`
	MaxFrameBytes int    `json:"max_frame_bytes"`
	MaxSessions   int    `json:"max_sessions"`
	HeartbeatSec  int    `json:"heartbeat_sec"`
}

type SessionOpenMessage struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
}

type SessionCloseMessage struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
}

type ClientConnectMessage struct {
	Type    string `json:"type"`
	RouteID string `json:"route_id"`
}

type PoWChallengeMessage struct {
	Type    string `json:"type"`
	Nonce   string `json:"nonce"`
	PoWBits int    `json:"pow_bits"`
}

type PoWSolveMessage struct {
	Type     string `json:"type"`
	PoWNonce string `json:"pow_nonce"`
}

type ClientReadyMessage struct {
	Type          string `json:"type"`
	SessionID     string `json:"session_id"`
	MaxFrameBytes int    `json:"max_frame_bytes"`
}

func DeriveRouteID(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errNew(ErrorCodeInvalidArgument, "ed25519 public key must be 32 bytes")
	}
	raw, err := hkdf.Key(sha256.New, pub, []byte(routeSalt), routeInfo, 20)
	if err != nil {
		return "", errWrap(ErrorCodeInvalidArgument, "derive route id", err)
	}
	return strings.ToLower(routeBase32.EncodeToString(raw)), nil
}

func ValidateRouteID(routeID string) error {
	if len(routeID) != RouteIDLen {
		return errNew(ErrorCodeInvalidArgument, "route_id must be 32 characters")
	}
	for i := range len(routeID) {
		c := routeID[i]
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return errNew(ErrorCodeInvalidArgument, "route_id must be lowercase base32")
		}
	}
	return nil
}

func CanonicalHostPort(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errNew(ErrorCodeInvalidArgument, "relay host is required")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errNew(ErrorCodeInvalidArgument, "relay host must not contain null bytes")
	}
	toParse := trimmed
	hasScheme := strings.Contains(trimmed, "://")
	if !hasScheme {
		toParse = "wss://" + trimmed
	}
	parsed, err := url.Parse(toParse)
	if err != nil {
		return "", errNew(ErrorCodeInvalidArgument, "invalid relay host or url")
	}
	if parsed.User != nil {
		return "", errNew(ErrorCodeInvalidArgument, "relay url must not contain credentials")
	}
	hostname := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if hostname == "" {
		return "", errNew(ErrorCodeInvalidArgument, "relay host must not be empty")
	}
	if strings.ContainsAny(hostname, " \t\r\n/") {
		return "", errNew(ErrorCodeInvalidArgument, "relay host contains invalid characters")
	}
	port := parsed.Port()
	scheme := strings.ToLower(parsed.Scheme)
	if port == "443" && (scheme == "wss" || scheme == "https" || !hasScheme) {
		port = ""
	}
	if port == "80" && hasScheme && (scheme == "ws" || scheme == "http") {
		port = ""
	}
	host := hostname
	if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return host, nil
}

func DecodeHexNonce32(nonceHex string) ([]byte, error) {
	if len(nonceHex) != ChallengeNonceHexLen {
		return nil, errNew(ErrorCodeInvalidArgument, "challenge nonce must be 64 lowercase hex characters")
	}
	if !isLowerHex(nonceHex) {
		return nil, errNew(ErrorCodeInvalidArgument, "challenge nonce must be lowercase hex")
	}
	raw, err := hex.DecodeString(nonceHex)
	if err != nil || len(raw) != ChallengeNonceBytes {
		return nil, errNew(ErrorCodeInvalidArgument, "invalid challenge nonce hex")
	}
	return raw, nil
}

func DecodeSessionID(sessionHex string) ([SessionIDBytes]byte, error) {
	var out [SessionIDBytes]byte
	if len(sessionHex) != SessionIDHexLen || !isLowerHex(sessionHex) {
		return out, errNew(ErrorCodeInvalidArgument, "session_id must be 32 lowercase hex characters")
	}
	raw, err := hex.DecodeString(sessionHex)
	if err != nil || len(raw) != SessionIDBytes {
		return out, errNew(ErrorCodeInvalidArgument, "invalid session_id hex")
	}
	copy(out[:], raw)
	return out, nil
}

func EncodeSessionID(id [SessionIDBytes]byte) string {
	return hex.EncodeToString(id[:])
}

func BuildRegisterMessage(routeID, canonicalRelayHost string, nonceRaw32 []byte) ([]byte, error) {
	if err := ValidateRouteID(routeID); err != nil {
		return nil, err
	}
	if canonicalRelayHost == "" || strings.ContainsRune(canonicalRelayHost, 0) {
		return nil, errNew(ErrorCodeInvalidArgument, "canonical relay host is invalid")
	}
	if len(nonceRaw32) != ChallengeNonceBytes {
		return nil, errNew(ErrorCodeInvalidArgument, "challenge nonce must be 32 raw bytes")
	}
	msg := make([]byte, 0, len(registerDomain)+len(routeID)+1+len(canonicalRelayHost)+1+len(nonceRaw32))
	msg = append(msg, registerDomain...)
	msg = append(msg, routeID...)
	msg = append(msg, 0)
	msg = append(msg, canonicalRelayHost...)
	msg = append(msg, 0)
	msg = append(msg, nonceRaw32...)
	return msg, nil
}

func VerifyRegisterSignature(pub ed25519.PublicKey, routeID, canonicalRelayHost string, nonceRaw32, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return errNew(ErrorCodeInvalidSignature, "ed25519 public key must be 32 bytes")
	}
	if len(sig) != ed25519.SignatureSize {
		return errNew(ErrorCodeInvalidSignature, "ed25519 signature must be 64 bytes")
	}
	derived, err := DeriveRouteID(pub)
	if err != nil {
		return err
	}
	if derived != routeID {
		return errNew(ErrorCodeInvalidSignature, "route_id does not match ed25519 public key")
	}
	msg, err := BuildRegisterMessage(routeID, canonicalRelayHost, nonceRaw32)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, msg, sig) {
		return errNew(ErrorCodeInvalidSignature, "relay registration signature verification failed")
	}
	return nil
}

func BuildX25519BindingMessage(routeID string, rpkRaw32 []byte) ([]byte, error) {
	if err := ValidateRouteID(routeID); err != nil {
		return nil, err
	}
	if len(rpkRaw32) != 32 {
		return nil, errNew(ErrorCodeInvalidArgument, "x25519 public key must be 32 bytes")
	}
	msg := make([]byte, 0, len(x25519BindDomain)+len(routeID)+1+len(rpkRaw32))
	msg = append(msg, x25519BindDomain...)
	msg = append(msg, routeID...)
	msg = append(msg, 0)
	msg = append(msg, rpkRaw32...)
	return msg, nil
}

func VerifyX25519BindingSignature(pub ed25519.PublicKey, routeID string, rpkRaw32, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return errNew(ErrorCodeInvalidSignature, "ed25519 public key must be 32 bytes")
	}
	if len(sig) != ed25519.SignatureSize {
		return errNew(ErrorCodeInvalidSignature, "ed25519 signature must be 64 bytes")
	}
	derived, err := DeriveRouteID(pub)
	if err != nil {
		return err
	}
	if derived != routeID {
		return errNew(ErrorCodeInvalidSignature, "route_id does not match ed25519 public key")
	}
	msg, err := BuildX25519BindingMessage(routeID, rpkRaw32)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, msg, sig) {
		return errNew(ErrorCodeInvalidSignature, "relay x25519 binding signature verification failed")
	}
	return nil
}

func DecodePoWNonce(powNonceHex string) ([]byte, error) {
	if len(powNonceHex) < MinPoWNonceHexLen || len(powNonceHex) > MaxPoWNonceHexLen || len(powNonceHex)%2 != 0 {
		return nil, errNew(ErrorCodeInvalidPoW, "pow_nonce must be 2 to 128 even-length lowercase hex characters")
	}
	if !isLowerHex(powNonceHex) {
		return nil, errNew(ErrorCodeInvalidPoW, "pow_nonce must be lowercase hex")
	}
	raw, err := hex.DecodeString(powNonceHex)
	if err != nil || len(raw) == 0 || len(raw) > 64 {
		return nil, errNew(ErrorCodeInvalidPoW, "invalid pow_nonce hex encoding")
	}
	return raw, nil
}

func VerifyPoW(nonceRaw32 []byte, powNonceHex string, powBits int) error {
	if powBits == 0 {
		return nil
	}
	if powBits < 0 || powBits > MaxPoWBits {
		return errNew(ErrorCodeInvalidPoW, "pow_bits out of supported range")
	}
	if len(nonceRaw32) != ChallengeNonceBytes {
		return errNew(ErrorCodeInvalidArgument, "challenge nonce must be 32 raw bytes")
	}
	powBytes, err := DecodePoWNonce(powNonceHex)
	if err != nil {
		return err
	}
	sum := computePoWHash(nonceRaw32, powBytes)
	if leadingZeroBits(sum[:]) < powBits {
		return errNew(ErrorCodeInvalidPoW, "proof-of-work difficulty not met")
	}
	return nil
}

func SolvePoW(ctx context.Context, nonceRaw32 []byte, powBits int) (string, error) {
	if powBits == 0 {
		return "", nil
	}
	if powBits < 0 || powBits > MaxPoWBits {
		return "", errNew(ErrorCodeInvalidPoW, "pow_bits out of supported range")
	}
	if len(nonceRaw32) != ChallengeNonceBytes {
		return "", errNew(ErrorCodeInvalidArgument, "challenge nonce must be 32 raw bytes")
	}
	var buf [8]byte
	for counter := uint64(0); ; counter++ {
		if counter&0x0fff == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		binary.BigEndian.PutUint64(buf[:], counter)
		sum := computePoWHash(nonceRaw32, buf[:])
		if leadingZeroBits(sum[:]) >= powBits {
			return hex.EncodeToString(buf[:]), nil
		}
	}
}

func computePoWHash(nonceRaw32, powNonceBytes []byte) [sha256.Size]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(powDomain))
	_, _ = h.Write(nonceRaw32)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(powNonceBytes)
	var out [sha256.Size]byte
	h.Sum(out[:0])
	return out
}

func leadingZeroBits(data []byte) int {
	total := 0
	for _, b := range data {
		if b == 0 {
			total += 8
			continue
		}
		total += bits.LeadingZeros8(b)
		break
	}
	return total
}

func EncodeDaemonFrame(sessionID [SessionIDBytes]byte, flags byte, noisePayload []byte) []byte {
	out := make([]byte, DaemonFrameHeaderSize+len(noisePayload))
	copy(out[:SessionIDBytes], sessionID[:])
	out[16] = flags
	copy(out[DaemonFrameHeaderSize:], noisePayload)
	return out
}

func DecodeDaemonFrame(raw []byte, maxNoisePayload int) (sessionID [SessionIDBytes]byte, flags byte, payload []byte, err error) {
	if len(raw) < DaemonFrameHeaderSize {
		return sessionID, 0, nil, errNew(ErrorCodeProtocolViolation, "daemon relay frame shorter than header")
	}
	if raw[17] != 0 || raw[18] != 0 || raw[19] != 0 {
		return sessionID, 0, nil, errNew(ErrorCodeProtocolViolation, "daemon relay frame reserved bytes must be zero")
	}
	bodyLen := len(raw) - DaemonFrameHeaderSize
	if maxNoisePayload > 0 && bodyLen > maxNoisePayload {
		return sessionID, 0, nil, errNew(ErrorCodeFrameTooLarge, "daemon relay frame exceeds maximum payload size")
	}
	copy(sessionID[:], raw[:SessionIDBytes])
	flags = raw[16]
	payload = raw[DaemonFrameHeaderSize:]
	return sessionID, flags, payload, nil
}

func isLowerHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
