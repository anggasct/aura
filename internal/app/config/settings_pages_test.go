package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	yamlv3 "gopkg.in/yaml.v3"
)

func collectSchemaLeafPaths(node map[string]any, prefix string, out *[]string) {
	if node == nil {
		return
	}
	props, hasProps := node["properties"].(map[string]any)
	addl, hasAddl := node["additionalProperties"].(map[string]any)
	items, hasItems := node["items"].(map[string]any)

	if hasProps && len(props) > 0 {
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			child, ok := props[k].(map[string]any)
			if !ok {
				continue
			}
			next := k
			if prefix != "" {
				next = prefix + "." + k
			}
			collectSchemaLeafPaths(child, next, out)
		}
		if hasAddl {
			next := "*"
			if prefix != "" {
				next = prefix + ".*"
			}
			collectSchemaLeafPaths(addl, next, out)
		}
		return
	}
	if hasAddl {
		next := "*"
		if prefix != "" {
			next = prefix + ".*"
		}
		collectSchemaLeafPaths(addl, next, out)
		return
	}
	if hasItems {
		if _, itemHasProps := items["properties"].(map[string]any); itemHasProps {
			collectSchemaLeafPaths(items, prefix+"[]", out)
			return
		}
		if _, itemHasAddl := items["additionalProperties"].(map[string]any); itemHasAddl {
			collectSchemaLeafPaths(items, prefix+"[]", out)
			return
		}
	}
	if prefix != "" {
		*out = append(*out, prefix)
	}
}

func schemaPathExistsInSchema(root map[string]any, dotPath string) bool {
	parts := strings.Split(strings.TrimSpace(dotPath), ".")
	cur := root
	for i, part := range parts {
		if cur == nil {
			return false
		}
		isArray := strings.HasSuffix(part, "[]")
		key := strings.TrimSuffix(part, "[]")
		var next map[string]any
		if key == "*" {
			if addl, ok := cur["additionalProperties"].(map[string]any); ok {
				next = addl
			} else if props, ok := cur["properties"].(map[string]any); ok && len(props) > 0 {
				return i == len(parts)-1
			} else if cur["type"] == "object" {
				return i == len(parts)-1
			} else {
				return false
			}
		} else {
			props, ok := cur["properties"].(map[string]any)
			if !ok {
				if addl, hasAddl := cur["additionalProperties"].(map[string]any); hasAddl {
					next = addl
				} else {
					return false
				}
			} else {
				raw, exists := props[key]
				if !exists {
					return false
				}
				m, ok := raw.(map[string]any)
				if !ok {
					return false
				}
				next = m
			}
		}
		if isArray {
			items, ok := next["items"].(map[string]any)
			if !ok {
				return false
			}
			next = items
		}
		cur = next
	}
	return cur != nil
}

