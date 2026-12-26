package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/memory"
	memoryconsolidation "github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/security"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type testAdminSigner struct {
	dev  *appdevice.Device
	priv ed25519.PrivateKey
}

func newTestAdminSigner(t *testing.T, id string) *testAdminSigner {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return &testAdminSigner{
		dev: &appdevice.Device{
			ID:             id,
			OwnerID:        principal.OwnerID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			PublicKeyAlg:   appdevice.KeyAlgEd25519,
			PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
			Capabilities:   []string{appdevice.CapabilityConfigAdmin},
		},
		priv: priv,
	}
}

func (s *testAdminSigner) proof(t *testing.T, svc *appconfig.ControlService, actionKind string, baseRev int64, payload any) *configcontrol.UnlockProof {
	t.Helper()
	sha, err := configcontrol.CanonicalSHA256(payload)
	if err != nil {
		t.Fatalf("CanonicalSHA256: %v", err)
	}
	ch, err := svc.IssueChallenge(t.Context(), s.dev, appchannel.ConfigChallengeRequest{
		ActionKind:    actionKind,
		BaseRevision:  baseRev,
		PayloadSHA256: sha,
	})
	if err != nil {
		t.Fatalf("IssueChallenge(%s): %v", actionKind, err)
	}
	msg, err := configcontrol.BuildConfigApplyMessage(s.dev.ID, ch.Nonce, baseRev, sha)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	return &configcontrol.UnlockProof{
		Nonce:     ch.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(s.priv, msg)),
	}
}

type capturingBroadcastSender struct {
	mu       sync.Mutex
	requests []broadcast.SendRequest
}

func (s *capturingBroadcastSender) Send(_ context.Context, req *broadcast.SendRequest) (broadcast.SendOutcome, error) {
	s.mu.Lock()
	s.requests = append(s.requests, *req)
	s.mu.Unlock()
	return broadcast.SendOutcome{
		Succeeded: true,
	}, nil
}

