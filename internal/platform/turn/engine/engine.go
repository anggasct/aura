package runtimeengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type Deps struct {
	Events                 EventStore
	Dedupe                 DedupeStore
	Executor               TurnExecutor
	TaintReader            turnstore.TaintReader
	Logger                 *slog.Logger
	Config                 Config
	DefaultAgentID         string
	Personas               turn.Personas
	ProviderDisplayName    func(agentID string) string
	RepliesToRequester     func(toolName string) bool
	Skills                 SkillRenderer
	Durable                *DurableConfig
	PostTurnHook           func(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error
	PostTurnOutcomeHook    func(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, events []turn.Event) error
	OnTurnCancel           func(ctx context.Context, req *turn.TurnRequest)
	CountTurn              func(ctx context.Context, req *turn.TurnRequest)
	LiveEvents             LiveEventSource
	Channels               []runtimechannelhost.ChannelPort
	SpeechReplySynthesizer SpeechReplySynthesizer
	HaltGate               halt.Gate
	BotSpendExceeded       func(ctx context.Context, agentID, principalID string, limitMicros int64) (replyText string, handled bool)
	// OwnerHeard is told about every message the owner sends on a channel.
	OwnerHeard func(ctx context.Context)
}

type SpeechReplyRequest struct {
	SessionID      string
	Channel        string
	AgentID        string
	PrincipalID    string
	PrincipalClass string
	TurnID         string
	InboundVoice   bool
	Text           string
}

type SpeechReplySynthesizer interface {
	MaybeSynthesizeReply(ctx context.Context, req *SpeechReplyRequest) (*runtimechannelhost.AudioAttachment, error)
}

type LiveEventSource interface {
	Subscribe(handler func(*turn.Event)) error
}

const HandlerName = "turn"

type DurableConfig struct {
	Sessions      SessionStore
	Runtime       durable.Runtime
	ApprovalCards durable.ApprovalCardStore
	PendingWaits  durable.PendingWaitSource
	Clock         func() time.Time
}

type TurnExecutor interface {
	Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]
}

type Engine struct {
	cfg            Config
	deps           Deps
	events         EventStore
	dedupe         DedupeStore
	executor       TurnExecutor
	taintReader    turnstore.TaintReader
	logger         *slog.Logger
	sessionStore   SessionStore
	durableRuntime durable.Runtime
	approvalCards  durable.ApprovalCardStore
	pendingWaits   durable.PendingWaitSource
	clock          func() time.Time
	adapters       []runtimechannelhost.ChannelPort
	delivered      map[string]time.Time
	statusPoll     time.Duration
	haltGate       halt.Gate

	mu             sync.Mutex
	sessions       map[string]*sessionQueue
	turns          map[string]*turnState
	staged         map[string]*turnState
	granted        map[string]struct{}
	admitting      map[string]string
	pendingCancels map[string]struct{}
	sesKeys        map[string]struct{}
	pending        int
	active         int
	shutdown       bool
	wg             sync.WaitGroup
}

type EventStore interface {
	Append(ctx context.Context, e *turn.Event) error
	AppendSequenced(ctx context.Context, sessionID string, e *turn.Event) (uint64, error)
	UpsertEvent(ctx context.Context, e *turn.Event) (uint64, bool, error)
	LastSequence(ctx context.Context, sessionID string) (uint64, error)
}

type DedupeStore interface {
	Accept(ctx context.Context, source, externalID string, expiresAt time.Time, accepted *turn.Event) (originalTurnID string, created bool, err error)
	ListTurnEvents(ctx context.Context, sessionID, turnID string) ([]turn.Event, error)
}

