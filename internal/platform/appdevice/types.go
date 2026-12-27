package appdevice

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ProtocolVersion = 1
	utcNanoLayout   = "2006-01-02T15:04:05.000000000Z"

	CapabilityChat          = "chat"
	CapabilityApprovals     = "approvals"
	CapabilityNotifications = "notifications"
	CapabilityVoice         = "voice"
	CapabilityVision        = "vision"
	CapabilityCanvas        = "canvas"
	CapabilityNodes         = "nodes"
	CapabilityDesktopUse    = "desktop-use"
	CapabilityConfigAdmin   = "config_admin"

	PlatformIOS     = "ios"
	PlatformAndroid = "android"
	PlatformMacOS   = "macos"
	PlatformLinux   = "linux"
	PlatformWindows = "windows"
	PlatformWeb     = "web"

	RoleCompanion  = "companion"
	RoleExecutor   = "executor"
	RoleStandalone = "standalone"

	MeshRoleStandby = "standby"

	KeyAlgEd25519   = "ed25519"
	KeyAlgECDSAP256 = "ecdsa_p256"

	SigFormatEd25519 = "ed25519"
	SigFormatASN1DER = "asn1_der"
	SigFormatP1363   = "p1363"

	PairingStatePending  = "pending"
	PairingStateApproved = "approved"
	PairingStateRejected = "rejected"
	PairingStateExpired  = "expired"
	PairingStateClaimed  = "claimed"

	GrantStatePending  = "pending"
	GrantStateApproved = "approved"
	GrantStateRejected = "rejected"
	GrantStateExpired  = "expired"

	PushProviderGateway     = "gateway"
	PushProviderAPNs        = "apns"
	PushProviderFCM         = "fcm"
	PushProviderUnifiedPush = "unifiedpush"

	PushEnvProduction = "production"
	PushEnvSandbox    = "sandbox"

	PushPriorityNormal        = "normal"
	PushPriorityTimeSensitive = "time_sensitive"
	PushPriorityUrgent        = "urgent"

	PushEventApproval       = "approval"
	PushEventClarification  = "clarification"
	PushEventTurnCompleted  = "turn_completed"
	PushEventProactiveAlert = "proactive_alert"
	PushEventIncomingCall   = "incoming_call"
	PushEventJobFailed      = "job_failed"
	PushEventResolved       = "resolved"
	PushEventTest           = "test"
	PushEventReminder       = "reminder"

	PushStatePending      = "pending"
	PushStateHeld         = "held"
	PushStateSent         = "sent"
	PushStateShown        = "shown"
	PushStateNotShown     = "not_shown"
	PushStateFailed       = "failed"
	PushStateSuperseded   = "superseded"
	PushStateFallbackSent = "fallback_sent"

	PushStatusStateOn          = "on"
	PushStatusStateOff         = "off"
	PushStatusStateUnreachable = "unreachable"

	PushCheckResultArrived  = "arrived"
	PushCheckResultNotShown = "not_shown"

	NotificationTierNeedsMe     = "needs_me"
	NotificationTierAllFinished = "all_finished"

	AttachmentKindImage = "image"
	AttachmentKindAudio = "audio"
	AttachmentKindFile  = "file"

	MaxDeviceNameRunes     = 80
	DeviceCredentialPrefix = "aura_dev_"
)

var validCapabilities = map[string]bool{
	CapabilityChat:          true,
	CapabilityApprovals:     true,
	CapabilityNotifications: true,
	CapabilityVoice:         true,
	CapabilityVision:        true,
	CapabilityCanvas:        true,
	CapabilityNodes:         true,
	CapabilityDesktopUse:    true,
	CapabilityConfigAdmin:   true,
}

var validPlatforms = map[string]bool{
	PlatformIOS:     true,
	PlatformAndroid: true,
	PlatformMacOS:   true,
	PlatformLinux:   true,
	PlatformWindows: true,
	PlatformWeb:     true,
}

func formatUTCNano(t time.Time) string {
	return t.UTC().Format(utcNanoLayout)
}

