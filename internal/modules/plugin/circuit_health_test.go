package plugin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/resilience"
)

func TestCheckerReportsDegradedForOpenAndQuarantinedPlugins(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	checker, err := NewChecker(&CheckerOptions{
		Registry: newMemoryRegistry(),
		Now:      func() time.Time { return now },
		Runtime: func(context.Context) []RuntimeStatus {
			return []RuntimeStatus{
				{ID: "github", Running: true, CircuitState: resilience.CircuitOpen, NextProbeAt: now.Add(30 * time.Second)},
				{ID: "gmail", Running: false, CircuitState: resilience.CircuitOpen, Quarantined: true, NextProbeAt: now.Add(15 * time.Minute)},
			}
		},
	})
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	findings := checker.Check(t.Context())
	if len(findings) != 2 {
		t.Fatalf("findings len = %d, want 2: %+v", len(findings), findings)
	}
	if findings[0].Status != health.StatusDegraded || findings[0].Code != string(resilience.ErrCircuitOpen) || !strings.Contains(findings[0].Detail, "circuit open") {
		t.Fatalf("open plugin finding = %+v", findings[0])
	}
	if findings[1].Status != health.StatusDegraded || findings[1].Code != string(resilience.ErrQuarantined) || !strings.Contains(findings[1].Detail, "quarantined") {
		t.Fatalf("quarantined plugin finding = %+v", findings[1])
	}
}
