package broadcast

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	retryBaseDelay = 5 * time.Second
	retryMaxDelay  = 5 * time.Minute
	maxReleaseScan = 1024
)

const HandlerName = "broadcast"

type SendRequest struct {
	Route            Route  `json:"route"`
	Text             string `json:"text"`
	SessionID        string `json:"session_id"`
	IdempotencyKey   string `json:"idempotency_key"`
	Tainted          bool   `json:"tainted,omitempty"`
	ItemID           string `json:"item_id,omitempty"`
	Producer         string `json:"producer,omitempty"`
	Priority         string `json:"priority,omitempty"`
	DestinationAlias string `json:"destination_alias,omitempty"`
	OriginKey        string `json:"origin_key,omitempty"`
}

type SendOutcome struct {
	IntentID  string `json:"intent_id"`
	Receipt   []byte `json:"receipt"`
	Succeeded bool   `json:"succeeded"`
	Ambiguous bool   `json:"ambiguous"`
}

type Sender interface {
	Send(ctx context.Context, req *SendRequest) (SendOutcome, error)
}

type FullItem struct {
	Item
	AttemptCount   int64
	EffectID       string
	DigestParentID string
}

type RunStore interface {
	Load(ctx context.Context, id string) (FullItem, bool, error)
	ReleaseWindow(ctx context.Context, req *WindowReleaseRequest) (ReleasedWindow, error)
	Settle(ctx context.Context, id, state, effectID string, now time.Time) error
	NoteAttempt(ctx context.Context, id string, attempt int64, now time.Time) error
	ClaimDispatchSlot(ctx context.Context, alias string, now time.Time, gap time.Duration) (time.Time, error)
}

type RunPolicy struct {
	MaxAttempts    int
	MaxDeliveryAge time.Duration
	DispatchGap    time.Duration
	Fallback       map[string]string
	MaxDigestItems int
	MaxDigestBytes int64
}

type RunnerDeps struct {
	Items    RunStore
	Routes   map[string]string
	Senders  map[string]Sender
	Policy   RunPolicy
	Starter  Starter
	Clock    durable.Clock
	Logger   *slog.Logger
	Observer Observer
}

type runnerPolicy struct {
	routes         map[string]string
	fallback       map[string]string
	maxAttempts    int
	maxAge         time.Duration
	gap            time.Duration
	maxDigestItems int
	maxDigestBytes int64
}

type Runner struct {
	items       RunStore
	senders     map[string]Sender
	policy      atomic.Pointer[runnerPolicy]
	starter     Starter
	clockSource durable.Clock
	logger      *slog.Logger
	observer    Observer
}

func normalizeRunnerPolicy(routes map[string]string, policy *RunPolicy) (*runnerPolicy, error) {
	if policy == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "runner policy must not be nil")
	}
	if policy.MaxAttempts <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "max attempts must be positive")
	}
	if policy.MaxDeliveryAge <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "max delivery age must be positive")
	}
	if policy.DispatchGap < 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "dispatch gap must not be negative")
	}
	if policy.MaxDigestItems <= 0 || policy.MaxDigestBytes <= 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "digest bounds must be positive")
	}
	resolved := make(map[string]string, len(routes))
	for alias, route := range routes {
		if !ValidAlias(alias) {
			return nil, Errorf(ErrorCodeInvalidArgument, "destination alias is not valid")
		}
		if _, _, err := ParseRoute(route); err != nil {
			return nil, err
		}
		resolved[alias] = route
	}
	fallback := make(map[string]string, len(policy.Fallback))
	for alias, route := range policy.Fallback {
		if !ValidAlias(alias) {
			return nil, Errorf(ErrorCodeInvalidArgument, "fallback alias is not valid")
		}
		if route == "" {
			continue
		}
		if _, _, err := ParseRoute(route); err != nil {
			return nil, err
		}
		fallback[alias] = route
	}
	return &runnerPolicy{
		routes:         resolved,
		fallback:       fallback,
		maxAttempts:    policy.MaxAttempts,
		maxAge:         policy.MaxDeliveryAge,
		gap:            policy.DispatchGap,
		maxDigestItems: policy.MaxDigestItems,
		maxDigestBytes: policy.MaxDigestBytes,
	}, nil
}