func NormalizeCapabilities(caps []string) ([]string, error) {
	if len(caps) == 0 {
		return nil, invalidArg("at least one capability is required")
	}
	seen := make(map[string]bool, len(caps))
	out := make([]string, 0, len(caps))
	for _, raw := range caps {
		c := strings.ToLower(strings.TrimSpace(raw))
		if !validCapabilities[c] {
			return nil, invalidArg("unsupported capability: " + raw)
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out, nil
}

func ValidateDeviceName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > MaxDeviceNameRunes {
		return "", invalidArg("device name must be between 1 and 80 characters")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", invalidArg("device name must not contain null bytes")
	}
	return trimmed, nil
}

func ValidatePlatform(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if !validPlatforms[p] {
		return "", invalidArg("unsupported device platform: " + raw)
	}
	return p, nil
}

func ValidateNotificationTier(raw string) (string, error) {
	tier := strings.ToLower(strings.TrimSpace(raw))
	switch tier {
	case NotificationTierNeedsMe, NotificationTierAllFinished:
		return tier, nil
	default:
		return "", invalidArg("unsupported notification_tier: " + raw)
	}
}

func ValidateDeviceRole(raw string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	switch role {
	case RoleCompanion, RoleExecutor, RoleStandalone:
		return role, nil
	default:
		return "", invalidArg("unsupported device role: " + raw)
	}
}

func DeviceRoleRank(role string) int {
	switch role {
	case RoleCompanion:
		return 0
	case RoleExecutor:
		return 1
	case RoleStandalone:
		return 2
	default:
		return -1
	}
}

type Device struct {
	ID                  string    `json:"id"`
	OwnerID             string    `json:"owner_id"`
	PrincipalID         string    `json:"principal_id"`
	PrincipalClass      string    `json:"principal_class"`
	Name                string    `json:"name"`
	Platform            string    `json:"platform"`
	Via                 string    `json:"via,omitempty"`
	PublicKeyAlg        string    `json:"public_key_alg"`
	PublicKeyB64        string    `json:"public_key_b64"`
	Capabilities        []string  `json:"capabilities"`
	CredentialVersion   int       `json:"credential_version"`
	PushProvider        string    `json:"push_provider,omitempty"`
	PushTarget          string    `json:"-"`
	PushEnvironment     string    `json:"push_environment,omitempty"`
	PushP256DH          string    `json:"-"`
	PushAuthEnc         []byte    `json:"-"`
	PushRegisteredAt    time.Time `json:"-"`
	PushCheckedAt       time.Time `json:"-"`
	PushCheckResult     string    `json:"-"`
	NotificationTier    string    `json:"notification_tier,omitempty"`
	PairedAt            time.Time `json:"paired_at"`
	LastSeenAt          time.Time `json:"last_seen_at"`
	IdleExpiresAt       time.Time `json:"idle_expires_at"`
	RevokedAt           time.Time `json:"revoked_at,omitempty"`
	secretSHA256        string
	prevSecretSHA256    string
	prevSecretExpiresAt time.Time
	lastRotateKey       string
}

func (d *Device) HasCapability(capName string) bool {
	if d == nil {
		return false
	}
	return slices.Contains(d.Capabilities, capName)
}

func (d *Device) Active() bool {
	return d != nil && d.RevokedAt.IsZero()
}

type PairingCode struct {
	ID             string    `json:"id"`
	OwnerID        string    `json:"owner_id"`
	CreatedBy      string    `json:"created_by"`
	RequestedRole  string    `json:"requested_role"`
	IncludeMesh    bool      `json:"include_mesh"`
	FailedAttempts int       `json:"failed_attempts"`
	LockedUntil    time.Time `json:"locked_until,omitempty"`
	ConsumedAt     time.Time `json:"consumed_at,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
	CreatedAt      time.Time `json:"created_at"`
}

type MeshEnrollRequest struct {
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name"`
	MeshRole     string `json:"mesh_role"`
	SigAlg       string `json:"sig_alg"`
	PubKeySigB64 string `json:"pubkey_sig_b64"`
	KEMAlg       string `json:"kem_alg"`
	PubKeyKEMB64 string `json:"pubkey_kem_b64"`
	Endpoint     string `json:"endpoint,omitempty"`
}

type MeshBootstrapBundle struct {
	RelayGroupID        string          `json:"relay_group_id"`
	RelayURL            string          `json:"relay_url,omitempty"`
	KeyEpoch            int64           `json:"key_epoch"`
	PrimaryNodeID       string          `json:"primary_node_id"`
	PrimarySigAlg       string          `json:"primary_sig_alg"`
	PrimaryPubKeySigB64 string          `json:"primary_pubkey_sig_b64"`
	PrimaryKEMAlg       string          `json:"primary_kem_alg"`
	PrimaryPubKeyKEMB64 string          `json:"primary_pubkey_kem_b64"`
	WrappedEpochKey     json.RawMessage `json:"wrapped_epoch_key,omitempty"`
}

type PairingSettledEvent struct {
	DeviceID      string
	OwnerID       string
	DeviceName    string
	Platform      string
	RequestedRole string
	Capabilities  []string
	MeshEnroll    *MeshEnrollRequest
}

type PairingApprovalMesh struct {
	NodeID       string `json:"node_id"`
	MeshRole     string `json:"mesh_role"`
	SigAlg       string `json:"sig_alg"`
	SigKeyPrefix string `json:"sig_key_prefix"`
	KEMAlg       string `json:"kem_alg"`
	KEMKeyPrefix string `json:"kem_key_prefix"`
	LeaderNotice string `json:"leader_notice"`
}

type PairingApprovalPayload struct {
	CodeID      string               `json:"code_id"`
	DeviceName  string               `json:"device_name"`
	Platform    string               `json:"platform"`
	Role        string               `json:"role"`
	RoleLabel   string               `json:"role_label,omitempty"`
	MatchNumber string               `json:"match_number"`
	Via         string               `json:"via"`
	Abilities   []string             `json:"abilities"`
	Mesh        *PairingApprovalMesh `json:"mesh,omitempty"`
}

type PairingRequest struct {
	ID                    string             `json:"id"`
	PairingCodeID         string             `json:"pairing_code_id"`
	DeviceName            string             `json:"device_name"`
	Platform              string             `json:"platform"`
	PublicKeyAlg          string             `json:"public_key_alg"`
	PublicKeyB64          string             `json:"public_key_b64"`
	RequestedCapabilities []string           `json:"requested_capabilities"`
	RequestedRole         string             `json:"requested_role"`
	Via                   string             `json:"via,omitempty"`
	MeshEnroll            *MeshEnrollRequest `json:"mesh_enroll,omitempty"`
	ApprovalTokenID       string             `json:"approval_token_id,omitempty"`
	State                 string             `json:"state"`
	DeviceID              string             `json:"device_id,omitempty"`
	ExpiresAt             time.Time          `json:"expires_at"`
	CreatedAt             time.Time          `json:"created_at"`
	DecidedAt             time.Time          `json:"decided_at,omitempty"`
}

type GrantRequest struct {
	ID                    string    `json:"id"`
	DeviceID              string    `json:"device_id"`
	RequestedCapabilities []string  `json:"requested_capabilities"`
	ApprovalTokenID       string    `json:"approval_token_id,omitempty"`
	State                 string    `json:"state"`
	RequestedBy           string    `json:"requested_by"`
	ExpiresAt             time.Time `json:"expires_at"`
	CreatedAt             time.Time `json:"created_at"`
	DecidedAt             time.Time `json:"decided_at,omitempty"`
}

type ApprovalChallenge struct {
	Nonce           string    `json:"nonce"`
	TokenID         string    `json:"token_id"`
	DeviceID        string    `json:"device_id"`
	ArgumentsDigest string    `json:"arguments_digest"`
	PreviewDigest   string    `json:"preview_digest,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type DevicePushStatus struct {
	State            string `json:"state"`
	Provider         string `json:"provider,omitempty"`
	CheckedAt        string `json:"checked_at,omitempty"`
	CheckResult      string `json:"check_result,omitempty"`
	NotificationTier string `json:"notification_tier,omitempty"`
}

type UpsertDevicePushRequest struct {
	DeviceID         string
	Provider         string
	Environment      string
	Target           string
	P256DH           string
	Auth             string
	NotificationTier string
}

type PushDelivery struct {
	ID            string    `json:"id"`
	DeviceID      string    `json:"device_id"`
	EventType     string    `json:"event_type"`
	RefID         string    `json:"ref_id"`
	Priority      string    `json:"priority"`
	CollapseKey   string    `json:"collapse_key,omitempty"`
	State         string    `json:"state"`
	Attempts      int       `json:"attempts"`
	NotBefore     time.Time `json:"not_before,omitempty"`
	LastErrorCode string    `json:"last_error_code,omitempty"`
	Title         string    `json:"-"`
	Text          string    `json:"-"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	SentAt        time.Time `json:"sent_at,omitempty"`
	AckedAt       time.Time `json:"acked_at,omitempty"`
	FallbackAfter time.Time `json:"fallback_after,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type PushAckResult struct {
	DeliveryID string
	DeviceID   string
	OwnerID    string
	EventType  string
	Shown      bool
	AfterMS    int64
}

type AttachmentUpload struct {
	SessionID           string          `json:"session_id"`
	UploadKey           string          `json:"upload_key"`
	SHA256              string          `json:"sha256"`
	Kind                string          `json:"kind"`
	PrimaryArtifactID   string          `json:"primary_artifact_id"`
	CompanionArtifactID []string        `json:"companion_artifact_ids,omitempty"`
	PartJSON            json.RawMessage `json:"part"`
	CreatedAt           time.Time       `json:"created_at"`
}

type IdentityProof struct {
	ProtocolVersion          int               `json:"protocol_version"`
	Fingerprint              string            `json:"fingerprint"`
	PublicKeyEd25519         string            `json:"public_key_ed25519"`
	PublicBaseURL            string            `json:"public_base_url"`
	Nonce                    string            `json:"nonce"`
	Signature                string            `json:"signature"`
	RelayRouteID             string            `json:"relay_route_id,omitempty"`
	RelayStaticX25519B64     string            `json:"relay_static_x25519_b64,omitempty"`
	RelayBindingSignatureB64 string            `json:"relay_binding_signature_b64,omitempty"`
	ServerVersion            string            `json:"server_version,omitempty"`
	APILevel                 int               `json:"api_level,omitempty"`
	MinClientVersion         map[string]string `json:"min_client_version,omitempty"`
	BootID                   string            `json:"boot_id,omitempty"`
	DataEpoch                int64             `json:"data_epoch,omitempty"`
}
