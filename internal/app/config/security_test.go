package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/security"
)

func TestLoadSecurityModesAndInspect(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "aura.yaml")
	cfg := Default()
	cfg.Security = security.Config{
		ApprovalMode: security.ApprovalModeBypass,
		SandboxMode:  security.SandboxModeNone,
	}
	cfg.Capabilities.Enabled = []string{"exec-linux"}
	raw, err := Marshal(&cfg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	build, err := capability.NewBuild(string(capability.ProfileExecLinux), []string{"exec-linux"}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	res, err := LoadWithOptions(cfgPath, LoadOptions{
		Build:        build,
		Registry:     reg,
		Dependencies: capability.Dependencies{},
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if res.Config.Security.ApprovalMode != security.ApprovalModeBypass {
		t.Fatalf("ApprovalMode = %q, want bypass", res.Config.Security.ApprovalMode)
	}
	if res.Config.Security.SandboxMode != security.SandboxModeNone {
		t.Fatalf("SandboxMode = %q, want none", res.Config.Security.SandboxMode)
	}
	if status, ok := res.CapabilityReport.Status("exec-linux"); !ok || !status.Available {
		t.Fatalf("exec-linux status = %+v, %v, want available when sandbox_mode=none", status, ok)
	}
	snap, err := Inspect(res.Config, res.CapabilityReport, InspectSectionSandbox)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if snap.Sandbox.ConfiguredApprovalMode != "bypass" || snap.Sandbox.ConfiguredSandboxMode != "none" {
		t.Fatalf("InspectSandbox = %+v, want bypass + none", snap.Sandbox)
	}
}

func TestLoadRejectsInvalidSecurityModes(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "invalid approval_mode",
			yaml: "version: 1\nsecurity:\n  approval_mode: unsafe\n",
			want: "security.approval_mode",
		},
		{
			name: "invalid sandbox_mode",
			yaml: "version: 1\nsecurity:\n  sandbox_mode: off\n",
			want: "security.sandbox_mode",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "aura.yaml")
			if err := os.WriteFile(cfgPath, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			_, err := Load(cfgPath)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load = %v, want error naming %q", err, tc.want)
			}
		})
	}
}

func TestConfigLooseningGuardrailRequiresBiometric(t *testing.T) {
	baseCfg := Default()
	baseCfg.Security = security.Config{
		ApprovalMode: security.ApprovalModeStrict,
		SandboxMode:  security.SandboxModeEnforce,
	}
	baseRaw, err := Marshal(&baseCfg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	eff, err := LoadEffective(&EffectiveOptions{BaseYAMLBytes: baseRaw})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	for _, tc := range []struct {
		name  string
		patch map[string]any
		want  bool
	}{
		{
			name:  "loosen strict to auto_safe",
			patch: map[string]any{"security": map[string]any{"approval_mode": "auto_safe"}},
			want:  true,
		},
		{
			name:  "loosen strict to bypass",
			patch: map[string]any{"security": map[string]any{"approval_mode": "bypass"}},
			want:  true,
		},
		{
			name:  "loosen enforce to none",
			patch: map[string]any{"security": map[string]any{"sandbox_mode": "none"}},
			want:  true,
		},
		{
			name:  "keep strict unchanged",
			patch: map[string]any{"security": map[string]any{"approval_mode": "strict"}},
			want:  false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, pErr := ValidateAndClassifyPatch(eff, tc.patch, nil)
			if pErr != nil {
				t.Fatalf("ValidateAndClassifyPatch: %v", pErr)
			}
			if plan.BiometricRequired != tc.want {
				t.Fatalf("BiometricRequired = %v (reasons=%v), want %v", plan.BiometricRequired, plan.BiometricReasons, tc.want)
			}
		})
	}
}
