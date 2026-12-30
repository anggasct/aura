package broadcast

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	platformeffect "github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type providerCall struct {
	key  string
	text string
	at   time.Time
}

type windowTestProvider struct {
	clock   *durabletest.ManualClock
	mu      sync.Mutex
	calls   []providerCall
	respond func(ctx context.Context, inv *platformeffect.Invocation, callIndex int) (platformeffect.Outcome, error)
}

func (p *windowTestProvider) SupportsIdempotency() bool { return false }

func (p *windowTestProvider) Invoke(ctx context.Context, inv *platformeffect.Invocation) (platformeffect.Outcome, error) {
	var body struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(inv.Request, &body)
	p.mu.Lock()
	p.calls = append(p.calls, providerCall{
		key:  inv.IdempotencyKey,
		text: body.Text,
		at:   p.clock.Now().UTC(),
	})
	idx := len(p.calls)
	respond := p.respond
	p.mu.Unlock()
	if respond != nil {
		return respond(ctx, inv, idx)
	}
	return platformeffect.Outcome{
		Succeeded: true,
		Receipt:   json.RawMessage(`{"message_id":"m-` + strconv.Itoa(idx) + `"}`),
	}, nil
}

func (p *windowTestProvider) snapshot() []providerCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]providerCall(nil), p.calls...)
}

type effectBackedSender struct {
	effects  *platformeffect.Executor
	provider platformeffect.Provider
}

func (s *effectBackedSender) Send(ctx context.Context, req *SendRequest) (SendOutcome, error) {
	payload, err := json.Marshal(map[string]string{"text": req.Text})
	if err != nil {
		return SendOutcome{}, err
	}
	intent, err := s.effects.Execute(ctx, &platformeffect.PrepareRequest{
		SessionID:      req.SessionID,
		IdempotencyKey: req.IdempotencyKey,
		Provider:       "discord",
		Operation:      "send_message",
		Classification: platformeffect.ClassificationEffectful,
		Request:        payload,
		EventKind:      platformeffect.EventKindChannelRequested,
	}, s.provider)
	if err != nil {
		return SendOutcome{}, err
	}
	switch intent.State {
	case platformeffect.StateSucceeded:
		return SendOutcome{IntentID: intent.ID, Receipt: intent.ProviderReceipt, Succeeded: true}, nil
	case platformeffect.StateUnknown, platformeffect.StateStarted:
		return SendOutcome{IntentID: intent.ID, Ambiguous: true}, nil
	default:
		return SendOutcome{IntentID: intent.ID}, nil
	}
}

type hookedRunStore struct {
	base            *SQLiteStore
	limitCap        int
	afterRelease    func(ctx context.Context, released ReleasedWindow)
	onClaimSlot     func(alias string, slot time.Time)
	mu              sync.Mutex
	slotClaimsCount int
}

func (s *hookedRunStore) Load(ctx context.Context, id string) (FullItem, bool, error) {
	return s.base.Load(ctx, id)
}

func (s *hookedRunStore) ReleaseWindow(ctx context.Context, req *WindowReleaseRequest) (ReleasedWindow, error) {
	effective := *req
	if s.limitCap > 0 && effective.Limit > s.limitCap {
		effective.Limit = s.limitCap
	}
	released, err := s.base.ReleaseWindow(ctx, &effective)
	if err != nil {
		return ReleasedWindow{}, err
	}
	if s.afterRelease != nil && (len(released.Digests) > 0 || len(released.Singles) > 0) {
		s.afterRelease(ctx, released)
	}
	return released, nil
}

func (s *hookedRunStore) Settle(ctx context.Context, id, state, effectID string, now time.Time) error {
	return s.base.Settle(ctx, id, state, effectID, now)
}

func (s *hookedRunStore) NoteAttempt(ctx context.Context, id string, attempt int64, now time.Time) error {
	return s.base.NoteAttempt(ctx, id, attempt, now)
}

func (s *hookedRunStore) ClaimDispatchSlot(ctx context.Context, alias string, now time.Time, gap time.Duration) (time.Time, error) {
	slot, err := s.base.ClaimDispatchSlot(ctx, alias, now, gap)
	if err != nil {
		return time.Time{}, err
	}
	s.mu.Lock()
	s.slotClaimsCount++
	hook := s.onClaimSlot
	s.mu.Unlock()
	if hook != nil {
		hook(alias, slot)
	}
	return slot, nil
}

func (s *hookedRunStore) slotClaims() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slotClaimsCount
}

type windowHostOptions struct {
	start        time.Time
	policy       RunPolicy
	limitCap     int
	afterRelease func(ctx context.Context, released ReleasedWindow)
	beforeStart  func(ctx context.Context, itemID string) bool
}

type windowTestHost struct {
	t           *testing.T
	db          *sql.DB
	clock       *durabletest.ManualClock
	store       *SQLiteStore
	runStore    *hookedRunStore
	provider    *windowTestProvider
	observer    *recordingObserver
	runner      *Runner
	beforeStart func(ctx context.Context, itemID string) bool
	rtMu        sync.Mutex
	runtime     *durablesqlite.Runtime
	stop        context.CancelFunc
	stopped     chan error
}

