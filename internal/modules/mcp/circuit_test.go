package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type failingRoundTripper struct{}

func (failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

func TestMCPCircuitBreakerFastFailAdapterNotPerformedAndHealth(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	circuitCfg := resilience.DefaultCircuitConfig()
	circuitCfg.FailureThreshold = 2
	circuitCfg.OpenDuration = configkit.Duration(30 * time.Second)
	circuitCfg.RestartInitial = configkit.Duration(100 * time.Millisecond)

	cfg := &ServerConfig{
		Name:           "docs",
		Transport:      TransportStreamableHTTP,
		URL:            "https://docs.example/mcp",
		StartupTimeout: DefaultStartupTimeout,
		RequestTimeout: DefaultRequestTimeout,
		MaxMessageSize: DefaultMaxMessageSize,
	}
	client, err := NewClient(cfg, nil,
		WithEndpointPolicy(stubEndpointPolicy{}),
		WithHTTPClient(&http.Client{Transport: failingRoundTripper{}}),
		WithCircuitConfig(resilience.DependencyMCP, "docs", circuitCfg, func() time.Time { return now }, nil),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = client.Close(t.Context()) }()

	if _, err := client.CallTool(t.Context(), "search", json.RawMessage(`{}`)); !fault.HasCode(err, ErrServerUnavailable) {
		t.Fatalf("call 1 err = %v, want %s", err, ErrServerUnavailable)
	}
	now = now.Add(time.Second)
	if ok, _ := resilience.ClassifyTransient(Errorf(ErrServerUnavailable, "down")); !ok {
		t.Fatal("ErrServerUnavailable must classify as transient")
	}
	if ok, _ := resilience.ClassifyTransient(Errorf(ErrRequestTimeout, "timeout")); !ok {
		t.Fatal("ErrRequestTimeout must classify as transient")
	}
	if ok, _ := resilience.ClassifyTransient(Errorf(ErrAuthRequired, "denied")); ok {
		t.Fatal("ErrAuthRequired must not classify as transient")
	}
	if ok, _ := resilience.ClassifyTransient(Errorf(ErrCircuitOpen, "open")); ok {
		t.Fatal("ErrCircuitOpen must not classify as transient")
	}

	if _, err := client.CallTool(t.Context(), "search", json.RawMessage(`{}`)); !fault.HasCode(err, ErrServerUnavailable) {
		t.Fatalf("call 2 err = %v, want %s", err, ErrServerUnavailable)
	}
	if snap := client.CircuitSnapshot(); snap.State != resilience.CircuitOpen {
		t.Fatalf("circuit state after 2 failures = %s, want open", snap.State)
	}

	if _, err := client.CallTool(t.Context(), "search", json.RawMessage(`{}`)); !fault.HasCode(err, ErrCircuitOpen) {
		t.Fatalf("call 3 while open err = %v, want %s", err, ErrCircuitOpen)
	}

	adapter := NewAdapter(client, "search", 65536)
	_, adapterErr := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:    "mcp_docs_search",
		ToolVersion: "v1",
		Arguments:   json.RawMessage(`{}`),
	}, approval.Constraints{})
	var np *toolbroker.NotPerformedError
	if !errors.As(adapterErr, &np) || np.Code != string(resilience.ErrCircuitOpen) {
		t.Fatalf("adapter while open err = %v, want NotPerformed(%s)", adapterErr, resilience.ErrCircuitOpen)
	}

	client.ResetCircuit()
	if snap := client.CircuitSnapshot(); snap.State != resilience.CircuitClosed {
		t.Fatalf("after ResetCircuit state = %s, want closed", snap.State)
	}

	checker := NewServerChecker([]ServerConfig{*cfg}, func() []ServerStatus {
		return []ServerStatus{
			{Name: "docs", Connected: true, CircuitState: resilience.CircuitOpen, NextProbeAt: now.Add(30 * time.Second)},
			{Name: "crashy", Connected: false, CircuitState: resilience.CircuitOpen, Quarantined: true, NextProbeAt: now.Add(15 * time.Minute)},
		}
	})
	findings := checker.Check(t.Context())
	if len(findings) != 2 {
		t.Fatalf("findings len = %d, want 2: %+v", len(findings), findings)
	}
	if findings[0].Status != health.StatusDegraded || findings[0].Code != string(resilience.ErrCircuitOpen) || !strings.Contains(findings[0].Detail, "circuit open") {
		t.Fatalf("open finding = %+v", findings[0])
	}
	if findings[1].Status != health.StatusDegraded || findings[1].Code != string(resilience.ErrQuarantined) || !strings.Contains(findings[1].Detail, "quarantined") {
		t.Fatalf("quarantined finding = %+v", findings[1])
	}
}

