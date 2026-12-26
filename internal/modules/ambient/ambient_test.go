package ambient

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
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
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openAmbientTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "ambient.db")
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
	return db
}

type fakeDispatcher struct {
	mu         sync.Mutex
	reachable  map[string]bool
	calls      []DispatchCommand
	leaseCheck *LeaseVerifier
	now        func() time.Time
	delay      time.Duration
}

func (d *fakeDispatcher) IsReachable(_ context.Context, nodeID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.reachable == nil {
		return true
	}
	return d.reachable[nodeID]
}

func (d *fakeDispatcher) Dispatch(ctx context.Context, cmd *DispatchCommand) (*DispatchResult, error) {
	if d.delay > 0 {
		select {
		case <-time.After(d.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if d.leaseCheck != nil {
		digest, err := CanonicalActionDigest(cmd.NodeID, cmd.ActuatorID, cmd.Action, cmd.Params)
		if err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		if d.now != nil {
			now = d.now().UTC()
		}
		if err := d.leaseCheck.VerifyAndConsume(&cmd.Lease, cmd.NodeID, cmd.ActuatorID, digest, now); err != nil {
			return nil, err
		}
	}
	d.mu.Lock()
	d.calls = append(d.calls, *cmd)
	d.mu.Unlock()
	ts := time.Now().UTC()
	if d.now != nil {
		ts = d.now().UTC()
	}
	return &DispatchResult{
		IntentID:   cmd.Lease.IntentID,
		Status:     "executed",
		State:      map[string]any{"action": cmd.Action},
		ExecutedAt: ts,
	}, nil
}

func (d *fakeDispatcher) QueryActuatorState(_ context.Context, _, _ string) (*DispatchResult, error) {
	ts := time.Now().UTC()
	if d.now != nil {
		ts = d.now().UTC()
	}
	return &DispatchResult{Status: "executed", ExecutedAt: ts}, nil
}

type fakeEscalator struct {
	mu   sync.Mutex
	reqs []EscalationRequest
}

func (e *fakeEscalator) Escalate(_ context.Context, req *EscalationRequest) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reqs = append(e.reqs, *req)
	return nil
}

func (e *fakeEscalator) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.reqs)
}

type fakeScriptEvaluator struct {
	outcome trigger.Outcome
	calls   atomic.Int32
}

func (s *fakeScriptEvaluator) Evaluate(_ context.Context, _ *trigger.Spec, _ *trigger.Input) trigger.Outcome {
	s.calls.Add(1)
	return s.outcome
}

type fakeHaltGate struct {
	halted bool
}

func (g *fakeHaltGate) IsHalted(_ context.Context, _ string) (bool, error) {
	return g.halted, nil
}

type fakeSessionEnsurer struct {
	turns *turnstore.TurnStore
}

func (s *fakeSessionEnsurer) EnsureSystemSession(ctx context.Context, sessionID string) error {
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

func signEventECDSAP256(t *testing.T, priv *ecdsa.PrivateKey, env *EventEnvelope) {
	t.Helper()
	payloadSHA := SHA256Hex(env.PayloadJSON)
	msg, err := BuildEventSigningPayload(env, payloadSHA)
	if err != nil {
		t.Fatalf("BuildEventSigningPayload: %v", err)
	}
	digest := sha256.Sum256(msg)
	derSig, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("ecdsa.SignASN1: %v", err)
	}
	env.SigAlg = PubKeyAlgECDSAP256
	env.SignatureB64 = base64.StdEncoding.EncodeToString(derSig)
}

