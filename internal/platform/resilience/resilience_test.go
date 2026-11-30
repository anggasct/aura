package resilience_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
)

type fakeTransientErr struct {
	msg       string
	transient bool
}

func (e fakeTransientErr) Error() string     { return e.msg }
func (e fakeTransientErr) IsTransient() bool { return e.transient }

type fakeHTTPErr struct {
	status int
}

func (e fakeHTTPErr) Error() string       { return fmt.Sprintf("http %d", e.status) }
func (e fakeHTTPErr) HTTPStatusCode() int { return e.status }

type fakeTimeoutNetErr struct{}

func (fakeTimeoutNetErr) Error() string   { return "net timeout" }
func (fakeTimeoutNetErr) Timeout() bool   { return true }
func (fakeTimeoutNetErr) Temporary() bool { return true }

func TestConfigValidateBounds(t *testing.T) {
	t.Parallel()
	cfg := resilience.Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*resilience.Config)
	}{
		{"max_attempts_low", func(c *resilience.Config) { c.ToolRetry.MaxAttempts = 0 }},
		{"max_attempts_high", func(c *resilience.Config) { c.ToolRetry.MaxAttempts = 6 }},
		{"initial_backoff_low", func(c *resilience.Config) { c.ToolRetry.InitialBackoff = configkit.Duration(time.Millisecond) }},
		{"max_backoff_below_initial", func(c *resilience.Config) { c.ToolRetry.MaxBackoff = configkit.Duration(100 * time.Millisecond) }},
		{"multiplier_low", func(c *resilience.Config) { c.ToolRetry.Multiplier = 0.5 }},
		{"jitter_high", func(c *resilience.Config) { c.ToolRetry.Jitter = 0.75 }},
		{"failure_threshold_low", func(c *resilience.Config) { c.DependencyCircuit.FailureThreshold = 0 }},
		{"open_duration_low", func(c *resilience.Config) { c.DependencyCircuit.OpenDuration = configkit.Duration(time.Second) }},
		{"max_open_below_open", func(c *resilience.Config) { c.DependencyCircuit.MaxOpenDuration = configkit.Duration(10 * time.Second) }},
		{"max_restarts_low", func(c *resilience.Config) { c.DependencyCircuit.MaxRestarts = 0 }},
		{"crash_window_low", func(c *resilience.Config) { c.DependencyCircuit.CrashWindow = configkit.Duration(time.Second) }},
		{"quarantine_cooldown_low", func(c *resilience.Config) {
			c.DependencyCircuit.QuarantineCooldown = configkit.Duration(10 * time.Second)
		}},
		{"restart_initial_low", func(c *resilience.Config) {
			c.DependencyCircuit.RestartInitial = configkit.Duration(10 * time.Millisecond)
		}},
		{"restart_max_below_initial", func(c *resilience.Config) {
			c.DependencyCircuit.RestartMax = configkit.Duration(500 * time.Millisecond)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := resilience.Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !fault.HasCode(err, configkit.ErrorCodeInvalid) {
				t.Fatalf("Validate(%s) = %v, want %s", tc.name, err, configkit.ErrorCodeInvalid)
			}
		})
	}
}

func TestBackoffDelayDeterministicBounds(t *testing.T) {
	t.Parallel()
	b := resilience.BackoffConfig{
		Initial:    200 * time.Millisecond,
		Max:        time.Second,
		Multiplier: 2.0,
		Jitter:     0.25,
	}
	if got := b.Delay(1, func() float64 { return 0.0 }); got != 150*time.Millisecond {
		t.Fatalf("Delay(1, 0.0) = %s, want 150ms", got)
	}
	if got := b.Delay(1, func() float64 { return 0.5 }); got != 200*time.Millisecond {
		t.Fatalf("Delay(1, 0.5) = %s, want 200ms", got)
	}
	if got := b.Delay(1, func() float64 { return 1.0 }); got != 250*time.Millisecond {
		t.Fatalf("Delay(1, 1.0) = %s, want 250ms", got)
	}
	if got := b.Delay(10, func() float64 { return 1.0 }); got != time.Second {
		t.Fatalf("Delay(10, 1.0) = %s, want 1s cap", got)
	}
}