func TestMCPNeutralErrorsQuarantineRecoveryAndLockFreeBackoff(t *testing.T) {
	t.Parallel()
	dropped := newDroppingServer(t)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	circuitCfg := resilience.DefaultCircuitConfig()
	circuitCfg.FailureThreshold = 2
	circuitCfg.OpenDuration = configkit.Duration(30 * time.Second)
	circuitCfg.MaxRestarts = 2
	circuitCfg.CrashWindow = configkit.Duration(5 * time.Minute)
	circuitCfg.QuarantineCooldown = configkit.Duration(time.Minute)
	circuitCfg.RestartInitial = configkit.Duration(100 * time.Millisecond)
	circuitCfg.RestartMax = configkit.Duration(500 * time.Millisecond)

	cfg := &ServerConfig{
		Name:           "recover",
		Transport:      TransportStreamableHTTP,
		URL:            dropped.server.URL,
		StartupTimeout: DefaultStartupTimeout,
		RequestTimeout: DefaultRequestTimeout,
		MaxMessageSize: DefaultMaxMessageSize,
		Restart:        &RestartConfig{MaxAttempts: 2, Window: configkit.Duration(5 * time.Minute)},
	}
	client, err := NewClient(cfg, nil,
		WithEndpointPolicy(stubEndpointPolicy{}),
		WithHTTPClient(&http.Client{}),
		WithCircuitConfig(resilience.DependencyMCP, "recover", circuitCfg, getNow, nil),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer func() { _ = client.Close(t.Context()) }()
	if err := client.Connect(t.Context(), nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	if _, err := client.CallTool(t.Context(), "work", json.RawMessage(`{invalid`)); !fault.HasCode(err, ErrResultInvalid) {
		t.Fatalf("invalid JSON err = %v, want %s", err, ErrResultInvalid)
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _ = client.CallTool(canceledCtx, "work", json.RawMessage(`{}`))
	if snap := client.CircuitSnapshot(); snap.ConsecutiveFailures != 0 || snap.State != resilience.CircuitClosed {
		t.Fatalf("neutral errors tripped circuit: %+v", snap)
	}

	dropped.drop.Store(true)
	_, _ = client.CallTool(t.Context(), "work", json.RawMessage(`{}`))
	_, _ = client.CallTool(t.Context(), "work", json.RawMessage(`{}`))
	if snap := client.CircuitSnapshot(); snap.State != resilience.CircuitOpen {
		t.Fatalf("state after 2 failures = %s, want open", snap.State)
	}

	advance(30 * time.Second)
	if _, err := client.CallTool(canceledCtx, "work", json.RawMessage(`{}`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled half-open probe err = %v, want context.Canceled", err)
	}
	dropped.drop.Store(false)
	advance(time.Second)
	if _, err := client.CallTool(t.Context(), "work", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("recovery probe after canceled half-open probe failed: %v", err)
	}
	if snap := client.CircuitSnapshot(); snap.State != resilience.CircuitClosed {
		t.Fatalf("state after recovery = %s, want closed", snap.State)
	}

	dropped.drop.Store(true)
	client.noteDead(t.Context())
	_, _ = client.CallTool(t.Context(), "work", json.RawMessage(`{}`))
	advance(time.Second)
	_, _ = client.CallTool(t.Context(), "work", json.RawMessage(`{}`))
	advance(30 * time.Second)
	_, _ = client.CallTool(t.Context(), "work", json.RawMessage(`{}`))
	client.ResetCircuit()
	if snap := client.CircuitSnapshot(); snap.State != resilience.CircuitClosed || snap.Quarantined {
		t.Fatalf("after ResetCircuit snap = %+v", snap)
	}

	client.supervisor.RecordRestartAttempt("crash1")
	advance(time.Second)
	client.supervisor.RecordRestartAttempt("crash2")
	_, _ = client.supervisor.AllowRestart()
	if snap := client.CircuitSnapshot(); !snap.Quarantined {
		t.Fatalf("expected quarantined snap, got %+v", snap)
	}
	dropped.drop.Store(false)
	advance(time.Minute)
	if _, err := client.CallTool(t.Context(), "work", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("post-quarantine half-open recovery with Restart!=nil failed: %v", err)
	}
	if snap := client.CircuitSnapshot(); snap.Quarantined || snap.State != resilience.CircuitClosed {
		t.Fatalf("expected closed & unquarantined after recovery, got %+v", snap)
	}

	slowCfg := circuitCfg
	slowCfg.RestartInitial = configkit.Duration(5 * time.Second)
	slowCfg.RestartMax = configkit.Duration(10 * time.Second)
	slowClient, err := NewClient(&ServerConfig{
		Name:           "slow-backoff",
		Transport:      TransportStreamableHTTP,
		URL:            dropped.server.URL,
		StartupTimeout: DefaultStartupTimeout,
		RequestTimeout: DefaultRequestTimeout,
		MaxMessageSize: DefaultMaxMessageSize,
	}, nil,
		WithEndpointPolicy(stubEndpointPolicy{}),
		WithHTTPClient(&http.Client{Transport: failingRoundTripper{}}),
		WithCircuitConfig(resilience.DependencyMCP, "slow-backoff", slowCfg, nil, nil),
	)
	if err != nil {
		t.Fatalf("NewClient slow: %v", err)
	}
	slowClient.supervisor.RecordRestartAttempt("slow")
	waitCtx, cancelWait := context.WithCancel(t.Context())
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- slowClient.ensureConnected(waitCtx)
	}()
	_ = slowClient.Connected()
	cancelWait()
	if err := <-waitDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("ensureConnected cancel during backoff = %v, want context.Canceled", err)
	}
	if err := slowClient.Close(t.Context()); err != nil {
		t.Fatalf("Close slowClient: %v", err)
	}
}