func TestSettingsPagesCoverAllSchemaFields(t *testing.T) {
	t.Parallel()

	schemaBytes, err := Schema()
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(schemaBytes, &root); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}

	var leaves []string
	collectSchemaLeafPaths(root, "", &leaves)
	if len(leaves) == 0 {
		t.Fatal("expected non-empty schema leaf list")
	}

	var missing []string
	for _, leaf := range leaves {
		home, ok := SchemaFieldHome(leaf)
		if !ok || strings.TrimSpace(home) == "" {
			missing = append(missing, leaf)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("schema leaves missing explicit settings placement (%d): %s", len(missing), strings.Join(missing, ", "))
	}

	pages := SettingsPagesCatalog()
	if len(pages) != 7 {
		t.Fatalf("settings page count = %d, want 7", len(pages))
	}
	wantIDs := []string{"general", "safety", "ai", "channels", "sign_in", "voice", "advanced"}
	validRoutes := map[string]bool{}
	for i, page := range pages {
		if page.ID != wantIDs[i] {
			t.Fatalf("page[%d].ID = %q, want %q", i, page.ID, wantIDs[i])
		}
		if page.Order != i+1 {
			t.Fatalf("page[%d].Order = %d, want %d", i, page.Order, i+1)
		}
		if strings.TrimSpace(page.Title) == "" || strings.TrimSpace(page.Route) == "" {
			t.Fatalf("page[%d] has blank title or route: %+v", i, page)
		}
		validRoutes[page.Route] = true
		for _, grp := range page.Groups {
			for _, row := range grp.Rows {
				if strings.TrimSpace(row.ID) == "" || strings.TrimSpace(row.Title) == "" {
					t.Fatalf("blank row metadata in page %s group %s: %+v", page.ID, grp.ID, row)
				}
				if len(row.SearchTerms) == 0 {
					t.Fatalf("row %s missing search_terms", row.ID)
				}
				for _, ptr := range row.Fields {
					dot := jsonPointerToSchemaDotPath(ptr)
					if !schemaPathExistsInSchema(root, dot) {
						t.Fatalf("row %s references unknown schema path %q (%q)", row.ID, ptr, dot)
					}
				}
			}
		}
	}

	ia := SurfaceIAContract()
	if len(ia.SettingsPages) != len(pages) {
		t.Fatalf("SurfaceIAContract.SettingsPages len = %d, want %d", len(ia.SettingsPages), len(pages))
	}
	if len(ia.SettingsGroups) == 0 || len(ia.SettingsDomains) == 0 {
		t.Fatalf("SurfaceIAContract must keep legacy settings_groups and settings_domains alongside settings_pages")
	}

	redirects := SettingsRedirectsCatalog()
	domainSeen := map[string]bool{}
	aliasCount := 0
	for _, r := range redirects {
		if strings.TrimSpace(r.From) == "" || strings.TrimSpace(r.Destination) == "" {
			t.Fatalf("invalid redirect entry: %+v", r)
		}
		if r.From == r.Destination {
			t.Fatalf("redirect loop on %q", r.From)
		}
		if !strings.HasPrefix(r.Destination, "/") {
			t.Fatalf("redirect destination %q must start with /", r.Destination)
		}
		if r.Kind == "legacy_domain" {
			domainSeen[r.From] = true
		}
		if r.Kind == "legacy_alias" {
			aliasCount++
		}
	}
	for _, dom := range ia.SettingsDomains {
		if !domainSeen[dom.ID] {
			t.Fatalf("legacy settings domain %q missing from SettingsRedirectsCatalog", dom.ID)
		}
	}
	if aliasCount < 9 {
		t.Fatalf("legacy alias redirects = %d, want >= 9", aliasCount)
	}
}

func TestLockedByProvenanceYAMLFileLineEnvAndBootstrap(t *testing.T) {
	t.Setenv("AURA_LOGGING_LEVEL", "debug")

	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "aura.yaml")
	baseYAML := strings.Join([]string{
		"version: 1",
		"config_mode: gitops_locked",
		"owner:",
		"  name: Ada",
		"  timezone: UTC",
		"logging:",
		"  level: info",
	}, "\n") + "\n"
	if err := os.WriteFile(yamlPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("write aura.yaml: %v", err)
	}

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:  yamlPath,
		BaseYAMLBytes: []byte(baseYAML),
	})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	ownerName, ok := eff.Provenance["/owner/name"]
	if !ok || ownerName.LockedBy == nil {
		t.Fatalf("/owner/name provenance missing locked_by: %+v", ownerName)
	}
	if ownerName.LockedBy.Kind != "file" || ownerName.LockedBy.File != yamlPath || ownerName.LockedBy.Line != 4 {
		t.Fatalf("/owner/name locked_by = %+v, want kind=file file=%q line=4", ownerName.LockedBy, yamlPath)
	}

	ownerTZ, ok := eff.Provenance["/owner/timezone"]
	if !ok || ownerTZ.LockedBy == nil || ownerTZ.LockedBy.Line != 5 {
		t.Fatalf("/owner/timezone locked_by = %+v, want line=5", ownerTZ.LockedBy)
	}

	logLevel, ok := eff.Provenance["/logging/level"]
	if !ok || logLevel.LockedBy == nil {
		t.Fatalf("/logging/level provenance missing locked_by: %+v", logLevel)
	}
	if logLevel.LockedBy.Kind != "env" || logLevel.LockedBy.EnvVar != "AURA_LOGGING_LEVEL" {
		t.Fatalf("/logging/level locked_by = %+v, want kind=env env_var=AURA_LOGGING_LEVEL", logLevel.LockedBy)
	}

	storagePath, ok := eff.Provenance["/storage/path"]
	if !ok || storagePath.LockedBy == nil || storagePath.LockedBy.Kind != "bootstrap" {
		t.Fatalf("/storage/path locked_by = %+v, want kind=bootstrap", storagePath.LockedBy)
	}
}

