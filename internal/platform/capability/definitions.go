package capability

const (
	CapabilityVoiceNative  = "voice-native"
	CapabilityMatrixNative = "matrix-native"
	CapabilityDesktopLinux = "desktop-linux"

	DependencyProcessContainment  = "process-containment"
	DependencyInterpreterRuntime  = "interpreter-runtime"
	DependencyBrowserRuntime      = "browser-runtime"
	DependencyDesktopRuntime      = "desktop-runtime"
	DependencyVoiceNativeRuntime  = "voice-native-runtime"
	DependencyMatrixNativeRuntime = "matrix-native-runtime"
)

func BuiltinRegistry() (Registry, error) {
	return NewRegistry(
		Definition{
			Name:       "exec-linux",
			Effectful:  true,
			Profiles:   []Profile{ProfileExecLinux, ProfileNativeLinux},
			Dependency: DependencyProcessContainment,
		},
		Definition{
			Name:       "code-interpreter",
			Effectful:  true,
			Profiles:   []Profile{ProfileExecLinux, ProfileNativeLinux},
			Dependency: DependencyInterpreterRuntime,
		},
		Definition{
			Name:       "browser-linux",
			Effectful:  true,
			Profiles:   []Profile{ProfileBrowserLinux, ProfileNativeLinux},
			Dependency: DependencyBrowserRuntime,
		},
		Definition{
			Name:       CapabilityDesktopLinux,
			Effectful:  true,
			Profiles:   []Profile{ProfileBrowserLinux, ProfileNativeLinux},
			Dependency: DependencyDesktopRuntime,
		},
		Definition{
			Name:       CapabilityVoiceNative,
			Effectful:  true,
			Profiles:   []Profile{ProfileNativeLinux},
			Dependency: DependencyVoiceNativeRuntime,
		},
		Definition{
			Name:       CapabilityMatrixNative,
			Effectful:  true,
			Profiles:   []Profile{ProfileNativeLinux},
			Dependency: DependencyMatrixNativeRuntime,
		},
		Definition{
			Name:     "workspace-read",
			Profiles: []Profile{ProfileExecLinux, ProfileNativeLinux},
		},
		Definition{
			Name:      "workspace-write",
			Effectful: true,
			Profiles:  []Profile{ProfileExecLinux, ProfileNativeLinux},
		},
		Definition{
			Name:     "public-web",
			Profiles: []Profile{ProfileCore, ProfileExecLinux, ProfileBrowserLinux, ProfileNativeLinux},
		},
		Definition{
			Name:     "provider-search",
			Profiles: []Profile{ProfileCore, ProfileExecLinux, ProfileBrowserLinux, ProfileNativeLinux},
		},
	)
}
