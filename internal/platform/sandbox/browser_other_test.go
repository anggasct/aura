//go:build !linux

package sandbox

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestLaunchBrowserFailsClosedOffLinux(t *testing.T) {
	t.Parallel()
	spec := &BrowserSpec{
		WorkingDir: t.TempDir(),
		Command:    "/usr/bin/true",
		Limits: Limits{
			MemoryBytes:  512 << 20,
			MaxProcesses: 128,
			FileBytes:    64 << 20,
			MaxOpenFiles: 512,
			RunDirBytes:  128 << 20,
			Timeout:      30 * time.Second,
		},
	}
	if _, err := LaunchBrowser(t.Context(), spec); !fault.HasCode(err, ErrorCodeSandboxUnavailable) {
		t.Fatalf("LaunchBrowser err = %v, want %s", err, ErrorCodeSandboxUnavailable)
	}
}
