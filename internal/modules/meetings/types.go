package meetings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/speech"
)

type CaptureMode string

const (
	CaptureModeLocalDevice CaptureMode = "local_device"
	CaptureModeVisibleBot  CaptureMode = "visible_bot"
)

type MeetingStatus string

const (
	StatusDraft            MeetingStatus = "draft"
	StatusCapturing        MeetingStatus = "capturing"
	StatusPaused           MeetingStatus = "paused"
	StatusSynthesizing     MeetingStatus = "synthesizing"
	StatusCompleted        MeetingStatus = "completed"
	StatusStoppedObjection MeetingStatus = "stopped_objection"
	StatusStoppedLimit     MeetingStatus = "stopped_limit"
	StatusFailed           MeetingStatus = "failed"
)

const (
	ListenerKindBrowser    = "browser"
	ListenerKindDeviceNode = "device_node"

	JurisdictionOneParty = "one_party"
	JurisdictionAllParty = "all_party"

	DisclosureVerbalRoom              = "verbal_room"
	DisclosureVisibleBotBanner        = "visible_bot_banner"
	DisclosureCalendarNoticeAndVerbal = "calendar_notice_and_verbal"
	DisclosureOnScreenIndicator       = "on_screen_indicator"

	PauseReasonManual     = "manual"
	PauseReasonPhoneCall  = "phone_call"
	PauseReasonLateJoiner = "late_joiner"

	StopReasonNormal               = "normal"
	StopReasonParticipantObjection = "participant_objection"
	StopReasonDurationLimit        = "duration_limit"
	StopReasonBudgetLimit          = "budget_limit"
	StopReasonListenerDisconnected = "listener_disconnected"

	GapReasonOfflineOverflow      = "offline_overflow"
	GapReasonPausedPhoneCall      = "paused_phone_call"
	GapReasonPausedLateJoiner     = "paused_late_joiner"
	GapReasonPausedManual         = "paused_manual"
	GapReasonListenerDisconnected = "listener_disconnected"

	DispositionRetainSoFar = "retain_so_far"
	DispositionPurgeAll    = "purge_all"

	EgressZoneLocal = "local"
	EgressZoneCloud = "cloud"

	IgnoreScopeOne    = "one"
	IgnoreScopeSeries = "series"

	MemoryLinkKindDoc  = "memory_doc"
	MemoryLinkKindFact = "profile_fact"

	FrameTypeState          = "meeting.state"
	FrameTypeSegment        = "meeting.segment"
	FrameTypeNotesDelta     = "meeting.notes.delta"
	FrameTypeQAAnnotation   = "meeting.qa.answer"
	FrameTypeBudgetWarning  = "meeting.budget.warning"
	FrameTypeSynthesisReady = "meeting.synthesis.ready"
	FrameTypeGap            = "meeting.gap"

	ClientFrameSubscribe = "meeting.subscribe"
	ClientFrameObjection = "meeting.objection"
	ClientFrameQAAsk     = "meeting.qa.ask"

	SynthesisHandlerName        = "meetings.synthesize"
	FollowUpDispatchHandlerName = "meetings.followup_dispatch"

	CodecPCM1616K       = "pcm16_16k"
	MaxAudioChunkBytes  = 640 * 1024
	MaxAudioRequestSize = 644 * 1024
	ExtensionStep       = 30 * time.Minute
	HardMaxDuration     = 4 * time.Hour
	BrowserLeaseTTL     = 30 * time.Second
	ServerRAMMaxTTL     = 60 * time.Second
	ExpiryNoticeWindow  = 72 * time.Hour

	defaultOwnerID = "owner"
	defaultAgentID = "main"
	utcNanoLayout  = "2006-01-02T15:04:05.000000000Z"
)

type NoteItemKind string

const (
	NoteItemDecision     NoteItemKind = "decision"
	NoteItemActionItem   NoteItemKind = "action_item"
	NoteItemOpenQuestion NoteItemKind = "open_question"
	NoteItemNote         NoteItemKind = "note"
)

type FollowUpKind string

