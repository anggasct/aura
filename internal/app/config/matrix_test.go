package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/capability"
)

func TestMatrixConfigRequiresMatrixNativeProfileAndHidesIdentifiersInInspect(t *testing.T) {
	t.Parallel()
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlBody := `
version: 1
capabilities:
  enabled:
    - matrix-native
children: {}
context: {}
profile: {}
skills: {}
tools: {}
vision: {}
channels:
  matrix:
    enabled: true
    instance: owner
    homeserver: "https://matrix.secret-host.example"
    user_id: "@aura-bot:secret-host.example"
    device_id: "SECRETDEV01"
    access_token_ref: "env://AURA_MATRIX_TEST_TOKEN"
    allowed_user_ids:
      - "@owner-person:secret-host.example"
    allowed_room_ids:
      - "!secretroomid:secret-host.example"
    require_verified_devices: true
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	coreBuild, err := capability.NewBuild(string(capability.ProfileCore), nil, "linux")
	if err != nil {
		t.Fatalf("NewBuild core: %v", err)
	}
	if _, err := appconfig.LoadWithOptions(cfgPath, appconfig.LoadOptions{
		Build:    coreBuild,
		Registry: reg,
	}); err == nil {
		t.Fatal("LoadWithOptions on core profile succeeded, want error")
	}

	nativeBuild, err := capability.NewBuild(string(capability.ProfileNativeLinux), []string{capability.CapabilityMatrixNative}, "linux")
	if err != nil {
		t.Fatalf("NewBuild native: %v", err)
	}
	res, err := appconfig.LoadWithOptions(cfgPath, appconfig.LoadOptions{
		Build:    nativeBuild,
		Registry: reg,
		Dependencies: capability.Dependencies{
			capability.DependencyMatrixNativeRuntime: true,
		},
	})
	if err != nil {
		t.Fatalf("LoadWithOptions on native-linux with matrix-native: %v", err)
	}
	if !res.Config.Channels.Matrix.Enabled {
		t.Fatal("expected channels.matrix.enabled = true")
	}

	snap, err := appconfig.Inspect(res.Config, res.CapabilityReport, "channels")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	encoded, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("json.Marshal(Inspect): %v", err)
	}
	dump := string(encoded)
	for _, forbidden := range []string{
		"secret-host.example",
		"aura-bot",
		"SECRETDEV01",
		"owner-person",
		"secretroomid",
		"AURA_MATRIX_TEST_TOKEN",
	} {
		if strings.Contains(dump, forbidden) {
			t.Fatalf("config inspect leaked sensitive identifier %q in %s", forbidden, dump)
		}
	}
}
