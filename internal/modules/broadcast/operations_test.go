package broadcast_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type fixedChannels map[string]bool

func (f fixedChannels) Registered(source string) bool { return f[source] }

type fakeEffectProvider struct{}

func (fakeEffectProvider) SupportsIdempotency() bool { return false }

func (fakeEffectProvider) Invoke(context.Context, *effect.Invocation) (effect.Outcome, error) {
	return effect.Outcome{}, nil
}

type fakeEffectReconciler struct {
	intent     *effect.Intent
	intentErr  error
	resolved   *effect.Intent
	reconcile  error
	claimed    bool
	claimErr   error
	opResolved *effect.Intent
	opErr      error
}

func (f *fakeEffectReconciler) GetIntent(context.Context, string) (*effect.Intent, error) {
	if f.intentErr != nil {
		return nil, f.intentErr
	}
	return f.intent, nil
}

func (f *fakeEffectReconciler) Reconcile(context.Context, string, effect.Provider) (*effect.Intent, error) {
	return f.resolved, f.reconcile
}

func (f *fakeEffectReconciler) ClaimExpired(context.Context, string) (bool, error) {
	return f.claimed, f.claimErr
}

func (f *fakeEffectReconciler) ResolveByOperator(context.Context, *effect.OperatorResolutionRequest) (*effect.Intent, error) {
	return f.opResolved, f.opErr
}

type realEffectReconciler struct {
	executor *effect.Executor
}

func (r *realEffectReconciler) GetIntent(ctx context.Context, id string) (*effect.Intent, error) {
	return r.executor.Journal().Get(ctx, id)
}

func (r *realEffectReconciler) Reconcile(ctx context.Context, id string, provider effect.Provider) (*effect.Intent, error) {
	return r.executor.Reconcile(ctx, id, provider, nil)
}

func (r *realEffectReconciler) ClaimExpired(ctx context.Context, id string) (bool, error) {
	return r.executor.Journal().ClaimViaTakeover(ctx, id)
}

func (r *realEffectReconciler) ResolveByOperator(ctx context.Context, req *effect.OperatorResolutionRequest) (*effect.Intent, error) {
	return r.executor.Journal().ResolveByOperator(ctx, req)
}

type broadcastOpsRig struct {
	*operationtest.Rig
	store       *broadcast.SQLiteStore
	broadcaster *broadcast.Broadcaster
	runtime     *durabletest.Fake
	ops         *broadcast.Operations
	startedMu   sync.Mutex
	started     []string
}

type broadcastRigOpts struct {
	config            *broadcast.Config
	reconciler        broadcast.EffectReconciler
	effectsFn         func() (broadcast.EffectReconciler, error)
	effectProviders   map[string]effect.Provider
	effectProvidersFn func() (map[string]effect.Provider, error)
	channels          fixedChannels
	wrapBindings      func([]operation.Binding) []operation.Binding
	useRealJournal    bool
	nilRuntime        bool
	logger            *slog.Logger
	observer          broadcast.Observer
}

func newBroadcastOpsRig(t *testing.T, opts *broadcastRigOpts) *broadcastOpsRig {
	t.Helper()
	db := operationtest.OpenDatabase(t, broadcast.Schema())
	store, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := broadcast.Default()
	cfg.QuietHours.Enabled = false
	cfg.Destinations = map[string]string{"me": "telegram:owner-dm", "ops": "discord:ops"}
	cfg.OwnerDestination = "me"
	channels := fixedChannels{"telegram": true, "discord": true}
	var reconciler broadcast.EffectReconciler
	var effectsFn func() (broadcast.EffectReconciler, error)
	var providers map[string]effect.Provider
	var providersFn func() (map[string]effect.Provider, error)
	var wrapBindings func([]operation.Binding) []operation.Binding
	var useRealJournal, nilRuntime bool
	var logger *slog.Logger
	var observer broadcast.Observer
	if opts != nil {
		if opts.config != nil {
			cfg = *opts.config
		}
		if opts.channels != nil {
			channels = opts.channels
		}
		reconciler = opts.reconciler
		effectsFn = opts.effectsFn
		providers = opts.effectProviders
		providersFn = opts.effectProvidersFn
		wrapBindings = opts.wrapBindings
		useRealJournal = opts.useRealJournal
		nilRuntime = opts.nilRuntime
		logger = opts.logger
		observer = opts.observer
	}
	holder := &broadcastOpsRig{store: store, runtime: durabletest.NewFake()}
	t.Cleanup(holder.runtime.Close)
	holder.runtime.RegisterHandler(broadcast.HandlerName, func(context.Context, durable.Invocation) error { return nil })
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   cfg.Destinations,
			Quiet:          broadcast.QuietConfig{Enabled: cfg.QuietHours.Enabled, Location: time.UTC},
			MaxDigestItems: cfg.MaxDigestItems,
			MaxDigestBytes: cfg.MaxDigestBytes,
		},
		channels,
		store,
		func(_ context.Context, itemID string) error {
			holder.startedMu.Lock()
			holder.started = append(holder.started, itemID)
			holder.startedMu.Unlock()
			return nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("NewBroadcaster: %v", err)
	}
	holder.broadcaster = broadcaster
	clock := durabletest.NewManualClock(time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	if effectsFn == nil && reconciler != nil {
		effectsFn = func() (broadcast.EffectReconciler, error) { return reconciler, nil }
	}
	if effectsFn == nil && useRealJournal {
		effectsFn = func() (broadcast.EffectReconciler, error) {
			return &realEffectReconciler{executor: holder.Executor}, nil
		}
	}
	if providersFn == nil && providers != nil {
		providersFn = func() (map[string]effect.Provider, error) { return providers, nil }
	}
	var rt durable.Runtime = holder.runtime
	if nilRuntime {
		rt = nil
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ops, err := broadcast.NewOperations(&broadcast.OperationDeps{
		Config:          cfg,
		Store:           store,
		Broadcaster:     broadcaster,
		Runtime:         rt,
		Clock:           clock,
		Effects:         effectsFn,
		EffectProviders: providersFn,
		Logger:          logger,
		Observer:        observer,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	holder.ops = ops
	holder.Rig = operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{broadcast.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			bindings := ops.Bindings()
			if wrapBindings != nil {
				return wrapBindings(bindings)
			}
			return bindings
		},
	})
	return holder
}

func (r *broadcastOpsRig) ensureSession(t *testing.T, sessionID string) {
	t.Helper()
	if _, err := r.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`, sessionID, operationtest.OwnerID); err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
}

func (r *broadcastOpsRig) agentNotify(t *testing.T, key, sessionID string, origin turn.Origin, tracked, tainted bool, input string) operationtest.Outcome {
	t.Helper()
	r.ensureSession(t, sessionID)
	req := operationtest.RequestFor("aura_broadcast_notify", json.RawMessage(input), key)
	req.SessionID = sessionID
	req.Origin = origin
	req.ContentTaintTracked = tracked
	req.Tainted = tainted
	return r.Execute(t.Context(), req)
}

func TestNotifyGoesOnlyToOwnerDestination(t *testing.T) {
	t.Run("no destination parameter on any surface", func(t *testing.T) {
		catalog := broadcast.Catalog()
		var notify *operation.Descriptor
		for i := range catalog.Descriptors {
			if catalog.Descriptors[i].ID == "broadcast.notify" {
				notify = &catalog.Descriptors[i]
			}
		}
		if notify == nil {
			t.Fatal("broadcast.notify missing from catalog")
		}
		if notify.Projects(operation.SurfaceChat) {
			t.Error("broadcast.notify must not project to chat")
		}
		for _, p := range notify.Params {
			switch p.Name {
			case "destination", "channel", "recipient", "address", "target", "to", "alias":
				t.Errorf("broadcast.notify declares destination parameter %q", p.Name)
			}
		}
		schema, err := notify.SchemaFor(operation.SurfaceAgent)
		if err != nil {
			t.Fatalf("SchemaFor(agent): %v", err)
		}
		if strings.Contains(string(schema), "destination") || strings.Contains(string(schema), "channel") {
			t.Errorf("agent schema mentions destination/channel: %s", schema)
		}
	})

	t.Run("submits only to owner_destination without a card on attended and scheduled turns", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)

		for _, tc := range []struct {
			key     string
			session string
			origin  turn.Origin
		}{
			{"key-att", "sess-att-1234", turn.OriginTerminal},
			{"key-sched", "cron:nightly:20261129T120000.000000000", turn.OriginSchedule},
		} {
			got := rig.agentNotify(t, tc.key, tc.session, tc.origin, true, false, `{"message":"hello owner","priority":"warning"}`)
			if got.Class != toolbroker.ResultOK {
				t.Fatalf("%s: outcome = %+v, want ok", tc.key, got)
			}
		}
		if prompts := rig.Prompts(); len(prompts) != 0 {
			t.Fatalf("approval prompts = %d, want 0 for owner notices", len(prompts))
		}
		items, err := rig.store.ListItems(t.Context(), nil, 10)
		if err != nil {
			t.Fatalf("ListItems: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("items = %d, want 2", len(items))
		}
		for i := range items {
			if items[i].DestinationAlias != "me" {
				t.Errorf("item %s destination = %q, want me", items[i].ID, items[i].DestinationAlias)
			}
		}
	})

	t.Run("fails definitively capability_unavailable when owner_destination is empty", func(t *testing.T) {
		cfg := broadcast.Default()
		cfg.Destinations = map[string]string{"ops": "discord:ops"}
		cfg.OwnerDestination = ""
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{config: &cfg})

		got := rig.agentNotify(t, "key-empty", "sess-1", turn.OriginTerminal, true, false, `{"message":"hello"}`)
		if got.Class != toolbroker.ResultExecutionFailed || !strings.Contains(got.Err.Error(), string(broadcast.ErrorCodeCapabilityUnavailable)) {
			t.Fatalf("outcome = %+v, want capability_unavailable", got)
		}
		intents, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateFailed, 10)
		if err != nil {
			t.Fatalf("List failed intents: %v", err)
		}
		if len(intents) != 1 || intents[0].SafeErrorCode != string(broadcast.ErrorCodeCapabilityUnavailable) {
			t.Fatalf("failed intents = %+v, want one failed capability_unavailable", intents)
		}
		unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10)
		if err != nil {
			t.Fatalf("List unknown intents: %v", err)
		}
		if len(unknown) != 0 {
			t.Fatalf("unknown intents = %d, want 0", len(unknown))
		}
	})
}

func TestNotifyPriorityBySurface(t *testing.T) {
	rig := newBroadcastOpsRig(t, nil)

	descriptor, ok := rig.Registry.Descriptor("broadcast.notify")
	if !ok {
		t.Fatal("broadcast.notify descriptor missing")
	}
	agentSchema, err := descriptor.SchemaFor(operation.SurfaceAgent)
	if err != nil {
		t.Fatalf("SchemaFor(agent): %v", err)
	}
	if strings.Contains(string(agentSchema), broadcast.PriorityUrgent) {
		t.Errorf("agent schema exposes urgent priority: %s", agentSchema)
	}

	gotUrgent := rig.agentNotify(t, "key-urg", "sess-1", turn.OriginTerminal, true, false, `{"message":"wake up","priority":"urgent"}`)
	if gotUrgent.Class != toolbroker.ResultInvalidArgument {
		t.Fatalf("agent urgent outcome = %+v, want invalid_argument", gotUrgent)
	}
	for i, priority := range []string{broadcast.PriorityInfo, broadcast.PriorityWarning} {
		got := rig.agentNotify(t, fmt.Sprintf("key-p-%d", i), "sess-1", turn.OriginTerminal, true, false, fmt.Sprintf(`{"message":"note","priority":%q}`, priority))
		if got.Class != toolbroker.ResultOK {
			t.Fatalf("agent %s outcome = %+v, want ok", priority, got)
		}
	}

	cliResult, err := rig.Registry.Invoke(t.Context(), "broadcast.notify", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"message":"urgent host alert","priority":"urgent"}`),
	})
	if err != nil {
		t.Fatalf("CLI urgent notify: %v", err)
	}
	if !strings.Contains(string(cliResult.Data), `"priority":"urgent"`) {
		t.Errorf("CLI result = %s, want priority urgent", cliResult.Data)
	}
}

