package smarthome

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type stubBridge struct {
	mu        sync.Mutex
	entities  map[string]EntitySnapshot
	callCount atomic.Int32
	callErr   error
	probeInfo BridgeInfo
}

func newStubBridge(ents ...EntitySnapshot) *stubBridge {
	m := make(map[string]EntitySnapshot, len(ents))
	for i := range ents {
		m[ents[i].EntityID] = ents[i]
	}
	return &stubBridge{
		entities:  m,
		probeInfo: BridgeInfo{Version: "2026.12.0", UnitSystem: "°C"},
	}
}

func (b *stubBridge) Probe(context.Context) (BridgeInfo, error) { return b.probeInfo, nil }

func (b *stubBridge) ListEntities(context.Context) ([]EntitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]EntitySnapshot, 0, len(b.entities))
	for k := range b.entities {
		out = append(out, b.entities[k])
	}
	return out, nil
}

func (b *stubBridge) GetEntityState(_ context.Context, entityID string) (EntitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ent, ok := b.entities[entityID]
	if !ok {
		return EntitySnapshot{}, errorf(ErrorCodeNotFound, "not found")
	}
	return ent, nil
}

func (b *stubBridge) CallService(_ context.Context, call *ServiceCall) ([]EntitySnapshot, error) {
	b.callCount.Add(1)
	b.mu.Lock()
	err := b.callErr
	ent := b.entities[call.EntityID]
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if exp := DeriveExpectedState(call.Domain, call.Service, call.Data); exp != "" {
		ent.State = exp
		ent.LastChangedAt = time.Now().UTC()
		b.mu.Lock()
		b.entities[call.EntityID] = ent
		b.mu.Unlock()
	}
	return []EntitySnapshot{ent}, nil
}

func (b *stubBridge) Subscribe(ctx context.Context, _ func(context.Context, *StateChangeEvent), _ func(bool, string)) error {
	<-ctx.Done()
	return ctx.Err()
}

type stubNotifier struct {
	mu   sync.Mutex
	reqs []NotifyRequest
}

func (n *stubNotifier) Notify(_ context.Context, req *NotifyRequest) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.reqs = append(n.reqs, *req)
	return "msg_1", nil
}

func (n *stubNotifier) list() []NotifyRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]NotifyRequest, len(n.reqs))
	copy(out, n.reqs)
	return out
}

type stubOwnerDest struct{ alias string }

func (d stubOwnerDest) DefaultDestination(context.Context) (string, error) { return d.alias, nil }

type stubEscalator struct {
	mu       sync.Mutex
	calls    []EscalationRequest
	decision EscalationDecision
	err      error
}

func (e *stubEscalator) RunEscalation(_ context.Context, req *EscalationRequest) (EscalationDecision, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, *req)
	return e.decision, e.err
}

type stubScriptEval struct {
	outcome trigger.Outcome
	calls   atomic.Int32
}

func (s *stubScriptEval) Evaluate(context.Context, *trigger.Spec, *trigger.Input) trigger.Outcome {
	s.calls.Add(1)
	return s.outcome
}

type stubCanvas struct {
	mu        sync.Mutex
	snapshots []CanvasPanelSnapshot
}

func (c *stubCanvas) PresentHomePanel(_ context.Context, snap *CanvasPanelSnapshot) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snapshots = append(c.snapshots, *snap)
	return nil
}

type stubSessionEnsurer struct {
	turns *turnstore.TurnStore
}

func (s stubSessionEnsurer) EnsureSession(ctx context.Context, sessionID string) error {
	if _, err := s.turns.Get(ctx, sessionID); err == nil {
		return nil
	}
	now := time.Now().UTC()
	return s.turns.CreateSession(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   "owner",
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	})
}

func openTestSmartHomeWithEffects(t *testing.T) (*SQLiteStore, *effect.Executor, SessionEnsurer) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "smarthome_fx.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations, err := sqlite.History(turnstore.Schema(), effect.Schema(), operation.Schema(), Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	turns := turnstore.NewTurnStore(db)
	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turns,
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	exec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	return store, exec, stubSessionEnsurer{turns: turns}
}

