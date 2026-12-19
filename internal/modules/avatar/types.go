package avatar

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	RigSchemaV1 = "avatar_rig.v1"

	PresetObsidianOrb     = "obsidian_orb"
	PresetCyanPrism       = "cyan_prism"
	PresetTacticalHalo    = "tactical_halo"
	PresetGeometricGlyph  = "geometric_glyph"
	PresetMinimalWaveform = "minimal_waveform"
	PresetCustomStylized  = "custom_stylized"
	PresetNone            = "none"

	DisplayScopeOff         = "off"
	DisplayScopeTalkOnly    = "talk_only"
	DisplayScopeTalkAndHome = "talk_and_home"

	RenderQualityAuto     = "auto"
	RenderQualityStandard = "standard"
	RenderQualityMinimal  = "minimal"

	AccentElectricCyan   = "electric_cyan"
	AccentObsidianSilver = "obsidian_silver"
	AccentEmeraldPulse   = "emerald_pulse"
	AccentAmberSignal    = "amber_signal"
	AccentVioletPrism    = "violet_prism"

	LikenessSyntheticAI  = "synthetic_ai"
	LikenessRealPerson   = "real_person"
	LikenessPublicFigure = "public_figure"

	SubjectSelfOwner           = "self_owner"
	SubjectConsentedThirdParty = "consented_third_party"

	SigAlgEd25519   = "ed25519"
	SigAlgECDSAP256 = "ecdsa_p256"

	FrameTypeViseme         = "avatar.viseme"
	FrameTypeState          = "avatar.state"
	FrameTypeProfileUpdated = "avatar.profile.updated"

	MaxManifestBytes     = 32 * 1024
	MaxStylizeImageBytes = 2 * 1024 * 1024
	MaxStylizeDimension  = 1024
	MaxAgentIDBytes      = 64
	MaxSubjectLabelRunes = 120
	MaxVisemeRateHz      = 20
	MinVisemeInterval    = 50 * time.Millisecond

	utcNanoLayout = "2006-01-02T15:04:05.000000000Z"
)

type CognitiveState string

const (
	StateIdle                CognitiveState = "idle"
	StateListening           CognitiveState = "listening"
	StateThinking            CognitiveState = "thinking"
	StateSpeaking            CognitiveState = "speaking"
	StateWorkingInBackground CognitiveState = "working_in_background"
	StateAwaitingApproval    CognitiveState = "awaiting_approval"
	StateError               CognitiveState = "error"
)

type Viseme string

const (
	VisemeSil Viseme = "sil"
	VisemeAA  Viseme = "AA"
	VisemeEE  Viseme = "EE"
	VisemeOO  Viseme = "OO"
	VisemeFF  Viseme = "FF"
	VisemeTH  Viseme = "TH"
)

type Prosody string

const (
	ProsodyNeutral Prosody = "neutral"
	ProsodyWarm    Prosody = "warm"
	ProsodyFocused Prosody = "focused"
	ProsodyAlert   Prosody = "alert"
)

type RigPalette struct {
	Core  string `json:"core"`
	Shell string `json:"shell"`
	Rim   string `json:"rim"`
}

type RigManifest struct {
	Schema      string     `json:"schema"`
	Geometry    string     `json:"geometry"`
	Palette     RigPalette `json:"palette"`
	MotionScale float64    `json:"motion_scale"`
	VisemeGain  float64    `json:"viseme_gain"`
}