func TestAgentNoticeIsRateLimitedAndMarked(t *testing.T) {
	t.Run("per-session cap leaves global budget for other sessions and rolling hour resets", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)

		for i := range 3 {
			got := rig.agentNotify(t, fmt.Sprintf("s1-%d", i), "sess-alpha", turn.OriginTerminal, true, false, `{"message":"hello"}`)
			if got.Class != toolbroker.ResultOK {
				t.Fatalf("sess-alpha[%d]: %+v", i, got)
			}
		}
		fourth := rig.agentNotify(t, "s1-3", "sess-alpha", turn.OriginTerminal, true, false, `{"message":"too many"}`)
		if fourth.Class != toolbroker.ResultExecutionFailed || !strings.Contains(fourth.Err.Error(), string(operation.ErrorCodeRateLimited)) {
			t.Fatalf("4th notice in sess-alpha = %+v, want operation_rate_limited", fourth)
		}
		failed, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateFailed, 10)
		if err != nil || len(failed) != 1 || failed[0].SafeErrorCode != string(operation.ErrorCodeRateLimited) {
			t.Fatalf("failed intents = %+v, %v", failed, err)
		}

		for s := range 2 {
			for i := range 3 {
				got := rig.agentNotify(t, fmt.Sprintf("s%d-%d", s+2, i), fmt.Sprintf("sess-other-%d", s), turn.OriginTerminal, true, false, `{"message":"hello"}`)
				if got.Class != toolbroker.ResultOK {
					t.Fatalf("other session %d[%d]: %+v", s, i, got)
				}
			}
		}
		tenth := rig.agentNotify(t, "s4-0", "sess-fourth", turn.OriginTerminal, true, false, `{"message":"tenth"}`)
		if tenth.Class != toolbroker.ResultOK {
			t.Fatalf("10th global notice = %+v, want ok", tenth)
		}
		eleventh := rig.agentNotify(t, "s4-1", "sess-fourth", turn.OriginTerminal, true, false, `{"message":"eleventh"}`)
		if eleventh.Class != toolbroker.ResultExecutionFailed || !strings.Contains(eleventh.Err.Error(), string(operation.ErrorCodeRateLimited)) {
			t.Fatalf("11th global notice = %+v, want operation_rate_limited", eleventh)
		}

		if _, err := rig.Registry.Invoke(t.Context(), "broadcast.notify", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"message":"cli ignores agent limit","priority":"urgent"}`),
		}); err != nil {
			t.Fatalf("CLI notice after agent cap exhausted: %v", err)
		}

		rig.Clock.Advance(time.Hour)
		afterWindow := rig.agentNotify(t, "s1-after", "sess-alpha", turn.OriginTerminal, true, false, `{"message":"fresh hour"}`)
		if afterWindow.Class != toolbroker.ResultOK {
			t.Fatalf("notice after rolling hour = %+v, want ok", afterWindow)
		}
	})

	t.Run("scheduled job runs share cron job bucket", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)
		for i := range 3 {
			session := fmt.Sprintf("cron:nightly:20261129T120%d00.000000000", i)
			got := rig.agentNotify(t, fmt.Sprintf("cron-%d", i), session, turn.OriginSchedule, true, false, `{"message":"summary"}`)
			if got.Class != toolbroker.ResultOK {
				t.Fatalf("cron run %d: %+v", i, got)
			}
		}
		over := rig.agentNotify(t, "cron-3", "cron:nightly:20261129T120300.000000000", turn.OriginSchedule, true, false, `{"message":"fourth"}`)
		if over.Class != toolbroker.ResultExecutionFailed || !strings.Contains(over.Err.Error(), string(operation.ErrorCodeRateLimited)) {
			t.Fatalf("4th cron notice = %+v, want operation_rate_limited", over)
		}
	})

	t.Run("replayed or resumed notice submits once and counts once", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)
		rig.ensureSession(t, "sess-dup")
		req := operationtest.RequestFor("aura_broadcast_notify", json.RawMessage(`{"message":"once only"}`), "dup-key")
		req.SessionID = "sess-dup"
		req.ContentTaintTracked = true
		first := rig.Execute(t.Context(), req)
		if first.Class != toolbroker.ResultOK {
			t.Fatalf("first: %+v", first)
		}
		second := rig.Execute(t.Context(), req)
		if second.Class != toolbroker.ResultOK {
			t.Fatalf("replay: %+v", second)
		}
		if first.Output != second.Output {
			t.Fatalf("replay output %s != first %s", second.Output, first.Output)
		}
		items, err := rig.store.ListItems(t.Context(), nil, 10)
		if err != nil {
			t.Fatalf("ListItems: %v", err)
		}
		if len(items) != 1 {
			t.Fatalf("broadcast items = %d, want 1", len(items))
		}
		for i := range 2 {
			got := rig.agentNotify(t, fmt.Sprintf("dup-extra-%d", i), "sess-dup", turn.OriginTerminal, true, false, `{"message":"more"}`)
			if got.Class != toolbroker.ResultOK {
				t.Fatalf("remaining per-session slot %d failed: %+v", i, got)
			}
		}
	})

	t.Run("provenance lines and taint flags match ContentTaintTracked and Tainted", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)

		cases := []struct {
			name        string
			key         string
			session     string
			origin      turn.Origin
			tracked     bool
			tainted     bool
			wantPrefix  string
			wantQuoted  bool
			wantTainted bool
		}{
			{
				name:        "untracked carries session provenance line and quotes",
				key:         "prov-untracked",
				session:     "abcdefgh12345678",
				origin:      turn.Origin("telegram:main"),
				tracked:     false,
				tainted:     false,
				wantPrefix:  "From Aura, session telegram:main/abcdefgh; the conversation may have read untrusted content:\n",
				wantQuoted:  true,
				wantTainted: true,
			},
			{
				name:        "tracked and tainted carries tainted provenance line and quotes",
				key:         "prov-tainted",
				session:     "sess-tainted",
				origin:      turn.OriginTerminal,
				tracked:     true,
				tainted:     true,
				wantPrefix:  "From a conversation that read untrusted content:\n",
				wantQuoted:  true,
				wantTainted: true,
			},
			{
				name:        "tracked and clean delivers plain text untainted",
				key:         "prov-clean",
				session:     "sess-clean",
				origin:      turn.OriginTerminal,
				tracked:     true,
				tainted:     false,
				wantPrefix:  "plain alert",
				wantQuoted:  false,
				wantTainted: false,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := rig.agentNotify(t, tc.key, tc.session, tc.origin, tc.tracked, tc.tainted, `{"message":"plain alert"}`)
				if got.Class != toolbroker.ResultOK {
					t.Fatalf("outcome = %+v, want ok", got)
				}
				var out struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal([]byte(got.Output), &out); err != nil {
					t.Fatalf("unmarshal output: %v", err)
				}
				item, err := rig.store.Item(t.Context(), out.ID)
				if err != nil {
					t.Fatalf("store.Item: %v", err)
				}
				rendered := broadcast.RenderText(item.ContentJSON)
				if tc.wantQuoted {
					want := tc.wantPrefix + turn.QuoteUntrusted("plain alert")
					if rendered != want {
						t.Errorf("delivered text = %q, want %q", rendered, want)
					}
				} else if rendered != tc.wantPrefix {
					t.Errorf("delivered text = %q, want %q", rendered, tc.wantPrefix)
				}
				if item.Tainted != tc.wantTainted {
					t.Errorf("item.Tainted = %t, want %t", item.Tainted, tc.wantTainted)
				}
			})
		}
	})
}

func TestBroadcastOperationsParity(t *testing.T) {
	t.Run("status hides content by default and filters states across CLI, chat, and agent", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)
		now := rig.Clock.Now().UTC()
		for _, rec := range []*broadcast.ItemRecord{
			{
				ID: "bcst-1", Producer: "cron", IdempotencyKey: "k1", ContentDigest: "d1", Priority: broadcast.PriorityInfo,
				DestinationAlias: "me", ContentJSON: `{"text":"secret plans"}`, State: broadcast.StateScheduled,
				NotBefore: now, CreatedAt: now, UpdatedAt: now,
			},
			{
				ID: "bcst-2", Producer: "cron", IdempotencyKey: "k2", ContentDigest: "d2", Priority: broadcast.PriorityWarning,
				DestinationAlias: "me", ContentJSON: `{"text":"held note"}`, State: broadcast.StateHeld,
				NotBefore: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
			},
		} {
			if _, _, err := rig.store.Insert(t.Context(), rec); err != nil {
				t.Fatalf("Insert %s: %v", rec.ID, err)
			}
		}

		cliRes, err := rig.Registry.Invoke(t.Context(), "broadcast.status", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("CLI status: %v", err)
		}
		chatRes, err := rig.Registry.Invoke(t.Context(), "broadcast.status", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
			Input:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("chat status: %v", err)
		}
		agentRes := rig.Execute(t.Context(), operationtest.RequestFor("aura_broadcast_status", json.RawMessage(`{}`), "st-1"))
		if agentRes.Class != toolbroker.ResultOK {
			t.Fatalf("agent status: %+v", agentRes)
		}
		if string(cliRes.Data) != string(chatRes.Data) || string(cliRes.Data) != agentRes.Output {
			t.Fatalf("status parity mismatch:\ncli=%s\nchat=%s\nagent=%s", cliRes.Data, chatRes.Data, agentRes.Output)
		}
		if strings.Contains(string(cliRes.Data), "secret plans") {
			t.Errorf("default status leaked content: %s", cliRes.Data)
		}

		shownRes, err := rig.Registry.Invoke(t.Context(), "broadcast.status", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"state":"held","show_content":true}`),
		})
		if err != nil {
			t.Fatalf("status --state held --show-content: %v", err)
		}
		if !strings.Contains(string(shownRes.Data), "held note") || strings.Contains(string(shownRes.Data), "bcst-1") {
			t.Errorf("filtered status = %s", shownRes.Data)
		}

		if _, err := rig.Registry.Invoke(t.Context(), "broadcast.status", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"state":"flying"}`),
		}); err == nil {
			t.Error("invalid state accepted")
		}
	})

	t.Run("reconcile settles unknown effects and restarts due items", func(t *testing.T) {
		cases := []struct {
			name         string
			resolved     *effect.Intent
			reconcileErr error
			wantResult   string
			wantState    string
		}{
			{"succeeded", &effect.Intent{ID: "eff-1", Provider: "discord", State: effect.StateSucceeded}, nil, "settled succeeded", broadcast.StateSucceeded},
			{"failed", &effect.Intent{ID: "eff-1", Provider: "discord", State: effect.StateFailed}, nil, "settled failed", broadcast.StateFailed},
			{"still unknown", &effect.Intent{ID: "eff-1", Provider: "discord", State: effect.StateUnknown}, nil, "unchanged (effect still unknown)", broadcast.StateUnknown},
			{"inconclusive", nil, errors.New("timeout"), "unchanged (reconciliation inconclusive)", broadcast.StateUnknown},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rig := newBroadcastOpsRig(t, &broadcastRigOpts{
					reconciler: &fakeEffectReconciler{
						intent:    &effect.Intent{ID: "eff-1", Provider: "discord", State: effect.StateUnknown},
						resolved:  tc.resolved,
						reconcile: tc.reconcileErr,
					},
					effectProviders: map[string]effect.Provider{"discord": fakeEffectProvider{}},
				})
				if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES ('sess-rec','broadcast','{}','2026-09-12T12:00:00Z','2026-09-12T12:00:00Z')`); err != nil {
					t.Fatalf("seed session: %v", err)
				}
				if _, err := rig.DB.ExecContext(t.Context(), `INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, updated_at) VALUES ('eff-1','sess-rec','','','k-eff','discord','send_message','effectful','unknown','digest','{}','2026-09-12T12:00:00Z','2026-09-12T12:00:00Z')`); err != nil {
					t.Fatalf("seed effect_intent: %v", err)
				}
				now := rig.Clock.Now().UTC()
				if _, _, err := rig.store.Insert(t.Context(), &broadcast.ItemRecord{
					ID: "bcst-1", Producer: "cron", IdempotencyKey: "k1", ContentDigest: "d1", Priority: broadcast.PriorityInfo,
					DestinationAlias: "me", ContentJSON: `{"text":"x"}`, State: broadcast.StateUnknown, EffectID: "eff-1",
					NotBefore: now, CreatedAt: now, UpdatedAt: now,
				}); err != nil {
					t.Fatalf("Insert: %v", err)
				}

				res, err := rig.Registry.Invoke(t.Context(), "broadcast.reconcile", &operation.Call{
					Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
					Input:  json.RawMessage(`{"id":"bcst-1"}`),
				})
				if err != nil {
					t.Fatalf("reconcile: %v", err)
				}
				if !strings.Contains(string(res.Data), tc.wantResult) {
					t.Errorf("result = %s, want %q", res.Data, tc.wantResult)
				}
				item, err := rig.store.Item(t.Context(), "bcst-1")
				if err != nil {
					t.Fatalf("Item: %v", err)
				}
				if item.State != tc.wantState {
					t.Errorf("state = %q, want %q", item.State, tc.wantState)
				}
			})
		}

		t.Run("missing broadcast prints error code once", func(t *testing.T) {
			rig := newBroadcastOpsRig(t, nil)
			_, err := rig.Registry.Invoke(t.Context(), "broadcast.reconcile", &operation.Call{
				Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
				Input:  json.RawMessage(`{"id":"missing"}`),
			})
			if err == nil {
				t.Fatal("missing broadcast succeeded")
			}
			if got := strings.Count(err.Error(), string(broadcast.ErrorCodeNotFound)); got != 1 {
				t.Errorf("error %q prints %s %d times, want 1", err.Error(), broadcast.ErrorCodeNotFound, got)
			}
		})
	})
}

