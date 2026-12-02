package plugin_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

const testPluginManifest = `api_version: aura.plugin/v1
id: weather
version: 1.0.0
name: Weather
description: Weather forecasts.
capabilities: [network]
tools:
  - name: forecast
    description: Get a forecast for a city.
    tier: read
egress: [api.weather.example]
secrets:
  - name: API_KEY
    ref: env://AURA_WEATHER_KEY
auth:
  kind: static_secret
  secret: API_KEY
  header: Authorization
backend:
  kind: mcp
  transport: streamable_http
  url: https://api.weather.example/mcp
`

type noopRedactor struct{}

func (noopRedactor) RegisterSecret(string) {}

type auditCall struct {
	action, id, version string
}

type fakeAudit struct {
	mu    sync.Mutex
	calls []auditCall
}

func (a *fakeAudit) Record(_ context.Context, action, pluginID, version string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, auditCall{action: action, id: pluginID, version: version})
	return nil
}

type hookRegistry struct {
	plugin.Registry
	afterRemove func()
}

func (r *hookRegistry) Remove(ctx context.Context, id string) error {
	err := r.Registry.Remove(ctx, id)
	if err == nil && r.afterRemove != nil {
		r.afterRemove()
	}
	return err
}

type pluginOpFixture struct {
	rig        *operationtest.Rig
	clock      *durabletest.ManualClock
	store      *plugin.SQLiteStore
	registry   *hookRegistry
	authReg    *auth.Registry
	service    *plugin.Service
	audit      *fakeAudit
	pluginsDir string
	secretsDir string
	workspace  string
}

