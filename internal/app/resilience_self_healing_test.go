package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/limitation"
	policyapproval "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubBroadcastChannels struct {
	registered map[string]bool
}

func (s stubBroadcastChannels) Registered(source string) bool {
	return s.registered[source]
}

type resilienceHealthChecker struct {
	sup *resilience.Supervisor
}

func (c resilienceHealthChecker) Check(_ context.Context) []health.Finding {
	snap := c.sup.Snapshot()
	if snap.Quarantined {
		return []health.Finding{{
			ID:        "plugin:" + snap.ID,
			Component: health.ComponentCapability + "/plugin",
			Scope:     health.ScopeDaemon,
			Code:      "dependency_quarantined",
			Status:    health.StatusDegraded,
			Severity:  health.SeverityWarning,
			Detail:    snap.QuarantineReason,
		}}
	}
	return []health.Finding{{
		ID:        "plugin:" + snap.ID,
		Component: health.ComponentCapability + "/plugin",
		Scope:     health.ScopeDaemon,
		Code:      "healthy",
		Status:    health.StatusUp,
		Severity:  health.SeverityInfo,
	}}
}

type healthyStubChecker struct{}

func (healthyStubChecker) Check(_ context.Context) []health.Finding {
	return []health.Finding{{
		ID:        "tool:unrelated",
		Component: health.ComponentCapability + "/unrelated",
		Scope:     health.ScopeDaemon,
		Code:      "healthy",
		Status:    health.StatusUp,
		Severity:  health.SeverityInfo,
	}}
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureLogHandler) Enabled(_ context.Context, _ slog.Level) bool { return true }

func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r.Clone())
	h.mu.Unlock()
	return nil
}

func (h *captureLogHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(_ string) slog.Handler      { return h }

func (h *captureLogHandler) warnCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for i := range h.records {
		if h.records[i].Level == slog.LevelWarn {
			n++
		}
	}
	return n
}

func (h *captureLogHandler) allWarnsHaveComponent(want string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := false
	for i := range h.records {
		if h.records[i].Level != slog.LevelWarn {
			continue
		}
		found = true
		matched := false
		h.records[i].Attrs(func(a slog.Attr) bool {
			if a.Key == "component" && a.Value.String() == want {
				matched = true
				return false
			}
			return true
		})
		if !matched {
			return false
		}
	}
	return found
}

