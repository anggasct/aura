package runtimeengine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
)

type SessionStore interface {
	Admit(ctx context.Context, req *runtimesessions.AdmitRequest) (runtimesessions.AdmitResult, error)
	Release(ctx context.Context, sessionID, turnID string, opts ...runtimesessions.ReleaseOptions) (runtimesessions.ReleaseResult, error)
	ConsumePendingSteers(ctx context.Context, sessionID, targetTurnID string, step, limit int) ([]runtimesessions.SteerMessage, error)
	Status(ctx context.Context, sessionID string) (runtimesessions.StatusResult, error)
	Abort(ctx context.Context, sessionID string) (runtimesessions.AbortResult, error)
	ActiveTurns(ctx context.Context) ([]runtimesessions.QueuedTurn, error)
}

func turnDescriptorFromRequest(req *turn.TurnRequest) runtimesessions.Descriptor {
	parts := make([]runtimesessions.Part, 0, len(req.Parts))
	for _, part := range req.Parts {
		parts = append(parts, runtimesessions.Part{
			Text:   part.Text,
			Image:  part.Image,
			Audio:  part.Audio,
			Source: string(part.Source),
			Detail: part.Detail,
		})
	}
	return runtimesessions.Descriptor{
		TurnID:               req.TurnID,
		SessionID:            req.SessionID,
		PrincipalID:          req.PrincipalID,
		PrincipalClass:       string(req.PrincipalClass),
		Origin:               string(req.Origin),
		Parts:                parts,
		ReplyContext:         req.ReplyContext,
		UntrustedContext:     untrustedContextFromRecall(req.UntrustedContext),
		RequireRecall:        req.RequireRecall,
		IdempotencyKey:       req.IdempotencyKey,
		Deadline:             req.Deadline,
		MaxTokens:            req.Budget.MaxTokens,
		MaxCost:              req.Budget.MaxCost,
		MaxTools:             req.Budget.MaxTools,
		TraceParent:          req.TraceParent,
		AgentID:              req.AgentID,
		BotVersionID:         req.BotVersionID,
		Persona:              req.Persona,
		Skill:                req.Skill,
		TierHint:             req.TierHint,
		EffortHint:           req.EffortHint,
		ModelOverride:        req.ModelOverride,
		StreamPartial:        req.StreamPartial,
		Knowledge:            slices.Clone(req.Knowledge),
		KnowledgeContextMode: req.KnowledgeContextMode,
		InputTainted:         req.InputTainted,
		InputTaintSource:     string(req.InputTaintSource),
		WakeupDepth:          req.WakeupDepth,
		Wakeup:               req.Wakeup.Clone(),
		ToolRestriction:      cloneToolRestriction(req.ToolRestriction),
		JobTaint:             req.JobTaint,
		JobID:                req.JobID,
		WebOnly:              req.WebOnly,
		Timezone:             req.Timezone,
		BudgetPool:           req.BudgetPool,
		BudgetScopeKey:       req.BudgetScopeKey,
		BudgetScopeCapMicros: req.BudgetScopeCapMicros,
		BudgetGroupKey:       req.BudgetGroupKey,
		Delegation:           req.Delegation.Clone(),
		ExecutionTarget:      req.ExecutionTarget.Clone(),
	}
}

func cloneToolRestriction(restriction *turn.ToolRestriction) *turn.ToolRestriction {
	if restriction == nil {
		return nil
	}
	return &turn.ToolRestriction{
		Allowed:                   slices.Clone(restriction.Allowed),
		AllowedRecipients:         slices.Clone(restriction.AllowedRecipients),
		AllowedDomains:            slices.Clone(restriction.AllowedDomains),
		DenyDestructive:           restriction.DenyDestructive,
		DenyTrustGrant:            restriction.DenyTrustGrant,
		AccessLook:                restriction.AccessLook,
		AccessAsk:                 restriction.AccessAsk,
		DisableBoundedQueryRelief: restriction.DisableBoundedQueryRelief,
		DenyAutomationMutations:   restriction.DenyAutomationMutations,
		DryRunCapture:             restriction.DryRunCapture,
		AllowReadOnlyExec:         restriction.AllowReadOnlyExec,
		ParkedWaitUntil:           restriction.ParkedWaitUntil,
		MaxParkedRunsPerOwner:     restriction.MaxParkedRunsPerOwner,
		ResultTools:               slices.Clone(restriction.ResultTools),
	}
}

func turnRequestFromDescriptor(desc *runtimesessions.Descriptor) *turn.TurnRequest {
	parts := make([]runtimeingress.InputPart, 0, len(desc.Parts))
	for _, part := range desc.Parts {
		parts = append(parts, runtimeingress.InputPart{
			Text:   part.Text,
			Image:  part.Image,
			Audio:  part.Audio,
			Source: runtimeingress.PartSource(part.Source),
			Detail: part.Detail,
		})
	}
	knowledgeContextMode := desc.KnowledgeContextMode
	if !desc.WebOnly && desc.Persona != nil && knowledgeContextMode == "" {
		knowledgeContextMode = turn.KnowledgeContextModeAuto
	}
	return &turn.TurnRequest{
		TurnID:               desc.TurnID,
		SessionID:            desc.SessionID,
		PrincipalID:          desc.PrincipalID,
		PrincipalClass:       principal.ParseClass(desc.PrincipalClass),
		Origin:               turn.Origin(desc.Origin),
		Parts:                parts,
		ReplyContext:         desc.ReplyContext,
		UntrustedContext:     untrustedRecallFromContext(desc.UntrustedContext),
		RequireRecall:        desc.RequireRecall,
		IdempotencyKey:       desc.IdempotencyKey,
		Deadline:             desc.Deadline,
		Budget:               turn.Budget{MaxTokens: desc.MaxTokens, MaxCost: desc.MaxCost, MaxTools: desc.MaxTools},
		TraceParent:          desc.TraceParent,
		AgentID:              desc.AgentID,
		BotVersionID:         desc.BotVersionID,
		Persona:              desc.Persona,
		Skill:                desc.Skill,
		TierHint:             desc.TierHint,
		EffortHint:           desc.EffortHint,
		ModelOverride:        desc.ModelOverride,
		StreamPartial:        desc.StreamPartial,
		Knowledge:            slices.Clone(desc.Knowledge),
		KnowledgeContextMode: knowledgeContextMode,
		InputTainted:         desc.InputTainted,
		InputTaintSource:     turn.TaintSource(desc.InputTaintSource),
		WakeupDepth:          desc.WakeupDepth,
		Wakeup:               desc.Wakeup.Clone(),
		ToolRestriction:      cloneToolRestriction(desc.ToolRestriction),
		JobTaint:             desc.JobTaint,
		JobID:                desc.JobID,
		WebOnly:              desc.WebOnly,
		Timezone:             desc.Timezone,
		BudgetPool:           desc.BudgetPool,
		BudgetScopeKey:       desc.BudgetScopeKey,
		BudgetScopeCapMicros: desc.BudgetScopeCapMicros,
		BudgetGroupKey:       desc.BudgetGroupKey,
		Delegation:           desc.Delegation.Clone(),
		ExecutionTarget:      desc.ExecutionTarget.Clone(),
	}
}

