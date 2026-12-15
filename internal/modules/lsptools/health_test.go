package lsptools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestManagerProbesAndCachesBeforeStartingServer(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	filePath := filepath.Join(ws, "main.rs")
	if err := os.WriteFile(filePath, []byte("fn main() {}\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	fakeBin := filepath.Join(t.TempDir(), "rust-analyzer")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	var startCalls atomic.Int32
	var probeCalls atomic.Int32
	cfg := Default()
	cfg.Enabled = true
	cfg.Profiles = map[string]ProfileConfig{"rust": {}}

	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: ws,
		Resolver: func(_ *Profile) (string, error) {
			return fakeBin, nil
		},
		Prober: func(_ context.Context, p *Profile, _ string) error {
			probeCalls.Add(1)
			return errLSP(ErrorCodeServerUnavailable, "LSP profile "+p.Name+" probe failed: missing component")
		},
		Starter: func(_ context.Context, _ *Profile, _, _ string, _ *Config) (StdioTransport, error) {
			startCalls.Add(1)
			return nil, errors.New("starter must not be called when probe fails")
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	_, err = mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        principal.OwnerID,
		SessionID:      "sess-probe-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Operation:      OpDiagnostics,
		Profile:        "rust",
		File:           "main.rs",
	})
	if !fault.HasCode(err, ErrorCodeServerUnavailable) {
		t.Fatalf("Query err = %v, want %s", err, ErrorCodeServerUnavailable)
	}
	if startCalls.Load() != 0 {
		t.Fatalf("startCalls = %d, want 0 when probe fails", startCalls.Load())
	}
	if probeCalls.Load() != 1 {
		t.Fatalf("probeCalls = %d, want 1", probeCalls.Load())
	}

	var cachedProbes atomic.Int32
	okMgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: ws,
		Resolver: func(_ *Profile) (string, error) {
			return fakeBin, nil
		},
		Prober: func(_ context.Context, _ *Profile, _ string) error {
			cachedProbes.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager ok: %v", err)
	}
	t.Cleanup(func() { _ = okMgr.Close() })

	prof, _ := LookupProfileExact("rust")
	if err := okMgr.ensureBinaryProbed(t.Context(), &prof, fakeBin); err != nil {
		t.Fatalf("first probe: %v", err)
	}
	if err := okMgr.ensureBinaryProbed(t.Context(), &prof, fakeBin); err != nil {
		t.Fatalf("second probe: %v", err)
	}
	if cachedProbes.Load() != 1 {
		t.Fatalf("cachedProbes = %d, want 1", cachedProbes.Load())
	}
}

func TestLSPHealthChecksReportPerProfileStatus(t *testing.T) {
	t.Parallel()

	disabled := Default()
	disabled.Enabled = false
	if checks := HealthChecks(disabled, time.Second); len(checks) != 0 {
		t.Fatalf("disabled checks = %d, want 0", len(checks))
	}

	cfg := Default()
	cfg.Enabled = true
	cfg.Profiles = map[string]ProfileConfig{
		"go":     {},
		"python": {},
		"rust":   {},
	}
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	mod, err := New(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: t.TempDir(),
		Now:       func() time.Time { return fixedNow },
		Resolver: func(p *Profile) (string, error) {
			switch p.Name {
			case "go":
				return "/usr/local/bin/gopls", nil
			case "rust":
				return "/home/user/.cargo/bin/rust-analyzer", nil
			default:
				return "", errLSP(ErrorCodeCapabilityUnavailable, `LSP binary "`+p.Binary+`" is not installed`)
			}
		},
		Prober: func(_ context.Context, p *Profile, _ string) error {
			if p.Name == "rust" {
				return errLSP(ErrorCodeServerUnavailable, `LSP profile "rust" binary "rust-analyzer" probe failed: Unknown binary 'rust-analyzer'`)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = mod.Close() })

	checks := mod.HealthChecks()
	if len(checks) != 1 || checks[0].ID != HealthCheckName {
		t.Fatalf("checks = %+v, want 1 check %q", checks, HealthCheckName)
	}
	findings := checks[0].Checker.Check(t.Context())
	if len(findings) != 3 {
		t.Fatalf("findings len = %d, want 3: %+v", len(findings), findings)
	}
	if findings[0].Scope != "go" || findings[0].Status != health.StatusUp || findings[0].Code != FindingProfileReady {
		t.Fatalf("go finding = %+v", findings[0])
	}
	if findings[1].Scope != "python" || findings[1].Status != health.StatusDegraded || findings[1].Code != FindingProfileUnavailable {
		t.Fatalf("python finding = %+v", findings[1])
	}
	if findings[2].Scope != "rust" || findings[2].Status != health.StatusDegraded || findings[2].Code != FindingProfileUnavailable || !strings.Contains(findings[2].Detail, "Unknown binary") {
		t.Fatalf("rust finding = %+v", findings[2])
	}
}