func TestHomeAssistantOfflineNeverGuessesState(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(EntitySnapshot{
		EntityID: "light.kitchen", Domain: "light", FriendlyName: "Kitchen", State: "on",
	})
	svc, err := NewService(&ServiceDeps{
		Config: Default(),
		Store:  store,
		Bridge: bridge,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, _, _, err := svc.SyncDevices(t.Context()); err != nil {
		t.Fatalf("SyncDevices: %v", err)
	}
	if _, err := store.AllowEntity(t.Context(), "light.kitchen", AccessModeControl, "", "owner", now); err != nil {
		t.Fatalf("AllowEntity: %v", err)
	}

	svc.SetBridgeOnline(false, "disconnected")
	ops, err := NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	statusRes, err := ops.handleStatus(t.Context(), &operation.Call{})
	if err != nil {
		t.Fatalf("handleStatus: %v", err)
	}
	var statusBody map[string]any
	if err := json.Unmarshal(statusRes.Data, &statusBody); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if statusBody["online"] != false {
		t.Fatalf("expected online=false, got %v", statusBody["online"])
	}

	listRes, err := ops.handleList(t.Context(), &operation.Call{Caller: operation.Caller{Surface: operation.SurfaceAgent}})
	if err != nil {
		t.Fatalf("handleList: %v", err)
	}
	var listBody struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listBody); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listBody.Rows) != 1 || listBody.Rows[0]["online"] != false || listBody.Rows[0]["state"] != "offline" {
		t.Fatalf("expected offline state without fabricating live state, got %+v", listBody.Rows)
	}
	offlineObs, err := svc.ProactiveObservations(t.Context(), now)
	if err != nil || len(offlineObs) != 1 || offlineObs[0].ExternalID != "bridge:offline" {
		t.Fatalf("expected only bridge:offline observation when offline, got %+v err=%v", offlineObs, err)
	}

	_, actErr := svc.Actuate(t.Context(), "idem_off_1", "owner", &ServiceCall{Domain: "light", Service: "turn_off", EntityID: "light.kitchen"})
	if !fault.HasCode(actErr, ErrorCodeBridgeOffline) {
		t.Fatalf("Actuate offline = %v, want smarthome_bridge_offline", actErr)
	}
	_, secErr := svc.SecurityActuate(t.Context(), "idem_off_2", "owner", &ServiceCall{Domain: "light", Service: "turn_off", EntityID: "light.kitchen"})
	if !fault.HasCode(secErr, ErrorCodeBridgeOffline) {
		t.Fatalf("SecurityActuate offline = %v, want smarthome_bridge_offline", secErr)
	}
}

