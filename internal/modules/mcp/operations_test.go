package mcp_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type mcpOpFixture struct {
	rig      *operationtest.Rig
	registry *mcp.FileTrustRegistry
	servers  []mcp.ServerConfig
}

func newMCPOpFixture(t *testing.T) *mcpOpFixture {
	t.Helper()
	trustPath := filepath.Join(t.TempDir(), "mcp", "trust.json")
	reg, err := mcp.NewFileTrustRegistry(trustPath)
	if err != nil {
		t.Fatalf("NewFileTrustRegistry: %v", err)
	}
	servers := []mcp.ServerConfig{
		{
			Name:      "docs",
			Transport: "streamable_http",
			URL:       "https://docs.example.test/mcp",
		},
		{
			Name:      "localfs",
			Transport: "stdio",
			Command:   "/usr/local/bin/mcp-fs",
			Args:      []string{"--readonly"},
		},
	}
	ops, err := mcp.NewOperations(&mcp.OperationDeps{
		Servers:  servers,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		Catalogs: []operation.Catalog{mcp.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return &mcpOpFixture{rig: rig, registry: reg, servers: servers}
}

func cliMCPCall(input, key string) *operation.Call {
	return &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
		},
		Input:          json.RawMessage(input),
		IdempotencyKey: key,
	}
}

func TestMCPOperationsListApproveCardAndRevoke(t *testing.T) {
	f := newMCPOpFixture(t)

	listed, err := f.rig.Registry.Invoke(t.Context(), "mcp.list", cliMCPCall(`{}`, ""))
	if err != nil {
		t.Fatalf("mcp.list: %v", err)
	}
	for _, want := range []string{"docs", "localfs", string(mcp.TrustStateRequired)} {
		if !strings.Contains(string(listed.Data), want) {
			t.Errorf("mcp.list missing %q: %s", want, listed.Data)
		}
	}

	req := operationtest.RequestFor("aura_mcp_trust_approve", json.RawMessage(`{"server":"docs"}`), "agent:approve-docs")
	outcome := f.rig.Execute(t.Context(), req)
	if outcome.Err != nil || outcome.Class != toolbroker.ResultOK {
		t.Fatalf("agent mcp.trust.approve = %+v", outcome)
	}
	prompts := f.rig.Prompts()
	if len(prompts) != 1 {
		t.Fatalf("prompts = %d, want 1", len(prompts))
	}
	for _, want := range []string{"docs", "streamable_http", "https://docs.example.test/mcp", "digest:"} {
		if !strings.Contains(prompts[0].Arguments, want) {
			t.Errorf("approve card missing %q: %q", want, prompts[0].Arguments)
		}
	}

	revoked, err := f.rig.Registry.Invoke(t.Context(), "mcp.trust.revoke", cliMCPCall(`{"server":"docs"}`, "cli:revoke-docs"))
	if err != nil {
		t.Fatalf("mcp.trust.revoke: %v", err)
	}
	if !strings.Contains(string(revoked.Data), `"removed":true`) {
		t.Errorf("revoke output = %s", revoked.Data)
	}

	if _, err := f.rig.Registry.Invoke(t.Context(), "mcp.trust.revoke", cliMCPCall(`{"server":"unknown"}`, "cli:revoke-unknown")); err == nil {
		t.Fatal("revoking unknown unconfigured server unexpectedly succeeded")
	}
}

func TestTaintedMCPTrustApproveIsRefusedWithoutCard(t *testing.T) {
	f := newMCPOpFixture(t)
	req := operationtest.RequestFor("aura_mcp_trust_approve", json.RawMessage(`{"server":"docs"}`), "agent:tainted-mcp-approve")
	req.Tainted = true
	req.TrustGrantOrdinal = 1
	req.TaintSource = "a web_fetch result from evil.example"
	outcome := f.rig.Execute(t.Context(), req)
	if outcome.Class != toolbroker.ResultUntrustedInputTrustGrant {
		t.Fatalf("outcome = %+v, want %s", outcome, toolbroker.ResultUntrustedInputTrustGrant)
	}
	if len(f.rig.Prompts()) != 0 {
		t.Errorf("prompts = %d, want 0", len(f.rig.Prompts()))
	}
	review, err := mcp.ReviewServer(t.Context(), f.registry, &f.servers[0])
	if err != nil || review.State != mcp.TrustStateRequired {
		t.Errorf("server review = %+v, %v, want %s", review, err, mcp.TrustStateRequired)
	}
}
