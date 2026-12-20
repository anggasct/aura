package desktop

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
)

func TestDependenciesRequiresLinuxAndProcessContainment(t *testing.T) {
	t.Parallel()

	withSandbox := capability.Dependencies{
		capability.DependencyProcessContainment: true,
	}
	gotLinux := Dependencies("linux", withSandbox)
	if !gotLinux[capability.DependencyDesktopRuntime] {
		t.Fatal("expected desktop-runtime dependency on linux with process containment")
	}

	gotDarwin := Dependencies("darwin", withSandbox)
	if gotDarwin[capability.DependencyDesktopRuntime] {
		t.Fatal("expected desktop-runtime dependency to be false on darwin")
	}

	gotNoSandbox := Dependencies("linux", capability.Dependencies{})
	if gotNoSandbox[capability.DependencyDesktopRuntime] {
		t.Fatal("expected desktop-runtime dependency to be false without process containment")
	}
}
