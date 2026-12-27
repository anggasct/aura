package turn

import (
	"encoding/json"
	"time"
)

const (
	EventKindCanvasInteraction   = "canvas.interaction.v1"
	EventKindContextUsed         = "turn.context_used.v1"
	EventKindAutomationTelemetry = "turn.automation_telemetry.v1"
)

type SessionPace string

const (
	SessionPaceFast     SessionPace = "fast"
	SessionPaceBalanced SessionPace = "balanced"
	SessionPaceThorough SessionPace = "thorough"
)

func (p SessionPace) Valid() bool {
	switch p {
	case "", SessionPaceFast, SessionPaceBalanced, SessionPaceThorough:
		return true
	default:
		return false
	}
}

type SessionOptions struct {
	Pace  SessionPace `json:"pace,omitempty"`
	Model string      `json:"model,omitempty"`
	Skill string      `json:"skill,omitempty"`
	Learn *bool       `json:"learn,omitempty"`
}

type Session struct {
	ID                string
	OwnerID           string
	AgentID           string
	Origin            string
	DeliveryMode      DeliveryMode
	Title             string
	TitleLocked       bool
	ProjectID         string
	ApprovalMode      string
	ApprovalExpiresAt *time.Time
	SandboxMode       string
	SandboxExpiresAt  *time.Time
	Options           SessionOptions
	Learn             *bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
	Metadata          json.RawMessage
}

func (s *Session) LearnEnabled() bool {
	if s == nil {
		return true
	}
	if s.Learn != nil {
		return *s.Learn
	}
	if s.Options.Learn != nil {
		return *s.Options.Learn
	}
	return true
}

type Event struct {
	ID                string
	SessionID         string
	Sequence          uint64
	TurnID            string
	InvocationID      string
	Branch            string
	Author            string
	Kind              string
	SchemaVersion     uint16
	Payload           json.RawMessage
	ProviderUsage     json.RawMessage
	ModelDefinitionID string
	ModelVersion      string
	CreatedAt         time.Time
}

type DedupeClaim struct {
	Source     string
	ExternalID string
	TurnID     string
	Now        time.Time
	ExpiresAt  time.Time
}

type EventFilter struct {
	AfterSequence uint64
	Kind          string
	IDPrefix      string
	Limit         int
	Tail          bool
}

type SessionTurn struct {
	SessionID string
	TurnID    string
}