func TestOwnerIdentitiesBiometricPin(t *testing.T) {
	t.Parallel()

	if meta := FieldMetaForPath("owner.identities"); meta.Biometric != BiometricAlways {
		t.Fatalf("owner.identities Biometric = %q, want %q", meta.Biometric, BiometricAlways)
	}
	if meta := FieldMetaForPath("owner.identities.telegram"); meta.Biometric != BiometricAlways {
		t.Fatalf("owner.identities.telegram Biometric = %q, want %q", meta.Biometric, BiometricAlways)
	}

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	nameResp, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        map[string]any{"owner": map[string]any{"name": "Ada"}},
	})
	if err != nil {
		t.Fatalf("Apply owner.name without proof failed: %v", err)
	}

	identPatch := map[string]any{
		"owner": map[string]any{
			"identities": []any{"telegram:123456"},
		},
	}
	_, err = svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: nameResp.ActiveRevision,
		Patch:        identPatch,
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("Apply owner.identities without proof = %v, want %s", err, configcontrol.ErrorCodeUnlockRequired)
	}

	proof := signProof(configcontrol.ActionConfigApply, nameResp.ActiveRevision, identPatch)
	applied, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: nameResp.ActiveRevision,
		Patch:        identPatch,
		UnlockProof:  proof,
	})
	if err != nil || applied.ActiveRevision != 2 {
		t.Fatalf("Apply owner.identities with proof = (%+v, %v), want rev 2", applied, err)
	}
}

