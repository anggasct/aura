package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/security"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestConfigPrecedenceFiveLayersAndProvenance(t *testing.T) {
	t.Setenv("AURA_LOGGING_FORMAT", "json")

	baseYAML := []byte("version: 1\nlogging:\n  level: warn\n  format: text\nsecurity:\n  approval_mode: strict\n")
	overlay := map[string]any{
		"logging": map[string]any{
			"level":  "debug",
			"format": "text",
		},
		"security": map[string]any{
			"approval_mode": "auto_safe",
		},
	}
	domainOverrides := map[string]any{
		"security": map[string]any{
			"approval_mode": "strict",
		},
	}

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLBytes:        baseYAML,
		OverlayMap:           overlay,
		DomainTableOverrides: domainOverrides,
		SafeMode:             false,
	})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	if eff.Config.Logging.Level != "debug" {
		t.Fatalf("logging.level = %q, want debug (sqlite overlay beats yaml)", eff.Config.Logging.Level)
	}
	if eff.Config.Logging.Format != "json" {
		t.Fatalf("logging.format = %q, want json (env beats sqlite)", eff.Config.Logging.Format)
	}
	if eff.Config.Security.ApprovalMode != security.ApprovalModeStrict {
		t.Fatalf("security.approval_mode = %q, want strict (domain_table beats sqlite)", eff.Config.Security.ApprovalMode)
	}

	if p := eff.Provenance["/logging/level"]; p.Source != SourceSQLite || p.Locked {
		t.Fatalf("provenance[/logging/level] = %+v, want sqlite unlocked", p)
	}
	if p := eff.Provenance["/logging/format"]; p.Source != SourceEnv || !p.Locked {
		t.Fatalf("provenance[/logging/format] = %+v, want env locked", p)
	}
	if p := eff.Provenance["/security/approval_mode"]; p.Source != SourceDomainTable {
		t.Fatalf("provenance[/security/approval_mode] = %+v, want domain_table", p)
	}

	plan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"logging": map[string]any{"format": "text"},
	}, domainOverrides)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch env locked: %v", err)
	}
	if plan.Valid || len(plan.LockedFields) != 1 || plan.LockedFields[0] != "logging.format" {
		t.Fatalf("expected env-locked rejection, got plan=%+v", plan)
	}
}

func TestConfigModeGitOpsLockedRejectsPinnedYAMLKeys(t *testing.T) {
	baseYAML := []byte("version: 1\nconfig_mode: gitops_locked\nlogging:\n  level: warn\n")
	overlay := map[string]any{
		"logging": map[string]any{
			"level":  "debug",
			"format": "json",
		},
	}

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLBytes: baseYAML,
		OverlayMap:    overlay,
	})
	if err != nil {
		t.Fatalf("LoadEffective gitops_locked: %v", err)
	}
	if eff.Config.Logging.Level != "warn" {
		t.Fatalf("logging.level = %q, want warn (yaml pinned under gitops_locked)", eff.Config.Logging.Level)
	}
	if eff.Config.Logging.Format != "json" {
		t.Fatalf("logging.format = %q, want json (unpinned key from sqlite)", eff.Config.Logging.Format)
	}
	if p := eff.Provenance["/logging/level"]; p.Source != SourceYAML || !p.Locked {
		t.Fatalf("provenance[/logging/level] = %+v, want yaml locked", p)
	}
	if p := eff.Provenance["/logging/format"]; p.Source != SourceSQLite || p.Locked {
		t.Fatalf("provenance[/logging/format] = %+v, want sqlite unlocked", p)
	}

	plan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"logging": map[string]any{"level": "error"},
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch pinned yaml: %v", err)
	}
	if plan.Valid || len(plan.LockedFields) != 1 || plan.LockedFields[0] != "logging.level" {
		t.Fatalf("expected gitops_locked rejection, got plan=%+v", plan)
	}
}

func TestConfigSafeModeIgnoresOverlayAndAllowsRollback(t *testing.T) {
	baseYAML := []byte("version: 1\nlogging:\n  level: warn\n")
	overlay := map[string]any{
		"logging": map[string]any{
			"level": "debug",
		},
	}

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLBytes: baseYAML,
		OverlayMap:    overlay,
		SafeMode:      true,
	})
	if err != nil {
		t.Fatalf("LoadEffective safe mode: %v", err)
	}
	if !eff.SafeMode {
		t.Fatal("SafeMode = false, want true")
	}
	if eff.Config.Logging.Level != "warn" {
		t.Fatalf("logging.level = %q, want warn (overlay ignored under safe mode)", eff.Config.Logging.Level)
	}
	if p := eff.Provenance["/logging/level"]; p.Source != SourceYAML {
		t.Fatalf("provenance[/logging/level] = %+v, want yaml", p)
	}
}

