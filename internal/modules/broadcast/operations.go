package broadcast

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ReconcileActionProbe    = "probe"
	ReconcileActionMarkSent = "mark_sent"
	ReconcileActionResend   = "resend"
	ReconcileActionAbandon  = "abandon"

	agentNoticeProducerPrefix   = "agent-notice:"
	cliNoticeProducer           = "cli-notify"
	resendProducer              = "broadcast-reconcile"
	sessionLabelIDRunes         = 8
	maxSessionProducerRunes     = maxProducerRunes - len(agentNoticeProducerPrefix)
	maxReconcileReasonBytes     = 512
	noticeWindow                = time.Hour
	maxInFlightNotices          = 256
	safeErrorOperatorAbandoned  = "broadcast_operator_abandoned"
	safeErrorOperatorSuperseded = "broadcast_operator_superseded"
)

type EffectReconciler interface {
	GetIntent(ctx context.Context, id string) (*effect.Intent, error)
	Reconcile(ctx context.Context, id string, provider effect.Provider) (*effect.Intent, error)
	ClaimExpired(ctx context.Context, id string) (bool, error)
	ResolveByOperator(ctx context.Context, req *effect.OperatorResolutionRequest) (*effect.Intent, error)
}

type OperationDeps struct {
	Config          Config
	Store           *SQLiteStore
	Broadcaster     *Broadcaster
	Runtime         durable.Runtime
	Clock           durable.Clock
	Effects         func() (EffectReconciler, error)
	EffectProviders func() (map[string]effect.Provider, error)
	Logger          *slog.Logger
	Observer        Observer
}

type inFlightNotice struct {
	producer string
	at       time.Time
}

type Operations struct {
	config          atomic.Pointer[Config]
	store           *SQLiteStore
	broadcaster     *Broadcaster
	runtime         durable.Runtime
	clock           durable.Clock
	effects         func() (EffectReconciler, error)
	effectProviders func() (map[string]effect.Provider, error)
	logger          *slog.Logger
	observer        Observer

	noticeMu sync.Mutex
	inFlight map[string]inFlightNotice
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast operation deps need a store")
	}
	clock := deps.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	ops := &Operations{
		store:           deps.Store,
		broadcaster:     deps.Broadcaster,
		runtime:         deps.Runtime,
		clock:           clock,
		effects:         deps.Effects,
		effectProviders: deps.EffectProviders,
		logger:          logger,
		observer:        deps.Observer,
		inFlight:        map[string]inFlightNotice{},
	}
	cfgCopy := deps.Config
	ops.config.Store(&cfgCopy)
	return ops, nil
}

func (o *Operations) ApplyConfig(cfg *Config) {
	if o == nil || cfg == nil {
		return
	}
	cfgCopy := *cfg
	o.config.Store(&cfgCopy)
}

func (o *Operations) currentConfig() Config {
	if o == nil {
		return Default()
	}
	if cfg := o.config.Load(); cfg != nil {
		return *cfg
	}
	return Default()
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationNotify, Handle: o.notify, RateLimit: o.rateLimitNotice},
		{ID: operationReconcile, Handle: o.reconcile},
		{ID: operationStatus, Handle: o.status},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func notPerformedModule(code ErrorCode, err error) error {
	return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
}

func notPerformedUnavailable(err error, detail string) error {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return notPerformedModule(code, err)
	}
	return notPerformedModule(ErrorCodeUnavailable, fault.Wrap(ErrorCodeUnavailable, detail, err))
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func sessionBucket(sessionID string) string {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return "unknown"
	}
	if rest, ok := strings.CutPrefix(trimmed, "cron:"); ok {
		if jobID, _, hasFire := strings.Cut(rest, ":"); hasFire && jobID != "" {
			return "cron:" + jobID
		}
	}
	return trimmed
}

func agentNoticeProducer(bucket string) string {
	cleaned := sanitizeLabelToken(bucket)
	if cleaned == "" {
		cleaned = "unknown"
	}
	if len([]rune(cleaned)) <= maxSessionProducerRunes {
		return agentNoticeProducerPrefix + cleaned
	}
	sum := sha256.Sum256([]byte(bucket))
	return agentNoticeProducerPrefix + "sha256:" + hex.EncodeToString(sum[:16])
}