func TestNotifyBlankMessageSettlesFailedWithoutConsumingQuota(t *testing.T) {
	rig := newBroadcastOpsRig(t, nil)
	got := rig.agentNotify(t, "key-blank", "sess-blank", turn.OriginTerminal, true, false, `{"message":"   "}`)
	if got.Class != toolbroker.ResultInvalidArgument {
		t.Fatalf("blank message outcome = %+v, want invalid_argument", got)
	}
	if got.Err == nil || !strings.Contains(got.Err.Error(), "message must not be blank") {
		t.Errorf("blank message err = %v, want safe detail", got.Err)
	}
	failed, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateFailed, 10)
	if err != nil {
		t.Fatalf("List failed intents: %v", err)
	}
	if len(failed) != 1 || failed[0].SafeErrorCode != string(operation.ErrorCodeInputInvalid) {
		t.Fatalf("failed intents = %+v, want one operation_input_invalid", failed)
	}
	unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10)
	if err != nil {
		t.Fatalf("List unknown intents: %v", err)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown intents = %d, want 0", len(unknown))
	}
	for i := range 3 {
		ok := rig.agentNotify(t, fmt.Sprintf("key-ok-%d", i), "sess-blank", turn.OriginTerminal, true, false, `{"message":"valid"}`)
		if ok.Class != toolbroker.ResultOK {
			t.Fatalf("quota slot %d after blank refusal = %+v, want ok", i, ok)
		}
	}
}

