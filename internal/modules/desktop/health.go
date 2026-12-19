package desktop

import (
	"context"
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

func (c healthChecker) Check(_ context.Context) []health.Finding {
	now := time.Now().UTC()
	if c.mod == nil || !c.mod.cfg.Enabled {
		return []health.Finding{{
			Component: ComponentDesktop,
			Code:      FindingDesktopRuntimeOK,
			Status:    health.StatusUp,
			Detail:    "disabled",
			CheckedAt: now,
		}}
	}
	ok, reason := CheckVirtualRuntimeSupport(c.mod.cfg.Virtual.DisplayBackend)
	if !ok {
		return []health.Finding{{
			Component: ComponentDesktop,
			Code:      string(ErrorCodeCapabilityUnavailable),
			Status:    health.StatusDegraded,
			Detail:    string(ErrorCodeCapabilityUnavailable) + ": " + reason,
			CheckedAt: now,
		}}
	}
	return []health.Finding{{
		Component: ComponentDesktop,
		Code:      FindingDesktopRuntimeOK,
		Status:    health.StatusUp,
		Detail:    "ready",
		CheckedAt: now,
	}}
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