func TestResilienceSelfHealingQuarantineAlertEscalationAndRecovery(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), broadcast.Schema(), limitation.Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))

	bcStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore: %v", err)
	}
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   map[string]string{"default": "telegram:owner"},
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: 10,
			MaxDigestBytes: 16384,
		},
		stubBroadcastChannels{registered: map[string]bool{"telegram": true}},
		bcStore,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("broadcast.NewBroadcaster: %v", err)
	}

	limStore, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	vault := secret.New()
	vault.Set("token", "vault-secret-token-77")
	limMod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  limStore,
		Config: limitation.Default(),
		Vault:  vault,
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("limitation.NewModule: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	recorder, err := telemetry.NewResilienceRecorder(mp)
	if err != nil {
		t.Fatalf("NewResilienceRecorder: %v", err)
	}
	logHandler := &captureLogHandler{}
	alerts := newResilienceAlertBridge(true, vault, recorder, slog.New(logHandler))
	alerts.set(broadcaster)
	escalation := &resilienceEscalationBridge{}
	escalation.set(limMod)

	dispatcher := resilience.NewTransitionDispatcher(t.Context(), alerts, escalation, 5*time.Second)

	cfg := resilience.DefaultCircuitConfig()
	cfg.FailureThreshold = 2
	cfg.MaxRestarts = 2
	cfg.CrashWindow = configkit.Duration(5 * time.Minute)
	cfg.QuarantineCooldown = configkit.Duration(10 * time.Minute)
	cfg.RestartInitial = configkit.Duration(time.Second)
	cfg.RestartMax = configkit.Duration(4 * time.Second)

	sup := resilience.NewSupervisor(
		resilience.DependencyPlugin,
		"demo",
		cfg,
		clock.Now,
		func(ev resilience.TransitionEvent) {
			recorder.RecordCircuitTransition(t.Context(), string(ev.Kind), string(ev.FromState), string(ev.ToState), ev.Quarantined)
			dispatcher.Dispatch(&ev)
		},
	)

	reg, err := health.NewRegistry(
		health.RegisteredCheck{ID: "plugin:demo", Checker: resilienceHealthChecker{sup: sup}},
		health.RegisteredCheck{ID: "tool:unrelated", Checker: healthyStubChecker{}},
	)
	if err != nil {
		t.Fatalf("health.NewRegistry: %v", err)
	}
	readiness := health.NewReadiness()
	readiness.SetStarted()
	readyHandler := health.ReadinessHandler(readiness, func(ctx context.Context) []health.Finding {
		return reg.Evaluate(ctx)
	}, "test", clock.Now)

	sup.RecordRestartAttempt("crash with Bearer vault-secret-token-77")
	clock.Advance(time.Second)
	sup.RecordRestartAttempt("crash with Bearer vault-secret-token-77")
	if _, err := sup.AllowRestart(); !fault.HasCode(err, resilience.ErrQuarantined) {
		t.Fatalf("AllowRestart = %v, want %s", err, resilience.ErrQuarantined)
	}

	if _, err := sup.AllowCall(); !fault.HasCode(err, resilience.ErrQuarantined) {
		t.Fatalf("blocked AllowCall = %v, want %s", err, resilience.ErrQuarantined)
	}

	rec := httptest.NewRecorder()
	readyHandler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("/readyz status = %d, want 200", rec.Code)
	}
	var body health.ProbeBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode /readyz: %v", err)
	}
	if body.Status != health.ProbeStatusReady || body.Code != health.ProbeCodeReadyDegraded {
		t.Fatalf("/readyz body = %+v, want ready/degraded", body)
	}

	findings := reg.Evaluate(t.Context())
	unrelatedHealthy := false
	for i := range findings {
		if findings[i].ID == "tool:unrelated" && findings[i].Status == health.StatusUp {
			unrelatedHealthy = true
		}
	}
	if !unrelatedHealthy {
		t.Fatalf("expected unrelated tool check to remain up; findings=%+v", findings)
	}

	clock.Advance(10 * time.Minute)
	probe, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("half-open AllowCall: %v", err)
	}
	probe.Complete(resilience.ProbeSuccess, "recovered")
	if snap := sup.Snapshot(); snap.State != resilience.CircuitClosed || snap.Quarantined {
		t.Fatalf("after recovery snap = %+v, want closed & not quarantined", snap)
	}

	dispatcher.Close()

	recAfter := httptest.NewRecorder()
	readyHandler.ServeHTTP(recAfter, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", http.NoBody))
	var bodyAfter health.ProbeBody
	if err := json.Unmarshal(recAfter.Body.Bytes(), &bodyAfter); err != nil {
		t.Fatalf("decode /readyz after recovery: %v", err)
	}
	if bodyAfter.Status != health.ProbeStatusReady || bodyAfter.Code != health.ProbeCodeReady {
		t.Fatalf("/readyz after recovery = %+v, want ready/ready", bodyAfter)
	}

	var count int
	var producer, idempotencyKey, priority, destAlias, contentJSON string
	var tainted int
	err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM broadcast_item`).Scan(&count)
	if err != nil {
		t.Fatalf("count broadcast_item: %v", err)
	}
	if count != 1 {
		t.Fatalf("broadcast_item count = %d, want 1", count)
	}
	err = db.QueryRowContext(t.Context(), `
		SELECT producer, idempotency_key, priority, destination_alias, content_json, tainted
		FROM broadcast_item LIMIT 1
	`).Scan(&producer, &idempotencyKey, &priority, &destAlias, &contentJSON, &tainted)
	if err != nil {
		t.Fatalf("select broadcast_item: %v", err)
	}
	if producer != resilienceAlertProducer ||
		idempotencyKey != "resilience:quarantine:plugin:demo:1" ||
		priority != broadcast.PriorityWarning ||
		destAlias != resilienceAlertDestination ||
		tainted != 0 {
		t.Fatalf("broadcast item = (%q, %q, %q, %q, tainted=%d)", producer, idempotencyKey, priority, destAlias, tainted)
	}
	if strings.Contains(contentJSON, "vault-secret-token-77") {
		t.Fatalf("broadcast payload leaked secret: %s", contentJSON)
	}
	var alertPayload struct {
		Type        string `json:"type"`
		Remediation string `json:"remediation"`
	}
	if err := json.Unmarshal([]byte(contentJSON), &alertPayload); err != nil {
		t.Fatalf("decode broadcast payload: %v", err)
	}
	if alertPayload.Type != "dependency_quarantined" || alertPayload.Remediation != resilienceAlertRemediation {
		t.Fatalf("alertPayload = %+v", alertPayload)
	}
	if got := quarantineAlertMetricCount(t, reader, "plugin", "sent"); got != 1 {
		t.Fatalf("resilience.quarantine.alerts.total (plugin, sent) = %d, want 1", got)
	}

	entries, err := limStore.List(t.Context(), &limitation.ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("limitation.List: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("limitation entries = %d, want 1", len(entries))
	}
	entry := entries[0]
	if entry.Status != limitation.StatusOpen ||
		entry.Severity != limitation.SeverityHigh ||
		entry.Category != limitation.CategoryToolFailure ||
		entry.CapabilityGroup != "runtime" ||
		entry.SignalKind != limitation.SignalToolError {
		t.Fatalf("limitation entry = %+v", entry)
	}
	if strings.Contains(entry.Summary, "vault-secret-token-77") {
		t.Fatalf("limitation summary leaked secret: %q", entry.Summary)
	}
}

func quarantineAlertMetricCount(t *testing.T, reader *sdkmetric.ManualReader, kind, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricResilienceQuarantineAlertsTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for i := range sum.DataPoints {
				dp := &sum.DataPoints[i]
				kVal, _ := dp.Attributes.Value(attribute.Key(telemetry.AttrResilienceDependencyKind))
				oVal, _ := dp.Attributes.Value(attribute.Key(telemetry.AttrResilienceAlertOutcome))
				if kVal.AsString() == kind && oVal.AsString() == outcome {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestResilienceAlertBridgeSkipsCleanlyWhenDisabledOrMissingDefault(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	recorder, err := telemetry.NewResilienceRecorder(mp)
	if err != nil {
		t.Fatalf("NewResilienceRecorder: %v", err)
	}
	logHandler := &captureLogHandler{}
	bridge := newResilienceAlertBridge(true, nil, recorder, slog.New(logHandler))

	ev := &resilience.TransitionEvent{
		Kind:              resilience.DependencyMCP,
		ID:                "docs",
		Quarantined:       true,
		QuarantineEntered: true,
		QuarantineEpoch:   1,
		Reason:            "crash_loop",
		Timestamp:         time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
	}
	bridge.NotifyQuarantine(t.Context(), ev)
	if logHandler.warnCount() != 1 {
		t.Fatalf("unbound warnCount = %d, want 1", logHandler.warnCount())
	}
	if !logHandler.allWarnsHaveComponent("resilience") {
		t.Fatal("expected quarantine skip warning to include component=resilience")
	}

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), broadcast.Schema(), limitation.Schema())
	bcStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore: %v", err)
	}
	broadcasterNoDefault, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   map[string]string{"ops": "telegram:ops"},
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: 10,
			MaxDigestBytes: 16384,
		},
		stubBroadcastChannels{registered: map[string]bool{"telegram": true}},
		bcStore,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("broadcast.NewBroadcaster: %v", err)
	}
	bridge.set(broadcasterNoDefault)
	bridge.NotifyQuarantine(t.Context(), ev)
	if logHandler.warnCount() != 2 {
		t.Fatalf("missing-default warnCount = %d, want 2", logHandler.warnCount())
	}

	broadcasterWithDefault, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   map[string]string{"default": "telegram:owner"},
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: 10,
			MaxDigestBytes: 16384,
		},
		stubBroadcastChannels{registered: map[string]bool{"telegram": true}},
		bcStore,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("broadcast.NewBroadcaster(default): %v", err)
	}
	disabledBridge := newResilienceAlertBridge(false, nil, recorder, slog.New(logHandler))
	disabledBridge.set(broadcasterWithDefault)
	clock := durabletest.NewManualClock(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	limStore, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	limMod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  limStore,
		Config: limitation.Default(),
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("limitation.NewModule: %v", err)
	}
	escalation := &resilienceEscalationBridge{}
	escalation.set(limMod)
	dispatcher := resilience.NewTransitionDispatcher(t.Context(), disabledBridge, escalation, 5*time.Second)
	dispatcher.Dispatch(ev)
	dispatcher.Close()

	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM broadcast_item`).Scan(&count); err != nil {
		t.Fatalf("count broadcast_item: %v", err)
	}
	if count != 0 {
		t.Fatalf("broadcast_item count = %d, want 0", count)
	}
	if got := quarantineAlertMetricCount(t, reader, "mcp", "skipped"); got != 3 {
		t.Fatalf("resilience.quarantine.alerts.total (mcp, skipped) = %d, want 3", got)
	}
	entries, err := limStore.List(t.Context(), &limitation.ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("limStore.List: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("limitation entries when alerts disabled = %d, want 1", len(entries))
	}
}