func newWindowTestHost(t *testing.T, opts *windowHostOptions) *windowTestHost {
	t.Helper()
	start := opts.start.UTC()
	if opts.start.IsZero() {
		start = time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
	}
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), platformeffect.Schema(), Schema())
	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(t.Context(), &turn.Session{
		ID: "broadcast:default", OwnerID: "broadcast",
		Metadata: json.RawMessage(`{}`), CreatedAt: start, UpdatedAt: start,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	journal, err := platformeffect.NewJournal(db, platformeffect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := platformeffect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	clock := durabletest.NewManualClock(start)
	provider := &windowTestProvider{clock: clock}
	runStore := &hookedRunStore{
		base:         store,
		limitCap:     opts.limitCap,
		afterRelease: opts.afterRelease,
	}
	host := &windowTestHost{
		t:           t,
		db:          db,
		clock:       clock,
		store:       store,
		runStore:    runStore,
		provider:    provider,
		observer:    &recordingObserver{},
		beforeStart: opts.beforeStart,
	}
	runner, err := NewRunner(&RunnerDeps{
		Items:    runStore,
		Routes:   map[string]string{"default": "discord:owner"},
		Senders:  map[string]Sender{"discord": &effectBackedSender{effects: effects, provider: provider}},
		Policy:   opts.policy,
		Starter:  host.startItem,
		Clock:    clock,
		Logger:   slog.New(slog.DiscardHandler),
		Observer: host.observer.observe,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	host.runner = runner
	host.startHost()
	t.Cleanup(host.stopHost)
	return host
}

func (h *windowTestHost) startItem(ctx context.Context, itemID string) error {
	if h.beforeStart != nil && !h.beforeStart(ctx, itemID) {
		return ctx.Err()
	}
	h.rtMu.Lock()
	rt := h.runtime
	h.rtMu.Unlock()
	return StartItemRun(ctx, rt, itemID)
}

func (h *windowTestHost) startHost() {
	h.t.Helper()
	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           h.db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        h.clock,
		PollInterval: hostPoll,
		HostTTL:      hostTTL,
		StopGrace:    hostGrace,
	})
	if err != nil {
		h.t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.RegisterHandler(HandlerName, h.runner.Handle)
	ctx, stop := context.WithCancel(context.WithoutCancel(h.t.Context()))
	stopped := make(chan error, 1)
	go func() { stopped <- rt.Run(ctx) }()
	h.rtMu.Lock()
	h.runtime = rt
	h.rtMu.Unlock()
	h.stop, h.stopped = stop, stopped
}

func (h *windowTestHost) stopHost() {
	h.t.Helper()
	if h.stop == nil {
		return
	}
	h.stop()
	h.stop = nil
	select {
	case err := <-h.stopped:
		if err != nil {
			h.t.Errorf("stop durable host: %v", err)
		}
	case <-time.After(hostTimeout):
		h.t.Error("durable host did not stop")
	}
}

func (h *windowTestHost) currentRuntime() *durablesqlite.Runtime {
	h.rtMu.Lock()
	defer h.rtMu.Unlock()
	return h.runtime
}

type heldSeed struct {
	id        string
	priority  string
	notBefore time.Time
	createdAt time.Time
	text      string
}

func (h *windowTestHost) seedHeld(seed *heldSeed) {
	h.t.Helper()
	prio := seed.priority
	if prio == "" {
		prio = PriorityInfo
	}
	text := seed.text
	if text == "" {
		text = seed.id
	}
	created := seed.createdAt.UTC()
	if seed.createdAt.IsZero() {
		created = h.clock.Now().UTC()
	}
	content := `{"text":"` + text + `"}`
	if _, _, err := h.store.Insert(h.t.Context(), &ItemRecord{
		ID:               seed.id,
		Producer:         "cron",
		IdempotencyKey:   "key-" + seed.id,
		ContentDigest:    digestContent(content),
		Priority:         prio,
		DestinationAlias: "default",
		ContentJSON:      content,
		State:            StateHeld,
		NotBefore:        seed.notBefore.UTC(),
		CreatedAt:        created,
		UpdatedAt:        created,
	}); err != nil {
		h.t.Fatalf("seedHeld(%s): %v", seed.id, err)
	}
}

func (h *windowTestHost) startRun(id string) durable.RunRef {
	h.t.Helper()
	ref, err := h.currentRuntime().Start(h.t.Context(), durable.StartRequest{
		Handler: HandlerName,
		Key:     id,
		Payload: []byte(id),
	})
	if err != nil {
		h.t.Fatalf("Start(%s): %v", id, err)
	}
	return ref
}

func (h *windowTestHost) await(what string, ready func() bool) {
	h.t.Helper()
	h.awaitStepping(what, 0, ready)
}

func (h *windowTestHost) awaitStepping(what string, step time.Duration, ready func() bool) {
	h.t.Helper()
	deadline := time.NewTimer(hostTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-tick.C:
			if step > 0 {
				h.clock.Advance(step)
			}
		case <-deadline.C:
			h.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (h *windowTestHost) itemState(id string) FullItem {
	h.t.Helper()
	item, found, err := h.store.Load(h.t.Context(), id)
	if err != nil || !found {
		h.t.Fatalf("Load(%s): found=%t err=%v", id, found, err)
	}
	return item
}

func (h *windowTestHost) durableRunState(key string) (string, bool) {
	h.t.Helper()
	var state string
	err := h.db.QueryRowContext(h.t.Context(), `SELECT state FROM durable_run WHERE key = ?`, key).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		h.t.Fatalf("query durable_run %s: %v", key, err)
	}
	return state, true
}

func (h *windowTestHost) durableRunHandler(key string) string {
	h.t.Helper()
	var handler string
	if err := h.db.QueryRowContext(h.t.Context(), `SELECT handler FROM durable_run WHERE key = ?`, key).Scan(&handler); err != nil {
		h.t.Fatalf("query durable_run handler %s: %v", key, err)
	}
	return handler
}

func (h *windowTestHost) timerFireTimes(runKey string) []time.Time {
	h.t.Helper()
	rows, err := h.db.QueryContext(h.t.Context(), `SELECT fire_at FROM durable_timer WHERE run_key = ? ORDER BY seq`, runKey)
	if err != nil {
		h.t.Fatalf("query timers %s: %v", runKey, err)
	}
	defer func() { _ = rows.Close() }()
	var out []time.Time
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			h.t.Fatalf("scan timer: %v", err)
		}
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			h.t.Fatalf("parse timer %q: %v", raw, err)
		}
		out = append(out, at)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("read timers: %v", err)
	}
	return out
}

func (h *windowTestHost) actionKeys(runKey string) []string {
	h.t.Helper()
	rows, err := h.db.QueryContext(h.t.Context(), `SELECT action_key FROM durable_action WHERE run_key = ? ORDER BY action_key`, runKey)
	if err != nil {
		h.t.Fatalf("query actions %s: %v", runKey, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			h.t.Fatalf("scan action: %v", err)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("read actions: %v", err)
	}
	return out
}

func (h *windowTestHost) effectIntentStates() []string {
	h.t.Helper()
	rows, err := h.db.QueryContext(h.t.Context(), `SELECT state FROM effect_intent ORDER BY id`)
	if err != nil {
		h.t.Fatalf("query effect_intent: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			h.t.Fatalf("scan effect_intent: %v", err)
		}
		out = append(out, state)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("read effect_intent: %v", err)
	}
	return out
}

func (h *windowTestHost) digestParents() []ItemRecord {
	h.t.Helper()
	all, err := h.store.ListItems(h.t.Context(), nil, 100)
	if err != nil {
		h.t.Fatalf("ListItems: %v", err)
	}
	var out []ItemRecord
	for i := range all {
		if all[i].Producer == digestProducer {
			out = append(out, all[i])
		}
	}
	return out
}

func (h *windowTestHost) observations() []Observation {
	h.observer.mu.Lock()
	defer h.observer.mu.Unlock()
	return append([]Observation(nil), h.observer.events...)
}

func TestWindowReleaseConcurrentSingleItemsDeliverOnce(t *testing.T) {
	t.Run("same window split into singles", func(t *testing.T) {
		for round := range 10 {
			start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
			release := start.Add(time.Hour)
			policy := testRunPolicy()
			policy.MaxDigestItems = 1
			policy.DispatchGap = time.Minute
			host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})

			inFlight := make(chan struct{}, 3)
			releaseBarrier := make(chan struct{})
			var barrierOnce sync.Once
			host.provider.respond = func(ctx context.Context, inv *platformeffect.Invocation, idx int) (platformeffect.Outcome, error) {
				inFlight <- struct{}{}
				select {
				case <-releaseBarrier:
				case <-ctx.Done():
					return platformeffect.Outcome{}, ctx.Err()
				}
				return platformeffect.Outcome{
					Succeeded: true,
					Receipt:   json.RawMessage(`{"message_id":"r` + strconv.Itoa(round) + `-` + strconv.Itoa(idx) + `"}`),
				}, nil
			}

			ids := []string{"bcst-s1", "bcst-s2", "bcst-s3"}
			for i, id := range ids {
				host.seedHeld(&heldSeed{
					id:        id,
					notBefore: release,
					createdAt: start.Add(time.Duration(i) * time.Minute),
				})
				host.startRun(id)
			}
			host.await("all 3 runs record release timer", func() bool {
				for _, id := range ids {
					if len(host.timerFireTimes(id)) < 1 {
						return false
					}
				}
				return true
			})

			host.clock.Advance(2 * time.Hour)
			host.await("all 3 runs claim dispatch slots", func() bool { return host.runStore.slotClaims() == 3 })
			host.awaitStepping("all 3 sends reach provider", policy.DispatchGap, func() bool { return len(inFlight) >= 3 })
			barrierOnce.Do(func() { close(releaseBarrier) })

			host.await("all 3 runs settle succeeded", func() bool {
				for _, id := range ids {
					state, ok := host.durableRunState(id)
					if !ok || state != string(durable.RunSucceeded) {
						return false
					}
				}
				return true
			})

			for _, id := range ids {
				item := host.itemState(id)
				if item.State != StateSucceeded {
					t.Fatalf("round %d item %s state = %q, want succeeded", round, id, item.State)
				}
			}
			calls := host.provider.snapshot()
			if len(calls) != 3 {
				t.Fatalf("round %d provider invokes = %d (%+v), want 3", round, len(calls), calls)
			}
			for _, call := range calls {
				if strings.HasSuffix(call.key, ":a2") {
					t.Errorf("round %d unexpected retry key %q", round, call.key)
				}
			}
			intents := host.effectIntentStates()
			if len(intents) != 3 || slices.ContainsFunc(intents, func(s string) bool { return s != string(platformeffect.StateSucceeded) }) {
				t.Errorf("round %d effect intents = %v, want 3 succeeded", round, intents)
			}
			cursor, found, err := host.store.DestinationCursor(t.Context(), "default")
			if err != nil || !found {
				t.Fatalf("round %d DestinationCursor: found=%t err=%v", round, found, err)
			}
			wantCursor := start.Add(2 * time.Hour).Add(3 * policy.DispatchGap)
			if !cursor.Equal(wantCursor) {
				t.Errorf("round %d cursor = %v, want %v (exactly 3 gaps)", round, cursor, wantCursor)
			}
			for _, obs := range host.observations() {
				if obs.Result == ResultUnknown || obs.Result == ResultFailed {
					t.Errorf("round %d spurious observation %+v", round, obs)
				}
			}
			host.stopHost()
		}
	})

	t.Run("same window split by byte cap", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(time.Hour)
		policy := testRunPolicy()
		policy.MaxDigestItems = 20
		policy.MaxDigestBytes = 200
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})

		ids := []string{"bcst-b1", "bcst-b2", "bcst-b3"}
		payload := strings.Repeat("x", 60)
		for i, id := range ids {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: start.Add(time.Duration(i) * time.Minute),
				text:      payload + id,
			})
			host.startRun(id)
		}
		host.await("all 3 byte-capped runs sleep", func() bool {
			for _, id := range ids {
				if len(host.timerFireTimes(id)) < 1 {
					return false
				}
			}
			return true
		})
		host.clock.Advance(2 * time.Hour)
		host.await("all 3 byte-capped runs finish", func() bool {
			for _, id := range ids {
				state, ok := host.durableRunState(id)
				if !ok || state != string(durable.RunSucceeded) {
					return false
				}
			}
			return true
		})
		if got := len(host.provider.snapshot()); got != 3 {
			t.Fatalf("provider invokes = %d, want 3", got)
		}
		for _, id := range ids {
			if item := host.itemState(id); item.State != StateSucceeded {
				t.Errorf("item %s state = %q, want succeeded", id, item.State)
			}
		}
	})

	t.Run("overlapping due windows", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		baseRelease := start.Add(time.Hour)
		policy := testRunPolicy()
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})

		ids := []string{"bcst-w1", "bcst-w2", "bcst-w3"}
		for i, id := range ids {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: baseRelease.Add(time.Duration(i) * time.Minute),
				createdAt: start.Add(time.Duration(i) * time.Minute),
			})
			host.startRun(id)
		}
		host.await("all 3 window runs record release timer", func() bool {
			for _, id := range ids {
				if len(host.timerFireTimes(id)) < 1 {
					return false
				}
			}
			return true
		})
		host.clock.Advance(2 * time.Hour)
		host.await("all 3 window runs finish", func() bool {
			for _, id := range ids {
				state, ok := host.durableRunState(id)
				if !ok || state != string(durable.RunSucceeded) {
					return false
				}
			}
			return true
		})
		if got := len(host.provider.snapshot()); got != 3 {
			t.Fatalf("provider invokes = %d, want 3", got)
		}
		for _, id := range ids {
			if item := host.itemState(id); item.State != StateSucceeded {
				t.Errorf("item %s state = %q, want succeeded", id, item.State)
			}
		}
	})
}

