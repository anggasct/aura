package appchannel

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ActivityFrameChildUpdated       = "activity.child.updated"
	ActivityFrameCenterSnapshot     = "activity.center.snapshot"
	ActivityFrameCenterMessage      = "activity.center.message"
	ActivityFrameStaffClarification = "activity.staff.clarification"
	ActivityFrameBroadcastDelivered = "broadcast.delivered"
	TeamFrameGroupUpdated           = "team.group.updated"

	defaultActivityCoalesceWindow = 250 * time.Millisecond
)

type ActivityWorktreeSummary struct {
	Branch       string `json:"branch"`
	CommitsAhead int    `json:"commits_ahead"`
	Dirty        bool   `json:"dirty"`
	HarvestState string `json:"harvest_state"`
}

type ActivityChildUpdatedPayload struct {
	ChildID         string                   `json:"child_id"`
	ChildSessionID  string                   `json:"child_session_id,omitempty"`
	ParentSessionID string                   `json:"parent_session_id,omitempty"`
	ParentTurnID    string                   `json:"parent_turn_id,omitempty"`
	Kind            string                   `json:"kind"`
	AgentID         string                   `json:"agent_id,omitempty"`
	Name            string                   `json:"name,omitempty"`
	TaskSummary     string                   `json:"task_summary,omitempty"`
	State           string                   `json:"state"`
	Background      bool                     `json:"background"`
	FocusTool       string                   `json:"focus_tool,omitempty"`
	TokensUsed      int64                    `json:"tokens_used"`
	BudgetTokens    int64                    `json:"budget_tokens,omitempty"`
	CostMicros      int64                    `json:"cost_micros"`
	Tainted         bool                     `json:"tainted"`
	ErrorCode       string                   `json:"error_code,omitempty"`
	ErrorMessage    string                   `json:"error_message,omitempty"`
	FailedTool      string                   `json:"failed_tool,omitempty"`
	WorktreeSummary *ActivityWorktreeSummary `json:"worktree_summary,omitempty"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

type ActivityCenterSnapshotPayload struct {
	RunID           string                  `json:"run_id"`
	ParentSessionID string                  `json:"parent_session_id,omitempty"`
	Title           string                  `json:"title,omitempty"`
	State           cc.RunState             `json:"state"`
	Focus           string                  `json:"focus,omitempty"`
	Tainted         bool                    `json:"tainted"`
	Steps           []cc.RunStep            `json:"steps"`
	Workers         []cc.WorkerSummary      `json:"workers"`
	Verification    *cc.VerificationVerdict `json:"verification,omitempty"`
	PendingAction   *cc.PendingAction       `json:"pending_action,omitempty"`
	LastSeq         int64                   `json:"last_seq"`
	TokensUsed      int64                   `json:"tokens_used"`
	CostMicros      int64                   `json:"cost_micros"`
	UpdatedAt       time.Time               `json:"updated_at"`
}

type ActivityCenterMessagePayload struct {
	RunID      string    `json:"run_id"`
	Seq        int64     `json:"seq"`
	Sender     string    `json:"sender"`
	SenderRole string    `json:"sender_role,omitempty"`
	Recipients []string  `json:"recipients,omitempty"`
	Body       string    `json:"body"`
	Tainted    bool      `json:"tainted"`
	CreatedAt  time.Time `json:"created_at"`
}

type ActivityStaffClarificationPayload struct {
	TokenID         string    `json:"token_id"`
	ChildID         string    `json:"child_id"`
	ParentSessionID string    `json:"parent_session_id,omitempty"`
	SpecialistID    string    `json:"specialist_id"`
	SpecialistName  string    `json:"specialist_name"`
	Question        string    `json:"question"`
	ContextSummary  string    `json:"context_summary,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
	State           string    `json:"state"`
}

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

func isImmediateChildState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted", "awaiting_clarification", "awaiting_approval":
		return true
	default:
		return false
	}
}

func (e *ActivityEmitter) PublishChildUpdated(ownerID string, payload *ActivityChildUpdatedPayload, immediate bool) {
	if e == nil || e.hub == nil || payload == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(payload.ChildID) == "" {
		return
	}
	cp := *payload
	key := "child:" + cp.ChildID
	e.publishCoalesced(ownerID, key, ActivityFrameChildUpdated, cp.ParentSessionID, cp.State, &cp, immediate || isImmediateChildState(cp.State))
}

func (e *ActivityEmitter) PublishCenterSnapshot(ownerID string, payload *ActivityCenterSnapshotPayload, immediate bool) {
	if e == nil || e.hub == nil || payload == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(payload.RunID) == "" {
		return
	}
	cp := *payload
	key := "center:" + cp.RunID
	urgent := immediate ||
		cp.State.IsTerminal() ||
		cp.State == cc.RunStateAwaitingClarification ||
		cp.State == cc.RunStateAwaitingApproval ||
		cp.PendingAction != nil
	e.publishCoalesced(ownerID, key, ActivityFrameCenterSnapshot, cp.ParentSessionID, string(cp.State), &cp, urgent)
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

func (e *ActivityEmitter) PublishCenterMessage(ownerID string, payload *ActivityCenterMessagePayload) {
	if e == nil || e.hub == nil || payload == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(payload.RunID) == "" {
		return
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return
	}
	e.publishNow(ownerID, ActivityFrameCenterMessage, "", payload)
}

func (e *ActivityEmitter) PublishStaffClarification(ownerID string, payload *ActivityStaffClarificationPayload) {
	if e == nil || e.hub == nil || payload == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(payload.TokenID) == "" {
		return
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return
	}
	e.publishNow(ownerID, ActivityFrameStaffClarification, payload.ParentSessionID, payload)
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