func untrustedContextFromRecall(recall *turn.UntrustedRecall) *runtimesessions.UntrustedContext {
	if recall == nil {
		return nil
	}
	var documents []runtimesessions.UntrustedDocument
	for i := range recall.Documents {
		document := &recall.Documents[i]
		documents = append(documents, runtimesessions.UntrustedDocument{
			ID:           document.ID,
			SessionID:    document.SessionID,
			FromSequence: document.FromSequence,
			ToSequence:   document.ToSequence,
			Trust:        string(document.Trust),
			Tainted:      document.Tainted,
			Content:      document.Content,
		})
	}
	return &runtimesessions.UntrustedContext{
		Query:     recall.Query,
		Summary:   recall.Summary,
		Trust:     string(recall.Trust),
		Tainted:   recall.Tainted,
		Documents: documents,
	}
}

func untrustedRecallFromContext(stored *runtimesessions.UntrustedContext) *turn.UntrustedRecall {
	if stored == nil {
		return nil
	}
	var documents []turn.UntrustedDocument
	for i := range stored.Documents {
		document := &stored.Documents[i]
		documents = append(documents, turn.UntrustedDocument{
			ID:           document.ID,
			SessionID:    document.SessionID,
			FromSequence: document.FromSequence,
			ToSequence:   document.ToSequence,
			Trust:        approval.TrustLabel(document.Trust),
			Tainted:      document.Tainted,
			Content:      document.Content,
		})
	}
	return &turn.UntrustedRecall{
		Query:     stored.Query,
		Summary:   stored.Summary,
		Trust:     approval.TrustLabel(stored.Trust),
		Tainted:   stored.Tainted,
		Documents: documents,
	}
}

func (e *Engine) serveTurn(ctx context.Context, inv durable.Invocation) error {
	var desc runtimesessions.Descriptor
	if err := json.Unmarshal(inv.Payload(), &desc); err != nil {
		return invalidArgument("durable turn payload is not a descriptor")
	}
	return e.DriveTurn(ctx, inv, &desc)
}

func (e *Engine) claimDurable(ctx context.Context, req *turn.TurnRequest) (claimResult, error) {
	if e.sessionStore == nil {
		return claimResult{}, invalidArgument("durable session store is not configured")
	}
	descriptor := turnDescriptorFromRequest(req)
	eventID := NewTurnID()
	steerID := newSteerID()
	steerEventID := NewTurnID()
	e.mu.Lock()
	if e.admitting == nil {
		e.admitting = map[string]string{}
	}
	e.admitting[req.TurnID] = req.SessionID
	e.mu.Unlock()
	staging := false
	defer func() {
		if !staging {
			e.mu.Lock()
			delete(e.admitting, req.TurnID)
			delete(e.granted, req.TurnID)
			delete(e.pendingCancels, req.TurnID)
			e.mu.Unlock()
		}
	}()
	result, err := e.sessionStore.Admit(ctx, &runtimesessions.AdmitRequest{
		Turn:                descriptor,
		AcceptedEventID:     eventID,
		MaxPending:          e.cfg.MaxPendingTurns,
		DefaultDeliveryMode: e.cfg.effectiveDeliveryMode(),
		MaxPendingSteers:    e.cfg.effectiveMaxPendingSteers(),
		SteerID:             steerID,
		SteerEventID:        steerEventID,
	})
	if err != nil {
		e.releasePending()
		if _, refused := fault.CodeOf[turn.ErrorCode](err); refused {
			return claimResult{}, err
		}
		return claimResult{}, codedError(turn.ErrorCodeStorageUnavailable, "durable admit failed", err)
	}
	if result.Overloaded {
		e.releasePending()
		return claimResult{}, codedError(turn.ErrorCodeRuntimeOverloaded, "pending turn queue is full", nil)
	}
	if result.Steered {
		e.releasePending()
		createdAt, parseErr := time.Parse(time.RFC3339Nano, result.EventCreatedAt)
		if parseErr != nil {
			createdAt = e.clock().UTC()
		}
		steeredEv := turn.Event{
			ID:            cmp.Or(result.SteerEventID, steerEventID),
			SessionID:     req.SessionID,
			Sequence:      result.Sequence,
			TurnID:        result.TargetTurnID,
			Author:        cmp.Or(result.SteerEventAuthor, req.PrincipalID),
			Kind:          turn.EventKindTurnSteered,
			SchemaVersion: 1,
			Payload:       []byte(result.EventPayload),
			CreatedAt:     createdAt,
		}
		if !result.Replayed {
			e.publishLiveEvent(&steeredEv)
		}
		return claimResult{
			accepted:     steeredEv,
			replay:       result.Replayed,
			steered:      true,
			steerID:      result.SteerID,
			targetTurnID: result.TargetTurnID,
		}, nil
	}
	if result.Replayed {
		return claimResult{originalTurnID: result.OriginalTurnID, replay: true}, nil
	}
	if result.ToStart != nil && result.ToStart.Descriptor.TurnID != req.TurnID {
		e.releasePending()
		return claimResult{}, invalidArgument("durable admit granted another turn")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, result.EventCreatedAt)
	if err != nil {
		e.releasePending()
		return claimResult{}, invalidArgument("durable admit returned an invalid accepted timestamp")
	}
	accepted := turn.Event{
		ID:            eventID,
		SessionID:     req.SessionID,
		Sequence:      result.Sequence,
		TurnID:        req.TurnID,
		Author:        req.PrincipalID,
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       []byte(result.EventPayload),
		CreatedAt:     createdAt,
	}
	staging = true
	e.publishLiveEvent(&accepted)
	return claimResult{
		accepted:        accepted,
		granted:         result.ToStart != nil,
		interruptTurnID: result.InterruptTurnID,
		cancelledQueued: result.CancelledQueued,
	}, nil
}