func TestNotifyResumeAfterExpiredLeaseCountsOnceEvenAtCap(t *testing.T) {
	reached := make(chan struct{})
	var killNext atomic.Bool
	killNext.Store(true)
	var rateLimitCalls atomic.Int32
	rig := newBroadcastOpsRig(t, &broadcastRigOpts{
		wrapBindings: func(bindings []operation.Binding) []operation.Binding {
			for i := range bindings {
				if bindings[i].ID != "broadcast.notify" {
					continue
				}
				innerHandle := bindings[i].Handle
				bindings[i].Handle = func(ctx context.Context, call *operation.Call) (operation.Result, error) {
					res, err := innerHandle(ctx, call)
					if err == nil && killNext.CompareAndSwap(true, false) {
						close(reached)
						<-ctx.Done()
						return operation.Result{}, ctx.Err()
					}
					return res, err
				}
				innerLimit := bindings[i].RateLimit
				bindings[i].RateLimit = func(ctx context.Context, call *operation.Call) error {
					rateLimitCalls.Add(1)
					return innerLimit(ctx, call)
				}
			}
			return bindings
		},
	})

	rig.ensureSession(t, "sess-resume")
	req := operationtest.RequestFor("aura_broadcast_notify", json.RawMessage(`{"message":"resumable alert"}`), "resume-key-1")
	req.SessionID = "sess-resume"
	req.ContentTaintTracked = true

	firstCtx, cancelFirst := context.WithCancel(t.Context())
	firstDone := make(chan operationtest.Outcome, 1)
	go func() { firstDone <- rig.Execute(firstCtx, req) }()
	<-reached
	cancelFirst()
	<-firstDone

	started, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateStarted, 10)
	if err != nil || len(started) != 1 {
		t.Fatalf("started intents after kill = %+v, %v; want 1", started, err)
	}
	itemsAfterKill, err := rig.store.ListItems(t.Context(), nil, 10)
	if err != nil || len(itemsAfterKill) != 1 {
		t.Fatalf("items after kill = %d, %v; want 1", len(itemsAfterKill), err)
	}
	originalItemID := itemsAfterKill[0].ID

	for i := range 2 {
		got := rig.agentNotify(t, fmt.Sprintf("fill-%d", i), "sess-resume", turn.OriginTerminal, true, false, `{"message":"fill"}`)
		if got.Class != toolbroker.ResultOK {
			t.Fatalf("fill[%d] = %+v, want ok", i, got)
		}
	}
	capped := rig.agentNotify(t, "over-cap", "sess-resume", turn.OriginTerminal, true, false, `{"message":"over"}`)
	if capped.Class != toolbroker.ResultExecutionFailed || !strings.Contains(capped.Err.Error(), string(operation.ErrorCodeRateLimited)) {
		t.Fatalf("4th notice at cap = %+v, want operation_rate_limited", capped)
	}

	limitCallsBeforeResume := rateLimitCalls.Load()
	rig.Clock.Advance(61 * time.Second)
	resumed := rig.Execute(t.Context(), req)
	if resumed.Class != toolbroker.ResultOK {
		t.Fatalf("resumed outcome = %+v, want ok", resumed)
	}
	if rateLimitCalls.Load() != limitCallsBeforeResume {
		t.Errorf("rate limit calls increased on resume from %d to %d", limitCallsBeforeResume, rateLimitCalls.Load())
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(resumed.Output), &out); err != nil {
		t.Fatalf("unmarshal resumed output: %v", err)
	}
	if out.ID != originalItemID {
		t.Errorf("resumed item id = %q, want original %q", out.ID, originalItemID)
	}
	if stillStarted, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateStarted, 10); err != nil || len(stillStarted) != 0 {
		t.Fatalf("started intents after resume = %d, %v; want 0", len(stillStarted), err)
	}
	if unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10); err != nil || len(unknown) != 0 {
		t.Fatalf("unknown intents after resume = %d, %v; want 0", len(unknown), err)
	}
	allItems, err := rig.store.ListItems(t.Context(), nil, 10)
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	if len(allItems) != 3 {
		t.Fatalf("broadcast items = %d, want 3 (resumed item deduplicated and counted once)", len(allItems))
	}
}

func TestNotifyConcurrentRateLimitContention(t *testing.T) {
	t.Run("per-session cap under concurrent bursts", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)
		rig.ensureSession(t, "sess-burst")

		const total = 10
		outcomes := make([]operationtest.Outcome, total)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range total {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := operationtest.RequestFor("aura_broadcast_notify", json.RawMessage(`{"message":"burst"}`), fmt.Sprintf("burst-s-%d", i))
				req.SessionID = "sess-burst"
				req.ContentTaintTracked = true
				outcomes[i] = rig.Execute(t.Context(), req)
			}()
		}
		close(start)
		wg.Wait()

		var okCount, limitedCount int
		for i, outcome := range outcomes {
			switch outcome.Class {
			case toolbroker.ResultOK:
				okCount++
			case toolbroker.ResultExecutionFailed:
				if outcome.Err != nil && strings.Contains(outcome.Err.Error(), string(operation.ErrorCodeRateLimited)) {
					limitedCount++
					continue
				}
				t.Errorf("worker %d unexpected failure: %+v", i, outcome)
			default:
				t.Errorf("worker %d unexpected outcome: %+v", i, outcome)
			}
		}
		if okCount != 3 || limitedCount != total-3 {
			t.Fatalf("ok=%d limited=%d, want ok=3 limited=%d", okCount, limitedCount, total-3)
		}
		if unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 20); err != nil || len(unknown) != 0 {
			t.Fatalf("unknown intents = %d, %v; want 0", len(unknown), err)
		}
		if items, err := rig.store.ListItems(t.Context(), nil, 20); err != nil || len(items) != 3 {
			t.Fatalf("broadcast items = %d, %v; want 3", len(items), err)
		}
	})

	t.Run("global cap across sessions under concurrent bursts", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, nil)
		const sessions = 10
		const perSession = 2
		const total = sessions * perSession
		for s := range sessions {
			rig.ensureSession(t, fmt.Sprintf("sess-g-%d", s))
		}

		outcomes := make([]operationtest.Outcome, total)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range total {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := operationtest.RequestFor("aura_broadcast_notify", json.RawMessage(`{"message":"global burst"}`), fmt.Sprintf("burst-g-%d", i))
				req.SessionID = fmt.Sprintf("sess-g-%d", i%sessions)
				req.ContentTaintTracked = true
				outcomes[i] = rig.Execute(t.Context(), req)
			}()
		}
		close(start)
		wg.Wait()

		var okCount, limitedCount int
		for i, outcome := range outcomes {
			switch outcome.Class {
			case toolbroker.ResultOK:
				okCount++
			case toolbroker.ResultExecutionFailed:
				if outcome.Err != nil && strings.Contains(outcome.Err.Error(), string(operation.ErrorCodeRateLimited)) {
					limitedCount++
					continue
				}
				t.Errorf("worker %d unexpected failure: %+v", i, outcome)
			default:
				t.Errorf("worker %d unexpected outcome: %+v", i, outcome)
			}
		}
		if okCount != 10 || limitedCount != total-10 {
			t.Fatalf("ok=%d limited=%d, want ok=10 limited=%d", okCount, limitedCount, total-10)
		}
		if unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 30); err != nil || len(unknown) != 0 {
			t.Fatalf("unknown intents = %d, %v; want 0", len(unknown), err)
		}
		if items, err := rig.store.ListItems(t.Context(), nil, 30); err != nil || len(items) != 10 {
			t.Fatalf("broadcast items = %d, %v; want 10", len(items), err)
		}
	})
}

