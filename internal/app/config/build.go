package config

import (
	"errors"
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
	return errors.Join(problems...)
}
