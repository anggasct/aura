package nodeclient

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const (
	ProtocolVersionV1  = "node.v1"
	ProtocolVersionV2  = "node.v2"
	ProtocolMajorV2    = 2
	SigAlgEd25519      = "ed25519"
	MaxCommandLeaseTTL = 60 * time.Second
	maxReplayEntries   = 4096
)

type CommandFrame struct {
	ProtocolVersion    string          `json:"protocol_version"`
	IntentID           string          `json:"intent_id"`
	CommandID          string          `json:"command_id"`
	DeviceID           string          `json:"device_id"`
	CapabilityID       string          `json:"capability_id"`
	Action             string          `json:"action"`
	Params             json.RawMessage `json:"params"`
	VisibleIndicator   bool            `json:"visible_indicator"`
	PolicyMode         string          `json:"policy_mode"`
	IssuedAt           string          `json:"issued_at"`
	ExpiresAt          string          `json:"expires_at"`
	SigAlg             string          `json:"sig_alg"`
	ServerSignatureB64 string          `json:"server_signature_b64"`
}

type ReplayCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func NewReplayCache() *ReplayCache {
	return &ReplayCache{entries: map[string]time.Time{}}
}

func (c *ReplayCache) Claim(intentID string, expiresAt, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, exp := range c.entries {
		if !now.Before(exp) {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[intentID]; exists {
		return false
	}
	if len(c.entries) >= maxReplayEntries {
		return false
	}
	c.entries[intentID] = expiresAt.Add(MaxCommandLeaseTTL)
	return true
}

func canonicalParamsHash(params json.RawMessage) string {
	trimmed := strings.TrimSpace(string(params))
	if trimmed == "" || trimmed == "null" {
		trimmed = "{}"
	}
	var generic any
	if err := json.Unmarshal([]byte(trimmed), &generic); err == nil {
		if encoded, err := json.Marshal(generic); err == nil {
			sum := sha256.Sum256(encoded)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

func CanonicalSigningPayload(cmd *CommandFrame) []byte {
	parts := []string{
		"aura-node-cmd-v1",
		cmd.DeviceID,
		cmd.IntentID,
		cmd.CapabilityID,
		cmd.Action,
		canonicalParamsHash(cmd.Params),
		cmd.IssuedAt,
		cmd.ExpiresAt,
	}
	return []byte(strings.Join(parts, "\x00"))
}

func VerifyCommandLease(cmd *CommandFrame, serverPubKey ed25519.PublicKey, now time.Time, replay *ReplayCache) error {
	if cmd == nil {
		return newErr(ErrorCodeInvalidArgument, "command frame must not be nil")
	}
	if cmd.ProtocolVersion != ProtocolVersionV1 {
		return errorf(ErrorCodeInvalidArgument, "unsupported protocol_version %q", cmd.ProtocolVersion)
	}
	if strings.TrimSpace(cmd.IntentID) == "" || strings.TrimSpace(cmd.CommandID) == "" || strings.TrimSpace(cmd.DeviceID) == "" {
		return newErr(ErrorCodeInvalidArgument, "command lease missing required identifiers")
	}
	issuedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(cmd.IssuedAt))
	if err != nil {
		return newErr(ErrorCodeInvalidArgument, "invalid issued_at")
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(cmd.ExpiresAt))
	if err != nil {
		return newErr(ErrorCodeInvalidArgument, "invalid expires_at")
	}
	ttl := expiresAt.Sub(issuedAt)
	if ttl <= 0 || ttl > MaxCommandLeaseTTL {
		return newErr(ErrorCodeLeaseExpired, "command lease ttl exceeds 60s ceiling")
	}
	if !now.Before(expiresAt) {
		return newErr(ErrorCodeLeaseExpired, "command lease has expired")
	}
	sig, err := base64.StdEncoding.DecodeString(cmd.ServerSignatureB64)
	if err != nil {
		return newErr(ErrorCodeInvalidSignature, "invalid signature base64")
	}
	payload := CanonicalSigningPayload(cmd)
	switch cmd.SigAlg {
	case SigAlgEd25519:
		if len(serverPubKey) != ed25519.PublicKeySize || !ed25519.Verify(serverPubKey, payload, sig) {
			return newErr(ErrorCodeInvalidSignature, "ed25519 signature verification failed")
		}
	default:
		return errorf(ErrorCodeUnsupportedSigAlg, "unsupported sig_alg %q", cmd.SigAlg)
	}
	if replay != nil && !replay.Claim(cmd.IntentID, expiresAt, now) {
		return newErr(ErrorCodeLeaseReplayed, "command intent_id has already been executed")
	}
	return nil
}

const (
	AbortScopeAll     = "all"
	AbortScopeCommand = "command"
)

type AbortFrame struct {
	DeviceID           string `json:"device_id"`
	Scope              string `json:"scope"`
	CommandID          string `json:"command_id,omitempty"`
	IssuedAt           string `json:"issued_at"`
	ExpiresAt          string `json:"expires_at"`
	SigAlg             string `json:"sig_alg"`
	ServerSignatureB64 string `json:"server_signature_b64"`
}

func CanonicalAbortSigningPayload(abort *AbortFrame) []byte {
	parts := []string{
		"aura-node-abort-v1",
		abort.DeviceID,
		abort.Scope,
		abort.CommandID,
		abort.IssuedAt,
		abort.ExpiresAt,
	}
	return []byte(strings.Join(parts, "\x00"))
}

func VerifyAbortFrame(abort *AbortFrame, serverPubKey ed25519.PublicKey, now time.Time, replay *ReplayCache) error {
	if abort == nil {
		return newErr(ErrorCodeInvalidArgument, "abort frame must not be nil")
	}
	for _, field := range []string{abort.DeviceID, abort.Scope, abort.CommandID, abort.IssuedAt, abort.ExpiresAt} {
		if strings.ContainsRune(field, 0) {
			return newErr(ErrorCodeInvalidArgument, "abort frame fields must not contain null bytes")
		}
	}
	if strings.TrimSpace(abort.DeviceID) == "" || (abort.Scope != AbortScopeAll && abort.Scope != AbortScopeCommand) {
		return newErr(ErrorCodeInvalidArgument, "abort frame missing valid device_id or scope")
	}
	if abort.Scope == AbortScopeCommand && strings.TrimSpace(abort.CommandID) == "" {
		return newErr(ErrorCodeInvalidArgument, "command_id is required for command-scoped abort")
	}
	issuedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(abort.IssuedAt))
	if err != nil {
		return newErr(ErrorCodeInvalidArgument, "invalid abort issued_at")
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(abort.ExpiresAt))
	if err != nil {
		return newErr(ErrorCodeInvalidArgument, "invalid abort expires_at")
	}
	ttl := expiresAt.Sub(issuedAt)
	if ttl <= 0 || ttl > MaxCommandLeaseTTL {
		return newErr(ErrorCodeLeaseExpired, "abort ttl exceeds 60s ceiling")
	}
	if !now.Before(expiresAt) {
		return newErr(ErrorCodeLeaseExpired, "abort frame has expired")
	}
	sig, err := base64.StdEncoding.DecodeString(abort.ServerSignatureB64)
	if err != nil {
		return newErr(ErrorCodeInvalidSignature, "invalid abort signature base64")
	}
	payload := CanonicalAbortSigningPayload(abort)
	switch abort.SigAlg {
	case SigAlgEd25519:
		if len(serverPubKey) != ed25519.PublicKeySize || !ed25519.Verify(serverPubKey, payload, sig) {
			return newErr(ErrorCodeInvalidSignature, "ed25519 abort signature verification failed")
		}
	default:
		return errorf(ErrorCodeUnsupportedSigAlg, "unsupported abort sig_alg %q", abort.SigAlg)
	}
	if replay != nil {
		sum := sha256.Sum256(payload)
		abortKey := "abort:" + hex.EncodeToString(sum[:])
		if !replay.Claim(abortKey, expiresAt, now) {
			return newErr(ErrorCodeLeaseReplayed, "abort frame has already been processed")
		}
	}
	return nil
}
