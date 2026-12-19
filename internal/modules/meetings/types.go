package meetings

import (
	"context"
	"encoding/json"
	"time"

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
	StatusSynthesizing     MeetingStatus = "synthesizing"
	StatusCompleted        MeetingStatus = "completed"
	StatusStoppedObjection MeetingStatus = "stopped_objection"
	StatusStoppedLimit     MeetingStatus = "stopped_limit"
	StatusFailed           MeetingStatus = "failed"
)

const (
	JurisdictionOneParty = "one_party"
	JurisdictionAllParty = "all_party"

	DisclosureVerbalRoom              = "verbal_room"
	DisclosureVisibleBotBanner        = "visible_bot_banner"
	DisclosureCalendarNoticeAndVerbal = "calendar_notice_and_verbal"
	DisclosureOnScreenIndicator       = "on_screen_indicator"

	StopReasonNormal               = "normal"
	StopReasonParticipantObjection = "participant_objection"
	StopReasonDurationLimit        = "duration_limit"
	StopReasonBudgetLimit          = "budget_limit"

	DispositionRetainSoFar = "retain_so_far"
	DispositionPurgeAll    = "purge_all"

	EgressZoneLocal = "local"
	EgressZoneCloud = "cloud"

	FrameTypeState          = "meeting.state"
	FrameTypeSegment        = "meeting.segment"
	FrameTypeNotesDelta     = "meeting.notes.delta"
	FrameTypeQAAnnotation   = "meeting.qa.answer"
	FrameTypeBudgetWarning  = "meeting.budget.warning"
	FrameTypeSynthesisReady = "meeting.synthesis.ready"

	ClientFrameSubscribe = "meeting.subscribe"
	ClientFrameObjection = "meeting.objection"
	ClientFrameQAAsk     = "meeting.qa.ask"

	defaultOwnerID = "owner"
	defaultAgentID = "main"
	utcNanoLayout  = "2006-01-02T15:04:05.000000000Z"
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

type ConsentAttestation struct {
	JurisdictionMode     string    `json:"jurisdiction_mode"`
	ParticipantsNotified bool      `json:"participants_notified"`
	AllPartyConfirmed    bool      `json:"all_party_confirmed"`
	DisclosureMethod     string    `json:"disclosure_method"`
	AttestedBy           string    `json:"attested_by"`
	AttestedAt           time.Time `json:"attested_at"`
}

type Attendee struct {
	Name   string `json:"name"`
	Email  string `json:"email,omitempty"`
	IsSelf bool   `json:"is_self,omitempty"`
}

type CalendarContext struct {
	Provider  string     `json:"provider"`
	EventRef  string     `json:"event_ref"`
	Title     string     `json:"title"`
	Agenda    string     `json:"agenda,omitempty"`
	Attendees []Attendee `json:"attendees,omitempty"`
	Untrusted bool       `json:"untrusted"`
}

type Meeting struct {
	ID                 string             `json:"id"`
	OwnerID            string             `json:"owner_id"`
	AgentID            string             `json:"agent_id"`
	Title              string             `json:"title"`
	Status             MeetingStatus      `json:"status"`
	CaptureMode        CaptureMode        `json:"capture_mode"`
	DeviceID           string             `json:"device_id,omitempty"`
	BotAdapterID       string             `json:"bot_adapter_id,omitempty"`
	MeetingURLRedacted string             `json:"meeting_url_redacted,omitempty"`
	CalendarProvider   string             `json:"calendar_provider,omitempty"`
	CalendarEventRef   string             `json:"calendar_event_ref,omitempty"`
	Agenda             string             `json:"agenda,omitempty"`
	Attendees          []Attendee         `json:"attendees"`
	Confidential       bool               `json:"confidential"`
	RetainAudio        bool               `json:"retain_audio"`
	AudioArtifactID    string             `json:"audio_artifact_id,omitempty"`
	Consent            ConsentAttestation `json:"consent"`
	StopReason         string             `json:"stop_reason,omitempty"`
	Tainted            bool               `json:"tainted"`
	StartedAt          time.Time          `json:"started_at"`
	EndedAt            *time.Time         `json:"ended_at,omitempty"`
	ExpiresAt          time.Time          `json:"expires_at"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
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
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
}

type OpenQuestion struct {
	Question    string `json:"question"`
	AskedBy     string `json:"asked_by,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
}

type ActionItem struct {
	Task        string `json:"task"`
	Owner       string `json:"owner,omitempty"`
	DueDate     string `json:"due_date,omitempty"`
	TimestampMS int64  `json:"timestamp_ms,omitempty"`
}

type UnclearPassage struct {
	Seq        int64   `json:"seq"`
	StartMS    int64   `json:"start_ms"`
	EndMS      int64   `json:"end_ms"`
	Speaker    string  `json:"speaker"`
	Excerpt    string  `json:"excerpt"`
	Confidence float64 `json:"confidence"`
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
	MeetingID      string    `json:"meeting_id"`
	RollingNotesMD string    `json:"rolling_notes_md"`
	SegmentCount   int       `json:"segment_count"`
	UpdatedAt      time.Time `json:"updated_at"`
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
	ApprovalTokenID string          `json:"approval_token_id,omitempty"`
	EffectIntentID  string          `json:"effect_intent_id,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type MeetingDetail struct {
	Meeting  Meeting         `json:"meeting"`
	Note     *MeetingNote    `json:"note,omitempty"`
	Speakers []Speaker       `json:"speakers"`
	Drafts   []FollowUpDraft `json:"drafts"`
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

type StartMeetingRequest struct {
	OwnerID          string             `json:"owner_id"`
	OwnerName        string             `json:"owner_name,omitempty"`
	AgentID          string             `json:"agent_id,omitempty"`
	Title            string             `json:"title"`
	CaptureMode      CaptureMode        `json:"capture_mode"`
	DeviceID         string             `json:"device_id,omitempty"`
	MeetingURL       string             `json:"meeting_url,omitempty"`
	CalendarEventRef string             `json:"calendar_event_ref,omitempty"`
	Agenda           string             `json:"agenda,omitempty"`
	Attendees        []Attendee         `json:"attendees,omitempty"`
	Confidential     bool               `json:"confidential"`
	RetainAudio      bool               `json:"retain_audio"`
	Consent          ConsentAttestation `json:"consent"`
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

type CalendarCorrelator interface {
	MatchEvent(ctx context.Context, ownerID string, eventRef string, at time.Time) (*CalendarContext, error)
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
	ExactDisplay    bool
	NoStandingGrant bool
	FreshApproval   bool
}

type ApprovalReceipt struct {
	TokenID  string `json:"token_id"`
	Approved bool   `json:"approved"`
}

type ApprovalGate interface {
	RequestExternalFollowUpApproval(ctx context.Context, req *ApprovalRequest) (*ApprovalReceipt, error)
	VerifyApproval(ctx context.Context, ownerID, tokenID string) (bool, error)
}

type FollowUpDispatcher interface {
	SendExternal(ctx context.Context, ownerID string, draft *FollowUpDraft) (effectIntentID string, err error)
	ApplyOwnerItem(ctx context.Context, ownerID string, draft *FollowUpDraft) (effectIntentID string, err error)
}

type MemoryCleaner interface {
	EraseMeetingMemory(ctx context.Context, ownerID, meetingID string) error
}

type AudioArtifactCleaner interface {
	DeleteAudioArtifact(ctx context.Context, artifactID string) error
}

type StopMeetingResult struct {
	Meeting             Meeting         `json:"meeting"`
	Note                *MeetingNote    `json:"note,omitempty"`
	Drafts              []FollowUpDraft `json:"drafts,omitempty"`
	DispositionRequired bool            `json:"disposition_required"`
}