func TestSecurityControlRefusedOnRegularActuate(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(
		EntitySnapshot{EntityID: "lock.front_door", Domain: "lock", FriendlyName: "Front Door", State: "locked"},
		EntitySnapshot{EntityID: "climate.living", Domain: "climate", FriendlyName: "Thermostat", State: "heat"},
	)
	svc, err := NewService(&ServiceDeps{
		Config: Default(),
		Store:  store,
		Bridge: bridge,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, _, _, err := svc.SyncDevices(t.Context()); err != nil {
		t.Fatalf("SyncDevices: %v", err)
	}
	if _, err := store.AllowEntity(t.Context(), "lock.front_door", AccessModeControl, "", "owner", now); err != nil {
		t.Fatalf("AllowEntity lock: %v", err)
	}
	if _, err := store.AllowEntity(t.Context(), "climate.living", AccessModeControl, "", "owner", now); err != nil {
		t.Fatalf("AllowEntity climate: %v", err)
	}

	_, err = svc.Actuate(t.Context(), "idem_lock", "owner", &ServiceCall{Domain: "lock", Service: "unlock", EntityID: "lock.front_door"})
	if !fault.HasCode(err, ErrorCodeSecurityControlRequired) {
		t.Fatalf("Actuate on lock = %v, want smarthome_security_control_required", err)
	}

	_, err = svc.Actuate(t.Context(), "idem_clim_high", "owner", &ServiceCall{
		Domain: "climate", Service: "set_temperature", EntityID: "climate.living",
		Data: map[string]any{"temperature": 35.0},
	})
	if !fault.HasCode(err, ErrorCodeSecurityControlRequired) {
		t.Fatalf("Actuate on out-of-range climate = %v, want smarthome_security_control_required", err)
	}

	if _, err := svc.Actuate(t.Context(), "idem_clim_ok", "owner", &ServiceCall{
		Domain: "climate", Service: "set_temperature", EntityID: "climate.living",
		Data: map[string]any{"temperature": 21.0},
	}); err != nil {
		t.Fatalf("Actuate on in-range climate failed: %v", err)
	}
}

func TestSecurityActuateAlwaysRequiresFreshApprovalCard(t *testing.T) {
	t.Parallel()
	cat := Catalog()
	var secDesc *operation.Descriptor
	for i := range cat.Descriptors {
		if cat.Descriptors[i].ID == operationHomeSecurityActuate {
			secDesc = &cat.Descriptors[i]
			break
		}
	}
	if secDesc == nil {
		t.Fatalf("missing %s descriptor", operationHomeSecurityActuate)
	}
	if secDesc.Risk != operation.RiskDestructive || !secDesc.FreshApproval || !secDesc.Preview || !secDesc.Sink || secDesc.Confirmation != operation.ConfirmPreviewUntilApply {
		t.Fatalf("unexpected security-actuate descriptor flags: %+v", secDesc)
	}
	flags, ok := tools.FlagsFor(tools.RiskDestructive, true)
	if !ok || !flags.RequiresApproval || !flags.NoStandingGrant || !flags.ExactDisplay {
		t.Fatalf("expected destructive risk flags to forbid standing grants: %+v ok=%v", flags, ok)
	}

	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(EntitySnapshot{EntityID: "lock.front_door", Domain: "lock", FriendlyName: "Front Door", State: "locked"})
	svc, err := NewService(&ServiceDeps{
		Config: Default(),
		Store:  store,
		Bridge: bridge,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "lock.front_door", AccessModeControl, "", "owner", now)
	ops, err := NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	preview1, err := ops.previewSecurityActuate(t.Context(), &operation.Call{
		Input: json.RawMessage(`{"entity_id":"lock.front_door","service":"unlock"}`),
	})
	if err != nil || preview1.Digest == "" {
		t.Fatalf("previewSecurityActuate = %+v, err=%v", preview1, err)
	}
	bridge.mu.Lock()
	e := bridge.entities["lock.front_door"]
	e.State = "unlocked"
	bridge.entities["lock.front_door"] = e
	bridge.mu.Unlock()
	preview2, err := ops.previewSecurityActuate(t.Context(), &operation.Call{
		Input: json.RawMessage(`{"entity_id":"lock.front_door","service":"unlock"}`),
	})
	if err != nil || preview2.Digest == preview1.Digest {
		t.Fatalf("expected live state change to alter Preview.Digest: p1=%q p2=%q err=%v", preview1.Digest, preview2.Digest, err)
	}
	preview3, err := ops.previewSecurityActuate(t.Context(), &operation.Call{
		Input: json.RawMessage(`{"entity_id":"lock.front_door","service":"unlock","data":{"code":"1234"}}`),
	})
	if err != nil || preview3.Digest == preview2.Digest {
		t.Fatalf("expected service data change to alter Preview.Digest: p2=%q p3=%q err=%v", preview2.Digest, preview3.Digest, err)
	}
}

func TestDeterministicRulesZeroLLMAndStormProtection(t *testing.T) {
	t.Parallel()
	store, exec, sessions := openTestSmartHomeWithEffects(t)
	now := time.Date(2026, 12, 19, 23, 30, 0, 0, time.UTC)
	bridge := newStubBridge(
		EntitySnapshot{EntityID: "binary_sensor.garden_motion", Domain: "binary_sensor", FriendlyName: "Garden Motion", State: "off"},
		EntitySnapshot{EntityID: "lock.front_door", Domain: "lock", FriendlyName: "Front Door", State: "locked"},
		EntitySnapshot{EntityID: "light.hallway", Domain: "light", FriendlyName: "Hallway Light", State: "off"},
	)
	notifier := &stubNotifier{}
	escalator := &stubEscalator{}
	cfg := Default()
	cfg.EventRateLimitPerEntity = 2
	cfg.EventRateBurst = 2

	svc, err := NewService(&ServiceDeps{
		Config:    cfg,
		Store:     store,
		Bridge:    bridge,
		Effects:   exec,
		Sessions:  sessions,
		Notifier:  notifier,
		OwnerDest: stubOwnerDest{alias: "owner-telegram"},
		Escalator: escalator,
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "binary_sensor.garden_motion", AccessModeReadOnly, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "lock.front_door", AccessModeControl, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "light.hallway", AccessModeControl, "", "owner", now)

	badRule := &RuleRecord{
		ID: "rule_bad_lock", OwnerID: "owner", Name: "Auto unlock", Priority: 10,
		ActionKind:   ActionKindDirectActuate,
		ActionConfig: RuleActionConfig{TargetEntityID: "lock.front_door", Domain: "lock", Service: "unlock"},
		Enabled:      true,
	}
	if err := ValidateRule(t.Context(), badRule, store, cfg.ComfortTempMinC, cfg.ComfortTempMaxC); !fault.HasCode(err, ErrorCodeSecurityControlRequired) {
		t.Fatalf("expected direct_actuate targeting lock rejected at upsert, got %v", err)
	}

	noopRule := &RuleRecord{
		ID: "rule_cats", OwnerID: "owner", Name: "Ignore garden motion", Priority: 10,
		EntityFilter: RuleEntityFilter{EntityIDs: []string{"binary_sensor.garden_motion"}},
		ActionKind:   ActionKindNoop, CooldownSeconds: 0, Enabled: true,
	}
	if _, err := store.UpsertRule(t.Context(), noopRule, now); err != nil {
		t.Fatalf("UpsertRule noop: %v", err)
	}
	notifyRule := &RuleRecord{
		ID: "rule_door_away", OwnerID: "owner", Name: "Door unlocked while away", Priority: 20,
		EntityFilter: RuleEntityFilter{EntityIDs: []string{"lock.front_door"}},
		Predicate: RuleCondition{
			Presence:   PresenceAway,
			Predicates: []RulePredicate{{Field: "new_state", Op: "eq", Value: "unlocked"}},
		},
		ActionKind: ActionKindDirectNotify, ActionConfig: RuleActionConfig{Priority: PriorityInfo, Message: "Front door unlocked"},
		CooldownSeconds: 60, Enabled: true,
	}
	if _, err := store.UpsertRule(t.Context(), notifyRule, now); err != nil {
		t.Fatalf("UpsertRule notify: %v", err)
	}
	actuateRule := &RuleRecord{
		ID: "rule_hall_light", OwnerID: "owner", Name: "Hallway light on", Priority: 30,
		EntityFilter:    RuleEntityFilter{EntityIDs: []string{"light.hallway"}},
		Predicate:       RuleCondition{Predicates: []RulePredicate{{Field: "new_state", Op: "eq", Value: "trigger"}}},
		ActionKind:      ActionKindDirectActuate,
		ActionConfig:    RuleActionConfig{TargetEntityID: "light.hallway", Domain: "light", Service: "turn_on"},
		CooldownSeconds: 60, Enabled: true,
	}
	if _, err := store.UpsertRule(t.Context(), actuateRule, now); err != nil {
		t.Fatalf("UpsertRule actuate: %v", err)
	}

	if err := svc.UpdatePresence(t.Context(), PresenceUpdate{Status: PresenceAway, Source: "test", UpdatedAt: now}); err != nil {
		t.Fatalf("UpdatePresence: %v", err)
	}

	out, err := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "binary_sensor.garden_motion",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.garden_motion", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.garden_motion", State: "on"},
		OccurredAt: now,
	})
	if err != nil || out != OutcomeNoop {
		t.Fatalf("noop rule outcome = %s err=%v, want noop", out, err)
	}

	var wg sync.WaitGroup
	outcomes := make(chan EventOutcome, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			evTime := now.Add(time.Duration(idx) * 10 * time.Second)
			o, _ := svc.HandleStateChange(t.Context(), &StateChangeEvent{
				EntityID:   "lock.front_door",
				OldState:   &EntitySnapshot{EntityID: "lock.front_door", State: "locked"},
				NewState:   &EntitySnapshot{EntityID: "lock.front_door", State: "unlocked"},
				OccurredAt: evTime,
			})
			outcomes <- o
		}(i)
	}
	wg.Wait()
	close(outcomes)

	notifiedCount := 0
	for o := range outcomes {
		if o == OutcomeNotified {
			notifiedCount++
		}
	}
	if notifiedCount != 1 {
		t.Fatalf("expected atomic cooldown CAS to fire notify rule exactly once, got %d", notifiedCount)
	}
	reqs := notifier.list()
	if len(reqs) != 1 || reqs[0].Priority != PriorityUrgent || !reqs[0].Tainted {
		t.Fatalf("expected urgent tainted notification for away-mode security event, got %+v", reqs)
	}

	actOut, err := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "light.hallway",
		OldState:   &EntitySnapshot{EntityID: "light.hallway", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "light.hallway", State: "trigger"},
		OccurredAt: now,
	})
	if err != nil || actOut != OutcomeActuated {
		t.Fatalf("direct_actuate outcome = %s err=%v, want actuated", actOut, err)
	}
	if bridge.callCount.Load() != 1 {
		t.Fatalf("expected 1 bridge call for direct_actuate, got %d", bridge.callCount.Load())
	}

	stormDropped := false
	for i := range 5 {
		o, _ := svc.HandleStateChange(t.Context(), &StateChangeEvent{
			EntityID:   "binary_sensor.garden_motion",
			OldState:   &EntitySnapshot{EntityID: "binary_sensor.garden_motion", State: "off"},
			NewState:   &EntitySnapshot{EntityID: "binary_sensor.garden_motion", State: "on"},
			OccurredAt: now.Add(time.Duration(i+1) * 10 * time.Second),
		})
		if o == OutcomeDropped {
			stormDropped = true
		}
	}
	if !stormDropped {
		t.Fatalf("expected storm rate limiter to drop excess flapping events")
	}

	if len(escalator.calls) != 0 {
		t.Fatalf("expected 0 LLM escalation calls for deterministic rules, got %d", len(escalator.calls))
	}
}

