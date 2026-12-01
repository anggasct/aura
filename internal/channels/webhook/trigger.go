package webhook

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

const (
	triggerProducer              = "webhook.trigger"
	triggerPriorityInfo          = "info"
	triggerPriorityWarning       = "warning"
	triggerDefaultDest           = "default"
	defaultMaxConcurrentTriggers = 8
)

type TriggerNotifyRequest struct {
	Producer         string
	Key              string
	Priority         string
	DestinationAlias string
	Text             string
	Tainted          bool
}

type TriggerNotifier interface {
	Notify(ctx context.Context, req *TriggerNotifyRequest) error
}

type TriggerHandlerDeps struct {
	Routes                  []platformwebhook.TriggerRoute
	Evaluator               trigger.Evaluator
	Sessions                SessionStore
	Events                  platformwebhook.EventLister
	Executions              ExecutionStore
	Runtime                 turn.AgentRuntime
	Notifier                TriggerNotifier
	DefaultAlertDestination string
	MaxConcurrent           int
	Retention               time.Duration
	Clock                   func() time.Time
	Logger                  *slog.Logger
	Recorder                *telemetry.WebhookRecorder
}

type keyedLocks struct {
	mu      sync.Mutex
	entries map[string]chan struct{}
}

func (l *keyedLocks) acquire(ctx context.Context, key string) error {
	for {
		l.mu.Lock()
		ch, busy := l.entries[key]
		if !busy {
			if l.entries == nil {
				l.entries = make(map[string]chan struct{})
			}
			l.entries[key] = make(chan struct{})
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *keyedLocks) release(key string) {
	l.mu.Lock()
	if ch, ok := l.entries[key]; ok {
		delete(l.entries, key)
		close(ch)
	}
	l.mu.Unlock()
}

type TriggerEventHandler struct {
	locks            keyedLocks
	sem              chan struct{}
	routes           []platformwebhook.TriggerRoute
	evaluator        trigger.Evaluator
	sessions         SessionStore
	executions       ExecutionStore
	backend          turn.AgentRuntime
	notifier         TriggerNotifier
	defaultAlertDest string
	retention        time.Duration
	clock            func() time.Time
	logger           *slog.Logger
	recorder         *telemetry.WebhookRecorder
	reconciler       *platformwebhook.Reconciler
	drains           sync.WaitGroup
}

var _ EventHandler = (*TriggerEventHandler)(nil)

func NewTriggerEventHandler(deps *TriggerHandlerDeps) (*TriggerEventHandler, error) {
	if deps == nil {
		return nil, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidArgument, "trigger handler deps must not be nil")
	}
	if deps.Evaluator == nil {
		return nil, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidArgument, "trigger evaluator must not be nil")
	}
	if deps.Sessions == nil || deps.Events == nil || deps.Executions == nil || deps.Runtime == nil {
		return nil, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidArgument, "trigger handler requires sessions, events, executions, and runtime")
	}
	if deps.Retention <= 0 {
		return nil, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidArgument, "replay retention must be positive")
	}
	clock := deps.Clock
	if clock == nil {
		clock = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	maxConcurrent := deps.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxConcurrentTriggers
	}
	reconciler, err := platformwebhook.NewReconciler(&platformwebhook.ReconcilerDeps{
		Events:     deps.Events,
		Executions: deps.Executions,
		Clock:      clock,
		EventPage:  platformwebhook.DefaultReconcileEventPage,
	})
	if err != nil {
		return nil, err
	}
	return &TriggerEventHandler{
		sem:              make(chan struct{}, maxConcurrent),
		routes:           slices.Clone(deps.Routes),
		evaluator:        deps.Evaluator,
		sessions:         deps.Sessions,
		executions:       deps.Executions,
		backend:          deps.Runtime,
		notifier:         deps.Notifier,
		defaultAlertDest: deps.DefaultAlertDestination,
		retention:        deps.Retention,
		clock:            clock,
		logger:           logger,
		recorder:         deps.Recorder,
		reconciler:       reconciler,
	}, nil
}

func (h *TriggerEventHandler) matchRoute(keyID, eventType string) (*platformwebhook.TriggerRoute, bool) {
	var fallback *platformwebhook.TriggerRoute
	for i := range h.routes {
		r := &h.routes[i]
		if r.KeyID != keyID {
			continue
		}
		if r.EventType == eventType && eventType != "" {
			return r, true
		}
		if r.EventType == "" && fallback == nil {
			fallback = r
		}
	}
	if fallback != nil {
		return fallback, true
	}
	return nil, false
}