const (
	FollowUpEmail          FollowUpKind = "email"
	FollowUpMessage        FollowUpKind = "message"
	FollowUpCalendarInvite FollowUpKind = "calendar_invite"
	FollowUpCalendarHold   FollowUpKind = "calendar_hold"
	FollowUpTask           FollowUpKind = "task"
	FollowUpGoalItem       FollowUpKind = "goal_item"
)

type FollowUpStatus string

const (
	FollowUpStatusDraft     FollowUpStatus = "draft"
	FollowUpStatusApproved  FollowUpStatus = "approved"
	FollowUpStatusApplied   FollowUpStatus = "applied"
	FollowUpStatusDismissed FollowUpStatus = "dismissed"
	FollowUpStatusFailed    FollowUpStatus = "failed"
)

func ValidCaptureMode(mode CaptureMode) bool {
	return mode == CaptureModeLocalDevice || mode == CaptureModeVisibleBot
}

func ValidListenerKind(kind string) bool {
	return kind == ListenerKindBrowser || kind == ListenerKindDeviceNode
}

func ValidPauseReason(reason string) bool {
	switch reason {
	case PauseReasonManual, PauseReasonPhoneCall, PauseReasonLateJoiner:
		return true
	default:
		return false
	}
}

func ValidJurisdictionMode(mode string) bool {
	return mode == JurisdictionOneParty || mode == JurisdictionAllParty
}

func ValidDisclosureMethod(method string) bool {
	switch method {
	case DisclosureVerbalRoom, DisclosureVisibleBotBanner, DisclosureCalendarNoticeAndVerbal, DisclosureOnScreenIndicator:
		return true
	default:
		return false
	}
}

func ValidNoteItemKind(kind NoteItemKind) bool {
	switch kind {
	case NoteItemDecision, NoteItemActionItem, NoteItemOpenQuestion, NoteItemNote:
		return true
	default:
		return false
	}
}

func ValidFollowUpKind(kind FollowUpKind) bool {
	switch kind {
	case FollowUpEmail, FollowUpMessage, FollowUpCalendarInvite, FollowUpCalendarHold, FollowUpTask, FollowUpGoalItem:
		return true
	default:
		return false
	}
}

func IsExternalSinkKind(kind FollowUpKind) bool {
	switch kind {
	case FollowUpEmail, FollowUpMessage, FollowUpCalendarInvite:
		return true
	default:
		return false
	}
}

func ComputeDraftPayloadSHA256(kind FollowUpKind, title string, recipients []string, payload json.RawMessage) string {
	normRecipients := make([]string, 0, len(recipients))
	for _, r := range recipients {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			normRecipients = append(normRecipients, trimmed)
		}
	}
	slices.Sort(normRecipients)
	var canonicalPayload any
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &canonicalPayload); err != nil {
			canonicalPayload = string(payload)
		}
	}
	if canonicalPayload == nil {
		canonicalPayload = map[string]any{}
	}
	envelope := struct {
		Kind       FollowUpKind `json:"kind"`
		Title      string       `json:"title"`
		Recipients []string     `json:"recipients"`
		Payload    any          `json:"payload"`
	}{
		Kind:       kind,
		Title:      strings.TrimSpace(title),
		Recipients: normRecipients,
		Payload:    canonicalPayload,
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		raw = append([]byte(string(kind)+"|"+strings.TrimSpace(title)+"|"), payload...)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type ConsentAttestation struct {
	JurisdictionMode     string    `json:"jurisdiction_mode"`
	ParticipantsNotified bool      `json:"participants_notified"`
	AllPartyConfirmed    bool      `json:"all_party_confirmed"`
	DisclosureMethod     string    `json:"disclosure_method"`
	DisclosureHash       string    `json:"disclosure_hash,omitempty"`
	DisclosureLocale     string    `json:"disclosure_locale,omitempty"`
	AttestedBy           string    `json:"attested_by"`
	AttestedAt           time.Time `json:"attested_at"`
}

type EgressProviderInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Role            string `json:"role"`
	RetentionDays   int    `json:"retention_days,omitempty"`
	RetentionPolicy string `json:"retention_policy,omitempty"`
	DataRegion      string `json:"data_region,omitempty"`
}

