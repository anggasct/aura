package app

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/registry"
)

func TestRegistryValidatorsMatchPlatformAndModuleGrammars(t *testing.T) {
	pluginIDs := []string{
		"", "a", "ab", "gmail", "google-calendar", "google-sheets", "a1-b2",
		"1abc", "-abc", "Bad", "a_b", "a/b", strings.Repeat("a", 48), strings.Repeat("a", 49),
	}
	for _, id := range pluginIDs {
		if got, want := registry.ValidPluginID(id), auraagent.ValidPluginID(id); got != want {
			t.Errorf("ValidPluginID(%q) = %v, agent.ValidPluginID = %v", id, got, want)
		}
	}

	versions := []string{
		"", "0.0.0", "0.1.0", "1.2.3", "1.2.3-alpha.1", "1.2.3-0.3.7+build.1",
		"01.2.3", "1.2", "v1.2.3", "1.2.3-", "1.2.3+", "1.2.3-alpha..1",
		strings.Repeat("1", 65),
	}
	for _, v := range versions {
		if got, want := registry.ValidSemVer(v), plugin.ValidVersion(v); got != want {
			t.Errorf("ValidSemVer(%q) = %v, plugin.ValidVersion = %v", v, got, want)
		}
	}
}
