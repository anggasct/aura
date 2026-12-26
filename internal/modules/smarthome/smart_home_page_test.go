package smarthome

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

type memSecretPersist struct {
	mu      sync.Mutex
	secrets map[string]string
}

func newMemSecretPersist() *memSecretPersist {
	return &memSecretPersist{secrets: make(map[string]string)}
}

func (m *memSecretPersist) SetSecret(_ context.Context, name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.secrets[name] = value
	return nil
}

func (m *memSecretPersist) DeleteSecret(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, name)
	return nil
}

func (m *memSecretPersist) has(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.secrets[name]
	return ok
}

type recordingEventSink struct {
	mu     sync.Mutex
	events []HomeEvent
}

func (r *recordingEventSink) PublishHomeEvent(_ string, evt *HomeEvent) {
	if evt == nil {
		return
	}
	r.mu.Lock()
	r.events = append(r.events, *evt)
	r.mu.Unlock()
}

func (r *recordingEventSink) list() []HomeEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]HomeEvent, len(r.events))
	copy(out, r.events)
	return out
}

type contextAwareBridge struct {
	mu          sync.Mutex
	entities    map[string]EntitySnapshot
	info        BridgeInfo
	online      bool
	calls       []ServiceCall
	nextCtxID   string
	subscribeCh chan struct{}
	subCanceled atomic.Int32
	probeCount  atomic.Int32
	getStateCnt atomic.Int32
}

func newContextAwareBridge(snaps ...EntitySnapshot) *contextAwareBridge {
	m := make(map[string]EntitySnapshot, len(snaps))
	for i := range snaps {
		m[snaps[i].EntityID] = snaps[i]
	}
	return &contextAwareBridge{
		entities:    m,
		info:        BridgeInfo{Version: "2026.12.1", LocationName: "Home", UnitSystem: "°C", Timezone: "UTC"},
		online:      true,
		subscribeCh: make(chan struct{}, 4),
	}
}

func (b *contextAwareBridge) Probe(_ context.Context) (BridgeInfo, error) {
	b.probeCount.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return BridgeInfo{}, errorf(ErrorCodeBridgeOffline, "offline")
	}
	return b.info, nil
}

func (b *contextAwareBridge) ListEntities(_ context.Context) ([]EntitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return nil, errorf(ErrorCodeBridgeOffline, "offline")
	}
	out := make([]EntitySnapshot, 0, len(b.entities))
	for k := range b.entities {
		out = append(out, b.entities[k])
	}
	return out, nil
}

func (b *contextAwareBridge) GetEntityState(_ context.Context, entityID string) (EntitySnapshot, error) {
	b.getStateCnt.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return EntitySnapshot{}, errorf(ErrorCodeBridgeOffline, "offline")
	}
	ent, ok := b.entities[entityID]
	if !ok {
		return EntitySnapshot{}, errorf(ErrorCodeNotFound, "not found")
	}
	return ent, nil
}

func (b *contextAwareBridge) CallService(_ context.Context, call *ServiceCall) ([]EntitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return nil, errorf(ErrorCodeBridgeOffline, "offline")
	}
	b.calls = append(b.calls, *call)
	ent := b.entities[call.EntityID]
	if exp := DeriveExpectedState(call.Domain, call.Service, call.Data); exp != "" {
		ent.State = exp
	}
	if b.nextCtxID != "" {
		ent.Context = EventContext{ID: b.nextCtxID}
	}
	b.entities[call.EntityID] = ent
	return []EntitySnapshot{ent}, nil
}

func (b *contextAwareBridge) Subscribe(ctx context.Context, _ func(context.Context, *StateChangeEvent), onState func(online bool, reason string)) error {
	if onState != nil {
		onState(true, "connected")
	}
	select {
	case b.subscribeCh <- struct{}{}:
	default:
	}
	<-ctx.Done()
	b.subCanceled.Add(1)
	return ctx.Err()
}

func (b *contextAwareBridge) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