func NewRunner(deps *RunnerDeps) (*Runner, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "runner deps must not be nil")
	}
	if deps.Items == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "run store must not be nil")
	}
	if deps.Starter == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "run starter must not be nil")
	}
	pol, err := normalizeRunnerPolicy(deps.Routes, &deps.Policy)
	if err != nil {
		return nil, err
	}
	clock := deps.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	r := &Runner{
		items:       deps.Items,
		senders:     deps.Senders,
		starter:     deps.Starter,
		clockSource: clock,
		logger:      logger,
		observer:    deps.Observer,
	}
	r.policy.Store(pol)
	return r, nil
}

func (r *Runner) ApplyPolicy(routes map[string]string, policy RunPolicy) error {
	if r == nil {
		return Errorf(ErrorCodeInvalidArgument, "runner must not be nil")
	}
	pol, err := normalizeRunnerPolicy(routes, &policy)
	if err != nil {
		return err
	}
	r.policy.Store(pol)
	return nil
}

func (r *Runner) currentPolicy() (*runnerPolicy, error) {
	if r == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "runner must not be nil")
	}
	pol := r.policy.Load()
	if pol == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "runner policy is not initialized")
	}
	return pol, nil
}

func terminalState(state string) bool {
	switch state {
	case StateSucceeded, StateFailed, StateUnknown, StateCancelled:
		return true
	default:
		return false
	}
}

func retryBackoff(attempt int) time.Duration {
	delay := retryBaseDelay
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= retryMaxDelay || delay <= 0 {
			return retryMaxDelay
		}
	}
	if delay > retryMaxDelay || delay <= 0 {
		return retryMaxDelay
	}
	return delay
}

func RenderText(content string) string {
	var value any
	if err := json.Unmarshal([]byte(content), &value); err != nil {
		return content
	}
	switch node := value.(type) {
	case string:
		return node
	case map[string]any:
		if text, ok := node["text"].(string); ok {
			return text
		}
		parts, ok := node["items"].([]any)
		if !ok {
			return content
		}
		rendered := make([]string, 0, len(parts))
		for _, part := range parts {
			partMap, ok := part.(map[string]any)
			if !ok {
				continue
			}
			raw, err := json.Marshal(partMap["content"])
			if err != nil {
				continue
			}
			rendered = append(rendered, RenderText(string(raw)))
		}
		return strings.Join(rendered, "\n---\n")
	default:
		return content
	}
}

func (r *Runner) clock(ctx context.Context, inv durable.Invocation, key string) (time.Time, error) {
	raw, err := inv.RunAction(ctx, "clock:"+key, func(context.Context) ([]byte, error) {
		return []byte(r.clockSource.Now().UTC().Format(time.RFC3339Nano)), nil
	})
	if err != nil {
		return time.Time{}, err
	}
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	moment, err := time.Parse(time.RFC3339Nano, string(raw))
	if err != nil {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "journaled clock is not a valid timestamp")
	}
	return moment, nil
}

