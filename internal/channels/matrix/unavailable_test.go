//go:build !matrix_native

package matrix

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestUnavailableWithoutMatrixNativeTag(t *testing.T) {
	t.Parallel()
	probe := ProbeNative()
	if probe.Compiled || probe.Available {
		t.Fatalf("ProbeNative() = %+v, want unavailable", probe)
	}
	deps := MatrixNativeDependencies(capability.Dependencies{})
	if deps[capability.DependencyMatrixNativeRuntime] {
		t.Fatal("MatrixNativeDependencies must not mark runtime available without matrix_native tag")
	}
	cfg := validEnabledConfig()
	adapter, err := New(&Deps{Config: &cfg, DataDir: t.TempDir()})
	if adapter != nil {
		t.Fatal("New returned non-nil adapter without matrix_native tag")
	}
	if !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("New err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
	}
}