func sanitizeLabelToken(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, value)
}

func sessionLabel(caller *operation.Caller) string {
	origin := cmp.Or(sanitizeLabelToken(caller.Origin), "unknown")
	id := sanitizeLabelToken(caller.SessionID)
	runes := []rune(id)
	if len(runes) > sessionLabelIDRunes {
		id = string(runes[:sessionLabelIDRunes])
	}
	if id == "" {
		return origin
	}
	return origin + "/" + id
}

func formatAgentNotice(caller *operation.Caller, message string) (text string, tainted bool) {
	if !caller.ContentTaintTracked {
		return fmt.Sprintf("From Aura, session %s; the conversation may have read untrusted content:\n%s",
			sessionLabel(caller), turn.QuoteUntrusted(message)), true
	}
	if caller.Tainted {
		return "From a conversation that read untrusted content:\n" + turn.QuoteUntrusted(message), true
	}
	return message, false
}

func (o *Operations) noticeLimits() (globalCap, sessionCap int) {
	cfg := o.currentConfig()
	globalCap = cmp.Or(cfg.AgentNoticesPerHour, DefaultAgentNoticesPerHour)
	sessionCap = cmp.Or(cfg.AgentNoticesPerSessionHour, DefaultAgentNoticesPerSessionHour)
	if sessionCap > globalCap {
		sessionCap = globalCap
	}
	return globalCap, sessionCap
}

func noticeKey(producer, key string) string {
	return producer + "\x00" + key
}

func (o *Operations) releaseInFlight(producer, key string) {
	if key == "" {
		return
	}
	o.noticeMu.Lock()
	delete(o.inFlight, noticeKey(producer, key))
	o.noticeMu.Unlock()
}

func (o *Operations) rateLimitNotice(ctx context.Context, call *operation.Call) error {
	if call == nil || call.Caller.Surface != operation.SurfaceAgent {
		return nil
	}
	o.noticeMu.Lock()
	defer o.noticeMu.Unlock()

	now := o.clock.Now().UTC()
	cutoff := now.Add(-noticeWindow)
	for fk, entry := range o.inFlight {
		if !entry.at.After(cutoff) {
			delete(o.inFlight, fk)
		}
	}
	producer := agentNoticeProducer(sessionBucket(call.Caller.SessionID))
	key := call.IdempotencyKey
	if key != "" {
		if _, ok := o.inFlight[noticeKey(producer, key)]; ok {
			return nil
		}
	}
	entries, err := o.store.ListAgentNoticesSince(ctx, agentNoticeProducerPrefix, cutoff)
	if err != nil {
		return moduleFailure(err)
	}
	seen := make(map[string]string, len(entries)+len(o.inFlight))
	for i := range entries {
		if entries[i].Producer == producer && key != "" && entries[i].IdempotencyKey == key {
			return nil
		}
		seen[noticeKey(entries[i].Producer, entries[i].IdempotencyKey)] = entries[i].Producer
	}
	for fk, entry := range o.inFlight {
		seen[fk] = entry.producer
	}
	globalCount := len(seen)
	sessionCount := 0
	for _, entryProducer := range seen {
		if entryProducer == producer {
			sessionCount++
		}
	}
	globalCap, sessionCap := o.noticeLimits()
	if sessionCount >= sessionCap {
		return operation.NewError(operation.ErrorCodeRateLimited, fmt.Sprintf("agent notice limit reached for this session (%d per hour)", sessionCap))
	}
	if globalCount >= globalCap {
		return operation.NewError(operation.ErrorCodeRateLimited, fmt.Sprintf("agent notice limit reached (%d per hour)", globalCap))
	}
	if key != "" && len(o.inFlight) < maxInFlightNotices {
		o.inFlight[noticeKey(producer, key)] = inFlightNotice{producer: producer, at: now}
	}
	return nil
}

type notifyInput struct {
	Message  string `json:"message"`
	Priority string `json:"priority"`
}