func TestWindowReleaseConcurrentDigestGroupCreatesAndDeliversParentUnderOwnRun(t *testing.T) {
	t.Run("concurrent digest group", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(time.Hour)
		policy := testRunPolicy()
		policy.MaxDigestItems = 20
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})

		ids := []string{"bcst-dg1", "bcst-dg2", "bcst-dg3"}
		for i, id := range ids {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: start.Add(time.Duration(i) * time.Minute),
			})
			host.startRun(id)
		}
		host.await("all 3 child runs record release timer", func() bool {
			for _, id := range ids {
				if len(host.timerFireTimes(id)) < 1 {
					return false
				}
			}
			return true
		})
		host.clock.Advance(2 * time.Hour)

		var parent ItemRecord
		host.await("digest parent created and succeeded", func() bool {
			parents := host.digestParents()
			if len(parents) != 1 {
				return false
			}
			parent = parents[0]
			state, ok := host.durableRunState(parent.ID)
			return ok && state == string(durable.RunSucceeded) && parent.State == StateSucceeded
		})
		host.await("all 3 child runs finish", func() bool {
			for _, id := range ids {
				state, ok := host.durableRunState(id)
				if !ok || state != string(durable.RunSucceeded) {
					return false
				}
			}
			return true
		})

		if !strings.HasPrefix(parent.ID, "bcst_dg_") || parent.Producer != digestProducer {
			t.Errorf("parent = %+v, want bcst_dg_ from system:digest", parent)
		}
		if handler := host.durableRunHandler(parent.ID); handler != HandlerName {
			t.Errorf("parent durable_run handler = %q, want %q", handler, HandlerName)
		}
		for _, id := range ids {
			child := host.itemState(id)
			if child.State != StateCancelled || child.DigestParentID != parent.ID {
				t.Errorf("child %s = %+v, want cancelled linked to %s", id, child, parent.ID)
			}
			for _, key := range host.actionKeys(id) {
				if strings.HasPrefix(key, "send:") {
					t.Errorf("child %s journaled send action %q", id, key)
				}
			}
		}
		calls := host.provider.snapshot()
		wantKey := "bcst:" + parent.ID + ":a1"
		if len(calls) != 1 || calls[0].key != wantKey {
			t.Fatalf("provider calls = %+v, want 1 call with key %q", calls, wantKey)
		}
		digestedCount := 0
		for _, obs := range host.observations() {
			if obs.Result == ResultDigested {
				digestedCount++
				if obs.DigestCount != 3 {
					t.Errorf("ResultDigested DigestCount = %d, want 3", obs.DigestCount)
				}
			}
		}
		if digestedCount != 1 {
			t.Errorf("ResultDigested count = %d, want 1", digestedCount)
		}
	})

	t.Run("mixed digest and single in same window", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(time.Hour)
		policy := testRunPolicy()
		policy.MaxDigestItems = 2
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})

		ids := []string{"bcst-mx1", "bcst-mx2", "bcst-mx3"}
		for i, id := range ids {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: start.Add(time.Duration(i) * time.Minute),
			})
			host.startRun(id)
		}
		host.await("all 3 mixed runs record release timer", func() bool {
			for _, id := range ids {
				if len(host.timerFireTimes(id)) < 1 {
					return false
				}
			}
			return true
		})
		host.clock.Advance(2 * time.Hour)

		var parent ItemRecord
		host.await("mixed digest parent and single finish", func() bool {
			parents := host.digestParents()
			if len(parents) != 1 || parents[0].State != StateSucceeded {
				return false
			}
			parent = parents[0]
			pState, pOK := host.durableRunState(parent.ID)
			sState, sOK := host.durableRunState("bcst-mx3")
			return pOK && pState == string(durable.RunSucceeded) &&
				sOK && sState == string(durable.RunSucceeded) &&
				host.itemState("bcst-mx3").State == StateSucceeded
		})
		if got := len(host.provider.snapshot()); got != 2 {
			t.Fatalf("provider invokes = %d, want 2", got)
		}
	})

	t.Run("resume during in-flight digest parent does not duplicate", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(time.Hour)
		policy := testRunPolicy()
		policy.DispatchGap = 5 * time.Minute
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})
		if err := host.store.DeferDestination(t.Context(), "default", release.Add(10*time.Minute)); err != nil {
			t.Fatalf("DeferDestination: %v", err)
		}

		for i, id := range []string{"bcst-rs1", "bcst-rs2"} {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: start.Add(time.Duration(i) * time.Minute),
			})
			host.startRun(id)
		}
		host.await("children record release timers", func() bool {
			return len(host.timerFireTimes("bcst-rs1")) >= 1 && len(host.timerFireTimes("bcst-rs2")) >= 1
		})
		host.clock.Advance(time.Hour)

		var parentID string
		host.await("digest parent parked on dispatch slot timer", func() bool {
			parents := host.digestParents()
			if len(parents) != 1 {
				return false
			}
			parentID = parents[0].ID
			state, ok := host.durableRunState(parentID)
			return ok && state == string(durable.RunRunning) && len(host.timerFireTimes(parentID)) == 1
		})
		if _, err := ResumeActive(t.Context(), host.currentRuntime(), host.store); err != nil {
			t.Fatalf("ResumeActive: %v", err)
		}
		host.clock.Advance(20 * time.Minute)
		host.await("digest parent succeeds", func() bool {
			state, ok := host.durableRunState(parentID)
			return ok && state == string(durable.RunSucceeded) && host.itemState(parentID).State == StateSucceeded
		})
		if got := len(host.provider.snapshot()); got != 1 {
			t.Fatalf("provider invokes = %d, want 1", got)
		}
	})

	t.Run("multi-batch window loops until self leaves held state", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(-time.Minute)
		policy := testRunPolicy()
		policy.MaxDigestItems = 20
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy, limitCap: 2})

		ids := []string{"bcst-mb1", "bcst-mb2", "bcst-mb3", "bcst-mb4"}
		for i, id := range ids {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: release.Add(-time.Duration(4-i) * time.Minute),
			})
		}
		host.startRun("bcst-mb4")

		host.await("both batch digest parents succeed", func() bool {
			parents := host.digestParents()
			if len(parents) != 2 {
				return false
			}
			for i := range parents {
				state, ok := host.durableRunState(parents[i].ID)
				if !ok || state != string(durable.RunSucceeded) || parents[i].State != StateSucceeded {
					return false
				}
			}
			return true
		})
		for _, id := range ids {
			child := host.itemState(id)
			if child.State != StateCancelled || child.DigestParentID == "" {
				t.Errorf("child %s = %+v, want cancelled with parent", id, child)
			}
		}
		if got := len(host.provider.snapshot()); got != 2 {
			t.Fatalf("provider invokes = %d, want 2", got)
		}
	})
}