func (s *capturingBroadcastSender) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func openMigratedTestDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	sqlitetest.SeedMigrations(t, dbPath, Migrations())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestBroadcastHotReloadUpdatesRunnerAndOwnerDestinationConsumers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	db := openMigratedTestDB(t, dbPath)

	clock := durable.RealClock()
	rtOpts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	rtOpts.Clock = clock
	rtOpts.PollInterval = 15 * time.Millisecond
	rt, err := durablesqlite.New(rtOpts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(broadcast.HandlerName)
	sender := &capturingBroadcastSender{}
	initBC := broadcast.Default()
	initBC.Timezone = "UTC"
	initBC.QuietHours.Enabled = false
	initBC.MinDispatchGap = configkit.Duration(0)
	initBC.Destinations = map[string]string{}
	initBC.OwnerDestination = ""

	broadcastMod, err := broadcast.New(&broadcast.ModuleDeps{
		Config:  initBC,
		DB:      db,
		Senders: map[string]broadcast.Sender{"app": sender},
		Runtime: rt,
		Clock:   clock,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("broadcast.New: %v", err)
	}
	rt.RegisterHandler(broadcast.HandlerName, broadcastMod.Handle)
	if err := rt.Acquire(ctx); err != nil {
		t.Fatalf("rt.Acquire: %v", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- rt.Run(runCtx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	ownerDest := &proactiveOwnerDest{broadcaster: broadcastMod.Broadcaster()}
	notifier := &selfImproveNotifierAdapter{
		broadcaster: broadcastMod.Broadcaster(),
		ownerDest:   ownerDest,
	}

	if got, _ := ownerDest.DefaultDestination(ctx); got != "" {
		t.Fatalf("initial DefaultDestination = %q, want empty", got)
	}
	if alias, route := broadcastMod.Broadcaster().OwnerRoute(); alias != "" || route != "" {
		t.Fatalf("initial OwnerRoute = (%q, %q), want empty", alias, route)
	}

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	coordinator := buildReloadCoordinator(&configControlWiring{
		broadcastMod: broadcastMod,
	}, secret.New())
	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\nchannels:\n  app:\n    enabled: true\n    public_base_url: http://localhost:8285\n"),
		Store:         store,
		Reload:        coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	admin := newTestAdminSigner(t, "dev-bc-hotreload")

	patch := map[string]any{
		"broadcast": map[string]any{
			"quiet_hours": map[string]any{
				"enabled": false,
			},
			"min_dispatch_gap": "0s",
			"destinations": map[string]any{
				"owner_app": "app",
			},
			"owner_destination": "owner_app",
		},
	}
	res, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        patch,
		Reason:       "configure owner broadcast destination",
	})
	if err != nil {
		t.Fatalf("Apply broadcast patch: %v", err)
	}
	if res.RestartRequired {
		t.Fatalf("expected hot reload for broadcast patch, got %+v", res)
	}

	if alias, route := broadcastMod.Broadcaster().OwnerRoute(); alias != "owner_app" || route != "app" {
		t.Fatalf("live OwnerRoute after reload = (%q, %q), want (owner_app, app)", alias, route)
	}
	if got, err := ownerDest.DefaultDestination(ctx); err != nil || got != "owner_app" {
		t.Fatalf("live DefaultDestination after reload = (%q, %v), want owner_app", got, err)
	}

	if err := notifier.NotifyOwner(ctx, "", "Alert", "Delivered after hot reload"); err != nil {
		t.Fatalf("NotifyOwner after hot reload: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && sender.Count() == 0 {
		time.Sleep(25 * time.Millisecond)
	}

	if sender.Count() != 1 {
		t.Fatalf("delivered broadcast count = %d, want 1", sender.Count())
	}
}

func TestStartupConfigOverlayRecomputesCapabilitiesAndSandboxPosture(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "aura.db")

	sqlitetest.SeedMigrations(t, dbPath, Migrations())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		_ = db.Close()
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}

	snapshot := map[string]any{
		"storage": map[string]any{
			"path": tmpDir,
		},
		"security": map[string]any{
			"sandbox_mode": string(security.SandboxModeNone),
		},
		"capabilities": map[string]any{
			"enabled": []any{},
		},
	}
	snapRaw, err := json.Marshal(snapshot)
	if err != nil {
		_ = db.Close()
		t.Fatalf("marshal snapshot: %v", err)
	}
	if _, _, err := store.CommitRevision(ctx, &configcontrol.CommitRequest{
		BaseRevision:     0,
		MeshScope:        configcontrol.MeshScopeNodeLocal,
		PatchJSON:        string(snapRaw),
		SnapshotJSON:     string(snapRaw),
		TierApplied:      2,
		ActorPrincipalID: principal.OwnerID,
	}); err != nil {
		_ = db.Close()
		t.Fatalf("CommitRevision: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}

	baseCfg := appconfig.Default()
	baseCfg.Storage.Path = tmpDir
	baseCfg.Security.SandboxMode = security.SandboxModeEnforce
	baseCfg.Capabilities.Enabled = []string{"exec-linux"}

	execBuild, err := capability.NewBuild(string(capability.ProfileExecLinux), []string{"exec-linux"}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	staleReport, staleErr, err := appconfig.ResolveCapabilitiesWithOptions(&baseCfg, appconfig.LoadOptions{
		Build:        execBuild,
		Registry:     reg,
		Dependencies: capability.Dependencies{capability.DependencyProcessContainment: false},
	})
	if err != nil {
		t.Fatalf("ResolveCapabilitiesWithOptions(enforce): %v", err)
	}
	if staleErr == nil {
		t.Fatal("expected pre-overlay CapabilityStateError when exec-linux lacks process containment under enforce")
	}

	noneCfg := baseCfg
	noneCfg.Security.SandboxMode = security.SandboxModeNone
	noneReport, noneStateErr, err := appconfig.ResolveCapabilitiesWithOptions(&noneCfg, appconfig.LoadOptions{
		Build:        execBuild,
		Registry:     reg,
		Dependencies: capability.Dependencies{capability.DependencyProcessContainment: false},
	})
	if err != nil {
		t.Fatalf("ResolveCapabilitiesWithOptions(none): %v", err)
	}
	if noneStateErr != nil {
		t.Fatalf("sandbox_mode=none CapabilityStateError = %v, want nil", noneStateErr)
	}
	if st, found := noneReport.Status("exec-linux"); !found || !st.Enabled || !st.Available {
		t.Fatalf("sandbox_mode=none exec-linux status = (%+v, found=%v), want available+enabled", st, found)
	}

	loaded := appconfig.LoadResult{
		Config:               &baseCfg,
		DefaultGenerated:     true,
		CapabilityReport:     staleReport,
		CapabilityStateError: staleErr,
	}
	cleanup, err := applyStartupConfigOverlay(ctx, &loaded, false)
	if err != nil {
		t.Fatalf("applyStartupConfigOverlay: %v", err)
	}
	defer cleanup()

	if loaded.Config.Security.SandboxMode != security.SandboxModeNone {
		t.Fatalf("post-overlay SandboxMode = %q, want none", loaded.Config.Security.SandboxMode)
	}
	if loaded.CapabilityStateError != nil {
		t.Fatalf("post-overlay CapabilityStateError = %v, want nil after overlay recomputation", loaded.CapabilityStateError)
	}
	if st, found := loaded.CapabilityReport.Status("exec-linux"); found && st.Enabled {
		t.Fatalf("post-overlay CapabilityReport still carried stale exec-linux enabled status: %+v", st)
	}
}

func TestVaultSecretRotationReloadsLiveModelsAndUpdatesSharedRedactor(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "aura.db")
	db := openMigratedTestDB(t, dbPath)

	var authMu sync.Mutex
	var observedAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
		}()
		authMu.Lock()
		observedAuth = append(observedAuth, r.Header.Get("Authorization"))
		authMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	defer srv.Close()

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	sharedVault := secret.New()
	diagScrubber := diagnostics.NewScrubber(sharedVault)

	cfg := appconfig.Default()
	cfg.Storage = storage.Config{Path: tmpDir}
	liveCfg := &atomic.Pointer[appconfig.Config]{}
	liveCfg.Store(&cfg)

	modelReg, err := model.NewRegistry(ctx, &model.RegistryOptions{
		Logger: slog.New(slog.DiscardHandler),
		Models: model.Default(),
	})
	if err != nil {
		t.Fatalf("model.NewRegistry: %v", err)
	}

	svc, cleanup, err := buildConfigControlService(ctx, &configControlWiring{
		cfg:      &cfg,
		liveCfg:  liveCfg,
		vault:    sharedVault,
		db:       db,
		identity: identity,
		modelReg: modelReg,
		logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("buildConfigControlService: %v", err)
	}
	defer cleanup()

	admin := newTestAdminSigner(t, "dev-vault-rot")

	secretV1 := "sk-vault-rotation-key-v1-alpha"
	if _, err := svc.PutSecret(ctx, admin.dev, appchannel.SecretWriteRequest{
		Name:      "openai_live",
		Value:     secretV1,
		MeshScope: configcontrol.MeshScopeGlobal,
		UnlockProof: admin.proof(t, svc, configcontrol.ActionSecretWrite, 0, map[string]any{
			"name":       "openai_live",
			"mesh_scope": configcontrol.MeshScopeGlobal,
		}),
	}); err != nil {
		t.Fatalf("PutSecret v1: %v", err)
	}

	if scrubbed := diagScrubber.ScrubText("token="+secretV1, 256, false); strings.Contains(scrubbed, secretV1) {
		t.Fatalf("shared scrubber leaked v1 secret: %q", scrubbed)
	}

	modelPatch := map[string]any{
		"models": map[string]any{
			"definitions": map[string]any{
				"primary": map[string]any{
					"protocol":    model.ProtocolOpenAIChatCompat,
					"model":       "gpt-live-test",
					"base_url":    srv.URL + "/v1",
					"api_key_ref": "vault://openai_live",
					"capabilities": map[string]any{
						"egress_zone":    model.EgressZoneLocal,
						"streaming":      false,
						"context_tokens": 8192,
						"tokenizer":      "cl100k_base",
					},
				},
			},
		},
		"model_routes": map[string]any{
			"auxiliary": map[string]any{
				"candidates": []any{"primary"},
			},
		},
	}
	applyRes, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        modelPatch,
		UnlockProof:  admin.proof(t, svc, configcontrol.ActionConfigApply, 0, modelPatch),
	})
	if err != nil {
		t.Fatalf("Apply model patch: %v", err)
	}

	callLiveModel := func() {
		t.Helper()
		llm, lerr := modelReg.LLM(ctx, "gpt-live-test")
		if lerr != nil {
			t.Fatalf("modelReg.LLM: %v", lerr)
		}
		for _, gerr := range llm.GenerateContent(ctx, &aurallm.LLMRequest{
			Contents: []*aurallm.Content{{
				Role:  aurallm.RoleUser,
				Parts: []*aurallm.Part{{Text: "ping"}},
			}},
		}, false) {
			if gerr != nil {
				t.Fatalf("GenerateContent: %v", gerr)
			}
		}
	}

	callLiveModel()

	secretV2 := "sk-vault-rotation-key-v2-bravo"
	if _, err := svc.PutSecret(ctx, admin.dev, appchannel.SecretWriteRequest{
		Name:      "openai_live",
		Value:     secretV2,
		MeshScope: configcontrol.MeshScopeGlobal,
		UnlockProof: admin.proof(t, svc, configcontrol.ActionSecretWrite, applyRes.ActiveRevision, map[string]any{
			"name":       "openai_live",
			"mesh_scope": configcontrol.MeshScopeGlobal,
		}),
	}); err != nil {
		t.Fatalf("PutSecret v2: %v", err)
	}

	if scrubbed := diagScrubber.ScrubText("token="+secretV2, 256, false); strings.Contains(scrubbed, secretV2) {
		t.Fatalf("shared diagnostics scrubber leaked rotated v2 secret: %q", scrubbed)
	}
	if redacted := sharedVault.Redact("token=" + secretV2); strings.Contains(redacted, secretV2) {
		t.Fatalf("shared vault leaked rotated v2 secret: %q", redacted)
	}

	callLiveModel()

	authMu.Lock()
	gotAuth := slices.Clone(observedAuth)
	authMu.Unlock()
	if len(gotAuth) != 2 {
		t.Fatalf("observed auth header count = %d (%v), want 2", len(gotAuth), gotAuth)
	}
	if gotAuth[0] != "Bearer "+secretV1 || gotAuth[1] != "Bearer "+secretV2 {
		t.Fatalf("observed Authorization headers = %v, want [Bearer %s, Bearer %s]", gotAuth, secretV1, secretV2)
	}
}

func TestSecurityApprovalModeHotReloadUpdatesPolicyAndPublishesEvent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openMigratedTestDB(t, filepath.Join(t.TempDir(), "aura.db"))

	secStore := security.NewStore(db, nil)
	secPolicy, err := security.NewPolicy(security.Default(), secStore, nil)
	if err != nil {
		t.Fatalf("security.NewPolicy: %v", err)
	}
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	defer sub.Close()

	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	coordinator := buildReloadCoordinator(&configControlWiring{
		securityPolicy: secPolicy,
		appHub:         hub,
	}, secret.New())
	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
		Store:         ccStore,
		Reload:        coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	admin := newTestAdminSigner(t, "dev-sec-reload")

	strictPatch := map[string]any{
		"security": map[string]any{
			"approval_mode": string(security.ApprovalModeStrict),
		},
	}
	res1, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        strictPatch,
		Reason:       "tighten approval mode",
		UnlockProof:  admin.proof(t, svc, configcontrol.ActionConfigApply, 0, strictPatch),
	})
	if err != nil {
		t.Fatalf("Apply strict approval_mode: %v", err)
	}
	if res1.RestartRequired {
		t.Fatalf("expected restart_required=false for security.approval_mode, got %+v", res1)
	}
	eff := secPolicy.Effective(ctx, principal.ClassOwner, turn.OriginApp)
	if eff.ApprovalMode != security.ApprovalModeStrict {
		t.Fatalf("Effective().ApprovalMode = %q, want strict", eff.ApprovalMode)
	}
	gotSecurityFrame := false
	deadline := time.After(time.Second)
	for !gotSecurityFrame {
		select {
		case frame := <-sub.Frames():
			if frame.Type == "security.changed" {
				gotSecurityFrame = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for security.changed frame")
		}
	}

	bypassPatch := map[string]any{
		"security": map[string]any{
			"approval_mode": string(security.ApprovalModeBypass),
		},
	}
	if _, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: res1.ActiveRevision,
		Patch:        bypassPatch,
		UnlockProof:  admin.proof(t, svc, configcontrol.ActionConfigApply, res1.ActiveRevision, bypassPatch),
	}); err != nil {
		t.Fatalf("Apply bypass approval_mode: %v", err)
	}
	effBypass := secPolicy.Effective(ctx, principal.ClassOwner, turn.OriginApp)
	if effBypass.ApprovalMode != security.ApprovalModeBypass {
		t.Fatalf("Effective().ApprovalMode after bypass reload = %q, want bypass", effBypass.ApprovalMode)
	}
}

