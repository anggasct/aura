package deploy_test

import (
	"os"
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
}