func TestClassifyTransientPrecedence(t *testing.T) {
	t.Parallel()
	if ok, _ := resilience.ClassifyTransient(nil); ok {
		t.Fatal("nil error must not be transient")
	}
	if ok, _ := resilience.ClassifyTransient(context.Canceled); ok {
		t.Fatal("context.Canceled must not be transient")
	}
	if ok, _ := resilience.ClassifyTransient(fault.New(resilience.ErrCircuitOpen, "open")); ok {
		t.Fatal("ErrCircuitOpen must not be transient")
	}
	if ok, _ := resilience.ClassifyTransient(fault.New(resilience.ErrQuarantined, "quarantined")); ok {
		t.Fatal("ErrQuarantined must not be transient")
	}
	if ok, _ := resilience.ClassifyTransient(fakeTransientErr{msg: "opt-out", transient: false}); ok {
		t.Fatal("explicit non-transient TransientError must not be transient")
	}
	if ok, reason := resilience.ClassifyTransient(fakeTransientErr{msg: "opt-in", transient: true}); !ok || reason == "" {
		t.Fatalf("explicit transient = (%v, %q), want true", ok, reason)
	}
	for _, tc := range []struct {
		code   int
		wantOK bool
		reason string
	}{
		{429, true, "http_429"},
		{502, true, "http_502"},
		{503, true, "http_503"},
		{504, true, "http_504"},
		{400, false, ""},
		{401, false, ""},
		{403, false, ""},
		{404, false, ""},
		{500, false, ""},
	} {
		ok, reason := resilience.ClassifyTransient(fakeHTTPErr{status: tc.code})
		if ok != tc.wantOK || reason != tc.reason {
			t.Errorf("HTTP %d = (%v, %q), want (%v, %q)", tc.code, ok, reason, tc.wantOK, tc.reason)
		}
	}
	if ok, reason := resilience.ClassifyTransient(context.DeadlineExceeded); !ok || reason != "timeout" {
		t.Fatalf("DeadlineExceeded = (%v, %q), want (true, timeout)", ok, reason)
	}
	if ok, reason := resilience.ClassifyTransient(io.ErrUnexpectedEOF); !ok || reason != "upstream_disconnect" {
		t.Fatalf("ErrUnexpectedEOF = (%v, %q), want (true, upstream_disconnect)", ok, reason)
	}
	if ok, reason := resilience.ClassifyTransient(fakeTimeoutNetErr{}); !ok || reason != "network_timeout" {
		t.Fatalf("net.Error timeout = (%v, %q), want (true, network_timeout)", ok, reason)
	}
	if ok, reason := resilience.ClassifyTransient(syscall.ECONNRESET); !ok || reason != "network_reset" {
		t.Fatalf("ECONNRESET = (%v, %q), want (true, network_reset)", ok, reason)
	}
	if ok, _ := resilience.ClassifyTransient(errors.New("unknown")); ok {
		t.Fatal("unknown error must fail closed")
	}
}

func TestSupervisorCircuitHalfOpenNeutralReleaseAndQuarantine(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var events []resilience.TransitionEvent
	var sup *resilience.Supervisor

	cfg := resilience.DefaultCircuitConfig()
	cfg.FailureThreshold = 2
	cfg.OpenDuration = configkit.Duration(30 * time.Second)
	cfg.MaxOpenDuration = configkit.Duration(2 * time.Minute)
	cfg.MaxRestarts = 2
	cfg.CrashWindow = configkit.Duration(time.Minute)
	cfg.QuarantineCooldown = configkit.Duration(5 * time.Minute)
	cfg.RestartInitial = configkit.Duration(time.Second)
	cfg.RestartMax = configkit.Duration(4 * time.Second)

	sup = resilience.NewSupervisor(resilience.DependencyMCP, "docs", cfg, func() time.Time { return now }, func(ev resilience.TransitionEvent) {
		_ = sup.Snapshot()
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})

	p1, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall 1: %v", err)
	}
	p1.Complete(resilience.ProbeFailure, "timeout")
	if sup.Snapshot().State != resilience.CircuitClosed {
		t.Fatalf("state after 1 failure = %s, want closed", sup.Snapshot().State)
	}

	p2, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall 2: %v", err)
	}
	p2.Complete(resilience.ProbeFailure, "timeout")
	if sup.Snapshot().State != resilience.CircuitOpen {
		t.Fatalf("state after 2 failures = %s, want open", sup.Snapshot().State)
	}

	if _, err := sup.AllowCall(); !fault.HasCode(err, resilience.ErrCircuitOpen) {
		t.Fatalf("AllowCall while open err = %v, want %s", err, resilience.ErrCircuitOpen)
	}

	now = now.Add(30 * time.Second)
	probe, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall half-open probe: %v", err)
	}
	if _, err := sup.AllowCall(); !fault.HasCode(err, resilience.ErrCircuitOpen) {
		t.Fatalf("concurrent AllowCall while probe active err = %v, want %s", err, resilience.ErrCircuitOpen)
	}
	probe.ReleaseNeutral()

	probe2, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall after ReleaseNeutral: %v", err)
	}
	probe2.Complete(resilience.ProbeFailure, "still_down")
	snap := sup.Snapshot()
	if snap.State != resilience.CircuitOpen || !snap.OpenUntil.Equal(now.Add(60*time.Second)) {
		t.Fatalf("after failed half-open probe snap = %+v, want open for 60s", snap)
	}

	now = now.Add(60 * time.Second)
	probe3, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall recovery probe: %v", err)
	}
	probe3.Complete(resilience.ProbeSuccess, "ok")
	if sup.Snapshot().State != resilience.CircuitClosed {
		t.Fatalf("state after probe success = %s, want closed", sup.Snapshot().State)
	}

	if wait, err := sup.AllowRestart(); err != nil || wait != 0 {
		t.Fatalf("AllowRestart 1 = (%s, %v), want (0, nil)", wait, err)
	}
	sup.RecordRestartAttempt("oom")
	if wait, err := sup.AllowRestart(); err != nil || wait != time.Second {
		t.Fatalf("AllowRestart backoff = (%s, %v), want (1s, nil)", wait, err)
	}
	now = now.Add(time.Second)
	sup.RecordRestartAttempt("oom")
	if _, err := sup.AllowRestart(); !fault.HasCode(err, resilience.ErrQuarantined) {
		t.Fatalf("AllowRestart at crash-loop threshold = %v, want %s", err, resilience.ErrQuarantined)
	}
	qSnap := sup.Snapshot()
	if !qSnap.Quarantined || qSnap.QuarantineEpoch != 1 {
		t.Fatalf("quarantine snap = %+v, want Quarantined=true Epoch=1", qSnap)
	}
	if _, err := sup.AllowCall(); !fault.HasCode(err, resilience.ErrQuarantined) {
		t.Fatalf("AllowCall while quarantined = %v, want %s", err, resilience.ErrQuarantined)
	}

	sup.Reset()
	if sup.Snapshot().State != resilience.CircuitClosed || sup.Snapshot().Quarantined {
		t.Fatalf("after Reset snap = %+v", sup.Snapshot())
	}

	mu.Lock()
	evCount := len(events)
	mu.Unlock()
	if evCount < 5 {
		t.Fatalf("expected >= 5 transition events, got %d", evCount)
	}
}