func TestZeroYAMLModelHotReloadActivatesCognitiveLoopsAndSelfImprove(t *testing.T) {
	ctx := t.Context()
	db := openMigratedTestDB(t, filepath.Join(t.TempDir(), "aura.db"))

	var requestCount atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
		}()
		body, _ := io.ReadAll(r.Body)
		requestCount.Add(1)
		content := `{"relations":[],"playbooks":[]}`
		switch {
		case strings.Contains(string(body), "selfimprove-ping"):
			content = `{"skip":true,"reason":"ok"}`
		case strings.Contains(string(body), "Summarize the closed session range"):
			content = "Compact summary of the closed session range."
		case strings.Contains(string(body), "sequence="):
			content = `{"facts":[]}`
		}
		respObj := map[string]any{
			"id":     "chatcmpl-zero-yaml",
			"object": "chat.completion",
			"choices": []any{
				map[string]any{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": content},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respObj)
	}))
	defer srv.Close()

	baseCfg := appconfig.Default()
	liveCfg := &atomic.Pointer[appconfig.Config]{}
	liveCfg.Store(&baseCfg)
	liveModelFn := func() (model.Config, map[string]model.ModelRoute) {
		cur := liveCfg.Load()
		return cur.Models, cur.ModelRoutes
	}

	agentReg, err := auraagent.Build(nil, nil, nil, nil, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	modelReg, err := model.NewRegistry(ctx, &model.RegistryOptions{
		Logger: slog.New(slog.DiscardHandler),
		Models: model.Default(),
	})
	if err != nil {
		t.Fatalf("model.NewRegistry: %v", err)
	}
	sharedVault := secret.New()

	budgetedSrc := newBudgetedModelSource(modelReg, nil, liveModelFn, &usage.Attribution{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolChat,
	}, slog.New(slog.DiscardHandler))
	consSvc, err := buildMemoryConsolidation(&baseCfg, liveCfg, db, budgetedSrc, nil, sharedVault, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("buildMemoryConsolidation: %v", err)
	}
	memMod, err := memory.New(ctx, &memory.Deps{
		Config:          baseCfg.Memory,
		DB:              db,
		Sessions:        turnstore.NewSessionService(db),
		Scopes:          agentReg,
		Secrets:         sharedVault,
		Models:          modelReg,
		ModelConfig:     &baseCfg.Models,
		ModelRoutes:     baseCfg.ModelRoutes,
		LiveModelConfig: liveModelFn,
		Consolidation:   consSvc,
		Logger:          slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
	}
	if memMod.SummaryLoop() == nil {
		t.Fatal("memory SummaryLoop() must remain non-nil on Zero-YAML boot so it activates after hot reload")
	}

	profMod, err := profile.New(ctx, &profile.Deps{
		Config:          *baseCfg.Profile,
		DB:              db,
		Sessions:        turnstore.NewSessionService(db),
		Events:          turnstore.NewEventStore(db),
		Scopes:          agentReg,
		Models:          modelReg,
		ModelConfig:     baseCfg.Models,
		ModelRoutes:     baseCfg.ModelRoutes,
		LiveModelConfig: func() (model.Config, model.Routes) { mc, mr := liveModelFn(); return mc, mr },
		Scanner:         sharedVault,
		Logger:          slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("profile.New: %v", err)
	}
	if profMod.Extractor() == nil {
		t.Fatal("profile Extractor() must remain non-nil on Zero-YAML boot so it activates after hot reload")
	}

	siModels := &selfImproveModelsAdapter{
		cfg:     &baseCfg,
		liveCfg: liveCfg,
		models:  budgetedSrc,
	}

	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	coordinator := buildReloadCoordinator(&configControlWiring{
		liveCfg:  liveCfg,
		modelReg: modelReg,
		db:       db,
		logger:   slog.New(slog.DiscardHandler),
	}, sharedVault)
	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
		Store:         ccStore,
		Reload:        coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	admin := newTestAdminSigner(t, "dev-zero-yaml-models")

	t.Setenv("AURA_TEST_CUSTOM_KEY", "sk-custom-zero-yaml-key")
	patch := map[string]any{
		"models": map[string]any{
			"definitions": map[string]any{
				"custom_aux": map[string]any{
					"protocol":    model.ProtocolOpenAIChatCompat,
					"model":       "gpt-custom-aux",
					"base_url":    srv.URL + "/v1",
					"api_key_ref": "env://AURA_TEST_CUSTOM_KEY",
					"capabilities": map[string]any{
						"egress_zone":    model.EgressZoneLocal,
						"streaming":      false,
						"context_tokens": 8192,
						"tokenizer":      "cl100k_base",
					},
				},
			},
		},
		"model_routes": map[string]any{
			"auxiliary": map[string]any{
				"candidates": []any{"custom_aux"},
			},
			"primary": map[string]any{
				"candidates": []any{"custom_aux"},
			},
		},
	}
	if _, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        patch,
		UnlockProof:  admin.proof(t, svc, configcontrol.ActionConfigApply, 0, patch),
	}); err != nil {
		t.Fatalf("Apply custom model patch: %v", err)
	}

	siRes, err := siModels.InvokeZeroTool(ctx, &selfimprove.ModelCallRequest{
		ProposalID: "prop-1",
		Prompt:     "selfimprove-ping",
		MaxTokens:  64,
	})
	if err != nil {
		t.Fatalf("selfImproveModelsAdapter.InvokeZeroTool after hot reload: %v", err)
	}
	if !strings.Contains(siRes.Text, `"skip":true`) {
		t.Fatalf("unexpected selfImprove response: %q", siRes.Text)
	}

	lazyCons := &lazyConsolidationCaller{
		liveCfg: liveCfg,
		cfg:     &baseCfg,
		models:  budgetedSrc,
	}
	if _, err := lazyCons.Extract(ctx, &memoryconsolidation.ExtractionInput{
		OwnerID: principal.OwnerID,
		AgentID: auraagent.DefaultID,
		Episodes: []memoryconsolidation.Episode{{
			ID:      "ep-1",
			Content: "Owner prefers Go 1.26.",
		}},
	}); err != nil {
		t.Fatalf("lazyConsolidationCaller.Extract after hot reload: %v", err)
	}

	mc, mr := liveModelFn()
	sumModel, summarizer := memory.BuildSummary(ctx, &mc, mr, modelReg, slog.New(slog.DiscardHandler), nil)
	if sumModel == nil || summarizer == nil {
		t.Fatal("memory.BuildSummary returned nil after model hot reload")
	}
	summaryText, err := summarizer.Summarize(ctx, &memory.SummaryPrompt{
		MaxTokens: 128,
		Documents: []memory.RecallDocument{{FromSequence: 1, ToSequence: 2, Trust: "trusted", Content: "User discussed Aura."}},
	})
	if err != nil || !strings.Contains(summaryText, "Compact summary") {
		t.Fatalf("memory summarizer after hot reload = (%q, %v)", summaryText, err)
	}

	profCaller, ok, err := profile.ResolveConsolidationCaller(ctx, mc, mr, budgetedSrc)
	if err != nil || !ok || profCaller == nil {
		t.Fatalf("profile.ResolveConsolidationCaller after hot reload = (ok=%v, err=%v)", ok, err)
	}
	if requestCount.Load() < 3 {
		t.Fatalf("expected at least 3 live model requests after hot reload, got %d", requestCount.Load())
	}
}

