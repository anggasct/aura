package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
)

type stubReloadHook struct {
	name      string
	applied   []*Config
	applyFunc func(ctx context.Context, cfg *Config) error
}

func (h *stubReloadHook) Name() string { return h.name }

func (h *stubReloadHook) ApplyConfig(ctx context.Context, cfg *Config) error {
	h.applied = append(h.applied, cfg)
	if h.applyFunc != nil {
		return h.applyFunc(ctx, cfg)
	}
	return nil
}

func TestControlPlaneForbidsNewFileSecretRefsAcrossSectionsAndScopes(t *testing.T) {
	tmpDir := t.TempDir()
	existingKeyFile := filepath.Join(tmpDir, "existing-router9.key")
	if err := os.WriteFile(existingKeyFile, []byte("sk-existing-legacy-secret\n"), 0o600); err != nil {
		t.Fatalf("write existing key file: %v", err)
	}

	baseYAML := `version: 1
models:
  providers:
    router9:
      protocol: openai_chat_compat
      base_url: https://router9.example/v1
      auth_scheme: bearer
      api_key_ref: file://` + existingKeyFile + `
      session_behavior: none
  definitions:
    primary:
      provider: router9
      model: gpt-4.1
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
    auxiliary:
      provider: router9
      model: gpt-4.1-mini
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
`
	svc, _, _ := newDiscoveryTestService(t, baseYAML)
	dev, _ := newTestOwnerDeviceAndSigner(t, svc)

	newKeyFile := filepath.Join(tmpDir, "new-secret.key")
	if err := os.WriteFile(newKeyFile, []byte("sk-new-secret\n"), 0o600); err != nil {
		t.Fatalf("write new key file: %v", err)
	}
	newFileURI := "file://" + newKeyFile

	patches := []struct {
		name  string
		patch map[string]any
	}{
		{
			name: "models provider api_key_ref",
			patch: map[string]any{
				"models": map[string]any{
					"providers": map[string]any{
						"custom": map[string]any{
							"protocol":         "openai_chat_compat",
							"base_url":         "https://custom.example/v1",
							"auth_scheme":      "bearer",
							"api_key_ref":      newFileURI,
							"session_behavior": "none",
						},
					},
				},
			},
		},
		{
			name: "models provider modified existing file ref",
			patch: map[string]any{
				"models": map[string]any{
					"providers": map[string]any{
						"router9": map[string]any{
							"api_key_ref": newFileURI,
						},
					},
				},
			},
		},
		{
			name: "models definition api_key_ref",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"secondary": map[string]any{
							"provider":    "router9",
							"model":       "gpt-4.1-mini",
							"api_key_ref": newFileURI,
							"capabilities": map[string]any{
								"context_tokens": 128000,
								"tokenizer":      "o200k_base",
							},
						},
					},
				},
			},
		},
		{
			name: "channels discord bot_token_ref",
			patch: map[string]any{
				"channels": map[string]any{
					"discord": map[string]any{
						"accounts": []any{
							map[string]any{
								"name":          "main",
								"bot_token_ref": newFileURI,
							},
						},
					},
				},
			},
		},
		{
			name: "channels telegram bot_token_ref",
			patch: map[string]any{
				"channels": map[string]any{
					"telegram": map[string]any{
						"accounts": []any{
							map[string]any{
								"name":          "main",
								"bot_token_ref": newFileURI,
							},
						},
					},
				},
			},
		},
		{
			name: "speech provider credential_ref",
			patch: map[string]any{
				"speech": map[string]any{
					"providers": map[string]any{
						"openai": map[string]any{
							"credential_ref": newFileURI,
						},
					},
				},
			},
		},
		{
			name: "smarthome token_ref",
			patch: map[string]any{
				"smarthome": map[string]any{
					"token_ref": newFileURI,
				},
			},
		},
		{
			name: "purchases issuer api_key_ref",
			patch: map[string]any{
				"purchases": map[string]any{
					"issuer": map[string]any{
						"api_key_ref": newFileURI,
					},
				},
			},
		},
		{
			name: "diagnostics sentry_dsn_ref",
			patch: map[string]any{
				"diagnostics": map[string]any{
					"sentry_dsn_ref": newFileURI,
				},
			},
		},
	}

	scopes := []string{"", MeshScopeGlobal, MeshScopeNodeLocal}
	for _, tc := range patches {
		for _, scope := range scopes {
			t.Run(tc.name+"/scope="+scope, func(t *testing.T) {
				if _, err := svc.Validate(t.Context(), appchannel.ConfigValidateRequest{
					BaseRevision: 0,
					Patch:        tc.patch,
					MeshScope:    scope,
				}); !fault.HasCode(err, configcontrol.ErrorCodeFileSecretRefForbidden) {
					t.Fatalf("Validate(%s, %q) = %v, want %s", tc.name, scope, err, configcontrol.ErrorCodeFileSecretRefForbidden)
				}
				if _, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
					BaseRevision: 0,
					Patch:        tc.patch,
					MeshScope:    scope,
				}); !fault.HasCode(err, configcontrol.ErrorCodeFileSecretRefForbidden) {
					t.Fatalf("Apply(%s, %q) = %v, want %s", tc.name, scope, err, configcontrol.ErrorCodeFileSecretRefForbidden)
				}
			})
		}
	}

	importYAML := "version: 1\nsmarthome:\n  token_ref: " + newFileURI + "\n"
	if _, err := svc.ImportYAML(t.Context(), dev, appchannel.ConfigImportRequest{
		BaseRevision: 0,
		YAML:         importYAML,
		MeshScope:    MeshScopeNodeLocal,
	}); !fault.HasCode(err, configcontrol.ErrorCodeFileSecretRefForbidden) {
		t.Fatalf("ImportYAML with new file:// ref = %v, want %s", err, configcontrol.ErrorCodeFileSecretRefForbidden)
	}

	unrelatedPatch := map[string]any{
		"usage": map[string]any{
			"daily_budget_micros": 25000000,
		},
	}
	rawPlan, err := svc.Validate(t.Context(), appchannel.ConfigValidateRequest{
		BaseRevision: 0,
		Patch:        unrelatedPatch,
	})
	if err != nil {
		t.Fatalf("unrelated Validate on host with unchanged legacy file:// ref failed: %v", err)
	}
	plan, ok := rawPlan.(*PatchPlan)
	if !ok || !plan.Valid {
		t.Fatalf("unrelated Validate plan = %+v, want Valid=true", rawPlan)
	}
	applied, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        unrelatedPatch,
	})
	if err != nil || applied.ActiveRevision != 1 {
		t.Fatalf("unrelated Apply on host with unchanged legacy file:// ref: err=%v res=%+v", err, applied)
	}
}