func TestDigestParentRecoversAfterCrashBetweenReleaseAndStart(t *testing.T) {
	t.Run("boot ResumeActive recovers orphaned digest parent", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(-time.Minute)
		released := make(chan struct{})
		var once sync.Once
		host := newWindowTestHost(t, &windowHostOptions{
			start:  start,
			policy: testRunPolicy(),
			afterRelease: func(ctx context.Context, _ ReleasedWindow) {
				once.Do(func() { close(released) })
				<-ctx.Done()
			},
		})
		for i, id := range []string{"bcst-cr1", "bcst-cr2"} {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: release.Add(-time.Duration(2-i) * time.Minute),
			})
		}
		host.startRun("bcst-cr1")
		host.await("release committed before starter", func() bool {
			select {
			case <-released:
				return true
			default:
				return false
			}
		})
		host.stopHost()
		host.runStore.afterRelease = nil

		parents := host.digestParents()
		if len(parents) != 1 || parents[0].State != StateScheduled {
			t.Fatalf("parents after crash = %+v, want 1 scheduled", parents)
		}
		parentID := parents[0].ID
		if _, exists := host.durableRunState(parentID); exists {
			t.Fatalf("digest parent %s already has durable_run before recovery", parentID)
		}
		if got := len(host.provider.snapshot()); got != 0 {
			t.Fatalf("sends before recovery = %d, want 0", got)
		}
		if _, err := host.db.ExecContext(t.Context(), `DELETE FROM durable_run WHERE key = ?`, "bcst-cr1"); err != nil {
			t.Fatalf("remove child durable_run: %v", err)
		}

		host.startHost()
		if _, err := ResumeActive(t.Context(), host.currentRuntime(), host.store); err != nil {
			t.Fatalf("ResumeActive: %v", err)
		}
		host.await("orphaned parent recovered via ResumeActive", func() bool {
			state, ok := host.durableRunState(parentID)
			return ok && state == string(durable.RunSucceeded) && host.itemState(parentID).State == StateSucceeded
		})
		if got := len(host.provider.snapshot()); got != 1 {
			t.Fatalf("provider invokes = %d, want 1", got)
		}
	})

	t.Run("in-process replay of cancelled child starts orphaned digest parent", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(-time.Minute)
		released := make(chan struct{})
		var once sync.Once
		host := newWindowTestHost(t, &windowHostOptions{
			start:  start,
			policy: testRunPolicy(),
			afterRelease: func(ctx context.Context, _ ReleasedWindow) {
				once.Do(func() { close(released) })
				<-ctx.Done()
			},
		})
		for i, id := range []string{"bcst-rp1", "bcst-rp2"} {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: release.Add(-time.Duration(2-i) * time.Minute),
			})
		}
		host.startRun("bcst-rp1")
		host.await("release committed before starter", func() bool {
			select {
			case <-released:
				return true
			default:
				return false
			}
		})
		host.stopHost()
		host.runStore.afterRelease = nil

		parents := host.digestParents()
		if len(parents) != 1 || parents[0].State != StateScheduled {
			t.Fatalf("parents after stop = %+v, want 1 scheduled", parents)
		}
		parentID := parents[0].ID
		if _, exists := host.durableRunState(parentID); exists {
			t.Fatalf("digest parent %s already has durable_run before replay", parentID)
		}
		if got := len(host.provider.snapshot()); got != 0 {
			t.Fatalf("sends before replay = %d, want 0", got)
		}
		if state, ok := host.durableRunState("bcst-rp1"); !ok || state != string(durable.RunRunning) {
			t.Fatalf("child run state = %q (ok=%t), want running", state, ok)
		}

		host.startHost()
		host.await("child replay starts and delivers orphaned digest parent", func() bool {
			pState, pOK := host.durableRunState(parentID)
			cState, cOK := host.durableRunState("bcst-rp1")
			return pOK && pState == string(durable.RunSucceeded) &&
				cOK && cState == string(durable.RunSucceeded) &&
				host.itemState(parentID).State == StateSucceeded
		})
		if got := len(host.provider.snapshot()); got != 1 {
			t.Fatalf("provider invokes = %d, want 1", got)
		}
	})

	t.Run("multi-group crash recovers second unstarted parent at boot", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(-time.Minute)
		policy := testRunPolicy()
		policy.MaxDigestItems = 2
		var mu sync.Mutex
		starts := 0
		secondEntered := make(chan struct{})
		host := newWindowTestHost(t, &windowHostOptions{
			start:  start,
			policy: policy,
			beforeStart: func(ctx context.Context, _ string) bool {
				mu.Lock()
				starts++
				n := starts
				mu.Unlock()
				if n == 2 {
					close(secondEntered)
					<-ctx.Done()
					return false
				}
				return true
			},
		})
		for i, id := range []string{"bcst-mg1", "bcst-mg2", "bcst-mg3", "bcst-mg4"} {
			host.seedHeld(&heldSeed{
				id:        id,
				notBefore: release,
				createdAt: release.Add(-time.Duration(4-i) * time.Minute),
			})
		}
		host.startRun("bcst-mg1")
		host.await("second starter call reached", func() bool {
			select {
			case <-secondEntered:
				return true
			default:
				return false
			}
		})
		// Stopping the host in the middle of the first parent's send would leave
		// it unknown, which recovery rightly does not send again.
		host.await("first digest parent delivered", func() bool {
			for _, parent := range host.digestParents() {
				state, ok := host.durableRunState(parent.ID)
				if ok && state == string(durable.RunSucceeded) && host.itemState(parent.ID).State == StateSucceeded {
					return true
				}
			}
			return false
		})
		host.stopHost()
		host.beforeStart = nil

		parents := host.digestParents()
		if len(parents) != 2 {
			t.Fatalf("digest parents = %d, want 2", len(parents))
		}
		startedCount := 0
		for i := range parents {
			if _, exists := host.durableRunState(parents[i].ID); exists {
				startedCount++
			}
		}
		if startedCount != 1 {
			t.Fatalf("started parents before boot recovery = %d, want 1", startedCount)
		}
		if _, err := host.db.ExecContext(t.Context(), `DELETE FROM durable_run WHERE key = ?`, "bcst-mg1"); err != nil {
			t.Fatalf("remove child durable_run: %v", err)
		}

		host.startHost()
		if _, err := ResumeActive(t.Context(), host.currentRuntime(), host.store); err != nil {
			t.Fatalf("ResumeActive: %v", err)
		}
		host.await("both digest parents succeed after boot recovery", func() bool {
			for i := range parents {
				state, ok := host.durableRunState(parents[i].ID)
				if !ok || state != string(durable.RunSucceeded) || host.itemState(parents[i].ID).State != StateSucceeded {
					return false
				}
			}
			return true
		})
		if got := len(host.provider.snapshot()); got != 2 {
			t.Fatalf("provider invokes = %d, want 2", got)
		}
	})
}

