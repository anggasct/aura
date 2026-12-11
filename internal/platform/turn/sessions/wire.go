package runtimesessions

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/turn"
)

type AdmitRequest struct {
	Turn                Descriptor        `json:"turn"`
	AcceptedEventID     string            `json:"accepted_event_id"`
	MaxPending          int               `json:"max_pending"`
	DefaultDeliveryMode turn.DeliveryMode `json:"default_delivery_mode,omitempty"`
	MaxPendingSteers    int               `json:"max_pending_steers,omitempty"`
	SteerID             string            `json:"steer_id,omitempty"`
	SteerEventID        string            `json:"steer_event_id,omitempty"`
}

type CancelledTurn struct {
	TurnID string     `json:"turn_id"`
	Event  turn.Event `json:"event"`
}

type AdmitResult struct {
	Replayed         bool            `json:"replayed"`
	OriginalTurnID   string          `json:"original_turn_id"`
	Overloaded       bool            `json:"overloaded"`
	Steered          bool            `json:"steered,omitempty"`
	SteerID          string          `json:"steer_id,omitempty"`
	SteerEventID     string          `json:"steer_event_id,omitempty"`
	SteerEventAuthor string          `json:"steer_event_author,omitempty"`
	TargetTurnID     string          `json:"target_turn_id,omitempty"`
	InterruptTurnID  string          `json:"interrupt_turn_id,omitempty"`
	CancelledQueued  []CancelledTurn `json:"cancelled_queued,omitempty"`
	Sequence         uint64          `json:"sequence"`
	EventPayload     json.RawMessage `json:"event_payload"`
	EventCreatedAt   string          `json:"event_created_at"`
	ToStart          *QueuedTurn     `json:"to_start,omitempty"`
}

type ReleaseOptions struct {
	CancelSteers bool `json:"cancel_steers,omitempty"`
}

type ReleaseResult struct {
	ToStart    *QueuedTurn `json:"to_start,omitempty"`
	QueueDepth int         `json:"queue_depth"`
}

type SteerMessage struct {
	SteerID    string     `json:"steer_id"`
	Sequence   uint64     `json:"sequence"`
	Descriptor Descriptor `json:"descriptor"`
	CreatedAt  string     `json:"created_at"`
}

type AbortResult struct {
	Dropped []QueuedTurn `json:"dropped"`
}

type StatusResult struct {
	QueueDepth   int         `json:"queue_depth"`
	ActiveTurnID string      `json:"active_turn_id"`
	Active       *ActiveTurn `json:"active,omitempty"`
	LastSequence uint64      `json:"last_sequence"`
	Deadline     string      `json:"deadline,omitempty"`
}