func New(deps *Deps) (*Engine, error) {
	if deps == nil {
		return nil, invalidArgument("engine deps must not be nil")
	}
	d := *deps
	if d.Events == nil {
		return nil, invalidArgument("event store must not be nil")
	}
	if d.Dedupe == nil {
		return nil, invalidArgument("dedupe store must not be nil")
	}
	if d.Executor == nil {
		return nil, invalidArgument("executor must not be nil")
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if err := d.Config.Validate(); err != nil {
		return nil, invalidArgument(err.Error())
	}
	if err := validateDurable(d.Durable); err != nil {
		return nil, err
	}
	engine := &Engine{
		cfg:            d.Config,
		deps:           d,
		events:         d.Events,
		dedupe:         d.Dedupe,
		executor:       d.Executor,
		taintReader:    d.TaintReader,
		logger:         d.Logger,
		statusPoll:     durableStatusPoll,
		sessions:       make(map[string]*sessionQueue),
		turns:          make(map[string]*turnState),
		staged:         make(map[string]*turnState),
		granted:        make(map[string]struct{}),
		pendingCancels: make(map[string]struct{}),
		sesKeys:        make(map[string]struct{}),
		adapters:       slices.Clone(d.Channels),
		delivered:      make(map[string]time.Time),
		haltGate:       d.HaltGate,
	}
	if engine.taintReader == nil {
		if tr, ok := d.Events.(turnstore.TaintReader); ok {
			engine.taintReader = tr
		}
	}
	if d.Durable != nil {
		engine.sessionStore = d.Durable.Sessions
		engine.durableRuntime = d.Durable.Runtime
		engine.approvalCards = d.Durable.ApprovalCards
		engine.pendingWaits = d.Durable.PendingWaits
		engine.clock = d.Durable.Clock
	}
	if engine.clock == nil {
		engine.clock = time.Now
	}
	if registrar, ok := engine.durableRuntime.(durable.HandlerRegistrar); ok {
		registrar.RegisterHandler(HandlerName, engine.serveTurn)
	}
	if d.LiveEvents != nil {
		if err := d.LiveEvents.Subscribe(engine.relay); err != nil {
			return nil, err
		}
	}
	return engine, nil
}

func validateDurable(durableConfig *DurableConfig) error {
	if durableConfig == nil {
		return nil
	}
	var problems []error
	if durableConfig.Sessions == nil {
		problems = append(problems, invalidArgument("durable turns need a session store"))
	}
	if durableConfig.Runtime == nil {
		problems = append(problems, invalidArgument("durable turns need a durable runtime"))
	}
	return errors.Join(problems...)
}

type sessionQueue struct {
	mu             sync.Mutex
	active         bool
	queue          []*turnState
	deliveryMode   turn.DeliveryMode
	pendingSteers  []inMemorySteerRecord
	steerByIdemKey map[string]*inMemorySteerReplay
}

type turnState struct {
	req          turn.TurnRequest
	turnID       string
	accepted     turn.Event
	subs         map[*subscriber]struct{}
	cancel       context.CancelFunc
	start        func()
	done         chan struct{}
	detach       chan struct{}
	wake         chan struct{}
	detachOnce   sync.Once
	running      bool
	holdsPending bool
	attached     bool
	parkCount    int
	parked       bool
}

func (t *turnState) requestDetach() {
	if t.detach != nil {
		t.detachOnce.Do(func() { close(t.detach) })
	}
}

func (t *turnState) isDetached() bool {
	if t.detach == nil {
		return false
	}
	select {
	case <-t.detach:
		return true
	default:
		return false
	}
}

type subscriber struct {
	events  chan turn.Event
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	closed  bool
	gapped  bool
	lastSeq uint64
}

func (s *subscriber) trackLocked(ev *turn.Event) bool {
	if ev == nil {
		return false
	}
	if ev.Sequence != 0 {
		if ev.Sequence <= s.lastSeq {
			return false
		}
		s.lastSeq = ev.Sequence
	}
	return true
}

const subscriberBufferSize = 64

func newSubscriber() *subscriber {
	return &subscriber{
		events: make(chan turn.Event, subscriberBufferSize),
		done:   make(chan struct{}),
	}
}

func (s *subscriber) stop() {
	s.once.Do(func() { close(s.done) })
}

func (s *subscriber) send(ev *turn.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.trackLocked(ev) {
		return
	}
	select {
	case s.events <- *ev:
		return
	case <-s.done:
		return
	default:
	}
	if ev.Kind == turn.EventKindModelDelta {
		return
	}
	if !s.makeRoomLocked() {
		s.closed = true
		s.gapped = true
		close(s.events)
		return
	}
	s.events <- *ev
}

func (s *subscriber) makeRoomLocked() bool {
	queued := make([]turn.Event, 0, len(s.events))
	removedDelta := false
	for {
		select {
		case queuedEvent := <-s.events:
			if !removedDelta && queuedEvent.Kind == turn.EventKindModelDelta {
				removedDelta = true
				continue
			}
			queued = append(queued, queuedEvent)
		default:
			for i := range queued {
				s.events <- queued[i]
			}
			return removedDelta || len(s.events) < cap(s.events)
		}
	}
}

func (s *subscriber) sendContext(ctx context.Context, ev *turn.Event) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.trackLocked(ev) {
		return false
	}
	select {
	case s.events <- *ev:
		return true
	case <-s.done:
		return false
	case <-ctx.Done():
		return false
	}
}

func (s *subscriber) closeEvents() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.events)
}

func (s *subscriber) wasGapped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gapped
}

var _ turn.AgentRuntime = (*Engine)(nil)

func (e *Engine) Run(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		copyReq := *req
		e.heardThroughRun(ctx, &copyReq)
		sub, err := e.submit(ctx, &copyReq)
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		defer sub.stop()

		var lastSequence uint64
		for {
			select {
			case <-ctx.Done():
				e.cancelTurn(copyReq.TurnID)
				e.drainUntilTerminal(ctx, &copyReq, sub, lastSequence, yield)
				return
			case ev, ok := <-sub.events:
				if !ok {
					if sub.wasGapped() {
						e.replayAfterGap(ctx, &copyReq, lastSequence, yield)
					}
					return
				}
				if ev.Sequence != 0 {
					lastSequence = ev.Sequence
				}
				if !yield(ev, nil) {
					return
				}
				if isTerminalKind(ev.Kind) {
					return
				}
			}
		}
	}
}

func (e *Engine) drainUntilTerminal(ctx context.Context, req *turn.TurnRequest, sub *subscriber, lastSequence uint64, yield func(turn.Event, error) bool) {
	for ev := range sub.events {
		if ev.Sequence != 0 {
			lastSequence = ev.Sequence
		}
		if !yield(ev, nil) {
			return
		}
		if isTerminalKind(ev.Kind) {
			return
		}
	}
	if sub.wasGapped() {
		e.replayAfterGap(ctx, req, lastSequence, yield)
	}
}

func (e *Engine) replayAfterGap(ctx context.Context, req *turn.TurnRequest, afterSequence uint64, yield func(turn.Event, error) bool) {
	e.mu.Lock()
	t, live := e.turns[req.TurnID]
	e.mu.Unlock()
	if live {
		<-t.done
	}

	events, err := e.dedupe.ListTurnEvents(context.WithoutCancel(ctx), req.SessionID, req.TurnID)
	if err != nil {
		yield(turn.Event{Kind: turn.EventKindTurnFailed, Payload: failedPayload(turn.ErrorCodeRuntimeInternal, "failed to replay the live turn", err, "")}, nil)
		return
	}
	for i := range events {
		if events[i].Sequence <= afterSequence {
			continue
		}
		if !yield(events[i], nil) {
			return
		}
		if isTerminalKind(events[i].Kind) {
			return
		}
	}
}

func isTerminalKind(kind string) bool {
	switch kind {
	case turn.EventKindTurnCompleted, turn.EventKindTurnFailed, turn.EventKindTurnCancelled:
		return true
	}
	return false
}

