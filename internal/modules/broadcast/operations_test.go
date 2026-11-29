package broadcast_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/platform/command"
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
	intent    *effect.Intent
	intentErr error
	resolved  *effect.Intent
	reconcile error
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
	}
	holder := &broadcastOpsRig{store: store, runtime: durabletest.NewFake()}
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
	if providersFn == nil && providers != nil {
		providersFn = func() (map[string]effect.Provider, error) { return providers, nil }
	}
	ops, err := broadcast.NewOperations(&broadcast.OperationDeps{
		Config:          cfg,
		Store:           store,
		Broadcaster:     broadcaster,
		Runtime:         holder.runtime,
		Clock:           clock,
		Effects:         effectsFn,
		EffectProviders: providersFn,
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
