package telephony

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/multimodal"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/turn"
)

type CallState string

const (
	StatePendingApproval CallState = "pending_approval"
	StateDialing         CallState = "dialing"
	StateRinging         CallState = "ringing"
	StateDisclosure      CallState = "disclosure"
	StateActive          CallState = "active"
	StateTakenOver       CallState = "taken_over"
	StateCompleted       CallState = "completed"
	StateFailed          CallState = "failed"
	StateNoAnswer        CallState = "no_answer"
	StateBusy            CallState = "busy"
	StateCancelled       CallState = "cancelled"
)

type TransportKind string

const (
	TransportAppNative TransportKind = "app_native"
	TransportPSTN      TransportKind = "pstn"
)

type RecordingMode string

const (
	RecordingOff               RecordingMode = "off"
	RecordingAnnounceAndRecord RecordingMode = "announce_and_record"
)

type RecordingConsent string

const (
	ConsentAnnounced      RecordingConsent = "announced"
	ConsentExplicitVerbal RecordingConsent = "explicit_verbal"
)

type SpeakerRole string

const (
	SpeakerAura   SpeakerRole = "aura"
	SpeakerOwner  SpeakerRole = "owner"
	SpeakerCallee SpeakerRole = "callee"
	SpeakerSystem SpeakerRole = "system"
)

type Preference struct {
	OwnerID                string           `json:"owner_id"`
	OwnerPhoneE164         string           `json:"owner_phone_e164"`
	AppCallRingTimeoutSec  int              `json:"app_call_ring_timeout_sec"`
	PSTNFallbackEnabled    bool             `json:"pstn_fallback_enabled"`
	QuietHoursBypassUrgent bool             `json:"quiet_hours_bypass_urgent"`
	DefaultProviderID      string           `json:"default_provider_id"`
	CallerIDE164           string           `json:"caller_id_e164"`
	DisclosureName         string           `json:"disclosure_name"`
	RecordingMode          RecordingMode    `json:"recording_mode"`
	RecordingConsent       RecordingConsent `json:"recording_consent"`
	MaxCallDurationSec     int              `json:"max_call_duration_sec"`
	MaxCallUSDMicros       int64            `json:"max_call_usd_micros"`
	MonthlyBudgetUSDMicros int64            `json:"monthly_budget_usd_micros"`
	UpdatedAt              time.Time        `json:"updated_at"`
}

func DefaultPreference(ownerID string, cfg *Config) Preference {
	ringSec := int(DefaultAppCallRingTimeout.Seconds())
	maxDurSec := int(DefaultMaxCallDuration.Seconds())
	maxCallMicros := int64(DefaultMaxCallUSD * 1_000_000)
	monthlyMicros := int64(DefaultMonthlyBudgetUSD * 1_000_000)
	providerID := ""
	callerID := ""
	if cfg != nil {
		if d := int(time.Duration(cfg.AppCallRingTimeout).Seconds()); d >= 10 && d <= 60 {
			ringSec = d
		}
		if d := int(time.Duration(cfg.MaxCallDuration).Seconds()); d >= 30 && d <= 3600 {
			maxDurSec = d
		}
		if cfg.MaxCallUSD > 0 {
			maxCallMicros = int64(cfg.MaxCallUSD * 1_000_000)
		}
		if cfg.MonthlyBudgetUSD > 0 {
			monthlyMicros = int64(cfg.MonthlyBudgetUSD * 1_000_000)
		}
		providerID = cfg.Provider.Kind
		callerID = cfg.Provider.CallerIDE164
	}
	return Preference{
		OwnerID:                ownerID,
		AppCallRingTimeoutSec:  ringSec,
		PSTNFallbackEnabled:    false,
		QuietHoursBypassUrgent: false,
		DefaultProviderID:      providerID,
		CallerIDE164:           callerID,
		RecordingMode:          RecordingOff,
		RecordingConsent:       ConsentExplicitVerbal,
		MaxCallDurationSec:     maxDurSec,
		MaxCallUSDMicros:       maxCallMicros,
		MonthlyBudgetUSDMicros: monthlyMicros,
	}
}

type CallBrief struct {
	CalleeName          string   `json:"callee_name"`
	CalleeNumberE164    string   `json:"callee_number_e164"`
	Purpose             string   `json:"purpose"`
	AllowedCommitments  []string `json:"allowed_commitments,omitempty"`
	ForbiddenActions    []string `json:"forbidden_actions,omitempty"`
	ShareableOwnerFacts []string `json:"shareable_owner_facts,omitempty"`
	VoicemailPolicy     string   `json:"voicemail_policy,omitempty"`
	MaxDurationSeconds  int      `json:"max_duration_seconds,omitempty"`
	DisclosureName      string   `json:"disclosure_name,omitempty"`
	DisclosureScript    string   `json:"disclosure_script,omitempty"`
	RecordingMode       string   `json:"recording_mode,omitempty"`
}

type FollowUpItem struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Details string `json:"details"`
}

