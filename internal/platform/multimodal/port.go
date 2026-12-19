package multimodal

import (
	"context"
	"encoding/json"
)

const (
	AdapterCascade       = "cascade"
	AdapterOpenAIWS      = "openai_realtime"
	AdapterGeminiLive    = "gemini_live"
	AdapterGenericOmniWS = "generic_omni_ws"

	DefaultSampleRate      = 16000
	DefaultChannels        = 1
	DefaultBargeInCutoffMS = 250
	DefaultVisionRingSize  = 3
)

type LiveEventKind string

const (
	LiveEventTranscriptDelta LiveEventKind = "transcript_delta"
	LiveEventAudioOut        LiveEventKind = "audio_out"
	LiveEventToolDispatch    LiveEventKind = "tool_dispatch"
	LiveEventTurnComplete    LiveEventKind = "turn_complete"
	LiveEventUsageDelta      LiveEventKind = "usage_delta"
	LiveEventError           LiveEventKind = "error"
)

type SessionConfig struct {
	SessionID       string
	OwnerID         string
	AgentID         string
	Model           string
	Voice           string
	Language        string
	Speed           float64
	FullDuplex      bool
	VisionEnabled   bool
	BargeInCutoffMS int
	SystemPrompt    string
}

type PCM16Frame struct {
	PCM16          []byte
	SampleRate     int
	Channels       int
	Seq            uint32
	Gap            bool
	EndOfUtterance bool
}

type BoundedJPEGFrame struct {
	JPEG        []byte
	Width       int
	Height      int
	Seq         uint32
	Snapshot    bool
	ScreenShare bool
	Sanitized   bool
}

type ToolResponse struct {
	CallID       string          `json:"call_id"`
	GenerationID uint64          `json:"generation_id"`
	ToolName     string          `json:"tool_name"`
	OutputJSON   json.RawMessage `json:"output_json,omitempty"`
	Error        string          `json:"error,omitempty"`
	Stale        bool            `json:"stale,omitempty"`
}

type ToolDispatchEvent struct {
	CallID        string          `json:"call_id"`
	GenerationID  uint64          `json:"generation_id"`
	ToolName      string          `json:"tool_name"`
	ArgumentsJSON json.RawMessage `json:"arguments_json"`
}

type UsageDeltaEvent struct {
	InputTokens   int64 `json:"input_tokens,omitempty"`
	OutputTokens  int64 `json:"output_tokens,omitempty"`
	AudioSeconds  int64 `json:"audio_seconds,omitempty"`
	TTSCharacters int64 `json:"tts_characters,omitempty"`
	VisionFrames  int64 `json:"vision_frames,omitempty"`
}

type LiveEvent struct {
	Kind         LiveEventKind
	GenerationID uint64
	Role         string
	Text         string
	Final        bool
	Audio        *PCM16Frame
	ToolDispatch *ToolDispatchEvent
	Usage        *UsageDeltaEvent
	ErrCode      string
	ErrMessage   string
}

type RealtimeMultimodalPort interface {
	Name() string
	OpenSession(ctx context.Context, cfg *SessionConfig) (LiveSession, error)
}

type LiveSession interface {
	SendAudio(ctx context.Context, frame PCM16Frame) error
	SendVideoFrame(ctx context.Context, frame BoundedJPEGFrame) error
	SendToolResult(ctx context.Context, resp *ToolResponse) error
	Interrupt(ctx context.Context) (generationID uint64, err error)
	Events() <-chan LiveEvent
	Close() error
}

func IsValidAdapterName(name string) bool {
	switch name {
	case AdapterCascade, AdapterOpenAIWS, AdapterGeminiLive, AdapterGenericOmniWS:
		return true
	default:
		return false
	}
}
