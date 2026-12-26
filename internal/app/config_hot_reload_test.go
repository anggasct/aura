package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/usage"
)

type hotReloadBroadcastChannels struct{}

func (hotReloadBroadcastChannels) Registered(string) bool { return true }

type hotReloadBroadcastItems struct{}

func (hotReloadBroadcastItems) Insert(_ context.Context, rec *broadcast.ItemRecord) (broadcast.ItemRecord, bool, error) {
	return *rec, false, nil
}

func (hotReloadBroadcastItems) CreateDigest(_ context.Context, parent *broadcast.ItemRecord, _ []string) (broadcast.ItemRecord, bool, error) {
	return *parent, false, nil
}

func TestHotReloadModelRegistryAgentRegistryBroadcastUsageAndLogging(t *testing.T) {
	ctx := t.Context()
	db, err := dbsqlite.Open(ctx, ":memory:", dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := dbsqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var logBuf bytes.Buffer
	logCtrl, err := logging.NewController("info", "text", &logBuf)
	if err != nil {
		t.Fatalf("logging.NewController: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Currency:         "USD",
		DailyCapMicros:   10_000_000,
		MonthlyCapMicros: 100_000_000,
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	bcaster, err := broadcast.NewBroadcaster(broadcast.Policy{
		Destinations:   map[string]string{"default": "app"},
		Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
		MaxDigestItems: 20,
		MaxDigestBytes: 4096,
	}, hotReloadBroadcastChannels{}, hotReloadBroadcastItems{}, nil, nil)
	if err != nil {
		t.Fatalf("NewBroadcaster: %v", err)
	}
	agentReg, err := auraagent.Build(nil, nil, nil, nil, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	modelReg, err := model.NewRegistry(ctx, &model.RegistryOptions{
		Logger: logCtrl.Logger(),
		Models: model.Default(),
	})
	if err != nil {
		t.Fatalf("model.NewRegistry: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	kek, err := identity.DeriveSecretVaultKEK()
	if err != nil {
		t.Fatalf("DeriveSecretVaultKEK: %v", err)
	}
	memVault := secret.New()
	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek, Vault: memVault})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	cleanupVault := secret.RegisterVaultResolver(func(name string) (string, error) {
		return secretStore.Get(context.Background(), name)
	})
	defer cleanupVault()

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	coordinator := appconfig.NewReloadCoordinator(
		loggingReloadHook{ctrl: logCtrl},
		usageReloadHook{ledger: ledger},
		broadcastReloadHook{broadcaster: bcaster},
		agentReloadHook{registry: agentReg},
		modelReloadHook{registry: modelReg, logger: logCtrl.Logger()},
	)

	restarted := false
	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\nlogging:\n  level: info\n  format: text\n"),
		Store:         store,
		Secrets:       secretStore,
		Reload:        coordinator,
		RestartFunc: func(context.Context) error {
			restarted = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:             "dev987654321",
		OwnerID:        "owner-1",
		PrincipalID:    "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityConfigAdmin},
	}

	signProof := func(actionKind string, baseRev int64, payload any) *configcontrol.UnlockProof {
		t.Helper()
		sha, shaErr := configcontrol.CanonicalSHA256(payload)
		if shaErr != nil {
			t.Fatalf("CanonicalSHA256: %v", shaErr)
		}
		ch, chErr := svc.IssueChallenge(ctx, dev, appchannel.ConfigChallengeRequest{
			ActionKind:    actionKind,
			BaseRevision:  baseRev,
			PayloadSHA256: sha,
		})
		if chErr != nil {
			t.Fatalf("IssueChallenge: %v", chErr)
		}
		msg, msgErr := configcontrol.BuildConfigApplyMessage(dev.ID, ch.Nonce, baseRev, sha)
		if msgErr != nil {
			t.Fatalf("BuildConfigApplyMessage: %v", msgErr)
		}
		return &configcontrol.UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
		}
	}

	tier1Patch := map[string]any{
		"logging": map[string]any{
			"level":  "debug",
			"format": "json",
		},
		"usage": map[string]any{
			"daily_budget_micros": 25_000_000,
		},
		"broadcast": map[string]any{
			"quiet_hours": map[string]any{
				"enabled": true,
				"start":   "22:00",
				"end":     "07:00",
			},
		},
		"agents": map[string]any{
			"definitions": []any{
				map[string]any{
					"id":           "aura",
					"name":         "Aura Hot",
					"description":  "Hot-reloaded personal assistant",
					"soul":         "You are Aura hot-reloaded.",
					"tools_policy": "none",
					"limits": map[string]any{
						"budget_tokens": 32768,
					},
				},
			},
		},
	}

	applyRes, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        tier1Patch,
		Reason:       "hot reload test",
	})
	if err != nil {
		t.Fatalf("Apply Tier 1: %v", err)
	}
	if applyRes.Revision != 1 || applyRes.RestartRequired {
		t.Fatalf("unexpected applyRes: %+v", applyRes)
	}
	if logCtrl.Level() != slog.LevelDebug || logCtrl.Format() != "json" {
		t.Fatalf("logging not hot-reloaded: level=%v format=%q", logCtrl.Level(), logCtrl.Format())
	}
	if st, err := ledger.Status(ctx); err != nil || st.DailyCapMicros != 25_000_000 {
		t.Fatalf("usage ledger not hot-reloaded: st=%+v err=%v", st, err)
	}
	if pol := bcaster.PolicySnapshot(); !pol.Quiet.Enabled {
		t.Fatal("broadcast quiet hours not hot-reloaded")
	}
	if def, ok := agentReg.Lookup("aura"); !ok || def.Limits.BudgetTokens != 32768 || def.Instructions != "You are Aura hot-reloaded." {
		t.Fatalf("agent registry not hot-reloaded: ok=%v def=%+v", ok, def)
	}

	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        map[string]any{"logging": map[string]any{"level": "warn"}},
	}); !fault.HasCode(err, configcontrol.ErrorCodeRevisionConflict) {
		t.Fatalf("stale base_revision err = %v, want config_revision_conflict", err)
	}

	secretWriteReq := appchannel.SecretWriteRequest{
		Name:      "openai_api_key",
		Value:     "sk-vault-canary-e2e-777",
		MeshScope: configcontrol.MeshScopeGlobal,
	}
	if _, err := svc.PutSecret(ctx, dev, secretWriteReq); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("PutSecret without proof = %v, want config_unlock_required", err)
	}
	secretWriteReq.UnlockProof = signProof(configcontrol.ActionSecretWrite, 1, map[string]any{
		"name":       secretWriteReq.Name,
		"mesh_scope": secretWriteReq.MeshScope,
	})
	meta, err := svc.PutSecret(ctx, dev, secretWriteReq)
	if err != nil || !meta.Configured {
		t.Fatalf("PutSecret with proof = %+v, %v", meta, err)
	}

	exported, expRev, err := svc.ExportYAML(ctx)
	if err != nil || expRev != 1 {
		t.Fatalf("ExportYAML = rev %d, %v", expRev, err)
	}
	if strings.Contains(string(exported), "sk-vault-canary-e2e-777") {
		t.Fatal("ExportYAML leaked raw vault secret")
	}

	tier2Patch := map[string]any{
		"server": map[string]any{"port": 8290},
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 1,
		Patch:        tier2Patch,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("Tier 2 apply without proof = %v, want config_unlock_required", err)
	}
	tier2Res, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 1,
		Patch:        tier2Patch,
		UnlockProof:  signProof(configcontrol.ActionConfigApply, 1, tier2Patch),
	})
	if err != nil {
		t.Fatalf("Tier 2 apply with proof: %v", err)
	}
	if !tier2Res.RestartRequired || !tier2Res.PendingRestart || !tier2Res.BiometricVerified {
		t.Fatalf("unexpected tier2Res: %+v", tier2Res)
	}

	if _, err := svc.Restart(ctx, dev, appchannel.SystemRestartRequest{Reason: "apply port"}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("Restart without proof = %v, want config_unlock_required", err)
	}
	if _, err := svc.Restart(ctx, dev, appchannel.SystemRestartRequest{
		Reason: "apply port",
		UnlockProof: signProof(configcontrol.ActionSystemRestart, 2, map[string]any{
			"action": configcontrol.ActionSystemRestart,
			"reason": "apply port",
		}),
	}); err != nil || !restarted {
		t.Fatalf("Restart with proof: err=%v restarted=%v", err, restarted)
	}

	rbRes, err := svc.Rollback(ctx, dev, appchannel.ConfigRollbackRequest{
		BaseRevision:   2,
		TargetRevision: 1,
		Reason:         "revert port",
		UnlockProof: signProof(configcontrol.ActionConfigRollback, 2, map[string]any{
			"action":          configcontrol.ActionConfigRollback,
			"target_revision": int64(1),
			"reason":          "revert port",
		}),
	})
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rbRes.Revision != 3 {
		t.Fatalf("forward rollback revision = %d, want 3", rbRes.Revision)
	}

	if _, err := svc.TestConnection(ctx, dev, &appchannel.TestConnectionRequest{
		BaseURL: "http://169.254.169.254/latest/meta-data/",
	}); err == nil {
		t.Fatal("TestConnection allowed metadata SSRF target")
	}
	if _, err := svc.TestConnection(ctx, dev, &appchannel.TestConnectionRequest{
		BaseURL:              "http://127.0.0.1:11434/api/tags",
		AllowPrivateEndpoint: true,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("TestConnection private endpoint without proof = %v, want config_unlock_required", err)
	}
	if _, err := svc.TestConnection(ctx, dev, &appchannel.TestConnectionRequest{
		Provider:      "openai",
		BaseURL:       "https://attacker.example/v1/models",
		CredentialRef: "vault://openai_api_key",
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("TestConnection custom host + vault ref without proof = %v, want config_unlock_required", err)
	}
	if _, err := svc.TestConnection(ctx, dev, &appchannel.TestConnectionRequest{
		Provider:      "openai",
		CredentialRef: "env://OPENAI_API_KEY",
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("TestConnection env:// credential_ref = %v, want config_invalid_argument", err)
	}

	for id, desc := range appconfig.OperationDescriptors() {
		if strings.HasPrefix(id, "config.apply") ||
			strings.HasPrefix(id, "config.import") ||
			strings.HasPrefix(id, "config.rollback") ||
			strings.HasPrefix(id, "secret") ||
			strings.HasPrefix(id, "system.restart") {
			if desc.Exposure == operation.ExposureAgent {
				t.Fatalf("control-plane operation %q must never have ExposureAgent", id)
			}
		}
	}
}

type hotReloadProactiveNotifier struct{}

func (hotReloadProactiveNotifier) Notify(_ context.Context, _ *proactive.NotifyRequest) (string, error) {
	return "msg-test", nil
}

type failingReloadHook struct {
	fail bool
}

func (h *failingReloadHook) Name() string { return "failing_test_hook" }

func (h *failingReloadHook) ApplyConfig(_ context.Context, _ *appconfig.Config) error {
	if h.fail {
		return errors.New("synthetic reload failure")
	}
	return nil
}

func TestHotReloadSelfImprovementReviewerProactiveResilienceAndPrivacy(t *testing.T) {
	ctx := t.Context()
	db, err := dbsqlite.Open(ctx, ":memory:", dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := dbsqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	siCfg := selfimprove.Default()
	selfImproveMod, err := selfimprove.New(&selfimprove.Deps{
		DB:     db,
		Config: &siCfg,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}

	reviewerMod, err := reviewer.New(&reviewer.Deps{
		DB:     db,
		Config: reviewer.Default(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("reviewer.New: %v", err)
	}

	proactiveMod, err := proactive.New(&proactive.ModuleDeps{
		DB:       db,
		Config:   proactive.Default(),
		Notifier: hotReloadProactiveNotifier{},
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("proactive.New: %v", err)
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		Retry: toolbroker.RetryConfigFromResilience(resilience.DefaultToolRetryConfig()),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	resAlerts := newResilienceAlertBridge(true, nil, nil, logger)
	privDef := privacy.Default()
	privLive := privacy.NewLiveConfig(&privDef)
	privOps, err := privacy.NewOperations(&privacy.OperationDeps{
		Config:     privacy.Default(),
		LiveConfig: privLive,
		Stats:      privacy.NewStats(),
	})
	if err != nil {
		t.Fatalf("privacy.NewOperations: %v", err)
	}
	_ = privOps

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	failHook := &failingReloadHook{}
	coordinator := appconfig.NewReloadCoordinator(
		selfImprovementReloadHook{mod: selfImproveMod},
		reviewerReloadHook{mod: reviewerMod, broker: broker},
		proactiveReloadHook{mod: proactiveMod},
		resilienceReloadHook{broker: broker, alerts: resAlerts},
		privacyReloadHook{live: privLive},
		failHook,
	)

	svc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
		Store:         store,
		Reload:        coordinator,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:             "dev-hot-reload-p1",
		OwnerID:        "owner-1",
		PrincipalID:    "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityConfigAdmin},
	}
	signProof := func(baseRev int64, payload any) *configcontrol.UnlockProof {
		t.Helper()
		sha, shaErr := configcontrol.CanonicalSHA256(payload)
		if shaErr != nil {
			t.Fatalf("CanonicalSHA256: %v", shaErr)
		}
		ch, chErr := svc.IssueChallenge(ctx, dev, appchannel.ConfigChallengeRequest{
			ActionKind:    configcontrol.ActionConfigApply,
			BaseRevision:  baseRev,
			PayloadSHA256: sha,
		})
		if chErr != nil {
			t.Fatalf("IssueChallenge: %v", chErr)
		}
		msg, msgErr := configcontrol.BuildConfigApplyMessage(dev.ID, ch.Nonce, baseRev, sha)
		if msgErr != nil {
			t.Fatalf("BuildConfigApplyMessage: %v", msgErr)
		}
		return &configcontrol.UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
		}
	}

	enableSIPatch := map[string]any{
		"self_improvement": map[string]any{
			"enabled":                    true,
			"max_proposals_per_cycle":    4,
			"per_proposal_budget_micros": int64(750000),
			"cycle_interval":             "12h",
			"zones": map[string]any{
				"skills": selfimprove.LevelAutoIfProven,
			},
		},
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        enableSIPatch,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("enabling self_improvement without proof = %v, want config_unlock_required", err)
	}

	res1, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        enableSIPatch,
		UnlockProof:  signProof(0, enableSIPatch),
		Reason:       "enable self-improvement live",
	})
	if err != nil {
		t.Fatalf("apply self_improvement with proof: %v", err)
	}
	if res1.RestartRequired || !res1.BiometricVerified {
		t.Fatalf("unexpected res1: %+v", res1)
	}
	if got := selfImproveMod.Config(); !got.Enabled || got.MaxProposalsPerCycle != 4 || got.PerProposalBudgetMicros != 750000 || got.Zones.Skills != selfimprove.LevelAutoIfProven {
		t.Fatalf("selfImproveMod.Config() not hot-reloaded: %+v", got)
	}
	siState, err := selfImproveMod.Store().GetState(ctx)
	if err != nil || !siState.Enabled || siState.ZoneLevels[selfimprove.ZoneSkills] != selfimprove.LevelAutoIfProven || siState.CycleIntervalSeconds != 12*3600 {
		t.Fatalf("selfImproveMod state not synced: st=%+v err=%v", siState, err)
	}

	badConfigZonePatch := map[string]any{
		"self_improvement": map[string]any{
			"zones": map[string]any{
				"configuration": selfimprove.LevelAutoIfProven,
			},
		},
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 1,
		Patch:        badConfigZonePatch,
		UnlockProof:  signProof(1, badConfigZonePatch),
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("zones.configuration=auto_if_proven err = %v, want config_invalid_argument", err)
	}

	liveMultiPatch := map[string]any{
		"self_improvement": map[string]any{
			"enabled": false,
			"zones": map[string]any{
				"skills": selfimprove.LevelProposeOnly,
			},
		},
		"reviewer": map[string]any{
			"enabled":               true,
			"advisory_on_escalated": true,
			"max_output_tokens":     1024,
		},
		"proactive": map[string]any{
			"enabled":            true,
			"check_interval":     "15m",
			"morning_brief_time": "08:30",
			"evening_brief_time": "19:30",
			"brief_topics":       []any{"deployments", "calendar"},
			"enabled_sources":    []any{proactive.SourceApprovals, proactive.SourceGoals},
		},
		"resilience": map[string]any{
			"tool_retry": map[string]any{
				"enabled":      true,
				"max_attempts": 5,
			},
			"quarantine_alerts": map[string]any{
				"enabled": false,
			},
		},
		"privacy": map[string]any{
			"egress_scrub": true,
			"custom_terms": []any{"Project Orion"},
		},
	}
	res2, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 1,
		Patch:        liveMultiPatch,
		Reason:       "tier1 live multi-subsystem hot reload",
	})
	if err != nil {
		t.Fatalf("apply liveMultiPatch: %v", err)
	}
	if res2.RestartRequired || res2.BiometricVerified {
		t.Fatalf("expected low-friction hot reload without restart, got %+v", res2)
	}
	if got := selfImproveMod.Config(); got.Enabled || got.Zones.Skills != selfimprove.LevelProposeOnly {
		t.Fatalf("self_improvement tighten failed: %+v", got)
	}
	if got := reviewerMod.Config(); !got.Enabled || got.MaxOutputTokens != 1024 {
		t.Fatalf("reviewer not hot-reloaded: %+v", got)
	}
	proSnap, err := proactiveMod.Service().Status(ctx)
	if err != nil || proSnap == nil || proSnap.State == nil || !proSnap.State.Enabled || proSnap.State.MorningBriefTime != "08:30" || proSnap.State.IntervalSeconds != 900 {
		t.Fatalf("proactive not hot-reloaded: snap=%+v err=%v", proSnap, err)
	}
	if got := broker.RetryPolicy(); !got.Enabled || got.MaxAttempts != 5 {
		t.Fatalf("resilience tool_retry not hot-reloaded: %+v", got)
	}
	if resAlerts.isEnabled() {
		t.Fatal("resilience quarantine_alerts not hot-reloaded to false")
	}
	if got := privLive.Get(); !got.EgressScrub || !slices.Equal(got.CustomTerms, []string{"Project Orion"}) {
		t.Fatalf("privacy not hot-reloaded: %+v", got)
	}

	disablePrivacyPatch := map[string]any{
		"privacy": map[string]any{
			"egress_scrub": false,
		},
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 2,
		Patch:        disablePrivacyPatch,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("disabling privacy.egress_scrub without proof = %v, want config_unlock_required", err)
	}

	failHook.fail = true
	rollbackPatch := map[string]any{
		"proactive": map[string]any{
			"morning_brief_time": "06:00",
		},
		"resilience": map[string]any{
			"tool_retry": map[string]any{
				"max_attempts": 2,
			},
		},
		"privacy": map[string]any{
			"custom_terms": []any{"ShouldRollback"},
		},
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 2,
		Patch:        rollbackPatch,
	}); err == nil {
		t.Fatal("expected Apply to fail when reload hook errors")
	}
	if got := broker.RetryPolicy(); got.MaxAttempts != 5 {
		t.Fatalf("resilience retry policy did not roll back: got %+v, want max_attempts=5", got)
	}
	if got := privLive.Get(); !slices.Equal(got.CustomTerms, []string{"Project Orion"}) {
		t.Fatalf("privacy did not roll back: got %+v", got)
	}
	proSnapAfter, err := proactiveMod.Service().Status(ctx)
	if err != nil || proSnapAfter.State.MorningBriefTime != "08:30" {
		t.Fatalf("proactive did not roll back: snap=%+v err=%v", proSnapAfter, err)
	}

	failHook.fail = false
	var wg sync.WaitGroup
	stopReaders := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopReaders:
				return
			default:
				_ = selfImproveMod.Config()
				_ = reviewerMod.Config()
				_ = proactiveMod.Service().Config()
				_ = broker.RetryPolicy()
				_ = resAlerts.isEnabled()
				_ = privLive.Get()
			}
		}
	}()
	baseRev := res2.ActiveRevision
	for step := range 3 {
		applyRes, applyErr := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
			BaseRevision: baseRev,
			Patch: map[string]any{
				"resilience": map[string]any{
					"tool_retry": map[string]any{
						"max_attempts": step + 2,
					},
				},
			},
		})
		if applyErr != nil {
			close(stopReaders)
			wg.Wait()
			t.Fatalf("concurrent reload step %d (baseRev=%d): %v", step, baseRev, applyErr)
		}
		baseRev = applyRes.ActiveRevision
	}
	close(stopReaders)
	wg.Wait()
}
