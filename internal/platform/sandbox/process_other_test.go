//go:build !linux

package sandbox

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestStartProcessUnavailableOffLinux(t *testing.T) {
	t.Parallel()
	spec := &Spec{
		WorkingDir: t.TempDir(),
		Limits:     Limits{Timeout: time.Second},
	}
	_, err := StartProcess(t.Context(), spec, ProcessOptions{}, "echo", "hi")
	if !fault.HasCode(err, ErrorCodeSandboxUnavailable) {
		t.Fatalf("StartProcess off-linux err = %v, want %s", err, ErrorCodeSandboxUnavailable)
	}
}