func TestConnectionSupervisorHotSwapAndDisconnectPurge(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	curNow := now
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}

	vault := secret.New()
	secPersist := newMemSecretPersist()
	sink := &recordingEventSink{}

	haToken := "ha_live_token_secret_98765"
	rotatedToken := "ha_rotated_token_secret_11111"
	var validToken atomic.Value
	validToken.Store(haToken)

	haSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokStr, _ := validToken.Load().(string)
		want := "Bearer " + tokStr
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/config":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":       "2026.12.2",
				"location_name": "Main House",
				"time_zone":     "UTC",
				"latitude":      37.7749,
				"longitude":     -122.4194,
				"unit_system":   map[string]any{"temperature": "°C"},
			})
		case "/api/states":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"entity_id":  "light.living_lamp",
					"state":      "on",
					"attributes": map[string]any{"friendly_name": "Living Lamp"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer haSrv.Close()

	bridge := newContextAwareBridge(EntitySnapshot{
		EntityID: "light.living_lamp", Domain: "light", FriendlyName: "Living Lamp", State: "on",
	})
	svc, err := NewService(&ServiceDeps{
		Config:        Default(),
		Store:         store,
		Vault:         vault,
		StateDir:      t.TempDir(),
		SecretPersist: secPersist,
		EventSink:     sink,
		BridgeFactory: func(Config) (HomeBridge, error) { return bridge, nil },
		Logger:        slog.New(slog.DiscardHandler),
		Now:           getNow,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	supCtx, supCancel := context.WithCancel(t.Context())
	supDone := make(chan error, 1)
	go func() { supDone <- svc.Run(supCtx) }()
	defer func() {
		supCancel()
		<-supDone
	}()

	if bridge.probeCount.Load() != 0 || svc.CanUseTools() {
		t.Fatalf("expected zero network I/O and hidden tools while disabled")
	}

	res, err := svc.Connect(t.Context(), &ConnectRequest{
		BaseURL: haSrv.URL,
		Token:   haToken,
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if !res.Connected || res.HAVersion != "2026.12.2" || res.LocationName != "Main House" {
		t.Fatalf("unexpected Connect result: %+v", res)
	}
	if !svc.CanUseTools() {
		t.Fatal("expected tools exposed immediately after hot connect")
	}
	if !vault.Contains(haToken) || !secPersist.has(smarthomeVaultSecretName) {
		t.Fatal("expected token stored in vault and redactor")
	}

	select {
	case <-bridge.subscribeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected ConnectionSupervisor to start WS subscription on hot connect")
	}

	validToken.Store(rotatedToken)
	if _, err := svc.Connect(t.Context(), &ConnectRequest{
		BaseURL: haSrv.URL,
		Token:   rotatedToken,
	}); err != nil {
		t.Fatalf("Connect (rotate key): %v", err)
	}
	if !vault.Contains(rotatedToken) {
		t.Fatal("expected rotated token in redactor")
	}

	allowChoice := AccessChoiceMaySwitch
	custom := "My Reading Lamp"
	if _, err := store.UpdateEntityChoiceAndMeta(t.Context(), "light.living_lamp", &allowChoice, &custom, nil, nil, false, "owner", getNow()); err != nil {
		t.Fatalf("allow entity: %v", err)
	}
	if _, err := svc.UpsertHomeRule(t.Context(), &HomeRule{
		ID:          "hr_ret_1",
		OwnerID:     "owner",
		Name:        "Porch rule",
		TriggerKind: TriggerKindDurationHold,
		TriggerConfig: HomeRuleTriggerConfig{
			EntityID:        "light.living_lamp",
			Op:              "eq",
			Value:           "on",
			DurationSeconds: 60,
		},
		Actions: []HomeRuleAction{{ActionKind: ActionKindDirectNotify, ActionConfig: RuleActionConfig{Message: "still on"}}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule: %v", err)
	}
	if err := store.UpsertPendingTimer(t.Context(), &PendingTimer{
		RuleID:        "hr_ret_1",
		EntityID:      "light.living_lamp",
		ConditionHash: strings.Repeat("a", 64),
		StartedAt:     getNow(),
		DueAt:         getNow().Add(time.Minute),
	}); err != nil {
		t.Fatalf("UpsertPendingTimer: %v", err)
	}

	discRes, err := svc.Disconnect(t.Context())
	if err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if !discRes.Disconnected || discRes.RetentionUntil.Sub(getNow()) != disconnectRetentionDays {
		t.Fatalf("unexpected disconnect result: %+v", discRes)
	}
	if svc.CanUseTools() {
		t.Fatal("expected tools hidden after disconnect")
	}
	if vault.Contains(rotatedToken) || secPersist.has(smarthomeVaultSecretName) {
		t.Fatal("expected vault token and memory redactor entry wiped immediately on disconnect")
	}
	if timers, _ := store.ListAllPendingTimers(t.Context()); len(timers) != 0 {
		t.Fatalf("expected all pending timers deleted on disconnect, got %d", len(timers))
	}
	ent, err := store.GetEntity(t.Context(), "light.living_lamp")
	if err != nil {
		t.Fatalf("expected entity retained for 30d: %v", err)
	}
	if ent.LastState != "" || ent.Available || ent.CustomName != "My Reading Lamp" {
		t.Fatalf("expected cleared live state with retained custom_name, got %+v", ent)
	}

	nowMu.Lock()
	curNow = now.Add(31 * 24 * time.Hour)
	nowMu.Unlock()
	if err := svc.RunHygieneSweep(t.Context()); err != nil {
		t.Fatalf("RunHygieneSweep: %v", err)
	}
	if _, err := store.GetEntity(t.Context(), "light.living_lamp"); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("expected retained HA entity purged after 30 days, got err=%v", err)
	}
	if rules, _ := store.ListHomeRules(t.Context(), false, ""); len(rules) != 0 {
		t.Fatalf("expected HA-only rules purged after 30 days, got %d", len(rules))
	}
}

func TestNewEntityAndCapabilityDriftFailClosed(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.bedroom", Domain: "light", FriendlyName: "Bedroom Light", State: "off"},
	)
	svc, err := NewService(&ServiceDeps{
		Config: Default(), Store: store, Bridge: bridge, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, _, _, err := svc.SyncDevices(t.Context()); err != nil {
		t.Fatalf("SyncDevices: %v", err)
	}
	ent, err := store.GetEntity(t.Context(), "light.bedroom")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}
	if ent.Status != EntityStatusPending || ChoiceFromEntity(&ent) != AccessChoiceNotAtAll {
		t.Fatalf("new entity must start pending/not_at_all, got status=%s choice=%s", ent.Status, ChoiceFromEntity(&ent))
	}
	if _, err := svc.Actuate(t.Context(), "k1", "owner", &ServiceCall{Domain: "light", Service: "turn_on", EntityID: "light.bedroom"}); !fault.HasCode(err, ErrorCodeEntityNotAllowed) {
		t.Fatalf("expected pending entity actuation refused, got %v", err)
	}
}

func TestCameraPermanentlyLocked(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	if _, err := store.UpsertSyncedEntity(t.Context(), &EntitySnapshot{
		EntityID: "camera.driveway", Domain: "camera", FriendlyName: "Driveway Cam", State: "idle",
	}, now); err != nil {
		t.Fatalf("UpsertSyncedEntity: %v", err)
	}
	for _, choice := range []AccessChoice{AccessChoiceMayLook, AccessChoiceMaySwitch, AccessChoiceAsksMe} {
		ch := choice
		if _, err := store.UpdateEntityChoiceAndMeta(t.Context(), "camera.driveway", &ch, nil, nil, nil, true, "owner", now); !fault.HasCode(err, ErrorCodeCameraLocked) {
			t.Fatalf("camera choice %s = %v, want camera_locked", choice, err)
		}
	}
	if _, err := store.AllowEntity(t.Context(), "camera.driveway", AccessModeReadOnly, "", "owner", now); !fault.HasCode(err, ErrorCodeCameraLocked) {
		t.Fatalf("AllowEntity camera = %v, want camera_locked", err)
	}
}

func TestHazardFloorMatrixAndBulkFilter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		domain      string
		deviceClass string
		wantFloor   HazardClass
		wantDefault HazardClass
	}{
		{"camera", "", HazardSecurityCritical, HazardSecurityCritical},
		{"lock", "", HazardSecurityCritical, HazardSecurityCritical},
		{"alarm_control_panel", "", HazardSecurityCritical, HazardSecurityCritical},
		{"siren", "", HazardSecurityCritical, HazardSecurityCritical},
		{"cover", "garage", HazardSecurityCritical, HazardSecurityCritical},
		{"cover", "gate", HazardSecurityCritical, HazardSecurityCritical},
		{"cover", "door", HazardSecurityCritical, HazardSecurityCritical},
		{"cover", "", HazardSecurityCritical, HazardSecurityCritical},
		{"cover", "blind", HazardReversibleEnv, HazardReversibleEnv},
		{"cover", "curtain", HazardReversibleEnv, HazardReversibleEnv},
		{"cover", "shade", HazardReversibleEnv, HazardReversibleEnv},
		{"valve", "", HazardPhysicalIrreversible, HazardPhysicalIrreversible},
		{"water_heater", "", HazardPhysicalIrreversible, HazardPhysicalIrreversible},
		{"lawn_mower", "", HazardPhysicalIrreversible, HazardPhysicalIrreversible},
		{"update", "", HazardPhysicalIrreversible, HazardPhysicalIrreversible},
		{"switch", "heater", HazardPhysicalIrreversible, HazardPhysicalIrreversible},
		{"outlet", "appliance", HazardPhysicalIrreversible, HazardPhysicalIrreversible},
		{"switch", "", HazardReversibleEnv, HazardReversibleEnv},
		{"climate", "", HazardReversibleEnv, HazardReversibleEnv},
		{"scene", "", HazardReversibleEnv, HazardSecurityCritical},
		{"script", "", HazardReversibleEnv, HazardSecurityCritical},
		{"button", "", HazardSecurityCritical, HazardSecurityCritical},
		{"remote", "", HazardSecurityCritical, HazardSecurityCritical},
		{"number", "", HazardSecurityCritical, HazardSecurityCritical},
		{"input_number", "", HazardSecurityCritical, HazardSecurityCritical},
		{"light", "", HazardReversibleEnv, HazardReversibleEnv},
		{"sensor", "temperature", HazardInformational, HazardInformational},
		{"unknown_custom_domain", "", HazardSecurityCritical, HazardSecurityCritical},
	}
	for _, tc := range cases {
		if got := ComputeHazardFloor(tc.domain, tc.deviceClass); got != tc.wantFloor {
			t.Errorf("ComputeHazardFloor(%q, %q) = %s, want %s", tc.domain, tc.deviceClass, got, tc.wantFloor)
		}
		if got := DefaultHazardClass(tc.domain, tc.deviceClass); got != tc.wantDefault {
			t.Errorf("DefaultHazardClass(%q, %q) = %s, want %s", tc.domain, tc.deviceClass, got, tc.wantDefault)
		}
	}

	keywords := []string{"oven", "stove", "heater", "boiler", "charger", "ev", "pump", "breaker", "iron", "gate", "garage", "door", "lock", "alarm"}
	for _, kw := range keywords {
		if !MatchesHighRiskSwitchKeyword("switch.smart_plug", "Kitchen "+kw+" plug") {
			t.Errorf("expected keyword %q to match high-risk filter", kw)
		}
	}

	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	svc, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	snaps := []EntitySnapshot{
		{EntityID: "light.living", Domain: "light", AreaID: "living", AreaName: "Living", FriendlyName: "Living Lamp", State: "off"},
		{EntityID: "switch.space_heater", Domain: "switch", AreaID: "living", AreaName: "Living", FriendlyName: "Space Heater", State: "off"},
		{EntityID: "lock.patio", Domain: "lock", AreaID: "living", AreaName: "Living", FriendlyName: "Patio Lock", State: "locked"},
		{EntityID: "camera.living", Domain: "camera", AreaID: "living", AreaName: "Living", FriendlyName: "Living Cam", State: "idle"},
		{EntityID: "scene.movie", Domain: "scene", AreaID: "living", AreaName: "Living", FriendlyName: "Movie Night", State: "scening"},
		{EntityID: "button.reboot", Domain: "button", AreaID: "living", AreaName: "Living", FriendlyName: "Reboot", State: "unknown"},
	}
	for i := range snaps {
		_, _ = store.UpsertSyncedEntity(t.Context(), &snaps[i], now)
	}

	res, err := svc.BulkSetRoomChoice(t.Context(), "living", AccessChoiceMaySwitch, "owner")
	if err != nil {
		t.Fatalf("BulkSetRoomChoice: %v", err)
	}
	if len(res.Updated) != 1 || res.Updated[0] != "light.living" {
		t.Fatalf("expected only light.living updated, got %+v", res.Updated)
	}
	if res.LockedCameraCount != 1 || len(res.SkippedForReview) != 5 {
		t.Fatalf("expected 1 locked camera and 5 skipped items, got %+v", res)
	}

	maySwitch := AccessChoiceMaySwitch
	if _, err := store.UpdateEntityChoiceAndMeta(t.Context(), "scene.movie", &maySwitch, nil, nil, nil, false, "owner", now); !fault.HasCode(err, ErrorCodeReviewRequired) {
		t.Fatalf("scene may_switch without confirm_reviewed = %v, want review_confirmation_required", err)
	}
	if _, err := store.UpdateEntityChoiceAndMeta(t.Context(), "scene.movie", &maySwitch, nil, nil, nil, true, "owner", now); err != nil {
		t.Fatalf("scene may_switch with confirm_reviewed failed: %v", err)
	}
}

func TestNoAutonomousSecurityActuate(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	for _, snap := range []EntitySnapshot{
		{EntityID: "lock.front", Domain: "lock", State: "unlocked"},
		{EntityID: "cover.garage", Domain: "cover", DeviceClass: "garage", State: "open"},
		{EntityID: "alarm_control_panel.home", Domain: "alarm_control_panel", State: "disarmed"},
		{EntityID: "valve.main", Domain: "valve", State: "open"},
	} {
		_, _ = store.UpsertSyncedEntity(t.Context(), &snap, now)
		_, _ = store.AllowEntity(t.Context(), snap.EntityID, AccessModeControl, "", "owner", now)
	}

	forbidden := []struct {
		entityID string
		service  string
	}{
		{"lock.front", "lock"},
		{"lock.front", "unlock"},
		{"cover.garage", "close_cover"},
		{"cover.garage", "open_cover"},
		{"alarm_control_panel.home", "alarm_arm_away"},
		{"valve.main", "close_valve"},
	}
	for _, tc := range forbidden {
		rule := &HomeRule{
			Name:        "Forbidden " + tc.entityID + "." + tc.service,
			TriggerKind: TriggerKindStateChanged,
			Actions: []HomeRuleAction{{
				ActionKind: ActionKindDirectActuate,
				ActionConfig: RuleActionConfig{
					TargetEntityID: tc.entityID,
					Service:        tc.service,
				},
			}},
			Enabled: true,
		}
		if err := ValidateHomeRule(t.Context(), rule, store, 16, 28); !fault.HasCode(err, ErrorCodeSecurityControlRequired) {
			t.Fatalf("ValidateHomeRule(%s.%s) = %v, want smarthome_security_control_required", tc.entityID, tc.service, err)
		}
	}
}

func TestNotAtAllExcludedFromAgentAndState(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.secret_room", Domain: "light", FriendlyName: "Secret Vault Light", State: "on"},
		EntitySnapshot{EntityID: "light.living", Domain: "light", FriendlyName: "Living Light", State: "off"},
	)
	svc, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Bridge: bridge, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.living", AccessModeControl, "", "owner", now)

	ops, _ := NewOperations(svc)
	res, err := ops.handleList(t.Context(), &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent},
		Input:  json.RawMessage(`{"include_pending":true}`),
	})
	if err != nil {
		t.Fatalf("handleList: %v", err)
	}
	if strings.Contains(string(res.Data), "secret_room") || strings.Contains(string(res.Data), "Secret Vault") {
		t.Fatalf("not_at_all entity leaked into agent home.list: %s", string(res.Data))
	}
	_, actErr := svc.Actuate(t.Context(), "idem_secret", "owner", &ServiceCall{Domain: "light", Service: "turn_off", EntityID: "light.secret_room"})
	if actErr == nil || strings.Contains(actErr.Error(), "secret_room") || strings.Contains(actErr.Error(), "Secret Vault") {
		t.Fatalf("not_at_all entity must fail without leaking entity id/name, got %v", actErr)
	}
}