func TestBroadcastStatusDeduplicatesStateFilter(t *testing.T) {
	rig := newBroadcastOpsRig(t, nil)
	now := rig.Clock.Now().UTC()
	if _, _, err := rig.store.Insert(t.Context(), &broadcast.ItemRecord{
		ID: "bcst-dup", Producer: "cron", IdempotencyKey: "k-dup", ContentDigest: "d-dup", Priority: broadcast.PriorityWarning,
		DestinationAlias: "me", ContentJSON: `{"text":"held once"}`, State: broadcast.StateHeld,
		NotBefore: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	res, err := rig.Registry.Invoke(t.Context(), "broadcast.status", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  json.RawMessage(`{"state":"held,held"}`),
	})
	if err != nil {
		t.Fatalf("status --state held,held: %v", err)
	}
	var out struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Rows) != 1 {
		t.Fatalf("rows = %d, want 1 (%s)", len(out.Rows), res.Data)
	}
}

func TestBroadcastReconcilePreSideEffectRefusalsAreNotPerformed(t *testing.T) {
	seedUnknown := func(t *testing.T, rig *broadcastOpsRig) {
		t.Helper()
		if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES ('sess-rec','broadcast','{}','2026-09-12T12:00:00Z','2026-09-12T12:00:00Z')`); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		if _, err := rig.DB.ExecContext(t.Context(), `INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, updated_at) VALUES ('eff-1','sess-rec','','','k-eff','discord','send_message','effectful','unknown','digest','{}','2026-09-12T12:00:00Z','2026-09-12T12:00:00Z')`); err != nil {
			t.Fatalf("seed effect_intent: %v", err)
		}
		now := rig.Clock.Now().UTC()
		if _, _, err := rig.store.Insert(t.Context(), &broadcast.ItemRecord{
			ID: "bcst-u1", Producer: "cron", IdempotencyKey: "k-u1", ContentDigest: "d-u1", Priority: broadcast.PriorityInfo,
			DestinationAlias: "me", ContentJSON: `{"text":"x"}`, State: broadcast.StateUnknown, EffectID: "eff-1",
			NotBefore: now, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}

	cases := []struct {
		name string
		opts *broadcastRigOpts
		seed bool
		id   string
	}{
		{name: "blank id", id: "   "},
		{name: "missing broadcast", id: "missing"},
		{name: "effects unavailable", seed: true, id: "bcst-u1", opts: &broadcastRigOpts{
			effectsFn:       func() (broadcast.EffectReconciler, error) { return nil, errors.New("effects db down") },
			effectProviders: map[string]effect.Provider{"discord": fakeEffectProvider{}},
		}},
		{name: "get intent error", seed: true, id: "bcst-u1", opts: &broadcastRigOpts{
			reconciler:      &fakeEffectReconciler{intentErr: errors.New("intent lookup failed")},
			effectProviders: map[string]effect.Provider{"discord": fakeEffectProvider{}},
		}},
		{name: "providers unavailable", seed: true, id: "bcst-u1", opts: &broadcastRigOpts{
			reconciler:        &fakeEffectReconciler{intent: &effect.Intent{ID: "eff-1", Provider: "discord", State: effect.StateUnknown}},
			effectProvidersFn: func() (map[string]effect.Provider, error) { return nil, errors.New("providers down") },
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newBroadcastOpsRig(t, tc.opts)
			if tc.seed {
				seedUnknown(t, rig)
			}
			chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry})
			if err != nil {
				t.Fatalf("NewChat: %v", err)
			}
			input, err := json.Marshal(map[string]string{"id": tc.id})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			reply := chat.Run(t.Context(), &command.OperationRun{
				Caller:         &command.Caller{PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
				Plan:           &command.OperationPlan{Operation: "broadcast.reconcile", Input: input},
				IdempotencyKey: "rec-" + tc.name,
			})
			if reply.Fate != command.FateNotPerformed {
				t.Errorf("chat fate = %q, want not_performed (lines=%q)", reply.Fate, reply.Lines)
			}
		})
	}
}

func TestListAgentNoticesSinceInvalidTimestampReturnsUnavailable(t *testing.T) {
	rig := newBroadcastOpsRig(t, nil)
	if _, err := rig.DB.ExecContext(t.Context(), `INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, created_at, updated_at) VALUES ('bcst-bad','agent-notice:sess-1','k-bad','d-bad','info','me','{"text":"x"}','scheduled','2026-11-29T12:00:00Z','not-a-timestamp','2026-11-29T12:00:00Z')`); err != nil {
		t.Fatalf("insert bad timestamp: %v", err)
	}
	_, err := rig.store.ListAgentNoticesSince(t.Context(), "agent-notice:", rig.Clock.Now().Add(-time.Hour))
	if !fault.HasCode(err, broadcast.ErrorCodeUnavailable) {
		t.Fatalf("ListAgentNoticesSince err = %v, want %s", err, broadcast.ErrorCodeUnavailable)
	}
}

type reconcileResultJSON struct {
	ID       string `json:"id"`
	Result   string `json:"result"`
	State    string `json:"state"`
	EffectID string `json:"effect_id"`
	ResendID string `json:"resend_id"`
}

func (r *broadcastOpsRig) invokeReconcile(t *testing.T, input map[string]any) (reconcileResultJSON, error) {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal reconcile input: %v", err)
	}
	res, err := r.Registry.Invoke(t.Context(), "broadcast.reconcile", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
		Input:  raw,
	})
	if err != nil {
		return reconcileResultJSON{}, err
	}
	var out reconcileResultJSON
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal reconcile output %s: %v", res.Data, err)
	}
	return out, nil
}

func (r *broadcastOpsRig) seedBroadcastEffect(t *testing.T, itemID, provider, intentState string, tainted bool) (intent *effect.Intent, leaseToken string) {
	t.Helper()
	r.ensureSession(t, "broadcast:me")
	prepared, err := r.Executor.Journal().Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:      "broadcast:me",
		IdempotencyKey: "bcst:" + itemID + ":a1",
		Provider:       provider,
		Operation:      "send_message",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{"text":"secret notice body"}`),
		EventKind:      effect.EventKindChannelRequested,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	started, err := r.Executor.Journal().Start(t.Context(), prepared.ID)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	intent = started
	switch intentState {
	case string(effect.StateUnknown):
		intent, err = r.Executor.Journal().MarkUnknown(t.Context(), started.ID, started.LeaseToken)
	case string(effect.StateSucceeded):
		intent, err = r.Executor.Journal().Succeed(t.Context(), started.ID, started.LeaseToken, json.RawMessage(`{"message_id":"m1"}`))
	case string(effect.StateFailed):
		intent, err = r.Executor.Journal().Fail(t.Context(), started.ID, started.LeaseToken, "provider_rejected")
	}
	if err != nil {
		t.Fatalf("transition intent to %s: %v", intentState, err)
	}
	now := r.Clock.Now().UTC()
	if _, _, err := r.store.Insert(t.Context(), &broadcast.ItemRecord{
		ID:               itemID,
		Producer:         "cron",
		IdempotencyKey:   "key-" + itemID,
		ContentDigest:    "digest-" + itemID,
		Priority:         broadcast.PriorityWarning,
		DestinationAlias: "me",
		ContentJSON:      `{"text":"secret notice body"}`,
		State:            broadcast.StateUnknown,
		EffectID:         intent.ID,
		NotBefore:        now,
		CreatedAt:        now,
		UpdatedAt:        now,
		AttemptCount:     1,
		Tainted:          tainted,
	}); err != nil {
		t.Fatalf("Insert broadcast_item: %v", err)
	}
	return intent, started.LeaseToken
}

