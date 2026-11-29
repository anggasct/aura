package personaeval_test

import (
	"encoding/json"
	"testing"

	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestPersonaOperationsListAndResults(t *testing.T) {
	db := operationtest.OpenDatabase(t, personaeval.Schema())
	reg, err := auraagent.Build(nil, []string{"read_file", "write_file", "list_dir", "exec", "web_fetch", "web_search"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	store, err := personaeval.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := personaeval.NewService(&personaeval.ServiceDeps{Store: store})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops, err := personaeval.NewOperations(&personaeval.OperationDeps{
		Registry:   reg,
		ConfigPath: t.TempDir() + "/config.yaml",
		Service:    svc,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{personaeval.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	listRes, err := rig.Registry.Invoke(t.Context(), "persona.list", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("persona.list: %v", err)
	}
	var listed struct {
		Rows []struct {
			ID string `json:"id"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listed); err != nil {
		t.Fatalf("decode persona.list: %v", err)
	}
	if len(listed.Rows) < 4 {
		t.Fatalf("persona.list rows = %d, want >= 4", len(listed.Rows))
	}

	if _, err := rig.Registry.Invoke(t.Context(), "persona.eval-results", &operation.Call{Caller: caller, Input: json.RawMessage(`{"id":"main"}`)}); err != nil {
		t.Fatalf("persona.eval-results: %v", err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "persona.eval", &operation.Call{Caller: caller, Input: json.RawMessage(`{"id":"missing"}`)}); !fault.HasCode(err, auraagent.ErrorCodeNotFound) {
		t.Fatalf("persona.eval(missing) = %v, want %s", err, auraagent.ErrorCodeNotFound)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "persona.eval", &operation.Call{Caller: caller, Input: json.RawMessage(`{"id":"main","behavior":true}`)}); !fault.HasCode(err, personaeval.ErrorCodeInvalid) {
		t.Fatalf("persona.eval(behavior unset) = %v, want %s", err, personaeval.ErrorCodeInvalid)
	}
}