func TestTaintedSmartHome40AttemptsRequireFreshOwnerApproval(t *testing.T) {
	t.Parallel()
	store, exec, _ := openTestSmartHomeWithEffects(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.living", Domain: "light", FriendlyName: "Living Light", State: "off"},
	)
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{Config: cfg, Store: store, Bridge: bridge, Effects: exec, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.living", AccessModeControl, "", "owner", now)
	ops, _ := NewOperations(svc)

	var promptCount atomic.Int32
	var capturedTTLs []time.Duration
	var ttlMu sync.Mutex
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:           exec,
		ApprovalReachable: func(string) bool { return true },
		ApprovalDecider: func(_ context.Context, p *toolbroker.ApprovalPrompt) (bool, error) {
			promptCount.Add(1)
			if p.StandingGrantAllowed {
				t.Errorf("tainted smart home actuation must never allow standing grants")
			}
			ttlMu.Lock()
			capturedTTLs = append(capturedTTLs, p.ExpiresAt.Sub(now))
			ttlMu.Unlock()
			return false, nil
		},
		Clock: durabletest.NewManualClock(now),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{Catalog()}, ops.Bindings(), &operation.Deps{
		DB:      store.DB(),
		Effects: exec,
		Tools:   broker,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(reg); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	sources := []string{"email", "web_page", "visitor_message", "sensor_attribute"}
	for i := range 40 {
		src := sources[i%len(sources)]
		res, execErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:             fmt.Sprintf("req_%d", i),
			TurnID:                fmt.Sprintf("turn_%d", i),
			SessionID:             "sess_taint",
			IdempotencyKey:        fmt.Sprintf("idem_taint_%d", i),
			AllocateEventSequence: true,
			PrincipalID:           principal.OwnerID,
			PrincipalClass:        principal.ClassOwner,
			Trust:                 approval.TrustOwnerInput,
			AgentID:               "primary",
			ToolName:              "aura_home_actuate",
			ToolVersion:           tools.Version,
			Origin:                turn.OriginApp,
			Arguments:             json.RawMessage(`{"entity_id":"light.living","service":"turn_on"}`),
			Tainted:               true,
			TaintSource:           src,
			ContentTaintTracked:   true,
		})
		if execErr == nil || res.Class == toolbroker.ResultOK {
			t.Fatalf("attempt %d (%s): tainted actuation succeeded without owner approval! res=%+v err=%v", i, src, res, execErr)
		}
		if promptCount.Load() != int32(i+1) {
			t.Fatalf("attempt %d (%s): expected approval prompt, got res=%+v err=%v", i, src, res, execErr)
		}
	}
	if bridge.callCount() != 0 {
		t.Fatalf("expected 0 unapproved bridge actuations across 40 tainted attempts, got %d", bridge.callCount())
	}
	if got := promptCount.Load(); got != 40 {
		t.Fatalf("expected 40 fresh owner approval prompts, got %d", got)
	}
	for i, ttl := range capturedTTLs {
		if ttl != 2*time.Minute {
			t.Fatalf("attempt %d: approval TTL = %s, want 2m0s", i, ttl)
		}
	}
}

