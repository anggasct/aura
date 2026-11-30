package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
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
