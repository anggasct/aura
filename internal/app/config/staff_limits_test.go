package config

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

func TestStaffAndChildLongWorkDefaultsAndCrossValidation(t *testing.T) {
	t.Parallel()
	cfg := Default()
	if time.Duration(cfg.Children.DefaultTimeout) != 30*time.Minute {
		t.Fatalf("children.default_timeout = %s, want 30m", time.Duration(cfg.Children.DefaultTimeout))
	}
	if time.Duration(cfg.Children.MaxTimeout) != 4*time.Hour {
		t.Fatalf("children.max_timeout = %s, want 4h", time.Duration(cfg.Children.MaxTimeout))
	}
	if time.Duration(cfg.Staff.GroupMaxDuration) != 2*time.Hour {
		t.Fatalf("staff.group_max_duration = %s, want 2h", time.Duration(cfg.Staff.GroupMaxDuration))
	}
	if cfg.Staff.DefaultBudgetTokens != 400000 {
		t.Fatalf("staff.default_budget_tokens = %d, want 400000", cfg.Staff.DefaultBudgetTokens)
	}
	if cfg.Staff.DefaultToolCalls != 200 {
		t.Fatalf("staff.default_tool_calls = %d, want 200", cfg.Staff.DefaultToolCalls)
	}
	if err := staffChildrenTimeoutProblem(&cfg); err != nil {
		t.Fatalf("default config cross validation failed: %v", err)
	}

	bad := Default()
	bad.Children.MaxTimeout = configkit.Duration(1 * time.Hour)
	bad.Staff.GroupMaxDuration = configkit.Duration(2 * time.Hour)
	if err := staffChildrenTimeoutProblem(&bad); err == nil {
		t.Fatal("expected cross validation error when staff.group_max_duration > children.max_timeout")
	}

	okEqual := Default()
	okEqual.Children.MaxTimeout = configkit.Duration(2 * time.Hour)
	okEqual.Staff.GroupMaxDuration = configkit.Duration(2 * time.Hour)
	if err := staffChildrenTimeoutProblem(&okEqual); err != nil {
		t.Fatalf("expected equal durations to validate, got: %v", err)
	}
}
