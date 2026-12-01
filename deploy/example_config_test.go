package deploy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/anggasct/aura/internal/app"
	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestShippedAndExampleConfigsValidateAcrossBuildProfiles(t *testing.T) {
	t.Setenv("AURA_CONFIG", "")

	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	coreBuild, err := capability.ParseBuild(string(capability.ProfileCore), "", "linux")
	if err != nil {
		t.Fatalf("ParseBuild(core): %v", err)
	}
	execBuild, err := capability.ParseBuild(string(capability.ProfileExecLinux), "exec-linux", "linux")
	if err != nil {
		t.Fatalf("ParseBuild(exec-linux): %v", err)
	}

	for _, file := range []string{"aura.yaml", "aura.example.yaml"} {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			if secret.ContainsCredentialPattern(string(raw)) {
				t.Fatalf("%s contains a credential pattern", file)
			}

			res, err := appconfig.LoadWithOptions(file, appconfig.LoadOptions{
				Build:    coreBuild,
				Registry: registry,
			})
			if err != nil {
				t.Fatalf("LoadWithOptions(%s, core): %v", file, err)
			}
			if err := app.ValidateConfig(res.Config); err != nil {
				t.Fatalf("ValidateConfig(%s): %v", file, err)
			}
		})
	}

	execRes, err := appconfig.LoadWithOptions("aura.example.yaml", appconfig.LoadOptions{
		Build:        execBuild,
		Registry:     registry,
		Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true},
	})
	if err != nil {
		t.Fatalf("LoadWithOptions(aura.example.yaml, exec-linux): %v", err)
	}
	if err := app.ValidateConfig(execRes.Config); err != nil {
		t.Fatalf("ValidateConfig(aura.example.yaml, exec-linux): %v", err)
	}

	rawExample, err := os.ReadFile("aura.example.yaml")
	if err != nil {
		t.Fatalf("read aura.example.yaml: %v", err)
	}
	var top map[string]any
	if err := yaml.Unmarshal(rawExample, &top); err != nil {
		t.Fatalf("unmarshal aura.example.yaml: %v", err)
	}
	for _, section := range []string{
		"models", "storage", "tools", "channels", "broadcast", "skills",
		"children", "memory", "profile", "context", "vision", "replay", "plugins",
	} {
		if _, ok := top[section]; !ok {
			t.Errorf("aura.example.yaml missing required section %q", section)
		}
	}
	text := string(rawExample)
	if !strings.Contains(text, "env://") || !strings.Contains(text, "file:///") {
		t.Errorf("aura.example.yaml must document both env:// and file:/// secret placeholders")
	}
	if execRes.Config.Memory.EmbeddingEnabled {
		t.Errorf("aura.example.yaml must keep memory.embedding_enabled false by default")
	}
	if execRes.Config.Profile != nil && execRes.Config.Profile.EmbeddingEnabled {
		t.Errorf("aura.example.yaml must keep profile.embedding_enabled false by default")
	}
	if execRes.Config.Knowledge != nil && execRes.Config.Knowledge.Embedding != nil {
		t.Errorf("aura.example.yaml must keep knowledge.embedding disabled by default")
	}
	for _, needle := range []string{
		"event_ttl:",
		"api_style: gemini",
		"gemini-embedding-001",
		"api_style: openai",
		"text-embedding-3-small",
		"api_style: ollama",
		"bge-m3",
		"omit_dimensions: true",
	} {
		if !strings.Contains(text, needle) {
			t.Errorf("aura.example.yaml missing expected embedding documentation %q", needle)
		}
	}

	uncommented := uncommentExampleSnippets(text)
	uncommentedPath := filepath.Join(t.TempDir(), "example-uncommented.yaml")
	if err := os.WriteFile(uncommentedPath, []byte(uncommented), 0o600); err != nil {
		t.Fatalf("write uncommented example: %v", err)
	}
	uncommentedRes, err := appconfig.LoadWithOptions(uncommentedPath, appconfig.LoadOptions{
		Build:        execBuild,
		Registry:     registry,
		Dependencies: capability.Dependencies{capability.DependencyProcessContainment: true},
	})
	if err != nil {
		t.Fatalf("LoadWithOptions(uncommented aura.example.yaml, exec-linux): %v", err)
	}
	if err := app.ValidateConfig(uncommentedRes.Config); err != nil {
		t.Fatalf("ValidateConfig(uncommented aura.example.yaml): %v", err)
	}
	if uncommentedRes.Config.Knowledge == nil || uncommentedRes.Config.Knowledge.Embedding == nil {
		t.Fatalf("uncommented aura.example.yaml did not parse knowledge.embedding")
	}
	if uncommentedRes.Config.Knowledge.Embedding.APIStyle != "gemini" {
		t.Errorf("uncommented knowledge.embedding.api_style = %q, want gemini", uncommentedRes.Config.Knowledge.Embedding.APIStyle)
	}
}

func uncommentExampleSnippets(raw string) string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		idx := strings.Index(line, "# ")
		if idx >= 0 && strings.TrimSpace(line[:idx]) == "" {
			candidate := line[idx+2:]
			trimmed := strings.TrimSpace(candidate)
			key, _, hasColon := strings.Cut(trimmed, ":")
			isYAMLKey := hasColon && key != "" && key[0] >= 'a' && key[0] <= 'z' && !strings.ContainsAny(key, " \t")
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") && (strings.HasPrefix(trimmed, "- ") || isYAMLKey) {
				out = append(out, line[:idx]+candidate)
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
