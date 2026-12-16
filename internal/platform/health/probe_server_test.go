package health

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestProbeServerBoundAddrReportsAssignedPort(t *testing.T) {
	server, err := NewProbeServer(&ProbeServerOptions{
		Listen:   "127.0.0.1:0",
		Evaluate: func(context.Context) []Finding { return nil },
	})
	if err != nil {
		t.Fatalf("NewProbeServer: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()

	addrCtx, addrCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer addrCancel()
	addr, err := server.BoundAddr(addrCtx)
	if err != nil {
		cancel()
		t.Fatalf("BoundAddr: %v", err)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || port == "0" {
		cancel()
		t.Fatalf("BoundAddr = %q (err=%v), want 127.0.0.1:<nonzero>", addr, err)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestProbeServerBoundAddrUnblocksOnBindFailure(t *testing.T) {
	occupied, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { _ = occupied.Close() })

	server, err := NewProbeServer(&ProbeServerOptions{
		Listen:   occupied.Addr().String(),
		Evaluate: func(context.Context) []Finding { return nil },
	})
	if err != nil {
		t.Fatalf("NewProbeServer: %v", err)
	}
	if err := server.Start(t.Context()); err == nil {
		t.Fatal("Start on occupied port = nil, want error")
	}
	addrCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if addr, err := server.BoundAddr(addrCtx); err == nil || addr != "" {
		t.Fatalf("BoundAddr after bind failure = %q, %v; want error", addr, err)
	}
}

func TestProbeServerHealthEndpoint(t *testing.T) {
	server, err := NewProbeServer(&ProbeServerOptions{
		Listen:   "127.0.0.1:0",
		Evaluate: func(context.Context) []Finding { return nil },
	})
	if err != nil {
		t.Fatalf("NewProbeServer: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()

	addrCtx, addrCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer addrCancel()
	addr, err := server.BoundAddr(addrCtx)
	if err != nil {
		cancel()
		t.Fatalf("BoundAddr: %v", err)
	}

	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		cancel()
		t.Fatalf("GET /health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("GET /health status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		cancel()
		t.Fatalf("GET /health Content-Type = %q, want application/json", ct)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		cancel()
		t.Fatalf("decode /health body: %v", err)
	}
	if len(body) != 1 || body["status"] != "ok" {
		cancel()
		t.Fatalf("GET /health body = %v, want {\"status\":\"ok\"}", body)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Start: %v", err)
	}
}
