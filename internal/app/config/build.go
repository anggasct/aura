package config

import (
	"errors"
	"fmt"
	"slices"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
)

func validateAgainstBuild(cfg *Config, build capability.Build) error {
	profile := build.Profile()
	var problems []error
	if cfg != nil && cfg.Speech.DiscordLive.Enabled {
		if profile != capability.ProfileNativeLinux || !slices.Contains(build.CompiledCapabilities(), capability.CapabilityVoiceNative) {
			problems = append(problems, configkit.Invalid("speech.discord_live.enabled", "discord live voice requires the voice-native build capability"))
		} else if !slices.Contains(cfg.Capabilities.Enabled, capability.CapabilityVoiceNative) {
			problems = append(problems, configkit.Invalid("speech.discord_live.enabled", "discord live voice requires capabilities.enabled to include voice-native"))
		}
	}
	if cfg != nil && cfg.Channels.Matrix.Enabled {
		if profile != capability.ProfileNativeLinux || !slices.Contains(build.CompiledCapabilities(), capability.CapabilityMatrixNative) {
			problems = append(problems, configkit.Invalid("channels.matrix.enabled", "matrix gateway requires the matrix-native build capability"))
		} else if !slices.Contains(cfg.Capabilities.Enabled, capability.CapabilityMatrixNative) {
			problems = append(problems, configkit.Invalid("channels.matrix.enabled", "matrix gateway requires capabilities.enabled to include matrix-native"))
		}
	}
	if profile == capability.ProfileCore {
		return errors.Join(problems...)
	}
	for _, section := range []struct {
		name    string
		missing bool
	}{
		{"tools", cfg.Tools == nil},
		{"skills", cfg.Skills == nil},
		{"context", cfg.Context == nil},
		{"profile", cfg.Profile == nil},
		{"children", cfg.Children == nil},
		{"vision", cfg.Vision == nil},
	} {
		if section.missing {
			problems = append(problems, configkit.Invalid(section.name, fmt.Sprintf("section is required for build profile %q", profile)))
		}
	}
	return errors.Join(problems...)
}