func (h *TriggerEventHandler) acquireEventLocks(ctx context.Context, keyID, eventID, nonce string) (func(), error) {
	eventKey := "e:" + keyID + "\x00" + eventID
	nonceKey := "n:" + keyID + "\x00" + nonce
	if err := h.locks.acquire(ctx, eventKey); err != nil {
		return nil, err
	}
	if err := h.locks.acquire(ctx, nonceKey); err != nil {
		h.locks.release(eventKey)
		return nil, err
	}
	return func() {
		h.locks.release(nonceKey)
		h.locks.release(eventKey)
	}, nil
}

func (h *TriggerEventHandler) evaluateBounded(ctx context.Context, spec *trigger.Spec, input *trigger.Input) (trigger.Outcome, error) {
	select {
	case h.sem <- struct{}{}:
	case <-ctx.Done():
		return trigger.Outcome{}, ctx.Err()
	}
	defer func() { <-h.sem }()
	return h.evaluator.Evaluate(ctx, spec, input), nil
}

func (h *TriggerEventHandler) Handle(ctx context.Context, event *platformwebhook.AcceptedEvent) (handled bool, ref platformwebhook.ExecutionRef, err error) {
	if event == nil {
		return false, platformwebhook.ExecutionRef{}, nil
	}
	route, matched := h.matchRoute(event.KeyID, event.Envelope.EventType)
	if !matched {
		return false, platformwebhook.ExecutionRef{}, nil
	}

	release, lockErr := h.acquireEventLocks(ctx, event.KeyID, event.Envelope.EventID, event.Nonce)
	if lockErr != nil {
		return true, platformwebhook.ExecutionRef{}, lockErr
	}
	defer release()

	if prevRef, replayErr := h.replayIdentical(ctx, event); replayErr != nil || prevRef != (platformwebhook.ExecutionRef{}) {
		return true, prevRef, replayErr
	}

	now := h.clock().UTC()
	executionID, err := newWebhookID("whex_")
	if err != nil {
		return true, platformwebhook.ExecutionRef{}, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be created")
	}

	mode := route.Mode
	if mode == "" {
		mode = trigger.ModeLLMTurn
	}
	spec := &trigger.Spec{
		SkillID:        route.SkillID,
		Script:         route.Script,
		ScriptSHA256:   route.ScriptSHA256,
		Mode:           mode,
		Timeout:        time.Duration(route.Timeout),
		AlertOnFailure: route.AlertOnFailure,
	}
	input := &trigger.Input{
		Source:    "webhook",
		ID:        executionID,
		KeyID:     event.KeyID,
		EventID:   event.Envelope.EventID,
		EventType: event.Envelope.EventType,
		Timestamp: now,
		Body:      rawJSONBody(event.Body),
	}

	outcome, evalErr := h.evaluateBounded(ctx, spec, input)
	if evalErr != nil {
		return true, platformwebhook.ExecutionRef{}, evalErr
	}
	switch outcome.Status {
	case trigger.StatusNoop:
		ref, err = h.finishTurnless(ctx, event, executionID, platformwebhook.StateNoop, "", trigger.StatusNoop, now)
		return true, ref, err
	case trigger.StatusTriggered:
		if mode == trigger.ModeDirectBroadcast {
			ref, err = h.finishDirectBroadcast(ctx, event, route, executionID, &outcome, now)
			return true, ref, err
		}
		ref, err = h.finishLLMTurn(ctx, event, executionID, &outcome, now)
		return true, ref, err
	default:
		errCode := "trigger_failed:" + sanitizeTriggerCode(outcome.ErrorCode)
		ref, err = h.finishTurnless(ctx, event, executionID, platformwebhook.StateScriptFailed, errCode, trigger.StatusScriptFailed, now)
		if err == nil && ref.ExecutionID == executionID && route.AlertOnFailure && h.notifier != nil {
			dest := cmp.Or(route.Destination, h.defaultAlertDest, triggerDefaultDest)
			if notifyErr := h.notifier.Notify(ctx, &TriggerNotifyRequest{
				Producer:         triggerProducer,
				Key:              triggerNotifyKey("webhook:trigger_failed:", event.KeyID, event.Envelope.EventID),
				Priority:         triggerPriorityWarning,
				DestinationAlias: dest,
				Text:             fmt.Sprintf("Webhook trigger for key %q failed (%s).", event.KeyID, errCode),
				Tainted:          true,
			}); notifyErr != nil {
				h.logger.WarnContext(ctx, "webhook trigger failure alert failed", "component", "webhook", "key_id", event.KeyID, "error", notifyErr)
			}
		}
		return true, ref, err
	}
}