type MeetingGap struct {
	StartMS    int64     `json:"start_ms"`
	EndMS      int64     `json:"end_ms"`
	DurationMS int64     `json:"duration_ms"`
	Reason     string    `json:"reason"`
	RecordedAt time.Time `json:"recorded_at"`
}

type Attendee struct {
	Name   string `json:"name"`
	Email  string `json:"email,omitempty"`
	IsSelf bool   `json:"is_self,omitempty"`
}

type CalendarContext struct {
	Provider  string     `json:"provider"`
	EventRef  string     `json:"event_ref"`
	SeriesKey string     `json:"series_key,omitempty"`
	Title     string     `json:"title"`
	Agenda    string     `json:"agenda,omitempty"`
	Attendees []Attendee `json:"attendees,omitempty"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
	Untrusted bool       `json:"untrusted"`
}

type UpcomingEvent struct {
	Provider  string     `json:"provider"`
	EventRef  string     `json:"event_ref"`
	SeriesKey string     `json:"series_key,omitempty"`
	Title     string     `json:"title"`
	Agenda    string     `json:"agenda,omitempty"`
	Attendees []Attendee `json:"attendees"`
	StartsAt  time.Time  `json:"starts_at"`
	EndsAt    time.Time  `json:"ends_at"`
}

type UpcomingMeetingsResponse struct {
	Events         []UpcomingEvent `json:"events"`
	HighlightEvent *UpcomingEvent  `json:"highlight_event,omitempty"`
}

type IgnoreMeetingRequest struct {
	Scope     string `json:"scope"`
	EventRef  string `json:"event_ref,omitempty"`
	SeriesKey string `json:"series_key,omitempty"`
}

type MeetingIgnore struct {
	ID        string    `json:"id"`
	OwnerID   string    `json:"owner_id"`
	Scope     string    `json:"scope"`
	EventRef  string    `json:"event_ref,omitempty"`
	SeriesKey string    `json:"series_key,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type MeetingMemoryLink struct {
	MeetingID  string    `json:"meeting_id"`
	TargetKind string    `json:"target_kind"`
	TargetID   string    `json:"target_id"`
	CreatedAt  time.Time `json:"created_at"`
}

type Meeting struct {
	ID                      string               `json:"id"`
	OwnerID                 string               `json:"owner_id"`
	AgentID                 string               `json:"agent_id"`
	ProjectID               string               `json:"project_id,omitempty"`
	Title                   string               `json:"title"`
	Status                  MeetingStatus        `json:"status"`
	CaptureMode             CaptureMode          `json:"capture_mode"`
	DeviceID                string               `json:"device_id,omitempty"`
	ListenerDeviceID        string               `json:"listener_device_id,omitempty"`
	ListenerKind            string               `json:"listener_kind,omitempty"`
	BotAdapterID            string               `json:"bot_adapter_id,omitempty"`
	MeetingURLRedacted      string               `json:"meeting_url_redacted,omitempty"`
	CalendarProvider        string               `json:"calendar_provider,omitempty"`
	CalendarEventRef        string               `json:"calendar_event_ref,omitempty"`
	SeriesKey               string               `json:"series_key,omitempty"`
	Agenda                  string               `json:"agenda,omitempty"`
	Attendees               []Attendee           `json:"attendees"`
	Confidential            bool                 `json:"confidential"`
	RetainAudio             bool                 `json:"retain_audio"`
	Consent                 ConsentAttestation   `json:"consent"`
	DisclosureText          string               `json:"disclosure_text,omitempty"`
	DisclosureLocale        string               `json:"disclosure_locale,omitempty"`
	EgressProviders         []EgressProviderInfo `json:"egress_providers"`
	LateJoinerReconfirmedAt *time.Time           `json:"late_joiner_reconfirmed_at,omitempty"`
	CostMicros              int64                `json:"cost_micros"`
	DeadlineAt              *time.Time           `json:"deadline_at,omitempty"`
	ExtensionCount          int                  `json:"extension_count"`
	PausedAt                *time.Time           `json:"paused_at,omitempty"`
	PausedUntil             *time.Time           `json:"paused_until,omitempty"`
	PauseReason             string               `json:"pause_reason,omitempty"`
	LastChunkSeq            int64                `json:"last_chunk_seq"`
	LastAudioAt             *time.Time           `json:"last_audio_at,omitempty"`
	Gaps                    []MeetingGap         `json:"gaps"`
	StopReason              string               `json:"stop_reason,omitempty"`
	Tainted                 bool                 `json:"tainted"`
	StartedAt               time.Time            `json:"started_at"`
	EndedAt                 *time.Time           `json:"ended_at,omitempty"`
	ExpiresAt               time.Time            `json:"expires_at"`
	ExpiryNotifiedAt        *time.Time           `json:"expiry_notified_at,omitempty"`
	CreatedAt               time.Time            `json:"created_at"`
	UpdatedAt               time.Time            `json:"updated_at"`
}

