package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type captureAmbientDispatcher struct {
	mu     sync.Mutex
	leases []ambient.Lease
	calls  []string
}

func (d *captureAmbientDispatcher) IsReachable(context.Context, string) bool { return true }

func (d *captureAmbientDispatcher) Dispatch(_ context.Context, cmd *ambient.DispatchCommand) (*ambient.DispatchResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.leases = append(d.leases, cmd.Lease)
	d.calls = append(d.calls, cmd.NodeID+":"+cmd.ActuatorID+":"+cmd.Action)
	return &ambient.DispatchResult{
		Status:     "executed",
		State:      map[string]any{"ok": true},
		ExecutedAt: time.Now().UTC(),
	}, nil
}

func (d *captureAmbientDispatcher) QueryActuatorState(_ context.Context, _, _ string) (*ambient.DispatchResult, error) {
	return &ambient.DispatchResult{Status: "ok", ExecutedAt: time.Now().UTC()}, nil
}

type testSessionEnsurer struct {
	ss turnstore.SessionService
}

func (e testSessionEnsurer) EnsureSystemSession(ctx context.Context, sessionID string) error {
	now := time.Now().UTC()
	if _, err := e.ss.Get(ctx, sessionID); err == nil {
		return nil
	}
	return e.ss.Create(ctx, &turn.Session{ID: sessionID, OwnerID: "owner", CreatedAt: now, UpdatedAt: now})
}

func TestConfigReloadParityGate(t *testing.T) {
	t.Parallel()
	sections := appconfig.WiredHotReloadSections()
	if !slices.Contains(sections, "smarthome") {
		t.Fatalf("WiredHotReloadSections missing smarthome: %v", sections)
	}
	spec := appconfig.FieldMetaForPath("smarthome")
	if spec.Reload != appconfig.ReloadHot {
		t.Fatalf("smarthome section reload = %v, want ReloadHot", spec.Reload)
	}
	for _, field := range []string{
		"smarthome.enabled",
		"smarthome.base_url",
		"smarthome.token_ref",
		"smarthome.allow_private_endpoint",
		"smarthome.tls_ca_file",
	} {
		fs := appconfig.FieldMetaForPath(field)
		if fs.Reload != appconfig.ReloadHot {
			t.Fatalf("%s reload = %v, want ReloadHot", field, fs.Reload)
		}
		if fs.Biometric != appconfig.BiometricAlways {
			t.Fatalf("%s biometric = %v, want BiometricAlways", field, fs.Biometric)
		}
		if fs.MeshScope != appconfig.MeshScopeNodeLocal {
			t.Fatalf("%s mesh_scope = %v, want MeshScopeNodeLocal", field, fs.MeshScope)
		}
	}
}