func (o *Operations) notify(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call.Caller.Surface == operation.SurfaceAgent {
		producer := agentNoticeProducer(sessionBucket(call.Caller.SessionID))
		defer o.releaseInFlight(producer, call.IdempotencyKey)
	}
	var in notifyInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	message := strings.TrimSpace(in.Message)
	if message == "" {
		return operation.Result{}, usage("message must not be blank")
	}
	var alias, route string
	if o.broadcaster != nil {
		alias, route = o.broadcaster.OwnerRoute()
	}
	if alias == "" || route == "" {
		cfg := o.currentConfig()
		alias, route = cfg.OwnerRoute()
	}
	if alias == "" || route == "" {
		return operation.Result{}, notPerformedModule(ErrorCodeCapabilityUnavailable,
			fault.New(ErrorCodeCapabilityUnavailable, "no owner destination is configured"))
	}
	if o.broadcaster == nil {
		return operation.Result{}, notPerformedModule(ErrorCodeCapabilityUnavailable,
			fault.New(ErrorCodeCapabilityUnavailable, "broadcaster is not available"))
	}
	if _, err := o.broadcaster.Resolve(alias); err != nil {
		code, ok := fault.CodeOf[ErrorCode](err)
		if !ok {
			code = ErrorCodeCapabilityUnavailable
		}
		return operation.Result{}, notPerformedModule(code, err)
	}

	producer := cliNoticeProducer
	idempotencyKey := "cli-" + rand.Text()
	text := message
	tainted := false
	if call.Caller.Surface == operation.SurfaceAgent {
		producer = agentNoticeProducer(sessionBucket(call.Caller.SessionID))
		idempotencyKey = cmp.Or(call.IdempotencyKey, "agent-"+rand.Text())
		text, tainted = formatAgentNotice(&call.Caller, message)
	}
	contentBytes, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return operation.Result{}, err
	}
	item, _, err := o.broadcaster.Submit(ctx, &Notification{
		Producer:         producer,
		IdempotencyKey:   idempotencyKey,
		Priority:         in.Priority,
		DestinationAlias: alias,
		ContentJSON:      string(contentBytes),
		CreatedAt:        o.clock.Now().UTC(),
		Tainted:          tainted,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":          item.ID,
		"priority":    item.Priority,
		"destination": item.DestinationAlias,
		"state":       item.State,
		"not_before":  item.NotBefore.UTC().Format(time.RFC3339),
	})
}

type statusInput struct {
	State       string `json:"state"`
	ShowContent bool   `json:"show_content"`
	Limit       int    `json:"limit"`
}

