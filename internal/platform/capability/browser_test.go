package capability

import (
	"slices"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestBrowserLinuxCapabilityGating(t *testing.T) {
	t.Parallel()
	reg, err := BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}

	t.Run("active on native-linux with browser-runtime dependency", func(t *testing.T) {
		t.Parallel()
		build, err := NewBuild(string(ProfileNativeLinux), []string{"browser-linux"}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		report, err := reg.Resolve(build, []string{"browser-linux"}, Dependencies{
			DependencyBrowserRuntime: true,
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if !slices.Contains(report.Active(), "browser-linux") {
			t.Fatalf("active = %v, want browser-linux", report.Active())
		}
	})

	t.Run("active on browser-linux profile with browser-runtime dependency", func(t *testing.T) {
		t.Parallel()
		build, err := NewBuild(string(ProfileBrowserLinux), []string{"browser-linux"}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		report, err := reg.Resolve(build, []string{"browser-linux"}, Dependencies{
			DependencyBrowserRuntime: true,
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if !slices.Contains(report.Active(), "browser-linux") {
			t.Fatalf("active = %v, want browser-linux", report.Active())
		}
	})

	t.Run("unavailable without browser-runtime dependency", func(t *testing.T) {
		t.Parallel()
		build, err := NewBuild(string(ProfileNativeLinux), []string{"browser-linux"}, "linux")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		report, err := reg.Resolve(build, []string{"browser-linux"}, Dependencies{})
		if !fault.HasCode(err, ErrorCodeDependencyMissing) {
			t.Fatalf("Resolve err = %v, want %s", err, ErrorCodeDependencyMissing)
		}
		if slices.Contains(report.Active(), "browser-linux") {
			t.Fatalf("browser-linux must not be active without dependency: %v", report.Active())
		}
	})

	t.Run("rejected on core profile", func(t *testing.T) {
		t.Parallel()
		build, err := NewBuild(string(ProfileCore), []string{"browser-linux"}, "darwin")
		if err != nil {
			t.Fatalf("NewBuild: %v", err)
		}
		report, err := reg.Resolve(build, []string{"browser-linux"}, Dependencies{
			DependencyBrowserRuntime: true,
		})
		if !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
			t.Fatalf("Resolve err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
		}
		if slices.Contains(report.Active(), "browser-linux") {
			t.Fatalf("browser-linux must not be active on core/darwin: %v", report.Active())
		}
	})
}