type durableStaging struct {
	req      *turn.TurnRequest
	accepted *turn.Event
	sub      *subscriber
	granted  bool
	adopted  bool
}

func (e *Engine) stageDurable(ctx context.Context, staging *durableStaging) {
	req := staging.req
	subs := map[*subscriber]struct{}{}
	if staging.sub != nil {
		subs[staging.sub] = struct{}{}
	}
	turnCtx, cancel := context.WithCancel(ctx)
	t := &turnState{
		req:          *req,
		turnID:       req.TurnID,
		accepted:     *staging.accepted,
		subs:         subs,
		cancel:       cancel,
		done:         make(chan struct{}),
		detach:       make(chan struct{}),
		wake:         make(chan struct{}, 1),
		holdsPending: !staging.adopted,
	}
	t.start = func() { e.pollDurableTurn(turnCtx, t) }
	e.mu.Lock()
	if staging.adopted {
		if e.shutdown || e.knownLocked(req.TurnID) {
			e.mu.Unlock()
			cancel()
			return
		}
	} else {
		delete(e.admitting, req.TurnID)
	}
	_, pendingCancel := e.pendingCancels[req.TurnID]
	delete(e.pendingCancels, req.TurnID)
	if pendingCancel {
		delete(e.granted, req.TurnID)
		if t.holdsPending {
			t.holdsPending = false
			e.pending--
		}
		e.mu.Unlock()
		cancel()
		e.endCancelledTurn(context.WithoutCancel(ctx), t)
		close(t.done)
		return
	}
	if !staging.adopted && e.shutdown {
		delete(e.granted, req.TurnID)
		e.mu.Unlock()
		e.terminateAdmittedDuringShutdown(context.WithoutCancel(ctx), t)
		return
	}
	e.turns[req.TurnID] = t
	e.staged[req.TurnID] = t
	if e.sesKeys == nil {
		e.sesKeys = map[string]struct{}{}
	}
	e.sesKeys[req.SessionID] = struct{}{}
	if staging.granted {
		if e.granted == nil {
			e.granted = map[string]struct{}{}
		}
		e.granted[req.TurnID] = struct{}{}
	}
	e.mu.Unlock()
	e.scheduleDurable(ctx)
}

func (e *Engine) terminateAdmittedDuringShutdown(ctx context.Context, t *turnState) {
	e.terminateStaged(ctx, t)
	if _, err := e.sessionStore.Abort(ctx, t.req.SessionID); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to abort durable session", "error", err, "turn_id", t.turnID)
	}
}

func (e *Engine) knownLocked(turnID string) bool {
	if _, ok := e.turns[turnID]; ok {
		return true
	}
	_, ok := e.admitting[turnID]
	return ok
}

func (e *Engine) tryStartStagedLocked(ctx context.Context, t *turnState) {
	if e.shutdown {
		e.mu.Unlock()
		e.terminateStaged(ctx, t)
		e.mu.Lock()
		return
	}
	if e.active >= e.cfg.MaxActiveTurns {
		if e.granted == nil {
			e.granted = map[string]struct{}{}
		}
		e.granted[t.turnID] = struct{}{}
		return
	}
	delete(e.staged, t.turnID)
	delete(e.granted, t.turnID)
	t.running = true
	e.active++
	if t.holdsPending {
		t.holdsPending = false
		e.pending--
	}
	e.wg.Add(1)
	go t.start()
}

func (e *Engine) scheduleDurable(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for {
		if e.active >= e.cfg.MaxActiveTurns || e.shutdown {
			return
		}
		var next *turnState
		for turnID := range e.granted {
			if t, ok := e.staged[turnID]; ok {
				next = t
				break
			}
			if _, admitting := e.admitting[turnID]; !admitting {
				delete(e.granted, turnID)
			}
		}
		if next == nil {
			return
		}
		e.tryStartStagedLocked(ctx, next)
	}
}

func (e *Engine) RecoverTurns(ctx context.Context) error {
	if e.sessionStore == nil {
		return nil
	}
	e.mu.Lock()
	shutdown := e.shutdown
	e.mu.Unlock()
	if shutdown {
		return nil
	}
	active, err := e.sessionStore.ActiveTurns(ctx)
	if err != nil {
		return codedError(turn.ErrorCodeStorageUnavailable, "failed to list active durable turns", err)
	}
	var problems []error
	for i := range active {
		listed := &active[i]
		if err := e.actOnActiveTurn(ctx, listed.Descriptor.SessionID, listed); err != nil {
			problems = append(problems, fmt.Errorf("recover durable turn %q: %w", listed.Descriptor.TurnID, err))
		}
	}
	return errors.Join(problems...)
}

func (e *Engine) releaseTurn(ctx context.Context, t *turnState, cancelSteers bool) {
	ctx = context.WithoutCancel(ctx)
	if _, err := e.sessionStore.Release(ctx, t.req.SessionID, t.turnID, runtimesessions.ReleaseOptions{CancelSteers: cancelSteers}); err != nil {
		e.mu.Lock()
		shutdown := e.shutdown
		e.mu.Unlock()
		if shutdown {
			e.logger.DebugContext(ctx, "runtime failed to release durable turn during shutdown", "error", err, "turn_id", t.turnID)
		} else {
			e.logger.ErrorContext(ctx, "runtime failed to release durable turn", "error", err, "turn_id", t.turnID)
		}
	}
	e.advanceSession(ctx, t.req.SessionID)
}

func (e *Engine) settleSucceededTurn(ctx context.Context, t *turnState) {
	ctx = context.WithoutCancel(ctx)
	status, err := e.sessionStore.Status(ctx, t.req.SessionID)
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to read durable session status", "error", err, "turn_id", t.turnID)
		return
	}
	if status.Active != nil && status.Active.Descriptor.TurnID == t.turnID {
		e.releaseTurn(ctx, t, false)
		return
	}
	e.applySessionStatus(ctx, t.req.SessionID, &status)
}

func (e *Engine) advanceSession(ctx context.Context, sessionID string) {
	status, err := e.sessionStore.Status(ctx, sessionID)
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to read durable session status", "error", err, "session_id", sessionID)
		return
	}
	e.applySessionStatus(ctx, sessionID, &status)
}

