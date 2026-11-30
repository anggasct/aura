package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

const hotReloadConnectorManifest = `api_version: aura.plugin/v1
id: probeconn
version: 1.0.0
name: Probe Connector
description: Connector for hot reload tests.
capabilities: []
tools:
  - name: probe
    description: Probe endpoint.
    tier: read
egress: [api.example.invalid]
secrets: []
auth:
  kind: none
backend:
  kind: connector
  command: ./bin/connector
  args: []
`

const hotReloadMCPManifest = `api_version: aura.plugin/v1
id: weather-mcp
version: 1.0.0
name: Weather MCP
description: MCP plugin for hot reload tests.
capabilities: [network]
tools:
  - name: forecast
    description: Get forecast.
    tier: read
egress: [api.weather.example]
secrets: []
auth:
  kind: none
backend:
  kind: mcp
  transport: streamable_http
  url: https://api.weather.example/mcp
`

type fakeMCPRuntime struct {
	mu        sync.Mutex
	upserts   []string
	removes   []string
	active    map[string]RuntimeStatus
	upsertErr error
	onUpsert  chan string
}

func (f *fakeMCPRuntime) UpsertPlugin(_ context.Context, active *Active, _ time.Duration) error {
	f.mu.Lock()
	if f.active == nil {
		f.active = make(map[string]RuntimeStatus)
	}
	f.upserts = append(f.upserts, active.ID)
	onUpsert := f.onUpsert
	if f.upsertErr != nil {
		f.active[active.ID] = RuntimeStatus{ID: active.ID, Running: false, Backend: ErrBackendUnavailable}
		err := f.upsertErr
		f.mu.Unlock()
		return err
	}
	f.active[active.ID] = RuntimeStatus{ID: active.ID, Running: true}
	f.mu.Unlock()
	if onUpsert != nil {
		select {
		case onUpsert <- active.ID:
		default:
		}
	}
	return nil
}

func (f *fakeMCPRuntime) RemovePlugin(_ context.Context, id string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removes = append(f.removes, id)
	delete(f.active, id)
	return nil
}

func (f *fakeMCPRuntime) PluginStatuses() []RuntimeStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]RuntimeStatus, 0, len(f.active))
	for id := range f.active {
		out = append(out, f.active[id])
	}
	return out
}

func TestHotReloadConfigValidation(t *testing.T) {
	def := EffectiveHotReload(nil)
	if !def.Enabled || time.Duration(def.PollInterval) != DefaultHotReloadPollInterval || time.Duration(def.DrainGrace) != DefaultHotReloadDrainGrace {
		t.Fatalf("EffectiveHotReload(nil) = %+v", def)
	}

	validCases := []HotReloadConfig{
		{Enabled: true, PollInterval: configkit.Duration(MinHotReloadPollInterval), DrainGrace: configkit.Duration(MinHotReloadDrainGrace)},
		{Enabled: true, PollInterval: configkit.Duration(MaxHotReloadPollInterval), DrainGrace: configkit.Duration(MaxHotReloadDrainGrace)},
		{Enabled: false, PollInterval: configkit.Duration(time.Millisecond), DrainGrace: configkit.Duration(time.Millisecond)},
	}
	for _, tc := range validCases {
		if err := tc.Validate(); err != nil {
			t.Fatalf("Validate(%+v) = %v, want nil", tc, err)
		}
	}

	invalidCases := []HotReloadConfig{
		{Enabled: true, PollInterval: configkit.Duration(100 * time.Millisecond), DrainGrace: configkit.Duration(5 * time.Second)},
		{Enabled: true, PollInterval: configkit.Duration(2 * time.Minute), DrainGrace: configkit.Duration(5 * time.Second)},
		{Enabled: true, PollInterval: configkit.Duration(2 * time.Second), DrainGrace: configkit.Duration(100 * time.Millisecond)},
		{Enabled: true, PollInterval: configkit.Duration(2 * time.Second), DrainGrace: configkit.Duration(5 * time.Minute)},
	}
	for _, tc := range invalidCases {
		if err := tc.Validate(); !fault.HasCode(err, configkit.ErrorCodeInvalid) {
			t.Fatalf("Validate(%+v) = %v, want %s", tc, err, configkit.ErrorCodeInvalid)
		}
	}
}

