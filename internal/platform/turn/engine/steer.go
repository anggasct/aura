package runtimeengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
)

type claimResult struct {
	accepted        turn.Event
	originalTurnID  string
	replay          bool
	granted         bool
	steered         bool
	steerID         string
	targetTurnID    string
	interruptTurnID string
	cancelledQueued []runtimesessions.CancelledTurn
}

func newSteerID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("steer-%d", time.Now().UTC().UnixNano())
	}
	return "steer-" + hex.EncodeToString(buf[:])
}

func (c *Config) effectiveDeliveryMode() turn.DeliveryMode {
	return turn.ResolveDeliveryMode(turn.DeliveryModeDefault, c.DeliveryMode)
}

func (c *Config) effectiveMaxPendingSteers() int {
	if c.MaxPendingSteers <= 0 {
		return turn.DefaultMaxPendingSteers
	}
	return c.MaxPendingSteers
}

func (e *Engine) publishLiveEvent(ev *turn.Event) {
	if ev == nil {
		return
	}
	if pub, ok := e.deps.LiveEvents.(interface{ Publish(*turn.Event) }); ok && pub != nil {
		pub.Publish(ev)
		return
	}
	e.relay(ev)
}

func (e *Engine) steerSourceFor(req *turn.TurnRequest) turn.SteerSource {
	if req == nil || !req.Origin.InteractiveSteerable() || turn.IsReservedSessionID(req.SessionID) {
		return nil
	}
	if e.sessionStore != nil {
		return &durableSteerSource{store: e.sessionStore}
	}
	return &inMemorySteerSource{engine: e}
}

type durableSteerSource struct {
	store SessionStore
}

func (d *durableSteerSource) ConsumePending(ctx context.Context, sessionID, turnID string, step, limit int) ([]turn.SteerInput, error) {
	rows, err := d.store.ConsumePendingSteers(ctx, sessionID, turnID, step, limit)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]turn.SteerInput, len(rows))
	for i := range rows {
		out[i] = rows[i].ToSteerInput()
	}
	return out, nil
}

type inMemorySteerReplay struct {
	steerID        string
	targetTurnID   string
	event          turn.Event
	promotedTurnID string
}

func inMemorySteerIdemKey(origin turn.Origin, key string) string {
	return string(origin) + "\x00" + key
}

type inMemorySteerRecord struct {
	steerID      string
	targetTurnID string
	sequence     uint64
	req          turn.TurnRequest
	createdAt    time.Time
}

type inMemorySteerSource struct {
	engine *Engine
}

func (m *inMemorySteerSource) ConsumePending(_ context.Context, sessionID, turnID string, _, limit int) ([]turn.SteerInput, error) {
	m.engine.mu.Lock()
	sq := m.engine.sessions[sessionID]
	if sq == nil || len(sq.pendingSteers) == 0 {
		m.engine.mu.Unlock()
		return nil, nil
	}
	if limit <= 0 {
		limit = turn.DefaultMaxPendingSteers
	}
	var taken []inMemorySteerRecord
	var rest []inMemorySteerRecord
	for i := range sq.pendingSteers {
		rec := sq.pendingSteers[i]
		if rec.targetTurnID == turnID && len(taken) < limit {
			taken = append(taken, rec)
			continue
		}
		rest = append(rest, rec)
	}
	sq.pendingSteers = rest
	m.engine.mu.Unlock()
	if len(taken) == 0 {
		return nil, nil
	}
	out := make([]turn.SteerInput, len(taken))
	for i := range taken {
		out[i] = turn.SteerInput{
			SteerID:          taken[i].steerID,
			Sequence:         taken[i].sequence,
			PrincipalID:      taken[i].req.PrincipalID,
			PrincipalClass:   taken[i].req.PrincipalClass,
			Origin:           taken[i].req.Origin,
			Parts:            taken[i].req.Parts,
			InputTainted:     taken[i].req.InputTainted,
			InputTaintSource: taken[i].req.InputTaintSource,
			CreatedAt:        taken[i].createdAt,
		}
	}
	return out, nil
}

