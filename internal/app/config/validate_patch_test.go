package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestValidateMergePatchZeroYAMLAndLiveSQLiteEffectiveState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{
		Store: store,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	if _, err := svc.Apply(ctx, nil, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch: map[string]any{
			"context": map[string]any{
				"recent_complete_turns": 15,
			},
			"logging": map[string]any{
				"level": "debug",
			},
		},
		Reason: "seed sqlite config_active",
	}); err != nil {
		t.Fatalf("seed Apply: %v", err)
	}

	missingPath := filepath.Join(t.TempDir(), "nonexistent.yaml")
	for _, basePath := range []string{"", missingPath} {
		plan, err := ValidateMergePatch(ctx, &MergePatchValidationOptions{
			DB:           db,
			BaseYAMLPath: basePath,
		}, []byte(`{"context":{"recent_complete_turns":12},"proactive":{"check_interval":"30m","brief_topics":["status"]}}`))
		if err != nil {
			t.Fatalf("ValidateMergePatch(basePath=%q): %v", basePath, err)
		}
		if plan == nil || !plan.Valid || plan.ResultEffective == nil {
			t.Fatalf("ValidateMergePatch(basePath=%q) returned invalid plan: %+v", basePath, plan)
		}
		if plan.ResultEffective.Config.Context == nil || plan.ResultEffective.Config.Context.RecentCompleteTurns != 12 {
			t.Fatalf("merged context.recent_complete_turns = %+v, want 12", plan.ResultEffective.Config.Context)
		}
		if plan.ResultEffective.Config.Logging.Level != "debug" {
			t.Fatalf("merged logging.level = %q, want live sqlite value debug", plan.ResultEffective.Config.Logging.Level)
		}
	}

	if _, err := svc.ValidateMergePatch(ctx, []byte(`{"context":{"recent_complete_turns":14}}`)); err != nil {
		t.Fatalf("ControlService.ValidateMergePatch valid: %v", err)
	}

	invalidCases := []struct {
		name  string
		patch string
	}{
		{"empty", ``},
		{"empty_object", `{}`},
		{"array", `[1,2]`},
		{"yaml_rejected", "context:\n  recent_complete_turns: 12\n"},
		{"duplicate_keys", `{"context":{"recent_complete_turns":10,"recent_complete_turns":12}}`},
		{"trailing_token", `{"context":{"recent_complete_turns":10}} {}`},
		{"negative_turns", `{"context":{"recent_complete_turns":-5}}`},
		{"string_int_strict", `{"context":{"recent_complete_turns":"12"}}`},
		{"tier3_bootstrap", `{"storage":{"path":"/tmp/other"}}`},
		{"unknown_key", `{"context":{"nonexistent_knob":true}}`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateMergePatch(ctx, &MergePatchValidationOptions{DB: db}, []byte(tc.patch)); err == nil {
				t.Fatalf("ValidateMergePatch(%s) accepted invalid patch %q", tc.name, tc.patch)
			}
		})
	}
}

func TestValidateMergePatchHonorsEnvLockAndGitOpsLockedYAML(t *testing.T) {
	ctx := t.Context()
	t.Setenv("AURA_CONTEXT_RECENT_COMPLETE_TURNS", "20")

	if _, err := ValidateMergePatch(ctx, &MergePatchValidationOptions{}, []byte(`{"context":{"recent_complete_turns":12}}`)); err == nil {
		t.Fatal("ValidateMergePatch accepted patch to env-locked field")
	}

	dir := t.TempDir()
	soulPath := filepath.Join(dir, "main-soul.md")
	if err := os.WriteFile(soulPath, []byte("You are a concise assistant."), 0o600); err != nil {
		t.Fatalf("write soul file: %v", err)
	}
	cfgPath := filepath.Join(dir, "aura.yaml")
	baseYAML := "version: 1\nconfig_mode: gitops_locked\nlogging:\n  level: warn\nagents:\n  definitions:\n    - id: main\n      soul_file: main-soul.md\n"
	if err := os.WriteFile(cfgPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("write base config: %v", err)
	}

	if _, err := ValidateMergePatch(ctx, &MergePatchValidationOptions{BaseYAMLPath: cfgPath}, []byte(`{"logging":{"level":"debug"}}`)); err == nil {
		t.Fatal("ValidateMergePatch accepted patch to gitops_locked YAML key")
	}
	if _, err := ValidateMergePatch(ctx, &MergePatchValidationOptions{BaseYAMLPath: cfgPath}, []byte(`{"proactive":{"check_interval":"30m"}}`)); err != nil {
		t.Fatalf("ValidateMergePatch unpinned key under gitops_locked: %v", err)
	}

	rawAfter, err := os.ReadFile(cfgPath)
	if err != nil || string(rawAfter) != baseYAML {
		t.Fatalf("base config mutated on disk: %q", string(rawAfter))
	}
}

func TestInspectSelfImprovementLeaksZeroSecrets(t *testing.T) {
	t.Parallel()
	cfg := Default()
	cfg.Channels.Discord.Accounts = append(cfg.Channels.Discord.Accounts, cfg.Channels.Discord.Accounts...)
	snap, err := Inspect(&cfg, capability.Report{}, InspectSectionSelfImprovement)
	if err != nil {
		t.Fatalf("Inspect(self_improvement): %v", err)
	}
	if snap.SelfImprovement == nil || snap.SelfImprovement.Enabled {
		t.Fatalf("Inspect(self_improvement) = %+v", snap.SelfImprovement)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal inspect: %v", err)
	}
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "token") {
		t.Fatalf("self_improvement inspect snapshot unexpectedly references secrets: %s", raw)
	}
}
