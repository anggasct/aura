package capability

import (
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestVoiceNativeCapabilityGating(t *testing.T) {
	t.Parallel()
	reg, err := BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}

	t.Run("active on native-linux with voice-native-runtime dependency", func(t *testing.T) {
		t.Parallel()
		build, err := NewBuild(string(ProfileNativeLinux), []string{CapabilityVoiceNative}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		report, err := reg.Resolve(build, []string{CapabilityVoiceNative}, Dependencies{
			DependencyVoiceNativeRuntime: true,
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if !slices.Contains(report.Active(), CapabilityVoiceNative) {
			t.Fatalf("active = %v, want %s", report.Active(), CapabilityVoiceNative)
		}
		st, ok := report.Status(CapabilityVoiceNative)
		if !ok || st.State != StateEnabled || !st.Available || !st.Compiled {
			t.Fatalf("status = %+v (ok=%v), want enabled/available/compiled", st, ok)
		}
	})

	t.Run("missing dependency when voice-native-runtime is absent", func(t *testing.T) {
		t.Parallel()
		build, err := NewBuild(string(ProfileNativeLinux), []string{CapabilityVoiceNative}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		report, err := reg.Resolve(build, []string{CapabilityVoiceNative}, Dependencies{})
		if !fault.HasCode(err, ErrorCodeDependencyMissing) {
			t.Fatalf("Resolve err = %v, want %s", err, ErrorCodeDependencyMissing)
		}
		if slices.Contains(report.Active(), CapabilityVoiceNative) {
			t.Fatalf("voice-native must not be active without dependency: %v", report.Active())
		}
		st, ok := report.Status(CapabilityVoiceNative)
		if !ok || st.State != StateMissing || st.MissingDependency != DependencyVoiceNativeRuntime {
			t.Fatalf("status = %+v (ok=%v), want missing %s", st, ok, DependencyVoiceNativeRuntime)
		}
	})

	for _, tc := range []struct {
		name    string
		profile Profile
		goos    string
	}{
		{name: "core on linux", profile: ProfileCore, goos: "linux"},
		{name: "core on darwin", profile: ProfileCore, goos: "darwin"},
		{name: "exec-linux", profile: ProfileExecLinux, goos: "linux"},
		{name: "browser-linux", profile: ProfileBrowserLinux, goos: "linux"},
	} {
		t.Run("rejected on "+tc.name, func(t *testing.T) {
			t.Parallel()
			build, err := NewBuild(string(tc.profile), []string{CapabilityVoiceNative}, tc.goos)
			if err != nil {
				t.Fatalf("NewBuild: %v", err)
			}
			report, err := reg.Resolve(build, []string{CapabilityVoiceNative}, Dependencies{
				DependencyVoiceNativeRuntime: true,
			})
			if !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
				t.Fatalf("Resolve err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
			}
			if slices.Contains(report.Active(), CapabilityVoiceNative) {
				t.Fatalf("voice-native must not be active on %s: %v", tc.name, report.Active())
			}
		})
	}
}
