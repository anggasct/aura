package health

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/anggasct/aura/internal/platform/clikit"
)

const (
	LiveProbeWait         = time.Second
	maxProbeResponseBytes = 1 << 20
)

var probeHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type DaemonSandbox int

const (
	DaemonSandboxUnknown DaemonSandbox = iota
	DaemonSandboxUp
	DaemonSandboxDown
)

const DaemonSandboxUnavailableCode = ComponentSandbox + ".sandbox_unavailable"

func DaemonSandboxState(live *ProbeBody, reachable bool) DaemonSandbox {
	switch {
	case !reachable || live == nil:
		return DaemonSandboxUnknown
	case live.Status == ProbeStatusReady:
		return DaemonSandboxUp
	case live.Code == DaemonSandboxUnavailableCode:
		return DaemonSandboxDown
	default:
		return DaemonSandboxUnknown
	}
}

func LiveReadiness(ctx context.Context, offline bool, listen string) (live ProbeBody, reachable bool) {
	if offline || listen == "" {
		return ProbeBody{}, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, LiveProbeWait)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+listen+"/readyz", http.NoBody)
	if err != nil {
		return ProbeBody{}, false
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return ProbeBody{}, false
	}
	defer func() { _ = response.Body.Close() }()
	var body ProbeBody
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return ProbeBody{}, false
	}
	return body, true
}

func LiveFindings(ctx context.Context, offline bool, listen string) (body FindingsBody, reachable bool) {
	if offline || listen == "" {
		return FindingsBody{}, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, LiveProbeWait)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+listen+"/findings", http.NoBody)
	if err != nil {
		return FindingsBody{}, false
	}
	response, err := probeHTTPClient.Do(request)
	if err != nil {
		return FindingsBody{}, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		return FindingsBody{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxProbeResponseBytes+1))
	if err != nil || len(raw) > maxProbeResponseBytes {
		return FindingsBody{}, false
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Status == "" {
		return FindingsBody{}, false
	}
	return body, true
}

func ProbeFindingsToFindings(projected []ProbeFinding) []Finding {
	findings := make([]Finding, 0, len(projected))
	for i := range projected {
		pf := &projected[i]
		detail := "reported by running daemon"
		if pf.Status == StatusUp {
			detail = "verified by running daemon"
		}
		findings = append(findings, Finding{
			ID:          pf.Component + "/" + pf.Code,
			Component:   pf.Component,
			Scope:       ScopeDaemon,
			Code:        pf.Code,
			Status:      pf.Status,
			Severity:    cmp.Or(pf.Severity, SeverityFor(pf.Status)),
			Detail:      detail,
			Remediation: pf.Remediation,
			Stale:       pf.Stale,
			FirstSeen:   pf.FirstSeen,
			LastSeen:    pf.LastSeen,
			CheckedAt:   pf.CheckedAt,
		})
	}
	return findings
}

func RunProcessProbe(ctx context.Context, out io.Writer, listen, probe string) error {
	path, ok := map[string]string{"live": "/livez", "ready": "/readyz"}[probe]
	if !ok {
		return clikit.NewExitCodeError(ExitCommand, fmt.Errorf("--probe %q must be live or ready", probe))
	}
	if listen == "" {
		return clikit.NewExitCodeError(ExitCommand, errors.New("health.listen is not configured"))
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*LiveProbeWait)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+listen+path, http.NoBody)
	if err != nil {
		return clikit.NewExitCodeError(ExitCommand, err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		_, _ = fmt.Fprintln(out, probe+": unreachable")
		return clikit.NewExitCodeError(ExitCritical, errors.New("the running process is unreachable"))
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintln(out, probe+": no")
		return clikit.NewExitCodeError(ExitCritical, fmt.Errorf("the running process failed its %s probe (%s)", probe, response.Status))
	}
	_, err = fmt.Fprintln(out, probe+": yes")
	return err
}