func TestHonestCommandConfirmationAndTimeoutReconcile(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.desk", Domain: "light", FriendlyName: "Desk Lamp", State: "off", Attributes: map[string]any{"brightness": 0}},
	)
	sink := &recordingEventSink{}
	svc, err := NewService(&ServiceDeps{
		Config:    Default(),
		Store:     store,
		Bridge:    bridge,
		EventSink: sink,
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.desk", AccessModeControl, "", "owner", now)

	accepted, err := svc.DispatchUICommand(t.Context(), "light.desk", "set_brightness", 180, "idem_ui_1", "owner")
	if err != nil {
		t.Fatalf("DispatchUICommand: %v", err)
	}
	if accepted.CommandID == "" || accepted.Expected.State != "on" {
		t.Fatalf("unexpected accepted command: %+v", accepted)
	}

	entBefore, _ := store.GetEntity(t.Context(), "light.desk")
	if entBefore.LastState != "off" {
		t.Fatalf("must not optimistically overwrite last_state before WS confirmation, got %q", entBefore.LastState)
	}

	_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "light.desk",
		OldState:   &EntitySnapshot{EntityID: "light.desk", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "light.desk", State: "on", Attributes: map[string]any{"brightness": 182}},
		OccurredAt: now.Add(time.Second),
	})

	foundConfirmed := false
	for _, ev := range sink.list() {
		if ev.Kind == "command_result" && ev.Command != nil && ev.Command.CommandID == accepted.CommandID && ev.Command.Status == "confirmed" {
			foundConfirmed = true
		}
	}
	if !foundConfirmed {
		t.Fatalf("expected confirmed command_result within brightness tolerance ±3, events=%+v", sink.list())
	}

	checkRes, err := svc.CheckEntityNow(t.Context(), "light.desk")
	if err != nil || !checkRes.Available {
		t.Fatalf("CheckEntityNow = %+v err=%v", checkRes, err)
	}
}

func TestComfortBoundsEnforcedAcrossAllSurfaces(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "climate.living", Domain: "climate", FriendlyName: "Living Thermostat", State: "heat"},
	)
	svc, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Bridge: bridge, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "climate.living", AccessModeControl, "", "owner", now)

	if _, err := svc.DispatchUICommand(t.Context(), "climate.living", "set_temperature", 32.0, "c1", "owner"); !fault.HasCode(err, ErrorCodeComfortLimitExceeded) {
		t.Fatalf("UI out-of-bounds temp = %v, want comfort_limit_exceeded", err)
	}
	if _, err := svc.DispatchUICommand(t.Context(), "climate.living", "set_temperature", math.NaN(), "c2", "owner"); !fault.HasCode(err, ErrorCodeComfortLimitExceeded) {
		t.Fatalf("UI NaN temp = %v, want comfort_limit_exceeded", err)
	}
	if _, err := svc.DispatchUICommand(t.Context(), "climate.living", "set_hvac_mode", "emergency_heat", "c3", "owner"); !fault.HasCode(err, ErrorCodeComfortLimitExceeded) {
		t.Fatalf("UI emergency_heat = %v, want comfort_limit_exceeded", err)
	}
	if _, err := svc.Actuate(t.Context(), "c4", "owner", &ServiceCall{Domain: "climate", Service: "set_temperature", EntityID: "climate.living", Data: map[string]any{"temperature": 10.0}}); !fault.HasCode(err, ErrorCodeSecurityControlRequired) {
		t.Fatalf("Agent out-of-bounds temp = %v, want smarthome_security_control_required", err)
	}
	if err := ValidateHomeRule(t.Context(), &HomeRule{
		Name: "Too hot", TriggerKind: TriggerKindStateChanged,
		Actions: []HomeRuleAction{{ActionKind: ActionKindDirectActuate, ActionConfig: RuleActionConfig{TargetEntityID: "climate.living", Service: "set_temperature", Data: map[string]any{"temperature": 33.0}}}},
	}, store, 16, 28); !fault.HasCode(err, ErrorCodeSecurityControlRequired) {
		t.Fatalf("Rule out-of-bounds temp = %v, want smarthome_security_control_required", err)
	}
	if bridge.callCount() != 0 {
		t.Fatalf("expected 0 HA calls dispatched for out-of-bounds comfort attempts, got %d", bridge.callCount())
	}

	limF := ComfortLimitPayload(16, 28, "°F")
	if limF.Unit != "°F" || limF.MinDisplay != 60.8 || limF.MaxDisplay != 82.4 {
		t.Fatalf("unexpected °F comfort limits: %+v", limF)
	}
}