func (e *Engine) applySessionStatus(ctx context.Context, sessionID string, status *runtimesessions.StatusResult) {
	if status.Active == nil || status.Active.Descriptor.TurnID == "" {
		if status.QueueDepth == 0 {
			e.mu.Lock()
			delete(e.sesKeys, sessionID)
			e.mu.Unlock()
		}
		return
	}
	active := runtimesessions.QueuedTurn{Descriptor: status.Active.Descriptor, Sequence: status.Active.Sequence}
	if err := e.actOnActiveTurn(ctx, sessionID, &active); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to act on the active durable turn", "error", err, "turn_id", active.Descriptor.TurnID)
	}
}

func (e *Engine) actOnActiveTurn(ctx context.Context, sessionID string, active *runtimesessions.QueuedTurn) error {
	turnID := active.Descriptor.TurnID
	if turnID == "" {
		return invalidArgument("durable session holds an active turn without an id")
	}
	if active.Descriptor.SessionID != sessionID {
		e.logger.ErrorContext(ctx, "durable session returned a turn from another session", "turn_id", turnID)
		return nil
	}
	e.mu.Lock()
	if e.shutdown {
		e.mu.Unlock()
		return nil
	}
	if t, ok := e.turns[turnID]; ok {
		if t.req.SessionID != sessionID {
			e.mu.Unlock()
			e.logger.ErrorContext(ctx, "durable session returned a turn from another session", "turn_id", turnID)
			return nil
		}
		_, staged := e.staged[turnID]
		if staged {
			e.granted[turnID] = struct{}{}
		}
		e.mu.Unlock()
		if staged {
			e.scheduleDurable(ctx)
		}
		return nil
	}
	if admittingSession, admitting := e.admitting[turnID]; admitting {
		if admittingSession == sessionID {
			e.granted[turnID] = struct{}{}
		}
		e.mu.Unlock()
		if admittingSession != sessionID {
			e.logger.ErrorContext(ctx, "durable session returned a turn from another session", "turn_id", turnID)
		}
		return nil
	}
	e.mu.Unlock()
	return e.adoptDurable(context.WithoutCancel(ctx), active)
}

func (e *Engine) adoptDurable(ctx context.Context, active *runtimesessions.QueuedTurn) error {
	req := turnRequestFromDescriptor(&active.Descriptor)
	runExists := false
	_, err := e.durableRuntime.Status(ctx, durable.RunRef{Key: req.TurnID})
	switch {
	case err == nil:
		runExists = true
	case errors.Is(err, durable.ErrUnknownRun):
	default:
		return codedError(turn.ErrorCodeStorageUnavailable, "failed to read the durable turn run", err)
	}
	events, err := e.turnEvents(ctx, req)
	if err != nil {
		return err
	}
	accepted, err := acceptedEventOf(events)
	if err != nil {
		return err
	}
	if runExists {
		e.attachDurable(ctx, req, accepted)
		return nil
	}
	held, err := e.sessionHoldsTurn(ctx, req)
	if err != nil {
		return err
	}
	if !held {
		return nil
	}
	if hasTerminalKind(events) {
		cancelSteers := terminalKindOf(events) == turn.EventKindTurnCancelled
		if _, err := e.sessionStore.Release(ctx, req.SessionID, req.TurnID, runtimesessions.ReleaseOptions{CancelSteers: cancelSteers}); err != nil {
			return codedError(turn.ErrorCodeStorageUnavailable, "failed to release ended durable turn", err)
		}
		e.advanceSession(ctx, req.SessionID)
		return nil
	}
	e.stageDurable(ctx, &durableStaging{req: req, accepted: accepted, granted: true, adopted: true})
	return nil
}

func (e *Engine) attachDurable(ctx context.Context, req *turn.TurnRequest, accepted *turn.Event) {
	turnCtx, cancel := context.WithCancel(ctx)
	t := &turnState{
		req:      *req,
		turnID:   req.TurnID,
		accepted: *accepted,
		subs:     map[*subscriber]struct{}{},
		cancel:   cancel,
		done:     make(chan struct{}),
		detach:   make(chan struct{}),
		wake:     make(chan struct{}, 1),
		attached: true,
	}
	t.start = func() { e.pollDurableTurn(turnCtx, t) }
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.shutdown || e.knownLocked(req.TurnID) {
		cancel()
		return
	}
	e.turns[req.TurnID] = t
	if e.sesKeys == nil {
		e.sesKeys = map[string]struct{}{}
	}
	e.sesKeys[req.SessionID] = struct{}{}
	t.running = true
	e.active++
	e.wg.Add(1)
	go t.start()
}

func (e *Engine) turnEvents(ctx context.Context, req *turn.TurnRequest) ([]turn.Event, error) {
	events, err := e.dedupe.ListTurnEvents(ctx, req.SessionID, req.TurnID)
	if err != nil {
		return nil, codedError(turn.ErrorCodeStorageUnavailable, "failed to read the durable turn events", err)
	}
	return events, nil
}

func acceptedEventOf(events []turn.Event) (*turn.Event, error) {
	for i := range events {
		if events[i].Kind == turn.EventKindTurnAccepted {
			accepted := events[i]
			return &accepted, nil
		}
	}
	return nil, invalidArgument("durable turn has no accepted event")
}

func hasTerminalKind(events []turn.Event) bool {
	for i := range events {
		if isTerminalKind(events[i].Kind) {
			return true
		}
	}
	return false
}

func (e *Engine) terminateStaged(ctx context.Context, t *turnState) {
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
	if _, err := e.events.AppendSequenced(ctx, t.req.SessionID, terminal); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist staged terminal event", "error", err, "turn_id", t.turnID)
	}
	e.broadcast(t, &t.accepted)
	e.broadcast(t, terminal)
	if t.cancel != nil {
		t.cancel()
	}
	for sub := range t.subs {
		sub.closeEvents()
	}
	e.mu.Lock()
	delete(e.turns, t.turnID)
	delete(e.staged, t.turnID)
	delete(e.granted, t.turnID)
	select {
	case <-t.done:
	default:
		close(t.done)
	}
	e.mu.Unlock()
}