func TestWindowReleaseReplayTimersDoNotDrift(t *testing.T) {
	t.Run("held single item preserves release, slot, and backoff timers across replay", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(time.Hour)
		policy := testRunPolicy()
		policy.MaxDigestItems = 1
		policy.DispatchGap = time.Minute
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})
		if err := host.store.DeferDestination(t.Context(), "default", release.Add(time.Minute)); err != nil {
			t.Fatalf("DeferDestination: %v", err)
		}

		var failOnce sync.Once
		host.provider.respond = func(_ context.Context, inv *platformeffect.Invocation, idx int) (platformeffect.Outcome, error) {
			if inv.IdempotencyKey == "bcst:bcst-t1:a1" {
				var failed bool
				failOnce.Do(func() { failed = true })
				if failed {
					return platformeffect.Outcome{}, errors.New("transient transport reset")
				}
			}
			return platformeffect.Outcome{
				Succeeded: true,
				Receipt:   json.RawMessage(`{"message_id":"tm-` + strconv.Itoa(idx) + `"}`),
			}, nil
		}

		host.seedHeld(&heldSeed{id: "bcst-t1", notBefore: release, createdAt: start})
		host.seedHeld(&heldSeed{id: "bcst-t2", notBefore: release, createdAt: start.Add(time.Minute)})
		host.startRun("bcst-t1")
		host.startRun("bcst-t2")

		host.await("both singles record release timer", func() bool {
			return len(host.timerFireTimes("bcst-t1")) == 1 && len(host.timerFireTimes("bcst-t2")) == 1
		})

		host.clock.Advance(time.Hour)
		host.await("both singles claim slot a1", func() bool {
			return len(host.timerFireTimes("bcst-t1")) == 2 && len(host.timerFireTimes("bcst-t2")) == 2
		})

		host.clock.Advance(2 * time.Minute)
		host.await("item 2 settles and item 1 records backoff timer", func() bool {
			return host.itemState("bcst-t2").State == StateSucceeded && len(host.timerFireTimes("bcst-t1")) == 3
		})

		host.clock.Advance(10 * time.Second)
		host.await("item 1 records attempt-2 slot timer", func() bool {
			return len(host.timerFireTimes("bcst-t1")) == 4
		})

		beforeTimers := host.timerFireTimes("bcst-t1")
		claimsBeforeStop := host.runStore.slotClaims()
		host.stopHost()

		host.startHost()
		host.awaitStepping("item 1 settles after replay", 30*time.Second, func() bool {
			state, ok := host.durableRunState("bcst-t1")
			return ok && state == string(durable.RunSucceeded) && host.itemState("bcst-t1").State == StateSucceeded
		})

		afterTimers := host.timerFireTimes("bcst-t1")
		if len(afterTimers) != len(beforeTimers) {
			t.Fatalf("timer count drifted: before=%v after=%v", beforeTimers, afterTimers)
		}
		for i := range beforeTimers {
			if !afterTimers[i].Equal(beforeTimers[i]) {
				t.Errorf("timer %d drifted: before=%v after=%v", i, beforeTimers[i], afterTimers[i])
			}
		}
		var secondSendAt time.Time
		for _, call := range host.provider.snapshot() {
			if call.key == "bcst:bcst-t1:a2" {
				secondSendAt = call.at
			}
		}
		if secondSendAt.IsZero() || secondSendAt.Before(beforeTimers[3]) {
			t.Errorf("second send at %v, want at or after timer 3 %v", secondSendAt, beforeTimers[3])
		}
		if got := host.runStore.slotClaims(); got != claimsBeforeStop {
			t.Errorf("slot claims after replay = %d, want unchanged %d", got, claimsBeforeStop)
		}
	})

	t.Run("digest parent preserves slot and backoff timers across replay", func(t *testing.T) {
		start := time.Date(2026, 9, 13, 6, 0, 0, 0, time.UTC)
		release := start.Add(time.Hour)
		policy := testRunPolicy()
		policy.DispatchGap = time.Minute
		host := newWindowTestHost(t, &windowHostOptions{start: start, policy: policy})
		if err := host.store.DeferDestination(t.Context(), "default", release.Add(time.Minute)); err != nil {
			t.Fatalf("DeferDestination: %v", err)
		}

		var failOnce sync.Once
		host.provider.respond = func(_ context.Context, _ *platformeffect.Invocation, idx int) (platformeffect.Outcome, error) {
			var failed bool
			failOnce.Do(func() { failed = true })
			if failed {
				return platformeffect.Outcome{}, errors.New("transient digest transport reset")
			}
			return platformeffect.Outcome{
				Succeeded: true,
				Receipt:   json.RawMessage(`{"message_id":"dg-` + strconv.Itoa(idx) + `"}`),
			}, nil
		}

		host.seedHeld(&heldSeed{id: "bcst-dt1", notBefore: release, createdAt: start})
		host.seedHeld(&heldSeed{id: "bcst-dt2", notBefore: release, createdAt: start.Add(time.Minute)})
		host.startRun("bcst-dt1")
		host.startRun("bcst-dt2")

		host.await("children record release timer", func() bool {
			return len(host.timerFireTimes("bcst-dt1")) == 1 && len(host.timerFireTimes("bcst-dt2")) == 1
		})
		host.clock.Advance(time.Hour)

		var parentID string
		host.await("digest parent records slot a1 timer", func() bool {
			parents := host.digestParents()
			if len(parents) != 1 {
				return false
			}
			parentID = parents[0].ID
			return len(host.timerFireTimes(parentID)) == 1
		})

		host.clock.Advance(time.Minute)
		host.await("digest parent records backoff timer after failed attempt 1", func() bool {
			return len(host.timerFireTimes(parentID)) == 2
		})

		beforeTimers := host.timerFireTimes(parentID)
		host.stopHost()

		host.startHost()
		host.clock.Advance(10 * time.Second)
		host.await("digest parent records slot a2 timer after backoff replay", func() bool {
			return len(host.timerFireTimes(parentID)) == 3
		})
		host.clock.Advance(time.Minute)
		host.await("digest parent succeeds on attempt 2 after replay", func() bool {
			state, ok := host.durableRunState(parentID)
			return ok && state == string(durable.RunSucceeded) && host.itemState(parentID).State == StateSucceeded
		})

		afterTimers := host.timerFireTimes(parentID)
		if len(afterTimers) < 3 {
			t.Fatalf("parent timers = %v, want slot a1, backoff a1, and slot a2", afterTimers)
		}
		for i := range beforeTimers {
			if !afterTimers[i].Equal(beforeTimers[i]) {
				t.Errorf("parent timer %d drifted: before=%v after=%v", i, beforeTimers[i], afterTimers[i])
			}
		}
		calls := host.provider.snapshot()
		if len(calls) != 2 {
			t.Fatalf("provider calls = %+v, want 2 attempts", calls)
		}
		wantA1 := fmt.Sprintf("bcst:%s:a1", parentID)
		wantA2 := fmt.Sprintf("bcst:%s:a2", parentID)
		if calls[0].key != wantA1 || calls[1].key != wantA2 {
			t.Errorf("call keys = [%s, %s], want [%s, %s]", calls[0].key, calls[1].key, wantA1, wantA2)
		}
		if calls[1].at.Before(afterTimers[2]) {
			t.Errorf("second attempt fired at %v before slot a2 timer %v", calls[1].at, afterTimers[2])
		}
		for _, id := range []string{"bcst-dt1", "bcst-dt2"} {
			for _, key := range host.actionKeys(id) {
				if strings.HasPrefix(key, "send:") {
					t.Errorf("child %s recorded send action %q", id, key)
				}
			}
		}
	})
}
