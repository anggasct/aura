package gitsync_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestSyncOperations(t *testing.T) {
	db := operationtest.OpenDatabase(t)
	cfg := gitsync.Default()
	cfg.Enabled = true
	cfg.Remote = "https://example.com/repo.git"
	cfg.Branch = "main"
	cfg.Include = []string{"notes.md"}

	ops := gitsync.NewOperations(&gitsync.OperationDeps{
		Config:   cfg,
		DataRoot: t.TempDir(),
		Pass: func(_ context.Context, _ *gitsync.Config, _ *gitsync.StateStore) (gitsync.PassOutcome, error) {
			return gitsync.PassOutcome{
				State:     gitsync.WorkerIdle,
				LocalRef:  "abc123",
				RemoteRef: "abc123",
				Result:    "up_to_date",
			}, nil
		},
	})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{gitsync.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	if _, err := rig.Registry.Invoke(t.Context(), "sync.status", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("sync.status: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "sync.doctor", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("sync.doctor: %v", err)
	}

	unconfigured := gitsync.NewOperations(nil)
	rigOff := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{gitsync.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return unconfigured.Bindings() },
	})
	if _, err := rigOff.Registry.Invoke(t.Context(), "sync.run", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)}); !fault.HasCode(err, gitsync.ErrorCodeNotConfigured) {
		t.Fatalf("sync.run(unconfigured) = %v, want %s", err, gitsync.ErrorCodeNotConfigured)
	}
	if _, ok := rig.Registry.Descriptor("sync.reconcile"); ok {
		t.Fatal("sync.reconcile stub must not be registered")
	}
}

func TestSyncRunAgentPreEffectRefusalSettlesFailedNotUnknown(t *testing.T) {
	db := operationtest.OpenDatabase(t)
	ops := gitsync.NewOperations(nil)
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:          db,
		Catalogs:    []operation.Catalog{gitsync.Catalog()},
		Bindings:    func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		AnswerCards: func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
	})
	req := operationtest.RequestFor("aura_sync_run", json.RawMessage(`{}`), "sync-pre-1")
	out := rig.Execute(t.Context(), req)
	if out.Class == toolbroker.ResultOK {
		t.Fatal("expected pre-effect refusal for unconfigured sync")
	}
	unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10)
	if err != nil {
		t.Fatalf("ListByState(unknown): %v", err)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown intents = %d, want 0", len(unknown))
	}
	failed, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateFailed, 10)
	if err != nil {
		t.Fatalf("ListByState(failed): %v", err)
	}
	if len(failed) != 1 {
		t.Fatalf("failed intents = %d, want 1", len(failed))
	}
}
