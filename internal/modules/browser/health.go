package browser

import (
	"context"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/platform/health"
)

const (
	HealthCheckName          = "browser_runtime"
	RemediationInstall       = "install-browser-runtime"
	FindingPinStale          = "browser_pin_stale"
	FindingRuntimeUnverified = "browser_runtime_unverified"
	FindingRuntimeOK         = "browser_runtime_ok"
	defaultHealthTimeout     = 10 * time.Second
)

type healthChecker struct {
	mod *Module
}

func (c healthChecker) Check(ctx context.Context) []health.Finding {
	return c.mod.checkHealthFindings(ctx)
}

func (m *Module) HealthChecks() []health.RegisteredCheck {
	if m == nil || !m.capabilityActive {
		return nil
	}
	return []health.RegisteredCheck{
		{
			ID:          HealthCheckName,
			Checker:     healthChecker{mod: m},
			Timeout:     defaultHealthTimeout,
			Remediation: RemediationInstall,
		},
	}
}

func (m *Module) checkHealthFindings(ctx context.Context) []health.Finding {
	now := m.now().UTC()
	res, err := m.store.Verify(ctx, dist.DefaultRuntimeID, m.maxPinAge())
	if err != nil {
		return []health.Finding{{
			Component: ComponentBrowser,
			Code:      FindingRuntimeUnverified,
			Status:    health.StatusDegraded,
			Detail:    "browser runtime verification failed",
			CheckedAt: now,
		}}
	}
	m.recordVerification(&res)
	if !res.Verified {
		return []health.Finding{{
			Component: ComponentBrowser,
			Code:      FindingRuntimeUnverified,
			Status:    health.StatusDegraded,
			Detail:    fmt.Sprintf("browser runtime %s %s is not verified (%s)", res.ID, res.Version, res.FailureSummary),
			CheckedAt: now,
		}}
	}
	if res.PinStale {
		return []health.Finding{{
			Component: ComponentBrowser,
			Code:      FindingPinStale,
			Status:    health.StatusDegraded,
			Detail:    fmt.Sprintf("browser runtime %s %s pin age %dd exceeds configured max_pin_age", res.ID, res.Version, res.PinAgeDays),
			CheckedAt: now,
		}}
	}
	return []health.Finding{{
		Component: ComponentBrowser,
		Code:      FindingRuntimeOK,
		Status:    health.StatusUp,
		Detail:    fmt.Sprintf("browser runtime %s %s verified", res.ID, res.Version),
		CheckedAt: now,
	}}
}