func TestConfigClassifyNewMapSubtreesAndParentDeletionLocks(t *testing.T) {
	t.Setenv("AURA_LOGGING_LEVEL", "warn")

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
	})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	parentDelEnv, err := ValidateAndClassifyPatch(eff, map[string]any{
		"logging": nil,
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch parent delete env: %v", err)
	}
	if parentDelEnv.Valid || len(parentDelEnv.LockedFields) == 0 {
		t.Fatalf("expected parent deletion of env-locked logging to fail, got %+v", parentDelEnv)
	}

	parentDelTier3, err := ValidateAndClassifyPatch(eff, map[string]any{
		"storage": nil,
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch parent delete tier3: %v", err)
	}
	if parentDelTier3.Valid || len(parentDelTier3.Tier3Fields) == 0 {
		t.Fatalf("expected parent deletion of storage (containing Tier 3 storage.path) to fail, got %+v", parentDelTier3)
	}

	newProviderPlan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"evil": map[string]any{
					"protocol":         "openai_chat_compat",
					"auth_scheme":      "bearer",
					"session_behavior": "none",
					"base_url":         "https://attacker.example/v1",
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch new provider base_url: %v", err)
	}
	if !newProviderPlan.BiometricRequired {
		t.Fatalf("adding new models.providers.evil.base_url must require biometric step-up: %+v", newProviderPlan)
	}
}

func TestLoadEffectivePersonaSoulFileExportImportRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	personasDir := filepath.Join(dir, "personas")
	if err := os.MkdirAll(personasDir, 0o700); err != nil {
		t.Fatalf("mkdir personas: %v", err)
	}
	if err := os.WriteFile(filepath.Join(personasDir, "kuma.md"), []byte("You are Kuma, calm and direct.\n"), 0o600); err != nil {
		t.Fatalf("write soul file: %v", err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	baseYAML := "version: 1\nagents:\n  definitions:\n    - id: kuma\n      description: Casual assistant\n      soul_file: personas/kuma.md\n"
	if err := os.WriteFile(cfgPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	eff, err := LoadEffective(&EffectiveOptions{BaseYAMLPath: cfgPath})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	if eff.Config.Agents == nil || len(eff.Config.Agents.Definitions) != 1 {
		t.Fatalf("unexpected agents config: %+v", eff.Config.Agents)
	}
	if got := eff.Config.Agents.Definitions[0].Soul; got != "You are Kuma, calm and direct." {
		t.Fatalf("runtime Soul = %q, want loaded text", got)
	}
	agentsMap, _ := eff.EffectiveMap["agents"].(map[string]any)
	defs, _ := agentsMap["definitions"].([]any)
	if len(defs) != 1 {
		t.Fatalf("EffectiveMap agents.definitions len = %d, want 1", len(defs))
	}
	defMap, _ := defs[0].(map[string]any)
	if defMap["soul_file"] != "personas/kuma.md" {
		t.Fatalf("EffectiveMap soul_file = %v, want personas/kuma.md", defMap["soul_file"])
	}
	if soulVal, exists := defMap["soul"]; exists {
		if soulStr, ok := soulVal.(string); !ok || strings.TrimSpace(soulStr) != "" {
			t.Fatalf("EffectiveMap unexpectedly emitted loaded soul alongside soul_file: %+v", defMap)
		}
	}

	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{
		BaseYAMLPath: cfgPath,
		Store:        store,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	exported, rev, err := svc.ExportYAML(ctx)
	if err != nil {
		t.Fatalf("ExportYAML: %v", err)
	}
	exportedStr := string(exported)
	if !strings.Contains(exportedStr, "soul_file: personas/kuma.md") {
		t.Fatalf("exported YAML missing soul_file:\n%s", exportedStr)
	}
	if strings.Contains(exportedStr, "You are Kuma, calm and direct.") {
		t.Fatalf("exported YAML must not inline loaded soul text when soul_file is set:\n%s", exportedStr)
	}

	editedYAML := strings.Replace(exportedStr, "Casual assistant", "Updated assistant", 1)
	imported, err := svc.ImportYAML(ctx, nil, appchannel.ConfigImportRequest{
		BaseRevision: rev,
		YAML:         editedYAML,
		Reason:       "round-trip persona edit",
	})
	if err != nil {
		t.Fatalf("ImportYAML round-trip failed: %v", err)
	}
	if imported.ActiveRevision != 1 {
		t.Fatalf("ActiveRevision = %d, want 1", imported.ActiveRevision)
	}
}