func TestLegacyFileSecretScannerDeduplicatesFlagsStatusesAndNeverLeaksPlaintext(t *testing.T) {
	tmpDir := t.TempDir()
	sharedCanary := "sk-shared-canary-never-leak-9911"
	discordCanary := "discord-bot-canary-never-leak-2233"

	sharedPath := filepath.Join(tmpDir, "router9-api-key")
	if err := os.WriteFile(sharedPath, []byte(sharedCanary+"\n"), 0o600); err != nil {
		t.Fatalf("write shared key: %v", err)
	}
	discordPath := filepath.Join(tmpDir, "discord-bot-token")
	if err := os.WriteFile(discordPath, []byte(discordCanary+"\n"), 0o600); err != nil {
		t.Fatalf("write discord key: %v", err)
	}
	missingPath := filepath.Join(tmpDir, "missing-telegram-token")
	targetPath := filepath.Join(tmpDir, "real-target.key")
	if err := os.WriteFile(targetPath, []byte("secret-symlink-target\n"), 0o600); err != nil {
		t.Fatalf("write symlink target: %v", err)
	}
	symlinkPath := filepath.Join(tmpDir, "symlink-key")
	if err := os.Symlink(targetPath, symlinkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	bigPath := filepath.Join(tmpDir, "oversized-key")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("x", maxLegacySecretFileBytes+16)), 0o600); err != nil {
		t.Fatalf("write oversized key: %v", err)
	}

	baseYAML := `version: 1
models:
  providers:
    router9:
      protocol: openai_chat_compat
      base_url: https://router9.example/v1
      auth_scheme: bearer
      api_key_ref: file://` + sharedPath + `
      session_behavior: none
  definitions:
    primary:
      provider: router9
      model: gpt-4.1
      api_key_ref: file://` + sharedPath + `
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
    auxiliary:
      provider: router9
      model: gpt-4.1-mini
      api_key_ref: file://` + sharedPath + `
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
channels:
  discord:
    accounts:
      - name: main
        bot_token_ref: file://` + discordPath + `
  telegram:
    accounts:
      - name: main
        bot_token_ref: file://` + missingPath + `
smarthome:
  token_ref: file://` + symlinkPath + `
purchases:
  issuer:
    api_key_ref: file://` + bigPath + `
`
	svc, _, _ := newDiscoveryTestService(t, baseYAML)

	res, err := svc.ListLegacySecrets(t.Context())
	if err != nil {
		t.Fatalf("ListLegacySecrets: %v", err)
	}
	if res.Count != 5 || len(res.Items) != 5 {
		t.Fatalf("ListLegacySecrets count = %d (items=%+v), want 5 deduplicated entries", res.Count, res.Items)
	}

	rawJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal legacy response: %v", err)
	}
	bodyStr := string(rawJSON)
	for _, canary := range []string{sharedCanary, discordCanary, "secret-symlink-target"} {
		if strings.Contains(bodyStr, canary) {
			t.Fatalf("legacy scanner leaked secret canary %q in response", canary)
		}
	}

	byBase := map[string]appchannel.LegacyFileSecretItem{}
	for _, item := range res.Items {
		byBase[item.Basename] = item
	}
	shared := byBase["router9-api-key"]
	if shared.Status != legacyStatusReady || len(shared.ConfigPaths) != 3 || shared.SuggestedVaultName != "router9_api_key" || len(shared.ContentSHA256) != 64 || !strings.HasPrefix(shared.FileFingerprint, "sha256:") {
		t.Fatalf("shared item = %+v", shared)
	}
	if byBase["discord-bot-token"].Status != legacyStatusReady || byBase["discord-bot-token"].TestKind != "channel" || byBase["discord-bot-token"].TestProvider != "discord" {
		t.Fatalf("discord item = %+v", byBase["discord-bot-token"])
	}
	if byBase["missing-telegram-token"].Status != legacyStatusMissing {
		t.Fatalf("missing item status = %q, want %q", byBase["missing-telegram-token"].Status, legacyStatusMissing)
	}
	if byBase["symlink-key"].Status != legacyStatusSymlink {
		t.Fatalf("symlink item status = %q, want %q", byBase["symlink-key"].Status, legacyStatusSymlink)
	}
	if byBase["oversized-key"].Status != legacyStatusTooLarge {
		t.Fatalf("oversized item status = %q, want %q", byBase["oversized-key"].Status, legacyStatusTooLarge)
	}

	lockedYAML := "version: 1\nconfig_mode: gitops_locked\nsmarthome:\n  token_ref: file://" + sharedPath + "\n"
	lockedSvc, _, _ := newDiscoveryTestService(t, lockedYAML)
	lockedRes, err := lockedSvc.ListLegacySecrets(t.Context())
	if err != nil {
		t.Fatalf("ListLegacySecrets(gitops_locked): %v", err)
	}
	if lockedRes.Count != 1 || !lockedRes.Items[0].Locked || lockedRes.Items[0].Status != legacyStatusLockedYAML {
		t.Fatalf("gitops_locked item = %+v, want locked_by_yaml", lockedRes.Items)
	}
}