type stubAlertNotifier struct {
	calls atomic.Int32
	done  chan resilience.TransitionEvent
}

func (n *stubAlertNotifier) NotifyQuarantine(_ context.Context, ev *resilience.TransitionEvent) {
	n.calls.Add(1)
	if ev == nil {
		return
	}
	select {
	case n.done <- *ev:
	default:
	}
}

type stubEscalationSink struct {
	calls atomic.Int32
}

func (s *stubEscalationSink) RecordDependencyQuarantine(_ context.Context, _ *resilience.TransitionEvent) {
	s.calls.Add(1)
}

func TestTransitionDispatcherNonBlocking(t *testing.T) {
	t.Parallel()
	alert := &stubAlertNotifier{done: make(chan resilience.TransitionEvent, 4)}
	sink := &stubEscalationSink{}
	d := resilience.NewTransitionDispatcher(t.Context(), alert, sink, time.Second)
	d.Dispatch(&resilience.TransitionEvent{Kind: resilience.DependencyMCP, ID: "a", Quarantined: false})
	d.Dispatch(&resilience.TransitionEvent{Kind: resilience.DependencyPlugin, ID: "github", Quarantined: true, QuarantineEntered: false, QuarantineEpoch: 1})
	d.Dispatch(&resilience.TransitionEvent{Kind: resilience.DependencyPlugin, ID: "github", Quarantined: true, QuarantineEntered: true, QuarantineEpoch: 1})
	select {
	case ev := <-alert.done:
		if ev.ID != "github" || !ev.Quarantined || !ev.QuarantineEntered {
			t.Fatalf("dispatched event = %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dispatched quarantine event")
	}
	d.Close()
	if alert.calls.Load() != 1 || sink.calls.Load() != 1 {
		t.Fatalf("calls = (alert=%d, sink=%d), want (1, 1)", alert.calls.Load(), sink.calls.Load())
	}
}

func TestSupervisorStaleNonProbeAndQuarantineHalfOpenInvariants(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	cfg := resilience.DefaultCircuitConfig()
	cfg.FailureThreshold = 1
	cfg.OpenDuration = configkit.Duration(30 * time.Second)
	cfg.MaxOpenDuration = configkit.Duration(5 * time.Minute)
	cfg.MaxRestarts = 2
	cfg.CrashWindow = configkit.Duration(5 * time.Minute)
	cfg.QuarantineCooldown = configkit.Duration(15 * time.Minute)
	cfg.RestartInitial = configkit.Duration(time.Second)
	cfg.RestartMax = configkit.Duration(4 * time.Second)

	var quarantineEntries int
	sup := resilience.NewSupervisor(resilience.DependencyMCP, "stale", cfg, func() time.Time { return now }, func(ev resilience.TransitionEvent) {
		if ev.QuarantineEntered {
			quarantineEntries++
		}
	})

	p1, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall p1: %v", err)
	}
	staleSuccess, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall staleSuccess: %v", err)
	}
	staleFailure, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall staleFailure: %v", err)
	}
	p1.Complete(resilience.ProbeFailure, "timeout")
	if sup.Snapshot().State != resilience.CircuitOpen {
		t.Fatalf("state after p1 failure = %s, want open", sup.Snapshot().State)
	}

	staleSuccess.Complete(resilience.ProbeSuccess, "late_ok")
	if sup.Snapshot().State != resilience.CircuitOpen {
		t.Fatalf("stale non-probe success corrupted Open state: %s", sup.Snapshot().State)
	}

	now = now.Add(30 * time.Second)
	halfProbe, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall halfProbe: %v", err)
	}
	staleFailure.Complete(resilience.ProbeFailure, "late_fail")
	if sup.Snapshot().State != resilience.CircuitHalfOpen {
		t.Fatalf("stale non-probe failure corrupted HalfOpen state: %s", sup.Snapshot().State)
	}
	if _, err := sup.AllowCall(); !fault.HasCode(err, resilience.ErrCircuitOpen) {
		t.Fatalf("concurrent AllowCall while halfProbe active = %v, want %s", err, resilience.ErrCircuitOpen)
	}
	halfProbe.Complete(resilience.ProbeSuccess, "ok")
	if sup.Snapshot().State != resilience.CircuitClosed {
		t.Fatalf("state after halfProbe success = %s, want closed", sup.Snapshot().State)
	}

	sup.RecordRestartAttempt("oom")
	now = now.Add(time.Second)
	sup.RecordRestartAttempt("oom")
	if _, err := sup.AllowRestart(); !fault.HasCode(err, resilience.ErrQuarantined) {
		t.Fatalf("AllowRestart quarantine = %v, want %s", err, resilience.ErrQuarantined)
	}
	if quarantineEntries != 1 {
		t.Fatalf("quarantineEntries = %d, want 1", quarantineEntries)
	}

	now = now.Add(15 * time.Minute)
	qProbe, err := sup.AllowCall()
	if err != nil {
		t.Fatalf("AllowCall post-quarantine probe: %v", err)
	}
	qProbe.Complete(resilience.ProbeFailure, "still_crashing")
	snap := sup.Snapshot()
	if !snap.OpenUntil.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("post-quarantine failed probe OpenUntil = %s, want %s (must not shrink below QuarantineCooldown)", snap.OpenUntil, now.Add(15*time.Minute))
	}
	if quarantineEntries != 1 {
		t.Fatalf("quarantineEntries after half-open transitions = %d, want 1", quarantineEntries)
	}

	shortCfg := cfg
	shortCfg.QuarantineCooldown = configkit.Duration(time.Minute)
	shortCfg.CrashWindow = configkit.Duration(5 * time.Minute)
	shortNow := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	shortSup := resilience.NewSupervisor(resilience.DependencyPlugin, "shortq", shortCfg, func() time.Time { return shortNow }, nil)
	shortSup.RecordRestartAttempt("crash")
	shortNow = shortNow.Add(time.Second)
	shortSup.RecordRestartAttempt("crash")
	if _, err := shortSup.AllowRestart(); !fault.HasCode(err, resilience.ErrQuarantined) {
		t.Fatalf("shortSup AllowRestart quarantine = %v, want %s", err, resilience.ErrQuarantined)
	}
	epochBefore := shortSup.Snapshot().QuarantineEpoch
	shortNow = shortNow.Add(time.Minute)
	shortProbe, err := shortSup.AllowCall()
	if err != nil {
		t.Fatalf("shortSup post-quarantine AllowCall: %v", err)
	}
	wait, err := shortSup.AllowRestart()
	if err != nil || wait != 0 {
		t.Fatalf("shortSup AllowRestart during post-quarantine half-open probe = (%s, %v), want (0, nil)", wait, err)
	}
	if shortSup.Snapshot().QuarantineEpoch != epochBefore {
		t.Fatalf("QuarantineEpoch incremented during half-open probe: got %d want %d", shortSup.Snapshot().QuarantineEpoch, epochBefore)
	}
	shortProbe.Complete(resilience.ProbeSuccess, "recovered")
	if shortSup.Snapshot().Quarantined || shortSup.Snapshot().State != resilience.CircuitClosed {
		t.Fatalf("shortSup after recovery = %+v, want closed & unquarantined", shortSup.Snapshot())
	}
}