func newPluginOpFixture(t *testing.T) *pluginOpFixture {
	t.Helper()
	db := operationtest.OpenDatabase(t, plugin.Schema())
	store, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	reg := &hookRegistry{Registry: store}
	clock := durabletest.NewManualClock(time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC))
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	secretsDir := filepath.Join(t.TempDir(), "plugin-secrets")
	workspace := t.TempDir()
	authReg, err := auth.NewRegistry(&auth.Options{
		Dir:        secretsDir,
		Secrets:    auth.NewSecretResolver(),
		HTTPClient: auth.NewHTTPClient(nil),
		Redactor:   noopRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}
	svc, err := plugin.NewService(&plugin.Options{
		Registry: reg,
		Auth:     authReg,
		Dir:      pluginsDir,
		Now:      clock.Now,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	audit := &fakeAudit{}
	ops, err := plugin.NewOperations(&plugin.OperationDeps{
		Service: svc,
		Audit:   audit,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{plugin.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		Files:    &operation.FileDeps{Workspace: workspace},
	})
	return &pluginOpFixture{
		rig:        rig,
		clock:      clock,
		store:      store,
		registry:   reg,
		authReg:    authReg,
		service:    svc,
		audit:      audit,
		pluginsDir: pluginsDir,
		secretsDir: secretsDir,
		workspace:  workspace,
	}
}

func writePluginBundle(t *testing.T, dir, manifest string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func cliPluginCall(input, key string) *operation.Call {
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

func mustJSONBytes(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func TestPluginOperationsLifecycleAndApproveCard(t *testing.T) {
	f := newPluginOpFixture(t)
	bundleDir := filepath.Join(f.workspace, "weather")
	writePluginBundle(t, bundleDir, testPluginManifest)

	rawPath := mustJSONBytes(t, map[string]string{"path": bundleDir})
	installed, err := f.rig.Registry.Invoke(t.Context(), "plugin.install", cliPluginCall(string(rawPath), "cli:install-1"))
	if err != nil {
		t.Fatalf("plugin.install: %v", err)
	}
	var inst struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Digest  string `json:"digest"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(installed.Data, &inst); err != nil {
		t.Fatalf("decode install: %v", err)
	}
	if inst.ID != "weather" || inst.Version != "1.0.0" || inst.State != plugin.StateQuarantined || len(inst.Digest) < plugin.MinDigestPrefix {
		t.Fatalf("install = %+v", inst)
	}

	listed, err := f.rig.Registry.Invoke(t.Context(), "plugin.list", cliPluginCall(`{}`, ""))
	if err != nil || !strings.Contains(string(listed.Data), "weather") {
		t.Fatalf("plugin.list = %s, %v", listed.Data, err)
	}

	reviewed, err := f.rig.Registry.Invoke(t.Context(), "plugin.review", cliPluginCall(`{"id":"weather"}`, ""))
	if err != nil || !strings.Contains(string(reviewed.Data), "api.weather.example") {
		t.Fatalf("plugin.review = %s, %v", reviewed.Data, err)
	}

	approveReq := operationtest.RequestFor(
		"aura_plugin_approve",
		json.RawMessage(`{"id":"weather","digest":"`+inst.Digest[:12]+`"}`),
		"agent:approve-1",
	)
	outcome := f.rig.Execute(t.Context(), approveReq)
	if outcome.Err != nil || outcome.Class != toolbroker.ResultOK {
		t.Fatalf("agent plugin.approve = %+v", outcome)
	}
	prompts := f.rig.Prompts()
	if len(prompts) != 1 {
		t.Fatalf("prompts = %d, want 1", len(prompts))
	}
	for _, want := range []string{"weather", "1.0.0", "api.weather.example", "API_KEY", "weather.forecast"} {
		if !strings.Contains(prompts[0].Arguments, want) {
			t.Errorf("approve card missing %q: %q", want, prompts[0].Arguments)
		}
	}

	if _, err := f.rig.Registry.Invoke(t.Context(), "plugin.disable", cliPluginCall(`{"id":"weather"}`, "cli:disable-1")); err != nil {
		t.Fatalf("plugin.disable: %v", err)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "plugin.logout", cliPluginCall(`{"id":"weather"}`, "cli:logout-1")); err != nil {
		t.Fatalf("plugin.logout: %v", err)
	}
}

func TestTaintedPluginApproveIsRefusedWithoutCard(t *testing.T) {
	f := newPluginOpFixture(t)
	bundleDir := filepath.Join(t.TempDir(), "weather")
	writePluginBundle(t, bundleDir, testPluginManifest)
	installed, err := f.service.Install(t.Context(), bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}

	req := operationtest.RequestFor(
		"aura_plugin_approve",
		json.RawMessage(`{"id":"weather","digest":"`+installed.Digest[:12]+`"}`),
		"agent:tainted-approve",
	)
	req.Tainted = true
	req.TrustGrantOrdinal = 1
	req.TaintSource = "a web_fetch result from evil.example"
	outcome := f.rig.Execute(t.Context(), req)
	if outcome.Class != toolbroker.ResultUntrustedInputTrustGrant {
		t.Fatalf("outcome = %+v, want %s", outcome, toolbroker.ResultUntrustedInputTrustGrant)
	}
	if len(f.rig.Prompts()) != 0 {
		t.Errorf("prompts = %d, want 0", len(f.rig.Prompts()))
	}
	rec, err := f.store.Get(t.Context(), "weather")
	if err != nil || rec.State != plugin.StateQuarantined {
		t.Errorf("plugin state = %+v, %v, want quarantined", rec, err)
	}
}

func TestPluginInstallEnforcesFileAuthorityAndNotPerformed(t *testing.T) {
	f := newPluginOpFixture(t)
	wsBundle := filepath.Join(f.workspace, "weather")
	writePluginBundle(t, wsBundle, testPluginManifest)
	outside := filepath.Join(t.TempDir(), "outside")
	writePluginBundle(t, outside, testPluginManifest)

	assertAgentOutsideInstall(t, f, outside)

	badDir := filepath.Join(f.workspace, "broken")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "plugin.yaml"), []byte("not: valid: yaml: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	rawBroken := mustJSONBytes(t, map[string]string{"path": badDir})
	if _, err := f.rig.Registry.Invoke(t.Context(), "plugin.install", cliPluginCall(string(rawBroken), "cli:broken")); err == nil {
		t.Fatal("broken bundle install unexpectedly succeeded")
	}

	chat, err := operation.NewChat(&operation.ChatDeps{Registry: f.rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	logoutReply := chat.Run(t.Context(), &command.OperationRun{
		Caller: &command.Caller{
			Channel:     command.ChannelTerminal,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			SessionID:   operationtest.SessionID,
			AgentID:     operationtest.AgentID,
			Direct:      true,
		},
		Plan: &command.OperationPlan{
			Operation: "plugin.logout",
			Input:     json.RawMessage(`{"id":"missing"}`),
		},
		IdempotencyKey: "chat:logout-missing",
	})
	if logoutReply.Fate != command.FateNotPerformed {
		t.Errorf("logout missing fate = %+v, want %s", logoutReply, command.FateNotPerformed)
	}
}

func TestPluginRemoveResumesAfterEachStep(t *testing.T) {
	t.Run("killed after row delete converges on resume", func(t *testing.T) {
		f := newPluginOpFixture(t)
		bundleDir := filepath.Join(t.TempDir(), "weather")
		writePluginBundle(t, bundleDir, testPluginManifest)
		if _, err := f.service.Install(t.Context(), bundleDir); err != nil {
			t.Fatalf("Install: %v", err)
		}
		secretDir := filepath.Join(f.secretsDir, "weather")
		if err := os.MkdirAll(secretDir, 0o700); err != nil {
			t.Fatal(err)
		}
		secretFile := filepath.Join(secretDir, "token.json")
		if err := os.WriteFile(secretFile, []byte(`{"token":"abc"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		callCtx, cancel := context.WithCancel(t.Context())
		f.registry.afterRemove = cancel
		req := operationtest.RequestFor("aura_plugin_remove", json.RawMessage(`{"id":"weather"}`), "agent:remove-after-row")
		outcome := f.rig.Execute(callCtx, req)
		if outcome.Class != toolbroker.ResultDeadlineExceeded {
			t.Fatalf("killed Execute = %+v, want %s", outcome, toolbroker.ResultDeadlineExceeded)
		}
		f.registry.afterRemove = nil

		if _, err := f.store.Get(t.Context(), "weather"); !fault.HasCode(err, plugin.ErrNotFound) {
			t.Fatalf("row should be deleted, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.pluginsDir, "weather")); err != nil {
			t.Fatalf("bundle should still exist before resume: %v", err)
		}
		if _, err := os.Stat(secretFile); err != nil {
			t.Fatalf("secret should still exist before resume: %v", err)
		}

		intents, err := f.rig.Executor.Journal().ListByState(t.Context(), effect.StateStarted, 0)
		if err != nil || len(intents) != 1 {
			t.Fatalf("started intents = %+v, %v, want 1", intents, err)
		}
		call := callFromIntent(t, &intents[0], string(req.Arguments))
		f.clock.Advance(61 * time.Second)
		resumed, err := resumeRemoveIntent(t.Context(), f, &intents[0], call)
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if !strings.Contains(string(resumed.Data), `"removed":true`) {
			t.Errorf("resumed output = %s", resumed.Data)
		}
		if _, err := f.store.Get(t.Context(), "weather"); !fault.HasCode(err, plugin.ErrNotFound) {
			t.Errorf("row still present: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.pluginsDir, "weather")); !os.IsNotExist(err) {
			t.Errorf("bundle still present: %v", err)
		}
		if _, err := os.Stat(secretFile); !os.IsNotExist(err) {
			t.Errorf("secret still present: %v", err)
		}
	})

	t.Run("killed after bundle removal converges on resume", func(t *testing.T) {
		f := newPluginOpFixture(t)
		bundleDir := filepath.Join(t.TempDir(), "weather")
		writePluginBundle(t, bundleDir, testPluginManifest)
		if _, err := f.service.Install(t.Context(), bundleDir); err != nil {
			t.Fatalf("Install: %v", err)
		}
		secretDir := filepath.Join(f.secretsDir, "weather")
		if err := os.MkdirAll(secretDir, 0o700); err != nil {
			t.Fatal(err)
		}
		secretFile := filepath.Join(secretDir, "token.json")
		if err := os.WriteFile(secretFile, []byte(`{"token":"abc"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		callCtx, cancel := context.WithCancel(t.Context())
		f.registry.afterRemove = func() {
			_ = os.RemoveAll(filepath.Join(f.pluginsDir, "weather"))
			cancel()
		}
		req := operationtest.RequestFor("aura_plugin_remove", json.RawMessage(`{"id":"weather"}`), "agent:remove-after-bundle")
		outcome := f.rig.Execute(callCtx, req)
		if outcome.Class != toolbroker.ResultDeadlineExceeded {
			t.Fatalf("killed Execute = %+v, want %s", outcome, toolbroker.ResultDeadlineExceeded)
		}
		f.registry.afterRemove = nil
		if _, err := f.store.Get(t.Context(), "weather"); !fault.HasCode(err, plugin.ErrNotFound) {
			t.Fatalf("row should be deleted, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.pluginsDir, "weather")); !os.IsNotExist(err) {
			t.Fatalf("bundle should be deleted, got %v", err)
		}
		if _, err := os.Stat(secretFile); err != nil {
			t.Fatalf("secret should still exist before resume: %v", err)
		}

		intents, err := f.rig.Executor.Journal().ListByState(t.Context(), effect.StateStarted, 0)
		if err != nil || len(intents) != 1 {
			t.Fatalf("started intents = %+v, %v, want 1", intents, err)
		}
		call := callFromIntent(t, &intents[0], string(req.Arguments))
		f.clock.Advance(61 * time.Second)
		resumed, err := resumeRemoveIntent(t.Context(), f, &intents[0], call)
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if !strings.Contains(string(resumed.Data), `"removed":true`) {
			t.Errorf("resumed output = %s", resumed.Data)
		}
		if _, err := os.Stat(secretFile); !os.IsNotExist(err) {
			t.Errorf("secret still present after resume: %v", err)
		}
	})

	t.Run("chat redelivery after row deletion converges on resume", func(t *testing.T) {
		f := newPluginOpFixture(t)
		bundleDir := filepath.Join(t.TempDir(), "weather")
		writePluginBundle(t, bundleDir, testPluginManifest)
		if _, err := f.service.Install(t.Context(), bundleDir); err != nil {
			t.Fatalf("Install: %v", err)
		}
		secretDir := filepath.Join(f.secretsDir, "weather")
		if err := os.MkdirAll(secretDir, 0o700); err != nil {
			t.Fatal(err)
		}
		secretFile := filepath.Join(secretDir, "token.json")
		if err := os.WriteFile(secretFile, []byte(`{"token":"abc"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		chat, err := operation.NewChat(&operation.ChatDeps{Registry: f.rig.Registry})
		if err != nil {
			t.Fatalf("NewChat: %v", err)
		}
		baseRun := &command.OperationRun{
			Caller: &command.Caller{
				Channel:         "discord",
				PrincipalID:     principal.OwnerID,
				Class:           principal.ClassOwner,
				ConversationKey: "conv",
				SessionID:       operationtest.SessionID,
				AgentID:         operationtest.AgentID,
				Direct:          true,
			},
			Plan: &command.OperationPlan{
				Operation: "plugin.remove",
				Input:     json.RawMessage(`{"id":"weather"}`),
				Apply:     true,
			},
			IdempotencyKey: "discord:remove-crash-row",
		}
		provider := &chatRemoveProvider{chat: chat, run: baseRun}
		req := &effect.PrepareRequest{
			IdempotencyKey: "discord:remove-crash-row",
			SessionID:      operationtest.SessionID,
			Provider:       "chat",
			Operation:      "plugin.remove",
			Classification: effect.ClassificationEffectful,
			Request:        baseRun.Plan.Input,
			EventKind:      effect.EventKindChannelRequested,
		}

		callCtx, cancel := context.WithCancel(t.Context())
		f.registry.afterRemove = cancel
		_, _ = f.rig.Executor.Execute(callCtx, req, provider)
		f.registry.afterRemove = nil
		if _, err := f.store.Get(t.Context(), "weather"); !fault.HasCode(err, plugin.ErrNotFound) {
			t.Fatalf("row should be deleted, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.pluginsDir, "weather")); err != nil {
			t.Fatalf("bundle should still exist before redelivery: %v", err)
		}
		if _, err := os.Stat(secretFile); err != nil {
			t.Fatalf("secret should still exist before redelivery: %v", err)
		}

		intents, err := f.rig.Executor.Journal().ListByState(t.Context(), effect.StateStarted, 0)
		if err != nil || len(intents) != 1 {
			t.Fatalf("started intents = %+v, %v, want 1", intents, err)
		}
		f.clock.Advance(61 * time.Second)
		resumeRun := *baseRun
		resumeRun.Intent = &intents[0]
		resumeRun.Recovery = &command.OperationRecovery{
			Provider: provider,
			Settle: func(_ []string, record json.RawMessage) (effect.Outcome, error) {
				return effect.Outcome{Succeeded: true, Result: record}, nil
			},
		}
		reply := chat.Run(t.Context(), &resumeRun)
		if reply.Code != command.ErrorCodeOK || !strings.Contains(strings.Join(reply.Lines, "\n"), "removed: true") {
			t.Fatalf("resumed chat reply = %+v", reply)
		}
		if _, err := os.Stat(filepath.Join(f.pluginsDir, "weather")); !os.IsNotExist(err) {
			t.Errorf("bundle still present after chat redelivery: %v", err)
		}
		if _, err := os.Stat(secretFile); !os.IsNotExist(err) {
			t.Errorf("secret still present after chat redelivery: %v", err)
		}
	})
}

func TestPluginRemoveResumeAfterReinstallIsStale(t *testing.T) {
	f := newPluginOpFixture(t)
	bundleDir := filepath.Join(t.TempDir(), "weather")
	writePluginBundle(t, bundleDir, testPluginManifest)
	if _, err := f.service.Install(t.Context(), bundleDir); err != nil {
		t.Fatalf("first Install: %v", err)
	}
	callCtx, cancel := context.WithCancel(t.Context())
	f.registry.afterRemove = cancel
	req := operationtest.RequestFor("aura_plugin_remove", json.RawMessage(`{"id":"weather"}`), "agent:remove-reinstall")
	outcome := f.rig.Execute(callCtx, req)
	if outcome.Class != toolbroker.ResultDeadlineExceeded {
		t.Fatalf("killed Execute = %+v, want %s", outcome, toolbroker.ResultDeadlineExceeded)
	}
	f.registry.afterRemove = nil

	f.clock.Advance(61 * time.Second)
	if _, err := f.service.Install(t.Context(), bundleDir); err != nil {
		t.Fatalf("reinstall: %v", err)
	}

	intents, err := f.rig.Executor.Journal().ListByState(t.Context(), effect.StateStarted, 0)
	if err != nil || len(intents) != 1 {
		t.Fatalf("started intents = %+v, %v, want 1", intents, err)
	}
	call := callFromIntent(t, &intents[0], string(req.Arguments))
	if _, err := resumeRemoveIntent(t.Context(), f, &intents[0], call); err == nil {
		t.Fatal("resume after reinstall unexpectedly succeeded")
	}
	settled, err := f.rig.Executor.Journal().Get(t.Context(), intents[0].ID)
	if err != nil || settled.State != effect.StateFailed || settled.SafeErrorCode != string(operation.ErrorCodePreviewStale) {
		t.Errorf("settled intent = %+v, %v, want failed with %s", settled, err, operation.ErrorCodePreviewStale)
	}
	if _, err := f.store.Get(t.Context(), "weather"); err != nil {
		t.Errorf("reinstalled row was deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.pluginsDir, "weather", "1.0.0", "plugin.yaml")); err != nil {
		t.Errorf("reinstalled bundle was deleted: %v", err)
	}
}

func callFromIntent(t *testing.T, intent *effect.Intent, arguments string) *operation.Call {
	t.Helper()
	var payload struct {
		PreviewDigest string `json:"preview_digest"`
	}
	if err := json.Unmarshal(intent.RequestJSON, &payload); err != nil {
		t.Fatalf("decode intent request: %v", err)
	}
	if payload.PreviewDigest == "" {
		t.Fatalf("intent request missing preview_digest: %s", intent.RequestJSON)
	}
	call := cliPluginCall(arguments, intent.IdempotencyKey)
	call.PreviewDigest = payload.PreviewDigest
	return call
}

func resumeRemoveIntent(ctx context.Context, f *pluginOpFixture, intent *effect.Intent, call *operation.Call) (operation.Result, error) {
	provider := &removeResumeProvider{registry: f.rig.Registry, call: call}
	return f.rig.Registry.Resume(ctx, intent, call, &toolbroker.RecoveryRun{
		Provider: provider,
		Settle: func(_ context.Context, data json.RawMessage) (effect.Outcome, error) {
			raw, err := json.Marshal(toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: data})
			if err != nil {
				return effect.Outcome{}, err
			}
			return effect.Outcome{Succeeded: true, Result: raw}, nil
		},
	})
}

type removeResumeProvider struct {
	registry *operation.Registry
	call     *operation.Call
}

func (p *removeResumeProvider) SupportsIdempotency() bool { return true }

func (p *removeResumeProvider) SupportsTakeover() bool { return true }

func (p *removeResumeProvider) Invoke(ctx context.Context, _ *effect.Invocation) (effect.Outcome, error) {
	res, err := p.registry.Invoke(ctx, "plugin.remove", p.call)
	if err != nil {
		if fault.HasCode(err, operation.ErrorCodePreviewStale) {
			return effect.Outcome{SafeErrorCode: string(operation.ErrorCodePreviewStale)}, nil
		}
		return effect.Outcome{}, err
	}
	raw, err := json.Marshal(toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: res.Data})
	if err != nil {
		return effect.Outcome{}, err
	}
	return effect.Outcome{Succeeded: true, Result: raw}, nil
}

type chatRemoveProvider struct {
	chat *operation.Chat
	run  *command.OperationRun
}

func (p *chatRemoveProvider) SupportsIdempotency() bool { return true }

func (p *chatRemoveProvider) SupportsTakeover() bool { return true }

func (p *chatRemoveProvider) Invoke(ctx context.Context, _ *effect.Invocation) (effect.Outcome, error) {
	reply := p.chat.Run(ctx, p.run)
	if ctx.Err() != nil {
		return effect.Outcome{}, ctx.Err()
	}
	if reply.Code != command.ErrorCodeOK {
		return effect.Outcome{SafeErrorCode: string(reply.Code)}, nil
	}
	return effect.Outcome{Succeeded: true, Result: reply.Record}, nil
}

func TestPluginLockBlocksConcurrentInstall(t *testing.T) {
	f := newPluginOpFixture(t)
	if err := os.MkdirAll(f.pluginsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(f.pluginsDir, ".lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := holdExclusiveLockForTest(lockFile); err != nil {
		t.Fatalf("flock: %v", err)
	}
	bundleDir := filepath.Join(t.TempDir(), "weather")
	writePluginBundle(t, bundleDir, testPluginManifest)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := f.service.Install(ctx, bundleDir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Install while locked = %v, want context.DeadlineExceeded", err)
	}
}

func TestPluginApproveRequiresConfirmationCodeOnOwnerSurfaces(t *testing.T) {
	f := newPluginOpFixture(t)
	ctx := t.Context()
	bundleDir := filepath.Join(t.TempDir(), "weather")
	writePluginBundle(t, bundleDir, testPluginManifest)
	installed, err := f.service.Install(ctx, bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	input := `{"id":"weather","digest":"` + installed.Digest[:16] + `"}`

	preview, err := f.rig.Registry.Preview(ctx, "plugin.approve", cliPluginCall(input, ""))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Code == "" || preview.Digest == "" {
		t.Fatalf("preview missing code or digest: %+v", preview)
	}

	missing := cliPluginCall(input, "cli:approve-missing")
	missing.PreviewDigest = preview.Digest
	if _, err := f.rig.Registry.Invoke(ctx, "plugin.approve", missing); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("missing code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	wrong := cliPluginCall(input, "cli:approve-wrong")
	wrong.PreviewDigest = preview.Digest
	wrong.Confirmation = "ZZZZ-ZZZZ"
	if _, err := f.rig.Registry.Invoke(ctx, "plugin.approve", wrong); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("wrong code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	valid := cliPluginCall(input, "cli:approve-valid")
	valid.PreviewDigest = preview.Digest
	valid.Confirmation = preview.Code
	res, err := f.rig.Registry.Invoke(ctx, "plugin.approve", valid)
	if err != nil {
		t.Fatalf("valid approve failed: %v", err)
	}
	if !strings.Contains(string(res.Data), `"state":"active"`) {
		t.Errorf("approve output = %s", res.Data)
	}
}

func TestPluginApproveReplaysStoredReceiptAfterStateChange(t *testing.T) {
	f := newPluginOpFixture(t)
	ctx := t.Context()
	bundleDir := filepath.Join(t.TempDir(), "weather")
	writePluginBundle(t, bundleDir, testPluginManifest)
	installed, err := f.service.Install(ctx, bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	input := json.RawMessage(`{"id":"weather","digest":"` + installed.Digest[:16] + `"}`)

	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   operationtest.SessionID,
		Direct:      true,
	}
	preview, err := f.rig.Registry.Preview(ctx, "plugin.approve", &operation.Call{Caller: caller, Input: input})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	makeCall := func() *operation.Call {
		return &operation.Call{
			Caller:         caller,
			Input:          input,
			IdempotencyKey: "chat:approve-replay-after-remove",
			RequestDigest:  operation.Digest(input),
			PreviewDigest:  preview.Digest,
			Confirmation:   preview.Code,
		}
	}
	first, err := f.rig.Registry.Invoke(ctx, "plugin.approve", makeCall())
	if err != nil {
		t.Fatalf("first approve: %v", err)
	}
	if _, err := f.service.Remove(ctx, "weather", true); err != nil {
		t.Fatalf("Remove after approve: %v", err)
	}
	replayed, err := f.rig.Registry.Invoke(ctx, "plugin.approve", makeCall())
	if err != nil {
		t.Fatalf("replayed approve after removal failed: %v", err)
	}
	if string(replayed.Data) != string(first.Data) {
		t.Fatalf("replayed data = %s, want %s", replayed.Data, first.Data)
	}
}

func TestPluginTransactionalOperationsWriteOnlyInsideCommit(t *testing.T) {
	t.Run("plugin.approve", func(t *testing.T) {
		f := newPluginOpFixture(t)
		bundleDir := filepath.Join(t.TempDir(), "weather")
		writePluginBundle(t, bundleDir, testPluginManifest)
		installed, err := f.service.Install(t.Context(), bundleDir)
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry:  f.rig.Registry,
			DB:        f.rig.DB,
			ID:        "plugin.approve",
			Input:     json.RawMessage(`{"id":"weather","digest":"` + installed.Digest[:16] + `"}`),
			Previewed: true,
		})
	})

	t.Run("plugin.disable", func(t *testing.T) {
		f := newPluginOpFixture(t)
		bundleDir := filepath.Join(t.TempDir(), "weather")
		writePluginBundle(t, bundleDir, testPluginManifest)
		installed, err := f.service.Install(t.Context(), bundleDir)
		if err != nil {
			t.Fatalf("Install: %v", err)
		}
		if _, err := f.service.Approve(t.Context(), "weather", installed.Digest[:16]); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "plugin.disable",
			Input:    json.RawMessage(`{"id":"weather"}`),
		})
	})
}

func TestReviewAndApprovePreviewSurfaceExactDisplayAndNoStandingGrant(t *testing.T) {
	manifestV1 := `api_version: aura.plugin/v1
id: forge
version: 1.0.0
name: Forge
description: Repository operations.
capabilities: [network]
tools:
  - name: comment
    description: Comment on an issue.
    tier: effect
    display: [repo, number, body]
    exact_display: true
    no_standing_grant: true
  - name: inspect
    description: Inspect an issue.
    tier: read
    exact_display: true
  - name: label
    description: Apply a label.
    tier: effect
    no_standing_grant: true
  - name: ping
    description: Ping the API.
    tier: read
egress: [api.forge.example]
secrets: []
auth:
  kind: none
backend:
  kind: mcp
  transport: streamable_http
  url: https://api.forge.example/mcp
`
	f := newPluginOpFixture(t)
	ctx := t.Context()
	bundleDir := filepath.Join(f.workspace, "forge")
	writePluginBundle(t, bundleDir, manifestV1)

	installed, err := f.service.Install(ctx, bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	rev, err := f.service.Review(ctx, "forge")
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	byName := make(map[string]plugin.ReviewTool, len(rev.Tools))
	for _, tool := range rev.Tools {
		byName[tool.Name] = tool
	}
	if !byName["comment"].ExactDisplay || !byName["comment"].NoStandingGrant {
		t.Fatalf("comment review tool = %+v", byName["comment"])
	}
	if !byName["inspect"].ExactDisplay || byName["inspect"].NoStandingGrant {
		t.Fatalf("inspect review tool = %+v", byName["inspect"])
	}
	if byName["label"].ExactDisplay || !byName["label"].NoStandingGrant {
		t.Fatalf("label review tool = %+v", byName["label"])
	}
	if byName["ping"].ExactDisplay || byName["ping"].NoStandingGrant {
		t.Fatalf("ping review tool = %+v", byName["ping"])
	}

	formatted := strings.Join(plugin.FormatReview(rev), "\n")
	for _, want := range []string{
		"    approval shows, in order: repo, number, body",
		"    approval policy: exact_display, no_standing_grant",
		"    approval policy: exact_display",
		"    approval policy: no_standing_grant",
	} {
		if !strings.Contains(formatted, want) {
			t.Errorf("FormatReview missing %q:\n%s", want, formatted)
		}
	}

	opReview, err := f.rig.Registry.Invoke(ctx, "plugin.review", cliPluginCall(`{"id":"forge"}`, ""))
	if err != nil {
		t.Fatalf("plugin.review: %v", err)
	}
	var reviewBody struct {
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal(opReview.Data, &reviewBody); err != nil {
		t.Fatalf("decode plugin.review: %v", err)
	}
	joinedReviewTools := strings.Join(reviewBody.Tools, "\n")
	for _, want := range []string{
		"forge.comment [effect]: Comment on an issue. (approval shows: repo, number, body; exact_display; no_standing_grant)",
		"forge.inspect [read]: Inspect an issue. (exact_display)",
		"forge.label [effect]: Apply a label. (no_standing_grant)",
		"forge.ping [read]: Ping the API.",
	} {
		if !strings.Contains(joinedReviewTools, want) {
			t.Errorf("plugin.review tools missing %q:\n%s", want, joinedReviewTools)
		}
	}
	if strings.Contains(joinedReviewTools, "forge.ping [read]: Ping the API. (") {
		t.Errorf("ping unexpectedly rendered policy parenthetical:\n%s", joinedReviewTools)
	}

	input := `{"id":"forge","digest":"` + installed.Digest[:16] + `"}`
	preview, err := f.rig.Registry.Preview(ctx, "plugin.approve", cliPluginCall(input, ""))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	previewText := strings.Join(preview.Lines, "\n")
	for _, want := range []string{
		"forge.comment [effect, exact_display, no_standing_grant]",
		"forge.inspect [read, exact_display]",
		"forge.label [effect, no_standing_grant]",
		"forge.ping [read]",
	} {
		if !strings.Contains(previewText, want) {
			t.Errorf("approve preview missing %q:\n%s", want, previewText)
		}
	}

	approveCall := cliPluginCall(input, "cli:approve-forge-v1")
	approveCall.PreviewDigest = preview.Digest
	approveCall.Confirmation = preview.Code
	if _, err := f.rig.Registry.Invoke(ctx, "plugin.approve", approveCall); err != nil {
		t.Fatalf("plugin.approve: %v", err)
	}

	plan, err := f.service.Plan(ctx)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Active) != 1 || len(plan.Active[0].Tools) != 4 {
		t.Fatalf("plan = %+v", plan)
	}
	planByName := make(map[string]plugin.ApprovedTool, len(plan.Active[0].Tools))
	for _, tool := range plan.Active[0].Tools {
		planByName[tool.Name] = tool
	}
	if !planByName["comment"].ExactDisplay || !planByName["comment"].NoStandingGrant || !planByName["inspect"].ExactDisplay || planByName["inspect"].NoStandingGrant || planByName["label"].ExactDisplay || !planByName["label"].NoStandingGrant {
		t.Fatalf("plan tools = %+v", planByName)
	}

	manifestV2 := strings.Replace(manifestV1, "version: 1.0.0", "version: 1.0.1", 1)
	manifestV2 = strings.Replace(manifestV2, "    exact_display: true\n    no_standing_grant: true\n", "    no_standing_grant: true\n", 1)
	writePluginBundle(t, bundleDir, manifestV2)
	installedV2, err := f.service.Install(ctx, bundleDir)
	if err != nil {
		t.Fatalf("Install v2: %v", err)
	}
	if installedV2.Digest == installed.Digest {
		t.Fatal("v2 digest matched v1 after removing exact_display")
	}
	if _, err := f.service.Approve(ctx, "forge", installed.Digest[:16]); !fault.HasCode(err, plugin.ErrDigestMismatch) {
		t.Fatalf("stale digest approve = %v, want %s", err, plugin.ErrDigestMismatch)
	}
}
