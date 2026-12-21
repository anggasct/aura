package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

func writeSkillsConfig(t *testing.T, content string) string {
	t.Helper()
	return writeTempConfig(t, content)
}

func TestLoad_SkillsDefaults(t *testing.T) {
	path := writeSkillsConfig(t, "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/srv/aura/skills]\nprofile: {}\nchildren:\n  recovery: interrupt\ncontext:\n  recent_complete_turns: 5\n")
	result, err := LoadWithOptions(path, execLinuxOptions(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := result.Config.Skills
	if got == nil {
		t.Fatal("Skills = nil")
	}
	if !got.Enabled || !got.AutoSelect {
		t.Errorf("skills = %+v", got)
	}
	if got.MaxIndexedSkills != 256 || got.MaxInstructionTokens != 5000 || got.MaxSessionContextTokens != 15000 || got.MaxResourceBytes != 8388608 {
		t.Errorf("skills = %+v", got)
	}
	if got.QuarantineRetention != configkit.Duration(720*time.Hour) {
		t.Errorf("retention = %v", got.QuarantineRetention)
	}
}

func TestLoad_SkillsValid(t *testing.T) {
	path := writeSkillsConfig(t, `version: 1
vision: {}
tools: {}
skills:
  enabled: true
  roots: [/srv/aura/skills]
  auto_select: false
  max_indexed_skills: 10
  max_instruction_tokens: 1000
  max_resource_bytes: 1024
  quarantine_retention: 48h
context:
  recent_complete_turns: 5
profile: {}
children:
  recovery: interrupt
`)
	result, err := LoadWithOptions(path, execLinuxOptions(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := result.Config.Skills
	if got.AutoSelect || got.MaxIndexedSkills != 10 || got.QuarantineRetention != configkit.Duration(48*time.Hour) {
		t.Errorf("skills = %+v", got)
	}
}

func TestLoad_SkillsEnvOverride(t *testing.T) {
	t.Setenv("AURA_SKILLS_MAX_INDEXED_SKILLS", "32")
	path := writeSkillsConfig(t, "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/srv/aura/skills]\nprofile: {}\nchildren:\n  recovery: interrupt\ncontext:\n  recent_complete_turns: 5\n")
	result, err := LoadWithOptions(path, execLinuxOptions(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if result.Config.Skills.MaxIndexedSkills != 32 {
		t.Errorf("max_indexed_skills = %d", result.Config.Skills.MaxIndexedSkills)
	}
}

func TestLoad_SkillsInvalid(t *testing.T) {
	cases := map[string]string{
		"missing section":     "version: 1\nvision: {}\ntools: {}\n",
		"empty roots":         "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: []\n",
		"relative root":       "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [skills]\n",
		"unclean root":        "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/srv/aura/skills/]\n",
		"zero indexed":        "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  max_indexed_skills: 0\n",
		"huge indexed":        "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  max_indexed_skills: 5000\n",
		"zero tokens":         "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  max_instruction_tokens: 0\n",
		"zero resource bytes": "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  max_resource_bytes: 0\n",
		"zero retention":      "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  quarantine_retention: 0s\n",
		"bool as string":      "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  enabled: \"yes\"\n",
		"roots as string":     "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: /s\n",
		"unknown key":         "version: 1\nvision: {}\ntools: {}\nskills:\n  roots: [/s]\n  teleport: true\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadWithOptions(writeSkillsConfig(t, content), execLinuxOptions(t))
			if err == nil {
				t.Errorf("expected error")
			} else if !strings.Contains(err.Error(), "skills") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

const validSkillsBase = "version: 1\nvision: {}\ntools: {}\nprofile: {}\nchildren:\n  recovery: interrupt\ncontext:\n  recent_complete_turns: 5\nskills:\n  roots: [/srv/aura/skills]\n"

func TestLoad_SkillsSessionContextBound(t *testing.T) {
	result, err := LoadWithOptions(writeSkillsConfig(t, validSkillsBase+"  max_instruction_tokens: 2000\n  max_session_context_tokens: 2000\n"), execLinuxOptions(t))
	if err != nil {
		t.Fatalf("equal bounds rejected: %v", err)
	}
	if result.Config.Skills.MaxSessionContextTokens != 2000 {
		t.Errorf("max_session_context_tokens = %d", result.Config.Skills.MaxSessionContextTokens)
	}
	t.Setenv("AURA_SKILLS_MAX_SESSION_CONTEXT_TOKENS", "24000")
	result, err = LoadWithOptions(writeSkillsConfig(t, validSkillsBase), execLinuxOptions(t))
	if err != nil {
		t.Fatalf("env override: %v", err)
	}
	if result.Config.Skills.MaxSessionContextTokens != 24000 {
		t.Errorf("env max_session_context_tokens = %d", result.Config.Skills.MaxSessionContextTokens)
	}
}

func TestLoad_SkillsSessionContextBoundInvalid(t *testing.T) {
	cases := map[string]string{
		"below instruction bound": "  max_instruction_tokens: 6000\n  max_session_context_tokens: 5999\n",
		"below default":           "  max_session_context_tokens: 4999\n",
		"zero":                    "  max_session_context_tokens: 0\n",
		"string":                  "  max_session_context_tokens: \"lots\"\n",
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadWithOptions(writeSkillsConfig(t, validSkillsBase+extra), execLinuxOptions(t))
			if err == nil || !strings.Contains(err.Error(), "max_session_context_tokens") {
				t.Fatalf("err = %v, want a max_session_context_tokens rejection", err)
			}
		})
	}
	_, err := LoadWithOptions(writeSkillsConfig(t, validSkillsBase+cases["below instruction bound"]), execLinuxOptions(t))
	if !fault.HasCode(err, configkit.ErrorCodeInvalid) {
		t.Fatalf("err = %v, want config_invalid", err)
	}
}

func TestLoad_ZeroYAMLResolvesSkillsRootUnderDataDir(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "share"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_SKILLS_ROOTS", "")
	if err := os.Unsetenv("AURA_SKILLS_ROOTS"); err != nil {
		t.Fatalf("Unsetenv: %v", err)
	}

	res, err := Load("")
	if err != nil {
		t.Fatalf("Load zero-YAML: %v", err)
	}
	want := filepath.Join(dataDir, "skills")
	if res.Config.Skills == nil || len(res.Config.Skills.Roots) != 1 || res.Config.Skills.Roots[0] != want {
		t.Fatalf("zero-YAML skills.roots = %v, want [%q]", res.Config.Skills.Roots, want)
	}

	eff, err := LoadEffective(&EffectiveOptions{})
	if err != nil {
		t.Fatalf("LoadEffective zero-YAML: %v", err)
	}
	if eff.Config.Skills == nil || len(eff.Config.Skills.Roots) != 1 || eff.Config.Skills.Roots[0] != want {
		t.Fatalf("LoadEffective zero-YAML skills.roots = %v, want [%q]", eff.Config.Skills.Roots, want)
	}
}

func TestLoad_ExplicitSkillsRootPreserved(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	t.Setenv("HOME", home)
	t.Setenv("AURA_STORAGE_PATH", dataDir)

	path := writeSkillsConfig(t, validSkillsBase)
	res, err := LoadWithOptions(path, execLinuxOptions(t))
	if err != nil {
		t.Fatalf("LoadWithOptions explicit /srv/aura/skills: %v", err)
	}
	if len(res.Config.Skills.Roots) != 1 || res.Config.Skills.Roots[0] != "/srv/aura/skills" {
		t.Fatalf("explicit YAML skills.roots = %v, want [/srv/aura/skills]", res.Config.Skills.Roots)
	}

	t.Setenv("AURA_SKILLS_ROOTS", "/srv/aura/skills")
	envRes, err := Load("")
	if err != nil {
		t.Fatalf("Load zero-YAML with explicit AURA_SKILLS_ROOTS: %v", err)
	}
	if len(envRes.Config.Skills.Roots) != 1 || envRes.Config.Skills.Roots[0] != "/srv/aura/skills" {
		t.Fatalf("explicit env skills.roots = %v, want [/srv/aura/skills]", envRes.Config.Skills.Roots)
	}
}