type CallRecord struct {
	ID                    string                          `json:"id"`
	OwnerID               string                          `json:"owner_id"`
	Direction             platformtelephony.CallDirection `json:"direction"`
	Transport             TransportKind                   `json:"transport"`
	ProviderID            string                          `json:"provider_id"`
	ProviderCallSID       string                          `json:"provider_call_sid"`
	SessionID             string                          `json:"session_id"`
	CalleeName            string                          `json:"callee_name"`
	CalleeNumberE164      string                          `json:"callee_number_e164"`
	BriefJSON             string                          `json:"brief_json"`
	BriefSHA256           string                          `json:"brief_sha256"`
	ApprovalGrantID       string                          `json:"approval_grant_id"`
	EffectIntentID        string                          `json:"effect_intent_id"`
	State                 CallState                       `json:"state"`
	DisclosurePlayedAt    string                          `json:"disclosure_played_at"`
	RecordingMode         RecordingMode                   `json:"recording_mode"`
	RecordingConsentGiven bool                            `json:"recording_consent_given"`
	RecordingBlobRef      string                          `json:"recording_blob_ref"`
	StartedAt             string                          `json:"started_at"`
	AnsweredAt            string                          `json:"answered_at"`
	EndedAt               string                          `json:"ended_at"`
	DurationSeconds       int                             `json:"duration_seconds"`
	CostMicros            int64                           `json:"cost_micros"`
	TerminationReason     string                          `json:"termination_reason"`
	SummaryText           string                          `json:"summary_text"`
	FollowUpsJSON         string                          `json:"followups_json"`
	CreatedAt             time.Time                       `json:"created_at"`
	UpdatedAt             time.Time                       `json:"updated_at"`
}

type TranscriptTurn struct {
	ID         string      `json:"id"`
	CallID     string      `json:"call_id"`
	Seq        int         `json:"seq"`
	Speaker    SpeakerRole `json:"speaker"`
	Text       string      `json:"text"`
	Tainted    bool        `json:"tainted"`
	OccurredAt time.Time   `json:"occurred_at"`
}

type IncomingCallPush struct {
	CallID      string    `json:"call_id"`
	CallToken   string    `json:"call_token"`
	CallerLabel string    `json:"caller_label"`
	Reason      string    `json:"reason"`
	Urgent      bool      `json:"urgent"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type CallStateFrame struct {
	CallID           string                          `json:"call_id"`
	Direction        platformtelephony.CallDirection `json:"direction"`
	Transport        TransportKind                   `json:"transport"`
	State            CallState                       `json:"state"`
	DurationSec      int                             `json:"duration_sec"`
	DisclosurePlayed bool                            `json:"disclosure_played"`
	RecordingActive  bool                            `json:"recording_active"`
}

type CallEndedFrame struct {
	CallID            string         `json:"call_id"`
	TerminationReason string         `json:"termination_reason"`
	DurationSec       int            `json:"duration_sec"`
	CostUSD           float64        `json:"cost_usd"`
	Summary           string         `json:"summary"`
	FollowUps         []FollowUpItem `json:"followups"`
}

type OwnerCallRequest struct {
	OwnerID        string
	Reason         string
	Urgent         bool
	EffectIntentID string
}

type OutboundCallRequest struct {
	OwnerID         string
	SessionID       string
	Brief           CallBrief
	ApprovalGrantID string
	EffectIntentID  string
	RecordingMode   RecordingMode
}

type ConstitutionGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type QuietHoursChecker interface {
	InQuietHours(now time.Time) bool
}

type PushDispatcher interface {
	SendIncomingCall(ctx context.Context, ownerID string, payload *IncomingCallPush) error
}

type FallbackNotifier interface {
	NotifyOwnerMissedCall(ctx context.Context, ownerID, callID, reason string, urgent bool) error
}

type SessionTaintRecorder interface {
	RecordTaint(ctx context.Context, sessionID string, mark turn.TaintMark) error
}

type AuditLogger interface {
	RecordTelephonyAudit(ctx context.Context, ownerID, callID, action string, details map[string]any) error
}

type SpeechSynthesizer interface {
	SynthesizePCM16K(ctx context.Context, text string) ([]byte, error)
}

type RecordingSink interface {
	SaveRecording(ctx context.Context, callID string, pcm16 []byte) (blobRef string, err error)
}

type OwnerAudioSink interface {
	SendJSON(ctx context.Context, frame *turn.HubFrame) error
	SendAudio(ctx context.Context, pcm16 []byte, seq uint32, gap bool) error
}

type OwnerTalkOpener interface {
	OpenOwnerTalk(ctx context.Context, callID, ownerID, reason string, audioSink OwnerAudioSink) (multimodal.LiveSession, error)
}

type EffectExecutor interface {
	ExecuteExternal(ctx context.Context, intentID, operationID string, payload json.RawMessage, fn func(context.Context) (json.RawMessage, error)) (json.RawMessage, error)
}

func IsTerminalState(s CallState) bool {
	switch s {
	case StateCompleted, StateFailed, StateNoAnswer, StateBusy, StateCancelled:
		return true
	default:
		return false
	}
}
