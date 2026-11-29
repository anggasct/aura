package broadcast

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	agentNoticeProducerPrefix = "agent-notice:"
	cliNoticeProducer         = "cli-notify"
	sessionLabelIDRunes       = 8
	maxSessionProducerRunes   = maxProducerRunes - len(agentNoticeProducerPrefix)
	noticeWindow              = time.Hour
	maxInFlightNotices        = 256
)

type EffectReconciler interface {
	GetIntent(ctx context.Context, id string) (*effect.Intent, error)
	Reconcile(ctx context.Context, id string, provider effect.Provider) (*effect.Intent, error)
}

type OperationDeps struct {
	Config          Config
	Store           *SQLiteStore
	Broadcaster     *Broadcaster
	Runtime         durable.Runtime
	Clock           durable.Clock
	Effects         func() (EffectReconciler, error)
	EffectProviders func() (map[string]effect.Provider, error)
}

type inFlightNotice struct {
	producer string
	at       time.Time
}

type Operations struct {
	config          Config
	store           *SQLiteStore
	broadcaster     *Broadcaster
	runtime         durable.Runtime
	clock           durable.Clock
	effects         func() (EffectReconciler, error)
	effectProviders func() (map[string]effect.Provider, error)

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
	return &Operations{
		config:          deps.Config,
		store:           deps.Store,
		broadcaster:     deps.Broadcaster,
		runtime:         deps.Runtime,
		clock:           clock,
		effects:         deps.Effects,
		effectProviders: deps.EffectProviders,
		inFlight:        map[string]inFlightNotice{},
	}, nil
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
	globalCap = cmp.Or(o.config.AgentNoticesPerHour, DefaultAgentNoticesPerHour)
	sessionCap = cmp.Or(o.config.AgentNoticesPerSessionHour, DefaultAgentNoticesPerSessionHour)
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
	alias, route := o.config.OwnerRoute()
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
		}
		if in.ShowContent {
			row.Content = item.ContentJSON
		}
		rows = append(rows, row)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type reconcileInput struct {
	ID string `json:"id"`
}

func (o *Operations) reconcile(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in reconcileInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return operation.Result{}, usage("broadcast id must not be blank")
	}
	item, found, err := o.store.Load(ctx, id)
	if err != nil {
		return operation.Result{}, notPerformedUnavailable(err, "load broadcast item failed")
	}
	if !found {
		return operation.Result{}, notPerformedModule(ErrorCodeNotFound,
			fault.New(ErrorCodeNotFound, fmt.Sprintf("broadcast %q not found", id)))
	}
	switch item.State {
	case StateUnknown:
		outcome, err := o.reconcileUnknown(ctx, &item)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{"id": item.ID, "result": outcome})
	case StateHeld, StateScheduled:
		if item.NotBefore.UTC().After(o.clock.Now().UTC()) {
			return operation.JSONResult(map[string]any{
				"id":     item.ID,
				"result": fmt.Sprintf("no-op (not due until %s)", item.NotBefore.UTC().Format(time.RFC3339)),
			})
		}
		if o.runtime == nil {
			return operation.Result{}, notPerformedModule(ErrorCodeUnavailable,
				fault.New(ErrorCodeUnavailable, "broadcast durable runtime is not configured"))
		}
		if err := ResumeItemRun(ctx, o.runtime, item.ID); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{"id": item.ID, "result": "run started"})
	default:
		return operation.JSONResult(map[string]any{
			"id":     item.ID,
			"result": fmt.Sprintf("no-op (state %s)", item.State),
		})
	}
}

func (o *Operations) reconcileUnknown(ctx context.Context, item *FullItem) (string, error) {
	if item.EffectID == "" {
		return "unchanged (no linked effect)", nil
	}
	if o.effects == nil || o.effectProviders == nil {
		return "", notPerformedModule(ErrorCodeInvalidArgument,
			fault.New(ErrorCodeInvalidArgument, "broadcast effect reconciler is not configured"))
	}
	reconciler, err := o.effects()
	if err != nil {
		return "", notPerformedUnavailable(err, "broadcast effect reconciler unavailable")
	}
	if reconciler == nil {
		return "", notPerformedModule(ErrorCodeInvalidArgument,
			fault.New(ErrorCodeInvalidArgument, "broadcast effect reconciler must not be nil"))
	}
	intent, err := reconciler.GetIntent(ctx, item.EffectID)
	if err != nil {
		return "", notPerformedUnavailable(err, "load broadcast effect intent failed")
	}
	providers, err := o.effectProviders()
	if err != nil {
		return "", notPerformedUnavailable(err, "broadcast effect providers unavailable")
	}
	provider, ok := providers[intent.Provider]
	if !ok {
		return fmt.Sprintf("unchanged (provider %q not wired)", intent.Provider), nil
	}
	resolved, err := reconciler.Reconcile(ctx, item.EffectID, provider)
	if err != nil {
		return fmt.Sprintf("unchanged (%s)", reconcileReason(err)), nil
	}
	now := o.clock.Now().UTC()
	switch resolved.State {
	case effect.StateSucceeded:
		if err := o.store.Settle(ctx, item.ID, StateSucceeded, resolved.ID, now); err != nil {
			return "", moduleFailure(err)
		}
		return "settled succeeded", nil
	case effect.StateFailed:
		if err := o.store.Settle(ctx, item.ID, StateFailed, resolved.ID, now); err != nil {
			return "", moduleFailure(err)
		}
		return "settled failed", nil
	default:
		return "unchanged (effect still unknown)", nil
	}
}

func reconcileReason(err error) string {
	if code, ok := fault.CodeOf[effect.ErrorCode](err); ok {
		return string(code)
	}
	return "reconciliation inconclusive"
}
