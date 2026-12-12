package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestLoad_DiscordLiveVoiceCapabilityGating(t *testing.T) {
	t.Parallel()
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}

	writeVoiceConfig := func(t *testing.T, enabledCaps string) string {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		raw := "version: 1\n" +
			"capabilities:\n  enabled: [" + enabledCaps + "]\n" +
			"storage:\n  path: " + filepath.Join(dir, "data") + "\n" +
			"tools:\n  workspace: " + filepath.Join(dir, "ws") + "\n" +
			"skills:\n  roots: [" + filepath.Join(dir, "skills") + "]\n" +
			"context:\n  recent_complete_turns: 5\n" +
			"profile: {}\n" +
			"children:\n  recovery: interrupt\n" +
			"vision: {}\n" +
			"speech:\n" +
			"  discord_live:\n" +
			"    enabled: true\n" +
			"    allowed_guild_ids: [\"123456\"]\n" +
			"    allowed_channel_ids: [\"789012\"]\n"
		if writeErr := os.WriteFile(path, []byte(raw), 0o600); writeErr != nil {
			t.Fatalf("WriteFile: %v", writeErr)
		}
		return path
	}

	t.Run("rejected on core profile", func(t *testing.T) {
		t.Parallel()
		build, err := capability.NewBuild(string(capability.ProfileCore), nil, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		_, err = LoadWithOptions(writeVoiceConfig(t, ""), LoadOptions{Build: build, Registry: registry})
		if err == nil {
			t.Fatal("core build must reject speech.discord_live.enabled=true")
		}
	})

	t.Run("rejected on native-linux without voice-native compiled", func(t *testing.T) {
		t.Parallel()
		build, err := capability.NewBuild(string(capability.ProfileNativeLinux), nil, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		_, err = LoadWithOptions(writeVoiceConfig(t, capability.CapabilityVoiceNative), LoadOptions{
			Build:        build,
			Registry:     registry,
			Dependencies: capability.Dependencies{capability.DependencyVoiceNativeRuntime: true},
		})
		if err == nil {
			t.Fatal("native-linux without voice-native compiled must reject speech.discord_live.enabled=true")
		}
	})

	t.Run("accepted on native-linux with voice-native compiled and runtime dependency", func(t *testing.T) {
		t.Parallel()
		build, err := capability.NewBuild(string(capability.ProfileNativeLinux), []string{capability.CapabilityVoiceNative}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		res, err := LoadWithOptions(writeVoiceConfig(t, capability.CapabilityVoiceNative), LoadOptions{
			Build:        build,
			Registry:     registry,
			Dependencies: capability.Dependencies{capability.DependencyVoiceNativeRuntime: true},
		})
		if err != nil {
			t.Fatalf("LoadWithOptions: %v", err)
		}
		if !slices.Contains(res.CapabilityReport.Active(), capability.CapabilityVoiceNative) {
			t.Fatalf("active capabilities = %v, want %s", res.CapabilityReport.Active(), capability.CapabilityVoiceNative)
		}
	})

	t.Run("health state error when voice-native runtime dependency missing", func(t *testing.T) {
		t.Parallel()
		build, err := capability.NewBuild(string(capability.ProfileNativeLinux), []string{capability.CapabilityVoiceNative}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		res, err := LoadWithOptions(writeVoiceConfig(t, capability.CapabilityVoiceNative), LoadOptions{
			Build:        build,
			Registry:     registry,
			Dependencies: capability.Dependencies{},
		})
		if err != nil {
			t.Fatalf("LoadWithOptions: %v", err)
		}
		if !fault.HasCode(res.CapabilityStateError, capability.ErrorCodeDependencyMissing) {
			t.Fatalf("CapabilityStateError = %v, want %s", res.CapabilityStateError, capability.ErrorCodeDependencyMissing)
		}
		if slices.Contains(res.CapabilityReport.Active(), capability.CapabilityVoiceNative) {
			t.Fatalf("voice-native must not be active without dependency: %v", res.CapabilityReport.Active())
		}
	})
}
