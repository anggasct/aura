package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/model"
)

func cliExecLinuxMissingContainmentReport(t *testing.T) capability.Report {
	t.Helper()
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	build, err := capability.NewBuild("exec-linux", []string{"exec-linux"}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	report, err := reg.Resolve(build, []string{"exec-linux"}, capability.Dependencies{})
	if err == nil {
		t.Fatal("Resolve succeeded without process-containment dependency, want error")
	}
	return report
}

func startDaemonFindingsServer(t *testing.T, findings []health.Finding) string {
	t.Helper()
	ready := health.NewReadiness()
	ready.SetStarted()
	mux := http.NewServeMux()
	eval := func(context.Context) []health.Finding { return findings }
	mux.HandleFunc("/livez", health.LivenessHandler(health.NewLiveness(), "test-ver", nil))
	mux.HandleFunc("/readyz", health.ReadinessHandler(ready, eval, "test-ver", nil))
	mux.HandleFunc("/findings", health.FindingsHandler(ready, eval, "test-ver", nil))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func runStatusWithReport(t *testing.T, listen string, report capability.Report, offline, asJSON bool) (string, error) {
	t.Helper()
	dataRoot := t.TempDir()
	seedHealthyStorage(t, dataRoot)
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Health.Listen = listen
	cfg.Health.DiskWarningPercent = 1
	cfg.Health.DiskCriticalPercent = 1
	cfg.Health.DiskCriticalFloorBytes = 1
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := runStatus(cmd, &cfg, report, cliWithoutDelegation, offline, asJSON, pinnedProcessProbe)
	return out.String(), err
}

func TestStatusFollowsDaemonFindings(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	cliReport := cliExecLinuxMissingContainmentReport(t)

	t.Run("healthy daemon overrides undelegated CLI capability and sandbox", func(t *testing.T) {
		listen := startDaemonFindingsServer(t, []health.Finding{
			{Component: health.ComponentCapability, Code: "ok", Status: health.StatusUp, CheckedAt: now},
			{Component: health.ComponentSandbox, Code: "ok", Status: health.StatusUp, CheckedAt: now},
		})

		text, err := runStatusWithReport(t, listen, cliReport, false, false)
		if err != nil {
			t.Fatalf("runStatus text err = %v\n%s", err, text)
		}
		for _, want := range []string{"sandbox: available", "capability ok: verified by running daemon", "sandbox ok: verified by running daemon"} {
			if !strings.Contains(text, want) {
				t.Errorf("text output lacks %q:\n%s", want, text)
			}
		}
		for _, absent := range []string{"capability/exec-linux", "missing dependency: process-containment", "scope=cli"} {
			if strings.Contains(text, absent) {
				t.Errorf("text output carries %q:\n%s", absent, text)
			}
		}

		rawJSON, err := runStatusWithReport(t, listen, cliReport, false, true)
		if err != nil {
			t.Fatalf("runStatus json err = %v\n%s", err, rawJSON)
		}
		var doc struct {
			Status   string           `json:"status"`
			Findings []health.Finding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
			t.Fatalf("unmarshal status json: %v\n%s", err, rawJSON)
		}
		if doc.Status != "up" {
			t.Errorf("json status = %q, want up", doc.Status)
		}
		for _, f := range doc.Findings {
			if f.Scope != health.ScopeDaemon {
				t.Errorf("finding %+v scope = %q, want %q", f, f.Scope, health.ScopeDaemon)
			}
		}
	})

	t.Run("degraded daemon surfaces daemon finding and exits 1", func(t *testing.T) {
		listen := startDaemonFindingsServer(t, []health.Finding{
			{Component: health.ComponentSandbox, Code: "ok", Status: health.StatusUp, CheckedAt: now},
			{Component: "mcp", Code: "mcp_server_unavailable", Status: health.StatusDegraded, Severity: health.SeverityWarning, Remediation: "check-mcp", CheckedAt: now},
		})
		text, err := runStatusWithReport(t, listen, cliReport, false, false)
		if code, ok := clikit.ExitCodeOf(err); !ok || code != health.ExitDegraded {
			t.Fatalf("exit code = %d, %v (err %v), want %d\n%s", code, ok, err, health.ExitDegraded, text)
		}
		if !strings.Contains(text, "mcp_server_unavailable") || !strings.Contains(text, "check-mcp") {
			t.Errorf("degraded output missing finding/remediation:\n%s", text)
		}
	})

	t.Run("not-ready daemon surfaces critical finding and exits 2", func(t *testing.T) {
		listen := startDaemonFindingsServer(t, []health.Finding{
			{Component: health.ComponentSandbox, Code: "sandbox_unavailable", Status: health.StatusDown, Severity: health.SeverityCritical, Remediation: health.RemediationReviewSandbox, CheckedAt: now},
		})
		text, err := runStatusWithReport(t, listen, cliReport, false, false)
		if code, ok := clikit.ExitCodeOf(err); !ok || code != health.ExitCritical {
			t.Fatalf("exit code = %d, %v (err %v), want %d\n%s", code, ok, err, health.ExitCritical, text)
		}
		if !strings.Contains(text, "sandbox: unavailable") || !strings.Contains(text, "sandbox_unavailable") {
			t.Errorf("not-ready output missing sandbox unavailable:\n%s", text)
		}
	})
}

func TestStatusReadyzFallbackReconcilesProcessContainmentOnly(t *testing.T) {
	t.Parallel()
	cliReport := cliExecLinuxMissingContainmentReport(t)
	listen := daemonProbe(t, health.ProbeBody{Status: health.ProbeStatusReady, Code: health.ProbeCodeReady})

	text, err := runStatusWithReport(t, listen, cliReport, false, false)
	if err != nil {
		t.Fatalf("runStatus /readyz fallback err = %v\n%s", err, text)
	}
	if !strings.Contains(text, "sandbox: available") || strings.Contains(text, "capability/exec-linux") {
		t.Errorf("/readyz fallback output = %s", text)
	}

	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	coreBuild, err := capability.NewBuild("core", nil, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	uncompiledReport, err := reg.Resolve(coreBuild, []string{"exec-linux"}, capability.Dependencies{})
	if err == nil {
		t.Fatal("Resolve succeeded for uncompiled exec-linux, want error")
	}
	textUncompiled, errUncompiled := runStatusWithReport(t, listen, uncompiledReport, false, false)
	if code, ok := clikit.ExitCodeOf(errUncompiled); !ok || code != health.ExitCritical {
		t.Fatalf("uncompiled capability exit = %d, %v (err %v), want %d\n%s", code, ok, errUncompiled, health.ExitCritical, textUncompiled)
	}
	if !strings.Contains(textUncompiled, "capability/exec-linux") {
		t.Errorf("uncompiled capability should stay critical:\n%s", textUncompiled)
	}
}

func TestDoctorNeverDialsHealthListen(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	dataRoot := t.TempDir()
	seedHealthyStorage(t, dataRoot)
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Health.Listen = strings.TrimPrefix(srv.URL, "http://")
	cfg.Health.DiskWarningPercent = 1
	cfg.Health.DiskCriticalPercent = 1
	cfg.Health.DiskCriticalFloorBytes = 1
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}

	registry, err := buildHealthRegistry(&cfg, mapCapabilityStatuses(capability.Report{}), localSandboxSupport(cliWithoutDelegation), pinnedProcessProbe)
	if err != nil {
		t.Fatalf("buildHealthRegistry: %v", err)
	}
	findings := registry.Evaluate(t.Context())
	if got := hits.Load(); got != 0 {
		t.Fatalf("doctor-style local evaluation dialed health.listen %d times, want 0", got)
	}
	var sawLocalSandbox bool
	for _, f := range findings {
		if f.Component == health.ComponentSandbox && strings.Contains(f.Detail, "scope=cli:") {
			sawLocalSandbox = true
		}
	}
	if !sawLocalSandbox {
		t.Errorf("local evaluation missing scope=cli sandbox detail: %+v", findings)
	}
}
