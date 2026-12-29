package config

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestAutoEnableAvailableCapabilitiesWhenUnsetAndHonorExplicitOverrides(t *testing.T) {
	t.Parallel()
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	linuxFullBuild, err := capability.DefaultBuild("linux")
	if err != nil {
		t.Fatalf("DefaultBuild(linux): %v", err)
	}
	fullDeps := capability.Dependencies{
		capability.DependencyProcessContainment:  true,
		capability.DependencyInterpreterRuntime:  true,
		capability.DependencyBrowserRuntime:      true,
		capability.DependencyDesktopRuntime:      true,
		capability.DependencyVoiceNativeRuntime:  true,
		capability.DependencyMatrixNativeRuntime: true,
	}

	t.Run("unset capabilities enables all compiled and available capabilities", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := "version: 1\ntools: {}\nskills: {}\ncontext: {}\nprofile: {}\nchildren: {}\nvision: {}\n"
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		res, err := LoadWithOptions(cfgPath, LoadOptions{
			Build:        linuxFullBuild,
			Registry:     reg,
			Dependencies: fullDeps,
		})
		if err != nil {
			t.Fatalf("LoadWithOptions: %v", err)
		}
		if res.CapabilityStateError != nil {
			t.Fatalf("CapabilityStateError = %v, want nil", res.CapabilityStateError)
		}
		want := linuxFullBuild.CompiledCapabilities()
		if !slices.Equal(res.Config.Capabilities.Enabled, want) {
			t.Fatalf("Enabled = %v, want %v", res.Config.Capabilities.Enabled, want)
		}
		if !slices.Equal(res.CapabilityReport.Active(), want) {
			t.Fatalf("Active = %v, want %v", res.CapabilityReport.Active(), want)
		}
	})

	t.Run("missing optional runtime dependencies are skipped cleanly without startup error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := "version: 1\ntools: {}\nskills: {}\ncontext: {}\nprofile: {}\nchildren: {}\nvision: {}\n"
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		partialDeps := capability.Dependencies{
			capability.DependencyProcessContainment:  true,
			capability.DependencyDesktopRuntime:      true,
			capability.DependencyVoiceNativeRuntime:  true,
			capability.DependencyMatrixNativeRuntime: true,
		}
		res, err := LoadWithOptions(cfgPath, LoadOptions{
			Build:        linuxFullBuild,
			Registry:     reg,
			Dependencies: partialDeps,
		})
		if err != nil {
			t.Fatalf("LoadWithOptions: %v", err)
		}
		if res.CapabilityStateError != nil {
			t.Fatalf("CapabilityStateError = %v, want nil", res.CapabilityStateError)
		}
		for _, absent := range []string{"browser-linux", "code-interpreter"} {
			if slices.Contains(res.Config.Capabilities.Enabled, absent) {
				t.Fatalf("unavailable capability %q should not be auto-enabled: %v", absent, res.Config.Capabilities.Enabled)
			}
		}
		for _, present := range []string{"desktop-linux", "exec-linux", "matrix-native", "provider-search", "public-web", "voice-native", "workspace-read", "workspace-write"} {
			if !slices.Contains(res.CapabilityReport.Active(), present) {
				t.Fatalf("available capability %q missing from active %v", present, res.CapabilityReport.Active())
			}
		}
	})

	t.Run("explicit empty list disables all capabilities", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := "version: 1\ncapabilities:\n  enabled: []\ntools: {}\nskills: {}\ncontext: {}\nprofile: {}\nchildren: {}\nvision: {}\n"
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		res, err := LoadWithOptions(cfgPath, LoadOptions{
			Build:        linuxFullBuild,
			Registry:     reg,
			Dependencies: fullDeps,
		})
		if err != nil {
			t.Fatalf("LoadWithOptions: %v", err)
		}
		if len(res.Config.Capabilities.Enabled) != 0 {
			t.Fatalf("Enabled = %v, want empty", res.Config.Capabilities.Enabled)
		}
		if len(res.CapabilityReport.Active()) != 0 {
			t.Fatalf("Active = %v, want empty", res.CapabilityReport.Active())
		}
	})
}