func TestSpendingLimitProofFormulaRolling24hAcrossWritePaths(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")
	svc.clock = func() time.Time { return now }
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	rev := int64(0)
	applyNoProof := func(patch map[string]any) (*appchannel.ConfigApplyResponse, error) {
		resp, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
			BaseRevision: rev,
			Patch:        patch,
		})
		if err == nil {
			rev = resp.ActiveRevision
		}
		return resp, err
	}

	if _, err := applyNoProof(map[string]any{"usage": map[string]any{"daily_budget_micros": 8000000}}); err != nil {
		t.Fatalf("lowering daily budget 10M->8M must not require proof: %v", err)
	}

	if _, err := applyNoProof(map[string]any{"usage": map[string]any{"daily_budget_micros": 16000000}}); err != nil {
		t.Fatalf("raising daily budget to exact 2x rolling low (8M->16M) must not require proof: %v", err)
	}

	salamiPatch := map[string]any{"usage": map[string]any{"daily_budget_micros": 17000000}}
	_, err := applyNoProof(salamiPatch)
	var unlockErr *appchannel.ConfigUnlockRequiredError
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) || !errorsAsUnlockRequired(err, &unlockErr) {
		t.Fatalf("second raise above 2x 24h low = %v, want ConfigUnlockRequiredError", err)
	}
	if !slices.Contains(unlockErr.BiometricReasons, "budget_limit_increase:usage.daily_budget_micros") {
		t.Fatalf("biometric_reasons = %v, want budget_limit_increase:usage.daily_budget_micros", unlockErr.BiometricReasons)
	}

	removeCapPatch := map[string]any{"usage": map[string]any{"daily_budget_micros": 0}}
	_, err = applyNoProof(removeCapPatch)
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) || !errorsAsUnlockRequired(err, &unlockErr) {
		t.Fatalf("removing daily cap (>0 -> 0) = %v, want ConfigUnlockRequiredError", err)
	}
	if !slices.Contains(unlockErr.BiometricReasons, "budget_limit_increase:usage.daily_budget_micros") {
		t.Fatalf("remove cap biometric_reasons = %v", unlockErr.BiometricReasons)
	}

	proof := signProof(configcontrol.ActionConfigApply, rev, salamiPatch)
	resp, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: rev,
		Patch:        salamiPatch,
		UnlockProof:  proof,
	})
	if err != nil {
		t.Fatalf("Apply with proof after 2x block failed: %v", err)
	}
	rev = resp.ActiveRevision

	if _, err := applyNoProof(map[string]any{
		"usage": map[string]any{
			"proactive_daily_budget_micros": 1000000,
		},
	}); err != nil {
		t.Fatalf("lowering proactive daily budget 2M->1M must be allowed without proof: %v", err)
	}

	poolRaisePatch := map[string]any{
		"usage": map[string]any{
			"proactive_daily_budget_micros": 2500000,
		},
	}
	_, err = applyNoProof(poolRaisePatch)
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) || !errorsAsUnlockRequired(err, &unlockErr) {
		t.Fatalf("pool cap >2x raise = %v, want unlock_required", err)
	}
	if !slices.Contains(unlockErr.BiometricReasons, "budget_limit_increase:usage.proactive_daily_budget_micros") {
		t.Fatalf("pool cap biometric_reasons = %v", unlockErr.BiometricReasons)
	}

	_, err = svc.ImportYAML(t.Context(), dev, appchannel.ConfigImportRequest{
		BaseRevision: rev,
		YAML:         "version: 1\nusage:\n  daily_budget_micros: 50000000\n",
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("ImportYAML raising daily budget >2x without proof = %v, want unlock_required", err)
	}

	lowerTo5M, err := applyNoProof(map[string]any{"usage": map[string]any{"daily_budget_micros": 5000000}})
	if err != nil {
		t.Fatalf("lower daily budget to 5M: %v", err)
	}

	_, err = svc.Rollback(t.Context(), dev, appchannel.ConfigRollbackRequest{
		BaseRevision:   rev,
		TargetRevision: resp.ActiveRevision,
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("Rollback raising daily budget 5M->17M without proof = %v, want unlock_required", err)
	}

	_, err = svc.UndoChange(t.Context(), dev, lowerTo5M.Revision, appchannel.ConfigUndoRequest{})
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("UndoChange raising daily budget 5M->17M without proof = %v, want unlock_required", err)
	}

	unlimProof := signProof(configcontrol.ActionConfigApply, rev, removeCapPatch)
	unlimResp, err := svc.Apply(t.Context(), dev, appchannel.ConfigApplyRequest{
		BaseRevision: rev,
		Patch:        removeCapPatch,
		UnlockProof:  unlimProof,
	})
	if err != nil {
		t.Fatalf("removing cap with proof failed: %v", err)
	}
	rev = unlimResp.ActiveRevision

	if _, err := applyNoProof(map[string]any{"usage": map[string]any{"daily_budget_micros": 50000000}}); err != nil {
		t.Fatalf("tightening daily budget from 0 (unlimited) to 50M must not require proof even when 24h low was 5M: %v", err)
	}
}

func errorsAsUnlockRequired(err error, target **appchannel.ConfigUnlockRequiredError) bool {
	return errors.As(err, target)
}