func (e *Engine) fillTurnEvent(t *turnState, ev *turn.Event) {
	if ev.ID == "" {
		ev.ID = NewTurnID()
	}
	ev.SessionID = t.req.SessionID
	ev.TurnID = t.turnID
	if ev.Author == "" {
		ev.Author = t.req.PrincipalID
	}
	if ev.SchemaVersion == 0 {
		ev.SchemaVersion = 1
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
}

func (e *Engine) detachStaged(t *turnState) {
	if t.cancel != nil {
		t.cancel()
	}
	for sub := range t.subs {
		sub.closeEvents()
	}
	e.mu.Lock()
	delete(e.turns, t.turnID)
	delete(e.staged, t.turnID)
	delete(e.granted, t.turnID)
	select {
	case <-t.done:
	default:
		close(t.done)
	}
	e.mu.Unlock()
}

func (e *Engine) ParkTurn(ctx context.Context, turnID string) {
	e.mu.Lock()
	t, ok := e.turns[turnID]
	if !ok {
		e.mu.Unlock()
		return
	}
	t.parkCount++
	released := false
	if t.parkCount == 1 && t.running && !t.parked {
		t.parked = true
		e.active--
		released = true
	}
	e.mu.Unlock()
	if released {
		e.schedule(ctx)
	}
}

func (e *Engine) UnparkTurn(turnID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.turns[turnID]
	if !ok || t.parkCount == 0 {
		return
	}
	t.parkCount--
	if t.parkCount == 0 && t.running && t.parked {
		t.parked = false
		e.active++
	}
}

func (e *Engine) finishTurn(ctx context.Context, t *turnState) {
	if t.cancel != nil {
		t.cancel()
	}
	e.mu.Lock()
	if !t.parked {
		e.active--
	}
	close(t.done)
	delete(e.turns, t.turnID)
	e.mu.Unlock()
	e.schedule(context.WithoutCancel(ctx))
}

func (e *Engine) signalTurnWake(turnID string) {
	if turnID == "" {
		return
	}
	e.mu.Lock()
	t := e.turns[turnID]
	var wake chan struct{}
	if t != nil {
		wake = t.wake
	}
	e.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

const (
	durableStatusPoll     = 500 * time.Millisecond
	durableWakeRetry      = 5 * time.Millisecond
	maxDurableWakeRetries = 10
)

const turnStartAction = "turn-start"

type turnStartRecord struct {
	StartedAt time.Time `json:"started_at"`
	Journal   int       `json:"journal"`
}

const turnJournalVersion = 7

func decodeTurnStart(raw []byte) (turnStartRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record turnStartRecord
	if err := decoder.Decode(&record); err != nil {
		return turnStartRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return turnStartRecord{}, false
	}
	if record.Journal != turnJournalVersion || record.StartedAt.IsZero() {
		return turnStartRecord{}, false
	}
	return record, true
}

func (e *Engine) turnDeadline(ctx context.Context, inv durable.Invocation, req *turn.TurnRequest) (startedAt, deadline time.Time, err error) {
	raw, err := inv.RunAction(ctx, turnStartAction, func(context.Context) ([]byte, error) {
		return json.Marshal(turnStartRecord{StartedAt: time.Now().UTC(), Journal: turnJournalVersion})
	})
	if err != nil {
		return time.Time{}, time.Time{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to journal the turn start", err)
	}
	record, ok := decodeTurnStart(raw)
	if !ok {
		return time.Time{}, time.Time{}, codedError(turn.ErrorCodeRuntimeInternal, "turn journal was written by another build", nil)
	}
	if !req.Deadline.IsZero() {
		return record.StartedAt, req.Deadline, nil
	}
	return record.StartedAt, record.StartedAt.Add(time.Duration(e.cfg.TurnTimeout)), nil
}

func (e *Engine) DriveTurn(ctx context.Context, inv durable.Invocation, desc *runtimesessions.Descriptor) error {
	if inv == nil {
		return invalidArgument("durable turn drive requires an invocation")
	}
	if desc == nil {
		return invalidArgument("durable turn drive requires a descriptor")
	}
	if err := desc.Validate(); err != nil {
		return err
	}
	if e.sessionStore == nil {
		return invalidArgument("durable session store is not configured")
	}
	scope := durable.NewTurnScope(inv)
	if scope == nil {
		return invalidArgument("durable turn drive requires an invocation")
	}
	req := turnRequestFromDescriptor(desc)
	e.takeOverRetiredTask(req)
	defer e.signalTurnWake(req.TurnID)
	events, err := e.turnEvents(ctx, req)
	if err != nil {
		return err
	}
	if hasTerminalKind(events) {
		return e.releaseAndAdvance(ctx, scope, req)
	}
	held, err := e.sessionHoldsTurn(ctx, req)
	if err != nil {
		return err
	}
	if !held {
		return e.refuseUnheldTurn(ctx, req)
	}
	accepted, err := acceptedEventOf(events)
	if err != nil {
		return err
	}
	ctx = durable.WithTurnScope(ctx, scope)
	t := &turnState{req: *req, turnID: req.TurnID, accepted: *accepted}
	startedAt, _, err := e.turnDeadline(ctx, inv, req)
	if err != nil {
		return err
	}
	var completedWaits []turn.WaitInterval
	var startPaused bool
	if src := e.waitSource(); src != nil {
		if intervals, ivErr := src.CompletedWaitIntervals(ctx, req.TurnID); ivErr == nil {
			for _, iv := range intervals {
				completedWaits = append(completedWaits, turn.WaitInterval{OpenedAt: iv.OpenedAt, EndedAt: iv.EndedAt})
			}
		}
		if pending, pErr := src.HasPendingForRun(ctx, req.TurnID); pErr == nil {
			startPaused = pending
		}
	}
	invCtx := turn.WithStartedAt(ctx, startedAt)
	execCtx, ctrl := turn.NewDeadlineController(invCtx, &turn.DeadlineControllerOptions{
		StartedAt:        startedAt,
		TurnTimeout:      time.Duration(e.cfg.TurnTimeout),
		ExplicitDeadline: req.Deadline,
		AnswerReserve:    time.Duration(e.cfg.AnswerReserve),
		CompletedWaits:   completedWaits,
		StartPaused:      startPaused,
		Clock:            e.clock,
		OnPark:           func() { e.ParkTurn(invCtx, req.TurnID) },
		OnUnpark:         func() { e.UnparkTurn(req.TurnID) },
	})
	defer ctrl.Close()
	ctx = execCtx
	deadline := ctrl.CurrentHardDeadline()

	persist := func(ctx context.Context, ev *turn.Event) error {
		if ev.ID == "" {
			if !keepDeterministicSteerEventID(ev.ID) {
				ev.ID = scope.NextEventID(req.TurnID)
			}
		}
		if ev.CreatedAt.IsZero() {
			nowRaw, clockErr := scope.Invocation().RunAction(ctx, scope.NextClock(), func(ctx context.Context) ([]byte, error) {
				return json.Marshal(time.Now().UTC())
			})
			if clockErr != nil {
				return codedError(turn.ErrorCodeStorageUnavailable, "failed to journal "+ev.Kind, clockErr)
			}
			var journaled time.Time
			if err := json.Unmarshal(nowRaw, &journaled); err != nil {
				return codedError(turn.ErrorCodeStorageUnavailable, "failed to decode durable clock", err)
			}
			ev.CreatedAt = journaled.UTC()
		}
		e.fillTurnEvent(t, ev)
		sequence, _, err := e.events.UpsertEvent(ctx, ev)
		if err != nil {
			return codedError(turn.ErrorCodeStorageUnavailable, "failed to persist "+ev.Kind, err)
		}
		ev.Sequence = sequence
		e.broadcast(t, ev)
		e.publishLiveEvent(ev)
		return nil
	}

	var executed []turn.Event
	var failedMeta turn.Event
	var presence presenceTracker
	e.notifyPresenceStarted(ctx, req, deadline)
	execErr := e.persistSkillActivation(ctx, req, journaledSkillActivation(scope, e.renderSkillActivation), persist)
	if execErr == nil {
		var deltas deltaTracker
		execCtx := turn.WithSteerSource(ctx, e.steerSourceFor(req))
		for ev, err := range e.executor.Execute(execCtx, req) {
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
					e.relay(delta)
				}
				continue
			}
			if !keepDeterministicSteerEventID(ev.ID) {
				ev.ID = scope.NextEventID(req.TurnID)
			}
			if emitErr := persist(ctx, &ev); emitErr != nil {
				execErr = emitErr
				break
			}
			deltas.observeCommitted(&ev)
			executed = append(executed, ev)
			e.notifyPresenceEvent(ctx, req, deadline, &presence, &ev)
		}
	}
	ended := &endedTurn{req: req, events: executed}
	end := e.endOf(turn.ContextErr(ctx), execErr)
	if end.cancelled {
		stopped := !durable.Preempted(ctx)
		if stopped {
			if e.deps.OnTurnCancel != nil {
				e.deps.OnTurnCancel(context.WithoutCancel(ctx), req)
			}
			outcome := turn.Outcome{TerminalKind: turn.EventKindTurnCancelled, ErrorCode: turn.ErrorCodeTurnCancelled}
			if err := e.journalPostTurn(context.WithoutCancel(ctx), scope, ended, outcome); err != nil {
				e.logger.ErrorContext(ctx, "post-turn record failed", "error", err, "turn_id", req.TurnID)
			}
		}
		e.notifyPresenceEnded(ctx, req, runtimechannelhost.PresenceEnd{Stopped: stopped})
		return ctx.Err()
	}
	final, err := e.journalFinalMessage(context.WithoutCancel(ctx), scope, ended, end)
	if err != nil {
		return err
	}
	speechRec, err := e.journalSpeechReply(context.WithoutCancel(ctx), scope, req, &final)
	if err != nil {
		return err
	}
	var record deliveryRecord
	if speechRec.Failed {
		record = deliveryRecord{Outcome: deliveryFailed, Code: turn.ErrorCodeDeliveryFailed, Detail: speechRec.Detail}
	} else {
		final.Audio = speechRec.Audio
		record, err = e.journalDelivery(context.WithoutCancel(ctx), scope, req, &final)
		if err != nil {
			return err
		}
	}
	terminalKind, terminalPayload := final.terminal(e.agentID(req), record)
	if err := e.journalPostTurn(context.WithoutCancel(ctx), scope, ended, turn.Outcome{TerminalKind: terminalKind, ErrorCode: end.code}); err != nil {
		return err
	}
	e.notifyPresenceEnded(ctx, req, runtimechannelhost.PresenceEnd{})
	terminal := &turn.Event{ID: req.TurnID + "-terminal", Kind: terminalKind, Payload: terminalPayload}
	if terminalKind == turn.EventKindTurnFailed {
		applyFailedEventMetadata(terminal, &failedMeta)
	}
	if err := persist(context.WithoutCancel(ctx), terminal); err != nil {
		return err
	}
	return e.releaseAndAdvance(context.WithoutCancel(ctx), scope, req)
}

const speechReplyAction = "speech_reply"

const deliveryAction = "delivery"

const postTurnAction = "post-turn"

func (e *Engine) journalPostTurn(ctx context.Context, scope *durable.TurnScope, done *endedTurn, outcome turn.Outcome) error {
	if e.deps.PostTurnHook == nil && e.deps.PostTurnOutcomeHook == nil && e.deps.CountTurn == nil {
		return nil
	}
	ran := false
	_, err := scope.Invocation().RunAction(ctx, postTurnAction, func(ctx context.Context) ([]byte, error) {
		ran = true
		if e.deps.PostTurnHook != nil {
			hookCtx := context.WithoutCancel(ctx)
			if hookErr := e.deps.PostTurnHook(hookCtx, done.req, done.events); hookErr != nil {
				e.logger.ErrorContext(hookCtx, "post-turn hook failed", "error", hookErr, "turn_id", done.req.TurnID)
			}
		}
		if e.deps.PostTurnOutcomeHook != nil {
			hookCtx := context.WithoutCancel(ctx)
			if hookErr := e.deps.PostTurnOutcomeHook(hookCtx, done.req, outcome, done.events); hookErr != nil {
				e.logger.ErrorContext(hookCtx, "post-turn outcome hook failed", "error", hookErr, "turn_id", done.req.TurnID)
			}
		}
		return []byte("{}"), nil
	})
	if err != nil {
		return codedError(turn.ErrorCodeStorageUnavailable, "failed to journal the post-turn work", err)
	}
	if ran && e.deps.CountTurn != nil {
		e.deps.CountTurn(context.WithoutCancel(ctx), done.req)
	}
	return nil
}

func (e *Engine) journalSpeechReply(ctx context.Context, scope *durable.TurnScope, req *turn.TurnRequest, final *finalMessage) (speechReplyRecord, error) {
	if !e.shouldSynthesizeSpeech(req, final) {
		return speechReplyRecord{}, nil
	}
	raw, err := scope.Invocation().RunAction(ctx, speechReplyAction, func(actionCtx context.Context) ([]byte, error) {
		return json.Marshal(e.runSpeechReply(actionCtx, req, final))
	})
	if err != nil {
		return speechReplyRecord{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to journal the speech reply", err)
	}
	var record speechReplyRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return speechReplyRecord{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to decode the speech reply", err)
	}
	return record, nil
}

func (e *Engine) journalDelivery(ctx context.Context, scope *durable.TurnScope, req *turn.TurnRequest, final *finalMessage) (deliveryRecord, error) {
	if req == nil || final == nil {
		return deliveryRecord{}, invalidArgument("turn delivery requires the request and its final message")
	}
	raw, err := scope.Invocation().RunAction(ctx, deliveryAction, func(ctx context.Context) ([]byte, error) {
		return json.Marshal(e.deliverOnce(ctx, req, final))
	})
	if err != nil {
		return deliveryRecord{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to journal the turn delivery", err)
	}
	var record deliveryRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return deliveryRecord{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to decode the turn delivery", err)
	}
	return record, nil
}

func (e *Engine) releaseAndAdvance(ctx context.Context, scope *durable.TurnScope, req *turn.TurnRequest) error {
	_, err := scope.Invocation().RunAction(ctx, "release", func(ctx context.Context) ([]byte, error) {
		if _, err := e.sessionStore.Release(ctx, req.SessionID, req.TurnID, runtimesessions.ReleaseOptions{CancelSteers: false}); err != nil {
			return nil, err
		}
		return []byte(`{}`), nil
	})
	e.advanceSession(ctx, req.SessionID)
	if err != nil {
		return codedError(turn.ErrorCodeStorageUnavailable, "failed to release durable turn", err)
	}
	return nil
}

func (e *Engine) sessionHoldsTurn(ctx context.Context, req *turn.TurnRequest) (bool, error) {
	status, err := e.sessionStore.Status(ctx, req.SessionID)
	if err != nil {
		return false, codedError(turn.ErrorCodeStorageUnavailable, "failed to read the durable session", err)
	}
	return status.Active != nil && status.Active.Descriptor.TurnID == req.TurnID, nil
}

const unheldTurnDetail = "turn is no longer held by its session"

func (e *Engine) refuseUnheldTurn(ctx context.Context, req *turn.TurnRequest) error {
	cancelled := &turn.Event{
		ID:            req.TurnID + "-cancel",
		SessionID:     req.SessionID,
		TurnID:        req.TurnID,
		Author:        req.PrincipalID,
		Kind:          turn.EventKindTurnCancelled,
		SchemaVersion: 1,
		Payload:       cancelledPayload(unheldTurnDetail, e.agentID(req)),
		CreatedAt:     time.Now().UTC(),
	}
	if _, _, err := e.events.UpsertEvent(context.WithoutCancel(ctx), cancelled); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist the refusal of an unheld turn", "error", err, "turn_id", req.TurnID)
	}
	return codedError(turn.ErrorCodeTurnCancelled, unheldTurnDetail, nil)
}

func (e *Engine) replayStoredToLive(ctx context.Context, t *turnState) {
	events, err := e.dedupe.ListTurnEvents(context.WithoutCancel(ctx), t.req.SessionID, t.turnID)
	if err != nil {
		e.logger.ErrorContext(ctx, "durable turn replay failed", "error", err, "turn_id", t.turnID)
		return
	}
	for i := range events {
		ev := events[i]
		e.broadcast(t, &ev)
	}
}

func (e *Engine) pollDurableTurn(ctx context.Context, t *turnState) {
	defer e.wg.Done()
	defer e.finishTurn(ctx, t)
	e.broadcast(t, &t.accepted)
	ref := durable.RunRef{Key: t.turnID}
	if !t.attached {
		if t.isDetached() {
			e.closeSubscribers(t)
			return
		}
		if ctx.Err() != nil {
			e.endCancelledTurn(ctx, t)
			return
		}
		desc := turnDescriptorFromRequest(&t.req)
		payload, err := json.Marshal(desc)
		if err != nil {
			e.failDurableStart(ctx, t, err)
			return
		}
		ref, err = e.durableRuntime.Start(ctx, durable.StartRequest{Handler: HandlerName, Key: t.turnID, Payload: payload})
		if err != nil {
			e.failDurableStart(ctx, t, err)
			return
		}
	}
	probeStatus := func() bool {
		status, err := e.durableRuntime.Status(ctx, ref)
		if err != nil {
			if errors.Is(err, durable.ErrUnknownRun) {
				e.failDurableStart(ctx, t, err)
				return true
			}
			e.logger.DebugContext(ctx, "durable turn status probe failed", "error", err, "turn_id", t.turnID)
			return false
		}
		switch status.State {
		case durable.RunSucceeded:
			e.settleSucceededTurn(ctx, t)
			e.replayStoredToLive(ctx, t)
			e.closeSubscribers(t)
			return true
		case durable.RunFailed, durable.RunCancelled:
			if e.recordRunEnd(ctx, t, &status) {
				e.releaseTurn(ctx, t, status.State == durable.RunCancelled)
				e.replayStoredToLive(ctx, t)
			}
			e.closeSubscribers(t)
			return true
		case durable.RunRunning, durable.RunSuspended:
			return false
		}
		return false
	}

	ticker := time.NewTicker(e.statusPoll)
	defer ticker.Stop()
	var wakeTimer *time.Timer
	var wakeTimerC <-chan time.Time
	wakeRetries := 0
	stopWakeTimer := func() {
		if wakeTimer != nil {
			if !wakeTimer.Stop() {
				select {
				case <-wakeTimer.C:
				default:
				}
			}
			wakeTimerC = nil
		}
	}
	defer stopWakeTimer()
	scheduleWakeRetry := func() {
		delay := min(durableWakeRetry, e.statusPoll)
		if delay <= 0 {
			return
		}
		if wakeTimer == nil {
			wakeTimer = time.NewTimer(delay)
		} else {
			stopWakeTimer()
			wakeTimer.Reset(delay)
		}
		wakeTimerC = wakeTimer.C
	}
	for {
		if t.isDetached() {
			e.closeSubscribers(t)
			return
		}
		select {
		case <-t.detach:
			e.closeSubscribers(t)
			return
		case <-ctx.Done():
			if t.isDetached() {
				e.closeSubscribers(t)
				return
			}
			e.cancelDurableTurn(ctx, t, ref)
			return
		case <-t.wake:
			if probeStatus() {
				return
			}
			wakeRetries = 0
			scheduleWakeRetry()
		case <-wakeTimerC:
			wakeTimerC = nil
			if probeStatus() {
				return
			}
			wakeRetries++
			if wakeRetries < maxDurableWakeRetries {
				scheduleWakeRetry()
			}
		case <-ticker.C:
			if probeStatus() {
				return
			}
		}
	}
}

func (e *Engine) closeSubscribers(t *turnState) {
	for sub := range t.subs {
		sub.closeEvents()
	}
}

func (e *Engine) recordRunEnd(ctx context.Context, t *turnState, status *durable.RunStatus) bool {
	ctx = context.WithoutCancel(ctx)
	events, err := e.dedupe.ListTurnEvents(ctx, t.req.SessionID, t.turnID)
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to read the events of an ended durable turn", "error", err, "turn_id", t.turnID)
		return false
	}
	if hasTerminalKind(events) {
		return true
	}
	var terminal *turn.Event
	if status.State == durable.RunCancelled {
		terminal = &turn.Event{
			ID:            t.turnID + "-cancel",
			SessionID:     t.req.SessionID,
			TurnID:        t.turnID,
			Author:        t.req.PrincipalID,
			Kind:          turn.EventKindTurnCancelled,
			SchemaVersion: 1,
			Payload:       cancelledPayload("turn cancelled", e.agentID(&t.req)),
			CreatedAt:     time.Now().UTC(),
		}
	} else {
		terminal = &turn.Event{
			ID:            t.turnID + "-terminal",
			SessionID:     t.req.SessionID,
			TurnID:        t.turnID,
			Author:        t.req.PrincipalID,
			Kind:          turn.EventKindTurnFailed,
			SchemaVersion: 1,
			Payload:       failedPayload(turn.ErrorCodeRuntimeInternal, cmp.Or(status.Detail, "durable turn run failed"), nil, e.agentID(&t.req)),
			CreatedAt:     time.Now().UTC(),
		}
	}
	if status.State == durable.RunCancelled {
		terminal.ID = t.turnID + "-cancel"
		terminal.Kind = turn.EventKindTurnCancelled
		terminal.Payload = cancelledPayload("turn cancelled", e.agentID(&t.req))
	}
	if _, _, err := e.events.UpsertEvent(ctx, terminal); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist the end of a durable turn", "error", err, "turn_id", t.turnID)
	}
	return true
}