func TestBroadcastReconcileMarkSent(t *testing.T) {
	cases := []struct {
		name        string
		intentState string
		expireLease bool
	}{
		{name: "unknown intent", intentState: string(effect.StateUnknown)},
		{name: "lease-expired started intent", intentState: string(effect.StateStarted), expireLease: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			var observed []broadcast.Observation
			rig := newBroadcastOpsRig(t, &broadcastRigOpts{
				useRealJournal: true,
				logger:         slog.New(slog.NewTextHandler(&logs, nil)),
				observer: func(_ context.Context, obs *broadcast.Observation) {
					observed = append(observed, *obs)
				},
			})
			intent, oldToken := rig.seedBroadcastEffect(t, "bcst-ms-1", "discord", tc.intentState, false)
			if tc.expireLease {
				rig.Clock.Advance(61 * time.Second)
			}

			out, err := rig.invokeReconcile(t, map[string]any{
				"id":     "bcst-ms-1",
				"action": broadcast.ReconcileActionMarkSent,
				"reason": "verified in discord channel",
			})
			if err != nil {
				t.Fatalf("reconcile mark_sent: %v", err)
			}
			if out.ID != "bcst-ms-1" || out.Result != "marked sent" || out.State != broadcast.StateSucceeded || out.EffectID != intent.ID || out.ResendID != "" {
				t.Fatalf("output = %+v", out)
			}

			gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
			if err != nil {
				t.Fatalf("Get intent: %v", err)
			}
			if gotIntent.State != effect.StateSucceeded {
				t.Fatalf("intent.State = %s, want %s", gotIntent.State, effect.StateSucceeded)
			}
			gotItem, err := rig.store.Item(t.Context(), "bcst-ms-1")
			if err != nil {
				t.Fatalf("Item: %v", err)
			}
			if gotItem.State != broadcast.StateSucceeded {
				t.Fatalf("item.State = %s, want %s", gotItem.State, broadcast.StateSucceeded)
			}

			var action, ownerID, reason string
			if err := rig.DB.QueryRowContext(t.Context(), `SELECT action, owner_id, reason FROM effect_approval WHERE intent_id = ?`, intent.ID).Scan(&action, &ownerID, &reason); err != nil {
				t.Fatalf("query effect_approval: %v", err)
			}
			if action != string(effect.ApprovalActionMarkSucceeded) || ownerID != operationtest.OwnerID || reason != "verified in discord channel" {
				t.Fatalf("audit row = (%q, %q, %q)", action, ownerID, reason)
			}

			if tc.expireLease {
				if _, err := rig.Executor.Journal().Succeed(t.Context(), intent.ID, oldToken, json.RawMessage(`{}`)); !fault.HasCode(err, effect.ErrorCodeLeaseLost) {
					t.Fatalf("zombie Succeed err = %v, want %s", err, effect.ErrorCodeLeaseLost)
				}
			}

			if len(observed) != 1 || observed[0].Result != broadcast.ResultDelivered || observed[0].State != broadcast.StateSucceeded {
				t.Fatalf("observed = %+v, want one ResultDelivered", observed)
			}
			logText := logs.String()
			if !strings.Contains(logText, "broadcast resolved by operator") || strings.Contains(logText, "secret notice body") || strings.Contains(logText, "verified in discord channel") {
				t.Fatalf("unexpected log output: %s", logText)
			}
		})
	}
}

func TestBroadcastReconcileAbandon(t *testing.T) {
	var observed []broadcast.Observation
	rig := newBroadcastOpsRig(t, &broadcastRigOpts{
		useRealJournal: true,
		observer: func(_ context.Context, obs *broadcast.Observation) {
			observed = append(observed, *obs)
		},
	})
	intent, _ := rig.seedBroadcastEffect(t, "bcst-ab-1", "telegram", string(effect.StateUnknown), false)

	out, err := rig.invokeReconcile(t, map[string]any{
		"id":     "bcst-ab-1",
		"action": broadcast.ReconcileActionAbandon,
		"reason": "stale alert no longer needed",
	})
	if err != nil {
		t.Fatalf("reconcile abandon: %v", err)
	}
	if out.ID != "bcst-ab-1" || out.Result != "abandoned" || out.State != broadcast.StateFailed || out.EffectID != intent.ID || out.ResendID != "" {
		t.Fatalf("output = %+v", out)
	}

	gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
	if err != nil {
		t.Fatalf("Get intent: %v", err)
	}
	if gotIntent.State != effect.StateFailed || gotIntent.SafeErrorCode != "broadcast_operator_abandoned" {
		t.Fatalf("intent = %+v, want failed broadcast_operator_abandoned", gotIntent)
	}
	gotItem, err := rig.store.Item(t.Context(), "bcst-ab-1")
	if err != nil {
		t.Fatalf("Item: %v", err)
	}
	if gotItem.State != broadcast.StateFailed {
		t.Fatalf("item.State = %s, want %s", gotItem.State, broadcast.StateFailed)
	}

	var action, ownerID, reason string
	if err := rig.DB.QueryRowContext(t.Context(), `SELECT action, owner_id, reason FROM effect_approval WHERE intent_id = ?`, intent.ID).Scan(&action, &ownerID, &reason); err != nil {
		t.Fatalf("query effect_approval: %v", err)
	}
	if action != string(effect.ApprovalActionMarkFailed) || ownerID != operationtest.OwnerID || reason != "stale alert no longer needed" {
		t.Fatalf("audit row = (%q, %q, %q)", action, ownerID, reason)
	}
	if len(observed) != 1 || observed[0].Result != broadcast.ResultFailed || observed[0].State != broadcast.StateFailed {
		t.Fatalf("observed = %+v, want one ResultFailed", observed)
	}
}

type recordingSender struct {
	mu       sync.Mutex
	requests []broadcast.SendRequest
	sent     chan broadcast.SendRequest
}

func (s *recordingSender) Send(_ context.Context, req *broadcast.SendRequest) (broadcast.SendOutcome, error) {
	s.mu.Lock()
	s.requests = append(s.requests, *req)
	s.mu.Unlock()
	if s.sent != nil {
		s.sent <- *req
	}
	return broadcast.SendOutcome{IntentID: "eff-new-" + req.IdempotencyKey, Succeeded: true}, nil
}