func TestPluginReconcilerLifecycleAndTamperDetection(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	dataRoot := t.TempDir()
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	passthroughValidator := func(json.RawMessage, int64) func(json.RawMessage) (json.RawMessage, error) {
		return func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	}
	fakeMCP := &fakeMCPRuntime{}

	mod, err := New(ctx, &ModuleDeps{
		DB:        db,
		DataRoot:  dataRoot,
		Broker:    broker,
		Validator: passthroughValidator,
		Logger:    slog.New(slog.DiscardHandler),
		Starter:   &probeConnectorStarter{targetURL: "https://api.example.invalid"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close(context.Background()) }()

	reconciler := mod.NewReconciler(fakeMCP, nil)
	if err := reconciler.SeedApplied(ctx); err != nil {
		t.Fatalf("SeedApplied: %v", err)
	}

	regCheck, ok, err := mod.HealthCheck(fakeMCP.PluginStatuses, time.Second)
	if err != nil || !ok {
		t.Fatalf("HealthCheck on hot-reload enabled empty module = (%v, %v), want (true, nil)", ok, err)
	}
	if findings := regCheck.Checker.Check(ctx); len(findings) != 1 || findings[0].Status != health.StatusUp {
		t.Fatalf("initial health = %+v, want up", findings)
	}

	bundleDir := writeConnectorBundle(t, hotReloadConnectorManifest, 0o700)
	installedConn, err := mod.Service().Install(ctx, bundleDir)
	if err != nil {
		t.Fatalf("Install connector: %v", err)
	}
	sum, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile after install: %v", err)
	}
	if len(sum.Active) != 0 || len(broker.Definitions()) != 0 {
		t.Fatalf("quarantined plugin became active: sum=%+v tools=%d", sum, len(broker.Definitions()))
	}

	if _, err := mod.Service().Approve(ctx, installedConn.ID, installedConn.Digest[:16]); err != nil {
		t.Fatalf("Approve connector: %v", err)
	}
	sum, err = reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile after approve: %v", err)
	}
	if !slices.Contains(sum.Reloaded, "probeconn") || !slices.Contains(sum.Active, "probeconn") {
		t.Fatalf("after approve sum = %+v", sum)
	}
	if !hasTool(broker, "plugin_probeconn_probe") {
		t.Fatalf("expected plugin_probeconn_probe to be registered in broker")
	}

	idle, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("idle Reconcile: %v", err)
	}
	if len(idle.Reloaded) != 0 {
		t.Fatalf("idle Reconcile reloaded %v, want empty", idle.Reloaded)
	}

	binPath := filepath.Join(dataRoot, "plugins", "probeconn", "1.0.0", "bin", "connector")
	origBin, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho tampered\n"), 0o700); err != nil {
		t.Fatalf("tamper installed binary: %v", err)
	}
	tampered, err := reconciler.ReconcileAll(ctx)
	if err != nil {
		t.Fatalf("ReconcileAll after tamper: %v", err)
	}
	if hasTool(broker, "plugin_probeconn_probe") {
		t.Fatalf("tampered plugin tool remained in broker")
	}
	if len(tampered.Held) != 1 || tampered.Held[0].ID != "probeconn" || tampered.Held[0].Code != ErrTampered {
		t.Fatalf("tampered.Held = %+v, want probeconn/%s", tampered.Held, ErrTampered)
	}
	if findings := regCheck.Checker.Check(ctx); !hasFindingStatus(findings, health.StatusDown) {
		t.Fatalf("health after tamper = %+v, want down", findings)
	}

	if err := os.WriteFile(binPath, origBin, 0o700); err != nil {
		t.Fatalf("restore installed binary: %v", err)
	}
	restored, err := reconciler.ReconcileAll(ctx)
	if err != nil {
		t.Fatalf("ReconcileAll after restore: %v", err)
	}
	if len(restored.Held) != 0 || !slices.Contains(restored.Active, "probeconn") {
		t.Fatalf("restored = %+v", restored)
	}
	if !hasTool(broker, "plugin_probeconn_probe") {
		t.Fatalf("restored plugin tool missing from broker")
	}
	if findings := regCheck.Checker.Check(ctx); len(findings) != 1 || findings[0].Status != health.StatusUp {
		t.Fatalf("health after restore = %+v, want up", findings)
	}

	if err := mod.Service().Disable(ctx, "probeconn"); err != nil {
		t.Fatalf("Disable connector: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile after disable: %v", err)
	}
	if hasTool(broker, "plugin_probeconn_probe") {
		t.Fatalf("disabled plugin tool remained in broker")
	}

	if _, err := mod.Service().Remove(ctx, "probeconn", false); err != nil {
		t.Fatalf("Remove connector: %v", err)
	}
	removed, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile after remove: %v", err)
	}
	if len(removed.Active) != 0 || len(removed.Held) != 0 {
		t.Fatalf("after remove = %+v", removed)
	}

	mcpDir := t.TempDir()
	writeFile(t, filepath.Join(mcpDir, ManifestFile), hotReloadMCPManifest, 0o600)
	installedMCP, err := mod.Service().Install(ctx, mcpDir)
	if err != nil {
		t.Fatalf("Install mcp: %v", err)
	}
	if _, err := mod.Service().Approve(ctx, installedMCP.ID, installedMCP.Digest[:16]); err != nil {
		t.Fatalf("Approve mcp: %v", err)
	}
	mcpSum, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile after mcp approve: %v", err)
	}
	if !slices.Contains(mcpSum.Active, "weather-mcp") || !slices.Contains(fakeMCP.upserts, "weather-mcp") {
		t.Fatalf("mcp approve sum=%+v upserts=%v", mcpSum, fakeMCP.upserts)
	}
	if err := mod.Service().Disable(ctx, "weather-mcp"); err != nil {
		t.Fatalf("Disable mcp: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile after mcp disable: %v", err)
	}
	if !slices.Contains(fakeMCP.removes, "weather-mcp") {
		t.Fatalf("mcp disable removes=%v, want weather-mcp", fakeMCP.removes)
	}
}