func (r *Runner) load(ctx context.Context, id string) (FullItem, bool, error) {
	item, found, err := r.items.Load(ctx, id)
	if err != nil {
		return FullItem{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return FullItem{}, false, err
	}
	return item, found, nil
}

func (r *Runner) settleExpired(ctx context.Context, item *FullItem, now time.Time) error {
	if err := r.items.Settle(ctx, item.ID, StateFailed, item.EffectID, now); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *Runner) sleepUntil(inv durable.Invocation, now, instant time.Time) error {
	if !instant.After(now) {
		return nil
	}
	return inv.Sleep(instant.Sub(now))
}

func (r *Runner) senderFor(route Route) (Sender, error) {
	sender, ok := r.senders[route.Source]
	if !ok || sender == nil {
		return nil, Errorf(ErrorCodeChannelUnknown, "destination channel is not wired")
	}
	return sender, nil
}

func (r *Runner) Handle(ctx context.Context, inv durable.Invocation) error {
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if inv == nil {
		return Errorf(ErrorCodeInvalidArgument, "invocation must not be nil")
	}
	id := strings.TrimSpace(string(inv.Payload()))
	if id == "" {
		return Errorf(ErrorCodeInvalidArgument, "broadcast item id must not be empty")
	}
	item, found, err := r.load(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		r.logger.WarnContext(ctx, "broadcast item missing", "component", "broadcast")
		return nil
	}
	if item.State == StateCancelled && item.DigestParentID != "" {
		return r.ensureDigestParentStarted(ctx, item.DigestParentID)
	}
	if terminalState(item.State) {
		return nil
	}
	pol, err := r.currentPolicy()
	if err != nil {
		return err
	}
	now, err := r.clock(ctx, inv, "start")
	if err != nil {
		return err
	}
	if now.Sub(item.CreatedAt) > pol.maxAge {
		return r.settleExpired(ctx, &item, now)
	}
	if item.NotBefore.After(now) {
		if err := r.sleepUntil(inv, now, item.NotBefore); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		fresh, err := r.clock(ctx, inv, "release:"+id)
		if err != nil {
			return err
		}
		now = fresh
		if now.Before(item.NotBefore) {
			now = item.NotBefore
		}
		pol, err = r.currentPolicy()
		if err != nil {
			return err
		}
		if now.Sub(item.CreatedAt) > pol.maxAge {
			return r.settleExpired(ctx, &item, now)
		}
		current, found, err := r.load(ctx, id)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		if current.State == StateCancelled && current.DigestParentID != "" {
			return r.ensureDigestParentStarted(ctx, current.DigestParentID)
		}
		if terminalState(current.State) {
			return nil
		}
		item = current
	}
	for item.State == StateHeld {
		progressed, err := r.releaseWindow(ctx, &item, now)
		if err != nil {
			return err
		}
		current, found, err := r.load(ctx, id)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		if current.State == StateCancelled && current.DigestParentID != "" {
			return r.ensureDigestParentStarted(ctx, current.DigestParentID)
		}
		if terminalState(current.State) {
			return nil
		}
		if current.State == StateHeld && !progressed {
			return Errorf(ErrorCodeConflict, "held item did not leave held state during window release")
		}
		item = current
	}
	return r.deliverOne(ctx, inv, &item.Item, item.ID)
}

func (r *Runner) startItem(ctx context.Context, itemID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.starter(ctx, itemID); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *Runner) ensureDigestParentStarted(ctx context.Context, parentID string) error {
	parent, found, err := r.load(ctx, parentID)
	if err != nil {
		return err
	}
	if !found || terminalState(parent.State) {
		return nil
	}
	return r.startItem(ctx, parent.ID)
}

func (r *Runner) releaseWindow(ctx context.Context, self *FullItem, now time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	pol, err := r.currentPolicy()
	if err != nil {
		return false, err
	}
	released, err := r.items.ReleaseWindow(ctx, &WindowReleaseRequest{
		Alias:          self.DestinationAlias,
		Priority:       self.Priority,
		NotBefore:      self.NotBefore,
		MaxDigestItems: pol.maxDigestItems,
		MaxDigestBytes: pol.maxDigestBytes,
		Limit:          maxReleaseScan,
		Now:            now,
	})
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	for i := range released.Digests {
		digest := &released.Digests[i]
		if err := r.startItem(ctx, digest.Parent.ID); err != nil {
			return false, err
		}
		r.observe(ctx, &Observation{
			Priority:    digest.Parent.Priority,
			State:       StateScheduled,
			Result:      ResultDigested,
			DigestCount: digest.MemberCount,
		})
	}
	for _, singleID := range released.Singles {
		if singleID == self.ID {
			continue
		}
		if err := r.startItem(ctx, singleID); err != nil {
			return false, err
		}
	}
	return len(released.Digests) > 0 || len(released.Singles) > 0, nil
}

func (r *Runner) deliverOne(ctx context.Context, inv durable.Invocation, item *Item, keyBase string) error {
	current, found, err := r.load(ctx, item.ID)
	if err != nil {
		return err
	}
	if !found || terminalState(current.State) {
		return nil
	}
	pol, err := r.currentPolicy()
	if err != nil {
		return err
	}
	routeValue, ok := pol.routes[item.DestinationAlias]
	if !ok {
		now, err := r.clock(ctx, inv, "withdrawn:"+keyBase)
		if err != nil {
			return err
		}
		return r.settleObserved(ctx, item, StateFailed, "", now, 0, ResultFailed)
	}
	source, instance, err := ParseRoute(routeValue)
	if err != nil {
		return err
	}
	sender, err := r.senderFor(Route{Source: source, Instance: instance})
	if err != nil {
		now, clockErr := r.clock(ctx, inv, "unwired:"+keyBase)
		if clockErr != nil {
			return clockErr
		}
		return r.settleObserved(ctx, item, StateFailed, "", now, 0, ResultFailed)
	}
	tainted := current.Tainted || item.Tainted
	deliverable := *item
	deliverable.Tainted = tainted
	text := RenderText(item.ContentJSON)
	sessionID := "broadcast:" + item.DestinationAlias
	for attempt := 1; attempt <= pol.maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		now, err := r.clock(ctx, inv, "attempt:"+keyBase+":a"+strconv.Itoa(attempt))
		if err != nil {
			return err
		}
		if now.Sub(item.CreatedAt) > pol.maxAge {
			return r.settleObserved(ctx, item, StateFailed, "", now, attempt-1, ResultFailed)
		}
		slot, err := r.dispatchSlot(ctx, inv, &slotClaim{key: "slot:" + keyBase + ":a" + strconv.Itoa(attempt), alias: item.DestinationAlias, now: now}, pol.gap)
		if err != nil {
			return err
		}
		if slot.After(now) {
			r.observe(ctx, &Observation{Priority: item.Priority, State: item.State, Result: ResultRateDelayed, RateDelay: slot.Sub(now)})
		}
		if err := r.sleepUntil(inv, now, slot); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.items.NoteAttempt(ctx, item.ID, int64(attempt), now); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		outcome, sendErr := r.journaledSend(ctx, inv, sender, &SendRequest{
			Route:            Route{Source: source, Instance: instance},
			Text:             text,
			SessionID:        sessionID,
			IdempotencyKey:   "bcst:" + keyBase + ":a" + strconv.Itoa(attempt),
			Tainted:          tainted,
			ItemID:           item.ID,
			Producer:         item.Producer,
			Priority:         item.Priority,
			DestinationAlias: item.DestinationAlias,
			OriginKey:        item.IdempotencyKey,
		}, keyBase, attempt)
		if err := ctx.Err(); err != nil {
			return err
		}
		if sendErr != nil {
			if isPermanentRouteError(sendErr) {
				r.logger.WarnContext(ctx, "broadcast route rejected", "component", "broadcast", "destination", item.DestinationAlias, "channel", source, "error", sendErr)
				return r.fallbackOrFail(ctx, inv, &deliverable, keyBase, text, sessionID, "", attempt)
			}
			if attempt < pol.maxAttempts {
				r.observe(ctx, &Observation{Priority: item.Priority, State: item.State, Result: ResultRetried, Attempts: attempt})
				if err := inv.Sleep(retryBackoff(attempt)); err != nil {
					return err
				}
				continue
			}
			return r.fallbackOrFail(ctx, inv, &deliverable, keyBase, text, sessionID, "", attempt)
		}
		if outcome.Ambiguous {
			return r.settleObserved(ctx, item, StateUnknown, outcome.IntentID, now, attempt, ResultUnknown)
		}
		if outcome.Succeeded {
			return r.settleObserved(ctx, item, StateSucceeded, outcome.IntentID, now, attempt, ResultDelivered)
		}
		return r.fallbackOrFail(ctx, inv, &deliverable, keyBase, text, sessionID, outcome.IntentID, attempt)
	}
	return nil
}