func (e *Engine) claim(ctx context.Context, req *turn.TurnRequest, sub *subscriber) (claimResult, error) {
	if req == nil {
		return claimResult{}, invalidArgument("turn request must not be nil")
	}
	if req.SessionID == "" {
		return claimResult{}, invalidArgument("session id must not be empty")
	}
	if req.Origin == "" {
		return claimResult{}, invalidArgument("origin must not be empty")
	}
	if e.haltGate != nil {
		if err := halt.Check(ctx, e.haltGate, principal.OwnerID); err != nil {
			return claimResult{}, err
		}
	}
	if req.TurnID == "" {
		req.TurnID = NewTurnID()
	}
	if err := e.stampPersonaContext(ctx, req); err != nil {
		return claimResult{}, err
	}

	e.mu.Lock()
	if e.shutdown {
		e.mu.Unlock()
		return claimResult{}, codedError(turn.ErrorCodeRuntimeOverloaded, "runtime is shutting down", nil)
	}
	if e.sessionStore != nil {
		e.pending++
		e.mu.Unlock()
		return e.claimDurable(ctx, req)
	}
	sq := e.sessions[req.SessionID]
	if sq == nil {
		sq = &sessionQueue{}
		e.sessions[req.SessionID] = sq
	}
	if req.IdempotencyKey != "" && sq.steerByIdemKey != nil {
		if prev, ok := sq.steerByIdemKey[inMemorySteerIdemKey(req.Origin, req.IdempotencyKey)]; ok {
			if prev.promotedTurnID != "" {
				e.pending++
				e.mu.Unlock()
				return claimResult{originalTurnID: prev.promotedTurnID, replay: true}, nil
			}
			evCopy := prev.event
			steerID := prev.steerID
			targetTurnID := prev.targetTurnID
			e.mu.Unlock()
			return claimResult{
				accepted:     evCopy,
				replay:       true,
				steered:      true,
				steerID:      steerID,
				targetTurnID: targetTurnID,
			}, nil
		}
	}
	mode := turn.ResolveDeliveryMode(sq.deliveryMode, e.cfg.effectiveDeliveryMode())
	running := e.runningTurnLocked(req.SessionID)
	queuedCount := len(sq.queue)
	pendingSteerCount := len(sq.pendingSteers)
	reqDesc := turnDescriptorFromRequest(req)
	canInterruptActive := false
	droppableQueued := 0
	if mode == turn.DeliveryModeInterrupt && running != nil {
		activeDesc := turnDescriptorFromRequest(&running.req)
		if runtimesessions.CanInterrupt(&activeDesc, &reqDesc) {
			canInterruptActive = true
			for _, qt := range sq.queue {
				qDesc := turnDescriptorFromRequest(&qt.req)
				if runtimesessions.CanInterrupt(&qDesc, &reqDesc) {
					droppableQueued++
				}
			}
		}
	}
	if mode == turn.DeliveryModeSteer && running != nil && queuedCount == 0 {
		activeDesc := turnDescriptorFromRequest(&running.req)
		if runtimesessions.CanSteer(&activeDesc, &reqDesc) {
			if pendingSteerCount >= e.cfg.effectiveMaxPendingSteers() {
				e.mu.Unlock()
				return claimResult{}, codedError(turn.ErrorCodeRuntimeOverloaded, "pending turn queue is full", nil)
			}
			targetTurnID := running.turnID
			e.mu.Unlock()
			steerID := newSteerID()
			payload, pErr := turn.EncodeSteerPayload(&turn.SteerPayload{
				SteerID:        steerID,
				TargetTurnID:   targetTurnID,
				PrincipalID:    req.PrincipalID,
				Origin:         string(req.Origin),
				IdempotencyKey: req.IdempotencyKey,
				TextPreview:    turn.SteerTextPreview(req.Parts),
				PartCount:      len(req.Parts),
				InputTainted:   req.InputTainted,
			})
			if pErr != nil {
				return claimResult{}, invalidArgument("turn steered payload is not encodable")
			}
			now := time.Now().UTC()
			steeredEv := turn.Event{
				ID:            NewTurnID(),
				SessionID:     req.SessionID,
				TurnID:        targetTurnID,
				Author:        req.PrincipalID,
				Kind:          turn.EventKindTurnSteered,
				SchemaVersion: 1,
				Payload:       payload,
				CreatedAt:     now,
			}
			err := sq.lock(func() error {
				seq, seqErr := e.nextSequence(ctx, req.SessionID)
				if seqErr != nil {
					return seqErr
				}
				steeredEv.Sequence = seq
				return e.events.Append(ctx, &steeredEv)
			})
			if err != nil {
				return claimResult{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to persist steer event", err)
			}
			e.mu.Lock()
			sq.pendingSteers = append(sq.pendingSteers, inMemorySteerRecord{
				steerID:      steerID,
				targetTurnID: targetTurnID,
				sequence:     steeredEv.Sequence,
				req:          *req,
				createdAt:    now,
			})
			if req.IdempotencyKey != "" {
				if sq.steerByIdemKey == nil {
					sq.steerByIdemKey = map[string]*inMemorySteerReplay{}
				}
				sq.steerByIdemKey[inMemorySteerIdemKey(req.Origin, req.IdempotencyKey)] = &inMemorySteerReplay{
					steerID:      steerID,
					targetTurnID: targetTurnID,
					event:        steeredEv,
				}
			}
			e.mu.Unlock()
			e.publishLiveEvent(&steeredEv)
			return claimResult{
				accepted:     steeredEv,
				steered:      true,
				steerID:      steerID,
				targetTurnID: targetTurnID,
			}, nil
		}
	}
	if e.pending-droppableQueued >= e.cfg.MaxPendingTurns {
		e.mu.Unlock()
		return claimResult{}, codedError(turn.ErrorCodeRuntimeOverloaded, "pending turn queue is full", nil)
	}
	e.pending++
	e.mu.Unlock()

	accepted, err := acceptedEvent(req, 0)
	if err != nil {
		e.releasePending()
		return claimResult{}, err
	}
	var originalTurnID string
	var replay bool
	var queued bool
	var interruptTurnID string
	var droppedQueue []*turnState
	commitInterruptAndEnqueue := func() {
		if canInterruptActive && running != nil {
			interruptTurnID = running.turnID
			e.mu.Lock()
			var keepSteers []inMemorySteerRecord
			for i := range sq.pendingSteers {
				if sq.pendingSteers[i].targetTurnID != running.turnID {
					keepSteers = append(keepSteers, sq.pendingSteers[i])
				}
			}
			sq.pendingSteers = keepSteers
			var keepQueue []*turnState
			for _, qt := range sq.queue {
				qDesc := turnDescriptorFromRequest(&qt.req)
				if runtimesessions.CanInterrupt(&qDesc, &reqDesc) {
					droppedQueue = append(droppedQueue, qt)
				} else {
					keepQueue = append(keepQueue, qt)
				}
			}
			sq.queue = keepQueue
			e.mu.Unlock()
		}
		queued = e.enqueue(ctx, req, &accepted, sub)
	}
	if req.IdempotencyKey != "" {
		err = sq.lock(func() error {
			seq, seqErr := e.nextSequence(ctx, req.SessionID)
			if seqErr != nil {
				return seqErr
			}
			accepted.Sequence = seq
			var created bool
			originalTurnID, created, seqErr = e.dedupe.Accept(ctx, string(req.Origin), req.IdempotencyKey, time.Now().Add(dedupeWindow), &accepted)
			replay = !created
			if seqErr == nil && created {
				commitInterruptAndEnqueue()
			}
			return seqErr
		})
		if err != nil {
			e.releasePending()
			return claimResult{}, codedError(turn.ErrorCodeStorageUnavailable, "dedupe claim failed", err)
		}
	} else {
		err = sq.lock(func() error {
			seq, seqErr := e.nextSequence(ctx, req.SessionID)
			if seqErr != nil {
				return seqErr
			}
			accepted.Sequence = seq
			if appendErr := e.events.Append(ctx, &accepted); appendErr != nil {
				return appendErr
			}
			commitInterruptAndEnqueue()
			return nil
		})
		if err != nil {
			e.releasePending()
			return claimResult{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to persist the accepted turn", err)
		}
	}
	for _, qt := range droppedQueue {
		e.releasePending()
		e.wg.Add(1)
		go func(dropped *turnState) {
			defer e.wg.Done()
			e.terminateQueued(context.WithoutCancel(ctx), dropped)
		}(qt)
	}
	if !replay {
		e.publishLiveEvent(&accepted)
	}
	if queued {
		e.schedule(ctx)
	}
	return claimResult{
		accepted:        accepted,
		originalTurnID:  originalTurnID,
		replay:          replay,
		interruptTurnID: interruptTurnID,
	}, nil
}

func (e *Engine) enqueue(ctx context.Context, req *turn.TurnRequest, accepted *turn.Event, sub *subscriber) bool {
	subs := map[*subscriber]struct{}{}
	if sub != nil {
		subs[sub] = struct{}{}
	}
	turnCtx, cancel := context.WithCancel(ctx)
	t := &turnState{
		req:      *req,
		turnID:   req.TurnID,
		accepted: *accepted,
		subs:     subs,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	t.start = func() { e.runTurn(turnCtx, t) }
	e.mu.Lock()
	if e.shutdown {
		e.mu.Unlock()
		e.releasePending()
		go e.terminateQueued(context.WithoutCancel(ctx), t)
		return false
	}
	e.sessions[req.SessionID].queue = append(e.sessions[req.SessionID].queue, t)
	e.turns[req.TurnID] = t
	e.mu.Unlock()
	return true
}

func (e *Engine) submit(ctx context.Context, req *turn.TurnRequest) (*subscriber, error) {
	sub := newSubscriber()
	res, err := e.claim(ctx, req, sub)
	if err != nil {
		return nil, err
	}
	if res.steered {
		sub.send(&res.accepted)
		sub.closeEvents()
		return sub, nil
	}
	if res.replay {
		e.releasePending()
		go e.replay(ctx, turnRef{sessionID: req.SessionID, turnID: res.originalTurnID}, sub)
		return sub, nil
	}
	if len(res.cancelledQueued) > 0 {
		e.notifyInterruptedQueued(res.cancelledQueued)
	}
	if e.sessionStore != nil {
		e.stageDurable(ctx, &durableStaging{req: req, accepted: &res.accepted, sub: sub, granted: res.granted})
	}
	if res.interruptTurnID != "" {
		_, _ = e.CancelTurn(context.WithoutCancel(ctx), req.SessionID, res.interruptTurnID)
	}
	return sub, nil
}

const dedupeWindow = 24 * time.Hour

func (e *Engine) releasePending() {
	e.mu.Lock()
	e.pending--
	e.mu.Unlock()
}

func acceptedEvent(req *turn.TurnRequest, seq uint64) (turn.Event, error) {
	payload, err := turn.AcceptedPayload(string(req.Origin), req.PrincipalID, req.AgentID, req.Persona)
	if err != nil {
		return turn.Event{}, invalidArgument("turn accepted payload is not encodable")
	}
	return turn.Event{
		ID:            NewTurnID(),
		SessionID:     req.SessionID,
		Sequence:      seq,
		TurnID:        req.TurnID,
		Author:        req.PrincipalID,
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     time.Now().UTC(),
	}, nil
}

func (e *Engine) agentID(req *turn.TurnRequest) string {
	if req.AgentID != "" {
		return req.AgentID
	}
	return e.deps.DefaultAgentID
}

// takeOverRetiredTask hands a task that was open when its built-in persona was
// retired to General. It ends with its stored tools and text and gains no rights.
func (e *Engine) takeOverRetiredTask(req *turn.TurnRequest) {
	if e.deps.Personas == nil || req.Origin != turn.OriginChild || !agent.IsRetiredBuiltinID(req.AgentID) {
		return
	}
	if _, kept := e.deps.Personas.Fingerprint(req.AgentID); kept {
		return
	}
	if worker, ok := e.deps.Personas.Fingerprint(agent.GeneralID); ok {
		req.AgentID, req.Persona = agent.GeneralID, &worker
	}
}

func (e *Engine) stampPersona(req *turn.TurnRequest) error {
	return e.stampPersonaContext(context.Background(), req)
}

func (e *Engine) stampPersonaContext(ctx context.Context, req *turn.TurnRequest) error {
	req.AgentID = e.agentID(req)
	e.takeOverRetiredTask(req)
	if req.AgentID == agent.GeneralID && req.Origin != turn.OriginChild {
		return codedError(turn.ErrorCodePersonaNotFound, "General is the built-in worker and cannot be chatted with", nil)
	}
	if e.deps.Personas == nil || req.AgentID == "" || req.Persona != nil {
		return nil
	}
	if req.PrincipalClass != "" && req.PrincipalClass != principal.ClassOwner {
		if vp, ok := e.deps.Personas.(turn.VersionedPersonas); ok {
			res, found, err := vp.ResolveBotTurn(ctx, req.AgentID, req.PrincipalClass, req.BotVersionID)
			if err != nil {
				return err
			}
			if found {
				if req.BotVersionID == "" {
					req.BotVersionID = res.VersionID
				}
				fp := res.Fingerprint
				req.Persona = &fp
				if req.WebOnly {
					req.Knowledge = nil
					req.KnowledgeContextMode = ""
					req.ToolRestriction = turn.WebOnlyRestriction()
					return nil
				}
				req.Knowledge = res.Knowledge
				req.KnowledgeContextMode = res.ContextMode
				return nil
			}
		}
	}
	fingerprint, ok := e.deps.Personas.Fingerprint(req.AgentID)
	if !ok {
		return codedError(turn.ErrorCodePersonaNotFound, fmt.Sprintf("persona %q is not registered", req.AgentID), nil)
	}
	req.Persona = &fingerprint
	if req.WebOnly {
		req.Knowledge = nil
		req.KnowledgeContextMode = ""
		req.ToolRestriction = turn.WebOnlyRestriction()
		return nil
	}
	req.Knowledge = e.deps.Personas.Knowledge(req.AgentID, req.PrincipalClass)
	req.KnowledgeContextMode = e.deps.Personas.KnowledgeContextMode(req.AgentID)
	return nil
}

func (e *Engine) nextSequence(ctx context.Context, sessionID string) (uint64, error) {
	last, err := e.events.LastSequence(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	return last + 1, nil
}

func (e *Engine) sessionQueue(sessionID string) *sessionQueue {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessions[sessionID]
}

func (sq *sessionQueue) lock(fn func() error) error {
	sq.mu.Lock()
	defer sq.mu.Unlock()
	return fn()
}

func (e *Engine) schedule(ctx context.Context) {
	if e.sessionStore != nil {
		e.scheduleDurable(ctx)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.startRunnableLocked()
}

func (e *Engine) startRunnableLocked() {
	for e.active < e.cfg.MaxActiveTurns && !e.shutdown {
		var picked *turnState
		for _, sq := range e.sessions {
			if sq.active || len(sq.queue) == 0 {
				continue
			}
			picked = sq.queue[0]
			sq.queue = sq.queue[1:]
			sq.active = true
			picked.running = true
			e.active++
			e.pending--
			break
		}
		if picked == nil {
			return
		}
		e.wg.Add(1)
		go picked.start()
	}
}

func (e *Engine) runTurn(ctx context.Context, t *turnState) {
	defer e.wg.Done()
	var turnCancelled bool
	defer func() {
		e.releasePendingSteersInMemory(context.WithoutCancel(ctx), t.req.SessionID, t.turnID, turnCancelled)
		e.mu.Lock()
		if sq := e.sessions[t.req.SessionID]; sq != nil {
			sq.active = false
		}
		e.mu.Unlock()
		e.finishTurn(ctx, t)
	}()

	deadline := t.req.Deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(time.Duration(e.cfg.TurnTimeout))
	}
	ctx, stop := context.WithDeadline(ctx, deadline)
	defer stop()

	persistEvent := func(ctx context.Context, ev *turn.Event) error {
		e.fillTurnEvent(t, ev)
		err := e.sessionQueue(t.req.SessionID).lock(func() error {
			seq, err := e.nextSequence(ctx, t.req.SessionID)
			if err != nil {
				return err
			}
			ev.Sequence = seq
			return e.events.Append(ctx, ev)
		})
		if err != nil {
			return codedError(turn.ErrorCodeStorageUnavailable, "failed to persist "+ev.Kind, err)
		}
		e.broadcast(t, ev)
		e.publishLiveEvent(ev)
		return nil
	}

	e.broadcast(t, &t.accepted)
	e.notifyPresenceStarted(ctx, &t.req, deadline)

	var terminalKind string
	var terminalPayload []byte
	var executed []turn.Event
	var failedMeta turn.Event
	var presence presenceTracker
	execErr := e.persistSkillActivation(ctx, &t.req, e.renderSkillActivation, persistEvent)
	if execErr == nil {
		var deltas deltaTracker
		execCtx := turn.WithSteerSource(ctx, e.steerSourceFor(&t.req))
		for ev, err := range e.executor.Execute(execCtx, &t.req) {
			if err != nil {
				failedMeta = ev
				execErr = err
				break
			}
			if delta, partial, deltaErr := e.deltaFromPartial(t, &deltas, &ev); partial {
				if deltaErr != nil {
					execErr = deltaErr
					break
				}
				if delta != nil {
					e.broadcast(t, delta)
				}
				continue
			}
			if emitErr := persistEvent(ctx, &ev); emitErr != nil {
				execErr = emitErr
				break
			}
			deltas.observeCommitted(&ev)
			executed = append(executed, ev)
			e.notifyPresenceEvent(ctx, &t.req, deadline, &presence, &ev)
		}
	}

	end := e.endOf(ctx.Err(), execErr)
	turnCancelled = end.cancelled
	if end.cancelled {
		terminalKind, terminalPayload = turn.EventKindTurnCancelled, cancelledPayload("turn cancelled", e.agentID(&t.req))
		if e.deps.OnTurnCancel != nil {
			e.deps.OnTurnCancel(context.WithoutCancel(ctx), &t.req)
		}
	} else {
		deliveryCtx := context.WithoutCancel(ctx)
		final := e.planFinalMessage(deliveryCtx, &t.req, executed, end)
		speechRec := e.runSpeechReply(deliveryCtx, &t.req, &final)
		var deliveryErr error
		if speechRec.Failed {
			deliveryErr = codedError(turn.ErrorCodeDeliveryFailed, speechRec.Detail, nil)
		} else {
			final.Audio = speechRec.Audio
			deliveryErr = e.deliverFinalMessage(deliveryCtx, &t.req, &final)
		}
		terminalKind, terminalPayload = e.inMemoryTerminal(deliveryCtx, &t.req, &final, deliveryErr)
	}
	outcome := turn.Outcome{TerminalKind: terminalKind, ErrorCode: end.code}
	if end.cancelled {
		outcome.ErrorCode = turn.ErrorCodeTurnCancelled
	}
	if e.deps.PostTurnHook != nil {
		hookCtx := context.WithoutCancel(ctx)
		if hookErr := e.deps.PostTurnHook(hookCtx, &t.req, executed); hookErr != nil {
			e.logger.ErrorContext(hookCtx, "post-turn hook failed", "error", hookErr, "turn_id", t.turnID)
		}
	}
	if e.deps.PostTurnOutcomeHook != nil {
		hookCtx := context.WithoutCancel(ctx)
		if hookErr := e.deps.PostTurnOutcomeHook(hookCtx, &t.req, outcome, executed); hookErr != nil {
			e.logger.ErrorContext(hookCtx, "post-turn outcome hook failed", "error", hookErr, "turn_id", t.turnID)
		}
	}
	if e.deps.CountTurn != nil {
		e.deps.CountTurn(context.WithoutCancel(ctx), &t.req)
	}
	e.notifyPresenceEnded(ctx, &t.req, runtimechannelhost.PresenceEnd{Stopped: end.cancelled})
	terminalEv := &turn.Event{Kind: terminalKind, Payload: terminalPayload}
	if terminalKind == turn.EventKindTurnFailed {
		applyFailedEventMetadata(terminalEv, &failedMeta)
	}
	if err := persistEvent(context.WithoutCancel(ctx), terminalEv); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist terminal event", "error", err, "turn_id", t.turnID)
	}

	for sub := range t.subs {
		sub.closeEvents()
	}
}

func applyFailedEventMetadata(dst, meta *turn.Event) {
	if dst == nil || meta == nil {
		return
	}
	if len(meta.ProviderUsage) > 0 {
		dst.ProviderUsage = slices.Clone(meta.ProviderUsage)
	}
	if meta.ModelDefinitionID != "" {
		dst.ModelDefinitionID = meta.ModelDefinitionID
	}
	if meta.ModelVersion != "" {
		dst.ModelVersion = meta.ModelVersion
	}
}

func (e *Engine) inMemoryTerminal(ctx context.Context, req *turn.TurnRequest, final *finalMessage, deliveryErr error) (kind string, payload []byte) {
	record := deliveryRecord{Outcome: deliverySent}
	switch {
	case deliveryErr == nil:
	case fault.HasCode(deliveryErr, turn.ErrorCodeDeliverySkipped):
		e.logger.DebugContext(ctx, "turn delivery skipped", "error", deliveryErr, "turn_id", req.TurnID)
	case final.failed():
		e.logger.ErrorContext(ctx, "turn fallback delivery failed", "error", deliveryErr, "code", turn.ErrorCodeDeliveryFailed, "turn_id", req.TurnID)
	default:
		e.logger.ErrorContext(ctx, "turn delivery failed", "error", deliveryErr, "turn_id", req.TurnID)
		return turn.EventKindTurnFailed, failedPayload(turn.ErrorCodeDeliveryFailed, "channel delivery failed", deliveryErr, e.agentID(req))
	}
	return final.terminal(e.agentID(req), record)
}

func (e *Engine) broadcast(t *turnState, ev *turn.Event) {
	for sub := range t.subs {
		sub.send(ev)
	}
}

func (e *Engine) relay(ev *turn.Event) {
	if ev == nil || ev.TurnID == "" {
		return
	}
	e.mu.Lock()
	t := e.turns[ev.TurnID]
	if t == nil || t.req.SessionID != ev.SessionID {
		e.mu.Unlock()
		return
	}
	subs := make([]*subscriber, 0, len(t.subs))
	for sub := range t.subs {
		subs = append(subs, sub)
	}
	e.mu.Unlock()
	for _, sub := range subs {
		sub.send(ev)
	}
}

func (e *Engine) HasActiveTurn(ctx context.Context, sessionID string) (bool, error) {
	if sessionID == "" {
		return false, invalidArgument("session id must not be empty")
	}
	e.mu.Lock()
	running := e.runningTurnLocked(sessionID) != nil
	hasQueued := false
	if sq := e.sessions[sessionID]; sq != nil && len(sq.queue) > 0 {
		hasQueued = true
	}
	ss := e.sessionStore
	e.mu.Unlock()
	if running || hasQueued {
		return true, nil
	}
	if ss == nil {
		return false, nil
	}
	status, err := ss.Status(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return status.ActiveTurnID != "" || status.QueueDepth > 0, nil
}

func sameWorkspaceRoot(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

func executionTargetMatchesWorkspace(target *turn.ExecutionTarget, workspaceRoot, projectID string) bool {
	if target == nil {
		return false
	}
	if projectID != "" && strings.TrimSpace(target.ProjectID) == projectID {
		return true
	}
	for i := range target.Folders {
		if sameWorkspaceRoot(target.Folders[i].RootPath, workspaceRoot) {
			return true
		}
	}
	return false
}

func turnMatchesWorkspace(req *turn.TurnRequest, workspaceRoot, projectID string) bool {
	if req == nil {
		return false
	}
	if executionTargetMatchesWorkspace(req.ExecutionTarget, workspaceRoot, projectID) {
		return true
	}
	if req.Delegation != nil {
		if sameWorkspaceRoot(req.Delegation.WorkspaceRoot, workspaceRoot) || sameWorkspaceRoot(req.Delegation.ConfinedWorkDir, workspaceRoot) {
			return true
		}
		if executionTargetMatchesWorkspace(req.Delegation.ExecutionTarget, workspaceRoot, projectID) {
			return true
		}
	}
	return false
}

func (e *Engine) HasActiveWorkspaceTurn(_ context.Context, workspaceRoot, projectID string) (bool, error) {
	workspaceRoot = strings.TrimSpace(workspaceRoot)
	projectID = strings.TrimSpace(projectID)
	if workspaceRoot == "" && projectID == "" {
		return false, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range e.turns {
		if t == nil {
			continue
		}
		if turnMatchesWorkspace(&t.req, workspaceRoot, projectID) {
			return true, nil
		}
	}
	for _, sq := range e.sessions {
		if sq == nil {
			continue
		}
		for _, item := range sq.queue {
			if item == nil {
				continue
			}
			if turnMatchesWorkspace(&item.req, workspaceRoot, projectID) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (e *Engine) CancelActive(ctx context.Context, sessionID string) (turnID string, cancelled bool, err error) {
	if sessionID == "" {
		return "", false, invalidArgument("session id must not be empty")
	}
	e.mu.Lock()
	t := e.runningTurnLocked(sessionID)
	e.mu.Unlock()
	if t == nil || t.cancel == nil {
		return "", false, nil
	}
	e.logger.DebugContext(ctx, "cancelling active turn", "session_id", sessionID, "turn_id", t.turnID)
	if !e.cancelTurn(t.turnID) {
		return "", false, nil
	}
	return t.turnID, true, nil
}

func (e *Engine) CancelTurn(ctx context.Context, sessionID, turnID string) (bool, error) {
	if sessionID == "" {
		return false, invalidArgument("session id must not be empty")
	}
	if turnID == "" {
		return false, invalidArgument("turn id must not be empty")
	}
	e.mu.Lock()
	t, known := e.turns[turnID]
	if known && t.req.SessionID == sessionID {
		if t.running && t.cancel != nil {
			cancel := t.cancel
			e.mu.Unlock()
			e.logger.DebugContext(ctx, "cancelling active turn", "session_id", sessionID, "turn_id", turnID)
			cancel()
			return true, nil
		}
		if _, isStaged := e.staged[turnID]; isStaged {
			delete(e.staged, turnID)
			delete(e.granted, turnID)
			if t.holdsPending {
				t.holdsPending = false
				e.pending--
			}
			cancel := t.cancel
			e.wg.Add(1)
			e.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			e.logger.DebugContext(ctx, "cancelling staged turn", "session_id", sessionID, "turn_id", turnID)
			go func() {
				defer e.wg.Done()
				e.endCancelledTurn(context.WithoutCancel(ctx), t)
				e.mu.Lock()
				delete(e.turns, turnID)
				e.mu.Unlock()
				close(t.done)
			}()
			return true, nil
		}
		e.mu.Unlock()
		return false, nil
	}
	if admittingSession, admitting := e.admitting[turnID]; admitting && admittingSession == sessionID {
		if e.pendingCancels == nil {
			e.pendingCancels = map[string]struct{}{}
		}
		e.pendingCancels[turnID] = struct{}{}
		e.mu.Unlock()
		e.logger.DebugContext(ctx, "marking admitting turn for cancellation", "session_id", sessionID, "turn_id", turnID)
		return true, nil
	}
	durableRT := e.durableRuntime
	sessionStore := e.sessionStore
	e.mu.Unlock()
	if durableRT != nil && sessionStore != nil {
		return e.cancelDurableFallback(ctx, sessionID, turnID, durableRT, sessionStore)
	}
	return false, nil
}

func (e *Engine) CancelAllActiveTurns(ctx context.Context) int {
	if e == nil {
		return 0
	}
	type pair struct {
		sessionID string
		turnID    string
	}
	e.mu.Lock()
	targets := make([]pair, 0, len(e.turns))
	for turnID, t := range e.turns {
		targets = append(targets, pair{sessionID: t.req.SessionID, turnID: turnID})
	}
	e.mu.Unlock()
	cancelled := 0
	for _, target := range targets {
		if ok, err := e.CancelTurn(ctx, target.sessionID, target.turnID); err == nil && ok {
			cancelled++
		}
	}
	return cancelled
}

func (e *Engine) SessionActivity(sessionID string) (activeTurnID string, queued int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range e.turns {
		if t.req.SessionID != sessionID {
			continue
		}
		if t.running {
			activeTurnID = t.turnID
			continue
		}
		queued++
	}
	return activeTurnID, queued
}

// ActiveSessionIDs names the sessions with a turn running or queued.
func (e *Engine) ActiveSessionIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := make(map[string]struct{}, len(e.turns))
	for _, t := range e.turns {
		if t.running {
			seen[t.req.SessionID] = struct{}{}
		}
	}
	for sessionID, queued := range e.sessions {
		if queued != nil && len(queued.queue) > 0 {
			seen[sessionID] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func (e *Engine) runningTurnLocked(sessionID string) *turnState {
	for _, t := range e.turns {
		if t.running && t.req.SessionID == sessionID {
			return t
		}
	}
	return nil
}

func (e *Engine) cancelTurn(turnID string) bool {
	e.mu.Lock()
	t, ok := e.turns[turnID]
	e.mu.Unlock()
	if !ok || t.cancel == nil {
		return false
	}
	t.cancel()
	return true
}

type turnRef struct {
	sessionID string
	turnID    string
}

func (e *Engine) replay(ctx context.Context, original turnRef, sub *subscriber) {
	defer sub.stop()
	e.mu.Lock()
	t, live := e.turns[original.turnID]
	e.mu.Unlock()
	if live {
		select {
		case <-t.done:
		case <-sub.done:
			return
		}
	}
	events, err := e.dedupe.ListTurnEvents(ctx, original.sessionID, original.turnID)
	if err != nil {
		sub.sendContext(ctx, &turn.Event{Kind: turn.EventKindTurnFailed, Payload: failedPayload(turn.ErrorCodeRuntimeInternal, "failed to replay the original turn", err, "")})
		return
	}
	for i := range events {
		if !sub.sendContext(ctx, &events[i]) {
			return
		}
		if isTerminalKind(events[i].Kind) {
			return
		}
	}
	sub.closeEvents()
}

func (e *Engine) waitSource() durable.PendingWaitSource {
	return durable.CompositePendingWaitSource(e.pendingWaits, e.approvalCards)
}

func (e *Engine) Shutdown(ctx context.Context) error {
	drainCtx := context.WithoutCancel(ctx)

	e.mu.Lock()
	e.shutdown = true
	var candidateDurable []*turnState
	if e.sessionStore != nil {
		for _, t := range e.turns {
			if t.running {
				candidateDurable = append(candidateDurable, t)
			}
		}
	}
	e.mu.Unlock()

	preservedSessions := map[string]struct{}{}
	var preservedTurns []*turnState
	for _, t := range candidateDurable {
		e.mu.Lock()
		isParked := t.parked
		e.mu.Unlock()
		hasPending := isParked
		if !hasPending {
			if src := e.waitSource(); src != nil {
				if pending, err := src.HasPendingForRun(drainCtx, t.turnID); err == nil && pending {
					hasPending = true
				}
			}
		}
		if hasPending {
			preservedSessions[t.req.SessionID] = struct{}{}
			preservedTurns = append(preservedTurns, t)
		}
	}

	e.mu.Lock()
	var queued []*turnState
	for _, sq := range e.sessions {
		queued = append(queued, sq.queue...)
		sq.queue = nil
	}
	var stagedToCancel []*turnState
	var stagedToPreserve []*turnState
	var sesKeys []string
	if e.sessionStore != nil {
		for _, t := range e.staged {
			if _, preserved := preservedSessions[t.req.SessionID]; preserved {
				stagedToPreserve = append(stagedToPreserve, t)
			} else {
				stagedToCancel = append(stagedToCancel, t)
			}
		}
		clear(e.staged)
		clear(e.granted)
		for key := range e.sesKeys {
			if _, preserved := preservedSessions[key]; !preserved {
				sesKeys = append(sesKeys, key)
			}
		}
		clear(e.sesKeys)
	}
	e.pending = 0
	e.mu.Unlock()

	for _, t := range stagedToPreserve {
		e.detachStaged(t)
	}
	for _, t := range preservedTurns {
		t.requestDetach()
	}
	for _, t := range queued {
		e.terminateQueued(drainCtx, t)
	}
	for _, t := range stagedToCancel {
		e.terminateStaged(drainCtx, t)
	}
	for _, key := range sesKeys {
		e.abortSession(drainCtx, key)
	}

	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()

	budget := time.Duration(e.cfg.ShutdownTimeout)
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < budget {
			budget = remaining
		}
	}
	reserve := min(budget/2, maxCancelReserve)
	timer := time.NewTimer(budget - reserve)
	defer timer.Stop()

	select {
	case <-done:
		return nil
	case <-timer.C:
	}
	e.cancelRunning()
	timer.Reset(reserve)
	select {
	case <-done:
		return nil
	case <-timer.C:
		return codedError(turn.ErrorCodeRuntimeInternal, "shutdown grace elapsed with turns still draining", nil)
	}
}

const maxCancelReserve = 10 * time.Second

func (e *Engine) cancelRunning() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range e.turns {
		if t.cancel != nil {
			t.cancel()
		}
	}
}

func (e *Engine) terminateQueued(ctx context.Context, t *turnState) {
	defer func() {
		if t.cancel != nil {
			t.cancel()
		}
		e.closeSubscribers(t)
		e.mu.Lock()
		delete(e.turns, t.turnID)
		select {
		case <-t.done:
		default:
			close(t.done)
		}
		e.mu.Unlock()
	}()
	terminal := &turn.Event{
		ID:            NewTurnID(),
		SessionID:     t.req.SessionID,
		TurnID:        t.turnID,
		Author:        t.req.PrincipalID,
		Kind:          turn.EventKindTurnCancelled,
		SchemaVersion: 1,
		Payload:       cancelledPayload("runtime shutdown", e.agentID(&t.req)),
		CreatedAt:     time.Now().UTC(),
	}
	err := e.sessionQueue(t.req.SessionID).lock(func() error {
		seq, err := e.nextSequence(ctx, t.req.SessionID)
		if err != nil {
			return err
		}
		terminal.Sequence = seq
		return e.events.Append(ctx, terminal)
	})
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist queued terminal event", "error", err, "turn_id", t.turnID)
		return
	}
	e.broadcast(t, &t.accepted)
	e.broadcast(t, terminal)
}

func (e *Engine) abortSession(ctx context.Context, sessionID string) {
	result, err := e.sessionStore.Abort(ctx, sessionID)
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to abort durable session", "error", err)
		return
	}
	for i := range result.Dropped {
		e.terminateDropped(ctx, &result.Dropped[i].Descriptor)
	}
}

func (e *Engine) terminateDropped(ctx context.Context, desc *runtimesessions.Descriptor) {
	e.mu.Lock()
	held := e.knownLocked(desc.TurnID)
	e.mu.Unlock()
	if held {
		return
	}
	events, err := e.dedupe.ListTurnEvents(ctx, desc.SessionID, desc.TurnID)
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to read the events of a dropped durable turn", "error", err, "turn_id", desc.TurnID)
		return
	}
	if hasTerminalKind(events) {
		return
	}
	req := turnRequestFromDescriptor(desc)
	terminal := &turn.Event{
		ID:            NewTurnID(),
		SessionID:     req.SessionID,
		TurnID:        req.TurnID,
		Author:        req.PrincipalID,
		Kind:          turn.EventKindTurnCancelled,
		SchemaVersion: 1,
		Payload:       cancelledPayload("runtime shutdown", e.agentID(req)),
		CreatedAt:     time.Now().UTC(),
	}
	if _, err := e.events.AppendSequenced(ctx, req.SessionID, terminal); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist dropped terminal event", "error", err, "turn_id", req.TurnID)
	}
}

func completedPayload(agentID string) []byte {
	if agentID != "" {
		return []byte(fmt.Sprintf(`{"outcome":"completed","agent_id":%q}`, agentID))
	}
	return []byte(`{"outcome":"completed"}`)
}

type failedEventPayload struct {
	Code        turn.ErrorCode `json:"code"`
	Detail      string         `json:"detail"`
	AgentID     string         `json:"agent_id,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	LimitMicros int64          `json:"limit_micros,omitempty"`
	ResetsAt    string         `json:"resets_at,omitempty"`
	Provider    string         `json:"provider,omitempty"`
}

func failedPayload(code turn.ErrorCode, detail string, cause error, agentID string) []byte {
	return failedPayloadWithBudget(code, detail, cause, agentID, nil)
}

func failedPayloadWithBudget(code turn.ErrorCode, detail string, cause error, agentID string, budget *budgetFailure) []byte {
	if cause != nil {
		detail = detail + ": " + cause.Error()
	}
	payload := failedEventPayload{
		Code:    code,
		Detail:  detail,
		AgentID: agentID,
	}
	if budget != nil {
		payload.Reason = budget.Reason
		payload.LimitMicros = budget.LimitMicros
		payload.ResetsAt = budget.ResetsAt
		payload.Provider = budget.Provider
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		if agentID != "" {
			return []byte(fmt.Sprintf(`{"code":%q,"detail":%q,"agent_id":%q}`, code, detail, agentID))
		}
		return []byte(fmt.Sprintf(`{"code":%q,"detail":%q}`, code, detail))
	}
	return raw
}

func cancelledPayload(detail, agentID string) []byte {
	if agentID != "" {
		return []byte(fmt.Sprintf(`{"reason":"cancelled","detail":%q,"agent_id":%q}`, detail, agentID))
	}
	return []byte(fmt.Sprintf(`{"reason":"cancelled","detail":%q}`, detail))
}

func NewTurnID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "turn_" + hex.EncodeToString(b[:])
}
