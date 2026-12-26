//go:build !linux

package sandbox

import (
	"runtime"
	"testing"
)

func TestProbeContainmentNonLinuxReportsUnconfined(t *testing.T) {
	res := ProbeContainment(t.Context())
	if res.Locked {
		t.Fatalf("expected Locked=false on %s, got %+v", runtime.GOOS, res)
	}
	switch runtime.GOOS {
	case "darwin":
		if res.Reason != "macos_unconfined" {
			t.Fatalf("Reason = %q, want macos_unconfined", res.Reason)
		}
	case "windows":
		if res.Reason != "windows_unconfined" {
			t.Fatalf("Reason = %q, want windows_unconfined", res.Reason)
		}
	default:
		if res.Reason == "" {
			t.Fatalf("expected non-empty unconfined reason on %s", runtime.GOOS)
		}
	}
}