type Profile struct {
	OwnerID       string      `json:"-"`
	AgentID       string      `json:"agent_id"`
	PresetID      string      `json:"preset_id"`
	DisplayScope  string      `json:"display_scope"`
	RenderQuality string      `json:"render_quality"`
	AccentToken   string      `json:"accent_token"`
	LikenessClass string      `json:"likeness_class"`
	ConsentID     string      `json:"consent_id"`
	RigManifest   RigManifest `json:"rig_manifest"`
	Version       int64       `json:"version"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

type Summary struct {
	PresetID     string `json:"preset_id"`
	DisplayScope string `json:"display_scope"`
	AccentToken  string `json:"accent_token"`
	Version      int64  `json:"version"`
}

func (p *Profile) Summary() Summary {
	if p == nil {
		return Summary{}
	}
	return Summary{
		PresetID:     p.PresetID,
		DisplayScope: p.DisplayScope,
		AccentToken:  p.AccentToken,
		Version:      p.Version,
	}
}

type PresetDescriptor struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	Description    string      `json:"description"`
	Kind           string      `json:"kind"`
	DefaultAccent  string      `json:"default_accent"`
	DefaultScope   string      `json:"default_scope"`
	DefaultQuality string      `json:"default_quality"`
	DefaultRig     RigManifest `json:"default_rig"`
}

type ConsentRecord struct {
	ID                     string    `json:"id"`
	OwnerID                string    `json:"owner_id"`
	SubjectType            string    `json:"subject_type"`
	SubjectLabel           string    `json:"subject_label"`
	ConsentStatementSHA256 string    `json:"consent_statement_sha256"`
	OwnerDeviceID          string    `json:"owner_device_id"`
	OwnerSignatureAlg      string    `json:"owner_signature_alg"`
	OwnerSignatureB64      string    `json:"owner_signature_b64"`
	BiometricVerified      bool      `json:"biometric_verified"`
	GrantedAt              time.Time `json:"granted_at"`
	RevokedAt              time.Time `json:"revoked_at,omitempty"`
}

type SetProfileRequest struct {
	AgentID       string          `json:"agent_id"`
	PresetID      *string         `json:"preset_id,omitempty"`
	DisplayScope  *string         `json:"display_scope,omitempty"`
	RenderQuality *string         `json:"render_quality,omitempty"`
	AccentToken   *string         `json:"accent_token,omitempty"`
	LikenessClass *string         `json:"likeness_class,omitempty"`
	ConsentID     *string         `json:"consent_id,omitempty"`
	RigManifest   json.RawMessage `json:"rig_manifest,omitempty"`
}

type ClearProfileRequest struct {
	AgentID string `json:"agent_id"`
	Mode    string `json:"mode,omitempty"`
}

type RecordConsentRequest struct {
	SubjectType            string `json:"subject_type"`
	SubjectLabel           string `json:"subject_label"`
	ConsentStatementSHA256 string `json:"consent_statement_sha256"`
	OwnerDeviceID          string `json:"owner_device_id"`
	OwnerSignatureAlg      string `json:"owner_signature_alg"`
	OwnerSignatureFormat   string `json:"owner_signature_format,omitempty"`
	OwnerSignatureB64      string `json:"owner_signature_b64"`
	ChallengeNonce         string `json:"challenge_nonce"`
	SignedAt               string `json:"signed_at"`
	BiometricVerified      bool   `json:"biometric_verified"`
}

type ConsentChallenge struct {
	DeviceID  string    `json:"device_id"`
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expires_at"`
}

type StylizeImageRequest struct {
	AgentID            string `json:"agent_id"`
	ImageBytes         []byte `json:"-"`
	DeclaredMIME       string `json:"declared_mime,omitempty"`
	LikenessClass      string `json:"likeness_class,omitempty"`
	ContainsRealPerson bool   `json:"contains_real_person,omitempty"`
	ConsentID          string `json:"consent_id,omitempty"`
	AccentToken        string `json:"accent_token,omitempty"`
	DisplayScope       string `json:"display_scope,omitempty"`
	RenderQuality      string `json:"render_quality,omitempty"`
}

type VisemeFrame struct {
	TalkID        string  `json:"talk_id"`
	AgentID       string  `json:"agent_id"`
	GenerationID  uint64  `json:"generation_id"`
	AudioOffsetMS int64   `json:"audio_offset_ms"`
	RMS           float64 `json:"rms"`
	Viseme        Viseme  `json:"viseme"`
	Prosody       Prosody `json:"prosody"`
}

type CognitiveStateFrame struct {
	AgentID      string         `json:"agent_id"`
	SessionID    string         `json:"session_id,omitempty"`
	State        CognitiveState `json:"state"`
	GenerationID uint64         `json:"generation_id,omitempty"`
	Detail       string         `json:"detail,omitempty"`
}

func AccentPalette(accentToken string) RigPalette {
	switch strings.TrimSpace(accentToken) {
	case AccentObsidianSilver:
		return RigPalette{Core: "#E2E8F0", Shell: "#0A0A0B", Rim: "#94A3B8"}
	case AccentEmeraldPulse:
		return RigPalette{Core: "#34D399", Shell: "#09110E", Rim: "#10B981"}
	case AccentAmberSignal:
		return RigPalette{Core: "#FBBF24", Shell: "#120E08", Rim: "#F59E0B"}
	case AccentVioletPrism:
		return RigPalette{Core: "#A78BFA", Shell: "#0E0A14", Rim: "#8B5CF6"}
	default:
		return RigPalette{Core: "#22D3EE", Shell: "#0A0A0B", Rim: "#38BDF8"}
	}
}

func DefaultRigManifest(presetID, accentToken string) RigManifest {
	geometry := strings.TrimSpace(presetID)
	if geometry == "" || geometry == PresetNone {
		geometry = PresetObsidianOrb
	}
	return RigManifest{
		Schema:      RigSchemaV1,
		Geometry:    geometry,
		Palette:     AccentPalette(accentToken),
		MotionScale: 1.0,
		VisemeGain:  1.0,
	}
}