func (e *Engine) SetInMemoryDeliveryMode(sessionID string, mode turn.DeliveryMode) {
	e.mu.Lock()
	sq := e.sessions[sessionID]
	if sq == nil {
		sq = &sessionQueue{}
		e.sessions[sessionID] = sq
	}
	sq.deliveryMode = mode
	e.mu.Unlock()
}

func (e *Engine) notifyInterruptedQueued(cancelled []runtimesessions.CancelledTurn) {
	for i := range cancelled {
		ev := cancelled[i].Event
		e.mu.Lock()
		t := e.turns[cancelled[i].TurnID]
		if t != nil {
			delete(e.staged, t.turnID)
			delete(e.granted, t.turnID)
			if t.holdsPending {
				t.holdsPending = false
				e.pending--
			}
			delete(e.turns, t.turnID)
		}
		e.mu.Unlock()
		if t != nil {
			if t.cancel != nil {
				t.cancel()
			}
			e.broadcast(t, &t.accepted)
			e.broadcast(t, &ev)
			e.closeSubscribers(t)
			close(t.done)
		}
		e.publishLiveEvent(&ev)
	}
}

func (e *Engine) releasePendingSteersInMemory(ctx context.Context, sessionID, turnID string, cancelled bool) {
	e.mu.Lock()
	sq := e.sessions[sessionID]
	if sq == nil || len(sq.pendingSteers) == 0 {
		e.mu.Unlock()
		return
	}
	var matching []inMemorySteerRecord
	var remaining []inMemorySteerRecord
	for i := range sq.pendingSteers {
		if sq.pendingSteers[i].targetTurnID == turnID {
			matching = append(matching, sq.pendingSteers[i])
		} else {
			remaining = append(remaining, sq.pendingSteers[i])
		}
	}
	sq.pendingSteers = remaining
	e.mu.Unlock()
	if cancelled || len(matching) == 0 {
		return
	}
	type groupKey struct {
		principalID    string
		principalClass principal.Class
		origin         turn.Origin
		agentID        string
	}
	keyOf := func(req *turn.TurnRequest) groupKey {
		return groupKey{
			principalID:    req.PrincipalID,
			principalClass: req.PrincipalClass,
			origin:         req.Origin,
			agentID:        e.agentID(req),
		}
	}
	var promoted []*turnState
	type idemUpdate struct {
		key            string
		promotedTurnID string
	}
	var idemUpdates []idemUpdate
	for start := 0; start < len(matching); {
		gk := keyOf(&matching[start].req)
		end := start + 1
		for end < len(matching) && keyOf(&matching[end].req) == gk {
			end++
		}
		group := matching[start:end]
		start = end

		first := group[0]
		last := group[len(group)-1]
		promotedReq := first.req
		promotedReq.TurnID = "steer-turn-" + first.steerID
		promotedReq.IdempotencyKey = ""
		if len(last.req.ReplyContext) > 0 {
			promotedReq.ReplyContext = append(json.RawMessage(nil), last.req.ReplyContext...)
		}
		promotedReq.Parts = nil
		for i := range group {
			promotedReq.Parts = append(promotedReq.Parts, group[i].req.Parts...)
			if group[i].req.InputTainted {
				promotedReq.InputTainted = true
				if promotedReq.InputTaintSource == "" {
					promotedReq.InputTaintSource = group[i].req.InputTaintSource
				}
			}
			if group[i].req.UntrustedContext != nil && promotedReq.UntrustedContext == nil {
				copied := *group[i].req.UntrustedContext
				promotedReq.UntrustedContext = &copied
			}
			if group[i].req.RequireRecall {
				promotedReq.RequireRecall = true
			}
			if group[i].req.TraceParent != "" {
				promotedReq.TraceParent = group[i].req.TraceParent
			}
			if group[i].req.IdempotencyKey != "" {
				idemUpdates = append(idemUpdates, idemUpdate{
					key:            inMemorySteerIdemKey(group[i].req.Origin, group[i].req.IdempotencyKey),
					promotedTurnID: promotedReq.TurnID,
				})
			}
		}
		accepted, err := acceptedEvent(&promotedReq, 0)
		if err != nil {
			continue
		}
		if err := sq.lock(func() error {
			seq, seqErr := e.nextSequence(ctx, sessionID)
			if seqErr != nil {
				return seqErr
			}
			accepted.Sequence = seq
			return e.events.Append(ctx, &accepted)
		}); err != nil {
			continue
		}
		turnCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		t := &turnState{
			req:      promotedReq,
			turnID:   promotedReq.TurnID,
			accepted: accepted,
			subs:     map[*subscriber]struct{}{},
			cancel:   cancel,
			done:     make(chan struct{}),
		}
		t.start = func() { e.runTurn(turnCtx, t) }
		promoted = append(promoted, t)
	}
	if len(promoted) == 0 {
		return
	}
	e.mu.Lock()
	if !e.shutdown {
		for _, u := range idemUpdates {
			if rec := sq.steerByIdemKey[u.key]; rec != nil {
				rec.promotedTurnID = u.promotedTurnID
			}
		}
		e.pending += len(promoted)
		sq.queue = append(promoted, sq.queue...)
		for _, t := range promoted {
			e.turns[t.turnID] = t
		}
	}
	e.mu.Unlock()
	for _, t := range promoted {
		e.publishLiveEvent(&t.accepted)
	}
}

