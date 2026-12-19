package mcp_test

import (
	"testing"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestManagerReadUIResourceEnforcesConfigTrustAndAllowUI(t *testing.T) {
	ctx := t.Context()
	trust := mcp.NewMemoryTrustRegistry()
	serverCfg := mcp.ServerConfig{
		Name:      "ui_srv",
		Transport: mcp.TransportStdio,
		Command:   "/bin/true",
		AllowUI:   false,
	}
	oldDigest, err := mcp.ComputeConfigDigest(&serverCfg)
	if err != nil {
		t.Fatalf("ComputeConfigDigest: %v", err)
	}
	if err := trust.ApproveConfig(ctx, serverCfg.Name, oldDigest); err != nil {
		t.Fatalf("ApproveConfig: %v", err)
	}
	if err := trust.Approve(ctx, serverCfg.Name, oldDigest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	serverCfg.AllowUI = true
	mgr, err := mcp.NewManager(&mcp.ManagerOptions{
		Config:        &mcp.Config{Servers: []mcp.ServerConfig{serverCfg}},
		Broker:        broker,
		TrustRegistry: trust,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	if _, err := mgr.ReadUIResource(ctx, serverCfg.Name, "ui://ui_srv/panel"); !fault.HasCode(err, mcp.ErrTrustRequired) {
		t.Fatalf("expected mcp_trust_required after toggling allow_ui without re-approval, got %v", err)
	}
}
