//go:build unix

package server

import (
	"errors"
	"slices"
	"testing"
)

func TestReplaceProcessWithUnixExecAndFallback(t *testing.T) {
	t.Run("invokes exec with resolved executable args and env", func(t *testing.T) {
		var gotPath string
		var gotArgv []string
		var gotEnvv []string
		code := replaceProcessWith(
			"/opt/aura/bin/aura",
			nil,
			[]string{"aura", "server", "--config", "/etc/aura.yaml"},
			[]string{"HOME=/tmp"},
			discardLogger(),
			func(argv0 string, argv, envv []string) error {
				gotPath = argv0
				gotArgv = slices.Clone(argv)
				gotEnvv = slices.Clone(envv)
				return nil
			},
		)
		if code != 0 {
			t.Fatalf("code = %d, want 0", code)
		}
		if gotPath != "/opt/aura/bin/aura" {
			t.Fatalf("exec path = %q, want /opt/aura/bin/aura", gotPath)
		}
		if !slices.Equal(gotArgv, []string{"aura", "server", "--config", "/etc/aura.yaml"}) {
			t.Fatalf("argv = %v", gotArgv)
		}
		if !slices.Equal(gotEnvv, []string{"HOME=/tmp"}) {
			t.Fatalf("envv = %v", gotEnvv)
		}
	})

	t.Run("exec failure exits with 75", func(t *testing.T) {
		code := replaceProcessWith(
			"/opt/aura/bin/aura",
			nil,
			[]string{"aura", "server"},
			nil,
			discardLogger(),
			func(string, []string, []string) error {
				return errors.New("enoent")
			},
		)
		if code != ExitCodeRestartRequested {
			t.Fatalf("code = %d, want %d", code, ExitCodeRestartRequested)
		}
	})

	t.Run("unresolved executable exits with 75", func(t *testing.T) {
		execCalled := false
		code := replaceProcessWith(
			"",
			errors.New("executable unknown"),
			[]string{"aura", "server"},
			nil,
			discardLogger(),
			func(string, []string, []string) error {
				execCalled = true
				return nil
			},
		)
		if code != ExitCodeRestartRequested {
			t.Fatalf("code = %d, want %d", code, ExitCodeRestartRequested)
		}
		if execCalled {
			t.Fatal("exec must not be called when executable path resolution failed")
		}
	})
}
