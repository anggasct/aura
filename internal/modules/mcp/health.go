package mcp

import (
	"context"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/resilience"
)

const (
	healthComponentLegacySSE = "mcp_client"
	healthCodeLegacySSE      = "mcp_legacy_sse"
)

type LegacySSEChecker struct {
	servers []ServerConfig
	now     func() time.Time
}

func NewLegacySSEChecker(servers []ServerConfig) *LegacySSEChecker {
	return &LegacySSEChecker{servers: servers}
}

func (c *LegacySSEChecker) Check(ctx context.Context) []health.Finding {
	if ctx == nil {
		return nil
	}
	now := time.Now().UTC()
	if c.now != nil {
		now = c.now().UTC()
	}
	var findings []health.Finding
	for i := range c.servers {
		if c.servers[i].Transport != TransportLegacySSE {
			continue
		}
		findings = append(findings, health.Finding{
			ID:        healthCodeLegacySSE + ":" + c.servers[i].Name,
			Component: healthComponentLegacySSE,
			Scope:     c.servers[i].Name,
			Code:      healthCodeLegacySSE,
			Status:    health.StatusDegraded,
			Severity:  health.SeverityWarning,
			Detail:    "server uses the legacy SSE compatibility transport",
			CheckedAt: now,
			FirstSeen: now,
			LastSeen:  now,
		})
	}
	return findings
}

const (
	healthComponentServers  = "mcp"
	RemediationReviewServer = "review-mcp-server"
)

type ServerChecker struct {
	source  func() []ServerStatus
	servers []ServerConfig
	now     func() time.Time
}

func NewServerChecker(servers []ServerConfig, source func() []ServerStatus) *ServerChecker {
	return &ServerChecker{source: source, servers: slices.Clone(servers)}
}

func findingCodeFor(code ErrorCode) string {
	switch code {
	case ErrTrustRequired, ErrAuthRequired, ErrCapabilityUnavailable:
		return string(code)
	default:
		return string(ErrServerUnavailable)
	}
}

func (c *ServerChecker) Check(ctx context.Context) []health.Finding {
	if ctx == nil || c.source == nil {
		return nil
	}
	now := time.Now().UTC()
	if c.now != nil {
		now = c.now().UTC()
	}
	var findings []health.Finding
	statuses := c.source()
	for i := range statuses {
		status := &statuses[i]
		code := status.Code
		var findingCode, detail string
		switch {
		case status.Quarantined:
			findingCode = string(resilience.ErrQuarantined)
			detail = "MCP server " + status.Name + " quarantined after crash loop"
		case status.CircuitState == resilience.CircuitOpen:
			findingCode = string(resilience.ErrCircuitOpen)
			if !status.NextProbeAt.IsZero() {
				detail = "MCP server " + status.Name + " circuit open until " + status.NextProbeAt.UTC().Format(time.RFC3339)
			} else {
				detail = "MCP server " + status.Name + " circuit open"
			}
		case code != "":
			findingCode = findingCodeFor(code)
			detail = "server " + status.Name + " is not running (" + string(code) + ")"
		case !status.Connected:
			findingCode = findingCodeFor(ErrServerUnavailable)
			detail = "server " + status.Name + " lost its connection"
		default:
			continue
		}
		findings = append(findings, health.Finding{
			ID:          findingCode + ":" + status.Name,
			Component:   healthComponentServers,
			Scope:       status.Name,
			Code:        findingCode,
			Status:      health.StatusDegraded,
			Severity:    health.SeverityWarning,
			Detail:      detail,
			Remediation: RemediationReviewServer,
			CheckedAt:   now,
			FirstSeen:   now,
			LastSeen:    now,
		})
	}
	if len(findings) == 0 {
		findings = append(findings, health.Finding{
			Component: healthComponentServers,
			Code:      "ok",
			Status:    health.StatusUp,
			Detail:    "all configured servers are running",
			CheckedAt: now,
		})
	}
	legacy := &LegacySSEChecker{servers: c.servers, now: c.now}
	return append(findings, legacy.Check(ctx)...)
}