func TestUnifiedRuleMigrationReplayEquivalence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	db := operationtest.OpenDatabase(t, ambient.Schema(), smarthome.Schema())
	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	exec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	disp := &captureAmbientDispatcher{}
	var shRef atomic.Pointer[smarthome.Service]
	var ambRef atomic.Pointer[ambient.Service]

	ambCfg := ambient.Default()
	ambCfg.Enabled = true
	ambMod, err := ambient.New(&ambient.ModuleDeps{
		Config:       ambCfg,
		DB:           db,
		Effects:      exec,
		Sessions:     testSessionEnsurer{ss: turnstore.NewSessionService(db)},
		Dispatcher:   disp,
		UnifiedRules: &ambientUnifiedRuleAdapter{ref: &shRef},
		Logger:       slog.New(slog.DiscardHandler),
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("ambient.New: %v", err)
	}
	ambRef.Store(ambMod.Service())

	shCfg := smarthome.Default()
	shMod, err := smarthome.New(&smarthome.ModuleDeps{
		Config:          shCfg,
		DB:              db,
		Effects:         exec,
		AmbientActuator: &smarthomeAmbientActuatorAdapter{ref: &ambRef},
		Logger:          slog.New(slog.DiscardHandler),
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("smarthome.New: %v", err)
	}
	shRef.Store(shMod.Service())

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	nodePubB64 := base64.StdEncoding.EncodeToString(pub)
	fanNode, err := ambMod.Service().RegisterNode(ctx, &ambient.NodeRecord{
		ID:        "node_fan",
		OwnerID:   "owner",
		Name:      "Desk Fan Node",
		NodeClass: ambient.NodeClassSmartHome,
		PubKeyAlg: ambient.PubKeyAlgEd25519,
		PubKeyB64: nodePubB64,
		Capabilities: ambient.NodeCapabilities{
			Sensors: []ambient.SensorDescriptor{
				{ID: "temp_1", EventKind: "temperature", OSPermissionGranted: true},
			},
			Actuators: []ambient.ActuatorDescriptor{
				{ID: "fan_1", HazardClass: ambient.HazardReversibleEnv, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode fan: %v", err)
	}
	if fanNode.MaxHazardClass != ambient.HazardReversibleEnv {
		t.Fatalf("fanNode MaxHazardClass = %s, want reversible_env", fanNode.MaxHazardClass)
	}
	if _, err := ambMod.Service().ApproveNode(ctx, "owner", fanNode.ID, fanNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode fan: %v", err)
	}

	boltNode, err := ambMod.Service().RegisterNode(ctx, &ambient.NodeRecord{
		ID:        "node_bolt",
		OwnerID:   "owner",
		Name:      "Desk Bolt Node",
		NodeClass: ambient.NodeClassSmartHome,
		PubKeyAlg: ambient.PubKeyAlgEd25519,
		PubKeyB64: nodePubB64,
		Capabilities: ambient.NodeCapabilities{
			Actuators: []ambient.ActuatorDescriptor{
				{ID: "bolt_1", HazardClass: ambient.HazardSecurityCritical, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode bolt: %v", err)
	}
	if boltNode.MaxHazardClass != ambient.HazardSecurityCritical {
		t.Fatalf("boltNode MaxHazardClass = %s, want security_critical", boltNode.MaxHazardClass)
	}
	if _, err := ambMod.Service().ApproveNode(ctx, "owner", boltNode.ID, boltNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode bolt: %v", err)
	}

	if got := ambient.ComputeMaxHazardClass(ambient.NodeCapabilities{
		Actuators: []ambient.ActuatorDescriptor{{ID: "mystery_1", HazardClass: ambient.HazardClass("unrecognized_custom"), OSPermissionGranted: true}},
	}); got != ambient.HazardSecurityCritical {
		t.Fatalf("ComputeMaxHazardClass(unrecognized) = %s, want security_critical", got)
	}

	drifted, err := ambMod.Service().UpdateNodeCapabilities(ctx, fanNode.ID, ambient.NodeCapabilities{
		Sensors: fanNode.Capabilities.Sensors,
		Actuators: append(fanNode.Capabilities.Actuators, ambient.ActuatorDescriptor{
			ID:                  "heater_1",
			HazardClass:         ambient.HazardReversibleEnv,
			OSPermissionGranted: true,
		}),
	}, false)
	if err != nil {
		t.Fatalf("UpdateNodeCapabilities drift: %v", err)
	}
	if drifted.Status != ambient.NodeStatusPending || drifted.AccessChoice != ambient.AccessChoiceNotAtAll || drifted.MaxHazardClass != ambient.HazardReversibleEnv {
		t.Fatalf("capability drift must revert to pending/not_at_all: %+v", drifted)
	}
	if _, err := ambMod.Service().ApproveNode(ctx, "owner", drifted.ID, drifted.CapabilitiesSHA256); err != nil {
		t.Fatalf("re-ApproveNode: %v", err)
	}

	if err := ambMod.Service().BackfillMaxHazardClass(ctx); err != nil {
		t.Fatalf("BackfillMaxHazardClass: %v", err)
	}

	nowStr := now.UTC().Format(time.RFC3339Nano)
	_, err = db.ExecContext(ctx, `
		INSERT INTO ambient_rule (id, owner_id, name, node_filter_json, event_kind, predicate_json, script_skill_ref, action_kind, action_config_json, cooldown_seconds, enabled, created_at, updated_at)
		VALUES
			('ar_1', 'owner', 'Ambient Fan Rule 1', '{"node_ids":["node_fan"]}', 'temperature', '{"match":"all","predicates":[{"field":"temp_c","op":"gt","value":"27"}]}', '', 'direct_actuate', '{"target_node_id":"node_fan","actuator_id":"fan_1","action":"set_speed","params":{"level":2}}', 0, 1, ?, ?),
			('ar_2', 'owner', 'Ambient Fan Rule 2', '{"node_ids":["node_fan"]}', 'temperature', '{"match":"all","predicates":[{"field":"temp_c","op":"gt","value":"25"}]}', '', 'direct_actuate', '{"target_node_id":"node_fan","actuator_id":"fan_1","action":"set_speed","params":{"level":3}}', 0, 1, ?, ?),
			('ar_crit', 'owner', 'Ambient Critical Refused', '{"node_ids":["node_fan"]}', 'temperature', '{"match":"all","predicates":[{"field":"temp_c","op":"gt","value":"27"}]}', '', 'direct_actuate', '{"target_node_id":"node_bolt","actuator_id":"bolt_1","action":"unlock"}', 0, 1, ?, ?)
	`, nowStr, nowStr, nowStr, nowStr, nowStr, nowStr)
	if err != nil {
		t.Fatalf("insert legacy ambient_rule: %v", err)
	}

	if err := migrateLegacyAmbientRulesToHomeRules(ctx, db, ambMod, shMod); err != nil {
		t.Fatalf("migrateLegacyAmbientRulesToHomeRules (1st): %v", err)
	}
	if err := migrateLegacyAmbientRulesToHomeRules(ctx, db, ambMod, shMod); err != nil {
		t.Fatalf("migrateLegacyAmbientRulesToHomeRules (2nd idempotent): %v", err)
	}

	listedAmb, err := ambMod.Service().ListRules(ctx, "owner", "temperature", true)
	if err != nil || len(listedAmb) != 3 {
		t.Fatalf("ListRules via unified adapter = %d err=%v, want 3", len(listedAmb), err)
	}
	if len(listedAmb[0].Predicate.Predicates) != 1 || listedAmb[0].Predicate.Predicates[0].Field != "temp_c" {
		t.Fatalf("ListAmbientRules must preserve Predicate: %+v", listedAmb[0].Predicate)
	}

	r1, err := shMod.Store().GetHomeRule(ctx, "ar_1")
	if err != nil {
		t.Fatalf("GetHomeRule(ar_1): %v", err)
	}
	if r1.StopOnMatch || r1.SourceOrigin != smarthome.RuleSourceAmbient || r1.TriggerKind != smarthome.TriggerKindAmbientEvent {
		t.Fatalf("migrated ambient rule must have stop_on_match=false & source_origin=ambient: %+v", r1)
	}

	activeNode, err := ambMod.Service().GetNode(ctx, "node_fan")
	if err != nil {
		t.Fatalf("GetNode: %v", err)
	}
	matched, fired, _, err := shMod.Service().EvaluateAmbientEventForUnifiedRules(
		ctx, "owner", activeNode.ID, string(activeNode.NodeClass), activeNode.DeviceID, "temperature",
		map[string]any{"temp_c": 29.0}, "ev_temp_1", now,
	)
	if err != nil {
		t.Fatalf("EvaluateAmbientEventForUnifiedRules: %v", err)
	}
	if matched < 2 || len(fired) != 2 {
		t.Fatalf("evaluate-all ambient rules must fire both ar_1 and ar_2 while refusing ar_crit: matched=%d fired=%v", matched, fired)
	}

	disp.mu.Lock()
	leases := append([]ambient.Lease(nil), disp.leases...)
	calls := append([]string(nil), disp.calls...)
	disp.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("expected exactly 2 safe ambient actuations (critical refused by SafetyInterlock), got %v", calls)
	}
	for _, c := range calls {
		if c == "node_bolt:bolt_1:unlock" {
			t.Fatalf("SafetyInterlock failed to refuse critical direct_rule actuation: %v", calls)
		}
	}

	verifier, err := ambient.NewLeaseVerifier(ambient.PubKeyAlgEd25519, ambMod.Service().LeaseIssuer().PublicKeyBase64(), time.Minute)
	if err != nil {
		t.Fatalf("NewLeaseVerifier: %v", err)
	}
	for i := range leases {
		if err := verifier.VerifyAndConsume(&leases[i], "node_fan", "fan_1", leases[i].ActionSHA256, now); err != nil {
			t.Fatalf("VerifyAndConsume(lease %d): %v", i, err)
		}
	}

	if err := shMod.Store().DeleteHomeRule(ctx, "ar_1"); err != nil {
		t.Fatalf("DeleteHomeRule(ar_1): %v", err)
	}
	if err := migrateLegacyAmbientRulesToHomeRules(ctx, db, ambMod, shMod); err != nil {
		t.Fatalf("migrateLegacyAmbientRulesToHomeRules after delete: %v", err)
	}
	if _, err := shMod.Store().GetHomeRule(ctx, "ar_1"); err == nil {
		t.Fatal("deleted migrated ambient rule resurrected after restart migration")
	}
}