func TestSmartHomeScriptNonLinuxFailClosed(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(
		EntitySnapshot{EntityID: "sensor.power", Domain: "sensor", FriendlyName: "Power", State: "100"},
		EntitySnapshot{EntityID: "sensor.temp", Domain: "sensor", FriendlyName: "Temp", State: "22"},
	)
	scriptEval := &stubScriptEval{outcome: trigger.Outcome{Status: trigger.StatusTriggered}}
	svc, err := NewService(&ServiceDeps{
		Config:               Default(),
		Store:                store,
		Bridge:               bridge,
		Scripts:              scriptEval,
		Logger:               slog.New(slog.DiscardHandler),
		Now:                  func() time.Time { return now },
		ScriptSandboxEnabled: func() bool { return false },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "sensor.power", AccessModeReadOnly, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "sensor.temp", AccessModeReadOnly, "", "owner", now)

	_, err = store.UpsertRule(t.Context(), &RuleRecord{
		ID: "rule_script", OwnerID: "owner", Name: "Script power check", Priority: 10,
		EntityFilter:   RuleEntityFilter{EntityIDs: []string{"sensor.power"}},
		ScriptSkillRef: "skill_power", ScriptRelPath: "scripts/check.py",
		ScriptSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ActionKind:   ActionKindNoop, Enabled: true,
	}, now)
	if err != nil {
		t.Fatalf("UpsertRule script: %v", err)
	}
	_, err = store.UpsertRule(t.Context(), &RuleRecord{
		ID: "rule_decl", OwnerID: "owner", Name: "Declarative temp", Priority: 20,
		EntityFilter: RuleEntityFilter{EntityIDs: []string{"sensor.temp"}},
		ActionKind:   ActionKindNoop, Enabled: true,
	}, now)
	if err != nil {
		t.Fatalf("UpsertRule decl: %v", err)
	}

	_, scriptErr := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "sensor.power",
		NewState:   &EntitySnapshot{EntityID: "sensor.power", State: "500"},
		OccurredAt: now,
	})
	if !fault.HasCode(scriptErr, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("expected capability_unavailable for script rule on non-Linux, got %v", scriptErr)
	}
	if scriptEval.calls.Load() != 0 {
		t.Fatalf("script evaluator must never run when sandbox is unavailable")
	}

	declOut, declErr := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "sensor.temp",
		NewState:   &EntitySnapshot{EntityID: "sensor.temp", State: "23"},
		OccurredAt: now,
	})
	if declErr != nil || declOut != OutcomeNoop {
		t.Fatalf("declarative rule should succeed on non-Linux: out=%s err=%v", declOut, declErr)
	}
}

