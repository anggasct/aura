package runtimechannelhost

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/turn/ingress"
)

var ErrDeliveryAmbiguous = errors.New("channel delivery outcome is unknown")

type AudioAttachment struct {
	ArtifactID   string `json:"artifact_id"`
	MIMEType     string `json:"mime_type"`
	FileName     string `json:"file_name,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	Voice        string `json:"voice,omitempty"`
	AsVoiceNote  bool   `json:"as_voice_note,omitempty"`
	FallbackText string `json:"fallback_text,omitempty"`
}

type OutputPart struct {
	Text  string           `json:"text,omitempty"`
	Audio *AudioAttachment `json:"audio,omitempty"`
}

type DeliveryRequest struct {
	EffectID       string
	Channel        string
	ConversationID string
	AgentID        string
	PrincipalClass string
	ReplyContext   json.RawMessage
	Parts          []OutputPart
	IdempotencyKey string
	Deadline       time.Time
	Tainted        bool
}

type ProviderReceipt struct {
	ProviderID string
	ExternalID string
	At         time.Time
}

type HealthStatus string

const (
	ChannelHealthy  HealthStatus = "healthy"
	ChannelDegraded HealthStatus = "degraded"
	ChannelDown     HealthStatus = "down"
)

type ChannelHealth struct {
	Status HealthStatus
	Detail string
}

type ChannelPort interface {
	Start(ctx context.Context, sink runtimeingress.IngressSink) error
	Deliver(ctx context.Context, req *DeliveryRequest) (ProviderReceipt, error)
	Health(ctx context.Context) ChannelHealth
}

type StepOutcome string

const (
	StepRunning StepOutcome = "running"
	StepDone    StepOutcome = "done"
	StepFailed  StepOutcome = "failed"
)

type ChecklistStep struct {
	Title       string
	Status      string
	OwnerWorker string
}

type ChecklistUpdate struct {
	Title         string
	Focus         string
	State         string
	Steps         []ChecklistStep
	ActiveWorkers int
	Verification  string
	PendingAction string
}

type PresenceUpdate struct {
	CallIDs   []string
	Activity  string
	Outcome   StepOutcome
	Checklist *ChecklistUpdate
}

type PresenceEnd struct {
	Stopped bool
}

type PresencePort interface {
	PresenceStarted(ctx context.Context, req *DeliveryRequest) error
	PresenceUpdated(ctx context.Context, req *DeliveryRequest, update PresenceUpdate) error
	PresenceEnded(ctx context.Context, turnID string, end PresenceEnd) error
}

type ChannelIdentity interface {
	ChannelName() string
}
