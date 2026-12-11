package runtimeengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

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
	first := matching[0]
	last := matching[len(matching)-1]
	promotedReq := first.req
	promotedReq.TurnID = "steer-turn-" + first.steerID
	promotedReq.IdempotencyKey = ""
	if len(last.req.ReplyContext) > 0 {
		promotedReq.ReplyContext = append(json.RawMessage(nil), last.req.ReplyContext...)
	}
	promotedReq.Parts = nil
	for i := range matching {
		promotedReq.Parts = append(promotedReq.Parts, matching[i].req.Parts...)
		if matching[i].req.InputTainted {
			promotedReq.InputTainted = true
			if promotedReq.InputTaintSource == "" {
				promotedReq.InputTaintSource = matching[i].req.InputTaintSource
			}
		}
	}
	accepted, err := acceptedEvent(&promotedReq, 0)
	if err != nil {
		return
	}
	if err := sq.lock(func() error {
		seq, seqErr := e.nextSequence(ctx, sessionID)
		if seqErr != nil {
			return seqErr
		}
		accepted.Sequence = seq
		return e.events.Append(ctx, &accepted)
	}); err != nil {
		return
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
	e.mu.Lock()
	if !e.shutdown {
		e.pending++
		sq.queue = append([]*turnState{t}, sq.queue...)
		e.turns[promotedReq.TurnID] = t
	}
	e.mu.Unlock()
}