type Speaker struct {
	MeetingID    string    `json:"meeting_id"`
	SpeakerLabel string    `json:"speaker_label"`
	DisplayName  string    `json:"display_name"`
	IsOwner      bool      `json:"is_owner"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type TranscriptSegment struct {
	ID           string    `json:"id"`
	MeetingID    string    `json:"meeting_id"`
	Seq          int64     `json:"seq"`
	SpeakerLabel string    `json:"speaker_label"`
	StartMS      int64     `json:"start_ms"`
	EndMS        int64     `json:"end_ms"`
	Text         string    `json:"text"`
	Confidence   float64   `json:"confidence"`
	Unclear      bool      `json:"unclear"`
	STTProvider  string    `json:"stt_provider,omitempty"`
	EgressZone   string    `json:"egress_zone"`
	CreatedAt    time.Time `json:"created_at"`
}

type DecisionItem struct {
	Summary     string `json:"summary"`
	Owner       string `json:"owner,omitempty"`
	SegmentSeq  int64  `json:"segment_seq,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
	Uncertain   bool   `json:"uncertain,omitempty"`
}

type OpenQuestion struct {
	Question    string `json:"question"`
	AskedBy     string `json:"asked_by,omitempty"`
	SegmentSeq  int64  `json:"segment_seq,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
	Uncertain   bool   `json:"uncertain,omitempty"`
}

type ActionItem struct {
	Task        string `json:"task"`
	Owner       string `json:"owner,omitempty"`
	DueDate     string `json:"due_date,omitempty"`
	SegmentSeq  int64  `json:"segment_seq,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
	Uncertain   bool   `json:"uncertain,omitempty"`
}

type UnclearPassage struct {
	Seq        int64   `json:"seq"`
	StartMS    int64   `json:"start_ms"`
	EndMS      int64   `json:"end_ms"`
	Speaker    string  `json:"speaker"`
	Excerpt    string  `json:"excerpt"`
	Confidence float64 `json:"confidence"`
}

