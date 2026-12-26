package smarthome

import (
	"context"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
)

const healthComponentSmartHome = "smarthome"

type healthChecker struct {
	service *Service
}

func (c healthChecker) Check(ctx context.Context) []health.Finding {
	if c.service == nil || !c.service.Config().Enabled {
		return nil
	}
	now := c.service.now().UTC()
	status := c.service.BridgeStatus()
	allowedCount := 0
	if entities, err := c.service.store.ListEntities(ctx, &EntityListFilter{Limit: 500}); err == nil {
		allowedCount = len(entities)
	}

	if status.AuthFailed {
		return []health.Finding{{
			ID:        "smarthome.bridge",
			Component: healthComponentSmartHome,
			Scope:     health.ScopeDaemon,
			Code:      string(ErrorCodeAuthFailed),
			Status:    health.StatusDown,
			Severity:  health.SeverityCritical,
			Detail:    fmt.Sprintf("Home Assistant authentication failed (allowed_entities=%d)", allowedCount),
			FirstSeen: now,
			LastSeen:  now,
			CheckedAt: now,
		}}
	}
	if !status.Online {
		return []health.Finding{{
			ID:        "smarthome.bridge",
			Component: healthComponentSmartHome,
			Scope:     health.ScopeDaemon,
			Code:      string(ErrorCodeBridgeOffline),
			Status:    health.StatusDegraded,
			Severity:  health.SeverityWarning,
			Detail:    fmt.Sprintf("Home Assistant bridge offline (allowed_entities=%d)", allowedCount),
			FirstSeen: now,
			LastSeen:  now,
			CheckedAt: now,
		}}
	}
	return []health.Finding{{
		ID:        "smarthome.bridge",
		Component: healthComponentSmartHome,
		Scope:     health.ScopeDaemon,
		Code:      "ok",
		Status:    health.StatusUp,
		Severity:  health.SeverityInfo,
		Detail:    fmt.Sprintf("Home Assistant bridge online (allowed_entities=%d)", allowedCount),
		FirstSeen: now,
		LastSeen:  now,
		CheckedAt: now,
	}}
}

func (m *Module) HealthChecks() []health.RegisteredCheck {
	if m == nil || m.service == nil {
		return nil
	}
	return []health.RegisteredCheck{{
		ID:        "smarthome.bridge",
		Checker:   healthChecker{service: m.service},
		Timeout:   5 * time.Second,
		Freshness: 30 * time.Second,
		Scope:     health.ScopeDaemon,
	}}
}
