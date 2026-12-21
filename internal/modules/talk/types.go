package talk

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ModeAuto     = "auto"
	ModeTwoWay   = "two_way"
	ModeOnDevice = "on_device"

	TTSModeAuto   = "auto"
	TTSModeServer = "server"
	TTSModeDevice = "device"

	EffectiveServer = "server"
	EffectiveDevice = "device"

	BargeInInterruptSpeech = "interrupt_speech"
	BargeInCancelTurn      = "cancel_turn"

	FallbackDeviceTTS = "device_tts"
	FallbackOnDevice  = "on_device"
	FallbackTextOnly  = "text_only"

	FrameTypeTalkStart        = "talk.start"
	FrameTypeTalkUtterance    = "talk.utterance"
	FrameTypeTalkBargeIn      = "talk.barge_in"
	FrameTypeTalkEnd          = "talk.end"
	FrameTypeTalkStarted      = "talk.started"
	FrameTypeTalkState        = "talk.state"
	FrameTypeTalkTranscript   = "talk.transcript"
	FrameTypeTalkSpeakText    = "talk.speak_text"
	FrameTypeTalkAudioEnd     = "talk.audio_end"
	FrameTypeTalkError        = "talk.error"
	FrameTypeTalkWorkerStatus = "talk.worker_status"
	FrameTypeTalkWorkerCancel = "talk.worker_cancel"
	FrameTypeTalkTerminated   = "talk.terminated"

	TerminateReasonBudgetExceeded   = "budget_exceeded"
	TerminateReasonDurationExceeded = "session_duration_exceeded"

	WorkerStateRunning          = "running"
	WorkerStateCompleted        = "completed"
	WorkerStateFailed           = "failed"
	WorkerStateCancelled        = "cancelled"
	WorkerStateAwaitingApproval = "awaiting_approval"

	DefaultWakePhrase   = "Hey Aura"
	DefaultSpeed        = 1.0
	MinSpeed            = 0.5
	MaxSpeed            = 2.0
	MaxWakePhraseRunes  = 64
	MaxVoiceBytes       = 64
	MaxLanguageBytes    = 32
	MaxUtteranceRunes   = 8192
	MaxSessionIDBytes   = 128
	MaxAgentIDBytes     = 64
	MaxActiveSessions   = 32
	DefaultChunkRunes   = 160
	MaxSentenceTTSBytes = 10 * 1024 * 1024
)

type State string

const (
	StateStandby   State = "standby"
	StateListening State = "listening"
	StateThinking  State = "thinking"
	StateWorking   State = "working"
	StateSpeaking  State = "speaking"
	StateMuted     State = "muted"
	StateEnded     State = "ended"
)