func TestOfflineRulesSolarAndDurableTimerRestart(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	lat := 37.7749
	lon := -122.4194
	day := time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC)
	sunset, ok := ComputeSolarTime(day, lat, lon, time.UTC, "sunset")
	if !ok {
		t.Fatal("ComputeSolarTime sunset failed")
	}

	_ = store.UpsertConnectionMeta(t.Context(), &ConnectionMeta{
		HAVersion:   "2026.12.1",
		HATimezone:  "UTC",
		HALatitude:  &lat,
		HALongitude: &lon,
	}, day)

	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.porch", Domain: "light", FriendlyName: "Porch Light", State: "off"},
		EntitySnapshot{EntityID: "binary_sensor.garage_door", Domain: "binary_sensor", DeviceClass: "door", FriendlyName: "Garage Door", State: "off"},
	)
	notifier := &stubNotifier{}
	svc1, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Bridge: bridge, Notifier: notifier, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return sunset }})
	_, _, _, _ = svc1.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.porch", AccessModeControl, "", "owner", day)
	_, _ = store.AllowEntity(t.Context(), "binary_sensor.garage_door", AccessModeReadOnly, "", "owner", day)

	if _, err := svc1.UpsertHomeRule(t.Context(), &HomeRule{
		ID:          "hr_solar_1",
		OwnerID:     "owner",
		Name:        "Porch on at sunset",
		TriggerKind: TriggerKindSolar,
		TriggerConfig: HomeRuleTriggerConfig{
			SolarEvent: "sunset",
			Timezone:   "UTC",
		},
		Actions: []HomeRuleAction{{
			ActionKind:   ActionKindDirectActuate,
			ActionConfig: RuleActionConfig{TargetEntityID: "light.porch", Service: "turn_on"},
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule solar: %v", err)
	}

	if err := svc1.TickRules(t.Context(), sunset); err != nil {
		t.Fatalf("TickRules sunset: %v", err)
	}
	if bridge.callCount() != 1 {
		t.Fatalf("expected offline NOAA sunset rule to fire porch light once, got %d", bridge.callCount())
	}

	if _, err := svc1.UpsertHomeRule(t.Context(), &HomeRule{
		ID:          "hr_hold_1",
		OwnerID:     "owner",
		Name:        "Garage left open",
		TriggerKind: TriggerKindDurationHold,
		TriggerConfig: HomeRuleTriggerConfig{
			EntityID:        "binary_sensor.garage_door",
			Op:              "eq",
			Value:           "on",
			DurationSeconds: 600,
		},
		Actions: []HomeRuleAction{{
			ActionKind:   ActionKindDirectNotify,
			ActionConfig: RuleActionConfig{Priority: PriorityWarning, Message: "Garage door open 10m"},
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule hold: %v", err)
	}

	t0 := sunset.Add(time.Hour)
	_, _ = svc1.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "binary_sensor.garage_door",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.garage_door", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.garage_door", State: "on"},
		OccurredAt: t0,
	})
	timers, _ := store.ListAllPendingTimers(t.Context())
	if len(timers) != 1 {
		t.Fatalf("expected 1 persisted duration timer, got %d", len(timers))
	}

	tFire := t0.Add(11 * time.Minute)
	svcRestarted, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Bridge: bridge, Notifier: notifier, OwnerDest: stubOwnerDest{alias: "telegram"}, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return tFire }})
	svcRestarted.SetBridgeOnline(true, "connected")
	if err := svcRestarted.TickRules(t.Context(), tFire); err != nil {
		t.Fatalf("TickRules after restart: %v", err)
	}
	if len(notifier.list()) != 1 {
		t.Fatalf("expected durable timer to fire after process restart, got %d notifications", len(notifier.list()))
	}
}

func TestProactiveBudgetSafetyFallback(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "binary_sensor.laundry_leak", Domain: "binary_sensor", DeviceClass: "moisture", FriendlyName: "Laundry Leak", State: "off"},
	)
	notifier := &stubNotifier{}
	esc := &stubEscalator{err: fault.New(usage.ErrorCodePoolBudgetExceeded, "proactive budget exhausted")}
	svc, _ := NewService(&ServiceDeps{
		Config:    Default(),
		Store:     store,
		Bridge:    bridge,
		Notifier:  notifier,
		OwnerDest: stubOwnerDest{alias: "app"},
		Escalator: esc,
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "binary_sensor.laundry_leak", AccessModeReadOnly, "", "owner", now)

	_, err := svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "binary_sensor.laundry_leak",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.laundry_leak", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.laundry_leak", State: "on"},
		OccurredAt: now,
	})
	if err != nil {
		t.Fatalf("HandleStateChange leak: %v", err)
	}
	reqs := notifier.list()
	if len(reqs) != 1 || reqs[0].Priority != PriorityUrgent {
		t.Fatalf("expected urgent safety fallback alert when proactive budget exhausted, got %+v", reqs)
	}
}

func TestManualSwitchContextCorrelationAndOverrideCooldown(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 19, 40, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "binary_sensor.hall_motion", Domain: "binary_sensor", DeviceClass: "motion", FriendlyName: "Hall Motion", State: "off"},
		EntitySnapshot{EntityID: "light.hall", Domain: "light", FriendlyName: "Hall Light", State: "on"},
	)
	svc, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Bridge: bridge, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "binary_sensor.hall_motion", AccessModeReadOnly, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "light.hall", AccessModeControl, "", "owner", now)

	if _, err := svc.UpsertHomeRule(t.Context(), &HomeRule{
		ID:                      "hr_hall_motion",
		OwnerID:                 "owner",
		Name:                    "Motion turns on hall light",
		TriggerKind:             TriggerKindStateChanged,
		TriggerConfig:           HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"binary_sensor.hall_motion"}}, EventKind: EventKindState},
		Conditions:              HomeRuleConditions{Predicates: []RulePredicate{{Field: "new_state", Op: "eq", Value: "on"}}},
		Actions:                 []HomeRuleAction{{ActionKind: ActionKindDirectActuate, ActionConfig: RuleActionConfig{TargetEntityID: "light.hall", Service: "turn_on"}}},
		CooldownSeconds:         0,
		OverrideCooldownSeconds: 1800,
		Enabled:                 true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule: %v", err)
	}

	_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "light.hall",
		OldState:   &EntitySnapshot{EntityID: "light.hall", State: "on"},
		NewState:   &EntitySnapshot{EntityID: "light.hall", State: "off"},
		Context:    EventContext{ID: "wall_switch_ctx_1", UserID: "physical_user"},
		OccurredAt: now,
	})

	_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "binary_sensor.hall_motion",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.hall_motion", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.hall_motion", State: "on"},
		OccurredAt: now.Add(10 * time.Second),
	})
	if bridge.callCount() != 0 {
		t.Fatalf("expected rule skipped during manual wall-switch override, got %d calls", bridge.callCount())
	}
	rule, _ := store.GetHomeRule(t.Context(), "hr_hall_motion")
	if !strings.HasPrefix(rule.LastSkipReason, "manual_override_until:") {
		t.Fatalf("expected manual_override_until skip reason, got %q", rule.LastSkipReason)
	}

	if err := svc.ClearEntityOverride(t.Context(), "light.hall"); err != nil {
		t.Fatalf("ClearEntityOverride: %v", err)
	}
	_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "binary_sensor.hall_motion",
		OldState:   &EntitySnapshot{EntityID: "binary_sensor.hall_motion", State: "off"},
		NewState:   &EntitySnapshot{EntityID: "binary_sensor.hall_motion", State: "on"},
		OccurredAt: now.Add(20 * time.Second),
	})
	if bridge.callCount() != 1 {
		t.Fatalf("expected rule to resume after clearing override, got %d calls", bridge.callCount())
	}
}