func TestSecretUsageCollectsConfigMCPAndExternalProviderAndBlocksDelete(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, secretStore, _ := newDiscoveryTestService(t, "version: 1\n")
	svc.secretUsage = func(context.Context) (map[string][]configcontrol.SecretUsage, error) {
		return map[string][]configcontrol.SecretUsage{
			"plugin_oauth_key": {
				{Kind: "plugin_oauth", ID: "gmail", Label: "Plugin: gmail (OAuth)"},
			},
		}, nil
	}
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	if _, err := secretStore.Put(ctx, "openai_key", "sk-openai-canary-1111", "global", "owner"); err != nil {
		t.Fatalf("Put openai_key: %v", err)
	}
	if _, err := secretStore.Put(ctx, "plugin_oauth_key", "oauth-token-canary-2222", "global", "owner"); err != nil {
		t.Fatalf("Put plugin_oauth_key: %v", err)
	}
	if _, err := secretStore.Get(ctx, "openai_key"); err != nil {
		t.Fatalf("Get openai_key: %v", err)
	}

	patch := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"myopenai": map[string]any{
					"protocol":         "openai_chat_compat",
					"base_url":         "https://api.openai.com/v1",
					"auth_scheme":      "bearer",
					"api_key_ref":      "vault://openai_key",
					"session_behavior": "none",
				},
			},
		},
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        patch,
		UnlockProof:  signProof(configcontrol.ActionConfigApply, 0, patch),
	}); err != nil {
		t.Fatalf("Apply provider ref: %v", err)
	}

	metas, err := svc.ListSecrets(ctx)
	if err != nil {
		t.Fatalf("ListSecrets: %v", err)
	}
	byName := map[string]configcontrol.SecretMeta{}
	for _, m := range metas {
		byName[m.Name] = m
	}
	if len(byName["openai_key"].UsedBy) == 0 || byName["openai_key"].LastUsedDay == "" {
		t.Fatalf("openai_key metadata missing used_by or last_used_day: %+v", byName["openai_key"])
	}
	if len(byName["plugin_oauth_key"].UsedBy) != 1 || byName["plugin_oauth_key"].UsedBy[0].Kind != "plugin_oauth" {
		t.Fatalf("plugin_oauth_key used_by = %+v, want plugin_oauth", byName["plugin_oauth_key"].UsedBy)
	}

	delPayload := map[string]any{"action": configcontrol.ActionSecretDelete, "name": "plugin_oauth_key"}
	err = svc.DeleteSecret(ctx, dev, "plugin_oauth_key", appchannel.SecretDeleteRequest{
		UnlockProof: signProof(configcontrol.ActionSecretDelete, 0, delPayload),
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeSecretInUse) {
		t.Fatalf("DeleteSecret in-use plugin key = %v, want %s", err, configcontrol.ErrorCodeSecretInUse)
	}

	sharedRef, err := secret.ParseRef("vault://shared_key")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	sharedCfg := Default()
	sharedCfg.Telemetry.CredentialRef = sharedRef
	sharedCfg.Diagnostics.SentryDSNRef = sharedRef
	sharedCfg.Owner = &principal.Owner{
		Preferences: map[string]string{
			"extra_ref": "vault://shared_key",
		},
	}
	sharedUsages := CollectConfigVaultUsages(&sharedCfg)
	if len(sharedUsages["shared_key"]) != 3 {
		t.Fatalf("CollectConfigVaultUsages dropped secondary shared references: %+v", sharedUsages["shared_key"])
	}
}

func TestGetSettingsViewOnlyFiltersConfigAndProvenance(t *testing.T) {
	t.Setenv("AURA_LOGGING_LEVEL", "debug")
	ctx := t.Context()

	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "aura.yaml")
	baseYAML := strings.Join([]string{
		"version: 1",
		"config_mode: gitops_locked",
		"owner:",
		"  name: Ada",
		"  identities:",
		"    - telegram:123456",
		"logging:",
		"  level: info",
		"server:",
		"  host: 127.0.0.1",
		"  port: 8090",
		"channels:",
		"  http:",
		"    listen_address: 127.0.0.1:8091",
		"models:",
		"  providers:",
		"    custom:",
		"      protocol: openai_chat_compat",
		"      base_url: https://api.example.com/v1",
		"      auth_scheme: bearer",
		"      api_key_ref: env://CUSTOM_API_KEY",
		"      session_behavior: none",
		"      headers:",
		"        X-Custom-Auth: secret-header-val",
		"mcp:",
		"  servers:",
		"    - name: localmcp",
		"      transport: stdio",
		"      command: /bin/true",
		"      environment:",
		"        SECRET_ENV: super-secret-env",
	}, "\n") + "\n"
	if err := os.WriteFile(yamlPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("write aura.yaml: %v", err)
	}

	svc, _, _ := newDiscoveryTestService(t, baseYAML)
	svc.baseYAMLPath = yamlPath

	adminRes, err := svc.GetSettings(ctx, true)
	if err != nil {
		t.Fatalf("GetSettings(canEdit=true): %v", err)
	}
	viewRes, err := svc.GetSettings(ctx, false)
	if err != nil {
		t.Fatalf("GetSettings(canEdit=false): %v", err)
	}
	if adminRes.ETag == viewRes.ETag {
		t.Fatal("view-only ETag must differ from admin ETag after filtering")
	}

	viewCfgJSON, err := json.Marshal(viewRes.Config)
	if err != nil {
		t.Fatalf("marshal view config: %v", err)
	}
	viewProvJSON, err := json.Marshal(viewRes.Provenance)
	if err != nil {
		t.Fatalf("marshal view provenance: %v", err)
	}
	viewCfgStr := string(viewCfgJSON)
	viewProvStr := string(viewProvJSON)

	if !strings.Contains(viewCfgStr, `"Ada"`) {
		t.Fatalf("view-only config missing visible owner.name: %s", viewCfgStr)
	}
	for _, forbidden := range []string{
		"telegram:123456",
		"CUSTOM_API_KEY",
		"secret-header-val",
		"X-Custom-Auth",
		"super-secret-env",
		"SECRET_ENV",
		"localmcp",
		"8090",
		"127.0.0.1:8091",
		"AURA_LOGGING_LEVEL",
		"/logging/level",
		"/storage/path",
		"/owner/identities",
		"/server/port",
		"/channels/http",
		"/mcp/",
		"api_key_ref",
	} {
		if strings.Contains(viewCfgStr, forbidden) {
			t.Fatalf("view-only config leaked %q: %s", forbidden, viewCfgStr)
		}
		if strings.Contains(viewProvStr, forbidden) {
			t.Fatalf("view-only provenance leaked %q: %s", forbidden, viewProvStr)
		}
	}
	if _, hasLogging := viewRes.Provenance["/logging/level"]; hasLogging {
		t.Fatal("view-only provenance must not contain /logging/level")
	}
	if _, hasStorage := viewRes.Provenance["/storage/path"]; hasStorage {
		t.Fatal("view-only provenance must not contain /storage/path")
	}
	if _, hasOwnerName := adminRes.Provenance["/owner/name"]; !hasOwnerName {
		t.Fatal("admin provenance missing /owner/name")
	}
}

