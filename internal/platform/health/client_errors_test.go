package health_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
)

func TestClientErrorCheckerNeverReportsDown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		checker    health.ClientErrorChecker
		wantStatus health.Status
		wantCode   string
	}{
		{
			name: "no_recent_fatal_errors",
			checker: health.ClientErrorChecker{
				RecentFatal: func(context.Context, time.Duration) (int, error) { return 0, nil },
				Now:         func() time.Time { return now },
			},
			wantStatus: health.StatusUp,
			wantCode:   "ok",
		},
		{
			name: "recent_fatal_errors_emit_degraded_never_down",
			checker: health.ClientErrorChecker{
				RecentFatal: func(_ context.Context, window time.Duration) (int, error) {
					if window != 15*time.Minute {
						return 0, errors.New("unexpected window")
					}
					return 2, nil
				},
				Now: func() time.Time { return now },
			},
			wantStatus: health.StatusDegraded,
			wantCode:   "client_fatal_errors",
		},
		{
			name: "probe_error_emits_unknown_never_down",
			checker: health.ClientErrorChecker{
				RecentFatal: func(context.Context, time.Duration) (int, error) { return 0, errors.New("db busy") },
				Now:         func() time.Time { return now },
			},
			wantStatus: health.StatusUnknown,
			wantCode:   "client_errors_unknown",
		},
		{
			name: "nil_probe_emits_unknown_never_down",
			checker: health.ClientErrorChecker{
				Now: func() time.Time { return now },
			},
			wantStatus: health.StatusUnknown,
			wantCode:   "client_errors_unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := tc.checker.Check(t.Context())
			if len(findings) != 1 {
				t.Fatalf("len(findings) = %d, want 1", len(findings))
			}
			f := findings[0]
			if f.Status == health.StatusDown {
				t.Fatal("ClientErrorChecker must never report StatusDown")
			}
			if f.Component != health.ComponentClientErrors {
				t.Errorf("Component = %q, want %q", f.Component, health.ComponentClientErrors)
			}
			if f.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", f.Status, tc.wantStatus)
			}
			if f.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", f.Code, tc.wantCode)
			}
		})
	}

	eval := health.NewEvaluator(health.ClientErrorChecker{
		RecentFatal: func(context.Context, time.Duration) (int, error) { return 3, nil },
		Now:         func() time.Time { return now },
	})
	if got := eval.Status(t.Context()); got != health.StatusDegraded {
		t.Fatalf("Evaluator.Status = %q, want %q", got, health.StatusDegraded)
	}
}