func (h *TriggerEventHandler) finishTurnless(ctx context.Context, event *platformwebhook.AcceptedEvent, executionID, state, errorCode, metricResult string, now time.Time) (platformwebhook.ExecutionRef, error) {
	execRow := &platformwebhook.Execution{
		ID:         executionID,
		KeyID:      event.KeyID,
		EventID:    event.Envelope.EventID,
		Nonce:      event.Nonce,
		BodyDigest: event.BodyDigest,
		State:      state,
		ErrorCode:  errorCode,
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now.Add(h.retention),
	}
	if err := h.executions.InsertExecution(ctx, execRow); err != nil {
		if fault.HasCode(err, platformwebhook.ErrorCodeExecutionConflict) {
			return h.replayIdentical(ctx, event)
		}
		return platformwebhook.ExecutionRef{}, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be created")
	}
	h.recorder.RecordTrigger(ctx, metricResult)
	return platformwebhook.ExecutionRef{ExecutionID: executionID}, nil
}

func (h *TriggerEventHandler) finishDirectBroadcast(ctx context.Context, event *platformwebhook.AcceptedEvent, route *platformwebhook.TriggerRoute, executionID string, outcome *trigger.Outcome, now time.Time) (platformwebhook.ExecutionRef, error) {
	state := platformwebhook.StateCompleted
	errCode := ""
	if h.notifier == nil {
		state = platformwebhook.StateFailed
		errCode = "notify_failed:unconfigured"
	} else {
		notifyErr := h.notifier.Notify(ctx, &TriggerNotifyRequest{
			Producer:         triggerProducer,
			Key:              triggerNotifyKey("webhook:trigger:", event.KeyID, event.Envelope.EventID),
			Priority:         triggerPriorityInfo,
			DestinationAlias: route.Destination,
			Text:             trigger.FormatBroadcastText(outcome),
			Tainted:          true,
		})
		if notifyErr != nil {
			state = platformwebhook.StateFailed
			errCode = sanitizeWebhookNotifyErrorCode(notifyErr)
			h.logger.WarnContext(ctx, "webhook direct_broadcast notification failed", "component", "webhook", "key_id", event.KeyID, "error_code", errCode, "error", notifyErr)
		}
	}
	return h.finishTurnless(ctx, event, executionID, state, errCode, trigger.StatusTriggered, now)
}

func (h *TriggerEventHandler) finishLLMTurn(ctx context.Context, event *platformwebhook.AcceptedEvent, executionID string, outcome *trigger.Outcome, now time.Time) (platformwebhook.ExecutionRef, error) {
	turnID, err := newWebhookID("turn_")
	if err != nil {
		return platformwebhook.ExecutionRef{}, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be created")
	}
	sessionID, err := newWebhookID("sess_")
	if err != nil {
		return platformwebhook.ExecutionRef{}, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be created")
	}
	if err := h.createSession(ctx, sessionID, event.KeyID, now); err != nil {
		return platformwebhook.ExecutionRef{}, err
	}
	execRow := &platformwebhook.Execution{
		ID:         executionID,
		KeyID:      event.KeyID,
		EventID:    event.Envelope.EventID,
		Nonce:      event.Nonce,
		BodyDigest: event.BodyDigest,
		TurnID:     turnID,
		SessionID:  sessionID,
		State:      platformwebhook.StateAccepted,
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now.Add(h.retention),
	}
	if err := h.executions.InsertExecution(ctx, execRow); err != nil {
		if fault.HasCode(err, platformwebhook.ErrorCodeExecutionConflict) {
			return h.replayIdentical(ctx, event)
		}
		return platformwebhook.ExecutionRef{}, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be created")
	}

	turnRequest := TurnRequest(sessionID, turnID, event)
	turnRequest.Parts = append(turnRequest.Parts, runtimeingress.InputPart{
		Text: trigger.FormatPromptBlock("webhook:"+event.KeyID, outcome),
	})
	turnRequest.InputTainted = true
	turnRequest.InputTaintSource = turn.TaintSourceTriggerPayload

	next, stop, err := startTurn(context.WithoutCancel(ctx), h.backend, turnRequest)
	if err != nil {
		h.logger.WarnContext(ctx, "webhook runtime refused triggered turn", "component", "webhook", "key_id", event.KeyID, "error", err)
		_ = h.executions.DeleteExecution(context.WithoutCancel(ctx), executionID)
		return platformwebhook.ExecutionRef{}, platformwebhook.Errorf(platformwebhook.ErrorCodeRuntimeOverloaded, "runtime did not accept the turn")
	}
	h.drains.Go(func() { h.drain(context.WithoutCancel(ctx), executionID, next, stop) })
	h.recorder.RecordTrigger(ctx, trigger.StatusTriggered)
	return platformwebhook.ExecutionRef{ExecutionID: executionID, TurnID: turnID}, nil
}