type Preference struct {
	OwnerID         string    `json:"owner_id"`
	Mode            string    `json:"mode"`
	TTSMode         string    `json:"tts_mode"`
	Voice           string    `json:"voice"`
	Speed           float64   `json:"speed"`
	Language        string    `json:"language"`
	WakeWordEnabled bool      `json:"wake_word_enabled"`
	WakePhrase      string    `json:"wake_phrase"`
	BargeInEnabled  bool      `json:"barge_in_enabled"`
	VisionEnabled   bool      `json:"vision_enabled"`
	RealtimeAdapter string    `json:"realtime_adapter"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func DefaultPreference(ownerID string) Preference {
	return Preference{
		OwnerID:         strings.TrimSpace(ownerID),
		Mode:            ModeAuto,
		TTSMode:         TTSModeAuto,
		Voice:           "",
		Speed:           DefaultSpeed,
		Language:        "auto",
		WakeWordEnabled: false,
		WakePhrase:      DefaultWakePhrase,
		BargeInEnabled:  true,
		VisionEnabled:   false,
		RealtimeAdapter: "",
	}
}

type ConfigureRequest struct {
	Mode            *string  `json:"mode,omitempty"`
	TTSMode         *string  `json:"tts_mode,omitempty"`
	Voice           *string  `json:"voice,omitempty"`
	Speed           *float64 `json:"speed,omitempty"`
	Language        *string  `json:"language,omitempty"`
	WakeWordEnabled *bool    `json:"wake_word_enabled,omitempty"`
	WakePhrase      *string  `json:"wake_phrase,omitempty"`
	BargeInEnabled  *bool    `json:"barge_in_enabled,omitempty"`
	VisionEnabled   *bool    `json:"vision_enabled,omitempty"`
	RealtimeAdapter *string  `json:"realtime_adapter,omitempty"`
}

type StartPayload struct {
	SessionID     string `json:"session_id"`
	AgentID       string `json:"agent_id"`
	ProjectID     string `json:"project_id,omitempty"`
	Mode          string `json:"mode"`
	TTSMode       string `json:"tts_mode"`
	Language      string `json:"language"`
	Voice         string `json:"voice"`
	VisionEnabled bool   `json:"vision_enabled,omitempty"`
	Adapter       string `json:"adapter,omitempty"`
}

type UtterancePayload struct {
	TalkID       string `json:"talk_id"`
	Text         string `json:"text"`
	Language     string `json:"language"`
	Final        *bool  `json:"final,omitempty"`
	DeliveryMode string `json:"delivery_mode"`
}

type BargeInPayload struct {
	TalkID       string `json:"talk_id"`
	GenerationID uint64 `json:"generation_id"`
	Action       string `json:"action"`
}

type EndPayload struct {
	TalkID string `json:"talk_id"`
}

type StartedPayload struct {
	TalkID       string `json:"talk_id"`
	SessionID    string `json:"session_id"`
	Mode         string `json:"mode"`
	EffectiveSTT string `json:"effective_stt"`
	EffectiveTTS string `json:"effective_tts"`
	GenerationID uint64 `json:"generation_id"`
	Adapter      string `json:"adapter,omitempty"`
	VisionActive bool   `json:"vision_active,omitempty"`
}

type WorkerStatusPayload struct {
	TalkID       string `json:"talk_id"`
	CallID       string `json:"call_id"`
	GenerationID uint64 `json:"generation_id"`
	ToolName     string `json:"tool_name"`
	State        string `json:"state"`
	Summary      string `json:"summary,omitempty"`
}

type WorkerCancelPayload struct {
	TalkID string `json:"talk_id"`
	CallID string `json:"call_id"`
}

type TerminatedPayload struct {
	TalkID  string `json:"talk_id"`
	Reason  string `json:"reason"`
	Message string `json:"message,omitempty"`
}

type StatePayload struct {
	TalkID       string `json:"talk_id"`
	State        State  `json:"state"`
	GenerationID uint64 `json:"generation_id"`
	ActiveTool   string `json:"active_tool,omitempty"`
	WorkRunning  bool   `json:"work_running"`
}

type TranscriptPayload struct {
	TalkID       string `json:"talk_id"`
	Role         string `json:"role"`
	Text         string `json:"text"`
	Final        bool   `json:"final"`
	GenerationID uint64 `json:"generation_id"`
}

type SpeakTextPayload struct {
	TalkID       string `json:"talk_id"`
	GenerationID uint64 `json:"generation_id"`
	Seq          uint32 `json:"seq"`
	Text         string `json:"text"`
	Final        bool   `json:"final"`
}

type AudioEndPayload struct {
	TalkID       string `json:"talk_id"`
	GenerationID uint64 `json:"generation_id"`
}

type ErrorPayload struct {
	TalkID   string `json:"talk_id"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Fallback string `json:"fallback,omitempty"`
}

type SessionSummary struct {
	TalkID       string    `json:"talk_id"`
	SessionID    string    `json:"session_id"`
	DeviceID     string    `json:"device_id"`
	State        State     `json:"state"`
	Mode         string    `json:"mode"`
	EffectiveSTT string    `json:"effective_stt"`
	EffectiveTTS string    `json:"effective_tts"`
	WorkRunning  bool      `json:"work_running"`
	StartedAt    time.Time `json:"started_at"`
}

type StatusSummary struct {
	ActiveSessions       int        `json:"active_sessions"`
	STTProvider          string     `json:"stt_provider"`
	TTSProvider          string     `json:"tts_provider"`
	STTConfigured        bool       `json:"stt_configured"`
	TTSConfigured        bool       `json:"tts_configured"`
	EffectiveDefaultMode string     `json:"effective_default_mode"`
	EffectiveDefaultSTT  string     `json:"effective_default_stt"`
	EffectiveDefaultTTS  string     `json:"effective_default_tts"`
	Adapter              string     `json:"adapter"`
	VisionActive         bool       `json:"vision_active"`
	ActiveWorkers        int        `json:"active_workers"`
	Preference           Preference `json:"preference"`
}

type TurnRequest struct {
	OwnerID          string
	SessionID        string
	AgentID          string
	ProjectID        string
	Text             string
	DeliveryMode     turn.DeliveryMode
	InputTainted     bool
	InputTaintSource turn.TaintSource
	InputTaintDetail string
}

type ToolCallRequest struct {
	SessionID        string
	OwnerID          string
	AgentID          string
	CallID           string
	GenerationID     uint64
	ToolName         string
	ArgumentsJSON    json.RawMessage
	InputTainted     bool
	InputTaintSource turn.TaintSource
	InputTaintDetail string
}

type ToolCallResult struct {
	OutputJSON       json.RawMessage
	Error            string
	ApprovalRequired bool
	ApprovalTokenID  string
	Summary          string
}

type ToolExecutor interface {
	ExecuteTool(ctx context.Context, req *ToolCallRequest) (ToolCallResult, error)
}