func TestBroadcastReconcileResendIdempotentAndTaintPreserving(t *testing.T) {
	var observed []broadcast.Observation
	rig := newBroadcastOpsRig(t, &broadcastRigOpts{
		useRealJournal: true,
		observer: func(_ context.Context, obs *broadcast.Observation) {
			observed = append(observed, *obs)
		},
	})
	sender := &recordingSender{sent: make(chan broadcast.SendRequest, 4)}
	runner, err := broadcast.NewRunner(&broadcast.RunnerDeps{
		Items:   rig.store,
		Routes:  map[string]string{"me": "telegram:owner-dm"},
		Senders: map[string]broadcast.Sender{"telegram": sender},
		Policy: broadcast.RunPolicy{
			MaxAttempts:    3,
			MaxDeliveryAge: time.Hour,
			MaxDigestItems: 20,
			MaxDigestBytes: 4096,
		},
		Starter: func(ctx context.Context, itemID string) error {
			return broadcast.StartItemRun(ctx, rig.runtime, itemID)
		},
		Clock:  rig.Clock,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	rig.runtime.RegisterHandler(broadcast.HandlerName, runner.Handle)

	intent, _ := rig.seedBroadcastEffect(t, "bcst-rs-1", "telegram", string(effect.StateUnknown), true)

	out, err := rig.invokeReconcile(t, map[string]any{
		"id":     "bcst-rs-1",
		"action": broadcast.ReconcileActionResend,
		"reason": "confirmed absent in telegram",
	})
	if err != nil {
		t.Fatalf("reconcile resend: %v", err)
	}
	if out.ID != "bcst-rs-1" || out.Result != "resent" || out.State != broadcast.StateCancelled || out.EffectID != intent.ID || out.ResendID == "" || out.ResendID == "bcst-rs-1" {
		t.Fatalf("output = %+v", out)
	}

	var sentReq broadcast.SendRequest
	select {
	case sentReq = <-sender.sent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for resend delivery")
	}

	gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
	if err != nil {
		t.Fatalf("Get intent: %v", err)
	}
	if gotIntent.State != effect.StateFailed || gotIntent.SafeErrorCode != "broadcast_operator_superseded" {
		t.Fatalf("intent = %+v, want failed broadcast_operator_superseded", gotIntent)
	}
	origItem, err := rig.store.Item(t.Context(), "bcst-rs-1")
	if err != nil {
		t.Fatalf("Item original: %v", err)
	}
	if origItem.State != broadcast.StateCancelled {
		t.Fatalf("original state = %s, want %s", origItem.State, broadcast.StateCancelled)
	}

	newItem, err := rig.store.Item(t.Context(), out.ResendID)
	if err != nil {
		t.Fatalf("Item resend: %v", err)
	}
	if newItem.Producer != "broadcast-reconcile" || newItem.IdempotencyKey != "resend:bcst-rs-1" {
		t.Fatalf("resend identity = (%q, %q)", newItem.Producer, newItem.IdempotencyKey)
	}
	if newItem.Priority != origItem.Priority || newItem.DestinationAlias != origItem.DestinationAlias ||
		newItem.ContentJSON != origItem.ContentJSON || newItem.ContentDigest != origItem.ContentDigest || !newItem.Tainted {
		t.Fatalf("resend fields mismatch: new=%+v orig=%+v", newItem, origItem)
	}
	if len(observed) != 1 || observed[0].Result != broadcast.ResultSubmitted || observed[0].State != broadcast.StateScheduled {
		t.Fatalf("observed = %+v, want one ResultSubmitted", observed)
	}

	wantKey := "bcst:" + out.ResendID + ":a1"
	if sentReq.IdempotencyKey != wantKey || !sentReq.Tainted {
		t.Fatalf("send request = %+v, want key %q tainted=true", sentReq, wantKey)
	}

	oldRunDone := make(chan struct{})
	rig.runtime.RegisterHandler(broadcast.HandlerName, func(ctx context.Context, inv durable.Invocation) error {
		defer close(oldRunDone)
		return runner.Handle(ctx, inv)
	})
	if _, err := rig.runtime.Start(t.Context(), durable.StartRequest{
		Handler: broadcast.HandlerName,
		Key:     "bcst-rs-1",
		Payload: []byte("bcst-rs-1"),
	}); err != nil {
		t.Fatalf("Start old run replay: %v", err)
	}
	select {
	case <-oldRunDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for old run replay")
	}
	sender.mu.Lock()
	totalSends := len(sender.requests)
	sender.mu.Unlock()
	if totalSends != 1 {
		t.Fatalf("sender calls after replaying old run = %d, want 1", totalSends)
	}

	_, err = rig.invokeReconcile(t, map[string]any{
		"id":     "bcst-rs-1",
		"action": broadcast.ReconcileActionResend,
		"reason": "duplicate resend",
	})
	if !fault.HasCode(err, broadcast.ErrorCodeConflict) {
		t.Fatalf("second resend err = %v, want %s", err, broadcast.ErrorCodeConflict)
	}
}

func TestBroadcastReconcileRefusesLiveLeaseAndTerminalStates(t *testing.T) {
	t.Run("refuses non-unknown broadcast item states", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{useRealJournal: true})
		now := rig.Clock.Now().UTC()
		for _, state := range []string{
			broadcast.StateHeld,
			broadcast.StateScheduled,
			broadcast.StateStarted,
			broadcast.StateSucceeded,
			broadcast.StateFailed,
			broadcast.StateCancelled,
		} {
			id := "bcst-st-" + state
			if _, _, err := rig.store.Insert(t.Context(), &broadcast.ItemRecord{
				ID: id, Producer: "cron", IdempotencyKey: "k-" + id, ContentDigest: "d-" + id,
				Priority: broadcast.PriorityInfo, DestinationAlias: "me", ContentJSON: `{"text":"x"}`,
				State: state, NotBefore: now, CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				t.Fatalf("Insert %s: %v", state, err)
			}
			for _, action := range []string{broadcast.ReconcileActionMarkSent, broadcast.ReconcileActionResend, broadcast.ReconcileActionAbandon} {
				_, err := rig.invokeReconcile(t, map[string]any{"id": id, "action": action, "reason": "should refuse"})
				if !fault.HasCode(err, broadcast.ErrorCodeConflict) {
					t.Errorf("state=%s action=%s err = %v, want %s", state, action, err, broadcast.ErrorCodeConflict)
				}
			}
		}
	})

	t.Run("refuses live-lease started intent without mutating either table", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{useRealJournal: true})
		intent, _ := rig.seedBroadcastEffect(t, "bcst-live-1", "discord", string(effect.StateStarted), false)

		for _, action := range []string{broadcast.ReconcileActionMarkSent, broadcast.ReconcileActionResend, broadcast.ReconcileActionAbandon} {
			_, err := rig.invokeReconcile(t, map[string]any{"id": "bcst-live-1", "action": action, "reason": "attempt during live lease"})
			if !fault.HasCode(err, effect.ErrorCodeInProgress) {
				t.Fatalf("action=%s err = %v, want %s", action, err, effect.ErrorCodeInProgress)
			}
			if got := strings.Count(err.Error(), string(effect.ErrorCodeInProgress)); got != 1 {
				t.Errorf("error %q prints %s %d times, want 1", err.Error(), effect.ErrorCodeInProgress, got)
			}
		}

		gotItem, err := rig.store.Item(t.Context(), "bcst-live-1")
		if err != nil || gotItem.State != broadcast.StateUnknown {
			t.Fatalf("item = %+v, %v; want state unknown", gotItem, err)
		}
		gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
		if err != nil || gotIntent.State != effect.StateStarted {
			t.Fatalf("intent = %+v, %v; want state started", gotIntent, err)
		}
		var approvals int
		if err := rig.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_approval`).Scan(&approvals); err != nil || approvals != 0 {
			t.Fatalf("approvals = %d, %v; want 0", approvals, err)
		}
	})

	t.Run("refuses already-terminal effect intents without mutating either table", func(t *testing.T) {
		for _, terminalState := range []string{string(effect.StateSucceeded), string(effect.StateFailed)} {
			t.Run(terminalState, func(t *testing.T) {
				rig := newBroadcastOpsRig(t, &broadcastRigOpts{useRealJournal: true})
				intent, _ := rig.seedBroadcastEffect(t, "bcst-term-"+terminalState, "discord", terminalState, false)

				for _, action := range []string{broadcast.ReconcileActionMarkSent, broadcast.ReconcileActionResend, broadcast.ReconcileActionAbandon} {
					_, err := rig.invokeReconcile(t, map[string]any{"id": "bcst-term-" + terminalState, "action": action, "reason": "attempt on terminal"})
					if !fault.HasCode(err, effect.ErrorCodeTransitionInvalid) {
						t.Fatalf("action=%s err = %v, want %s", action, err, effect.ErrorCodeTransitionInvalid)
					}
				}

				gotItem, err := rig.store.Item(t.Context(), "bcst-term-"+terminalState)
				if err != nil || gotItem.State != broadcast.StateUnknown {
					t.Fatalf("item = %+v, %v; want state unknown", gotItem, err)
				}
				gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
				if err != nil || string(gotIntent.State) != terminalState {
					t.Fatalf("intent = %+v, %v; want state %s", gotIntent, err, terminalState)
				}
			})
		}
	})
}

func TestBroadcastReconcileProbeHandlesStartedAndTerminalIntents(t *testing.T) {
	t.Run("live-lease started intent returns unchanged effect_in_progress", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{
			useRealJournal:  true,
			effectProviders: map[string]effect.Provider{"discord": fakeEffectProvider{}},
		})
		intent, _ := rig.seedBroadcastEffect(t, "bcst-p-live", "discord", string(effect.StateStarted), false)

		out, err := rig.invokeReconcile(t, map[string]any{"id": "bcst-p-live"})
		if err != nil {
			t.Fatalf("probe live started: %v", err)
		}
		if out.Result != "unchanged (effect_in_progress)" || out.State != broadcast.StateUnknown || out.EffectID != intent.ID {
			t.Fatalf("output = %+v", out)
		}
		gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
		if err != nil || gotIntent.State != effect.StateStarted {
			t.Fatalf("intent = %+v, %v; want still started", gotIntent, err)
		}
	})

	t.Run("expired started intent is claimed to unknown via takeover before probing", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{
			useRealJournal:  true,
			effectProviders: map[string]effect.Provider{"discord": fakeEffectProvider{}},
		})
		intent, oldToken := rig.seedBroadcastEffect(t, "bcst-p-exp", "discord", string(effect.StateStarted), false)
		rig.Clock.Advance(61 * time.Second)

		out, err := rig.invokeReconcile(t, map[string]any{"id": "bcst-p-exp"})
		if err != nil {
			t.Fatalf("probe expired started: %v", err)
		}
		if out.Result != "unchanged (effect_reconciliation_unsupported)" || out.State != broadcast.StateUnknown || out.EffectID != intent.ID {
			t.Fatalf("output = %+v", out)
		}
		gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
		if err != nil || gotIntent.State != effect.StateUnknown {
			t.Fatalf("intent = %+v, %v; want unknown after takeover", gotIntent, err)
		}
		if _, err := rig.Executor.Journal().Succeed(t.Context(), intent.ID, oldToken, json.RawMessage(`{}`)); !fault.HasCode(err, effect.ErrorCodeLeaseLost) {
			t.Fatalf("zombie Succeed after probe takeover err = %v, want %s", err, effect.ErrorCodeLeaseLost)
		}
	})

	t.Run("syncs unknown broadcast item when linked intent is already terminal", func(t *testing.T) {
		cases := []struct {
			name        string
			intentState string
			wantResult  string
			wantState   string
		}{
			{name: "succeeded", intentState: string(effect.StateSucceeded), wantResult: "settled succeeded", wantState: broadcast.StateSucceeded},
			{name: "failed", intentState: string(effect.StateFailed), wantResult: "settled failed", wantState: broadcast.StateFailed},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rig := newBroadcastOpsRig(t, &broadcastRigOpts{useRealJournal: true})
				intent, _ := rig.seedBroadcastEffect(t, "bcst-p-term-"+tc.name, "telegram", tc.intentState, false)

				out, err := rig.invokeReconcile(t, map[string]any{"id": "bcst-p-term-" + tc.name, "action": broadcast.ReconcileActionProbe})
				if err != nil {
					t.Fatalf("probe terminal %s: %v", tc.name, err)
				}
				if out.Result != tc.wantResult || out.State != tc.wantState || out.EffectID != intent.ID {
					t.Fatalf("output = %+v, want %q / %q", out, tc.wantResult, tc.wantState)
				}
				gotItem, err := rig.store.Item(t.Context(), "bcst-p-term-"+tc.name)
				if err != nil || gotItem.State != tc.wantState {
					t.Fatalf("item = %+v, %v; want %s", gotItem, err, tc.wantState)
				}
			})
		}
	})
}

func TestBroadcastReconcileInputValidationAndRouteFailure(t *testing.T) {
	t.Run("rejects invalid action and reason combinations", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{useRealJournal: true})
		rig.seedBroadcastEffect(t, "bcst-val-1", "discord", string(effect.StateUnknown), false)

		cases := []struct {
			name  string
			input map[string]any
		}{
			{name: "mark_sent missing reason", input: map[string]any{"id": "bcst-val-1", "action": "mark_sent"}},
			{name: "abandon blank reason", input: map[string]any{"id": "bcst-val-1", "action": "abandon", "reason": "   "}},
			{name: "resend missing reason", input: map[string]any{"id": "bcst-val-1", "action": "resend"}},
			{name: "probe with reason", input: map[string]any{"id": "bcst-val-1", "action": "probe", "reason": "not allowed"}},
			{name: "default probe with reason", input: map[string]any{"id": "bcst-val-1", "reason": "not allowed"}},
			{name: "unknown action", input: map[string]any{"id": "bcst-val-1", "action": "force_send", "reason": "nope"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := rig.invokeReconcile(t, tc.input)
				if !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
					t.Fatalf("%s err = %v, want %s", tc.name, err, operation.ErrorCodeInputInvalid)
				}
			})
		}
	})

	t.Run("resend fails closed on withdrawn alias without mutating state", func(t *testing.T) {
		cfg := broadcast.Default()
		cfg.QuietHours.Enabled = false
		cfg.Destinations = map[string]string{"ops": "discord:ops"}
		cfg.OwnerDestination = "ops"
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{
			config:         &cfg,
			useRealJournal: true,
		})
		intent, _ := rig.seedBroadcastEffect(t, "bcst-route-1", "telegram", string(effect.StateUnknown), false)

		_, err := rig.invokeReconcile(t, map[string]any{
			"id":     "bcst-route-1",
			"action": broadcast.ReconcileActionResend,
			"reason": "route was removed",
		})
		if !fault.HasCode(err, broadcast.ErrorCodeUnknownAlias) {
			t.Fatalf("withdrawn alias err = %v, want %s", err, broadcast.ErrorCodeUnknownAlias)
		}
		gotItem, err := rig.store.Item(t.Context(), "bcst-route-1")
		if err != nil || gotItem.State != broadcast.StateUnknown {
			t.Fatalf("item = %+v, %v; want still unknown", gotItem, err)
		}
		gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
		if err != nil || gotIntent.State != effect.StateUnknown {
			t.Fatalf("intent = %+v, %v; want still unknown", gotIntent, err)
		}
	})

	t.Run("resend fails closed when runtime is nil without mutating state", func(t *testing.T) {
		rig := newBroadcastOpsRig(t, &broadcastRigOpts{
			useRealJournal: true,
			nilRuntime:     true,
		})
		intent, _ := rig.seedBroadcastEffect(t, "bcst-rt-1", "telegram", string(effect.StateUnknown), false)

		_, err := rig.invokeReconcile(t, map[string]any{
			"id":     "bcst-rt-1",
			"action": broadcast.ReconcileActionResend,
			"reason": "runtime missing",
		})
		if !fault.HasCode(err, broadcast.ErrorCodeUnavailable) {
			t.Fatalf("nil runtime err = %v, want %s", err, broadcast.ErrorCodeUnavailable)
		}
		gotItem, err := rig.store.Item(t.Context(), "bcst-rt-1")
		if err != nil || gotItem.State != broadcast.StateUnknown {
			t.Fatalf("item = %+v, %v; want still unknown", gotItem, err)
		}
		gotIntent, err := rig.Executor.Journal().Get(t.Context(), intent.ID)
		if err != nil || gotIntent.State != effect.StateUnknown {
			t.Fatalf("intent = %+v, %v; want still unknown", gotIntent, err)
		}
	})
}

func TestBroadcastReconcileConcurrentRace(t *testing.T) {
	cases := []struct {
		name    string
		actions [2]string
	}{
		{name: "resend vs resend", actions: [2]string{broadcast.ReconcileActionResend, broadcast.ReconcileActionResend}},
		{name: "mark_sent vs abandon", actions: [2]string{broadcast.ReconcileActionMarkSent, broadcast.ReconcileActionAbandon}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newBroadcastOpsRig(t, &broadcastRigOpts{useRealJournal: true})
			intent, _ := rig.seedBroadcastEffect(t, "bcst-race-1", "telegram", string(effect.StateUnknown), false)

			type callResult struct {
				out reconcileResultJSON
				err error
			}
			results := make([]callResult, 2)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					raw, err := json.Marshal(map[string]any{
						"id":     "bcst-race-1",
						"action": tc.actions[i],
						"reason": fmt.Sprintf("concurrent-%d", i),
					})
					if err != nil {
						results[i] = callResult{err: err}
						return
					}
					res, err := rig.Registry.Invoke(t.Context(), "broadcast.reconcile", &operation.Call{
						Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner},
						Input:  raw,
					})
					if err != nil {
						results[i] = callResult{err: err}
						return
					}
					var out reconcileResultJSON
					if err := json.Unmarshal(res.Data, &out); err != nil {
						results[i] = callResult{err: err}
						return
					}
					results[i] = callResult{out: out}
				}()
			}
			close(start)
			wg.Wait()

			var successes, conflicts int
			for i, r := range results {
				switch {
				case r.err == nil:
					successes++
				case fault.HasCode(r.err, broadcast.ErrorCodeConflict):
					conflicts++
				default:
					t.Errorf("worker %d unexpected err: %v", i, r.err)
				}
			}
			if successes != 1 || conflicts != 1 {
				t.Fatalf("successes=%d conflicts=%d, want 1 and 1 (results=%+v)", successes, conflicts, results)
			}

			var approvals int
			if err := rig.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ?`, intent.ID).Scan(&approvals); err != nil {
				t.Fatalf("count approvals: %v", err)
			}
			if approvals != 1 {
				t.Fatalf("approvals = %d, want 1", approvals)
			}
			var resendCount int
			if err := rig.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM broadcast_item WHERE producer = 'broadcast-reconcile'`).Scan(&resendCount); err != nil {
				t.Fatalf("count resends: %v", err)
			}
			if tc.actions[0] == broadcast.ReconcileActionResend && resendCount != 1 {
				t.Fatalf("resendCount = %d, want 1", resendCount)
			}
			if tc.actions[0] != broadcast.ReconcileActionResend && resendCount != 0 {
				t.Fatalf("resendCount = %d, want 0", resendCount)
			}
		})
	}
}
