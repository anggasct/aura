package gitsync_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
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
