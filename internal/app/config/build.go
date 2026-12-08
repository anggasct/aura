package config

import (
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
)

func validateAgainstBuild(cfg *Config, profile capability.Profile) error {
	var problems []error
	if cfg != nil && cfg.Speech.DiscordLive.Enabled {
		problems = append(problems, configkit.Invalid("speech.discord_live.enabled", "discord live voice requires the voice-native build capability"))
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