func (h *TriggerEventHandler) replayIdentical(ctx context.Context, event *platformwebhook.AcceptedEvent) (platformwebhook.ExecutionRef, error) {
	empty := platformwebhook.ExecutionRef{}
	previous, found, err := h.executions.ExecutionByNonce(ctx, event.KeyID, event.Nonce)
	if err != nil {
		return empty, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be read")
	}
	if !found {
		previous, found, err = h.executions.ExecutionByEvent(ctx, event.KeyID, event.Envelope.EventID)
		if err != nil {
			return empty, platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be read")
		}
		if !found {
			return empty, nil
		}
	}
	if previous.BodyDigest != event.BodyDigest {
		return empty, platformwebhook.Errorf(platformwebhook.ErrorCodeReplayConflict, "identity was already used with different content")
	}
	if previous.State == platformwebhook.StateAccepted || previous.State == platformwebhook.StateRunning {
		if _, reconcileErr := h.reconciler.Reconcile(ctx, &previous); reconcileErr != nil {
			h.logger.WarnContext(ctx, "webhook trigger replay reconcile failed",
				"component", "webhook",
				"key_id", event.KeyID,
				"error", reconcileErr,
			)
		}
	}
	return platformwebhook.ExecutionRef{ExecutionID: previous.ID, TurnID: previous.TurnID}, nil
}

func triggerNotifyKey(prefix, keyID, eventID string) string {
	sum := sha256.Sum256([]byte(keyID + "\x00" + eventID))
	return prefix + hex.EncodeToString(sum[:])
}

func (h *TriggerEventHandler) createSession(ctx context.Context, sessionID, keyID string, now time.Time) error {
	err := h.sessions.Create(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   "webhook:" + keyID,
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionIDConflict {
			return nil
		}
		return platformwebhook.Errorf(platformwebhook.ErrorCodeInvalidRequest, "execution identity could not be created")
	}
	return nil
}

func (h *TriggerEventHandler) drain(ctx context.Context, executionID string, next turnStep, stop func()) {
	defer stop()
	var derivation platformwebhook.ExecutionDerivation
	for {
		event, err, ok := next()
		if !ok || err != nil {
			return
		}
		outcome, terminal := derivation.Next(&event)
		if terminal && event.ID == "" {
			return
		}
		if _, writeErr := h.reconciler.Write(ctx, executionID, &outcome); writeErr != nil {
			h.logger.WarnContext(ctx, "webhook triggered state transition failed", "component", "webhook", "state", outcome.State, "error", writeErr)
		}
		if terminal {
			return
		}
	}
}

func (h *TriggerEventHandler) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		h.drains.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func rawJSONBody(body []byte) json.RawMessage {
	if len(body) == 0 {
		return nil
	}
	if json.Valid(body) {
		return json.RawMessage(body)
	}
	encoded, err := json.Marshal(string(body))
	if err != nil {
		return nil
	}
	return json.RawMessage(encoded)
}

func sanitizeTriggerCode(code string) string {
	if isValidSafeCode(code) {
		return code
	}
	return "unknown"
}

func sanitizeWebhookNotifyErrorCode(err error) string {
	code, ok := fault.CodeString(err)
	if !ok || !isValidSafeCode(code) {
		return "notify_failed:unknown"
	}
	return "notify_failed:" + code
}

func isValidSafeCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	first := code[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for i := 1; i < len(code); i++ {
		c := code[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}