func (e *Engine) cancelDurableTurn(ctx context.Context, t *turnState, ref durable.RunRef) {
	if t.isDetached() {
		e.closeSubscribers(t)
		return
	}
	if e.letGoOfEndedTurn(ctx, t) {
		return
	}
	if err := e.durableRuntime.Cancel(context.WithoutCancel(ctx), ref); err != nil {
		e.logger.DebugContext(ctx, "durable turn cancel failed", "error", err, "turn_id", t.turnID)
	}
	if e.letGoOfEndedTurn(ctx, t) {
		return
	}
	e.endCancelledTurn(ctx, t)
}

func (e *Engine) letGoOfEndedTurn(ctx context.Context, t *turnState) bool {
	events, err := e.dedupe.ListTurnEvents(context.WithoutCancel(ctx), t.req.SessionID, t.turnID)
	if err != nil || !hasTerminalKind(events) {
		return false
	}
	e.replayStoredToLive(ctx, t)
	e.closeSubscribers(t)
	e.releaseTurn(ctx, t, terminalKindOf(events) == turn.EventKindTurnCancelled)
	return true
}

func (e *Engine) endCancelledTurn(ctx context.Context, t *turnState) {
	cancelled := &turn.Event{
		ID:            t.turnID + "-cancel",
		SessionID:     t.req.SessionID,
		TurnID:        t.turnID,
		Author:        t.req.PrincipalID,
		Kind:          turn.EventKindTurnCancelled,
		SchemaVersion: 1,
		Payload:       cancelledPayload("turn cancelled", e.agentID(&t.req)),
		CreatedAt:     time.Now().UTC(),
	}
	if seq, _, err := e.events.UpsertEvent(context.WithoutCancel(ctx), cancelled); err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist turn cancellation", "error", err, "turn_id", t.turnID)
	} else {
		cancelled.Sequence = seq
	}
	e.broadcast(t, &t.accepted)
	e.broadcast(t, cancelled)
	e.publishLiveEvent(cancelled)
	e.closeSubscribers(t)
	e.releaseTurn(ctx, t, true)
}