func TestLegacySecretAtomicBiometricMigrationAndSafetyGuards(t *testing.T) {
	const modelSecretCanary = "sk-router9-migrate-canary-7788"
	var gotAuth string
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1","context_length":128000}]}`))
	}))
	defer modelSrv.Close()

	tmpDir := t.TempDir()
	routerKeyFile := filepath.Join(tmpDir, "router9-api-key")
	if err := os.WriteFile(routerKeyFile, []byte(modelSecretCanary+"\n"), 0o600); err != nil {
		t.Fatalf("write router key: %v", err)
	}
	symlinkTarget := filepath.Join(tmpDir, "sym-target")
	if err := os.WriteFile(symlinkTarget, []byte("sym-secret\n"), 0o600); err != nil {
		t.Fatalf("write symlink target: %v", err)
	}
	symlinkFile := filepath.Join(tmpDir, "sym-key")
	if err := os.Symlink(symlinkTarget, symlinkFile); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	baseYAML := `version: 1
models:
  providers:
    router9:
      protocol: openai_chat_compat
      base_url: ` + modelSrv.URL + `/v1
      auth_scheme: bearer
      api_key_ref: file://` + routerKeyFile + `
      session_behavior: none
  definitions:
    primary:
      provider: router9
      model: gpt-4.1
      api_key_ref: file://` + routerKeyFile + `
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
        egress_zone: local
    auxiliary:
      provider: router9
      model: gpt-4.1-mini
      api_key_ref: file://` + routerKeyFile + `
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
        egress_zone: local
smarthome:
  token_ref: file://` + symlinkFile + `
`
	svc, secretStore, memVault := newDiscoveryTestService(t, baseYAML)
	cleanupResolver := secret.RegisterVaultResolver(func(name string) (string, error) {
		return secretStore.Get(t.Context(), name)
	})
	defer cleanupResolver()

	modelReg, err := model.NewRegistry(t.Context(), &model.RegistryOptions{Models: model.Default()})
	if err != nil {
		t.Fatalf("model.NewRegistry: %v", err)
	}
	reloadHook := &stubReloadHook{
		name: "models",
		applyFunc: func(ctx context.Context, cfg *Config) error {
			return modelReg.Reload(ctx, &model.RegistryOptions{Models: cfg.Models, Routes: cfg.ModelRoutes})
		},
	}
	svc.reload = NewReloadCoordinator(reloadHook)

	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	legacyRes, err := svc.ListLegacySecrets(t.Context())
	if err != nil {
		t.Fatalf("ListLegacySecrets: %v", err)
	}
	var routerItem, symItem appchannel.LegacyFileSecretItem
	for _, it := range legacyRes.Items {
		switch it.Basename {
		case "router9-api-key":
			routerItem = it
		case "sym-key":
			symItem = it
		}
	}

	itemsReq := []appchannel.SecretMigrateItemRequest{
		{
			SourceID:              routerItem.SourceID,
			TargetVaultName:       "router9_api_key",
			MeshScope:             MeshScopeGlobal,
			ExpectedContentSHA256: routerItem.ContentSHA256,
		},
	}

	if _, err := svc.MigrateLegacySecrets(t.Context(), dev, &appchannel.SecretMigrateRequest{
		BaseRevision: 0,
		Items:        itemsReq,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("migrate without unlock_proof = %v, want %s", err, configcontrol.ErrorCodeUnlockRequired)
	}

	bogusItems := []appchannel.SecretMigrateItemRequest{
		{
			SourceID:              "leg_0000000000000000",
			TargetVaultName:       "arbitrary_key",
			MeshScope:             MeshScopeGlobal,
			ExpectedContentSHA256: strings.Repeat("a", 64),
		},
	}
	if _, err := svc.MigrateLegacySecrets(t.Context(), dev, &appchannel.SecretMigrateRequest{
		BaseRevision: 0,
		Items:        bogusItems,
		UnlockProof:  signProof(configcontrol.ActionSecretWrite, 0, CanonicalSecretMigratePayload(0, bogusItems)),
	}); !fault.HasCode(err, configcontrol.ErrorCodeLegacySecretNotFound) {
		t.Fatalf("migrate unconfigured source_id = %v, want %s", err, configcontrol.ErrorCodeLegacySecretNotFound)
	}

	symItems := []appchannel.SecretMigrateItemRequest{
		{
			SourceID:              symItem.SourceID,
			TargetVaultName:       "sym_vault",
			MeshScope:             MeshScopeGlobal,
			ExpectedContentSHA256: strings.Repeat("b", 64),
		},
	}
	if _, err := svc.MigrateLegacySecrets(t.Context(), dev, &appchannel.SecretMigrateRequest{
		BaseRevision: 0,
		Items:        symItems,
		UnlockProof:  signProof(configcontrol.ActionSecretWrite, 0, CanonicalSecretMigratePayload(0, symItems)),
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("migrate symlink = %v, want %s", err, configcontrol.ErrorCodeInvalidArgument)
	}

	wrongSHAItems := []appchannel.SecretMigrateItemRequest{
		{
			SourceID:              routerItem.SourceID,
			TargetVaultName:       "router9_api_key",
			MeshScope:             MeshScopeGlobal,
			ExpectedContentSHA256: strings.Repeat("f", 64),
		},
	}
	if _, err := svc.MigrateLegacySecrets(t.Context(), dev, &appchannel.SecretMigrateRequest{
		BaseRevision: 0,
		Items:        wrongSHAItems,
		UnlockProof:  signProof(configcontrol.ActionSecretWrite, 0, CanonicalSecretMigratePayload(0, wrongSHAItems)),
	}); !fault.HasCode(err, configcontrol.ErrorCodeLegacySecretChanged) {
		t.Fatalf("migrate TOCTOU mismatch = %v, want %s", err, configcontrol.ErrorCodeLegacySecretChanged)
	}

	validProof := signProof(configcontrol.ActionSecretWrite, 0, CanonicalSecretMigratePayload(0, itemsReq))
	migRes, err := svc.MigrateLegacySecrets(t.Context(), dev, &appchannel.SecretMigrateRequest{
		BaseRevision: 0,
		Items:        itemsReq,
		UnlockProof:  validProof,
	})
	if err != nil {
		t.Fatalf("MigrateLegacySecrets(valid): %v", err)
	}
	if migRes.Revision != 1 || migRes.ActiveRevision != 1 || len(migRes.Migrated) != 1 {
		t.Fatalf("migRes = %+v", migRes)
	}
	m := migRes.Migrated[0]
	if m.TargetVaultName != "router9_api_key" || len(m.ConfigPaths) != 3 || !m.ShredGuidance.YAMLCleanupRequired {
		t.Fatalf("migrated item = %+v", m)
	}
	if m.Connectivity == nil || !m.Connectivity.Tested || !m.Connectivity.OK {
		t.Fatalf("post-migration connectivity = %+v, want tested=true ok=true", m.Connectivity)
	}
	if gotAuth != "Bearer "+modelSecretCanary {
		t.Fatalf("connectivity probe auth = %q, want Bearer canary", gotAuth)
	}
	if len(reloadHook.applied) != 1 {
		t.Fatalf("reload hook called %d times, want 1", len(reloadHook.applied))
	}
	if _, llmErr := modelReg.LLM(t.Context(), "gpt-4.1"); llmErr != nil {
		t.Fatalf("hot-reloaded model.Registry missing gpt-4.1: %v", llmErr)
	}
	if !memVault.Contains(modelSecretCanary) {
		t.Fatal("secret.Vault redaction cache missing migrated canary")
	}

	rawMigJSON, err := json.Marshal(migRes)
	if err != nil {
		t.Fatalf("marshal migRes: %v", err)
	}
	if strings.Contains(string(rawMigJSON), modelSecretCanary) {
		t.Fatal("migration HTTP response leaked secret plaintext")
	}

	revs, err := svc.ListRevisions(t.Context(), 10, 0)
	if err != nil || len(revs) != 1 {
		t.Fatalf("ListRevisions: err=%v len=%d", err, len(revs))
	}
	if !revs[0].BiometricVerified {
		t.Fatal("migration revision was not marked biometric_verified")
	}
	if strings.Contains(revs[0].PatchJSON, modelSecretCanary) || strings.Contains(revs[0].SnapshotJSON, modelSecretCanary) {
		t.Fatal("config_revision JSON leaked secret plaintext")
	}
	if !strings.Contains(revs[0].PatchJSON, "vault://router9_api_key") {
		t.Fatalf("config_revision patch did not rewrite to vault://router9_api_key: %s", revs[0].PatchJSON)
	}
}

func TestMigrateLegacySecretsRejectsDuplicateTargetVaultName(t *testing.T) {
	tmpDir := t.TempDir()
	keyA := filepath.Join(tmpDir, "key-a")
	keyB := filepath.Join(tmpDir, "key-b")
	if err := os.WriteFile(keyA, []byte("secret-a\n"), 0o600); err != nil {
		t.Fatalf("write key-a: %v", err)
	}
	if err := os.WriteFile(keyB, []byte("secret-b\n"), 0o600); err != nil {
		t.Fatalf("write key-b: %v", err)
	}

	baseYAML := `version: 1
smarthome:
  token_ref: file://` + keyA + `
purchases:
  issuer:
    api_key_ref: file://` + keyB + `
`
	svc, secretStore, _ := newDiscoveryTestService(t, baseYAML)
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	legacyRes, err := svc.ListLegacySecrets(t.Context())
	if err != nil || legacyRes.Count != 2 {
		t.Fatalf("ListLegacySecrets: err=%v res=%+v", err, legacyRes)
	}

	dupItems := []appchannel.SecretMigrateItemRequest{
		{
			SourceID:              legacyRes.Items[0].SourceID,
			TargetVaultName:       "shared_target_collision",
			MeshScope:             MeshScopeGlobal,
			ExpectedContentSHA256: legacyRes.Items[0].ContentSHA256,
		},
		{
			SourceID:              legacyRes.Items[1].SourceID,
			TargetVaultName:       "shared_target_collision",
			MeshScope:             MeshScopeGlobal,
			ExpectedContentSHA256: legacyRes.Items[1].ContentSHA256,
		},
	}
	proof := signProof(configcontrol.ActionSecretWrite, 0, CanonicalSecretMigratePayload(0, dupItems))
	if _, err := svc.MigrateLegacySecrets(t.Context(), dev, &appchannel.SecretMigrateRequest{
		BaseRevision: 0,
		Items:        dupItems,
		UnlockProof:  proof,
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("duplicate target_vault_name migrate = %v, want %s", err, configcontrol.ErrorCodeInvalidArgument)
	}
	metas, err := secretStore.List(t.Context())
	if err != nil || len(metas) != 0 {
		t.Fatalf("vault should remain untouched on duplicate target_vault_name, got metas=%+v err=%v", metas, err)
	}
}

func TestLegacyShredRefusesStillReferencedAndShredsUnreferenced(t *testing.T) {
	tmpDir := t.TempDir()
	realDir := filepath.Join(tmpDir, "real-secrets")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatalf("mkdir real-secrets: %v", err)
	}
	aliasDir := filepath.Join(tmpDir, "alias-secrets")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Fatalf("symlink parent dir: %v", err)
	}
	secretFile := filepath.Join(realDir, "old-router9-key")
	aliasSecretFile := filepath.Join(aliasDir, "old-router9-key")
	if err := os.WriteFile(secretFile, []byte("sk-shred-me-canary-12345\n"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	yamlPath := filepath.Join(tmpDir, "aura.yaml")
	yamlWithFileRef := "version: 1\nsmarthome:\n  token_ref: file://" + aliasSecretFile + "\n"
	if err := os.WriteFile(yamlPath, []byte(yamlWithFileRef), 0o600); err != nil {
		t.Fatalf("write aura.yaml: %v", err)
	}

	if _, err := PlanLegacySecretShred(t.Context(), yamlPath, nil, secretFile); !fault.HasCode(err, configcontrol.ErrorCodeLegacySecretStillReferenced) {
		t.Fatalf("PlanLegacySecretShred via symlinked parent alias = %v, want %s", err, configcontrol.ErrorCodeLegacySecretStillReferenced)
	}
	if _, err := PlanLegacySecretShred(t.Context(), yamlPath, nil, aliasSecretFile); !fault.HasCode(err, configcontrol.ErrorCodeLegacySecretStillReferenced) {
		t.Fatalf("PlanLegacySecretShred while referenced in aura.yaml = %v, want %s", err, configcontrol.ErrorCodeLegacySecretStillReferenced)
	}

	if err := os.WriteFile(yamlPath, []byte("version: 1\nsmarthome:\n  token_ref: vault://smarthome_token\n"), 0o600); err != nil {
		t.Fatalf("update aura.yaml: %v", err)
	}

	plan, err := PlanLegacySecretShred(t.Context(), yamlPath, nil, secretFile)
	if err != nil {
		t.Fatalf("PlanLegacySecretShred after removing ref: %v", err)
	}
	if len(plan.Candidates) != 1 || len(plan.Digest) != 64 {
		t.Fatalf("plan = %+v", plan)
	}

	res, err := ExecuteLegacySecretShred(t.Context(), yamlPath, nil, secretFile)
	if err != nil {
		t.Fatalf("ExecuteLegacySecretShred: %v", err)
	}
	if res.Count != 1 || len(res.Shredded) != 1 {
		t.Fatalf("res = %+v, want count=1", res)
	}
	if _, statErr := os.Lstat(secretFile); !os.IsNotExist(statErr) {
		t.Fatalf("shredded file still exists: %v", statErr)
	}
}
