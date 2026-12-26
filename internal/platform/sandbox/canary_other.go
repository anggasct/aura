//go:build !linux

package sandbox

import (
	"context"
	"runtime"
)

func probeContainment(_ context.Context) ContainmentProbeResult {
	switch runtime.GOOS {
	case "darwin":
		return ContainmentProbeResult{Locked: false, Reason: "macos_unconfined"}
	case "windows":
		return ContainmentProbeResult{Locked: false, Reason: "windows_unconfined"}
	default:
		return ContainmentProbeResult{Locked: false, Reason: runtime.GOOS + "_unconfined"}
	}
}
