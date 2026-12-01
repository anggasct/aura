//go:build linux

package app

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/gittools"
)

func TestGitToolsOptIn(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-model-key")

	buildWithToolsYAML := func(t *testing.T, gitBlock string) *App {
		t.Helper()
		ws := filepath.Join(t.TempDir(), "workspace")
		extra := fmt.Sprintf("tools:\n  workspace: %s\n%s", ws, gitBlock)
		cfgPath := writeChatCompositionConfig(t, extra)
		loaded := loadCompositionConfig(t, cfgPath)
		built := buildApp(t, chatCompositionOptions(loaded, io.Discard))
		t.Cleanup(func() { _ = built.Close(t.Context()) })
		return built
	}

	gitToolNames := func(a *App) []string {
		var names []string
		for _, def := range a.builtin.Broker().Definitions() {
			if strings.HasPrefix(def.Name, "git_") {
				names = append(names, def.Name)
			}
		}
		return names
	}

	t.Run("omitted tools.git registers zero git tools", func(t *testing.T) {
		built := buildWithToolsYAML(t, "")
		if got := gitToolNames(built); len(got) != 0 {
			t.Fatalf("git tools registered when omitted = %v, want 0", got)
		}
	})

	t.Run("disabled tools.git registers zero git tools", func(t *testing.T) {
		built := buildWithToolsYAML(t, "  git:\n    enabled: false\n")
		if got := gitToolNames(built); len(got) != 0 {
			t.Fatalf("git tools registered when disabled = %v, want 0", got)
		}
	})

	t.Run("enabled tools.git registers all six git tools", func(t *testing.T) {
		built := buildWithToolsYAML(t, "  git:\n    enabled: true\n")
		if got := gitToolNames(built); len(got) != 6 {
			t.Fatalf("git tools registered when enabled = %v (%d), want 6", got, len(got))
		}
	})

	t.Run("enabled tools.git with allow_push false registers five git tools", func(t *testing.T) {
		built := buildWithToolsYAML(t, "  git:\n    enabled: true\n    allow_push: false\n")
		got := gitToolNames(built)
		if len(got) != 5 {
			t.Fatalf("git tools registered when allow_push=false = %v (%d), want 5", got, len(got))
		}
		for _, name := range got {
			if name == gittools.PushToolName {
				t.Fatal("git_push must not be registered when allow_push=false")
			}
		}
	})
}
