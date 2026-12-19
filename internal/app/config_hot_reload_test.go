package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/broadcast"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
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
					"id":          "aura",
					"name":        "Aura Hot",
					"description": "Hot-reloaded personal assistant",
					"soul":        "You are Aura hot-reloaded.",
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