func TestKnowledgeBaseActivatesAndUpdatesScopesOnPersonaHotReload(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "aura.db")
	db := openMigratedTestDB(t, dbPath)

	cfg := appconfig.Default()
	liveCfg := &atomic.Pointer[appconfig.Config]{}
	liveCfg.Store(&cfg)
	sharedVault := secret.New()

	kbMod, err := knowledge.New(ctx, &knowledge.ModuleDeps{
		Config:  cfg.Knowledge,
		DBPath:  dbPath,
		DB:      db,
		Scopes:  nil,
		Secrets: &knowledgeSecrets{liveCfg: liveCfg, cfg: &cfg, vault: sharedVault},
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("knowledge.New with zero scopes: %v", err)
	}
	defer func() { _ = kbMod.Close() }()

	if len(kbMod.Tools()) != 2 || kbMod.Retriever() == nil {
		t.Fatalf("knowledge module should expose kb_search/kb_read even with zero initial scopes: tools=%d", len(kbMod.Tools()))
	}

	agentReg, err := auraagent.Build(nil, nil, nil, nil, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	coordinator := buildReloadCoordinator(&configControlWiring{
		liveCfg:      liveCfg,
		agentReg:     agentReg,
		knowledgeMod: kbMod,
	}, sharedVault)
	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
		Store:         ccStore,
		Reload:        coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	admin := newTestAdminSigner(t, "dev-kb-reload")

	patch := map[string]any{
		"agents": map[string]any{
			"definitions": []any{
				map[string]any{
					"id":           "aura",
					"name":         "Aura",
					"description":  "Assistant with handbook scope",
					"soul":         "You are Aura.",
					"tools_policy": "none",
					"knowledge":    []any{"handbook"},
				},
			},
		},
	}
	if _, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        patch,
		Reason:       "attach knowledge collection via tier1 persona reload",
	}); err != nil {
		t.Fatalf("Apply persona knowledge patch: %v", err)
	}

	scopes := kbMod.Scopes()
	if len(scopes) == 0 || !slices.Contains(scopes[0].Collections, "handbook") {
		t.Fatalf("knowledge scopes after persona hot reload = %+v, want collection handbook", scopes)
	}
}