func TestAmbientNodePinningAndDualOptIn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAmbientTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	disp := &fakeDispatcher{reachable: map[string]bool{"node-ed": true, "node-ec": true}}
	svc, err := NewService(&ServiceDeps{
		Config:     Default(),
		Store:      store,
		Dispatcher: disp,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecdhPub, err := ecPriv.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("ECDH: %v", err)
	}

	caps := NodeCapabilities{
		Sensors: []SensorDescriptor{
			{ID: "presence", EventKind: "presence.changed", OSPermissionGranted: true},
		},
		Actuators: []ActuatorDescriptor{
			{ID: "hud_toast", HazardClass: HazardInformational, OSPermissionGranted: true},
		},
	}

	edNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:           "node-ed",
		OwnerID:      principal.OwnerID,
		Name:         "AR Glasses",
		NodeClass:    NodeClassSpatialAR,
		PubKeyAlg:    PubKeyAlgEd25519,
		PubKeyB64:    base64.StdEncoding.EncodeToString(edPub),
		Capabilities: caps,
	})
	if err != nil {
		t.Fatalf("RegisterNode ed25519: %v", err)
	}
	if edNode.Status != NodeStatusPending {
		t.Fatalf("expected pending status, got %s", edNode.Status)
	}

	ecNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:           "node-ec",
		OwnerID:      principal.OwnerID,
		Name:         "Phone StrongBox",
		NodeClass:    NodeClassMobile,
		PubKeyAlg:    PubKeyAlgECDSAP256,
		PubKeyB64:    base64.StdEncoding.EncodeToString(ecdhPub.Bytes()),
		Capabilities: caps,
	})
	if err != nil {
		t.Fatalf("RegisterNode ecdsa_p256: %v", err)
	}

	pendingEnv := &EventEnvelope{
		NodeID:             edNode.ID,
		EventKind:          "presence.changed",
		DedupeKey:          "evt-pending-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"state":"home"}`),
		CapabilitiesSHA256: edNode.CapabilitiesSHA256,
	}
	if err := SignEventEnvelopeEd25519(edPriv, pendingEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	if _, err := svc.IngestEvent(ctx, pendingEnv); !fault.HasCode(err, ErrorCodeNodeInactive) {
		t.Fatalf("pending node event should fail closed with ambient_node_inactive, got: %v", err)
	}

	if _, err := svc.ApproveNode(ctx, principal.OwnerID, edNode.ID, "0000000000000000000000000000000000000000000000000000000000000000"); !fault.HasCode(err, ErrorCodeCapabilitiesMismatch) {
		t.Fatalf("mismatched capabilities_sha256 approval must fail, got: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, edNode.ID, ""); !fault.HasCode(err, ErrorCodeCapabilitiesMismatch) {
		t.Fatalf("empty capabilities_sha256 approval must fail closed, got: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, "other-owner", edNode.ID, edNode.CapabilitiesSHA256); !fault.HasCode(err, ErrorCodeOwnerOnly) {
		t.Fatalf("cross-owner approval must fail closed, got: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, edNode.ID, edNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode ed25519: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, ecNode.ID, ecNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode ecdsa_p256: %v", err)
	}

	if _, err := svc.IngestEvent(ctx, pendingEnv); err != nil {
		t.Fatalf("approved ed25519 node event failed: %v", err)
	}

	ecEnv := &EventEnvelope{
		NodeID:             ecNode.ID,
		EventKind:          "presence.changed",
		DedupeKey:          "evt-ec-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"state":"away"}`),
		CapabilitiesSHA256: ecNode.CapabilitiesSHA256,
	}
	signEventECDSAP256(t, ecPriv, ecEnv)
	if _, err := svc.IngestEvent(ctx, ecEnv); err != nil {
		t.Fatalf("approved ecdsa_p256 node event failed: %v", err)
	}

	alteredEnv := &EventEnvelope{
		NodeID:             edNode.ID,
		EventKind:          "presence.changed",
		DedupeKey:          "evt-altered-cap",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"state":"home"}`),
		CapabilitiesSHA256: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	}
	if err := SignEventEnvelopeEd25519(edPriv, alteredEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	if _, err := svc.IngestEvent(ctx, alteredEnv); !fault.HasCode(err, ErrorCodeCapabilitiesMismatch) {
		t.Fatalf("altered capabilities_sha256 must fail closed, got: %v", err)
	}

	revokedCaps := NodeCapabilities{
		Sensors: []SensorDescriptor{
			{ID: "presence", EventKind: "presence.changed", OSPermissionGranted: false},
		},
		Actuators: []ActuatorDescriptor{
			{ID: "hud_toast", HazardClass: HazardInformational, OSPermissionGranted: false},
		},
	}
	updatedEd, err := svc.UpdateNodeCapabilities(ctx, edNode.ID, revokedCaps, true)
	if err != nil {
		t.Fatalf("UpdateNodeCapabilities: %v", err)
	}
	osRevokedEnv := &EventEnvelope{
		NodeID:             edNode.ID,
		EventKind:          "presence.changed",
		DedupeKey:          "evt-os-revoked",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"state":"home"}`),
		CapabilitiesSHA256: updatedEd.CapabilitiesSHA256,
	}
	if err := SignEventEnvelopeEd25519(edPriv, osRevokedEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	if _, err := svc.IngestEvent(ctx, osRevokedEnv); !fault.HasCode(err, ErrorCodeOSPermissionDenied) {
		t.Fatalf("os_permission_granted=false must fail event intake, got: %v", err)
	}
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     edNode.ID,
		ActuatorID: "hud_toast",
		Action:     "show",
	}); !fault.HasCode(err, ErrorCodeOSPermissionDenied) {
		t.Fatalf("os_permission_granted=false must fail actuation, got: %v", err)
	}

	if _, err := svc.RevokeNode(ctx, principal.OwnerID, ecNode.ID); err != nil {
		t.Fatalf("RevokeNode: %v", err)
	}
	revokedEcEnv := &EventEnvelope{
		NodeID:             ecNode.ID,
		EventKind:          "presence.changed",
		DedupeKey:          "evt-ec-after-revoke",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"state":"home"}`),
		CapabilitiesSHA256: ecNode.CapabilitiesSHA256,
	}
	signEventECDSAP256(t, ecPriv, revokedEcEnv)
	if _, err := svc.IngestEvent(ctx, revokedEcEnv); !fault.HasCode(err, ErrorCodeNodeInactive) {
		t.Fatalf("revoked node must fail event intake, got: %v", err)
	}
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     ecNode.ID,
		ActuatorID: "hud_toast",
		Action:     "show",
	}); !fault.HasCode(err, ErrorCodeNodeInactive) {
		t.Fatalf("revoked node must fail actuation, got: %v", err)
	}

	ops, err := NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
		_, err := ops.handleNodesList(ctx, &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceAgent, Class: class, PrincipalID: "guest-1"},
		})
		if !fault.HasCode(err, ErrorCodeOwnerOnly) {
			t.Fatalf("non-owner persona %s must be refused, got: %v", class, err)
		}
	}
}

func TestAmbientEventBusAuthRateLimitAndCooldownCAS(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAmbientTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	cfg := Default()
	cfg.Enabled = true
	cfg.MaxPayloadBytes = 1024
	cfg.PerNodeRatePerSec = 5
	cfg.PerNodeBurst = 10
	cfg.MaxEscalationsPerHour = 2
	cfg.MaxClockSkew = configkit.Duration(60 * time.Second)
	cfg.EventRetentionTTL = configkit.Duration(24 * time.Hour)

	escalator := &fakeEscalator{}
	sandboxEnabled := true
	noopScript := &fakeScriptEvaluator{outcome: trigger.Outcome{Status: trigger.StatusNoop}}

	svc, err := NewService(&ServiceDeps{
		Config:                cfg,
		Store:                 store,
		Escalator:             escalator,
		Scripts:               noopScript,
		ScriptSandboxOverride: &sandboxEnabled,
		Now:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	node, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "node-bus-1",
		OwnerID:   principal.OwnerID,
		Name:      "Watch",
		NodeClass: NodeClassWearable,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(edPub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{
				{ID: "temp", EventKind: "temp.reading", OSPermissionGranted: true},
				{ID: "alert", EventKind: "alert.high", OSPermissionGranted: true},
				{ID: "script", EventKind: "script.noop", OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, node.ID, node.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode: %v", err)
	}

	if _, err := svc.IngestEvent(ctx, &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "temp.reading",
		DedupeKey:          "oversized",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"pad":"` + string(make([]byte, 1200)) + `"}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}); !fault.HasCode(err, ErrorCodePayloadTooLarge) {
		t.Fatalf("expected ambient_payload_too_large, got: %v", err)
	}

	if _, err := svc.IngestEvent(ctx, &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "temp.reading",
		DedupeKey:          "bad-sig",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"c":22}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
		SigAlg:             PubKeyAlgEd25519,
		SignatureB64:       base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
	}); !fault.HasCode(err, ErrorCodeAuthFailed) {
		t.Fatalf("expected ambient_auth_failed for bad signature, got: %v", err)
	}

	skewEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "temp.reading",
		DedupeKey:          "skewed",
		OccurredAt:         now.Add(-2 * time.Minute),
		PayloadJSON:        json.RawMessage(`{"c":22}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	if err := SignEventEnvelopeEd25519(edPriv, skewEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	if _, err := svc.IngestEvent(ctx, skewEnv); !fault.HasCode(err, ErrorCodeEventTimestampSkew) {
		t.Fatalf("expected ambient_event_timestamp_skew, got: %v", err)
	}

	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:              "rule-noop",
		OwnerID:         principal.OwnerID,
		Name:            "Routine Temp Noop",
		EventKind:       "temp.reading",
		Predicate:       RuleCondition{Match: "all", Predicates: []RulePredicate{{Field: "payload.c", Op: "lt", Value: "30"}}},
		ActionKind:      ActionKindNoop,
		CooldownSeconds: 0,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("UpsertRule noop: %v", err)
	}
	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:              "rule-script-noop",
		OwnerID:         principal.OwnerID,
		Name:            "Script Noop",
		EventKind:       "script.noop",
		ScriptSkillRef:  "skill-filter",
		ActionKind:      ActionKindEscalateTurn,
		ActionConfig:    RuleActionConfig{ScriptRelPath: "scripts/filter.sh", ScriptSHA256: SHA256Hex([]byte("noop"))},
		CooldownSeconds: 0,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("UpsertRule script noop: %v", err)
	}

	noopEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "temp.reading",
		DedupeKey:          "noop-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"c":24}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	if err := SignEventEnvelopeEd25519(edPriv, noopEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	noopRes, err := svc.IngestEvent(ctx, noopEnv)
	if err != nil {
		t.Fatalf("IngestEvent noop: %v", err)
	}
	if noopRes.Outcome != EventOutcomeNoop || escalator.count() != 0 {
		t.Fatalf("expected zero-LLM noop, got outcome=%s escalations=%d", noopRes.Outcome, escalator.count())
	}

	scriptNoopEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "script.noop",
		DedupeKey:          "script-noop-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"x":1}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	if err := SignEventEnvelopeEd25519(edPriv, scriptNoopEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	if _, err := svc.IngestEvent(ctx, scriptNoopEnv); err != nil {
		t.Fatalf("IngestEvent script noop: %v", err)
	}
	if noopScript.calls.Load() != 1 || escalator.count() != 0 {
		t.Fatalf("script noop should evaluate script once and escalate 0 times, got calls=%d escalations=%d", noopScript.calls.Load(), escalator.count())
	}

	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:              "rule-escalate-cas",
		OwnerID:         principal.OwnerID,
		Name:            "High Alert Escalation",
		EventKind:       "alert.high",
		Predicate:       RuleCondition{Match: "all", Predicates: []RulePredicate{{Field: "payload.level", Op: "eq", Value: "high"}}},
		ActionKind:      ActionKindEscalateTurn,
		CooldownSeconds: 120,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("UpsertRule escalate: %v", err)
	}

	var wg sync.WaitGroup
	const racers = 5
	for i := range racers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ev := &EventEnvelope{
				NodeID:             node.ID,
				EventKind:          "alert.high",
				DedupeKey:          "cas-race-" + string(rune('a'+idx)),
				OccurredAt:         now,
				PayloadJSON:        json.RawMessage(`{"level":"high"}`),
				CapabilitiesSHA256: node.CapabilitiesSHA256,
			}
			if signErr := SignEventEnvelopeEd25519(edPriv, ev); signErr == nil {
				_, _ = svc.IngestEvent(ctx, ev)
			}
		}(i)
	}
	wg.Wait()

	if escalator.count() != 1 {
		t.Fatalf("atomic cooldown CAS must fire at most once across concurrent frames, got %d", escalator.count())
	}
	req := escalator.reqs[0]
	if !req.Tainted || req.TaintSource != "ambient_node:"+node.ID {
		t.Fatalf("escalate_turn must stamp tainted=true and taint_source=ambient_node:<id>, got tainted=%v source=%q", req.Tainted, req.TaintSource)
	}

	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:              "rule-escalate-cap",
		OwnerID:         principal.OwnerID,
		Name:            "No Cooldown Escalation",
		EventKind:       "alert.high",
		ActionKind:      ActionKindEscalateTurn,
		CooldownSeconds: 0,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("UpsertRule cap: %v", err)
	}
	cap1 := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "alert.high",
		DedupeKey:          "esc-limit-2",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"level":"low"}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(edPriv, cap1)
	if _, err := svc.IngestEvent(ctx, cap1); err != nil {
		t.Fatalf("second escalation within cap should succeed: %v", err)
	}
	cap2 := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "alert.high",
		DedupeKey:          "esc-limit-3",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"level":"low"}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(edPriv, cap2)
	if _, err := svc.IngestEvent(ctx, cap2); !fault.HasCode(err, ErrorCodeRateLimited) {
		t.Fatalf("third escalation exceeding max_escalations_per_hour=2 must fail closed with ambient_rate_limited, got: %v", err)
	}

	rateCfg := Default()
	rateCfg.PerNodeRatePerSec = 1
	rateCfg.PerNodeBurst = 1
	rateSvc, err := NewService(&ServiceDeps{
		Config: rateCfg,
		Store:  store,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService rate: %v", err)
	}
	r1 := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "temp.reading",
		DedupeKey:          "rate-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"c":20}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(edPriv, r1)
	if _, err := rateSvc.IngestEvent(ctx, r1); err != nil {
		t.Fatalf("first event within burst failed: %v", err)
	}
	r2 := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "temp.reading",
		DedupeKey:          "rate-2",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"c":21}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(edPriv, r2)
	if _, err := rateSvc.IngestEvent(ctx, r2); !fault.HasCode(err, ErrorCodeRateLimited) {
		t.Fatalf("burst flood must fail with ambient_rate_limited, got: %v", err)
	}
}

