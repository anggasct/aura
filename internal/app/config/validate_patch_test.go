package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
)

func TestValidatePatchedYAMLResolvesRelativeSoulFileInMemory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	soulPath := filepath.Join(dir, "main-soul.md")
	if err := os.WriteFile(soulPath, []byte("You are a concise assistant."), 0o600); err != nil {
		t.Fatalf("write soul file: %v", err)
	}
	cfgPath := filepath.Join(dir, "aura.yaml")
	baseYAML := "version: 1\nagents:\n  definitions:\n    - id: main\n      soul_file: main-soul.md\n"
	if err := os.WriteFile(cfgPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("write base config: %v", err)
	}

	if err := ValidatePatchedYAML(cfgPath, []byte("context:\n  recent_complete_turns: 10\n")); err != nil {
		t.Fatalf("ValidatePatchedYAML valid patch: %v", err)
	}
	if err := ValidatePatchedYAML(cfgPath, []byte("context:\n  recent_complete_turns: -5\n")); err == nil {
		t.Fatal("ValidatePatchedYAML accepted invalid negative recent_complete_turns")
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
