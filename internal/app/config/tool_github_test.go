package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestBuiltinProviderGitHubFullyRetired(t *testing.T) {
	registry, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	if _, err := registry.Resolve(capability.Build{}, []string{"provider-github"}, nil); err == nil {
		t.Fatal("provider-github is still registered in BuiltinRegistry")
	}

	body := "version: 1\ntools:\n  github:\n    credentials:\n      - name: ci\n        ref: env://AURA_GITHUB_TOKEN\n"
	_, err = Load(writeTempConfig(t, body))
	if err == nil {
		t.Fatal("Load accepted retired tools.github section")
	}
	var coded *fault.Error[configkit.ErrorCode]
	if !errors.As(err, &coded) || coded.Code != configkit.ErrorCodeUnknownKey {
		t.Fatalf("error = %v, want %s", err, configkit.ErrorCodeUnknownKey)
	}
	if !strings.Contains(err.Error(), "tools.github") {
		t.Errorf("error = %v, want tools.github path", err)
	}
}
