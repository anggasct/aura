package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type mcpOpFixture struct {
	rig      *operationtest.Rig
	registry *mcp.SQLiteTrustRegistry
	servers  []mcp.ServerConfig
}

func newMCPOpFixture(t *testing.T) *mcpOpFixture {
	t.Helper()
	db := operationtest.OpenDatabase(t, mcp.Schema())
	reg, err := mcp.NewSQLiteTrustRegistry(db)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry: %v", err)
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
		DB:       db,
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

func TestMCPTrustApproveRequiresConfirmationCodeOnOwnerSurfaces(t *testing.T) {
	f := newMCPOpFixture(t)
	ctx := t.Context()

	preview, err := f.rig.Registry.Preview(ctx, "mcp.trust.approve", cliMCPCall(`{"server":"docs"}`, ""))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Code == "" || preview.Digest == "" {
		t.Fatalf("preview missing code or digest: %+v", preview)
	}

	missing := cliMCPCall(`{"server":"docs"}`, "cli:approve-missing")
	missing.PreviewDigest = preview.Digest
	if _, err := f.rig.Registry.Invoke(ctx, "mcp.trust.approve", missing); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("missing code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	wrong := cliMCPCall(`{"server":"docs"}`, "cli:approve-wrong")
	wrong.PreviewDigest = preview.Digest
	wrong.Confirmation = "ZZZZ-ZZZZ"
	if _, err := f.rig.Registry.Invoke(ctx, "mcp.trust.approve", wrong); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("wrong code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	valid := cliMCPCall(`{"server":"docs"}`, "cli:approve-valid")
	valid.PreviewDigest = preview.Digest
	valid.Confirmation = preview.Code
	result, err := f.rig.Registry.Invoke(ctx, "mcp.trust.approve", valid)
	if err != nil {
		t.Fatalf("valid confirmation failed: %v", err)
	}
	if !strings.Contains(string(result.Data), `"change":"approved"`) {
		t.Errorf("approve output = %s", result.Data)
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

func TestMCPTrustRollsBackWithOuterTransaction(t *testing.T) {
	f := newMCPOpFixture(t)
	ctx := t.Context()
	sentinel := errors.New("abort transaction")
	err := sqlite.RunInTx(ctx, f.rig.DB, func(txCtx context.Context) error {
		if _, err := mcp.ApproveServer(txCtx, f.registry, &f.servers[0]); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("RunInTx = %v, want sentinel", err)
	}
	review, err := mcp.ReviewServer(ctx, f.registry, &f.servers[0])
	if err != nil || review.State != mcp.TrustStateRequired {
		t.Fatalf("trust leaked outside rolled-back transaction: %+v, %v", review, err)
	}
}

func TestMCPTransactionalOperationsWriteOnlyInsideCommit(t *testing.T) {
	t.Run("mcp.trust.approve", func(t *testing.T) {
		f := newMCPOpFixture(t)
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry:  f.rig.Registry,
			DB:        f.rig.DB,
			ID:        "mcp.trust.approve",
			Input:     json.RawMessage(`{"server":"docs"}`),
			Previewed: true,
		})
	})

	t.Run("mcp.trust.revoke", func(t *testing.T) {
		f := newMCPOpFixture(t)
		if _, err := mcp.ApproveServer(t.Context(), f.registry, &f.servers[0]); err != nil {
			t.Fatalf("seed approval: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "mcp.trust.revoke",
			Input:    json.RawMessage(`{"server":"docs"}`),
		})
	})
}
