package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestMCPModuleAllowEmptyAndDynamicPluginUpsertRemove(t *testing.T) {
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if _, err := New(t.Context(), &ModuleDeps{Broker: broker, Logger: slog.New(slog.DiscardHandler)}); err == nil {
		t.Fatal("mcp.New without AllowEmpty and empty servers/plugins succeeded, want error")
	}

	mod, err := New(t.Context(), &ModuleDeps{
		Broker:     broker,
		AllowEmpty: true,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("mcp.New(AllowEmpty): %v", err)
	}
	t.Cleanup(func() { _ = mod.Close(context.WithoutCancel(t.Context())) })

	if checks := mod.HealthChecks(); len(checks) != 0 {
		t.Fatalf("HealthChecks = %v, want empty when zero static MCP servers are configured", checks)
	}

	srv := pluginServer("cal", "list_events")
	srv.Server.Capabilities = nil
	clientTransport, cleanup := newInMemoryMCPServer(t, "list_events", nil)
	t.Cleanup(cleanup)
	mod.manager.SetCustomTransport(pluginKey("cal"), clientTransport)

	if err := mod.UpsertPlugin(t.Context(), &srv, time.Second); err != nil {
		t.Fatalf("UpsertPlugin: %v", err)
	}
	if got := pluginToolNames(broker); !slices.Equal(got, []string{"plugin_cal_list_events"}) {
		t.Fatalf("plugin tools after UpsertPlugin = %v, want [plugin_cal_list_events]", got)
	}

	if err := mod.RemovePlugin(t.Context(), "cal", time.Second); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if got := pluginToolNames(broker); len(got) != 0 {
		t.Fatalf("plugin tools after RemovePlugin = %v, want empty", got)
	}
}

func TestMCPClientDrainAndCloseWaitsForInFlightAndRejectsNew(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	clientTransport, cleanup := newInMemoryMCPServer(t, "slow_op", func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	t.Cleanup(cleanup)

	cfg := startableStdioConfig("slow")
	client, err := NewClient(&cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if err := client.Connect(t.Context(), clientTransport); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	callDone := make(chan error, 1)
	go func() {
		_, callErr := client.CallTool(t.Context(), "slow_op", json.RawMessage(`{}`))
		callDone <- callErr
	}()
	<-entered

	drainDone := make(chan error, 1)
	go func() {
		drainDone <- client.DrainAndClose(t.Context(), 5*time.Second)
	}()

	for !client.draining.Load() {
		slices.Sort([]int{1})
	}
	if _, err := client.CallTool(t.Context(), "slow_op", json.RawMessage(`{}`)); err == nil {
		t.Fatal("CallTool while draining succeeded, want error")
	}

	close(release)
	if err := <-callDone; err != nil {
		t.Fatalf("in-flight CallTool failed during graceful drain: %v", err)
	}
	if err := <-drainDone; err != nil {
		t.Fatalf("DrainAndClose: %v", err)
	}
}

func newInMemoryMCPServer(t *testing.T, toolName string, hook func(context.Context) error) (transport sdk.Transport, cleanup func()) {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "test-mcp", Version: "v1"}, nil)
	server.AddTool(&sdk.Tool{
		Name:        toolName,
		Description: "test tool",
		InputSchema: map[string]any{"type": "object"},
	}, func(ctx context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if hook != nil {
			if err := hook(ctx); err != nil {
				return nil, err
			}
		}
		return &sdk.CallToolResult{
			Content: []sdk.Content{&sdk.TextContent{Text: `{"ok":true}`}},
		}, nil
	})
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() {
		done <- server.Run(ctx, serverTransport)
	}()
	return clientTransport, func() {
		cancel()
		<-done
	}
}