func TestAmbientSafetyInterlockAndSingleUseLease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAmbientTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	turns := turnstore.NewTurnStore(db)
	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turns,
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	haltGate := &fakeHaltGate{}

	hostPub, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	verifier, err := NewLeaseVerifier(PubKeyAlgEd25519, base64.StdEncoding.EncodeToString(hostPub), 5*time.Second)
	if err != nil {
		t.Fatalf("NewLeaseVerifier: %v", err)
	}
	disp := &fakeDispatcher{
		reachable:  map[string]bool{"node-home": true, "home-light-1": true, "node-offline": false},
		leaseCheck: verifier,
		now:        func() time.Time { return now },
	}
	svc, err := NewService(&ServiceDeps{
		Config:     Default(),
		Store:      store,
		Effects:    executor,
		Sessions:   &fakeSessionEnsurer{turns: turns},
		HaltGate:   haltGate,
		Dispatcher: disp,
		LeaseKey:   hostPriv,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	nodePub, nodePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	homeNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "node-home",
		OwnerID:   principal.OwnerID,
		Name:      "Home Bridge",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(nodePub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{
				{ID: "motion", EventKind: "motion.detected", OSPermissionGranted: true},
			},
			Actuators: []ActuatorDescriptor{
				{ID: "living_light", HazardClass: HazardReversibleEnv, OSPermissionGranted: true},
				{ID: "front_lock", HazardClass: HazardSecurityCritical, OSPermissionGranted: true},
				{ID: "main_breaker", HazardClass: HazardPhysicalIrreversible, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, homeNode.ID, homeNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode: %v", err)
	}

	ownerPhone, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "owner-phone",
		OwnerID:   principal.OwnerID,
		Name:      "Owner Phone",
		NodeClass: NodeClassMobile,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(nodePub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{
				{ID: "geofence", EventKind: "location.arrive", OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode owner-phone: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, ownerPhone.ID, ownerPhone.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode owner-phone: %v", err)
	}

	offlineNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "node-offline",
		OwnerID:   principal.OwnerID,
		Name:      "Offline Robot",
		NodeClass: NodeClassEmbodiedRobot,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(nodePub),
		Capabilities: NodeCapabilities{
			Actuators: []ActuatorDescriptor{
				{ID: "status_led", HazardClass: HazardInformational, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode offline: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, offlineNode.ID, offlineNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode offline: %v", err)
	}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     homeNode.ID,
		ActuatorID: "front_lock",
		Action:     "unlock",
		Critical:   false,
	}); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("ambient.actuate on security_critical must fail with ambient_hazard_class_mismatch, got: %v", err)
	}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     homeNode.ID,
		ActuatorID: "main_breaker",
		Action:     "cutoff",
		Critical:   false,
	}); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("ambient.actuate on physical_irreversible must fail with ambient_hazard_class_mismatch, got: %v", err)
	}

	validPC := []PreCondition{{Name: "owner_present", SourceNodeID: "owner-phone", ExpectedState: "home", ActualState: "home", Verified: true, VerifiedAt: now}}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 homeNode.ID,
		ActuatorID:             "front_lock",
		Action:                 "unlock",
		Critical:               true,
		StandingGrantUsed:      true,
		FreshBiometricApproved: true,
		PreConditions:          validPC,
	}); !fault.HasCode(err, ErrorCodeFreshApprovalRequired) {
		t.Fatalf("critical actuation with standing grant must fail, got: %v", err)
	}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 homeNode.ID,
		ActuatorID:             "front_lock",
		Action:                 "unlock",
		Critical:               true,
		Tainted:                true,
		FreshBiometricApproved: false,
		PreConditions:          validPC,
	}); !fault.HasCode(err, ErrorCodeTaintedRefused) {
		t.Fatalf("tainted turn without fresh biometric approval must fail, got: %v", err)
	}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 homeNode.ID,
		ActuatorID:             "front_lock",
		Action:                 "unlock",
		Critical:               true,
		FreshBiometricApproved: true,
		PreConditions:          []PreCondition{{Name: "self_check", SourceNodeID: homeNode.ID, ExpectedState: "ok", ActualState: "ok", Verified: true, VerifiedAt: now}},
	}); !fault.HasCode(err, ErrorCodePreconditionUntrusted) {
		t.Fatalf("self-reported pre-condition from target node must fail closed, got: %v", err)
	}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 homeNode.ID,
		ActuatorID:             "front_lock",
		Action:                 "unlock",
		Critical:               true,
		FreshBiometricApproved: true,
		PreConditions:          []PreCondition{{Name: "ghost_node", SourceNodeID: "unregistered-node", ExpectedState: "ok", ActualState: "ok", Verified: true, VerifiedAt: now}},
	}); !fault.HasCode(err, ErrorCodePreconditionUntrusted) {
		t.Fatalf("unregistered pre-condition source node must fail closed, got: %v", err)
	}

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 homeNode.ID,
		ActuatorID:             "front_lock",
		Action:                 "unlock",
		Critical:               true,
		FreshBiometricApproved: true,
		PreConditions:          []PreCondition{{Name: "stale_check", SourceNodeID: "owner-phone", ExpectedState: "home", ActualState: "home", Verified: true, VerifiedAt: now.Add(-10 * time.Minute)}},
	}); !fault.HasCode(err, ErrorCodePreconditionFailed) {
		t.Fatalf("stale pre-condition timestamp must fail closed, got: %v", err)
	}

	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:         "rule-bad-direct",
		OwnerID:    principal.OwnerID,
		Name:       "Illegal Direct Unlock",
		EventKind:  "motion.detected",
		ActionKind: ActionKindDirectActuate,
		ActionConfig: RuleActionConfig{
			TargetNodeID: homeNode.ID,
			ActuatorID:   "front_lock",
			Action:       "unlock",
		},
		Enabled: true,
	}); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("direct_actuate targeting security_critical must fail closed, got: %v", err)
	}

	lightNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "home-light-1",
		OwnerID:   principal.OwnerID,
		Name:      "Living Light Node",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(nodePub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{
				{ID: "motion", EventKind: "motion.detected", OSPermissionGranted: true},
			},
			Actuators: []ActuatorDescriptor{
				{ID: "living_light", HazardClass: HazardReversibleEnv, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode lightNode: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, lightNode.ID, lightNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode lightNode: %v", err)
	}

	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:         "rule-good-direct",
		OwnerID:    principal.OwnerID,
		Name:       "Motion Turns On Light",
		EventKind:  "motion.detected",
		ActionKind: ActionKindDirectActuate,
		ActionConfig: RuleActionConfig{
			TargetNodeID: lightNode.ID,
			ActuatorID:   "living_light",
			Action:       "turn_on",
		},
		CooldownSeconds: 0,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("UpsertRule direct_actuate reversible: %v", err)
	}
	motionEnv := &EventEnvelope{
		NodeID:             lightNode.ID,
		EventKind:          "motion.detected",
		DedupeKey:          "motion-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"zone":"hall"}`),
		CapabilitiesSHA256: lightNode.CapabilitiesSHA256,
	}
	if err := SignEventEnvelopeEd25519(nodePriv, motionEnv); err != nil {
		t.Fatalf("SignEventEnvelopeEd25519: %v", err)
	}
	ingestRes, err := svc.IngestEvent(ctx, motionEnv)
	if err != nil {
		t.Fatalf("IngestEvent direct_actuate: %v", err)
	}
	if ingestRes.Outcome != EventOutcomeActuated {
		t.Fatalf("expected actuated outcome, got %s", ingestRes.Outcome)
	}

	critResp, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 homeNode.ID,
		ActuatorID:             "front_lock",
		Action:                 "unlock",
		Critical:               true,
		FreshBiometricApproved: true,
		PreConditions:          []PreCondition{{Name: "owner_geofence", SourceNodeID: "owner-phone", ExpectedState: "home", ActualState: "home", Verified: true, VerifiedAt: now}},
		SessionID:              "ambient:owner",
		IdempotencyKey:         "crit-unlock-1",
	})
	if err != nil {
		t.Fatalf("valid critical actuation failed: %v", err)
	}
	if critResp.Status != "executed" || critResp.LeaseID == "" {
		t.Fatalf("unexpected critical response: %+v", critResp)
	}

	haltGate.halted = true
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     homeNode.ID,
		ActuatorID: "living_light",
		Action:     "turn_off",
	}); !fault.HasCode(err, ErrorCodeConstitutionHalted) {
		t.Fatalf("active constitution halt must refuse actuation, got: %v", err)
	}
	haltGate.halted = false

	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     offlineNode.ID,
		ActuatorID: "status_led",
		Action:     "blink",
	}); !fault.HasCode(err, ErrorCodeNodeUnreachable) {
		t.Fatalf("offline node must fail fast with ambient_node_unreachable, got: %v", err)
	}

	disp.mu.Lock()
	lastCmd := disp.calls[len(disp.calls)-1]
	disp.mu.Unlock()
	actionDigest, err := CanonicalActionDigest(lastCmd.NodeID, lastCmd.ActuatorID, lastCmd.Action, lastCmd.Params)
	if err != nil {
		t.Fatalf("CanonicalActionDigest: %v", err)
	}
	if err := verifier.VerifyAndConsume(&lastCmd.Lease, lastCmd.NodeID, lastCmd.ActuatorID, actionDigest, now); !fault.HasCode(err, ErrorCodeLeaseReplayed) {
		t.Fatalf("replayed lease must be rejected with ambient_lease_replayed, got: %v", err)
	}

	expiredLease, err := svc.LeaseIssuer().Issue("int-exp", homeNode.ID, "living_light", actionDigest, 30*time.Second)
	if err != nil {
		t.Fatalf("Issue lease: %v", err)
	}
	if err := verifier.VerifyAndConsume(&expiredLease, homeNode.ID, "living_light", actionDigest, now.Add(61*time.Second)); !fault.HasCode(err, ErrorCodeLeaseExpired) {
		t.Fatalf("expired lease must be rejected with ambient_lease_expired, got: %v", err)
	}
	if _, err := svc.LeaseIssuer().Issue("int-long", homeNode.ID, "living_light", actionDigest, 61*time.Second); !fault.HasCode(err, ErrorCodeLeaseInvalid) {
		t.Fatalf("lease ttl > 60s must be rejected, got: %v", err)
	}
}

func TestAmbientScriptNonLinuxFailClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAmbientTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sandboxOff := false
	scriptEval := &fakeScriptEvaluator{outcome: trigger.Outcome{Status: trigger.StatusTriggered}}
	svc, err := NewService(&ServiceDeps{
		Config:                Default(),
		Store:                 store,
		Scripts:               scriptEval,
		ScriptSandboxOverride: &sandboxOff,
		Now:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	node, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "node-mac",
		OwnerID:   principal.OwnerID,
		Name:      "MacBook",
		NodeClass: NodeClassDesktop,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{
				{ID: "decl", EventKind: "decl.event", OSPermissionGranted: true},
				{ID: "scr", EventKind: "script.event", OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, node.ID, node.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode: %v", err)
	}

	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:         "rule-decl",
		OwnerID:    principal.OwnerID,
		Name:       "Declarative Rule",
		EventKind:  "decl.event",
		ActionKind: ActionKindNoop,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("UpsertRule decl: %v", err)
	}
	if _, err := svc.UpsertRule(ctx, &RuleRecord{
		ID:             "rule-script",
		OwnerID:        principal.OwnerID,
		Name:           "Script Rule",
		EventKind:      "script.event",
		ScriptSkillRef: "skill-1",
		ActionKind:     ActionKindDirectNotify,
		ActionConfig:   RuleActionConfig{ScriptRelPath: "scripts/check.sh", ScriptSHA256: SHA256Hex([]byte("x"))},
		Enabled:        true,
	}); err != nil {
		t.Fatalf("UpsertRule script: %v", err)
	}

	declEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "decl.event",
		DedupeKey:          "decl-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"ok":true}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(priv, declEnv)
	if _, err := svc.IngestEvent(ctx, declEnv); err != nil {
		t.Fatalf("declarative rule must succeed without Linux sandbox: %v", err)
	}

	scriptEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "script.event",
		DedupeKey:          "script-1",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"ok":true}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(priv, scriptEnv)
	if _, err := svc.IngestEvent(ctx, scriptEnv); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("script rule without Linux sandbox must fail closed with capability_unavailable, got: %v", err)
	}
	if scriptEval.calls.Load() != 0 {
		t.Fatalf("script must never execute unsandboxed, got %d calls", scriptEval.calls.Load())
	}
}

