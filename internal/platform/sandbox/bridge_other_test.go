//go:build !linux

package sandbox

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestStartBridgeUnavailableOnNonLinux(t *testing.T) {
	spec := &Spec{
		Profile:    ProfileInterpreter,
		WorkingDir: t.TempDir(),
		Limits: Limits{
			MemoryBytes:     256 << 20,
			CPUTime:         time.Second,
			MaxOutputBytes:  16 << 10,
			MaxOpenFiles:    128,
			MaxProcesses:    16,
			FileBytes:       8 << 20,
			Timeout:         time.Second,
			NoProcessRlimit: true,
			RunDirBytes:     16 << 20,
		},
	}
	if _, err := StartBridge(t.Context(), spec, BridgeOptions{}, "python3"); !fault.HasCode(err, ErrorCodeSandboxUnavailable) {
		t.Fatalf("StartBridge on !linux = %v, want %q", err, ErrorCodeSandboxUnavailable)
	}
}