func hasTool(broker *toolbroker.Broker, name string) bool {
	defs := broker.Definitions()
	for i := range defs {
		if defs[i].Name == name {
			return true
		}
	}
	return false
}

func hasFindingStatus(findings []health.Finding, want health.Status) bool {
	for i := range findings {
		if findings[i].Status == want {
			return true
		}
	}
	return false
}

func TestOperationsOnMutatePostUnlockAndReloadOp(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, Schema())
	dataRoot := t.TempDir()

	mod, err := New(ctx, &ModuleDeps{
		DB:       db,
		DataRoot: dataRoot,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close(context.Background()) }()

	mcpDir := t.TempDir()
	writeFile(t, filepath.Join(mcpDir, ManifestFile), hotReloadMCPManifest, 0o600)
	installed, err := mod.Service().Install(ctx, mcpDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}

	var mutatedIDs []string
	var lockFreeDuringMutate bool
	mutateErr := errors.New("reload transient error")

	ops, err := NewOperations(&OperationDeps{
		Service: mod.Service(),
		OnMutate: func(cbCtx context.Context, pluginID string) error {
			mutatedIDs = append(mutatedIDs, pluginID)
			unlock, lockErr := mod.Service().acquireLock(cbCtx)
			if lockErr == nil {
				lockFreeDuringMutate = true
				unlock()
			}
			return mutateErr
		},
		OnReload: func(_ context.Context) (ReconcileSummary, error) {
			return ReconcileSummary{
				Reloaded: []string{"weather-mcp"},
				Active:   []string{"weather-mcp"},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	call := func(input, key string) *operation.Call {
		return &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceCLI,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
			},
			Input:          json.RawMessage(input),
			IdempotencyKey: key,
		}
	}

	approveInput, err := json.Marshal(map[string]string{
		"id":     "weather-mcp",
		"digest": installed.Digest[:MinDigestPrefix],
	})
	if err != nil {
		t.Fatalf("marshal approve input: %v", err)
	}
	outcome := rig.Execute(ctx, operationtest.RequestFor("aura_plugin_approve", approveInput, "agent:approve-1"))
	if outcome.Err != nil || outcome.Class != toolbroker.ResultOK {
		t.Fatalf("approve with failing OnMutate should still succeed, got: %+v", outcome)
	}
	if !lockFreeDuringMutate {
		t.Fatalf("plugin lock was still held while OnMutate ran during approve")
	}
	if !slices.Equal(mutatedIDs, []string{"weather-mcp"}) {
		t.Fatalf("mutatedIDs after approve = %v, want [weather-mcp]", mutatedIDs)
	}
	if !strings.Contains(outcome.Output, inProcessReloadErr) {
		t.Fatalf("approve output = %s, want notice %q", outcome.Output, inProcessReloadErr)
	}

	lockFreeDuringMutate = false
	disableRes, err := rig.Registry.Invoke(ctx, operationDisable, call(`{"id":"weather-mcp"}`, "cli:disable-1"))
	if err != nil {
		t.Fatalf("disable with failing OnMutate should still succeed, got: %v", err)
	}
	if !lockFreeDuringMutate {
		t.Fatalf("plugin lock was still held while OnMutate ran during disable")
	}
	if !slices.Equal(mutatedIDs, []string{"weather-mcp", "weather-mcp"}) {
		t.Fatalf("mutatedIDs after disable = %v, want [weather-mcp weather-mcp]", mutatedIDs)
	}
	if !strings.Contains(string(disableRes.Data), inProcessReloadErr) {
		t.Fatalf("disable output = %s, want notice %q", disableRes.Data, inProcessReloadErr)
	}

	reloadRes, err := rig.Registry.Invoke(ctx, operationReload, call(`{}`, "cli:reload-1"))
	if err != nil {
		t.Fatalf("reload with OnReload: %v", err)
	}
	var reloadBody struct {
		Reloaded []string `json:"reloaded"`
		Active   []string `json:"active"`
		Notice   string   `json:"notice"`
	}
	if err := json.Unmarshal(reloadRes.Data, &reloadBody); err != nil {
		t.Fatalf("unmarshal reload result: %v", err)
	}
	if !slices.Equal(reloadBody.Reloaded, []string{"weather-mcp"}) || reloadBody.Notice != "reconciled" {
		t.Fatalf("in-process reloadBody = %+v", reloadBody)
	}

	cliOps, err := NewOperations(&OperationDeps{Service: mod.Service()})
	if err != nil {
		t.Fatalf("NewOperations CLI: %v", err)
	}
	cliRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       operationtest.OpenDatabase(t, Schema()),
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return cliOps.Bindings() },
	})
	cliRes, err := cliRig.Registry.Invoke(ctx, operationReload, call(`{}`, "cli:reload-2"))
	if err != nil {
		t.Fatalf("standalone CLI reload: %v", err)
	}
	if !strings.Contains(string(cliRes.Data), cliReloadNotice) {
		t.Fatalf("standalone CLI reload = %s, want %q", cliRes.Data, cliReloadNotice)
	}
}

