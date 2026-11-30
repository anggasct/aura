package connector

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestConnectorCircuitFastFailAndToolFailureClassification(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	circuitCfg := resilience.DefaultCircuitConfig()
	circuitCfg.FailureThreshold = 2
	circuitCfg.OpenDuration = configkit.Duration(30 * time.Second)
	circuitCfg.RestartInitial = configkit.Duration(100 * time.Millisecond)

	starter := newStarter(func(int) func(map[string]any) (any, error) {
		return func(map[string]any) (any, error) { return nil, errSessionGone }
	})
	starter.failures[0] = errors.New("boom 1")
	starter.failures[1] = errors.New("boom 2")

	cfg := &Config{
		ID:              "demo",
		Executable:      "/usr/bin/true",
		WorkingDir:      t.TempDir(),
		StartupTimeout:  time.Second,
		RequestTimeout:  time.Second,
		MaxMessageBytes: 65536,
		Auth:            &bearerAuth{},
		Tools:           []Tool{{Name: "read", Effect: false}, {Name: "write", Effect: true}},
	}
	h := newHostWithResilience(cfg, starter, &http.Client{}, slog.New(slog.DiscardHandler), &circuitCfg, func() time.Time { return now }, nil)

	if _, fail := h.invoke(t.Context(), &call{tool: &cfg.Tools[0], arguments: json.RawMessage(`{}`)}); fail == nil || fail.code != ErrBackendUnavailable {
		t.Fatalf("call 1 fail = %+v, want ErrBackendUnavailable", fail)
	}
	now = now.Add(time.Second)
	if _, fail := h.invoke(t.Context(), &call{tool: &cfg.Tools[0], arguments: json.RawMessage(`{}`)}); fail == nil || fail.code != ErrBackendUnavailable {
		t.Fatalf("call 2 fail = %+v, want ErrBackendUnavailable", fail)
	}
	if snap := h.supervisor.Snapshot(); snap.State != resilience.CircuitOpen {
		t.Fatalf("state after 2 failures = %s, want open", snap.State)
	}

	_, fail := h.invoke(t.Context(), &call{tool: &cfg.Tools[0], arguments: json.RawMessage(`{}`)})
	if fail == nil || fail.code != ErrCircuitOpen {
		t.Fatalf("call 3 while open = %+v, want ErrCircuitOpen", fail)
	}
	if starter.started() != 2 {
		t.Fatalf("starts = %d, want 2 (no spawn while circuit open)", starter.started())
	}

	readCircuitErr := toolFailure(&cfg.Tools[0], fail)
	var np *toolbroker.NotPerformedError
	if !errors.As(readCircuitErr, &np) || np.Code != string(resilience.ErrCircuitOpen) {
		t.Fatalf("toolFailure(circuit) = %v, want NotPerformed(%s)", readCircuitErr, resilience.ErrCircuitOpen)
	}

	preSendErr := toolFailure(&cfg.Tools[1], &callFailure{code: ErrBackendUnavailable, detail: "down", cause: io.ErrUnexpectedEOF})
	if !errors.As(preSendErr, &np) {
		t.Fatalf("pre-send effect error must be NotPerformed: %v", preSendErr)
	}
	if ok, _ := resilience.ClassifyTransient(preSendErr); !ok {
		t.Fatalf("pre-send ErrBackendUnavailable must classify transient: %v", preSendErr)
	}

	postSendErr := toolFailure(&cfg.Tools[1], &callFailure{code: ErrBackendUnavailable, detail: "down", requestSent: true, cause: io.ErrUnexpectedEOF})
	if errors.As(postSendErr, &np) {
		t.Fatalf("post-send effect error must NOT be NotPerformed: %v", postSendErr)
	}
	if ok, _ := resilience.ClassifyTransient(postSendErr); ok {
		t.Fatalf("post-send effect error must NOT classify transient: %v", postSendErr)
	}

	nonTransient := toolFailure(&cfg.Tools[0], &callFailure{code: ErrTierViolation, detail: "denied", cause: fault.New(ErrTierViolation, "denied")})
	if ok, _ := resilience.ClassifyTransient(nonTransient); ok {
		t.Fatalf("ErrTierViolation must not classify transient: %v", nonTransient)
	}

	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{http.StatusTooManyRequests, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusBadRequest, false},
		{http.StatusInternalServerError, false},
	} {
		err := toolFailure(&cfg.Tools[0], &callFailure{code: ErrRequestFailed, detail: "http", cause: transientHTTPStatusFault{status: tc.status}})
		if got, _ := resilience.ClassifyTransient(err); got != tc.transient {
			t.Errorf("toolFailure(HTTP %d) transient = %v, want %v", tc.status, got, tc.transient)
		}
	}

	if isConnectorHealthFailure(t.Context(), &callFailure{code: ErrRPCLimit, timeout: false}) {
		t.Fatal("oversized ErrRPCLimit (timeout=false) must be neutral, not a health failure")
	}
	if !isConnectorHealthFailure(t.Context(), &callFailure{code: ErrRPCLimit, timeout: true}) {
		t.Fatal("timeout ErrRPCLimit (timeout=true) must be a health failure")
	}
	for _, code := range []ErrorCode{ErrTierViolation, ErrRPCInvalid, ErrAuthRequired} {
		if isConnectorHealthFailure(t.Context(), &callFailure{code: code}) {
			t.Errorf("%s must be neutral, not a health failure", code)
		}
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if isConnectorHealthFailure(canceledCtx, &callFailure{code: ErrBackendUnavailable}) {
		t.Fatal("canceled context must be neutral")
	}

	qCfg := circuitCfg
	qCfg.MaxRestarts = 2
	qCfg.CrashWindow = configkit.Duration(5 * time.Minute)
	qCfg.QuarantineCooldown = configkit.Duration(time.Minute)
	qNow := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	qHost := newHostWithResilience(cfg, starter, &http.Client{}, slog.New(slog.DiscardHandler), &qCfg, func() time.Time { return qNow }, nil)
	qHost.supervisor.RecordRestartAttempt("oom1")
	qNow = qNow.Add(time.Second)
	qHost.supervisor.RecordRestartAttempt("oom2")
	_, _ = qHost.supervisor.AllowRestart()
	if !qHost.supervisor.Snapshot().Quarantined {
		t.Fatal("expected quarantined connector host")
	}
	mgr := &Manager{entries: []*entry{{cfg: *cfg, host: qHost, started: true}}}
	if !mgr.ResetDependency("demo") {
		t.Fatal("ResetDependency(demo) = false, want true")
	}
	if qHost.supervisor.Snapshot().Quarantined || qHost.supervisor.Snapshot().State != resilience.CircuitClosed {
		t.Fatalf("after ResetDependency snap = %+v", qHost.supervisor.Snapshot())
	}
}
