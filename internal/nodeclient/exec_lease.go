package nodeclient

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

const (
	MaxExecLeaseTTL       = 60 * time.Second
	MaxRemoteExecLeaseTTL = 300 * time.Second
	MaxExecTimeout        = 24 * time.Hour
	MaxExecTimeoutMS      = int64(MaxExecTimeout / time.Millisecond)
	MaxStreamChunkBytes   = 16 * 1024
	MaxTotalOutputBytes   = 256 * 1024

	CapRemoteWorkspaceRead  = "remote.workspace_read"
	CapRemoteWorkspaceWrite = "remote.workspace_write"
	CapRemoteExec           = "remote.exec"
	CapRemoteBrowserDesktop = "remote.browser_desktop"
)

type ExecFrame struct {
	ProtocolVersion    string          `json:"protocol_version"`
	IntentID           string          `json:"intent_id"`
	CommandID          string          `json:"command_id"`
	DeviceID           string          `json:"device_id"`
	CapabilityID       string          `json:"capability_id"`
	ToolName           string          `json:"tool_name"`
	ToolVersion        string          `json:"tool_version"`
	WorkspaceAlias     string          `json:"workspace_alias"`
	Containment        string          `json:"containment"`
	AccessMode         string          `json:"access_mode"`
	Args               json.RawMessage `json:"args"`
	ArgsSHA256         string          `json:"args_sha256"`
	TimeoutMS          int64           `json:"timeout_ms"`
	Background         bool            `json:"background"`
	VisibleIndicator   bool            `json:"visible_indicator"`
	IssuedAt           string          `json:"issued_at"`
	ExpiresAt          string          `json:"expires_at"`
	SigAlg             string          `json:"sig_alg"`
	ServerSignatureB64 string          `json:"server_signature_b64"`
}

type ExecStreamFrame struct {
	CommandID string `json:"command_id"`
	IntentID  string `json:"intent_id"`
	Seq       int    `json:"seq"`
	Channel   string `json:"channel"`
	Chunk     string `json:"chunk"`
}

type ExecResultFrame struct {
	CommandID             string          `json:"command_id"`
	IntentID              string          `json:"intent_id"`
	Status                string          `json:"status"`
	ErrorCode             string          `json:"error_code,omitempty"`
	ErrorMessage          string          `json:"error_message,omitempty"`
	VisibleIndicatorShown bool            `json:"visible_indicator_shown"`
	WorkspaceTainted      bool            `json:"workspace_tainted"`
	Untrusted             bool            `json:"untrusted"`
	Truncated             bool            `json:"truncated"`
	ArtifactIDs           []string        `json:"artifact_ids,omitempty"`
	Output                json.RawMessage `json:"output,omitempty"`
}

func CanonicalArgsSHA256(args json.RawMessage) string {
	return canonicalParamsHash(args)
}

func CanonicalExecSigningPayload(frame *ExecFrame) []byte {
	argsHash := frame.ArgsSHA256
	if argsHash == "" {
		argsHash = CanonicalArgsSHA256(frame.Args)
	}
	parts := []string{
		"aura-node-exec-v2",
		frame.ProtocolVersion,
		frame.DeviceID,
		frame.IntentID,
		frame.CommandID,
		frame.CapabilityID,
		frame.ToolName,
		frame.WorkspaceAlias,
		frame.Containment,
		frame.AccessMode,
		argsHash,
		strconv.FormatInt(frame.TimeoutMS, 10),
		strconv.FormatBool(frame.Background),
		frame.IssuedAt,
		frame.ExpiresAt,
	}
	return []byte(strings.Join(parts, "\x00"))
}

func maxLeaseTTLForCapability(capabilityID string) time.Duration {
	if capabilityID == CapRemoteExec {
		return MaxRemoteExecLeaseTTL
	}
	return MaxExecLeaseTTL
}