func TestAmbientSchemaMigrationAndRetentionSweep(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAmbientTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	cfg := Default()
	cfg.EventRetentionTTL = configkit.Duration(2 * time.Hour)
	cfg.MaxClockSkew = configkit.Duration(60 * time.Second)

	curTime := now
	svc, err := NewService(&ServiceDeps{
		Config: cfg,
		Store:  store,
		Now:    func() time.Time { return curTime },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	node, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "node-ret",
		OwnerID:   principal.OwnerID,
		Name:      "Sensor Hub",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{{ID: "s1", EventKind: "env.tick", OSPermissionGranted: true}},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, node.ID, node.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode: %v", err)
	}

	oldEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "env.tick",
		DedupeKey:          "old-dedupe-key",
		OccurredAt:         now,
		PayloadJSON:        json.RawMessage(`{"v":1}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(priv, oldEnv)
	if _, err := svc.IngestEvent(ctx, oldEnv); err != nil {
		t.Fatalf("IngestEvent old: %v", err)
	}

	curTime = now.Add(2*time.Hour + 30*time.Second)
	pruned, err := svc.PruneRetention(ctx)
	if err != nil {
		t.Fatalf("PruneRetention inside skew buffer: %v", err)
	}
	if pruned != 0 {
		t.Fatalf("row within event_retention_ttl + max_clock_skew must not be pruned yet, pruned=%d", pruned)
	}

	curTime = now.Add(2*time.Hour + 61*time.Second)
	pruned, err = svc.PruneRetention(ctx)
	if err != nil {
		t.Fatalf("PruneRetention past skew buffer: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned row, got %d", pruned)
	}

	if _, err := svc.IngestEvent(ctx, oldEnv); !fault.HasCode(err, ErrorCodeEventTimestampSkew) {
		t.Fatalf("pruned dedupe_key replay must be rejected by clock skew window, got: %v", err)
	}

	freshEnv := &EventEnvelope{
		NodeID:             node.ID,
		EventKind:          "env.tick",
		DedupeKey:          "cascade-key",
		OccurredAt:         curTime,
		PayloadJSON:        json.RawMessage(`{"v":2}`),
		CapabilitiesSHA256: node.CapabilitiesSHA256,
	}
	_ = SignEventEnvelopeEd25519(priv, freshEnv)
	if _, err := svc.IngestEvent(ctx, freshEnv); err != nil {
		t.Fatalf("IngestEvent fresh: %v", err)
	}
	if err := store.DeleteNode(ctx, node.ID); err != nil {
		t.Fatalf("DeleteNode: %v", err)
	}
	remaining, err := store.CountEvents(ctx, node.ID)
	if err != nil {
		t.Fatalf("CountEvents: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("expected ON DELETE CASCADE to remove ambient_event_log rows, remaining=%d", remaining)
	}
}

func TestAmbientOperationCatalogAndConfigGolden(t *testing.T) {
	t.Parallel()
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	bad := Default()
	bad.LeaseMaxTTL = configkit.Duration(61 * time.Second)
	if err := bad.Validate(); err == nil {
		t.Fatal("expected LeaseMaxTTL > 60s to fail validation")
	}

	cat := Catalog()
	if cat.Group.Name != GroupName {
		t.Fatalf("group name = %q, want %q", cat.Group.Name, GroupName)
	}
	byID := make(map[string]operation.Descriptor, len(cat.Descriptors))
	for _, d := range cat.Descriptors {
		byID[d.ID] = d
	}

	wantOps := []struct {
		id              string
		exposure        operation.Exposure
		risk            operation.Risk
		commit          operation.CommitClass
		fresh           bool
		preview         bool
		confirm         operation.OwnerConfirmation
		sink            bool
		reachesNetwork  bool
		untrustedOutput bool
	}{
		{operationAmbientNodesList, operation.ExposureAgent, operation.RiskRead, operation.CommitNone, false, false, "", false, false, false},
		{operationAmbientNodesApprove, operation.ExposureOwner, operation.RiskTrustGrant, operation.CommitTransactional, true, true, operation.ConfirmPreviewUntilApply, false, false, false},
		{operationAmbientNodesRevoke, operation.ExposureOwner, operation.RiskChange, operation.CommitTransactional, false, false, "", false, false, false},
		{operationAmbientRulesUpsert, operation.ExposureOwner, operation.RiskChange, operation.CommitTransactional, false, true, operation.ConfirmPreviewUntilApply, false, false, false},
		{operationAmbientRulesList, operation.ExposureAgent, operation.RiskRead, operation.CommitNone, false, false, "", false, false, false},
		{operationAmbientActuate, operation.ExposureAgent, operation.RiskChange, operation.CommitExternal, false, true, operation.ConfirmRunDirectly, true, true, true},
		{operationAmbientActuateCritical, operation.ExposureAgent, operation.RiskDestructive, operation.CommitExternal, true, true, operation.ConfirmPreviewUntilApply, true, true, true},
	}

	if len(byID) != len(wantOps) {
		t.Fatalf("descriptor count = %d, want %d", len(byID), len(wantOps))
	}
	for _, w := range wantOps {
		d, ok := byID[w.id]
		if !ok {
			t.Fatalf("missing operation descriptor %q", w.id)
		}
		if d.Exposure != w.exposure || d.Risk != w.risk || d.Commit != w.commit ||
			d.FreshApproval != w.fresh || d.Preview != w.preview || d.Confirmation != w.confirm ||
			d.Sink != w.sink || d.ReachesNetwork != w.reachesNetwork || d.UntrustedOutput != w.untrustedOutput {
			t.Fatalf("descriptor %q mismatch: got %+v, want %+v", w.id, d, w)
		}
	}
}

func TestAmbientOperationsThroughRegistry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openAmbientTestDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	disp := &fakeDispatcher{
		reachable: map[string]bool{"reg-node": true, "reg-light": true, "reg-phone": true},
		now:       func() time.Time { return now },
	}
	mod, err := New(&ModuleDeps{
		Config:     Default(),
		DB:         db,
		Dispatcher: disp,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	reg := rig.Registry

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	node, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "reg-node",
		OwnerID:   principal.OwnerID,
		Name:      "Registry Node",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{{ID: "s1", EventKind: "temp.changed", OSPermissionGranted: true}},
			Actuators: []ActuatorDescriptor{
				{ID: "light", HazardClass: HazardReversibleEnv, OSPermissionGranted: true},
				{ID: "lock", HazardClass: HazardSecurityCritical, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	lightRegNode, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "reg-light",
		OwnerID:   principal.OwnerID,
		Name:      "Registry Light Node",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: NodeCapabilities{
			Actuators: []ActuatorDescriptor{
				{ID: "light", HazardClass: HazardReversibleEnv, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode light: %v", err)
	}
	phone, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "reg-phone",
		OwnerID:   principal.OwnerID,
		Name:      "Owner Phone",
		NodeClass: NodeClassMobile,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{{ID: "geo", EventKind: "geo.home", OSPermissionGranted: true}},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode phone: %v", err)
	}

	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		Class:       principal.ClassOwner,
		PrincipalID: principal.OwnerID,
	}

	mustJSON := func(v any) json.RawMessage {
		raw, mErr := json.Marshal(v)
		if mErr != nil {
			t.Fatalf("json.Marshal: %v", mErr)
		}
		return raw
	}

	approveInput := mustJSON(map[string]any{
		"node_id":             node.ID,
		"capabilities_sha256": node.CapabilitiesSHA256,
	})
	if _, err := reg.Invoke(ctx, operationAmbientNodesApprove, &operation.Call{
		Caller:         ownerCaller,
		Input:          approveInput,
		IdempotencyKey: "approve-reg-node",
	}); err != nil {
		t.Fatalf("Invoke ambient.nodes-approve: %v", err)
	}
	lightApproveInput := mustJSON(map[string]any{
		"node_id":             lightRegNode.ID,
		"capabilities_sha256": lightRegNode.CapabilitiesSHA256,
	})
	if _, err := reg.Invoke(ctx, operationAmbientNodesApprove, &operation.Call{
		Caller:         ownerCaller,
		Input:          lightApproveInput,
		IdempotencyKey: "approve-reg-light",
	}); err != nil {
		t.Fatalf("Invoke ambient.nodes-approve light: %v", err)
	}
	phoneApproveInput := mustJSON(map[string]any{
		"node_id":             phone.ID,
		"capabilities_sha256": phone.CapabilitiesSHA256,
	})
	if _, err := reg.Invoke(ctx, operationAmbientNodesApprove, &operation.Call{
		Caller:         ownerCaller,
		Input:          phoneApproveInput,
		IdempotencyKey: "approve-reg-phone",
	}); err != nil {
		t.Fatalf("Invoke ambient.nodes-approve phone: %v", err)
	}

	listRes, err := reg.Invoke(ctx, operationAmbientNodesList, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke ambient.nodes-list: %v", err)
	}
	var listObj struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listObj); err != nil || len(listObj.Rows) != 3 {
		t.Fatalf("expected OutputTable object with 3 rows, got %s (err=%v)", string(listRes.Data), err)
	}

	upsertInput := mustJSON(map[string]any{
		"name":        "Temp Rule",
		"event_kind":  "temp.changed",
		"action_kind": "noop",
	})
	if _, err := reg.Invoke(ctx, operationAmbientRulesUpsert, &operation.Call{
		Caller:         ownerCaller,
		Input:          upsertInput,
		IdempotencyKey: "upsert-rule-1",
	}); err != nil {
		t.Fatalf("Invoke ambient.rules-upsert: %v", err)
	}

	rulesRes, err := reg.Invoke(ctx, operationAmbientRulesList, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke ambient.rules-list: %v", err)
	}
	var rulesObj struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(rulesRes.Data, &rulesObj); err != nil || len(rulesObj.Rows) != 1 {
		t.Fatalf("expected OutputTable object with 1 rule row, got %s (err=%v)", string(rulesRes.Data), err)
	}

	p1, err := reg.Preview(ctx, operationAmbientActuate, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"node_id":"reg-node","actuator_id":"light","action":"set","params":{"brightness":10}}`),
	})
	if err != nil {
		t.Fatalf("Preview actuate 1: %v", err)
	}
	p2, err := reg.Preview(ctx, operationAmbientActuate, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"node_id":"reg-node","actuator_id":"light","action":"set","params":{"brightness":100}}`),
	})
	if err != nil {
		t.Fatalf("Preview actuate 2: %v", err)
	}
	if p1.Digest == p2.Digest {
		t.Fatal("preview digest must change when params change")
	}

	if _, err := reg.Invoke(ctx, operationAmbientActuate, &operation.Call{
		Caller:         ownerCaller,
		Input:          json.RawMessage(`{"node_id":"reg-light","actuator_id":"light","action":"turn_on"}`),
		EffectIntentID: "eff-reg-1",
	}); err != nil {
		t.Fatalf("Invoke ambient.actuate: %v", err)
	}

	critInput := mustJSON(map[string]any{
		"node_id":     "reg-node",
		"actuator_id": "lock",
		"action":      "unlock",
		"preconditions": []PreCondition{{
			Name:          "owner_home",
			SourceNodeID:  "reg-phone",
			ExpectedState: "home",
			ActualState:   "home",
			Verified:      true,
			VerifiedAt:    now,
		}},
	})
	if _, err := reg.Invoke(ctx, operationAmbientActuateCritical, &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			Class:       principal.ClassOwner,
			PrincipalID: principal.OwnerID,
			Direct:      true,
			Tainted:     true,
		},
		Input: critInput,
	}); !fault.HasCode(err, ErrorCodeTaintedRefused) {
		t.Fatalf("tainted call without host preview/confirmation approval must fail closed, got: %v", err)
	}

	if _, err := reg.Invoke(ctx, operationAmbientActuateCritical, &operation.Call{
		Caller:         ownerCaller,
		Input:          critInput,
		PreviewDigest:  "verified-preview-digest",
		EffectIntentID: "eff-crit-1",
	}); err != nil {
		t.Fatalf("Invoke ambient.actuate-critical with host approval: %v", err)
	}

	revokeInput := mustJSON(map[string]any{"node_id": node.ID})
	if _, err := reg.Invoke(ctx, operationAmbientNodesRevoke, &operation.Call{
		Caller:         ownerCaller,
		Input:          revokeInput,
		IdempotencyKey: "revoke-reg-node",
	}); err != nil {
		t.Fatalf("Invoke ambient.nodes-revoke: %v", err)
	}

	rec := NewReconciler(&reconcileStubDispatcher{
		res: &DispatchResult{IntentID: "int-1", Status: "failed", ExecutedAt: now},
	})
	ev, err := rec.Reconcile(ctx, &effect.Intent{
		ID:          "int-1",
		PreparedAt:  now.Add(-time.Second),
		RequestJSON: json.RawMessage(`{"node_id":"reg-node","actuator_id":"light"}`),
	})
	if err != nil || !ev.Definitive || ev.Succeeded {
		t.Fatalf("reconciler must report Definitive=true, Succeeded=false for failed status, got ev=%+v err=%v", ev, err)
	}
}

type reconcileStubDispatcher struct {
	res *DispatchResult
}

func (*reconcileStubDispatcher) IsReachable(context.Context, string) bool { return true }
func (*reconcileStubDispatcher) Dispatch(context.Context, *DispatchCommand) (*DispatchResult, error) {
	return &DispatchResult{Status: "executed"}, nil
}
func (d *reconcileStubDispatcher) QueryActuatorState(context.Context, string, string) (*DispatchResult, error) {
	return d.res, nil
}

func TestAmbientNodesListExposesActuatorsOnlineAndStatus(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	db := openAmbientTestDB(t)
	disp := &fakeDispatcher{
		reachable: map[string]bool{"node-active": true},
		now:       func() time.Time { return now },
	}
	mod, err := New(&ModuleDeps{
		Config:     Default(),
		DB:         db,
		Dispatcher: disp,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("ambient.New: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	reg := rig.Registry
	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		Channel:     "app",
		Class:       principal.ClassOwner,
		PrincipalID: principal.OwnerID,
		Direct:      true,
	}

	activePub, _, _ := ed25519.GenerateKey(rand.Reader)
	activeNode, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "node-active",
		OwnerID:   principal.OwnerID,
		Name:      "Living Room Hub",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(activePub),
		Capabilities: NodeCapabilities{
			Actuators: []ActuatorDescriptor{
				{
					ID:                  "living_light",
					HazardClass:         HazardReversibleEnv,
					OSPermissionGranted: true,
					ActionSchema:        json.RawMessage(`{"actions":["on","off","toggle"]}`),
				},
				{
					ID:                  "front_lock",
					HazardClass:         HazardSecurityCritical,
					OSPermissionGranted: true,
					ActionSchema:        json.RawMessage(`{"properties":{"action":{"enum":["lock","unlock"]}}}`),
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode active: %v", err)
	}
	if _, err := mod.Service().ApproveNode(ctx, principal.OwnerID, activeNode.ID, activeNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode: %v", err)
	}

	pendingPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "node-pending",
		OwnerID:   principal.OwnerID,
		Name:      "Pending Wearable",
		NodeClass: NodeClassWearable,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pendingPub),
	}); err != nil {
		t.Fatalf("RegisterNode pending: %v", err)
	}

	revokedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	revokedNode, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "node-revoked",
		OwnerID:   principal.OwnerID,
		Name:      "Old Sensor",
		NodeClass: NodeClassMobile,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(revokedPub),
	})
	if err != nil {
		t.Fatalf("RegisterNode revoked: %v", err)
	}
	if _, err := mod.Service().RevokeNode(ctx, principal.OwnerID, revokedNode.ID); err != nil {
		t.Fatalf("RevokeNode: %v", err)
	}

	res, err := reg.Invoke(ctx, operationAmbientNodesList, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("ambient.nodes-list: %v", err)
	}
	var out struct {
		Rows []struct {
			ID                  string   `json:"id"`
			Status              string   `json:"status"`
			Online              bool     `json:"online"`
			OSPermissionGranted bool     `json:"os_permission_granted"`
			HazardClasses       []string `json:"hazard_classes"`
			Actuators           []struct {
				ID                  string   `json:"id"`
				ActuatorID          string   `json:"actuator_id"`
				HazardClass         string   `json:"hazard_class"`
				OSPermissionGranted bool     `json:"os_permission_granted"`
				SupportedActions    []string `json:"supported_actions"`
			} `json:"actuators"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal nodes-list: %v", err)
	}
	if len(out.Rows) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(out.Rows))
	}
	byID := make(map[string]int, len(out.Rows))
	for i := range out.Rows {
		byID[out.Rows[i].ID] = i
	}
	activeRow := out.Rows[byID["node-active"]]
	if activeRow.Status != string(NodeStatusActive) || !activeRow.Online || !activeRow.OSPermissionGranted {
		t.Fatalf("unexpected active row state: %+v", activeRow)
	}
	if len(activeRow.Actuators) != 2 {
		t.Fatalf("expected 2 actuators, got %+v", activeRow.Actuators)
	}
	actByID := make(map[string][]string, len(activeRow.Actuators))
	for _, a := range activeRow.Actuators {
		actByID[a.ActuatorID] = a.SupportedActions
	}
	if len(actByID["living_light"]) != 3 || len(actByID["front_lock"]) != 2 {
		t.Fatalf("unexpected actuator actions: %+v", activeRow.Actuators)
	}
	if len(activeRow.HazardClasses) != 2 {
		t.Fatalf("expected 2 hazard classes, got %+v", activeRow.HazardClasses)
	}
	pendingRow := out.Rows[byID["node-pending"]]
	if pendingRow.Status != string(NodeStatusPending) || pendingRow.Online {
		t.Fatalf("pending node must be pending & offline: %+v", pendingRow)
	}
	revokedRow := out.Rows[byID["node-revoked"]]
	if revokedRow.Status != string(NodeStatusRevoked) || revokedRow.Online {
		t.Fatalf("revoked node must be revoked & offline: %+v", revokedRow)
	}
}

