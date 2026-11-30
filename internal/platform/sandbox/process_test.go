package sandbox

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestStartProcessValidation(t *testing.T) {
	t.Parallel()
	if _, err := StartProcess(t.Context(), nil, ProcessOptions{}, "echo"); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("nil spec err = %v, want %s", err, ErrorCodeSandboxInitFailed)
	}
	spec := &Spec{
		WorkingDir:   t.TempDir(),
		AllowNetwork: true,
		Limits:       Limits{Timeout: time.Second},
	}
	if _, err := StartProcess(t.Context(), spec, ProcessOptions{}, "echo"); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("AllowNetwork spec err = %v, want %s", err, ErrorCodeSandboxInitFailed)
	}
	spec.AllowNetwork = false
	if _, err := StartProcess(t.Context(), spec, ProcessOptions{}, "   "); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("empty command err = %v, want %s", err, ErrorCodeSandboxInitFailed)
	}

	var nilProc *Process
	<-nilProc.Done()
	if got := nilProc.Wait(); got.ExitCode != 0 {
		t.Fatalf("nil Wait() = %+v", got)
	}
	if got := nilProc.Stop(t.Context(), time.Second); got.ExitCode != 0 {
		t.Fatalf("nil Stop() = %+v", got)
	}
}