func TestFailClosedErrorsForBudgetBaselinesSecretUsageAndUndoVaultList(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, secretStore, _ := newDiscoveryTestService(t, "version: 1\n")
	dev, _ := newTestOwnerDeviceAndSigner(t, svc)

	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        map[string]any{"owner": map[string]any{"name": "Ada"}},
	}); err != nil {
		t.Fatalf("initial Apply: %v", err)
	}

	if _, err := svc.store.DB().ExecContext(ctx, `UPDATE config_revision SET snapshot_json = '[]' WHERE revision = 1`); err != nil {
		t.Fatalf("corrupt snapshot_json: %v", err)
	}
	if _, err := svc.Validate(ctx, appchannel.ConfigValidateRequest{
		BaseRevision: 1,
		Patch:        map[string]any{"owner": map[string]any{"name": "Grace"}},
	}); err == nil {
		t.Fatal("Validate must fail closed when revision history snapshot decode fails")
	}
	if _, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 1,
		Patch:        map[string]any{"owner": map[string]any{"name": "Grace"}},
	}); err == nil {
		t.Fatal("Apply must fail closed when revision history snapshot decode fails")
	}

	svc2, ss2, _ := newDiscoveryTestService(t, "version: 1\n")
	dev2, sign2 := newTestOwnerDeviceAndSigner(t, svc2)
	if _, err := ss2.Put(ctx, "k_ext", "sk-ext-123", "global", "owner"); err != nil {
		t.Fatalf("Put k_ext: %v", err)
	}
	svc2.secretUsage = func(context.Context) (map[string][]configcontrol.SecretUsage, error) {
		return nil, errors.New("plugin store offline")
	}
	if _, err := svc2.ListSecrets(ctx); err == nil {
		t.Fatal("ListSecrets must fail closed when secretUsage provider errors")
	}
	delPayload := map[string]any{"name": "k_ext", "force": false}
	if err := svc2.DeleteSecret(ctx, dev2, "k_ext", appchannel.SecretDeleteRequest{
		UnlockProof: sign2(configcontrol.ActionSecretDelete, 0, delPayload),
	}); err == nil {
		t.Fatal("DeleteSecret must fail closed when secretUsage provider errors")
	}

	closedDB, err := dbsqlite.Open(ctx, filepath.Join(t.TempDir(), "closed.db"), dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open closed.db: %v", err)
	}
	sqlitetest.Seed(t, filepath.Join(t.TempDir(), "seed.db"), configcontrol.Schema())
	kek := make([]byte, secret.VaultKeySize)
	closedSecrets, err := configcontrol.NewSecretStore(closedDB, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore closed: %v", err)
	}
	if err := closedDB.Close(); err != nil {
		t.Fatalf("close closedDB: %v", err)
	}

	svc3, _, _ := newDiscoveryTestService(t, "version: 1\n")
	dev3, _ := newTestOwnerDeviceAndSigner(t, svc3)
	if _, err := svc3.Apply(ctx, dev3, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        map[string]any{"owner": map[string]any{"name": "Linus"}},
	}); err != nil {
		t.Fatalf("svc3 Apply: %v", err)
	}
	svc3.secrets = closedSecrets
	if _, err := svc3.ListChanges(ctx, 10, 0); err == nil {
		t.Fatal("ListChanges must fail closed when secret vault List fails")
	}
	if _, err := svc3.UndoChange(ctx, dev3, 1, appchannel.ConfigUndoRequest{}); err == nil {
		t.Fatal("UndoChange must fail closed when secret vault List fails")
	}
	_ = secretStore
}