type SessionTaintRecorder interface {
	RecordSessionTaint(ctx context.Context, sessionID string, mark turn.TaintMark) error
}

type TurnSubmission struct {
	TurnID    string
	SessionID string
	Steered   bool
	SteerID   string
}

type TurnSubmitter interface {
	Submit(ctx context.Context, req *TurnRequest) (TurnSubmission, error)
	Cancel(ctx context.Context, sessionID string) (bool, error)
}

type HubEventSubscription interface {
	Frames() <-chan turn.HubFrame
	Close()
}

type HubSubscriber interface {
	Subscribe(ctx context.Context, ownerID string) HubEventSubscription
	Epoch() string
}

type AudioChunk struct {
	PCM16 []byte
	Seq   uint32
	Gap   bool
}

type FrameSink interface {
	SendJSON(ctx context.Context, frame *turn.HubFrame) error
	SendAudio(ctx context.Context, chunk AudioChunk) error
}

func ValidateMode(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "", ModeAuto:
		return ModeAuto, nil
	case ModeTwoWay, ModeOnDevice:
		return m, nil
	default:
		return "", validationErr("mode must be one of auto, two_way, on_device")
	}
}

func ValidateTTSMode(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "", TTSModeAuto:
		return TTSModeAuto, nil
	case TTSModeServer, TTSModeDevice:
		return m, nil
	default:
		return "", validationErr("tts_mode must be one of auto, server, device")
	}
}

func ValidateVoice(voice string) (string, error) {
	v := strings.TrimSpace(voice)
	if v == "" {
		return "", nil
	}
	if !speech.IsValidVoiceID(v) {
		return "", validationErr("voice must be a valid voice identifier")
	}
	return v, nil
}

func ValidateSpeed(speed float64) (float64, error) {
	if speed < MinSpeed || speed > MaxSpeed {
		return 0, validationErr("speed must be between 0.5 and 2.0")
	}
	return speed, nil
}

func ValidateLanguage(lang string) (string, error) {
	l := strings.TrimSpace(lang)
	if l == "" || strings.EqualFold(l, "auto") {
		return "auto", nil
	}
	if !speech.IsValidLanguageTag(l) {
		return "", validationErr("language must be auto or a valid BCP-47 tag")
	}
	return l, nil
}

func ValidateWakePhrase(phrase string) (string, error) {
	p := strings.TrimSpace(phrase)
	if p == "" {
		return "", validationErr("wake_phrase must not be empty")
	}
	if utf8.RuneCountInString(p) > MaxWakePhraseRunes {
		return "", validationErr("wake_phrase exceeds %d characters", MaxWakePhraseRunes)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", validationErr("wake_phrase must not contain control characters")
		}
	}
	return p, nil
}

func ValidateRealtimeAdapter(adapter string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(adapter))
	if a == "" {
		return "", nil
	}
	if !multimodal.IsValidAdapterName(a) {
		return "", validationErr("realtime_adapter must be empty or one of cascade, openai_realtime, gemini_live, generic_omni_ws")
	}
	return a, nil
}

func ValidatePreference(pref *Preference) error {
	if pref == nil {
		return errorf(ErrorCodeInvalidArgument, "preference must not be nil")
	}
	if strings.TrimSpace(pref.OwnerID) == "" {
		return validationErr("owner_id is required")
	}
	mode, err := ValidateMode(pref.Mode)
	if err != nil {
		return err
	}
	ttsMode, err := ValidateTTSMode(pref.TTSMode)
	if err != nil {
		return err
	}
	voice, err := ValidateVoice(pref.Voice)
	if err != nil {
		return err
	}
	speed, err := ValidateSpeed(pref.Speed)
	if err != nil {
		return err
	}
	lang, err := ValidateLanguage(pref.Language)
	if err != nil {
		return err
	}
	phrase, err := ValidateWakePhrase(cmp.Or(pref.WakePhrase, DefaultWakePhrase))
	if err != nil {
		return err
	}
	adapter, err := ValidateRealtimeAdapter(pref.RealtimeAdapter)
	if err != nil {
		return err
	}
	pref.OwnerID = strings.TrimSpace(pref.OwnerID)
	pref.Mode = mode
	pref.TTSMode = ttsMode
	pref.Voice = voice
	pref.Speed = speed
	pref.Language = lang
	pref.WakePhrase = phrase
	pref.RealtimeAdapter = adapter
	return nil
}

func ValidateBargeInAction(action string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(action))
	switch a {
	case "", BargeInInterruptSpeech:
		return BargeInInterruptSpeech, nil
	case BargeInCancelTurn:
		return BargeInCancelTurn, nil
	default:
		return "", validationErr("barge_in action must be interrupt_speech or cancel_turn")
	}
}