type MeetingNoteItem struct {
	ID          string       `json:"id"`
	MeetingID   string       `json:"meeting_id"`
	Kind        NoteItemKind `json:"kind"`
	Text        string       `json:"text"`
	OwnerLabel  string       `json:"owner_label,omitempty"`
	DueDate     string       `json:"due_date,omitempty"`
	SegmentSeq  int64        `json:"segment_seq,omitempty"`
	TimestampMS int64        `json:"timestamp_ms,omitempty"`
	Uncertain   bool         `json:"uncertain,omitempty"`
	ByOwner     bool         `json:"by_owner"`
	Deleted     bool         `json:"deleted"`
	Revision    int64        `json:"revision"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

type CreateNoteItemRequest struct {
	Kind        NoteItemKind `json:"kind"`
	Text        string       `json:"text"`
	OwnerLabel  string       `json:"owner_label,omitempty"`
	DueDate     string       `json:"due_date,omitempty"`
	SegmentSeq  int64        `json:"segment_seq,omitempty"`
	TimestampMS int64        `json:"timestamp_ms,omitempty"`
}

type UpdateNoteItemRequest struct {
	Text             *string `json:"text,omitempty"`
	OwnerLabel       *string `json:"owner_label,omitempty"`
	DueDate          *string `json:"due_date,omitempty"`
	ExpectedRevision int64   `json:"expected_revision"`
}

type MeetingNote struct {
	MeetingID        string           `json:"meeting_id"`
	RollingNotesMD   string           `json:"rolling_notes_md"`
	ExecutiveSummary string           `json:"executive_summary"`
	Decisions        []DecisionItem   `json:"decisions"`
	OpenQuestions    []OpenQuestion   `json:"open_questions"`
	ActionItems      []ActionItem     `json:"action_items"`
	UnclearPassages  []UnclearPassage `json:"unclear_passages"`
	SynthesisModel   string           `json:"synthesis_model,omitempty"`
	SynthesizedAt    *time.Time       `json:"synthesized_at,omitempty"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

type RollingNotesSnapshot struct {
	MeetingID      string            `json:"meeting_id"`
	RollingNotesMD string            `json:"rolling_notes_md"`
	Items          []MeetingNoteItem `json:"items,omitempty"`
	SegmentCount   int               `json:"segment_count"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

type Citation struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Speaker   string `json:"speaker"`
	Excerpt   string `json:"excerpt"`
}

type PrivateQAResponse struct {
	MeetingID string     `json:"meeting_id"`
	Question  string     `json:"question"`
	Answer    string     `json:"answer"`
	Citations []Citation `json:"citations"`
	Model     string     `json:"model,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type MeetingSynthesis struct {
	ExecutiveSummary string           `json:"executive_summary"`
	Decisions        []DecisionItem   `json:"decisions"`
	OpenQuestions    []OpenQuestion   `json:"open_questions"`
	ActionItems      []ActionItem     `json:"action_items"`
	UnclearPassages  []UnclearPassage `json:"unclear_passages"`
	Model            string           `json:"model,omitempty"`
	RejectedCount    int              `json:"rejected_count,omitempty"`
}

type FollowUpDraft struct {
	ID              string          `json:"id"`
	MeetingID       string          `json:"meeting_id"`
	Kind            FollowUpKind    `json:"kind"`
	IsExternalSink  bool            `json:"is_external_sink"`
	Status          FollowUpStatus  `json:"status"`
	Title           string          `json:"title"`
	Recipients      []string        `json:"recipients"`
	Payload         json.RawMessage `json:"payload"`
	PayloadSHA256   string          `json:"payload_sha256"`
	ApprovalTokenID string          `json:"approval_token_id,omitempty"`
	EffectIntentID  string          `json:"effect_intent_id,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type UpdateFollowUpDraftRequest struct {
	Title      *string         `json:"title,omitempty"`
	Recipients []string        `json:"recipients,omitempty"`
	Subject    *string         `json:"subject,omitempty"`
	Body       *string         `json:"body,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}

type MeetingDetail struct {
	Meeting                Meeting              `json:"meeting"`
	Note                   *MeetingNote         `json:"note,omitempty"`
	NoteItems              []MeetingNoteItem    `json:"note_items"`
	Speakers               []Speaker            `json:"speakers"`
	Drafts                 []FollowUpDraft      `json:"drafts"`
	Gaps                   []MeetingGap         `json:"gaps"`
	EgressProviders        []EgressProviderInfo `json:"egress_providers"`
	CostMicros             int64                `json:"cost_micros"`
	MaxCostMicros          int64                `json:"max_cost_micros"`
	DeadlineAt             *time.Time           `json:"deadline_at,omitempty"`
	ExtensionCount         int                  `json:"extension_count"`
	MaxExtensionsRemaining int                  `json:"max_extensions_remaining"`
}

type SearchHit struct {
	MeetingID    string `json:"meeting_id"`
	MeetingTitle string `json:"meeting_title"`
	SegmentID    string `json:"segment_id"`
	Seq          int64  `json:"seq"`
	SpeakerLabel string `json:"speaker_label"`
	StartMS      int64  `json:"start_ms"`
	EndMS        int64  `json:"end_ms"`
	Text         string `json:"text"`
	Unclear      bool   `json:"unclear"`
}

type ListenerDeviceInfo struct {
	DeviceID     string `json:"device_id"`
	Kind         string `json:"kind"`
	Label        string `json:"label"`
	Platform     string `json:"platform,omitempty"`
	Online       bool   `json:"online"`
	Policy       string `json:"policy,omitempty"`
	SupportsDual bool   `json:"supports_dual"`
}

type CapabilitiesResponse struct {
	Enabled                bool                 `json:"enabled"`
	LocalSTTReady          bool                 `json:"local_stt_ready"`
	LocalSTTProvider       string               `json:"local_stt_provider,omitempty"`
	LocalLLMReady          bool                 `json:"local_llm_ready"`
	LocalLLMModel          string               `json:"local_llm_model,omitempty"`
	CloudSTTReady          bool                 `json:"cloud_stt_ready"`
	CloudSTTProviderName   string               `json:"cloud_stt_provider_name,omitempty"`
	CloudSTTRetentionDays  int                  `json:"cloud_stt_retention_days,omitempty"`
	CloudLLMReady          bool                 `json:"cloud_llm_ready"`
	CloudLLMProviderName   string               `json:"cloud_llm_provider_name,omitempty"`
	CloudLLMRetentionDays  int                  `json:"cloud_llm_retention_days,omitempty"`
	PrivateReady           bool                 `json:"private_ready"`
	Listeners              []ListenerDeviceInfo `json:"listeners"`
	DefaultJurisdiction    string               `json:"default_jurisdiction"`
	MaxSessionCostMicros   int64                `json:"max_session_cost_micros"`
	DefaultDurationSeconds int64                `json:"default_duration_seconds"`
}

type DisclosureResponse struct {
	DisclosureText   string               `json:"disclosure_text"`
	DisclosureHash   string               `json:"disclosure_hash"`
	DisclosureLocale string               `json:"disclosure_locale"`
	JurisdictionMode string               `json:"jurisdiction_mode"`
	EgressProviders  []EgressProviderInfo `json:"egress_providers"`
}

type StartMeetingRequest struct {
	OwnerID          string             `json:"owner_id"`
	OwnerName        string             `json:"owner_name,omitempty"`
	AgentID          string             `json:"agent_id,omitempty"`
	ProjectID        string             `json:"project_id,omitempty"`
	Title            string             `json:"title"`
	CaptureMode      CaptureMode        `json:"capture_mode"`
	DeviceID         string             `json:"device_id,omitempty"`
	ListenerKind     string             `json:"listener_kind,omitempty"`
	ListenerDeviceID string             `json:"listener_device_id,omitempty"`
	MeetingURL       string             `json:"meeting_url,omitempty"`
	CalendarEventRef string             `json:"calendar_event_ref,omitempty"`
	SeriesKey        string             `json:"series_key,omitempty"`
	Agenda           string             `json:"agenda,omitempty"`
	Attendees        []Attendee         `json:"attendees,omitempty"`
	Confidential     bool               `json:"confidential"`
	RetainAudio      bool               `json:"retain_audio"`
	Consent          ConsentAttestation `json:"consent"`
}

type UpdateMeetingRequest struct {
	Title               *string `json:"title,omitempty"`
	ProjectID           *string `json:"project_id,omitempty"`
	ExtendRetentionDays *int    `json:"extend_retention_days,omitempty"`
}

type LinkedMemoryItem struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Summary string `json:"summary,omitempty"`
}

type DeletePreviewResponse struct {
	MeetingID         string               `json:"meeting_id"`
	Title             string               `json:"title"`
	SegmentCount      int                  `json:"segment_count"`
	NoteItemCount     int                  `json:"note_item_count"`
	DraftCount        int                  `json:"draft_count"`
	SpeakerCount      int                  `json:"speaker_count"`
	LinkedMemoryItems []LinkedMemoryItem   `json:"linked_memory_items"`
	CloudProviders    []EgressProviderInfo `json:"cloud_providers_used"`
	CloudDisclaimer   string               `json:"cloud_disclaimer,omitempty"`
}

type EraseMeetingResult struct {
	MeetingID       string `json:"meeting_id"`
	Erased          bool   `json:"erased"`
	CloudDisclaimer string `json:"cloud_disclaimer,omitempty"`
}

type AudioChunkMeta struct {
	ChunkSeq        int64  `json:"chunk_seq"`
	CapturedStartMS int64  `json:"captured_start_ms"`
	CapturedEndMS   int64  `json:"captured_end_ms"`
	Channels        int    `json:"channels"`
	Codec           string `json:"codec"`
	IdempotencyKey  string `json:"idempotency_key"`
	GapBeforeMS     int64  `json:"gap_before_ms,omitempty"`
}

type AudioChunkResult struct {
	Accepted   bool               `json:"accepted"`
	ChunkSeq   int64              `json:"chunk_seq"`
	Segment    *TranscriptSegment `json:"segment,omitempty"`
	CostMicros int64              `json:"cost_micros"`
}

type PauseMeetingResult struct {
	Meeting    Meeting             `json:"meeting"`
	Disclosure *DisclosureResponse `json:"disclosure,omitempty"`
}

type ExtendMeetingResult struct {
	MeetingID              string    `json:"meeting_id"`
	DeadlineAt             time.Time `json:"deadline_at"`
	ExtensionCount         int       `json:"extension_count"`
	MaxExtensionsRemaining int       `json:"max_extensions_remaining"`
	CostMicros             int64     `json:"cost_micros"`
	MaxCostMicros          int64     `json:"max_cost_micros"`
	CostHeadroomMicros     int64     `json:"cost_headroom_micros"`
}

type StartCaptureRequest struct {
	MeetingID      string
	OwnerID        string
	OwnerName      string
	DeviceID       string
	MeetingURL     string
	DisplayName    string
	DisclosureText string
	Confidential   bool
}

type CaptureHandle struct {
	MeetingID   string
	OwnerID     string
	Mode        CaptureMode
	DeviceID    string
	BotAdapter  string
	BotSession  string
	DisplayName string
}

type CaptureProvider interface {
	Mode() CaptureMode
	Start(ctx context.Context, req *StartCaptureRequest) (*CaptureHandle, error)
	Stop(ctx context.Context, handle *CaptureHandle, reason string) error
}

type BotJoinRequest struct {
	MeetingID   string
	MeetingURL  string
	DisplayName string
	OwnerName   string
}

type BotSession struct {
	SessionID   string
	Platform    string
	DisplayName string
}

type ParticipantBotAdapter interface {
	AdapterID() string
	SupportedPlatforms() []string
	Join(ctx context.Context, req *BotJoinRequest) (*BotSession, error)
	PostDisclosure(ctx context.Context, sessionID string, text string) error
	AudioFrames(ctx context.Context, sessionID string) (<-chan DiarizedAudioFrame, error)
	Leave(ctx context.Context, sessionID string, reason string) error
}

type DiarizedAudioFrame struct {
	Frame        speech.AudioFrame
	Channel      int
	SpeakerHint  string
	PlatformUser string
}

type Diarizer interface {
	AssignSpeaker(ctx context.Context, meetingID string, frame *DiarizedAudioFrame) (speakerLabel string, isOwner bool)
	ResetSession(meetingID string)
}

type Synthesizer interface {
	UpdateRollingNotes(ctx context.Context, meeting *Meeting, existingNotes string, newSegments []TranscriptSegment) (*RollingNotesSnapshot, error)
	AnswerPrivateQuestion(ctx context.Context, meeting *Meeting, question string, segments []TranscriptSegment) (*PrivateQAResponse, error)
	SynthesizePostMeeting(ctx context.Context, meeting *Meeting, segments []TranscriptSegment) (*MeetingSynthesis, []FollowUpDraft, error)
}

type LLMReadinessInspector interface {
	HasLocalLLM() bool
	HasCloudLLM() bool
	LocalModelName() string
	CloudModelName() string
}

type CalendarCorrelator interface {
	MatchEvent(ctx context.Context, ownerID string, eventRef string, at time.Time) (*CalendarContext, error)
}

type UpcomingCalendarReader interface {
	ListUpcoming(ctx context.Context, ownerID string, from, to time.Time) ([]UpcomingEvent, error)
}

type DeviceNodeAuthorizer interface {
	CheckMeetingCapture(ctx context.Context, ownerID, deviceID string) error
	StartMeetingCapture(ctx context.Context, ownerID, deviceID, meetingID string, confidential bool) error
	StopMeetingCapture(ctx context.Context, ownerID, deviceID, meetingID, reason string) error
}

type MeetingEvent struct {
	OwnerID   string
	MeetingID string
	Type      string
	Payload   any
}

type EventPublisher interface {
	PublishMeetingEvent(ctx context.Context, ev *MeetingEvent) error
}

type ApprovalRequest struct {
	OwnerID         string
	MeetingID       string
	DraftID         string
	Kind            FollowUpKind
	Title           string
	Recipients      []string
	Body            string
	Subject         string
	PayloadSHA256   string
	ExactDisplay    bool
	NoStandingGrant bool
	FreshApproval   bool
}

type ApprovalReceipt struct {
	TokenID       string `json:"approval_token_id"`
	Approved      bool   `json:"approved,omitempty"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type ApprovalGate interface {
	RequestExternalFollowUpApproval(ctx context.Context, req *ApprovalRequest) (*ApprovalReceipt, error)
	VerifyApproval(ctx context.Context, ownerID, tokenID string) (bool, error)
}

type PayloadBoundApprovalGate interface {
	ApprovalGate
	VerifyApprovalForPayload(ctx context.Context, ownerID, tokenID, expectedPayloadSHA256 string) (approved bool, payloadMatches bool, err error)
	CancelApproval(ctx context.Context, ownerID, tokenID string) error
}

type FollowUpDispatcher interface {
	SendExternal(ctx context.Context, ownerID string, draft *FollowUpDraft) (effectIntentID string, err error)
	ApplyOwnerItem(ctx context.Context, ownerID string, draft *FollowUpDraft) (effectIntentID string, err error)
}

type MemoryCleaner interface {
	EraseMeetingMemory(ctx context.Context, ownerID, meetingID string) error
}

type LinkedMemoryInspector interface {
	ListLinkedMemory(ctx context.Context, ownerID, meetingID string, links []MeetingMemoryLink) ([]LinkedMemoryItem, error)
	EraseLinkedMemory(ctx context.Context, ownerID, meetingID string, links []MeetingMemoryLink) error
}

type UsageLogAnonymizer interface {
	AnonymizeMeetingUsageLogs(ctx context.Context, ownerID, meetingID string) error
}

type ExpiryNotifier interface {
	NotifyMeetingExpiring(ctx context.Context, meeting *Meeting) error
}

type ListenerLister interface {
	ListMeetingListeners(ctx context.Context, ownerID string) ([]ListenerDeviceInfo, error)
}

type ProviderMetadata struct {
	LocalSTTProvider      string
	LocalSTTReady         bool
	CloudSTTProviderID    string
	CloudSTTProviderName  string
	CloudSTTRetentionDays int
	CloudSTTPolicy        string
	CloudSTTRegion        string
	CloudSTTReady         bool
	LocalLLMModel         string
	LocalLLMReady         bool
	CloudLLMProviderID    string
	CloudLLMProviderName  string
	CloudLLMRetentionDays int
	CloudLLMPolicy        string
	CloudLLMReady         bool
	DefaultPrivacyMode    string
}

type ProviderMetaReader interface {
	ReadProviderMetadata(ctx context.Context) ProviderMetadata
}

type AudioArtifactCleaner interface {
	DeleteAudioArtifact(ctx context.Context, artifactID string) error
}

type DurableStarter interface {
	Start(ctx context.Context, req durable.StartRequest) (durable.RunRef, error)
}

type StopMeetingResult struct {
	Meeting             Meeting         `json:"meeting"`
	Note                *MeetingNote    `json:"note,omitempty"`
	Drafts              []FollowUpDraft `json:"drafts,omitempty"`
	DispositionRequired bool            `json:"disposition_required"`
}

type ObjectionDispositionResult struct {
	MeetingID       string `json:"meeting_id"`
	Disposition     string `json:"disposition"`
	CloudDisclaimer string `json:"cloud_disclaimer,omitempty"`
}