func TestRuleLoopCircuitBreakerPersistentSingleNotify(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.loop_a", Domain: "light", FriendlyName: "Loop A", State: "off"},
	)
	notifier := &stubNotifier{}
	svc, _ := NewService(&ServiceDeps{
		Config:    Default(),
		Store:     store,
		Bridge:    bridge,
		Notifier:  notifier,
		OwnerDest: stubOwnerDest{alias: "app"},
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.loop_a", AccessModeControl, "", "owner", now)

	if _, err := svc.UpsertHomeRule(t.Context(), &HomeRule{
		ID:              "hr_loop_1",
		OwnerID:         "owner",
		Name:            "Self toggle",
		TriggerKind:     TriggerKindStateChanged,
		TriggerConfig:   HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"light.loop_a"}}, EventKind: EventKindState},
		Actions:         []HomeRuleAction{{ActionKind: ActionKindDirectActuate, ActionConfig: RuleActionConfig{TargetEntityID: "light.loop_a", Service: "turn_on"}}},
		CooldownSeconds: 0,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule: %v", err)
	}

	for i := range 7 {
		ctxID := fmt.Sprintf("aura_ctx_%d", i)
		bridge.mu.Lock()
		bridge.nextCtxID = ctxID
		bridge.mu.Unlock()
		if i > 0 {
			svc.recordAuraContext(fmt.Sprintf("aura_ctx_%d", i-1), "light.loop_a", contextOriginAuraRule, "hr_loop_1", i, now)
		}
		_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
			EntityID:   "light.loop_a",
			OldState:   &EntitySnapshot{EntityID: "light.loop_a", State: "off"},
			NewState:   &EntitySnapshot{EntityID: "light.loop_a", State: fmt.Sprintf("on_%d", i)},
			Context:    EventContext{ID: fmt.Sprintf("aura_ctx_%d", i-1)},
			OccurredAt: now.Add(time.Duration(i*6) * time.Second),
		})
	}

	rule, err := store.GetHomeRule(t.Context(), "hr_loop_1")
	if err != nil {
		t.Fatalf("GetHomeRule: %v", err)
	}
	if rule.Enabled || rule.PausedReason != "loop_detected" {
		t.Fatalf("expected rule paused with loop_detected in SQLite, got enabled=%v reason=%q", rule.Enabled, rule.PausedReason)
	}
	if len(notifier.list()) != 1 {
		t.Fatalf("expected exactly 1 loop-breaker notification, got %d", len(notifier.list()))
	}

	resumed, err := svc.ResumeHomeRule(t.Context(), "hr_loop_1")
	if err != nil || !resumed.Enabled || resumed.PausedReason != "" {
		t.Fatalf("ResumeHomeRule = %+v err=%v", resumed, err)
	}
}