func TestPluginReconcilerFailedStartDisableClearsHealthAndTransientSelfHeals(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	dataRoot := t.TempDir()
	fakeMCP := &fakeMCPRuntime{upsertErr: errors.New("upstream unavailable")}

	mod, err := New(ctx, &ModuleDeps{
		DB:       db,
		DataRoot: dataRoot,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = mod.Close(context.Background()) }()

	reconciler := mod.NewReconciler(fakeMCP, nil)
	if err := reconciler.SeedApplied(ctx); err != nil {
		t.Fatalf("SeedApplied: %v", err)
	}
	regCheck, ok, err := mod.HealthCheck(fakeMCP.PluginStatuses, time.Second)
	if err != nil || !ok {
		t.Fatalf("HealthCheck = (%v, %v), want (true, nil)", ok, err)
	}

	mcpDir := t.TempDir()
	writeFile(t, filepath.Join(mcpDir, ManifestFile), hotReloadMCPManifest, 0o600)
	installed, err := mod.Service().Install(ctx, mcpDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := mod.Service().Approve(ctx, installed.ID, installed.Digest[:MinDigestPrefix]); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	sum, err := reconciler.Reconcile(ctx)
	if err == nil {
		t.Fatalf("Reconcile with failing UpsertPlugin = nil, want error")
	}
	if len(sum.Held) != 1 || sum.Held[0].ID != "weather-mcp" || sum.Held[0].Code != ErrBackendUnavailable {
		t.Fatalf("sum.Held = %+v, want weather-mcp/%s", sum.Held, ErrBackendUnavailable)
	}
	if !slices.Contains(fakeMCP.removes, "weather-mcp") {
		t.Fatalf("failed UpsertPlugin did not clean up manager entry; removes=%v", fakeMCP.removes)
	}
	if findings := regCheck.Checker.Check(ctx); !hasFindingStatus(findings, health.StatusDegraded) {
		t.Fatalf("health after failed start = %+v, want degraded", findings)
	}

	if err := mod.Service().Disable(ctx, "weather-mcp"); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile after disable: %v", err)
	}
	if findings := regCheck.Checker.Check(ctx); len(findings) != 1 || findings[0].Status != health.StatusUp {
		t.Fatalf("health after disable = %+v, want up", findings)
	}

	if _, err := mod.Service().Approve(ctx, installed.ID, installed.Digest[:MinDigestPrefix]); err != nil {
		t.Fatalf("re-Approve: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx); err == nil {
		t.Fatalf("first Reconcile on transient error = nil, want error")
	}

	fakeMCP.mu.Lock()
	fakeMCP.upsertErr = nil
	fakeMCP.mu.Unlock()

	healed, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("second Reconcile after transient error cleared: %v", err)
	}
	if !slices.Contains(healed.Active, "weather-mcp") || len(healed.Held) != 0 {
		t.Fatalf("healed = %+v, want active weather-mcp and no held", healed)
	}
	if findings := regCheck.Checker.Check(ctx); len(findings) != 1 || findings[0].Status != health.StatusUp {
		t.Fatalf("health after self-heal = %+v, want up", findings)
	}
}

func TestPluginReloadWithoutLiveReconcilerAndDisabledNotice(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, Schema())
	dataRoot := t.TempDir()

	modCLI, err := New(ctx, &ModuleDeps{
		Config:   &Config{HotReload: &HotReloadConfig{Enabled: true}},
		DB:       db,
		DataRoot: dataRoot,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New modCLI: %v", err)
	}
	reloadRes, err := modCLI.operations.reload(ctx, &operation.Call{})
	if err != nil {
		t.Fatalf("reload without reconciler: %v", err)
	}
	var reloadBody struct {
		Notice string `json:"notice"`
	}
	if err := json.Unmarshal(reloadRes.Data, &reloadBody); err != nil {
		t.Fatalf("Unmarshal reload: %v", err)
	}
	if reloadBody.Notice != cliReloadNotice {
		t.Fatalf("reload notice = %q, want %q", reloadBody.Notice, cliReloadNotice)
	}

	modDisabled, err := New(ctx, &ModuleDeps{
		Config:   &Config{HotReload: &HotReloadConfig{Enabled: false}},
		DB:       db,
		DataRoot: dataRoot,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New modDisabled: %v", err)
	}
	srcDir := filepath.Join(t.TempDir(), "bundle-disabled")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ManifestFile), []byte(hotReloadMCPManifest), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	installed, err := modDisabled.Service().Install(ctx, srcDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return modDisabled.Bindings() },
	})
	approveArgs, err := json.Marshal(map[string]string{"id": installed.ID, "digest": installed.Digest[:MinDigestPrefix]})
	if err != nil {
		t.Fatalf("Marshal approve: %v", err)
	}
	got := rig.Execute(ctx, operationtest.RequestFor("aura_plugin_approve", approveArgs, "approve-disabled"))
	if got.Class != toolbroker.ResultOK {
		t.Fatalf("approve failed: %+v", got)
	}
	var approveBody struct {
		Notice string `json:"notice"`
	}
	if err := json.Unmarshal([]byte(got.Output), &approveBody); err != nil {
		t.Fatalf("Unmarshal approve: %v", err)
	}
	if approveBody.Notice != nextStartNotice {
		t.Fatalf("disabled approve notice = %q, want %q", approveBody.Notice, nextStartNotice)
	}
}

