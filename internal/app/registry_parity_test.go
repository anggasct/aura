package app

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/skills"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/registry"
)

func TestRegistryValidatorsMatchPlatformAndModuleGrammars(t *testing.T) {
	t.Parallel()
	pluginIDs := []string{
		"", "a", "ab", "gmail", "google-calendar", "google-sheets", "a1-b2",
		"1abc", "-abc", "Bad", "a_b", "a/b", strings.Repeat("a", 48), strings.Repeat("a", 49),
	}
	for _, id := range pluginIDs {
		if got, want := registry.ValidPluginID(id), auraagent.ValidPluginID(id); got != want {
			t.Errorf("ValidPluginID(%q) = %v, agent.ValidPluginID = %v", id, got, want)
		}
	}

	skillIDs := []string{
		"", "a", "ab", "pdf-extract", "2fa-helper", "a1-b2",
		"-abc", "abc-", "bad--skill", "Bad", "a_b", "a/b",
		strings.Repeat("a", 64), strings.Repeat("a", 65),
	}
	for _, id := range skillIDs {
		_, findings := skills.ParseSkillFile([]byte("---\nname: \"" + id + "\"\ndescription: test\n---\nbody\n"))
		skillsValid := len(findings) == 0
		if got := registry.ValidSkillID(id); got != skillsValid {
			t.Errorf("ValidSkillID(%q) = %v, skills.ParseSkillFile valid = %v (findings=%v)", id, got, skillsValid, findings)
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