func TestResilienceSelfHealingPreservesTaintAndApprovalInvariants(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, limitation.Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	limStore, err := limitation.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	limMod, err := limitation.NewModule(&limitation.ModuleDeps{
		Store:  limStore,
		Config: limitation.Default(),
		Now:    clock.Now,
	})
	if err != nil {
		t.Fatalf("limitation.NewModule: %v", err)
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		Clock: clock,
		Observer: func(ctx context.Context, o toolbroker.Observation) {
			limMod.ObserveTool(ctx, &o)
		},
		Retry: toolbroker.RetryConfig{
			Enabled:     true,
			MaxAttempts: 2,
			InitialWait: 10 * time.Millisecond,
			MaxWait:     20 * time.Millisecond,
			Multiplier:  2.0,
			Jitter:      0.0,
			MinBudget:   5 * time.Millisecond,
		},
		Sleep: func(ctx context.Context, d time.Duration) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			clock.Advance(d)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	validator := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }

	var readCalls atomic.Int32
	readDef := tools.Definition{
		Name:      "web_fetch",
		Version:   "v1",
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: validator,
	}
	readRule := toolbroker.DefaultRule(&readDef)
	if err := broker.RegisterTool(&readDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ policyapproval.Constraints) (toolbroker.ToolResult, error) {
		if readCalls.Add(1) == 1 {
			return toolbroker.ToolResult{
				Class:           toolbroker.ResultExecutionFailed,
				Output:          json.RawMessage(`{"status_code":503}`),
				TransientStatus: 503,
			}, nil
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &readRule); err != nil {
		t.Fatalf("RegisterTool web_fetch: %v", err)
	}

	res, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-1",
		ToolName:       "web_fetch",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          policyapproval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
		Tainted:        true,
		TaintSource:    "web_fetch",
	})
	if err != nil || res.Class != toolbroker.ResultOK || readCalls.Load() != 2 {
		t.Fatalf("idempotent retry = (res=%+v, calls=%d, err=%v), want ResultOK after 2 calls", res, readCalls.Load(), err)
	}

	exhaustDef := tools.Definition{
		Name:      "web_search",
		Version:   "v1",
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: validator,
	}
	exhaustRule := toolbroker.DefaultRule(&exhaustDef)
	if err := broker.RegisterTool(&exhaustDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ policyapproval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{
			Class:           toolbroker.ResultExecutionFailed,
			Output:          json.RawMessage(`{"status_code":429}`),
			TransientStatus: 429,
		}, nil
	}, &exhaustRule); err != nil {
		t.Fatalf("RegisterTool web_search: %v", err)
	}

	resExhaust, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-2",
		ToolName:       "web_search",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          policyapproval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{}`),
		SessionID:      "sess-1",
		TurnID:         "turn-1",
	})
	if err != nil || resExhaust.Class != toolbroker.ResultExecutionFailed {
		t.Fatalf("exhausted Execute = (%+v, %v), want ResultExecutionFailed", resExhaust, err)
	}

	var mutatingCalls atomic.Int32
	mutDef := tools.Definition{
		Name:      "exec",
		Version:   "v1",
		Schema:    json.RawMessage(`{"type":"object"}`),
		Validator: validator,
	}
	mutRule := toolbroker.DefaultRule(&mutDef)
	mutRule.RequiresApproval = true
	if err := broker.RegisterTool(&mutDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ policyapproval.Constraints) (toolbroker.ToolResult, error) {
		mutatingCalls.Add(1)
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ran":true}`)}, nil
	}, &mutRule); err != nil {
		t.Fatalf("RegisterTool exec: %v", err)
	}

	mutRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-3",
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Trust:          policyapproval.TrustUntrustedExternal,
		Arguments:      json.RawMessage(`{}`),
		Tainted:        true,
		TaintSource:    "external_message",
	})
	if (err == nil && mutRes.Class == toolbroker.ResultOK) || mutatingCalls.Load() != 0 {
		t.Fatalf("tainted mutating Execute = (res=%+v, calls=%d, err=%v), want blocked with 0 calls", mutRes, mutatingCalls.Load(), err)
	}

	entries, err := limStore.List(t.Context(), &limitation.ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("limStore.List: %v", err)
	}
	foundRetryHigh := false
	for i := range entries {
		if entries[i].SubjectKey == "web_search:execution_failed:retries_exhausted" &&
			entries[i].Severity == limitation.SeverityHigh &&
			entries[i].Status == limitation.StatusOpen {
			foundRetryHigh = true
		}
	}
	if !foundRetryHigh {
		t.Fatalf("expected high-severity retry exhaustion entry; got %+v", entries)
	}
}