func keepDeterministicSteerEventID(id string) bool {
	return strings.HasPrefix(id, "steer:") || strings.Contains(id, ":taint:steer-")
}

func terminalKindOf(events []turn.Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		if isTerminalKind(events[i].Kind) {
			return events[i].Kind
		}
	}
	return ""
}

func (e *Engine) failDurableStart(ctx context.Context, t *turnState, cause error) {
	terminal := &turn.Event{
		ID:            t.turnID + "-terminal",
		SessionID:     t.req.SessionID,
		TurnID:        t.turnID,
		Author:        t.req.PrincipalID,
		Kind:          turn.EventKindTurnFailed,
		SchemaVersion: 1,
		Payload:       failedPayload(turn.ErrorCodeStorageUnavailable, "durable turn did not start", cause, e.agentID(&t.req)),
		CreatedAt:     time.Now().UTC(),
	}
	seq, ended, err := e.events.UpsertEvent(context.WithoutCancel(ctx), terminal)
	if err != nil {
		e.logger.ErrorContext(ctx, "runtime failed to persist turn start failure", "error", err, "turn_id", t.turnID)
	} else {
		terminal.Sequence = seq
	}
	if !ended {
		failure := e.startFailureMessage(context.WithoutCancel(ctx), &t.req, turn.ErrorCodeStorageUnavailable, "durable turn did not start")
		e.deliverOnce(context.WithoutCancel(ctx), &t.req, &failure)
	}
	e.broadcast(t, &t.accepted)
	e.broadcast(t, terminal)
	e.publishLiveEvent(terminal)
	e.closeSubscribers(t)
	e.releaseTurn(ctx, t, false)
}