func (r *Runner) fallbackOrFail(ctx context.Context, inv durable.Invocation, item *Item, keyBase, text, sessionID, intentID string, attempts int) error {
	pol, err := r.currentPolicy()
	if err != nil {
		return err
	}
	routeValue, ok := pol.fallback[item.DestinationAlias]
	if !ok || routeValue == "" {
		now, err := r.clock(ctx, inv, "failed:"+keyBase)
		if err != nil {
			return err
		}
		return r.settleObserved(ctx, item, StateFailed, intentID, now, attempts, ResultFailed)
	}
	source, instance, err := ParseRoute(routeValue)
	if err != nil {
		return err
	}
	fallbackSender, err := r.senderFor(Route{Source: source, Instance: instance})
	if err != nil {
		now, clockErr := r.clock(ctx, inv, "failed:"+keyBase)
		if clockErr != nil {
			return clockErr
		}
		return r.settleObserved(ctx, item, StateFailed, intentID, now, attempts, ResultFailed)
	}
	r.observe(ctx, &Observation{Priority: item.Priority, State: item.State, Result: ResultFallback, Attempts: attempts})
	outcome, sendErr := r.journaledSend(ctx, inv, fallbackSender, &SendRequest{
		Route:            Route{Source: source, Instance: instance},
		Text:             text,
		SessionID:        sessionID,
		IdempotencyKey:   "bcst:" + keyBase + ":fb",
		Tainted:          item.Tainted,
		ItemID:           item.ID,
		Producer:         item.Producer,
		Priority:         item.Priority,
		DestinationAlias: item.DestinationAlias,
		OriginKey:        item.IdempotencyKey,
	}, keyBase, 0)
	if err := ctx.Err(); err != nil {
		return err
	}
	now, err := r.clock(ctx, inv, "fallback:"+keyBase)
	if err != nil {
		return err
	}
	if sendErr != nil {
		if isPermanentRouteError(sendErr) {
			return r.settleObserved(ctx, item, StateFailed, intentID, now, attempts, ResultFailed)
		}
		return r.settleObserved(ctx, item, StateUnknown, intentID, now, attempts, ResultUnknown)
	}
	if outcome.Ambiguous {
		return r.settleObserved(ctx, item, StateUnknown, outcome.IntentID, now, attempts, ResultUnknown)
	}
	if outcome.Succeeded {
		return r.settleObserved(ctx, item, StateSucceeded, outcome.IntentID, now, attempts, ResultDelivered)
	}
	return r.settleObserved(ctx, item, StateFailed, outcome.IntentID, now, attempts, ResultFailed)
}