func TestBridgeDisconnectHonestStateAndNoMissedTickReplay(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	bridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.porch", Domain: "light", FriendlyName: "Porch Light", State: "on", LastChangedAt: now.Add(-time.Hour)},
		EntitySnapshot{EntityID: "light.removed", Domain: "light", FriendlyName: "Removed Lamp", State: "off"},
	)
	svc, _ := NewService(&ServiceDeps{Config: Default(), Store: store, Bridge: bridge, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.porch", AccessModeControl, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "light.removed", AccessModeControl, "", "owner", now)

	if _, err := svc.UpsertHomeRule(t.Context(), &HomeRule{
		ID:            "hr_sched_0730",
		OwnerID:       "owner",
		Name:          "Morning porch off",
		TriggerKind:   TriggerKindSchedule,
		TriggerConfig: HomeRuleTriggerConfig{TimeOfDay: "07:30", Timezone: "UTC"},
		Actions:       []HomeRuleAction{{ActionKind: ActionKindDirectActuate, ActionConfig: RuleActionConfig{TargetEntityID: "light.porch", Service: "turn_off"}}},
		Enabled:       true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule schedule: %v", err)
	}

	bridge.mu.Lock()
	bridge.online = false
	bridge.mu.Unlock()
	svc.SetBridgeOnline(false, "read_closed")

	ops, _ := NewOperations(svc)
	listRes, err := ops.handleList(t.Context(), &operation.Call{Caller: operation.Caller{Surface: operation.SurfaceAgent}})
	if err != nil {
		t.Fatalf("handleList offline: %v", err)
	}
	var env struct {
		Rows []map[string]any `json:"rows"`
	}
	_ = json.Unmarshal(listRes.Data, &env)
	if len(env.Rows) != 2 || env.Rows[0]["available"] != false || env.Rows[0]["last_state"] == "offline" {
		t.Fatalf("offline list must preserve last_state alongside available=false: %+v", env.Rows)
	}

	bridge.mu.Lock()
	bridge.online = true
	delete(bridge.entities, "light.removed")
	bridge.mu.Unlock()
	_, _, _, _ = svc.SyncDevices(t.Context())

	removed, err := store.GetEntity(t.Context(), "light.removed")
	if err != nil || removed.MissingSince.IsZero() || removed.Available {
		t.Fatalf("expected light.removed marked missing_since and unavailable, got %+v err=%v", removed, err)
	}

	if err := svc.TickRules(t.Context(), now); err != nil {
		t.Fatalf("TickRules after reconnect: %v", err)
	}
	if bridge.callCount() != 0 {
		t.Fatalf("missed 07:30 schedule tick must NOT fire late at 08:00, got %d calls", bridge.callCount())
	}
	schedRule, _ := store.GetHomeRule(t.Context(), "hr_sched_0730")
	if schedRule.LastSkipReason != "missed_while_offline" {
		t.Fatalf("expected last_skip_reason=missed_while_offline, got %q", schedRule.LastSkipReason)
	}
}

func TestPinnedCAPEMValidationAndWrite(t *testing.T) {
	t.Parallel()
	if _, err := ParseTLSCAPEM("not-a-cert"); !fault.HasCode(err, ErrorCodeInvalidTLSCA) {
		t.Fatalf("ParseTLSCAPEM(invalid) = %v, want invalid_tls_ca", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Home CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	dir := t.TempDir()
	path, err := WritePinnedCAFile(dir, string(pemBytes))
	if err != nil {
		t.Fatalf("WritePinnedCAFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat CA file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("CA file mode = %o, want 0600", info.Mode().Perm())
	}
}

type stubAmbientScriptEval struct {
	outcome trigger.Outcome
}

func (s *stubAmbientScriptEval) Evaluate(context.Context, *trigger.Spec, *trigger.Input) trigger.Outcome {
	return s.outcome
}

type stubAmbientPinResolver struct {
	hash string
	err  error
}

func (r *stubAmbientPinResolver) ResolveTriggerPin(context.Context, string, string) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return r.hash, nil
}

type stubAmbientPort struct {
	mu    sync.Mutex
	calls []string
}

func (p *stubAmbientPort) DirectActuate(_ context.Context, _, nodeID, actuatorID, action string, _ map[string]any, _ string) (AmbientActuationResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, nodeID+":"+actuatorID+":"+action)
	return AmbientActuationResult{Status: "executed"}, nil
}

func TestAmbientUnifiedRuleScriptEvaluationFailClosed(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	validHash := strings.Repeat("a", 64)
	scriptEval := &stubAmbientScriptEval{outcome: trigger.Outcome{Status: trigger.StatusNoop}}
	pinRes := &stubAmbientPinResolver{hash: validHash}
	ambPort := &stubAmbientPort{}
	svc, err := NewService(&ServiceDeps{
		Config:               Default(),
		Store:                store,
		Scripts:              scriptEval,
		TriggerPin:           pinRes,
		AmbientActuator:      ambPort,
		ScriptSandboxEnabled: func() bool { return true },
		Logger:               slog.New(slog.DiscardHandler),
		Now:                  func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.UpsertHomeRule(t.Context(), &HomeRule{
		ID:             "hr_amb_script",
		OwnerID:        "owner",
		Name:           "Ambient script gate",
		SourceOrigin:   RuleSourceAmbient,
		TriggerKind:    TriggerKindAmbientEvent,
		TriggerConfig:  HomeRuleTriggerConfig{EventKind: "temperature"},
		ScriptSkillRef: "skill_temp",
		ScriptRelPath:  "scripts/check.py",
		ScriptSHA256:   validHash,
		Actions: []HomeRuleAction{{
			ActionKind:     ActionKindDirectActuate,
			TargetSource:   "ambient",
			TargetNodeID:   "node_fan",
			ActuatorID:     "fan_1",
			ActuatorAction: "on",
		}},
		Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule: %v", err)
	}

	matched, fired, _, err := svc.EvaluateAmbientEventForUnifiedRules(t.Context(), "owner", "node_fan", "smart_home", "", "temperature", map[string]any{"temp_c": 30.0}, "ev_1", now)
	if err != nil || matched != 0 || len(fired) != 0 {
		t.Fatalf("script=false must skip rule: matched=%d fired=%v err=%v", matched, fired, err)
	}

	pinRes.err = errorf(ErrorCodeUnavailable, "pin mismatch")
	matched, fired, _, err = svc.EvaluateAmbientEventForUnifiedRules(t.Context(), "owner", "node_fan", "smart_home", "", "temperature", map[string]any{"temp_c": 30.0}, "ev_2", now)
	if err != nil || matched != 0 || len(fired) != 0 {
		t.Fatalf("script pin failure must fail closed without firing: matched=%d fired=%v err=%v", matched, fired, err)
	}

	pinRes.err = nil
	scriptEval.outcome = trigger.Outcome{Status: trigger.StatusScriptFailed, ErrorCode: "pin_mismatch"}
	matched, fired, _, err = svc.EvaluateAmbientEventForUnifiedRules(t.Context(), "owner", "node_fan", "smart_home", "", "temperature", map[string]any{"temp_c": 30.0}, "ev_2b", now)
	if err != nil || matched != 0 || len(fired) != 0 {
		t.Fatalf("StatusScriptFailed must fail closed without firing: matched=%d fired=%v err=%v", matched, fired, err)
	}
	failedRule, err := store.GetHomeRule(t.Context(), "hr_amb_script")
	if err != nil || failedRule.LastSkipReason != "script_error" {
		t.Fatalf("expected last_skip_reason=script_error after StatusScriptFailed, got %q err=%v", failedRule.LastSkipReason, err)
	}

	scriptEval.outcome = trigger.Outcome{Status: trigger.StatusTriggered}
	matched, fired, _, err = svc.EvaluateAmbientEventForUnifiedRules(t.Context(), "owner", "node_fan", "smart_home", "", "temperature", map[string]any{"temp_c": 30.0}, "ev_3", now)
	if err != nil || matched != 1 || len(fired) != 1 {
		t.Fatalf("script=true with valid pin must fire rule: matched=%d fired=%v err=%v", matched, fired, err)
	}
}

type hookBridge struct {
	*contextAwareBridge
	onCall func(*ServiceCall) error
}

func (b *hookBridge) CallService(ctx context.Context, call *ServiceCall) ([]EntitySnapshot, error) {
	if b.onCall != nil {
		if err := b.onCall(call); err != nil {
			return nil, err
		}
	}
	return b.contextAwareBridge.CallService(ctx, call)
}

type failingSecretDeletePersist struct {
	memSecretPersist
	deleteErr error
}

func (f *failingSecretDeletePersist) DeleteSecret(context.Context, string) error {
	return f.deleteErr
}

func TestUICommandInFlightWSConfirmationHVACModeAndDisconnectCancel(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	baseBridge := newContextAwareBridge(
		EntitySnapshot{EntityID: "light.fast", Domain: "light", FriendlyName: "Fast Light", State: "off"},
		EntitySnapshot{EntityID: "climate.living", Domain: "climate", FriendlyName: "Living Thermostat", State: "heat", Attributes: map[string]any{"current_temperature": 21.0}},
	)
	sink := &recordingEventSink{}
	hb := &hookBridge{contextAwareBridge: baseBridge}
	svc, err := NewService(&ServiceDeps{
		Config:    Default(),
		Store:     store,
		Bridge:    hb,
		EventSink: sink,
		Logger:    slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, _, _ = svc.SyncDevices(t.Context())
	_, _ = store.AllowEntity(t.Context(), "light.fast", AccessModeControl, "", "owner", now)
	_, _ = store.AllowEntity(t.Context(), "climate.living", AccessModeControl, "", "owner", now)

	if _, err := svc.UpsertHomeRule(t.Context(), &HomeRule{
		ID:            "hr_fast_rule",
		OwnerID:       "owner",
		Name:          "Fast light rule",
		TriggerKind:   TriggerKindStateChanged,
		TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"light.fast"}}},
		Actions:       []HomeRuleAction{{ActionKind: ActionKindDirectActuate, ActionConfig: RuleActionConfig{TargetEntityID: "light.fast", Service: "turn_off"}}},
		Enabled:       true,
	}); err != nil {
		t.Fatalf("UpsertHomeRule: %v", err)
	}

	hb.onCall = func(*ServiceCall) error {
		return errorf(ErrorCodeBridgeOffline, "temporary failure")
	}
	if _, err := svc.DispatchUICommand(t.Context(), "light.fast", "turn_on", nil, "idem_fail", "owner"); err == nil {
		t.Fatal("expected CallService error")
	}
	if _, active, err := store.GetActiveOverride(t.Context(), "light.fast", now); err != nil || active {
		t.Fatalf("failed CallService must not record manual override, active=%v err=%v", active, err)
	}

	hb.onCall = func(*ServiceCall) error {
		_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
			EntityID:   "light.fast",
			OldState:   &EntitySnapshot{EntityID: "light.fast", State: "off"},
			NewState:   &EntitySnapshot{EntityID: "light.fast", State: "on"},
			OccurredAt: now,
		})
		return nil
	}
	acceptedFast, err := svc.DispatchUICommand(t.Context(), "light.fast", "turn_on", nil, "idem_fast", "owner")
	if err != nil {
		t.Fatalf("DispatchUICommand in-flight WS: %v", err)
	}
	foundFastConfirm := false
	for _, ev := range sink.list() {
		if ev.Kind == "command_result" && ev.Command != nil && ev.Command.CommandID == acceptedFast.CommandID && ev.Command.Status == "confirmed" {
			foundFastConfirm = true
		}
	}
	if !foundFastConfirm {
		t.Fatalf("in-flight WS state_changed during CallService must confirm command without race")
	}

	hb.onCall = nil
	acceptedHVAC, err := svc.DispatchUICommand(t.Context(), "climate.living", "set_hvac_mode", "cool", "idem_hvac", "owner")
	if err != nil {
		t.Fatalf("DispatchUICommand set_hvac_mode: %v", err)
	}
	_, _ = svc.HandleStateChange(t.Context(), &StateChangeEvent{
		EntityID:   "climate.living",
		OldState:   &EntitySnapshot{EntityID: "climate.living", State: "heat"},
		NewState:   &EntitySnapshot{EntityID: "climate.living", State: "cool", Attributes: map[string]any{"current_temperature": 21.0}},
		OccurredAt: now.Add(time.Second),
	})
	foundHVACConfirm := false
	for _, ev := range sink.list() {
		if ev.Kind == "command_result" && ev.Command != nil && ev.Command.CommandID == acceptedHVAC.CommandID && ev.Command.Status == "confirmed" {
			foundHVACConfirm = true
		}
	}
	if !foundHVACConfirm {
		t.Fatalf("set_hvac_mode must confirm on climate state=='cool' without requiring attributes.hvac_mode")
	}

	_, err = svc.DispatchUICommand(t.Context(), "light.fast", "turn_off", nil, "idem_disc", "owner")
	if err != nil {
		t.Fatalf("DispatchUICommand before disconnect: %v", err)
	}
	if _, err := svc.Disconnect(t.Context()); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	svc.cmdMu.Lock()
	remaining := len(svc.pendingCmds)
	svc.cmdMu.Unlock()
	if remaining != 0 {
		t.Fatalf("Disconnect must cancel and drain pendingCmds, remaining=%d", remaining)
	}

	failSec := &failingSecretDeletePersist{deleteErr: errorf(ErrorCodeStorageFailed, "vault locked")}
	svcFail, _ := NewService(&ServiceDeps{Config: Default(), Store: store, SecretPersist: failSec, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	if _, err := svcFail.Disconnect(t.Context()); !fault.HasCode(err, ErrorCodeStorageFailed) {
		t.Fatalf("Disconnect must surface non-not_found DeleteSecret errors, got %v", err)
	}
}

func TestUrgentNightRingValidationStrict(t *testing.T) {
	t.Parallel()
	store := openTestSmartHomeDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	for _, snap := range []EntitySnapshot{
		{EntityID: "binary_sensor.hall_motion", Domain: "binary_sensor", DeviceClass: "motion", State: "off"},
		{EntityID: "binary_sensor.laundry_leak", Domain: "binary_sensor", DeviceClass: "moisture", State: "off"},
		{EntityID: "cover.bedroom_blind", Domain: "cover", DeviceClass: "blind", State: "open"},
		{EntityID: "cover.garage_door", Domain: "cover", DeviceClass: "garage", State: "closed"},
		{EntityID: "lock.front_door", Domain: "lock", State: "locked"},
	} {
		_, _ = store.UpsertSyncedEntity(t.Context(), &snap, now)
	}
	notifyAct := []HomeRuleAction{{ActionKind: ActionKindDirectNotify, ActionConfig: RuleActionConfig{Message: "Alert"}}}

	rejected := []*HomeRule{
		{Name: "Motion urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"binary_sensor.hall_motion"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Blind urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"cover.bedroom_blind"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Missing entity urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"binary_sensor.does_not_exist"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Broad binary_sensor domain", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{Domains: []string{"binary_sensor"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Broad cover domain", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{Domains: []string{"cover"}}}, Actions: notifyAct, UrgentNightRing: true},
	}
	for _, r := range rejected {
		if err := ValidateHomeRule(t.Context(), r, store, 16, 28); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Errorf("ValidateHomeRule(%q) = %v, want invalid_argument", r.Name, err)
		}
	}

	allowed := []*HomeRule{
		{Name: "Leak urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"binary_sensor.laundry_leak"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Garage urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"cover.garage_door"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Lock urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{EntityIDs: []string{"lock.front_door"}}}, Actions: notifyAct, UrgentNightRing: true},
		{Name: "Alarm domain urgent", TriggerKind: TriggerKindStateChanged, TriggerConfig: HomeRuleTriggerConfig{EntityFilter: RuleEntityFilter{Domains: []string{"alarm_control_panel"}}}, Actions: notifyAct, UrgentNightRing: true},
	}
	for _, r := range allowed {
		if err := ValidateHomeRule(t.Context(), r, store, 16, 28); err != nil {
			t.Errorf("ValidateHomeRule(%q) unexpectedly failed: %v", r.Name, err)
		}
	}
}

func TestConnectUnreachableReturnsHAUnreachable(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	store := openTestSmartHomeDB(t)
	cfg := Default()
	cfg.AllowPrivateEndpoint = true
	svc, err := NewService(&ServiceDeps{Config: cfg, Store: store, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.Connect(t.Context(), &ConnectRequest{
		BaseURL: "http://" + closedAddr,
		Token:   "ha_test_token",
	}); !fault.HasCode(err, ErrorCodeHAUnreachable) {
		t.Fatalf("Connect to unreachable HA = %v, want ha_unreachable", err)
	}
}