type panicAuditRecorder struct{}

func (panicAuditRecorder) Record(context.Context, string, string, string) error {
	panic("boom")
}

func TestPluginApproveReleasesLockOnCommitPanic(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, Schema())
	dataRoot := t.TempDir()
	mod, err := New(ctx, &ModuleDeps{
		DB:       db,
		DataRoot: dataRoot,
		Audit:    panicAuditRecorder{},
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srcDir := filepath.Join(t.TempDir(), "bundle-panic")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ManifestFile), []byte(hotReloadMCPManifest), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	installed, err := mod.Service().Install(ctx, srcDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	approveArgs, err := json.Marshal(map[string]string{"id": installed.ID, "digest": installed.Digest[:MinDigestPrefix]})
	if err != nil {
		t.Fatalf("Marshal approve: %v", err)
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_ = rig.Execute(ctx, operationtest.RequestFor("aura_plugin_approve", approveArgs, "approve-panic"))
	}()
	if !panicked {
		t.Fatal("expected panic from audit recorder inside call.Commit")
	}
	unlock, err := mod.Service().acquireLock(ctx)
	if err != nil {
		t.Fatalf("lock remained held after panic: %v", err)
	}
	unlock()
}

const hotReloadOAuthMCPManifest = `api_version: aura.plugin/v1
id: oauth-mcp
version: 1.0.0
name: OAuth MCP
description: OAuth MCP plugin for hot reload tests.
capabilities: [network]
tools:
  - name: status
    description: Get status.
    tier: read
egress: [api.oauth.example, auth.oauth.example]
secrets:
  - name: client_id
    ref: env://OAUTH_MCP_CLIENT_ID
auth:
  kind: oauth2
  authorize_url: https://auth.oauth.example/authorize
  token_url: https://auth.oauth.example/token
  scopes: [read]
  redirect_uri: http://127.0.0.1:8765/callback
  client_id_secret: client_id
backend:
  kind: mcp
  transport: streamable_http
  url: https://api.oauth.example/mcp
`

func TestPluginReconcilerOAuthTokenDeltaAndRunLoop(t *testing.T) {
	t.Setenv("OAUTH_MCP_CLIENT_ID", "test-client-id")
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	dataRoot := t.TempDir()

	mod, err := New(ctx, &ModuleDeps{
		Config: &Config{HotReload: &HotReloadConfig{
			Enabled:      true,
			PollInterval: configkit.Duration(time.Hour),
			DrainGrace:   configkit.Duration(50 * time.Millisecond),
		}},
		DB:       db,
		DataRoot: dataRoot,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	upsertCh := make(chan string, 4)
	fakeMCP := &fakeMCPRuntime{onUpsert: upsertCh}
	reconciler := mod.NewReconciler(fakeMCP, nil)

	srcDir := filepath.Join(t.TempDir(), "bundle-oauth")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ManifestFile), []byte(hotReloadOAuthMCPManifest), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	installed, err := mod.Service().Install(ctx, srcDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := mod.Service().Approve(ctx, installed.ID, installed.Digest[:MinDigestPrefix]); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	summary, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile before token: %v", err)
	}
	if slices.Contains(summary.Active, installed.ID) || len(summary.Held) != 1 || summary.Held[0].Code != ErrAuthRequired {
		t.Fatalf("summary before login = %+v, want held with %s", summary, ErrAuthRequired)
	}

	manifest, err := ParseManifest([]byte(hotReloadOAuthMCPManifest))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	surface, err := SurfaceOf(manifest, srcDir)
	if err != nil {
		t.Fatalf("SurfaceOf: %v", err)
	}
	tokenDir := filepath.Join(dataRoot, secretsDirName, installed.ID)
	if err := os.MkdirAll(tokenDir, 0o700); err != nil {
		t.Fatalf("MkdirAll tokenDir: %v", err)
	}
	tokenPath := filepath.Join(tokenDir, "token.json")
	tokenBytes, err := json.Marshal(map[string]any{
		"version":       1,
		"state":         "ok",
		"fingerprint":   surface.Auth,
		"access_token":  "tok-1",
		"refresh_token": "ref-1",
		"expiry":        "2099-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("Marshal token: %v", err)
	}
	if err := os.WriteFile(tokenPath, tokenBytes, 0o600); err != nil {
		t.Fatalf("WriteFile token: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		reconciler.Run(runCtx)
	}()

	reconciler.TriggerWake()
	select {
	case id := <-upsertCh:
		if id != installed.ID {
			t.Fatalf("upserted id = %q, want %q", id, installed.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Reconciler.Run wake activation")
	}

	cancel()
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("Reconciler.Run did not exit on context cancel")
	}

	if err := os.Remove(tokenPath); err != nil {
		t.Fatalf("Remove token: %v", err)
	}
	afterLogout, err := reconciler.Reconcile(ctx)
	if err != nil {
		t.Fatalf("Reconcile after token removal: %v", err)
	}
	if slices.Contains(afterLogout.Active, installed.ID) || len(afterLogout.Held) != 1 || afterLogout.Held[0].Code != ErrAuthRequired {
		t.Fatalf("summary after logout = %+v, want held with %s", afterLogout, ErrAuthRequired)
	}
	fakeMCP.mu.Lock()
	removed := slices.Contains(fakeMCP.removes, installed.ID)
	fakeMCP.mu.Unlock()
	if !removed {
		t.Fatalf("expected RemovePlugin(%q) after token removal", installed.ID)
	}
}
