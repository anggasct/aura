package desktop

import (
	"maps"
	"runtime"

	"github.com/anggasct/aura/internal/platform/capability"
)

const SupportedOS = "linux"

func Supported(goos string) bool {
	return goos == SupportedOS
}

func HostSupported() bool {
	return Supported(runtime.GOOS)
}

func Dependencies(goos string, base capability.Dependencies) capability.Dependencies {
	out := make(capability.Dependencies, len(base)+1)
	maps.Copy(out, base)
	if Supported(goos) && base[capability.DependencyProcessContainment] {
		out[capability.DependencyDesktopRuntime] = true
	}
	return out
}

func HostDependencies(base capability.Dependencies) capability.Dependencies {
	return Dependencies(runtime.GOOS, base)
}
