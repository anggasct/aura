package app

import (
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/lsptools"
)

func TestLSPStatusChecksRespectConfigEnabled(t *testing.T) {
	t.Parallel()

	if checks := lspStatusChecks(nil); len(checks) != 0 {
		t.Fatalf("nil config checks = %d, want 0", len(checks))
	}

	cfg := appconfig.Default()
	cfg.LSP.Enabled = false
	if checks := lspStatusChecks(&cfg); len(checks) != 0 {
		t.Fatalf("disabled LSP checks = %d, want 0", len(checks))
	}

	cfg.LSP.Enabled = true
	checks := lspStatusChecks(&cfg)
	if len(checks) != 1 || checks[0].ID != lsptools.HealthCheckName {
		t.Fatalf("enabled LSP checks = %+v, want 1 check %q", checks, lsptools.HealthCheckName)
	}
}
