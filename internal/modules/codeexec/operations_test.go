package codeexec_test

import (
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestInterpreterOperationsListAndPreview(t *testing.T) {
	db := operationtest.OpenDatabase(t)
	manifest, err := interpreter.DefaultManifest()
	if err != nil {
		t.Fatalf("DefaultManifest: %v", err)
	}
	store, err := interpreter.NewStore(t.TempDir(), manifest)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	ops := codeexec.NewOperations(&codeexec.OperationDeps{Store: store})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{codeexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	res, err := rig.Registry.Invoke(t.Context(), "interpreter.list", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("interpreter.list: %v", err)
	}
	var listed struct {
		Rows []struct {
			Runtime string `json:"runtime"`
			State   string `json:"state"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &listed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(listed.Rows) == 0 {
		t.Fatal("interpreter.list returned no runtimes")
	}

	preview, err := rig.Registry.Preview(t.Context(), "interpreter.remove", &operation.Call{Caller: caller, Input: json.RawMessage(`{"runtime":"python"}`)})
	if err != nil {
		t.Fatalf("interpreter.remove preview: %v", err)
	}
	if !preview.Empty {
		t.Fatalf("preview.Empty = false, want true for absent runtime")
	}

	unavail := codeexec.UnavailableOperations(nil)
	rigOff := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{codeexec.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return unavail.Bindings() },
	})
	if _, err := rigOff.Registry.Invoke(t.Context(), "interpreter.list", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)}); !fault.HasCode(err, capability.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("unavailable interpreter.list = %v, want %s", err, capability.ErrorCodeCapabilityUnavailable)
	}
}
