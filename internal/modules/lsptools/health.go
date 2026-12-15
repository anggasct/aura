package lsptools

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
)

const (
	HealthCheckName           = "lsp"
	ComponentLSP              = "lsp"
	RemediationInstallLSP     = "install-lsp-server"
	FindingProfileReady       = "lsp_profile_ready"
	FindingProfileUnavailable = "lsp_profile_unavailable"
	defaultHealthTimeout      = 10 * time.Second
)

type healthChecker struct {
	cfg      Config
	resolver func(p *Profile) (string, error)
	prober   ProfileProberFunc
	now      func() time.Time
}

func HealthChecks(cfg Config, timeout time.Duration) []health.RegisteredCheck {
	return HealthChecksWithDeps(cfg, timeout, resolveProfileExecutable, defaultProfileProber, time.Now)
}

func HealthChecksWithDeps(cfg Config, timeout time.Duration, resolver func(p *Profile) (string, error), prober ProfileProberFunc, now func() time.Time) []health.RegisteredCheck {
	if !cfg.Enabled {
		return nil
	}
	if timeout <= 0 {
		timeout = defaultHealthTimeout
	}
	if resolver == nil {
		resolver = resolveProfileExecutable
	}
	if now == nil {
		now = time.Now
	}
	cfgCopy := cfg
	cfgCopy.Profiles = maps.Clone(cfg.Profiles)
	return []health.RegisteredCheck{
		{
			ID: HealthCheckName,
			Checker: &healthChecker{
				cfg:      cfgCopy,
				resolver: resolver,
				prober:   prober,
				now:      now,
			},
			Timeout:     timeout,
			Remediation: RemediationInstallLSP,
		},
	}
}

func (c *healthChecker) Check(ctx context.Context) []health.Finding {
	checkedAt := c.now().UTC()
	names := slices.Sorted(maps.Keys(c.cfg.Profiles))
	findings := make([]health.Finding, 0, len(names))
	for _, name := range names {
		prof, ok := LookupProfileExact(name)
		if !ok {
			findings = append(findings, health.Finding{
				Component: ComponentLSP,
				Scope:     name,
				Code:      FindingProfileUnavailable,
				Status:    health.StatusDegraded,
				Detail:    fmt.Sprintf("LSP profile %q is not a reviewed profile", name),
				CheckedAt: checkedAt,
			})
			continue
		}
		prof.ExpectedSHA256 = c.cfg.Profiles[name].BinarySHA256
		executable, err := c.resolver(&prof)
		if err == nil && c.prober != nil {
			err = c.prober(ctx, &prof, executable)
		}
		if err != nil {
			findings = append(findings, health.Finding{
				Component: ComponentLSP,
				Scope:     name,
				Code:      FindingProfileUnavailable,
				Status:    health.StatusDegraded,
				Detail:    err.Error(),
				CheckedAt: checkedAt,
			})
			continue
		}
		findings = append(findings, health.Finding{
			Component: ComponentLSP,
			Scope:     name,
			Code:      FindingProfileReady,
			Status:    health.StatusUp,
			Detail:    fmt.Sprintf("LSP profile %s (%s) ready", name, prof.Binary),
			CheckedAt: checkedAt,
		})
	}
	return findings
}
