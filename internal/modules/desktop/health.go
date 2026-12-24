package desktop

import (
	"context"
	"runtime"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
)

const (
	HealthCheckName          = "desktop_virtual_runtime"
	FindingDesktopRuntimeOK  = "desktop_runtime_ok"
	defaultHealthCheckTimout = 5 * time.Second
)

type healthChecker struct {
	mod *Module
}

func checkRuntimeHealth(cfg *Config, goos string, now time.Time) health.Finding {
	if cfg == nil || !cfg.Enabled {
		return health.Finding{
			Component: ComponentDesktop,
			Code:      FindingDesktopRuntimeOK,
			Status:    health.StatusUp,
			Detail:    "disabled",
			CheckedAt: now,
		}
	}
	if goos != SupportedOS && cfg.LiveNode.Enabled {
		return health.Finding{
			Component: ComponentDesktop,
			Code:      FindingDesktopRuntimeOK,
			Status:    health.StatusUp,
			Detail:    "live_node_only",
			CheckedAt: now,
		}
	}
	ok, reason := CheckVirtualRuntimeSupport(cfg.Virtual.DisplayBackend)
	if !ok {
		return health.Finding{
			Component: ComponentDesktop,
			Code:      string(ErrorCodeCapabilityUnavailable),
			Status:    health.StatusDegraded,
			Detail:    string(ErrorCodeCapabilityUnavailable) + ": " + reason,
			CheckedAt: now,
		}
	}
	return health.Finding{
		Component: ComponentDesktop,
		Code:      FindingDesktopRuntimeOK,
		Status:    health.StatusUp,
		Detail:    "ready",
		CheckedAt: now,
	}
}

func (c healthChecker) Check(_ context.Context) []health.Finding {
	now := time.Now().UTC()
	if c.mod == nil {
		return []health.Finding{{
			Component: ComponentDesktop,
			Code:      FindingDesktopRuntimeOK,
			Status:    health.StatusUp,
			Detail:    "disabled",
			CheckedAt: now,
		}}
	}
	return []health.Finding{checkRuntimeHealth(&c.mod.cfg, runtime.GOOS, now)}
}

func (m *Module) HealthChecks() []health.RegisteredCheck {
	return []health.RegisteredCheck{
		{
			ID:      HealthCheckName,
			Checker: healthChecker{mod: m},
			Timeout: defaultHealthCheckTimout,
		},
	}
}