func TestExplicitOwnerRequestOverridesRuleAndReportsConflict(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(EntitySnapshot{EntityID: "light.office", Domain: "light", FriendlyName: "Office Light", State: "on"})
	svc, err := NewService(&ServiceDeps{
		Config: Default(),
		Store:  store,
		Bridge: bridge,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.office", AccessModeControl, "", "owner", now)
	_, _ = store.UpsertRule(t.Context(), &RuleRecord{
		ID: "rule_office_auto", OwnerID: "owner", Name: "Keep office light on", Priority: 10,
		EntityFilter:    RuleEntityFilter{EntityIDs: []string{"light.office"}},
		ActionKind:      ActionKindDirectActuate,
		ActionConfig:    RuleActionConfig{TargetEntityID: "light.office", Domain: "light", Service: "turn_on"},
		CooldownSeconds: 0, Enabled: true,
	}, now)

	res, err := svc.Actuate(t.Context(), "idem_ov_1", "owner", &ServiceCall{Domain: "light", Service: "turn_off", EntityID: "light.office"})
	if err != nil {
		t.Fatalf("Actuate: %v", err)
	}
	if len(res.OverriddenRules) != 1 || res.OverriddenRules[0].ID != "rule_office_auto" {
		t.Fatalf("expected overridden_rules=[rule_office_auto], got %+v", res.OverriddenRules)
	}

	beforeCalls := bridge.callCount.Load()
	out, err := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "light.office",
		OldState:   &EntitySnapshot{EntityID: "light.office", State: "on"},
		NewState:   &EntitySnapshot{EntityID: "light.office", State: "off"},
		OccurredAt: now.Add(time.Minute),
	})
	if err != nil || out != OutcomeNoop {
		t.Fatalf("expected overridden direct_actuate rule to noop, got out=%s err=%v", out, err)
	}
	if bridge.callCount.Load() != beforeCalls {
		t.Fatalf("expected no bridge call while owner override active")
	}
}

func TestEscalationUsesProactiveBudgetAndSafetyFallback(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(
		EntitySnapshot{EntityID: "sensor.ambient", Domain: "sensor", FriendlyName: "Ambient", State: "normal"},
		EntitySnapshot{EntityID: "binary_sensor.kitchen_leak", Domain: "binary_sensor", DeviceClass: "moisture", FriendlyName: "Kitchen Leak", State: "off"},
	)
	notifier := &stubNotifier{}
	escalator := &stubEscalator{
		decision: EscalationDecision{Alert: true, Priority: PriorityWarning, Summary: "Unusual reading", SuggestedAction: "Inspect sensor"},
	}
	svc, err := NewService(&ServiceDeps{
		Config:    Default(),
		Store:     store,
		Bridge:    bridge,
		Notifier:  notifier,
		OwnerDest: stubOwnerDest{alias: "owner-chat"},
		Escalator: escalator,
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "sensor.ambient", AccessModeReadOnly, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "binary_sensor.kitchen_leak", AccessModeReadOnly, HazardSecurityCritical, "owner", now)
	_, _ = store.UpsertRule(t.Context(), &RuleRecord{
		ID: "rule_escalate_ambient", OwnerID: "owner", Name: "Escalate ambient", Priority: 10,
		EntityFilter: RuleEntityFilter{EntityIDs: []string{"sensor.ambient"}},
		ActionKind:   ActionKindEscalateTurn, CooldownSeconds: 0, Enabled: true,
	}, now)

	out, err := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "sensor.ambient",
		NewState:   &EntitySnapshot{EntityID: "sensor.ambient", State: "spike"},
		OccurredAt: now,
	})
	if err != nil || out != OutcomeEscalated {
		t.Fatalf("escalate outcome = %s err=%v", out, err)
	}
	if len(escalator.calls) != 1 || escalator.calls[0].BudgetPool != usage.PoolProactive || escalator.calls[0].Origin != turn.OriginProactive || escalator.calls[0].TaintSource != turn.TaintSourceSmartHome {
		t.Fatalf("unexpected escalation request: %+v", escalator.calls)
	}

	escalator.mu.Lock()
	escalator.err = fault.New(usage.ErrorCodePoolBudgetExceeded, "proactive pool exhausted")
	escalator.mu.Unlock()

	_, err = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "sensor.ambient",
		NewState:   &EntitySnapshot{EntityID: "sensor.ambient", State: "spike2"},
		OccurredAt: now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("non-urgent budget_paused should not error: %v", err)
	}
	if svc.Metrics().EscalationCount("budget_paused") != 1 {
		t.Fatalf("expected budget_paused metric incremented")
	}

	_, err = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "binary_sensor.kitchen_leak",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.kitchen_leak", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.kitchen_leak", State: "on"},
		OccurredAt: now.Add(20 * time.Second),
	})
	if err != nil {
		t.Fatalf("safety fallback should not error: %v", err)
	}
	if svc.Metrics().EscalationCount("safety_fallback") != 1 {
		t.Fatalf("expected safety_fallback metric incremented")
	}
	reqs := notifier.list()
	if len(reqs) < 2 || reqs[len(reqs)-1].Priority != PriorityUrgent || !reqs[len(reqs)-1].Tainted {
		t.Fatalf("expected deterministic urgent safety fallback notification, got %+v", reqs)
	}
}