func TestControlServiceCapabilitiesStartMutateRestartLifecycle(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	restarts := 0
	newService := func() *ControlService {
		svc, svcErr := NewControlService(&ControlServiceOptions{
			Store: store,
			RestartFunc: func(_ context.Context) error {
				restarts++
				return nil
			},
		})
		if svcErr != nil {
			t.Fatalf("NewControlService: %v", svcErr)
		}
		return svc
	}

	svc1 := newService()
	doc1, err := svc1.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("Document(initial): %v", err)
	}
	if len(doc1.HostCapabilities) == 0 {
		t.Fatal("expected non-empty host_capabilities on fresh start")
	}
	availableCount := 0
	for _, capStatus := range doc1.HostCapabilities {
		if capStatus.Compiled && capStatus.Available {
			availableCount++
			if !capStatus.Enabled {
				t.Fatalf("expected available capability %q to be auto-enabled on fresh start: %+v", capStatus.ID, capStatus)
			}
		}
		if capStatus.ID == capability.CapabilityVoiceNative && capStatus.Label != "Discord Voice Channel" {
			t.Fatalf("voice-native label = %q, want Discord Voice Channel", capStatus.Label)
		}
	}
	if availableCount == 0 {
		t.Fatal("expected at least one compiled and available capability")
	}

	// One capability is a real change on every platform: the default set differs between Linux and macOS.
	restrictPatch := map[string]any{
		"capabilities": map[string]any{
			"enabled": []any{"public-web"},
		},
	}
	dev, sign := newTestOwnerDeviceAndSigner(t, svc1)
	proof := sign(configcontrol.ActionConfigApply, doc1.ActiveRevision, restrictPatch)
	res, err := svc1.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision:      doc1.ActiveRevision,
		Patch:             restrictPatch,
		Reason:            "restrict host capabilities",
		UnlockProof:       proof,
		RestartAfterApply: true,
	})
	if err != nil {
		t.Fatalf("Apply(restrict): %v", err)
	}
	if !res.Restarting || restarts != 1 {
		t.Fatalf("expected restart after capability mutation, res=%+v restarts=%d", res, restarts)
	}

	svc2 := newService()
	doc2, err := svc2.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("Document(restarted): %v", err)
	}
	enabledAfterRestart := make([]string, 0, len(doc2.HostCapabilities))
	for _, capStatus := range doc2.HostCapabilities {
		if capStatus.Enabled {
			enabledAfterRestart = append(enabledAfterRestart, capStatus.ID)
		}
	}
	slices.Sort(enabledAfterRestart)
	if !slices.Equal(enabledAfterRestart, []string{"public-web"}) {
		t.Fatalf("enabled after restart = %v, want [public-web]", enabledAfterRestart)
	}

	disableAllPatch := map[string]any{
		"capabilities": map[string]any{
			"enabled": []any{},
		},
	}
	proofEmpty := sign(configcontrol.ActionConfigApply, doc2.ActiveRevision, disableAllPatch)
	resEmpty, err := svc2.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision:      doc2.ActiveRevision,
		Patch:             disableAllPatch,
		Reason:            "disable all host capabilities",
		UnlockProof:       proofEmpty,
		RestartAfterApply: true,
	})
	if err != nil {
		t.Fatalf("Apply(disable all): %v", err)
	}
	if !resEmpty.Restarting || restarts != 2 {
		t.Fatalf("expected second restart after disabling all capabilities, res=%+v restarts=%d", resEmpty, restarts)
	}

	svc3 := newService()
	doc3, err := svc3.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig(restarted empty): %v", err)
	}
	for _, capStatus := range doc3.HostCapabilities {
		if capStatus.Enabled {
			t.Fatalf("expected capability %q disabled after explicit empty override and restart: %+v", capStatus.ID, capStatus)
		}
	}
}