func isPermanentRouteError(err error) bool {
	return fault.HasCode(err, ErrorCodeInvalidArgument) || fault.HasCode(err, ErrorCodeChannelUnknown)
}

func (r *Runner) settleObserved(ctx context.Context, item *Item, state, effectID string, now time.Time, attempts int, result string) error {
	if err := r.items.Settle(ctx, item.ID, state, effectID, now); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.observe(ctx, &Observation{
		Priority: item.Priority,
		State:    state,
		Result:   result,
		Attempts: attempts,
		Age:      now.Sub(item.CreatedAt),
	})
	return nil
}

type slotClaim struct {
	key   string
	alias string
	now   time.Time
}

func (r *Runner) dispatchSlot(ctx context.Context, inv durable.Invocation, claim *slotClaim, gap time.Duration) (time.Time, error) {
	raw, err := inv.RunAction(ctx, claim.key, func(ctx context.Context) ([]byte, error) {
		slot, err := r.items.ClaimDispatchSlot(ctx, claim.alias, claim.now, gap)
		if err != nil {
			return nil, err
		}
		return []byte(slot.UTC().Format(time.RFC3339Nano)), nil
	})
	if err != nil {
		return time.Time{}, err
	}
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	slot, err := time.Parse(time.RFC3339Nano, string(raw))
	if err != nil {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "journaled dispatch slot is not a valid timestamp")
	}
	return slot, nil
}

type journaledOutcome struct {
	Outcome SendOutcome `json:"outcome"`
}

func (r *Runner) journaledSend(ctx context.Context, inv durable.Invocation, sender Sender, req *SendRequest, keyBase string, attempt int) (SendOutcome, error) {
	key := "send:" + keyBase + ":a" + strconv.Itoa(attempt)
	if attempt == 0 {
		key = "send:" + keyBase + ":fb"
	}
	raw, err := inv.RunAction(ctx, key, func(ctx context.Context) ([]byte, error) {
		outcome, err := sender.Send(ctx, req)
		if ctx.Err() != nil && (err != nil || !outcome.Succeeded) {
			return nil, context.Cause(ctx)
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(journaledOutcome{Outcome: outcome})
	})
	if err != nil {
		return SendOutcome{}, err
	}
	var decoded journaledOutcome
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return SendOutcome{}, Errorf(ErrorCodeInvalidArgument, "journaled send outcome is not decodable")
	}
	return decoded.Outcome, nil
}