func TestAmbientRulesUpsertAndListSchemaContract(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	db := openAmbientTestDB(t)
	mod, err := New(&ModuleDeps{
		Config: Default(),
		DB:     db,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("ambient.New: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	reg := rig.Registry
	mustJSON := func(v any) json.RawMessage {
		raw, mErr := json.Marshal(v)
		if mErr != nil {
			t.Fatalf("json.Marshal: %v", mErr)
		}
		return raw
	}
	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		Channel:     "app",
		Class:       principal.ClassOwner,
		PrincipalID: principal.OwnerID,
		Direct:      true,
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := mod.Service().RegisterNode(ctx, &NodeRecord{
		ID:        "smart-hub",
		OwnerID:   principal.OwnerID,
		Name:      "Smart Hub",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: NodeCapabilities{
			Actuators: []ActuatorDescriptor{
				{ID: "living_light", HazardClass: HazardReversibleEnv, OSPermissionGranted: true},
				{ID: "front_lock", HazardClass: HazardSecurityCritical, OSPermissionGranted: true},
			},
		},
	}); err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}

	validInput := mustJSON(map[string]any{
		"name":             "Evening Lights",
		"event_kind":       "presence.arrive",
		"action_kind":      "direct_actuate",
		"node_filter":      map[string]any{"node_ids": []string{"phone-1"}},
		"action_config":    map[string]any{"target_node_id": "smart-hub", "actuator_id": "living_light", "action": "on"},
		"cooldown_seconds": 30,
		"enabled":          true,
	})
	if _, err := reg.Invoke(ctx, operationAmbientRulesUpsert, &operation.Call{
		Caller:         ownerCaller,
		Input:          validInput,
		IdempotencyKey: "rule-direct-actuate-ok",
		RequestDigest:  operation.Digest(validInput),
	}); err != nil {
		t.Fatalf("ambient.rules-upsert valid direct_actuate: %v", err)
	}

	rulesRes, err := reg.Invoke(ctx, operationAmbientRulesList, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("ambient.rules-list: %v", err)
	}
	var listed struct {
		Rows []struct {
			Name         string           `json:"name"`
			EventKind    string           `json:"event_kind"`
			ActionKind   string           `json:"action_kind"`
			TargetNodeID string           `json:"target_node_id"`
			ActuatorID   string           `json:"actuator_id"`
			Action       string           `json:"action"`
			NodeFilter   NodeFilter       `json:"node_filter"`
			ActionConfig RuleActionConfig `json:"action_config"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(rulesRes.Data, &listed); err != nil || len(listed.Rows) != 1 {
		t.Fatalf("unmarshal rules-list: err=%v rows=%d", err, len(listed.Rows))
	}
	r := listed.Rows[0]
	if r.EventKind != "presence.arrive" || r.TargetNodeID != "smart-hub" || r.ActuatorID != "living_light" || r.Action != "on" {
		t.Fatalf("unexpected listed rule: %+v", r)
	}
	if len(r.NodeFilter.NodeIDs) != 1 || r.NodeFilter.NodeIDs[0] != "phone-1" {
		t.Fatalf("unexpected node_filter: %+v", r.NodeFilter)
	}

	critInput := mustJSON(map[string]any{
		"name":          "Blocked Lock Rule",
		"event_kind":    "presence.arrive",
		"action_kind":   "direct_actuate",
		"action_config": map[string]any{"target_node_id": "smart-hub", "actuator_id": "front_lock", "action": "unlock"},
	})
	if _, err := reg.Invoke(ctx, operationAmbientRulesUpsert, &operation.Call{
		Caller:         ownerCaller,
		Input:          critInput,
		IdempotencyKey: "rule-direct-actuate-crit",
		RequestDigest:  operation.Digest(critInput),
	}); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("expected hazard_class_mismatch for critical direct_actuate rule, got %v", err)
	}
}

func TestSafetyInterlockEnforcesNodeAccessChoice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	db := openAmbientTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	disp := &fakeDispatcher{
		reachable: map[string]bool{"choice-lamp": true},
		now:       func() time.Time { return now },
	}
	svc, err := NewService(&ServiceDeps{
		Config:     Default(),
		Store:      store,
		Dispatcher: disp,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	revNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "choice-lamp",
		OwnerID:   principal.OwnerID,
		Name:      "Choice Lamp",
		AreaID:    "living",
		AreaName:  "Living Room",
		NodeClass: NodeClassSmartHome,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: pubB64,
		Capabilities: NodeCapabilities{
			Actuators: []ActuatorDescriptor{
				{ID: "lamp", HazardClass: HazardReversibleEnv, OSPermissionGranted: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, revNode.ID, revNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode: %v", err)
	}
	phoneNode, err := svc.RegisterNode(ctx, &NodeRecord{
		ID:        "choice-phone",
		OwnerID:   principal.OwnerID,
		Name:      "Owner Phone",
		NodeClass: NodeClassMobile,
		PubKeyAlg: PubKeyAlgEd25519,
		PubKeyB64: pubB64,
		Capabilities: NodeCapabilities{
			Sensors: []SensorDescriptor{{ID: "geo", EventKind: "geo.home", OSPermissionGranted: true}},
		},
	})
	if err != nil {
		t.Fatalf("RegisterNode phone: %v", err)
	}
	if _, err := svc.ApproveNode(ctx, principal.OwnerID, phoneNode.ID, phoneNode.CapabilitiesSHA256); err != nil {
		t.Fatalf("ApproveNode phone: %v", err)
	}

	mayLook := AccessChoiceMayLook
	if _, err := svc.UpdateNodeHomeChoice(ctx, principal.OwnerID, revNode.ID, &mayLook, nil, nil, nil); err != nil {
		t.Fatalf("UpdateNodeHomeChoice(may_look): %v", err)
	}
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     revNode.ID,
		ActuatorID: "lamp",
		Action:     "turn_on",
	}); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("may_look node must refuse actuation, got %v", err)
	}
	if _, err := svc.DirectActuateFromHomeRule(ctx, principal.OwnerID, revNode.ID, "lamp", "turn_on", nil, "idem_look"); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("may_look node must refuse DirectRule actuation, got %v", err)
	}

	asksMe := AccessChoiceAsksMe
	if _, err := svc.UpdateNodeHomeChoice(ctx, principal.OwnerID, revNode.ID, &asksMe, nil, nil, nil); err != nil {
		t.Fatalf("UpdateNodeHomeChoice(asks_me): %v", err)
	}
	if _, err := svc.DirectActuateFromHomeRule(ctx, principal.OwnerID, revNode.ID, "lamp", "turn_on", nil, "idem_asks_direct"); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("voluntary asks_me node must deny DirectRule actuation, got %v", err)
	}
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     revNode.ID,
		ActuatorID: "lamp",
		Action:     "turn_on",
		Critical:   false,
	}); !fault.HasCode(err, ErrorCodeHazardClassMismatch) {
		t.Fatalf("voluntary asks_me node must deny non-critical ambient.actuate, got %v", err)
	}
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:                principal.OwnerID,
		NodeID:                 revNode.ID,
		ActuatorID:             "lamp",
		Action:                 "turn_on",
		Critical:               true,
		FreshBiometricApproved: true,
		PreConditions:          []PreCondition{{Name: "owner_home", SourceNodeID: phoneNode.ID, ExpectedState: "home", ActualState: "home", Verified: true, VerifiedAt: now}},
		SessionID:              "ambient:owner",
		IdempotencyKey:         "idem_asks_crit",
	}); err != nil {
		t.Fatalf("voluntary asks_me node should allow verified critical actuation, got %v", err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE ambient_node SET status = 'active', access_choice = 'not_at_all' WHERE id = ?`, revNode.ID); err != nil {
		t.Fatalf("force active+not_at_all: %v", err)
	}
	if _, err := svc.Actuate(ctx, &ActuationRequest{
		OwnerID:    principal.OwnerID,
		NodeID:     revNode.ID,
		ActuatorID: "lamp",
		Action:     "turn_on",
	}); !fault.HasCode(err, ErrorCodeNodeInactive) {
		t.Fatalf("smart_home node with access_choice=not_at_all must be refused, got %v", err)
	}
}