func VerifyExecLease(frame *ExecFrame, serverPubKey ed25519.PublicKey, now time.Time, replay *ReplayCache) error {
	if frame == nil {
		return newErr(ErrorCodeInvalidArgument, "exec frame must not be nil")
	}
	if frame.ProtocolVersion != ProtocolVersionV2 {
		return errorf(ErrorCodeInvalidArgument, "unsupported protocol_version %q", frame.ProtocolVersion)
	}
	for _, field := range []string{
		frame.ProtocolVersion, frame.DeviceID, frame.IntentID, frame.CommandID, frame.CapabilityID,
		frame.ToolName, frame.WorkspaceAlias, frame.Containment, frame.AccessMode,
		frame.ArgsSHA256, frame.IssuedAt, frame.ExpiresAt,
	} {
		if strings.ContainsRune(field, 0) {
			return newErr(ErrorCodeInvalidArgument, "exec frame fields must not contain null bytes")
		}
	}
	if strings.TrimSpace(frame.IntentID) == "" || strings.TrimSpace(frame.CommandID) == "" ||
		strings.TrimSpace(frame.DeviceID) == "" || strings.TrimSpace(frame.CapabilityID) == "" ||
		strings.TrimSpace(frame.ToolName) == "" {
		return newErr(ErrorCodeInvalidArgument, "exec lease missing required identifiers")
	}
	if frame.Containment != ContainmentLocked && frame.Containment != ContainmentOpen {
		return errorf(ErrorCodeInvalidArgument, "unsupported containment %q", frame.Containment)
	}
	if frame.AccessMode != AccessModeFolders && frame.AccessMode != AccessModeWhole {
		return errorf(ErrorCodeInvalidArgument, "unsupported access_mode %q", frame.AccessMode)
	}
	if frame.TimeoutMS < 0 || frame.TimeoutMS > MaxExecTimeoutMS {
		return errorf(ErrorCodeInvalidArgument, "exec timeout_ms %d exceeds 24h ceiling", frame.TimeoutMS)
	}
	computedHash := CanonicalArgsSHA256(frame.Args)
	if !strings.EqualFold(strings.TrimSpace(frame.ArgsSHA256), computedHash) {
		return newErr(ErrorCodeInvalidSignature, "exec args_sha256 does not match args payload")
	}
	issuedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(frame.IssuedAt))
	if err != nil {
		return newErr(ErrorCodeInvalidArgument, "invalid exec issued_at")
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(frame.ExpiresAt))
	if err != nil {
		return newErr(ErrorCodeInvalidArgument, "invalid exec expires_at")
	}
	maxTTL := maxLeaseTTLForCapability(frame.CapabilityID)
	ttl := expiresAt.Sub(issuedAt)
	if ttl <= 0 || ttl > maxTTL {
		return errorf(ErrorCodeLeaseExpired, "exec lease ttl exceeds %s ceiling", maxTTL)
	}
	if !now.Before(expiresAt) {
		return newErr(ErrorCodeLeaseExpired, "exec lease has expired")
	}
	sig, err := base64.StdEncoding.DecodeString(frame.ServerSignatureB64)
	if err != nil {
		return newErr(ErrorCodeInvalidSignature, "invalid exec signature base64")
	}
	payload := CanonicalExecSigningPayload(frame)
	switch frame.SigAlg {
	case SigAlgEd25519:
		if len(serverPubKey) != ed25519.PublicKeySize || !ed25519.Verify(serverPubKey, payload, sig) {
			return newErr(ErrorCodeInvalidSignature, "ed25519 exec signature verification failed")
		}
	default:
		return errorf(ErrorCodeUnsupportedSigAlg, "unsupported exec sig_alg %q", frame.SigAlg)
	}
	if replay != nil && !replay.Claim("exec:"+frame.IntentID, expiresAt, now) {
		return newErr(ErrorCodeLeaseReplayed, "exec intent_id has already been executed")
	}
	return nil
}