func (e *Engine) cancelDurableFallback(ctx context.Context, sessionID, turnID string, durableRT durable.Runtime, sessionStore SessionStore) (bool, error) {
	noCancel := context.WithoutCancel(ctx)
	status, sErr := sessionStore.Status(noCancel, sessionID)
	if sErr != nil || status.Active == nil || status.Active.Descriptor.TurnID != turnID {
		return false, nil
	}
	if events, evErr := e.dedupe.ListTurnEvents(noCancel, sessionID, turnID); evErr == nil && hasTerminalKind(events) {
		return false, nil
	}
	runStatus, stErr := durableRT.Status(noCancel, durable.RunRef{Key: turnID})
	switch {
	case stErr == nil:
		if runStatus.State != durable.RunRunning {
			return false, nil
		}
		if err := durableRT.Cancel(noCancel, durable.RunRef{Key: turnID}); err != nil {
			return false, nil
		}
		e.logger.DebugContext(ctx, "cancelling durable turn by ref", "session_id", sessionID, "turn_id", turnID)
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.advanceSession(noCancel, sessionID)
		}()
		return true, nil
	case errors.Is(stErr, durable.ErrUnknownRun):
		e.mu.Lock()
		if _, knownNow := e.turns[turnID]; knownNow {
			e.mu.Unlock()
			return e.CancelTurn(ctx, sessionID, turnID)
		}
		if e.pendingCancels == nil {
			e.pendingCancels = map[string]struct{}{}
		}
		e.pendingCancels[turnID] = struct{}{}
		e.mu.Unlock()
		defer func() {
			e.mu.Lock()
			delete(e.pendingCancels, turnID)
			e.mu.Unlock()
		}()
		if events, evErr := e.dedupe.ListTurnEvents(noCancel, sessionID, turnID); evErr == nil && hasTerminalKind(events) {
			return false, nil
		}
		activeReq := turnRequestFromDescriptor(&status.Active.Descriptor)
		cancelled := &turn.Event{
			ID:            turnID + "-cancel",
			SessionID:     sessionID,
			TurnID:        turnID,
			Author:        activeReq.PrincipalID,
			Kind:          turn.EventKindTurnCancelled,
			SchemaVersion: 1,
			Payload:       cancelledPayload("turn cancelled", e.agentID(activeReq)),
			CreatedAt:     e.clock().UTC(),
		}
		if seq, _, uErr := e.events.UpsertEvent(noCancel, cancelled); uErr == nil {
			cancelled.Sequence = seq
			e.publishLiveEvent(cancelled)
		}
		if _, rErr := sessionStore.Release(noCancel, sessionID, turnID, runtimesessions.ReleaseOptions{CancelSteers: true}); rErr != nil {
			e.logger.ErrorContext(ctx, "runtime failed to release unstarted cancelled turn", "error", rErr, "turn_id", turnID)
		}
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.advanceSession(noCancel, sessionID)
		}()
		return true, nil
	default:
		return false, nil
	}
}
