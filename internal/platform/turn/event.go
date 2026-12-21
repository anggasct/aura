package turn

import (
	"encoding/json"
	"time"
)

const EventKindCanvasInteraction = "canvas.interaction.v1"

type Session struct {
	ID               string
	OwnerID          string
	AgentID          string
	Origin           string
	DeliveryMode     DeliveryMode
	Title            string
	TitleLocked      bool
	ProjectID        string
	ApprovalMode     string
	SandboxMode      string
	SandboxExpiresAt *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Metadata         json.RawMessage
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
}

type SessionTurn struct {
	SessionID string
	TurnID    string
}
