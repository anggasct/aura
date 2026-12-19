package telephony

import (
	"context"
	"net/http"
	"time"
)

type AudioEncoding string

const (
	EncodingPCMU8K AudioEncoding = "pcmu_8k"
	EncodingPCM16K AudioEncoding = "pcm16_16k"
)

type CallDirection string

const (
	DirectionToOwner            CallDirection = "to_owner"
	DirectionOutboundThirdParty CallDirection = "outbound_third_party"
)

type DialRequest struct {
	CallID           string        `json:"call_id"`
	IdempotencyKey   string        `json:"idempotency_key"`
	FromE164         string        `json:"from_e164"`
	ToE164           string        `json:"to_e164"`
	StreamNonce      string        `json:"stream_nonce"`
	WebhookURL       string        `json:"webhook_url"`
	MediaStreamURL   string        `json:"media_stream_url"`
	MaxDuration      time.Duration `json:"max_duration"`
	MachineDetection bool          `json:"machine_detection"`
}

type DialResult struct {
	ProviderCallSID string    `json:"provider_call_sid"`
	AcceptedAt      time.Time `json:"accepted_at"`
}

type ProviderEventKind string

const (
	ProviderEventRinging   ProviderEventKind = "ringing"
	ProviderEventAnswered  ProviderEventKind = "answered"
	ProviderEventVoicemail ProviderEventKind = "voicemail"
	ProviderEventCompleted ProviderEventKind = "completed"
	ProviderEventBusy      ProviderEventKind = "busy"
	ProviderEventNoAnswer  ProviderEventKind = "no_answer"
	ProviderEventFailed    ProviderEventKind = "failed"
)

type ProviderWebhookEvent struct {
	ProviderCallSID string
	CallID          string
	Kind            ProviderEventKind
	DurationSeconds int
	OccurredAt      time.Time
	ErrorCode       string
}

type MediaFrame struct {
	Encoding AudioEncoding
	Payload  []byte
	Seq      uint32
	Gap      bool
}

type MediaStream interface {
	Send(ctx context.Context, frame MediaFrame) error
	Recv() <-chan MediaFrame
	Close() error
}

type TelephonyProviderPort interface {
	Name() string
	Dial(ctx context.Context, req *DialRequest) (DialResult, error)
	Hangup(ctx context.Context, providerCallSID string) error
	VerifyWebhook(r *http.Request, body []byte) (ProviderWebhookEvent, error)
	AcceptMediaStream(ctx context.Context, callID, streamNonce string, w http.ResponseWriter, r *http.Request) (MediaStream, error)
}