func TestActuateEffectJournalAndStateReconciler(t *testing.T) {
	t.Parallel()
	store, exec, sessions := openTestSmartHomeWithEffects(t)
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(EntitySnapshot{
		EntityID: "light.desk", Domain: "light", FriendlyName: "Desk", State: "off", LastChangedAt: t0,
	})
	svc, err := NewService(&ServiceDeps{
		Config:   Default(),
		Store:    store,
		Bridge:   bridge,
		Effects:  exec,
		Sessions: sessions,
		Logger:   slog.New(slog.DiscardHandler),
		Now:      func() time.Time { return t0 },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.desk", AccessModeControl, "", "owner", t0)

	bridge.mu.Lock()
	bridge.callErr = operation.NotPerformed(ErrorCodePreEffectRefused, errorf(ErrorCodePreEffectRefused, "400 bad request"))
	bridge.mu.Unlock()
	_, preErr := svc.Actuate(t.Context(), "idem_pre_err", "owner", &ServiceCall{Domain: "light", Service: "turn_on", EntityID: "light.desk"})
	if !isPreEffectError(preErr) {
		t.Fatalf("expected pre-effect error on 4xx, got %v", preErr)
	}

	bridge.mu.Lock()
	bridge.callErr = wrapError(ErrorCodeAmbiguousEffect, "timeout after write", context.DeadlineExceeded)
	bridge.mu.Unlock()
	callsBefore := bridge.callCount.Load()
	_, ambErr := svc.Actuate(t.Context(), "idem_amb_1", "owner", &ServiceCall{Domain: "light", Service: "turn_on", EntityID: "light.desk"})
	if ambErr == nil || isPreEffectError(ambErr) {
		t.Fatalf("expected ambiguous error on post-dispatch timeout, got %v", ambErr)
	}
	if bridge.callCount.Load()-callsBefore != 1 {
		t.Fatalf("ambiguous service call must never auto-retry; calls=%d", bridge.callCount.Load()-callsBefore)
	}

	rec, err := NewReconciler(store, bridge)
	if err != nil {
		t.Fatalf("NewReconciler: %v", err)
	}

	evSameTime, err := rec.Reconcile(t.Context(), &effect.Intent{IdempotencyKey: "idem_amb_1"})
	if err != nil || evSameTime.Definitive {
		t.Fatalf("expected Definitive=false when state still off: %+v err=%v", evSameTime, err)
	}

	bridge.mu.Lock()
	ent := bridge.entities["light.desk"]
	ent.State = "on"
	ent.LastChangedAt = t0
	bridge.entities["light.desk"] = ent
	bridge.mu.Unlock()

	evEqualTime, err := rec.Reconcile(t.Context(), &effect.Intent{IdempotencyKey: "idem_amb_1"})
	if err != nil || evEqualTime.Definitive {
		t.Fatalf("expected Definitive=false when LastChangedAt == PreCallLastChanged: %+v err=%v", evEqualTime, err)
	}

	bridge.mu.Lock()
	ent.LastChangedAt = t0.Add(2 * time.Second)
	bridge.entities["light.desk"] = ent
	bridge.mu.Unlock()

	evVerified, err := rec.Reconcile(t.Context(), &effect.Intent{IdempotencyKey: "idem_amb_1"})
	if err != nil || !evVerified.Definitive || !evVerified.Succeeded {
		t.Fatalf("expected Definitive=true, Succeeded=true when state matches and LastChangedAt > PreCallLastChanged: %+v err=%v", evVerified, err)
	}

	if err := store.UpsertActionReceipt(t.Context(), &ActionReceipt{
		IdempotencyKey: "idem_already_on", OperationID: operationHomeActuate,
		EntityID: "light.desk", Domain: "light", Service: "turn_on",
		PreCallState: "on", ExpectedState: "on", PreCallLastChanged: t0, CreatedAt: t0,
	}); err != nil {
		t.Fatalf("UpsertActionReceipt: %v", err)
	}
	evAlready, err := rec.Reconcile(t.Context(), &effect.Intent{IdempotencyKey: "idem_already_on"})
	if err != nil || evAlready.Definitive {
		t.Fatalf("expected Definitive=false when pre_call_state == expected_state: %+v err=%v", evAlready, err)
	}
}

func TestProactiveSourceCanvasHUDAndAmbientContract(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	curNow := now
	bridge := newStubBridge(
		EntitySnapshot{EntityID: "lock.front_door", Domain: "lock", AreaID: "entry", AreaName: "Entry", FriendlyName: "Front Door", State: "unlocked"},
		EntitySnapshot{EntityID: "sensor.door_battery", Domain: "sensor", DeviceClass: "battery", AreaID: "entry", AreaName: "Entry", FriendlyName: "Door Battery", State: "10"},
		EntitySnapshot{EntityID: "light.living", Domain: "light", AreaID: "living", AreaName: "Living", FriendlyName: "Living Light", State: "on"},
	)
	canvasStub := &stubCanvas{}
	cfg := Default()
	cfg.CanvasRefreshMinInterval = configkit.Duration(10 * time.Second)

	svc, err := NewService(&ServiceDeps{
		Config: cfg,
		Store:  store,
		Bridge: bridge,
		Canvas: canvasStub,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return curNow },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "lock.front_door", AccessModeControl, "", "owner", curNow)
	_, _ = store.AllowEntity(t.Context(), "sensor.door_battery", AccessModeReadOnly, "", "owner", curNow)
	_, _ = store.AllowEntity(t.Context(), "light.living", AccessModeControl, "", "owner", curNow)

	obs, err := svc.ProactiveObservations(t.Context(), curNow.Add(-time.Hour))
	if err != nil || len(obs) < 2 {
		t.Fatalf("ProactiveObservations = %+v, err=%v", obs, err)
	}
	for _, o := range obs {
		if !o.Untrusted || o.Source != "smart_home" {
			t.Fatalf("expected Untrusted=true and Source=smart_home on %+v", o)
		}
	}

	if err := svc.RefreshCanvas(t.Context(), false); err != nil {
		t.Fatalf("RefreshCanvas 1: %v", err)
	}
	beforeThrottle := len(canvasStub.snapshots)
	if err := svc.RefreshCanvas(t.Context(), false); err != nil {
		t.Fatalf("RefreshCanvas 2: %v", err)
	}
	if len(canvasStub.snapshots) != beforeThrottle {
		t.Fatalf("expected canvas refresh throttled within canvas_refresh_min_interval")
	}
	curNow = curNow.Add(15 * time.Second)
	if err := svc.RefreshCanvas(t.Context(), false); err != nil {
		t.Fatalf("RefreshCanvas 3: %v", err)
	}
	if len(canvasStub.snapshots) != beforeThrottle+1 {
		t.Fatalf("expected canvas refresh after interval elapsed")
	}
	lastSnap := canvasStub.snapshots[len(canvasStub.snapshots)-1]
	if lastSnap.PanelID != HomeCanvasPanelID || lastSnap.Scope != "global" || lastSnap.Kind != "dashboard" {
		t.Fatalf("unexpected canvas snapshot metadata: %+v", lastSnap)
	}

	if err := svc.UpdatePresence(t.Context(), PresenceUpdate{Status: PresenceHome, Source: "device_nodes", UpdatedAt: curNow}); err != nil {
		t.Fatalf("UpdatePresence: %v", err)
	}
	if got := svc.CurrentPresence(t.Context()); got.Status != PresenceHome || got.Source != "device_nodes" {
		t.Fatalf("CurrentPresence = %+v, want home/device_nodes", got)
	}

	contract, err := svc.NodeContractSnapshot(t.Context())
	if err != nil {
		t.Fatalf("NodeContractSnapshot: %v", err)
	}
	if contract.SchemaVersion != ContractVersion || contract.NodeClass != NodeClassHome || len(contract.CapabilitiesSHA256) != 64 || len(contract.Actuators) != 2 || len(contract.Sensors) != 3 {
		t.Fatalf("unexpected NodeContractSnapshot: %+v", contract)
	}
}

func TestDomainMismatchRejectedOnActuateAndRules(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(
		EntitySnapshot{EntityID: "light.living", Domain: "light", FriendlyName: "Living", State: "off"},
		EntitySnapshot{EntityID: "lock.front_door", Domain: "lock", FriendlyName: "Front Door", State: "locked"},
	)
	svc, err := NewService(&ServiceDeps{
		Config: Default(),
		Store:  store,
		Bridge: bridge,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.living", AccessModeControl, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "lock.front_door", AccessModeControl, "", "owner", now)

	_, err = svc.Actuate(t.Context(), "idem_dom_1", "owner", &ServiceCall{
		Domain: "lock", Service: "unlock", EntityID: "light.living",
	})
	if !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Actuate with mismatched domain = %v, want invalid_argument", err)
	}
	_, err = svc.SecurityActuate(t.Context(), "idem_dom_2", "owner", &ServiceCall{
		Domain: "light", Service: "turn_on", EntityID: "lock.front_door",
	})
	if !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("SecurityActuate with mismatched domain = %v, want invalid_argument", err)
	}

	ops, err := NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	if _, err := ops.previewSecurityActuate(t.Context(), &operation.Call{
		Input: json.RawMessage(`{"entity_id":"lock.front_door","domain":"light","service":"unlock"}`),
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("previewSecurityActuate with mismatched domain = %v, want invalid_argument", err)
	}

	rule := &RuleRecord{
		ID: "rule_mismatch", OwnerID: "owner", Name: "Mismatch", Priority: 10,
		ActionKind:   ActionKindDirectActuate,
		ActionConfig: RuleActionConfig{TargetEntityID: "light.living", Domain: "lock", Service: "unlock"},
		Enabled:      true,
	}
	if err := ValidateRule(t.Context(), rule, store, 16, 28); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("ValidateRule with mismatched domain = %v, want invalid_argument", err)
	}
}

func TestDedupeBeforeRulesWithZeroCooldownAndInitialSyncHydration(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(EntitySnapshot{EntityID: "binary_sensor.door", Domain: "binary_sensor", FriendlyName: "Door", State: "off"})
	notifier := &stubNotifier{}
	svc, err := NewService(&ServiceDeps{
		Config:    Default(),
		Store:     store,
		Bridge:    bridge,
		Notifier:  notifier,
		OwnerDest: stubOwnerDest{alias: "owner-chat"},
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "binary_sensor.door", AccessModeReadOnly, "", "owner", now)
	_, _ = store.UpsertRule(t.Context(), &RuleRecord{
		ID: "rule_zero_cd", OwnerID: "owner", Name: "Door alert", Priority: 10,
		EntityFilter:    RuleEntityFilter{EntityIDs: []string{"binary_sensor.door"}},
		ActionKind:      ActionKindDirectNotify,
		ActionConfig:    RuleActionConfig{Priority: PriorityInfo, Message: "Door opened"},
		CooldownSeconds: 0, Enabled: true,
	}, now)

	var published atomic.Int32
	unsub := svc.SubscribeAmbientEvents(func(context.Context, *AmbientEventFrame) {
		published.Add(1)
	})
	defer unsub()

	outSync, err := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:    "binary_sensor.door",
		NewState:    &EntitySnapshot{EntityID: "binary_sensor.door", State: "on"},
		OccurredAt:  now,
		InitialSync: true,
	})
	if err != nil || outSync != OutcomeNoop || published.Load() != 0 || len(notifier.list()) != 0 {
		t.Fatalf("InitialSync must hydrate state without publishing or firing rules: out=%s pub=%d notif=%d err=%v", outSync, published.Load(), len(notifier.list()), err)
	}

	ev := &StateChangeEvent{
		EntityID:   "binary_sensor.door",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.door", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.door", State: "on"},
		OccurredAt: now,
	}
	out1, err := svc.HandleStateChange(t.Context(), ev)
	if err != nil || out1 != OutcomeNotified {
		t.Fatalf("first event = %s err=%v, want notified", out1, err)
	}
	out2, err := svc.HandleStateChange(t.Context(), ev)
	if err != nil || out2 != OutcomeDropped {
		t.Fatalf("duplicate event with cooldown=0 = %s err=%v, want dropped", out2, err)
	}
	if published.Load() != 1 || len(notifier.list()) != 1 {
		t.Fatalf("duplicate event must not publish or notify again: pub=%d notif=%d", published.Load(), len(notifier.list()))
	}
}