type statusRow struct {
	ID          string `json:"id"`
	Producer    string `json:"producer"`
	Priority    string `json:"priority"`
	Destination string `json:"destination"`
	State       string `json:"state"`
	NotBefore   string `json:"not_before"`
	Attempts    int64  `json:"attempts"`
	Effect      string `json:"effect,omitempty"`
	Age         string `json:"age"`
	Content     string `json:"content,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	Tainted     bool   `json:"tainted,omitempty"`
}

func parseStateFilter(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	states := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		state := strings.TrimSpace(part)
		if !validBroadcastState(state) {
			return nil, usage(fmt.Sprintf("state %q is not a valid broadcast state", state))
		}
		if seen[state] {
			continue
		}
		seen[state] = true
		states = append(states, state)
	}
	return states, nil
}

func (o *Operations) status(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in statusInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	states, err := parseStateFilter(in.State)
	if err != nil {
		return operation.Result{}, err
	}
	items, err := o.store.ListItems(ctx, states, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	now := o.clock.Now().UTC()
	rows := make([]statusRow, 0, len(items))
	for i := range items {
		item := &items[i]
		row := statusRow{
			ID:          item.ID,
			Producer:    item.Producer,
			Priority:    item.Priority,
			Destination: item.DestinationAlias,
			State:       item.State,
			NotBefore:   item.NotBefore.UTC().Format(time.RFC3339),
			Attempts:    item.AttemptCount,
			Effect:      item.EffectID,
			Age:         now.Sub(item.CreatedAt.UTC()).Round(time.Second).String(),
			CreatedAt:   item.CreatedAt.UTC().Format(time.RFC3339),
			Tainted:     item.Tainted,
		}
		if in.ShowContent {
			row.Content = item.ContentJSON
		}
		rows = append(rows, row)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type reconcileInput struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

type reconcileRequest struct {
	id     string
	action string
	reason string
}

type reconcileOutput struct {
	ID       string `json:"id"`
	Result   string `json:"result"`
	State    string `json:"state"`
	EffectID string `json:"effect_id,omitempty"`
	ResendID string `json:"resend_id,omitempty"`
}

type operatorReconcileCall struct {
	item    *FullItem
	action  string
	reason  string
	ownerID string
}

type operatorActionSpec struct {
	targetState   string
	resultText    string
	succeeded     bool
	safeErrorCode string
}

func operatorSpecFor(action string) operatorActionSpec {
	switch action {
	case ReconcileActionMarkSent:
		return operatorActionSpec{
			targetState: StateSucceeded,
			resultText:  "marked sent",
			succeeded:   true,
		}
	case ReconcileActionAbandon:
		return operatorActionSpec{
			targetState:   StateFailed,
			resultText:    "abandoned",
			safeErrorCode: safeErrorOperatorAbandoned,
		}
	default:
		return operatorActionSpec{
			targetState:   StateCancelled,
			resultText:    "resent",
			safeErrorCode: safeErrorOperatorSuperseded,
		}
	}
}

func validateReconcileInput(in *reconcileInput) (reconcileRequest, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return reconcileRequest{}, usage("broadcast id must not be blank")
	}
	action := cmp.Or(strings.TrimSpace(in.Action), ReconcileActionProbe)
	reason := strings.TrimSpace(in.Reason)
	switch action {
	case ReconcileActionProbe:
		if in.Reason != "" {
			return reconcileRequest{}, usage("reason is only allowed with mark_sent, resend, or abandon")
		}
	case ReconcileActionMarkSent, ReconcileActionResend, ReconcileActionAbandon:
		if reason == "" {
			return reconcileRequest{}, usage(fmt.Sprintf("reason is required for action %q", action))
		}
		if len([]byte(reason)) > maxReconcileReasonBytes {
			return reconcileRequest{}, usage(fmt.Sprintf("reason exceeds %d bytes", maxReconcileReasonBytes))
		}
	default:
		return reconcileRequest{}, usage(fmt.Sprintf("unknown reconcile action %q", action))
	}
	return reconcileRequest{id: id, action: action, reason: reason}, nil
}

func reconcileFailure(err error) error {
	if code, ok := fault.CodeOf[effect.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[effect.ErrorCode](err))
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return notPerformedModule(code, err)
	}
	return notPerformedUnavailable(err, "broadcast reconcile failed")
}

func (o *Operations) loadEffectReconciler() (EffectReconciler, error) {
	if o.effects == nil {
		return nil, notPerformedModule(ErrorCodeInvalidArgument,
			fault.New(ErrorCodeInvalidArgument, "broadcast effect reconciler is not configured"))
	}
	reconciler, err := o.effects()
	if err != nil {
		return nil, notPerformedUnavailable(err, "broadcast effect reconciler unavailable")
	}
	if reconciler == nil {
		return nil, notPerformedModule(ErrorCodeInvalidArgument,
			fault.New(ErrorCodeInvalidArgument, "broadcast effect reconciler must not be nil"))
	}
	return reconciler, nil
}

func (o *Operations) reconcile(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in reconcileInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	req, err := validateReconcileInput(&in)
	if err != nil {
		return operation.Result{}, err
	}
	item, found, err := o.store.Load(ctx, req.id)
	if err != nil {
		return operation.Result{}, notPerformedUnavailable(err, "load broadcast item failed")
	}
	if !found {
		return operation.Result{}, notPerformedModule(ErrorCodeNotFound,
			fault.New(ErrorCodeNotFound, fmt.Sprintf("broadcast %q not found", req.id)))
	}
	if req.action == ReconcileActionProbe {
		return o.reconcileProbe(ctx, &item)
	}
	return o.reconcileByOperator(ctx, &operatorReconcileCall{
		item:    &item,
		action:  req.action,
		reason:  req.reason,
		ownerID: cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), "owner"),
	})
}

func (o *Operations) reconcileProbe(ctx context.Context, item *FullItem) (operation.Result, error) {
	switch item.State {
	case StateUnknown:
		out, err := o.reconcileUnknown(ctx, item)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(out)
	case StateHeld, StateScheduled:
		if item.NotBefore.UTC().After(o.clock.Now().UTC()) {
			return operation.JSONResult(reconcileOutput{
				ID:       item.ID,
				Result:   fmt.Sprintf("no-op (not due until %s)", item.NotBefore.UTC().Format(time.RFC3339)),
				State:    item.State,
				EffectID: item.EffectID,
			})
		}
		if o.runtime == nil {
			return operation.Result{}, notPerformedModule(ErrorCodeUnavailable,
				fault.New(ErrorCodeUnavailable, "broadcast durable runtime is not configured"))
		}
		if err := ResumeItemRun(ctx, o.runtime, item.ID); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(reconcileOutput{
			ID:       item.ID,
			Result:   "run started",
			State:    item.State,
			EffectID: item.EffectID,
		})
	default:
		return operation.JSONResult(reconcileOutput{
			ID:       item.ID,
			Result:   fmt.Sprintf("no-op (state %s)", item.State),
			State:    item.State,
			EffectID: item.EffectID,
		})
	}
}

func (o *Operations) reconcileUnknown(ctx context.Context, item *FullItem) (reconcileOutput, error) {
	if item.EffectID == "" {
		return reconcileOutput{ID: item.ID, Result: "unchanged (no linked effect)", State: StateUnknown}, nil
	}
	reconciler, err := o.loadEffectReconciler()
	if err != nil {
		return reconcileOutput{}, err
	}
	intent, err := reconciler.GetIntent(ctx, item.EffectID)
	if err != nil {
		return reconcileOutput{}, notPerformedUnavailable(err, "load broadcast effect intent failed")
	}
	if intent.State == effect.StateStarted {
		claimed, claimErr := reconciler.ClaimExpired(ctx, item.EffectID)
		if claimErr != nil {
			return reconcileOutput{}, notPerformedUnavailable(claimErr, "claim expired broadcast effect failed")
		}
		intent, err = reconciler.GetIntent(ctx, item.EffectID)
		if err != nil {
			return reconcileOutput{}, notPerformedUnavailable(err, "load broadcast effect intent failed")
		}
		if !claimed && intent.State == effect.StateStarted {
			return reconcileOutput{
				ID:       item.ID,
				Result:   fmt.Sprintf("unchanged (%s)", effect.ErrorCodeInProgress),
				State:    StateUnknown,
				EffectID: item.EffectID,
			}, nil
		}
	}
	switch intent.State {
	case effect.StateSucceeded:
		return o.settleUnknownProbe(ctx, &probeSettlement{itemID: item.ID, state: StateSucceeded, effectID: intent.ID})
	case effect.StateFailed:
		return o.settleUnknownProbe(ctx, &probeSettlement{itemID: item.ID, state: StateFailed, effectID: intent.ID})
	case effect.StateUnknown:
		return o.probeUnknownEffect(ctx, &unknownProbeTarget{item: item, reconciler: reconciler, intent: intent})
	default:
		return reconcileOutput{
			ID:       item.ID,
			Result:   fmt.Sprintf("unchanged (effect state %s)", intent.State),
			State:    StateUnknown,
			EffectID: item.EffectID,
		}, nil
	}
}

type unknownProbeTarget struct {
	item       *FullItem
	reconciler EffectReconciler
	intent     *effect.Intent
}

type probeSettlement struct {
	itemID    string
	state     string
	effectID  string
	performed bool
}

func (o *Operations) probeUnknownEffect(ctx context.Context, target *unknownProbeTarget) (reconcileOutput, error) {
	if o.effectProviders == nil {
		return reconcileOutput{}, notPerformedModule(ErrorCodeInvalidArgument,
			fault.New(ErrorCodeInvalidArgument, "broadcast effect providers are not configured"))
	}
	providers, err := o.effectProviders()
	if err != nil {
		return reconcileOutput{}, notPerformedUnavailable(err, "broadcast effect providers unavailable")
	}
	provider, ok := providers[target.intent.Provider]
	if !ok {
		return reconcileOutput{
			ID:       target.item.ID,
			Result:   fmt.Sprintf("unchanged (provider %q not wired)", target.intent.Provider),
			State:    StateUnknown,
			EffectID: target.item.EffectID,
		}, nil
	}
	resolved, err := target.reconciler.Reconcile(ctx, target.item.EffectID, provider)
	if err != nil {
		return reconcileOutput{
			ID:       target.item.ID,
			Result:   fmt.Sprintf("unchanged (%s)", reconcileReason(err)),
			State:    StateUnknown,
			EffectID: target.item.EffectID,
		}, nil
	}
	switch resolved.State {
	case effect.StateSucceeded:
		return o.settleUnknownProbe(ctx, &probeSettlement{itemID: target.item.ID, state: StateSucceeded, effectID: resolved.ID, performed: true})
	case effect.StateFailed:
		return o.settleUnknownProbe(ctx, &probeSettlement{itemID: target.item.ID, state: StateFailed, effectID: resolved.ID, performed: true})
	default:
		return reconcileOutput{
			ID:       target.item.ID,
			Result:   "unchanged (effect still unknown)",
			State:    StateUnknown,
			EffectID: target.item.EffectID,
		}, nil
	}
}

func (o *Operations) settleUnknownProbe(ctx context.Context, settle *probeSettlement) (reconcileOutput, error) {
	if err := o.store.SettleFromUnknown(ctx, settle.itemID, settle.state, settle.effectID, o.clock.Now().UTC()); err != nil {
		if settle.performed {
			return reconcileOutput{}, moduleFailure(err)
		}
		return reconcileOutput{}, reconcileFailure(err)
	}
	resultText := "settled failed"
	if settle.state == StateSucceeded {
		resultText = "settled succeeded"
	}
	return reconcileOutput{
		ID:       settle.itemID,
		Result:   resultText,
		State:    settle.state,
		EffectID: settle.effectID,
	}, nil
}

func (o *Operations) validateResendPreconditions(alias string) error {
	if o.runtime == nil {
		return notPerformedModule(ErrorCodeUnavailable,
			fault.New(ErrorCodeUnavailable, "broadcast durable runtime is not configured"))
	}
	if o.broadcaster == nil {
		return notPerformedModule(ErrorCodeCapabilityUnavailable,
			fault.New(ErrorCodeCapabilityUnavailable, "broadcaster is not available"))
	}
	if _, err := o.broadcaster.Resolve(alias); err != nil {
		code, ok := fault.CodeOf[ErrorCode](err)
		if !ok {
			code = ErrorCodeCapabilityUnavailable
		}
		return notPerformedModule(code, err)
	}
	return nil
}

func (o *Operations) reconcileByOperator(ctx context.Context, req *operatorReconcileCall) (operation.Result, error) {
	if req.item.State != StateUnknown {
		return operation.Result{}, notPerformedModule(ErrorCodeConflict,
			fault.New(ErrorCodeConflict, fmt.Sprintf("broadcast %q is in state %s, operator resolution requires unknown", req.item.ID, req.item.State)))
	}
	var reconciler EffectReconciler
	if req.item.EffectID != "" {
		var err error
		reconciler, err = o.loadEffectReconciler()
		if err != nil {
			return operation.Result{}, err
		}
	}
	if req.action == ReconcileActionResend {
		if err := o.validateResendPreconditions(req.item.DestinationAlias); err != nil {
			return operation.Result{}, err
		}
	}

	spec := operatorSpecFor(req.action)
	now := o.clock.Now().UTC()
	var settled FullItem
	var resendID string
	txErr := o.store.RunInTx(ctx, func(txCtx context.Context) error {
		current, found, err := o.store.Load(txCtx, req.item.ID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeNotFound, fmt.Sprintf("broadcast %q not found", req.item.ID))
		}
		if current.State != StateUnknown {
			return fault.New(ErrorCodeConflict, fmt.Sprintf("broadcast %q is in state %s, operator resolution requires unknown", current.ID, current.State))
		}
		if current.EffectID != "" {
			if reconciler == nil {
				return fault.New(ErrorCodeInvalidArgument, "broadcast effect reconciler is not configured")
			}
			if _, err := reconciler.ResolveByOperator(txCtx, &effect.OperatorResolutionRequest{
				IntentID:      current.EffectID,
				Succeeded:     spec.succeeded,
				SafeErrorCode: spec.safeErrorCode,
				OwnerID:       req.ownerID,
				Reason:        req.reason,
			}); err != nil {
				return err
			}
		}
		if err := o.store.SettleFromUnknown(txCtx, current.ID, spec.targetState, current.EffectID, now); err != nil {
			return err
		}
		if req.action == ReconcileActionResend {
			createdID, err := o.enqueueResendInTx(txCtx, &current, now)
			if err != nil {
				return err
			}
			resendID = createdID
		}
		settled = current
		return nil
	})
	if txErr != nil {
		return operation.Result{}, reconcileFailure(txErr)
	}

	o.recordOperatorResolution(ctx, &operatorResolutionRecord{
		settled:  &settled,
		req:      req,
		spec:     &spec,
		resendID: resendID,
		now:      now,
	})
	return operation.JSONResult(reconcileOutput{
		ID:       settled.ID,
		Result:   spec.resultText,
		State:    spec.targetState,
		EffectID: settled.EffectID,
		ResendID: resendID,
	})
}

type operatorResolutionRecord struct {
	settled  *FullItem
	req      *operatorReconcileCall
	spec     *operatorActionSpec
	resendID string
	now      time.Time
}

func (o *Operations) enqueueResendInTx(ctx context.Context, current *FullItem, now time.Time) (string, error) {
	newID, err := newItemID()
	if err != nil {
		return "", fault.Wrap(ErrorCodeUnavailable, "generate resend broadcast id", err)
	}
	inserted, replayed, err := o.store.Insert(ctx, &ItemRecord{
		ID:               newID,
		Producer:         resendProducer,
		IdempotencyKey:   "resend:" + current.ID,
		ContentDigest:    current.ContentDigest,
		Priority:         current.Priority,
		DestinationAlias: current.DestinationAlias,
		ContentJSON:      current.ContentJSON,
		State:            StateScheduled,
		NotBefore:        now,
		CreatedAt:        now,
		UpdatedAt:        now,
		Tainted:          current.Tainted,
	})
	if err != nil {
		return "", err
	}
	if replayed {
		return "", fault.New(ErrorCodeConflict, fmt.Sprintf("broadcast %q was already resent", current.ID))
	}
	if err := StartItemRun(ctx, o.runtime, inserted.ID); err != nil {
		return "", err
	}
	return inserted.ID, nil
}

func (o *Operations) recordOperatorResolution(ctx context.Context, rec *operatorResolutionRecord) {
	age := max(time.Duration(0), rec.now.Sub(rec.settled.CreatedAt))
	switch rec.req.action {
	case ReconcileActionMarkSent:
		o.observe(ctx, &Observation{
			Priority: rec.settled.Priority,
			State:    StateSucceeded,
			Result:   ResultDelivered,
			Attempts: clampAttempts(rec.settled.AttemptCount),
			Age:      age,
		})
	case ReconcileActionAbandon:
		o.observe(ctx, &Observation{
			Priority: rec.settled.Priority,
			State:    StateFailed,
			Result:   ResultFailed,
			Attempts: clampAttempts(rec.settled.AttemptCount),
			Age:      age,
		})
	case ReconcileActionResend:
		o.observe(ctx, &Observation{
			Priority: rec.settled.Priority,
			State:    StateScheduled,
			Result:   ResultSubmitted,
		})
	}
	attrs := []any{
		"component", "broadcast",
		"item_id", rec.settled.ID,
		"effect_id", rec.settled.EffectID,
		"action", rec.req.action,
		"state", rec.spec.targetState,
		"owner_id", rec.req.ownerID,
	}
	if rec.resendID != "" {
		attrs = append(attrs, "resend_id", rec.resendID)
	}
	o.logger.InfoContext(ctx, "broadcast resolved by operator", attrs...)
}

func clampAttempts(n int64) int {
	if n <= 0 {
		return 0
	}
	if n > math.MaxInt {
		return math.MaxInt
	}
	return int(n)
}

func reconcileReason(err error) string {
	if code, ok := fault.CodeOf[effect.ErrorCode](err); ok {
		return string(code)
	}
	return "reconciliation inconclusive"
}