func TestYAMLNodeASTWalkerMergeKeysCyclicAliasAndParentLockParity(t *testing.T) {
	t.Parallel()

	yamlWithMerge := strings.Join([]string{
		"version: 1",
		"config_mode: gitops_locked",
		"base_a: &base_a",
		"  name: FromA",
		"  timezone: UTC",
		"base_b: &base_b",
		"  timezone: Asia/Jakarta",
		"  language: id",
		"owner:",
		"  <<: [*base_a, *base_b]",
		"  name: ExplicitName",
	}, "\n") + "\n"

	lines := collectYAMLLineNumbers([]byte(yamlWithMerge))
	if lines["owner.name"] != 11 {
		t.Fatalf("explicit sibling owner.name line = %d, want 11", lines["owner.name"])
	}
	if lines["owner.timezone"] != 5 {
		t.Fatalf("first-merge owner.timezone line = %d, want 5", lines["owner.timezone"])
	}
	if lines["owner.language"] != 8 {
		t.Fatalf("second-merge owner.language line = %d, want 8", lines["owner.language"])
	}

	cyclicMap := &yamlv3.Node{Kind: yamlv3.MappingNode}
	aliasNode := &yamlv3.Node{Kind: yamlv3.AliasNode, Alias: cyclicMap}
	cyclicMap.Content = []*yamlv3.Node{
		{Kind: yamlv3.ScalarNode, Value: "self", Line: 1},
		aliasNode,
	}
	cyclicLines := collectYAMLLineNumbersFromNode(cyclicMap)
	if cyclicLines["self"] != 1 {
		t.Fatalf("cyclic alias walk lines = %v, want self=1", cyclicLines)
	}

	parentYAML := "version: 1\nconfig_mode: gitops_locked\nowner: {}\n"
	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:  "/etc/aura/aura.yaml",
		BaseYAMLBytes: []byte(parentYAML),
	})
	if err != nil {
		t.Fatalf("LoadEffective parent lock: %v", err)
	}
	eff.YAMLPaths["owner"] = true
	plan, err := ValidateAndClassifyPatch(eff, map[string]any{"owner": map[string]any{"name": "Blocked"}}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch parent lock: %v", err)
	}
	if len(plan.LockedFields) == 0 {
		t.Fatal("expected owner.name to be locked when parent owner is in YAMLPaths")
	}
	eff2, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:  "/etc/aura/aura.yaml",
		BaseYAMLBytes: []byte("version: 1\nconfig_mode: gitops_locked\nlogging:\n  level: warn\n"),
	})
	if err != nil {
		t.Fatalf("LoadEffective logging lock: %v", err)
	}
	logProv := eff2.Provenance["/logging/level"]
	if !logProv.Locked || logProv.LockedBy == nil || logProv.LockedBy.Kind != "file" || logProv.LockedBy.Line != 4 {
		t.Fatalf("/logging/level locked provenance = %+v, want locked file line 4", logProv)
	}
}
