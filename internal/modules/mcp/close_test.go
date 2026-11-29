package mcp

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type closeErrorTransport struct {
	inner    sdk.Transport
	closeErr error
	closes   *atomic.Int32
}

func (t *closeErrorTransport) Connect(ctx context.Context) (sdk.Connection, error) {
	conn, err := t.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &closeErrorConn{
		Connection: conn,
		closeErr:   t.closeErr,
		closes:     t.closes,
	}, nil
}

type closeErrorConn struct {
	sdk.Connection
	closeErr error
	closes   *atomic.Int32
}

func (c *closeErrorConn) Close() error {
	c.closes.Add(1)
	_ = c.Connection.Close()
	return c.closeErr
}

func TestManagerCloseJoinsAllClientErrorsAndEmptiesClientMap(t *testing.T) {
	ctx := t.Context()

	errAlphaClose := errors.New("alpha close failed")
	errGammaClose := errors.New("gamma close failed")

	type serverSpec struct {
		name     string
		closeErr error
		closes   *atomic.Int32
	}
	specs := []serverSpec{
		{name: "alpha", closeErr: errAlphaClose, closes: &atomic.Int32{}},
		{name: "beta", closeErr: nil, closes: &atomic.Int32{}},
		{name: "gamma", closeErr: errGammaClose, closes: &atomic.Int32{}},
	}

	mcpCfg := &Config{Servers: make([]ServerConfig, 0, len(specs))}
	for _, spec := range specs {
		mcpCfg.Servers = append(mcpCfg.Servers, ServerConfig{
			Name:           spec.name,
			Transport:      TransportStdio,
			Capabilities:   []string{"workspace-read"},
			RequestTimeout: configkit.Duration(5 * time.Second),
			StartupTimeout: configkit.Duration(5 * time.Second),
			MaxMessageSize: 1024 * 1024,
		})
	}

	broker := newEffectBroker(t)
	trustRegistry := NewMemoryTrustRegistry()
	for i := range mcpCfg.Servers {
		approveConfigDigest(ctx, t, trustRegistry, &mcpCfg.Servers[i])
	}

	mgr, err := NewManager(&ManagerOptions{
		Config:        mcpCfg,
		Broker:        broker,
		TrustRegistry: trustRegistry,
	})
	if err != nil {
		t.Fatalf("NewManager(): %v", err)
	}

	serverCtx, cancelServers := context.WithCancel(ctx)
	t.Cleanup(cancelServers)

	for _, spec := range specs {
		server := sdk.NewServer(&sdk.Implementation{
			Name:    spec.name + "-server",
			Version: "1.0.0",
		}, nil)
		sdk.AddTool(server, &sdk.Tool{
			Name:        "ping",
			Description: "responds to ping",
		}, func(_ context.Context, _ *sdk.CallToolRequest, in EchoInput) (*sdk.CallToolResult, EchoOutput, error) {
			return nil, EchoOutput{Reply: spec.name + ":" + in.Message}, nil
		})

		clientTransport, serverTransport := sdk.NewInMemoryTransports()
		go func() {
			_ = server.Run(serverCtx, serverTransport)
		}()
		mgr.SetCustomTransport(spec.name, &closeErrorTransport{
			inner:    clientTransport,
			closeErr: spec.closeErr,
			closes:   spec.closes,
		})
	}

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start(): %v", err)
	}

	closeErr := mgr.Close(ctx)
	if closeErr == nil {
		t.Fatal("Close() returned nil, want joined close errors")
	}
	if !errors.Is(closeErr, errAlphaClose) {
		t.Errorf("Close() error = %v, want %v", closeErr, errAlphaClose)
	}
	if !errors.Is(closeErr, errGammaClose) {
		t.Errorf("Close() error = %v, want %v", closeErr, errGammaClose)
	}

	afterFirstClose := make([]int32, len(specs))
	for i, spec := range specs {
		count := spec.closes.Load()
		if count < 1 {
			t.Errorf("server %q close count = %d, want >= 1", spec.name, count)
		}
		afterFirstClose[i] = count
	}

	mgr.mu.Lock()
	remainingClients := len(mgr.clients)
	remainingTools := len(mgr.registeredTools)
	remainingOwners := len(mgr.toolOwners)
	mgr.mu.Unlock()

	if remainingClients != 0 {
		t.Errorf("len(mgr.clients) = %d, want 0", remainingClients)
	}
	if remainingTools != 0 {
		t.Errorf("len(mgr.registeredTools) = %d, want 0", remainingTools)
	}
	if remainingOwners != 0 {
		t.Errorf("len(mgr.toolOwners) = %d, want 0", remainingOwners)
	}
	defs := broker.Definitions()
	for _, spec := range specs {
		toolName := FormatToolName(spec.name, "ping")
		for i := range defs {
			if defs[i].Name == toolName {
				t.Errorf("tool %q still registered after Close()", toolName)
			}
		}
	}

	if err := mgr.Close(ctx); err != nil {
		t.Fatalf("second Close() = %v, want nil", err)
	}
	for i, spec := range specs {
		if got := spec.closes.Load(); got != afterFirstClose[i] {
			t.Errorf("server %q close count after second Close() = %d, want %d", spec.name, got, afterFirstClose[i])
		}
	}
}