func TestTransactionalOperationsAndListEnvelopeViaRegistry(t *testing.T) {
	t.Parallel()
	store, exec, _ := openTestSmartHomeWithEffects(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	bridge := newStubBridge(EntitySnapshot{EntityID: "light.study", Domain: "light", AreaID: "study", FriendlyName: "Study", State: "off"})
	mod, err := New(&ModuleDeps{
		Config:  Default(),
		DB:      store.DB(),
		Bridge:  bridge,
		Effects: exec,
		Logger:  slog.New(slog.DiscardHandler),
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, _, _, _ = mod.Service().SyncDevices(t.Context())

	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	confirmer, err := operation.NewConfirmer(t.TempDir())
	if err != nil {
		t.Fatalf("NewConfirmer: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{Catalog()}, mod.Bindings(), &operation.Deps{
		DB:        store.DB(),
		Effects:   exec,
		Tools:     broker,
		Confirmer: confirmer,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ownerCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "owner"}

	allowCall := &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"entity_id":"light.study","access_mode":"control"}`),
	}
	prev, err := reg.Preview(t.Context(), operationHomeDevicesAllow, allowCall)
	if err != nil || prev.Digest == "" {
		t.Fatalf("Preview allow = %+v err=%v", prev, err)
	}
	allowCall.PreviewDigest = prev.Digest
	allowCall.Confirmation = "apply"
	if _, err := reg.Invoke(t.Context(), operationHomeDevicesAllow, allowCall); err != nil {
		t.Fatalf("Invoke home.devices-allow: %v", err)
	}

	listRes, err := reg.Invoke(t.Context(), operationHomeList, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke home.list: %v", err)
	}
	var listEnvelope struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listEnvelope); err != nil || len(listEnvelope.Rows) != 1 {
		t.Fatalf("home.list envelope = %s err=%v", string(listRes.Data), err)
	}

	upsertRes, err := reg.Invoke(t.Context(), operationHomeRulesUpsert, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"shr_reg_1","name":"Ignore study","action_kind":"noop"}`),
	})
	if err != nil {
		t.Fatalf("Invoke home.rules-upsert: %v", err)
	}
	if len(upsertRes.Data) == 0 {
		t.Fatalf("empty rules-upsert result")
	}

	delCall := &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"shr_reg_1"}`),
	}
	delPrev, err := reg.Preview(t.Context(), operationHomeRulesDelete, delCall)
	if err != nil || delPrev.Digest == "" {
		t.Fatalf("Preview rules-delete = %+v err=%v", delPrev, err)
	}
	delCall.PreviewDigest = delPrev.Digest
	delCall.Confirmation = "apply"
	if _, err := reg.Invoke(t.Context(), operationHomeRulesDelete, delCall); err != nil {
		t.Fatalf("Invoke home.rules-delete: %v", err)
	}

	if _, err := reg.Invoke(t.Context(), operationHomeDevicesRevoke, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"entity_id":"light.study"}`),
	}); err != nil {
		t.Fatalf("Invoke home.devices-revoke: %v", err)
	}
}
