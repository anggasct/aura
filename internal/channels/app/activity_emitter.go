package appchannel

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ActivityFrameBroadcastDelivered = "broadcast.delivered"
	TeamFrameGroupUpdated           = "team.group.updated"

	defaultActivityCoalesceWindow = 250 * time.Millisecond
)

type BroadcastDeliveredPayload struct {
	ID               string    `json:"id"`
	Producer         string    `json:"producer"`
	Priority         string    `json:"priority"`
	DestinationAlias string    `json:"destination_alias"`
	OriginKey        string    `json:"origin_key,omitempty"`
	Text             string    `json:"text"`
	Tainted          bool      `json:"tainted,omitempty"`
	DeliveredAt      time.Time `json:"delivered_at"`
}

type coalescedActivityEntry struct {
	ownerID   string
	frameType string
	sessionID string
	payload   any
	timer     *time.Timer
	seq       uint64
}

type ActivityEmitter struct {
	hub    *turn.SessionHub
	window time.Duration

	mu         sync.Mutex
	closed     bool
	nextSeq    uint64
	lastStates map[string]string
	pending    map[string]*coalescedActivityEntry
}

func NewActivityEmitter(hub *turn.SessionHub, coalesceWindow time.Duration) *ActivityEmitter {
	if coalesceWindow <= 0 {
		coalesceWindow = defaultActivityCoalesceWindow
	}
	return &ActivityEmitter{
		hub:        hub,
		window:     coalesceWindow,
		lastStates: map[string]string{},
		pending:    map[string]*coalescedActivityEntry{},
	}
}

func isSettledTeamGroupState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "done", "partial", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func (e *ActivityEmitter) PublishTeamGroupUpdated(ownerID string, payload *TeamGroup, immediate bool) {
	if e == nil || e.hub == nil || payload == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(payload.ID) == "" {
		return
	}
	cp := *payload
	key := "team:" + cp.ID
	urgent := immediate || cp.NeedsYou || isSettledTeamGroupState(cp.State)
	e.publishCoalesced(ownerID, key, TeamFrameGroupUpdated, cp.SessionID, cp.State, &cp, urgent)
}

func isTerminalActivityState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted", "done", "partial":
		return true
	default:
		return false
	}
}

func (e *ActivityEmitter) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	for k, entry := range e.pending {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(e.pending, k)
	}
	e.mu.Unlock()
}

func (e *ActivityEmitter) publishCoalesced(ownerID, key, frameType, sessionID, state string, payload any, immediate bool) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	prevState, seen := e.lastStates[key]
	if !seen || prevState != state {
		immediate = true
	}
	if isTerminalActivityState(state) {
		delete(e.lastStates, key)
	} else {
		e.lastStates[key] = state
	}

	if immediate {
		if existing, ok := e.pending[key]; ok {
			if existing.timer != nil {
				existing.timer.Stop()
			}
			delete(e.pending, key)
		}
		e.mu.Unlock()
		e.publishNow(ownerID, frameType, sessionID, payload)
		return
	}

	e.nextSeq++
	seq := e.nextSeq
	if existing, ok := e.pending[key]; ok {
		existing.ownerID = ownerID
		existing.frameType = frameType
		existing.sessionID = sessionID
		existing.payload = payload
		existing.seq = seq
		e.mu.Unlock()
		return
	}

	entry := &coalescedActivityEntry{
		ownerID:   ownerID,
		frameType: frameType,
		sessionID: sessionID,
		payload:   payload,
		seq:       seq,
	}
	entry.timer = time.AfterFunc(e.window, func() {
		e.flushKey(key, entry)
	})
	e.pending[key] = entry
	e.mu.Unlock()
}

func (e *ActivityEmitter) flushKey(key string, target *coalescedActivityEntry) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	current, ok := e.pending[key]
	if !ok || current != target {
		e.mu.Unlock()
		return
	}
	delete(e.pending, key)
	ownerID := current.ownerID
	frameType := current.frameType
	sessionID := current.sessionID
	payload := current.payload
	e.mu.Unlock()

	e.publishNow(ownerID, frameType, sessionID, payload)
}

func (e *ActivityEmitter) publishNow(ownerID, frameType, sessionID string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	e.hub.Publish(ownerID, &turn.HubFrame{
		Stream:    turn.HubStreamActivity,
		Type:      frameType,
		SessionID: sessionID,
		Payload:   raw,
	})
}