func DefaultProfile(ownerID, agentID string) Profile {
	return Profile{
		OwnerID:       strings.TrimSpace(ownerID),
		AgentID:       strings.TrimSpace(agentID),
		PresetID:      PresetObsidianOrb,
		DisplayScope:  DisplayScopeTalkAndHome,
		RenderQuality: RenderQualityAuto,
		AccentToken:   AccentElectricCyan,
		LikenessClass: LikenessSyntheticAI,
		ConsentID:     "",
		RigManifest:   DefaultRigManifest(PresetObsidianOrb, AccentElectricCyan),
		Version:       1,
	}
}

func BuiltinPresets() []PresetDescriptor {
	return []PresetDescriptor{
		{
			ID:             PresetObsidianOrb,
			Name:           "Obsidian Orb",
			Description:    "Layered obsidian glass sphere with electric-cyan caustic core, harmonic voice aperture, and orbital state halo.",
			Kind:           "builtin_preset",
			DefaultAccent:  AccentElectricCyan,
			DefaultScope:   DisplayScopeTalkAndHome,
			DefaultQuality: RenderQualityAuto,
			DefaultRig:     DefaultRigManifest(PresetObsidianOrb, AccentElectricCyan),
		},
		{
			ID:             PresetCyanPrism,
			Name:           "Cyan Prism",
			Description:    "Faceted geometric crystal rig with articulated light planes and precision resonance ring.",
			Kind:           "builtin_preset",
			DefaultAccent:  AccentElectricCyan,
			DefaultScope:   DisplayScopeTalkAndHome,
			DefaultQuality: RenderQualityAuto,
			DefaultRig:     DefaultRigManifest(PresetCyanPrism, AccentElectricCyan),
		},
		{
			ID:             PresetTacticalHalo,
			Name:           "Tactical Halo",
			Description:    "Minimalist concentric telemetry rings and precision voice-aperture iris for calm low-distraction workspaces.",
			Kind:           "builtin_preset",
			DefaultAccent:  AccentObsidianSilver,
			DefaultScope:   DisplayScopeTalkAndHome,
			DefaultQuality: RenderQualityAuto,
			DefaultRig:     DefaultRigManifest(PresetTacticalHalo, AccentObsidianSilver),
		},
		{
			ID:             PresetGeometricGlyph,
			Name:           "Geometric Glyph",
			Description:    "Stylized non-humanoid vector character face with expressive eyes, brows, and cubic Bezier viseme mouth geometry.",
			Kind:           "builtin_preset",
			DefaultAccent:  AccentElectricCyan,
			DefaultScope:   DisplayScopeTalkAndHome,
			DefaultQuality: RenderQualityAuto,
			DefaultRig:     DefaultRigManifest(PresetGeometricGlyph, AccentElectricCyan),
		},
		{
			ID:             PresetMinimalWaveform,
			Name:           "Minimal Waveform",
			Description:    "Ultra-lightweight harmonic ribbon optimized for low-power and battery-saver sessions.",
			Kind:           "builtin_preset",
			DefaultAccent:  AccentElectricCyan,
			DefaultScope:   DisplayScopeTalkOnly,
			DefaultQuality: RenderQualityMinimal,
			DefaultRig:     DefaultRigManifest(PresetMinimalWaveform, AccentElectricCyan),
		},
		{
			ID:             PresetNone,
			Name:           "Off",
			Description:    "Disable visual avatar presence for this persona.",
			Kind:           "builtin_preset",
			DefaultAccent:  AccentElectricCyan,
			DefaultScope:   DisplayScopeOff,
			DefaultQuality: RenderQualityMinimal,
			DefaultRig:     DefaultRigManifest(PresetObsidianOrb, AccentElectricCyan),
		},
	}
}

func IsValidPreset(presetID string) bool {
	switch presetID {
	case PresetObsidianOrb,
		PresetCyanPrism,
		PresetTacticalHalo,
		PresetGeometricGlyph,
		PresetMinimalWaveform,
		PresetCustomStylized,
		PresetNone:
		return true
	default:
		return false
	}
}

func IsValidDisplayScope(scope string) bool {
	switch scope {
	case DisplayScopeOff, DisplayScopeTalkOnly, DisplayScopeTalkAndHome:
		return true
	default:
		return false
	}
}

func IsValidRenderQuality(quality string) bool {
	switch quality {
	case RenderQualityAuto, RenderQualityStandard, RenderQualityMinimal:
		return true
	default:
		return false
	}
}

func IsValidAccentToken(token string) bool {
	switch token {
	case AccentElectricCyan,
		AccentObsidianSilver,
		AccentEmeraldPulse,
		AccentAmberSignal,
		AccentVioletPrism:
		return true
	default:
		return false
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(utcNanoLayout)
}

func parseTime(raw string) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}
