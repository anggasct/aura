package app

import (
	"context"
	"testing"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
)

func TestAppCanvasOperationInspectorProjectsRealRegistry(t *testing.T) {
	db := operationtest.OpenDatabase(t, canvas.Schema())
	mod, err := canvas.New(&canvas.ModuleDeps{DB: db})
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}
	customCatalog := operation.Catalog{
		Group: operation.Group{Name: "demo", Summary: "Demo ops"},
		Descriptors: []operation.Descriptor{
			{
				ID:       "demo.safe",
				Summary:  "Safe read",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Output:   operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "ok"}}},
			},
			{
				ID:            "demo.destructive",
				Summary:       "Destructive action",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskDestructive,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Output:        operation.Output{Kind: operation.OutputRecord, Fields: []operation.OutputField{{Name: "ok"}}},
			},
		},
	}
	noop := func(context.Context, *operation.Call) (operation.Result, error) {
		return operation.JSONResult(map[string]any{"ok": true})
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{canvas.Catalog(), customCatalog},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return append(mod.Bindings(),
				operation.Binding{ID: "demo.safe", Handle: noop},
				operation.Binding{ID: "demo.destructive", Handle: noop},
			)
		},
	})

	inspector := &appCanvasOperationInspector{ops: func() *operation.Registry { return rig.Registry }}
	safePolicy := inspector.InspectOperation("demo.safe")
	if !safePolicy.Exists || !safePolicy.ExposedOnChat || safePolicy.RequiresUnlock {
		t.Fatalf("expected demo.safe exposed on chat without unlock, got %+v", safePolicy)
	}
	destructivePolicy := inspector.InspectOperation("demo.destructive")
	if !destructivePolicy.Exists || !destructivePolicy.ExposedOnChat || !destructivePolicy.RequiresUnlock {
		t.Fatalf("expected demo.destructive exposed on chat with unlock required, got %+v", destructivePolicy)
	}
}