func TestUnrelatedConfigHotReloadPreservesSelfImproveRuntimeState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openMigratedTestDB(t, filepath.Join(t.TempDir(), "aura.db"))

	var logBuf bytes.Buffer
	logCtrl, err := logging.NewController("info", "text", &logBuf)
	if err != nil {
		t.Fatalf("logging.NewController: %v", err)
	}

	siCfg := selfimprove.Default()
	siCfg.Enabled = true
	siCfg.Zones.Skills = selfimprove.LevelAutoIfProven
	siMod, err := selfimprove.New(&selfimprove.Deps{
		DB:     db,
		Config: &siCfg,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}

	if _, err := siMod.Store().UpdateState(ctx, func(cur *selfimprove.State) error {
		cur.Enabled = false
		cur.Paused = true
		cur.PauseReason = "owner paused at runtime"
		cur.ZoneLevels[selfimprove.ZoneSkills] = selfimprove.LevelOff
		return nil
	}); err != nil {
		t.Fatalf("UpdateState: %v", err)
	}

	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	coordinator := buildReloadCoordinator(&configControlWiring{
		logCtrl:        logCtrl,
		selfImproveMod: siMod,
	}, secret.New())
	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\nself_improvement:\n  enabled: true\n  zones:\n    skills: auto_if_proven\n"),
		Store:         ccStore,
		Reload:        coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	admin := newTestAdminSigner(t, "dev-si-preserve")

	res, err := svc.Apply(ctx, admin.dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch: map[string]any{
			"logging": map[string]any{
				"level": "debug",
			},
		},
		Reason: "unrelated logging level update",
	})
	if err != nil {
		t.Fatalf("Apply logging patch: %v", err)
	}
	if logCtrl.Level() != slog.LevelDebug {
		t.Fatalf("logging level = %v, want debug", logCtrl.Level())
	}
	if slices.Contains(res.ReloadedSubsystems, "self_improvement") {
		t.Fatalf("unrelated logging patch should not reload self_improvement: %v", res.ReloadedSubsystems)
	}

	stAfter, err := siMod.Store().GetState(ctx)
	if err != nil {
		t.Fatalf("GetState after unrelated reload: %v", err)
	}
	if stAfter.Enabled || !stAfter.Paused || stAfter.ZoneLevels[selfimprove.ZoneSkills] != selfimprove.LevelOff {
		t.Fatalf("runtime self_improvement state was clobbered by unrelated reload: %+v", stAfter)
	}
}
