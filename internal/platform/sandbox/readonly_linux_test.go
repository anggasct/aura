//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestProfileReadOnlyBlocksWorkspaceWrites(t *testing.T) {
	ws := t.TempDir()

	invalidSpec := &Spec{
		Profile:        ProfileReadOnly,
		WorkingDir:     ws,
		ReadWritePaths: []string{ws},
		Limits:         Limits{Timeout: 5 * time.Second},
	}
	if err := invalidSpec.validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("validate(ProfileReadOnly with ReadWritePaths) = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	primitives, err := Negotiate()
	if err != nil {
		t.Fatalf("Negotiate: %v", err)
	}
	target := filepath.Join(ws, "blocked.txt")
	spec := &Spec{
		Profile:    ProfileReadOnly,
		WorkingDir: ws,
		AllowEnv:   []string{"PATH=/usr/bin:/bin"},
		Limits: Limits{
			Timeout:        5 * time.Second,
			MaxOutputBytes: 4096,
		},
	}
	res, runErr := Run(t.Context(), spec, "/bin/sh", "-c", "touch blocked.txt")
	if Require(primitives) != nil {
		if !fault.HasCode(runErr, ErrorCodeSandboxUnavailable) {
			t.Fatalf("Run without primitives = %v, want %s", runErr, ErrorCodeSandboxUnavailable)
		}
		return
	}
	if runErr != nil {
		t.Fatalf("Run(ProfileReadOnly): %v", runErr)
	}
	if res.ExitCode == 0 {
		t.Fatalf("write inside ProfileReadOnly unexpectedly succeeded (exit 0)")
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("blocked.txt should not exist after ProfileReadOnly write attempt (stat err: %v)", statErr)
	}
}
